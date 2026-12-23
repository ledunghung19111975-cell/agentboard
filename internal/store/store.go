// Package store 把任务保存在一个 Markdown 目录里，并提供进程间互斥、防撞号编号、CAS 和原子落盘。
// 它只管文件，不懂业务规则：状态机与字段校验都在 model，锁内「读取 → 应用 → 落盘」的编排在 board。
package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agentboard/internal/model"
)

// 数据目录下的固定路径。
const (
	DirTasks         = "tasks"
	DirArchiveDone   = "archive/done"
	DirArchivePaused = "archive/paused"

	lockName    = ".lock"
	counterName = "counter.txt"
	lockTimeout = 5 * time.Second
)

func fileNum(name string) (int, bool) {
	if !strings.HasSuffix(name, ".md") {
		return 0, false
	}
	return model.IDNumber(strings.TrimSuffix(name, ".md"))
}

func IDNumber(id string) (int, bool)        { return model.IDNumber(id) }
func CanonicalID(id string) (string, error) { return model.CanonicalID(id) }
func ValidID(id string) bool                { return model.ValidID(id) }

// SHA256Hex 返回 data 的 sha256 十六进制摘要，即任务指纹。
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Store 是一个数据目录的句柄。
type Store struct {
	dir string
}

// Open 创建数据目录结构。dataDir 须是规范化后的绝对路径。
func Open(dataDir string) (*Store, error) {
	for _, sub := range []string{"", DirTasks, DirArchiveDone, DirArchivePaused, DirMains, DirArchiveMains} {
		if err := os.MkdirAll(filepath.Join(dataDir, sub), 0o700); err != nil {
			return nil, fmt.Errorf("创建数据目录: %w", err)
		}
	}
	return &Store{dir: dataDir}, nil
}

// Dir 返回数据目录。
func (s *Store) Dir() string { return s.dir }

// Tx 是持锁期间可用的操作集合，只能在 WithLock 的回调里使用。
type Tx struct {
	s *Store
}

// WithLock 独占数据目录后执行 fn。读写任务文件的入口都必须经过它。
func (s *Store) WithLock(fn func(tx *Tx) error) error {
	return s.WithLockContext(context.Background(), fn)
}

// WithLockContext 与 WithLock 相同，但在等待目录锁期间响应 ctx 取消/截止时间（如 Hook 500ms 预算）。
func (s *Store) WithLockContext(ctx context.Context, fn func(tx *Tx) error) error {
	unlock, err := s.acquireContext(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return fn(&Tx{s})
}

// acquireContext 对 .lock 加排他 flock。用独立打开的文件描述符，同进程并发与跨进程并发同样互斥。
func (s *Store) acquireContext(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, model.E(model.CodeLockFailed, "等待数据目录锁超时：%v", err)
	}
	// O_NOFOLLOW：.lock 若是符号链接则拒绝，避免锁被引到别处。
	fd, err := syscall.Open(filepath.Join(s.dir, lockName),
		syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, model.E(model.CodeLockFailed, "数据目录里的 .lock 是符号链接，拒绝加锁：%s", s.dir)
		}
		return nil, model.E(model.CodeLockFailed, "无法打开数据目录锁：%v", err)
	}
	deadline := time.Now().Add(lockTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	for {
		err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			syscall.Close(fd)
			return nil, model.E(model.CodeLockFailed, "数据目录加锁失败：%v", err)
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			syscall.Close(fd)
			return nil, model.E(model.CodeLockFailed, "数据目录正被其他进程占用，等待锁超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return func() {
		syscall.Flock(fd, syscall.LOCK_UN)
		syscall.Close(fd)
	}, nil
}

// NextID 分配下一个编号：在锁内取 max(counter.txt, 目录扫描到的最大编号) + 1 并回写 counter.txt。
// counter.txt 缺失、被手改或切分支后滞后，都由扫描兜底，编号只增不减。
func (tx *Tx) NextID() (string, error) {
	return tx.nextID(counterName, "T", model.IDNumber, DirTasks, DirArchiveDone, DirArchivePaused)
}

func (tx *Tx) nextID(counter, prefix string, parse func(string) (int, bool), dirs ...string) (string, error) {
	max := tx.readCounter(counter)
	for _, sub := range dirs {
		entries, err := os.ReadDir(filepath.Join(tx.s.dir, sub))
		if err != nil {
			return "", fmt.Errorf("扫描 %s: %w", sub, err)
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			if n, ok := parse(strings.TrimSuffix(e.Name(), ".md")); ok && n > max {
				max = n
			}
		}
	}
	next := max + 1
	if next < 1 {
		return "", model.E(model.CodeInvalidField, "编号超出可用范围")
	}
	if err := writeFileAtomic(tx.s.dir, counter, []byte(strconv.Itoa(next)+"\n")); err != nil {
		return "", fmt.Errorf("写入 %s: %w", counter, err)
	}
	return fmt.Sprintf("%s-%03d", prefix, next), nil
}

func (tx *Tx) readCounter(counter string) int {
	data, err := os.ReadFile(filepath.Join(tx.s.dir, counter))
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// OccupiedIDs 只检查文件名。即使活跃副本损坏，同号低优先级残留也不能当作有效记录。
func (tx *Tx) OccupiedIDs(sub string) (map[string]bool, error) {
	valid := model.ValidID
	switch sub {
	case DirMains:
		valid = model.ValidMainID
	case DirTasks, DirArchivePaused:
	default:
		return nil, model.E(model.CodeInvalidField, "无效的编号目录")
	}
	files, err := os.ReadDir(filepath.Join(tx.s.dir, sub))
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(files))
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".md")
		if ok && !f.IsDir() && valid(id) {
			out[id] = true
		}
	}
	return out, nil
}

