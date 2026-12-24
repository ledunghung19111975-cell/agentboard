// Package events 维护轻量事件信箱：写盘锁内追加 events.jsonl，按会话游标投递未读事件。
// 事件文件与游标都在数据目录下，Mac App 的 FSEvent 白名单只放行任务文件，不会因此多刷一次。
package events

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 事件的类型取值。
const (
	TypeAccepted = "accepted"
	TypeRejected = "rejected"
	TypeVoided   = "voided"
	TypePaused   = "paused"
	TypeResumed  = "resumed"
	TypeStarted  = "started"
)

// ReasonMaxRunes 限制事件原因长度，防止超长打回原因撑爆通知文本。
const ReasonMaxRunes = 300

const (
	fileName    = "events.jsonl"
	seqFileName = "events_seq.txt"
	cursorDir   = "hook_cursors"
	maxLines    = 200 // 超过 200 条触发裁剪
	keepLines   = 100 // 裁剪后保留最近 100 条
	maxAge      = 7 * 24 * time.Hour
	cursorMaxN  = 20 // 单次清理最多删除的旧游标数
	fileMode    = 0o600
	dirMode     = 0o700
	initialSeq  = 0
	seqInterval = 1
	maxLineSize = 1024 * 1024
)

// Event 是一条看板变动通知。
type Event struct {
	Seq        int64  `json:"seq"`
	Timestamp  string `json:"ts"`   // RFC3339 UTC
	Type       string `json:"type"` // accepted | rejected | voided | paused | resumed | started
	TaskID     string `json:"task_id"`
	Title      string `json:"title"`
	Zone       string `json:"zone"`
	ProjectDir string `json:"project_dir"`
	Platform   string `json:"platform,omitempty"` // 关联执行平台（如 Antigravity / Codex / ZCode / Claude）
	Reason     string `json:"reason,omitempty"`   // 打回/暂停/作废原因（单行截断 <= 300 runes）
}

// Log 是数据目录上的事件文件句柄。追加必须在数据目录写锁内进行；读取方（hook）不需要锁。
type Log struct {
	dir string
}

// OpenLog 返回数据目录上的事件文件句柄。目录已由 store.Open 创建。
func OpenLog(dataDir string) *Log { return &Log{dir: dataDir} }

// Path 返回事件文件路径。
func (l *Log) Path() string { return filepath.Join(l.dir, fileName) }

// Append 追加一条事件：seq 取持久化高水位与最后有效记录的最大值 + 1，防止文件被截断或全毁时 seq 倒退卡死旧会话游标。
// 超过条数上限或最旧事件超过 7 天且条数超过 keepLines 时裁剪保留最近 100 条。
// 调用方持有数据目录写锁；写失败由调用方按容错降级处理，绝不影响主任务状态变更。
func (l *Log) Append(now time.Time, typ, taskID, title, zone, projectDir, platform, reason string) error {
	_, err := l.AppendSeq(now, typ, taskID, title, zone, projectDir, platform, reason)
	return err
}

// AppendSeq 与 Append 相同，同时返回本次落盘事件的单调 seq。
func (l *Log) AppendSeq(now time.Time, typ, taskID, title, zone, projectDir, platform, reason string) (int64, error) {
	lines, err := readLines(l.Path())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	high := l.readHighSeq()
	if len(lines) > 0 && lines[len(lines)-1].Seq > high {
		high = lines[len(lines)-1].Seq
	}
	next := high + seqInterval
	ev := Event{
		Seq:        next,
		Timestamp:  now.UTC().Format(time.RFC3339),
		Type:       typ,
		TaskID:     taskID,
		Title:      title,
		Zone:       zone,
		ProjectDir: projectDir,
		Platform:   platform,
		Reason:     truncateReason(reason),
	}
	lines = append(lines, ev)
	// 触发裁剪时保留最近 keepLines 条；事件总数不足时全保留（窗口取 min(len, keepLines)）。
	if len(lines) > maxLines || oldestOlderThan(lines, now, maxAge) {
		if len(lines) > keepLines {
			lines = lines[len(lines)-keepLines:]
		}
	}
	if err := writeLines(l.Path(), lines); err != nil {
		return 0, err
	}
	_ = atomicWrite(filepath.Join(l.dir, seqFileName), []byte(fmt.Sprintf("%d\n", next)), fileMode)
	return next, nil
}