// Get 读取活跃任务，同时返回磁盘内容的 sha256。
func (tx *Tx) Get(id string) (*model.Task, string, error) {
	return tx.readAt(DirTasks, id)
}

// GetPaused 读取已暂停的归档任务。
func (tx *Tx) GetPaused(id string) (*model.Task, string, error) {
	return tx.readAt(DirArchivePaused, id)
}

// GetDone 读取已归档（验收通过或作废）的历史任务；archive/done/ 只读不可变。
func (tx *Tx) GetDone(id string) (*model.Task, string, error) {
	return tx.readAt(DirArchiveDone, id)
}

func (tx *Tx) readAt(sub, id string) (*model.Task, string, error) {
	data, err := os.ReadFile(tx.path(sub, id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", model.E(model.CodeTaskNotFound, "任务 %s 不存在", id)
	}
	if err != nil {
		return nil, "", err
	}
	t, err := model.UnmarshalTask(data, id)
	if err != nil {
		return nil, "", err
	}
	return t, SHA256Hex(data), nil
}

// Entry 是一个任务文件及其内容指纹。
type Entry struct {
	Task   model.Task
	SHA256 string
}

// List 返回活跃任务，按编号升序。单个文件损坏不影响其余任务，问题写进 warnings。
func (tx *Tx) List() ([]Entry, []string, error) {
	return tx.listAt(DirTasks)
}

// ListPaused 返回已暂停的归档任务，按编号升序。
func (tx *Tx) ListPaused() ([]Entry, []string, error) {
	return tx.listAt(DirArchivePaused)
}

// ListDone 返回已归档的历史任务，按编号升序；单个文件损坏不影响其余任务，问题写进 warnings。
func (tx *Tx) ListDone() ([]Entry, []string, error) {
	return tx.listAt(DirArchiveDone)
}

func (tx *Tx) listAt(sub string) ([]Entry, []string, error) {
	entries, err := os.ReadDir(filepath.Join(tx.s.dir, sub))
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") && ValidID(strings.TrimSuffix(e.Name(), ".md")) {
			ids = append(ids, strings.TrimSuffix(e.Name(), ".md"))
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, _ := fileNum(ids[i] + ".md")
		b, _ := fileNum(ids[j] + ".md")
		return a < b
	})
	var tasks []Entry
	var warnings []string
	for _, id := range ids {
		t, sha, err := tx.readAt(sub, id)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s/%s.md 无法读取：%v", sub, id, err))
			continue
		}
		tasks = append(tasks, Entry{Task: *t, SHA256: sha})
	}
	return tasks, warnings, nil
}

// CheckSHA 比对调用方带来的指纹与磁盘当前指纹；expected 为空表示调用方不做 CAS。
func CheckSHA(expected, actual, id string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" || strings.EqualFold(expected, actual) {
		return nil
	}
	return model.E(model.CodeStaleSHA256, "任务 %s 在你读取之后已被修改，本次写入已拒绝", id).
		WithHint("重新调用 task_list 取最新 sha256 后重试")
}

// Save 原子写入活跃任务，返回写入后的 sha256。
// expectedSHA 非空时必须等于磁盘内容的当前指纹，否则以 STALE_SHA256 拒绝。
func (tx *Tx) Save(t *model.Task, expectedSHA string) (string, error) {
	if !ValidID(t.ID) {
		return "", model.E(model.CodeInvalidField, "非法任务编号「%s」", t.ID)
	}
	if err := tx.checkSHA(DirTasks, t.ID, expectedSHA); err != nil {
		return "", err
	}
	data, err := model.MarshalTask(t)
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(filepath.Join(tx.s.dir, DirTasks), t.ID+".md", data); err != nil {
		return "", fmt.Errorf("写入任务 %s: %w", t.ID, err)
	}
	// 活跃任务与同编号的归档副本并存，只可能是上次归档或恢复中断留下的；编号不回收，以活跃文件为准。
	if err := tx.DropArchived(t.ID); err != nil {
		return "", fmt.Errorf("清理 %s 的归档残留: %w", t.ID, err)
	}
	return SHA256Hex(data), nil
}