func (l *Log) readHighSeq() int64 {
	data, err := os.ReadFile(filepath.Join(l.dir, seqFileName))
	if err != nil {
		return initialSeq
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || v < initialSeq {
		return initialSeq
	}
	return v
}

// ReadAll 读取全部有效事件；文件缺失返回空。损坏行跳过，不视为错误——
// 读方（hook）没有数据目录锁，可能读到并发追加的半行。
func (l *Log) ReadAll() ([]Event, error) {
	lines, err := readLines(l.Path())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return lines, nil
}

// LatestSeq 返回最后一条有效事件的 seq；没有事件时返回 0。
func (l *Log) LatestSeq() (int64, error) {
	lines, err := l.ReadAll()
	if err != nil {
		return initialSeq, err
	}
	if len(lines) == 0 {
		return initialSeq, nil
	}
	return lines[len(lines)-1].Seq, nil
}

func readLines(path string) ([]Event, error) {
	f, err := os.Open(path) //nolint:gosec // 路径由数据目录拼出，不受外部控制
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []Event
	rd := bufio.NewReaderSize(f, 64*1024)
	for {
		raw, err := rd.ReadBytes('\n')
		if len(raw) > 0 && len(raw) <= maxLineSize {
			line := bytes.TrimSpace(raw)
			if len(line) > 0 {
				var ev Event
				if uerr := json.Unmarshal(line, &ev); uerr == nil && ev.Seq > 0 {
					lines = append(lines, ev)
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return lines, nil
}

func writeLines(path string, lines []Event) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// json.Encoder 默认会转义 <、>、&；标题与原因里出现这些字符时不转义更省字节。
	enc.SetEscapeHTML(false)
	for _, ev := range lines {
		if err := enc.Encode(ev); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	// 追加写在数据目录锁内进行，不会被并发的其他追加交错；用临时文件原子替换完成裁剪。
	return atomicWrite(path, buf.Bytes(), fileMode)
}

func atomicWrite(path string, data []byte, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return nil
}

func oldestOlderThan(lines []Event, now time.Time, age time.Duration) bool {
	first := lines[0]
	ts, err := time.Parse(time.RFC3339, first.Timestamp)
	if err != nil {
		return false
	}
	return now.Sub(ts) > age
}

func truncateReason(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	if n := len([]rune(s)); n > ReasonMaxRunes {
		return string([]rune(s)[:ReasonMaxRunes])
	}
	return s
}

// CursorFilePath 返回会话游标文件路径：sha256(provider:sessionID) 前 16 个十六进制字符。
func CursorFilePath(dataDir, provider, sessionID string) string {
	sum := sha256.Sum256([]byte(provider + ":" + sessionID))
	name := hex.EncodeToString(sum[:])[:16] + ".cursor"
	return filepath.Join(dataDir, cursorDir, name)
}

// ReadCursor 只在文件缺失时返回 fs.ErrNotExist。损坏的游标不能触发新会话初始化。
func ReadCursor(path string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return initialSeq, err
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || v < initialSeq {
		return initialSeq, errors.New("无效的会话游标")
	}
	return v, nil
}

// WriteCursor 原子覆盖写会话游标。
func WriteCursor(path string, seq int64) error {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	return atomicWrite(path, []byte(fmt.Sprintf("%d\n", seq)), fileMode)
}

// CleanupCursors 顺手清理超过 age 的旧游标文件，最多删除 max 个；目录不存在时静默返回。
func CleanupCursors(dataDir string, now time.Time, max int) {
	entries, err := os.ReadDir(filepath.Join(dataDir, cursorDir))
	if err != nil {
		return
	}
	removed := 0
	for _, e := range entries {
		if removed >= max {
			return
		}
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if err := os.Remove(filepath.Join(dataDir, cursorDir, e.Name())); err == nil {
			removed++
		}
	}
}

// Related 报告两个已解析的绝对路径是否相等或互为祖先-后代目录。
// 基于 filepath.Rel 的边界判断，/a/b 与 /a/bc 不会误判为父子。
func Related(a, b string) bool {
	if a == b {
		return true
	}
	rel, err := filepath.Rel(a, b)
	if err != nil {
		return false
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true // b 在 a 之内
	}
	rel, err = filepath.Rel(b, a)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) // a 在 b 之内
}