// DropArchived 删除 id 在两个归档目录里的副本；不存在时静默返回。
func (tx *Tx) DropArchived(id string) error {
	for _, sub := range []string{DirArchiveDone, DirArchivePaused} {
		if err := os.Remove(tx.path(sub, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Move 把 updated 写入 toDir 并回读校验，然后才删除 fromDir 里的原文件；用于归档与恢复。
// 源文件必须存在；expectedSHA 非空时还必须等于源文件的当前指纹。
// 上次调用若在写入目标之后、删除源文件之前中断，会留下同编号的两份文件；重试时以本次写入为准。
func (tx *Tx) Move(id, expectedSHA, fromDir, toDir string, updated []byte) error {
	if !ValidID(id) {
		return model.E(model.CodeInvalidField, "非法任务编号「%s」", id)
	}
	src := tx.path(fromDir, id)
	old, err := os.ReadFile(src)
	if errors.Is(err, fs.ErrNotExist) {
		return model.E(model.CodeTaskNotFound, "任务 %s 不存在", id)
	}
	if err != nil {
		return err
	}
	if err := CheckSHA(expectedSHA, SHA256Hex(old), id); err != nil {
		return err
	}
	return tx.moveChecked(id, fromDir, toDir, updated)
}

func (tx *Tx) moveChecked(id, fromDir, toDir string, updated []byte) error {
	if err := tx.writeChecked(toDir, id, updated, false); err != nil {
		return err
	}
	return tx.remove(fromDir, id)
}

// ErrNewTaskPublished 表示新卡已经创建，但目录同步或回读失败。保留归档供人工核对。
var ErrNewTaskPublished = errors.New("接力卡已写入，未能验证，请核对源卡和归档")

func (tx *Tx) writeChecked(toDir, id string, updated []byte, exclusive bool) (err error) {
	dstDir := filepath.Join(tx.s.dir, toDir)
	dst := filepath.Join(dstDir, id+".md")
	published, err := publishFile(dstDir, id+".md", updated, exclusive)
	if exclusive && published {
		defer func() {
			if err != nil {
				err = errors.Join(ErrNewTaskPublished, err)
			}
		}()
	}
	if err != nil {
		if exclusive && errors.Is(err, fs.ErrExist) {
			return model.E(model.CodeArchiveConflict, "目标 %s 已存在", id)
		}
		return fmt.Errorf("写入 %s: %w", id, err)
	}
	back, err := os.ReadFile(dst)
	if err != nil {
		return fmt.Errorf("回读归档 %s: %w", id, err)
	}
	if !bytes.Equal(back, updated) {
		return model.E(model.CodeArchiveConflict, "归档 %s 回读内容与写入不一致", id)
	}
	return nil
}

func (tx *Tx) remove(fromDir, id string) error {
	if err := os.Remove(tx.path(fromDir, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("移除 %s/%s.md: %w", fromDir, id, err)
	}
	return nil
}

func (tx *Tx) path(sub, id string) string {
	return filepath.Join(tx.s.dir, sub, id+".md")
}

// checkSHA 在锁内重读磁盘内容，与调用方读取任务时拿到的指纹比对。
func (tx *Tx) checkSHA(sub, id, expectedSHA string) error {
	if strings.TrimSpace(expectedSHA) == "" {
		return nil
	}
	data, err := os.ReadFile(tx.path(sub, id))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return CheckSHA(expectedSHA, SHA256Hex(data), id)
}

// writeFileAtomic 先写同目录临时文件并 fsync，再 rename 覆盖目标；读者不会看到半截内容。
func writeFileAtomic(dir, name string, data []byte) error {
	_, err := publishFile(dir, name, data, false)
	return err
}

func publishFile(dir, name string, data []byte, exclusive bool) (bool, error) {
	tmp, err := os.CreateTemp(dir, "."+name+".*.tmp")
	if err != nil {
		return false, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	// 新卡用同目录硬链接原子发布，目标已存在时不会被替换。
	publish := os.Rename
	if exclusive {
		publish = os.Link
	}
	if err := publish(tmpName, filepath.Join(dir, name)); err != nil {
		return false, err
	}
	return true, syncDir(dir)
}

// syncDir 尽力把目录项刷盘；文件系统不支持目录 fsync 时忽略。
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	_ = d.Sync()
	return nil
}
