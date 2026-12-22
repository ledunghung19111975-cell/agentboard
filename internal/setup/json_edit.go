// Package setup 实现 agentboard enable / disable / status：自动探测本机客户端，
// 以非破坏性的局部编辑托管 MCP 与 Hook 配置。绝不整文件覆写丢失用户既有配置。
package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// newFileMode 是新建配置文件的权限；已存在的文件保留原权限。
const newFileMode = 0o600

// errConcurrentEdit 表示编辑期间配置文件被其他进程改动，拒绝覆盖。
var errConcurrentEdit = errors.New("配置文件在编辑期间被并发修改，已放弃写入")

// jsonDoc 是一份 JSON 配置文件的内存视图：沿 key 路径逐层 map[string]json.RawMessage 局部编辑，
// 未触及的子树保持原始字节（含键序与排版），绝不把整份配置反序列化成固定 struct 丢字段。
type jsonDoc struct {
	path    string
	existed bool
	orig    []byte
	mode    fs.FileMode // 原文件权限；新建文件用 newFileMode
	root    map[string]json.RawMessage
	// dirty 报告磁盘内容是否需要更新；save 只在 dirty 时写盘，无变化的编辑绝不重排用户键序。
	dirty bool
}

// loadJSONDoc 读取 JSON 配置。文件不存在时得到一张空白文档（existed=false，不建目录）。
// 拒绝符号链接：绝不隔着软链覆写用户配置。
func loadJSONDoc(path string) (*jsonDoc, error) {
	d := &jsonDoc{path: path, mode: newFileMode, root: map[string]json.RawMessage{}}
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s 是符号链接，拒绝编辑", path)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 不是常规文件，拒绝编辑", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", path, err)
	}
	d.existed = true
	d.orig = data
	d.mode = fi.Mode().Perm()
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		// 空文件当作空对象；此后任何写入都会落到磁盘。
		return d, nil
	}
	if err := json.Unmarshal(trimmed, &d.root); err != nil || d.root == nil {
		return nil, fmt.Errorf("%s 的顶层不是 JSON 对象，拒绝编辑", path)
	}
	return d, nil
}

// mutateAtPath 沿 keys 导航（缺失的中间对象就地创建），对叶子所在的对象执行 mutate，
// 并把实际发生的变化沿路径向上回写。任何一层子树字节没变就保留原始 RawMessage。
func mutateAtPath(cur map[string]json.RawMessage, keys []string,
	mutate func(obj map[string]json.RawMessage, leaf string) (bool, error)) (bool, error) {
	if len(keys) == 1 {
		return mutate(cur, keys[0])
	}
	key := keys[0]
	raw, ok := cur[key]
	var m map[string]json.RawMessage
	if ok && len(raw) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil || m == nil {
			return false, fmt.Errorf("配置项 %s 已存在且不是 JSON 对象，拒绝编辑", key)
		}
	} else {
		m = map[string]json.RawMessage{}
	}
	leafChanged, err := mutateAtPath(m, keys[1:], mutate)
	if err != nil {
		return false, err
	}
	if !ok || leafChanged {
		nb, err := marshalCompact(m)
		if err != nil {
			return false, err
		}
		if ok && bytes.Equal(raw, nb) {
			return false, nil // 子树字节等价，视为未变
		}
		cur[key] = nb
		return true, nil
	}
	return false, nil
}

// setValue 把 value 序列化后写到 keys 指向的位置。
func (d *jsonDoc) setValue(value any, keys ...string) error {
	changed, err := mutateAtPath(d.root, keys, func(obj map[string]json.RawMessage, leaf string) (bool, error) {
		nb, err := marshalCompact(value)
		if err != nil {
			return false, err
		}
		if old, ok := obj[leaf]; ok && bytes.Equal(old, nb) {
			return false, nil
		}
		obj[leaf] = nb
		return true, nil
	})
	if err != nil {
		return err
	}
	if changed {
		d.dirty = true
	}
	return nil
}

// removeKey 删除 keys 指向的键，返回是否真的删了。
func (d *jsonDoc) removeKey(keys ...string) (bool, error) {
	changed, err := mutateAtPath(d.root, keys, func(obj map[string]json.RawMessage, leaf string) (bool, error) {
		if _, ok := obj[leaf]; !ok {
			return false, nil
		}
		delete(obj, leaf)
		return true, nil
	})
	if err != nil {
		return false, err
	}
	if changed {
		d.dirty = true
	}
	return changed, nil
}

// updateArray 原位更新 keys 指向的 JSON 数组。fn 收到当前数组（缺失时为 nil），返回新数组与是否变化。
func (d *jsonDoc) updateArray(keys []string, fn func(arr []json.RawMessage) ([]json.RawMessage, bool, error)) error {
	changed, err := mutateAtPath(d.root, keys, func(obj map[string]json.RawMessage, leaf string) (bool, error) {
		var arr []json.RawMessage
		raw, ok := obj[leaf]
		if ok && len(raw) > 0 {
			if err := json.Unmarshal(raw, &arr); err != nil || arr == nil {
				return false, fmt.Errorf("配置项 %s 已存在且不是 JSON 数组，拒绝编辑", leaf)
			}
		}
		updated, touched, err := fn(arr)
		if err != nil {
			return false, err
		}
		if !touched {
			return false, nil
		}
		nb, err := marshalCompact(updated)
		if err != nil {
			return false, err
		}
		obj[leaf] = nb
		return true, nil
	})
	if err != nil {
		return err
	}
	if changed {
		d.dirty = true
	}
	return nil
}

// arrayAt 只读定位 keys 指向的 JSON 数组；不存在返回 (nil, false, nil)。
// 逐层解码进全新 map：json.Unmarshal 对非 nil 的 map 目标会合并写入，复用 d.root 会污染顶层。
func (d *jsonDoc) arrayAt(keys ...string) ([]json.RawMessage, bool, error) {
	cur := d.root
	for _, key := range keys[:len(keys)-1] {
		raw, ok := cur[key]
		if !ok {
			return nil, false, nil
		}
		var next map[string]json.RawMessage
		if err := json.Unmarshal(raw, &next); err != nil || next == nil {
			return nil, false, fmt.Errorf("配置项 %s 不是 JSON 对象", key)
		}
		cur = next
	}
	raw, ok := cur[keys[len(keys)-1]]
	if !ok {
		return nil, false, nil
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil || arr == nil {
		return nil, true, fmt.Errorf("配置项 %s 不是 JSON 数组", keys[len(keys)-1])
	}
	return arr, true, nil
}

// emptyObject 报告文档是否为空对象（disable 判断专用 hooks.json 是否可整文件删除用）。
func (d *jsonDoc) emptyObject() bool {
	return len(d.root) == 0
}

// marshalCompact 把任意 Go 值紧凑编码为 JSON，不把 &/< /> 转义成 \u0026 等形式。
func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// checkUnchanged 在写入或删除前复核目标路径：拒绝符号链接/非常规文件，并检测并发修改或并发新建。
func (d *jsonDoc) checkUnchanged() error {
	fi, err := os.Lstat(d.path)
	if !d.existed {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("复核 %s: %w", d.path, err)
		}
		return errConcurrentEdit
	}
	if err != nil {
		return fmt.Errorf("复核 %s: %w", d.path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s 是符号链接，拒绝编辑", d.path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s 不是常规文件，拒绝编辑", d.path)
	}
	cur, err := os.ReadFile(d.path)
	if err != nil {
		return fmt.Errorf("复核 %s: %w", d.path, err)
	}
	if !bytes.Equal(cur, d.orig) {
		return errConcurrentEdit
	}
	return nil
}

// removeIfUnchanged 在确认文件未被并发改动或替换成软链后删除文件（仅用于撤空的专用 Hook 文件）。
func (d *jsonDoc) removeIfUnchanged() error {
	if err := d.checkUnchanged(); err != nil {
		return err
	}
	return os.Remove(d.path)
}

// save 把内存视图原子写回磁盘：同目录临时文件 fsync + rename，保留原文件权限与缩进风格，
// 禁用 HTML 转义以保留用户配置里的 & / < / >。
// 写前复核原字节与文件类型，检测编辑期间的并发修改或新建；内容没变时不写盘。
func (d *jsonDoc) save() error {
	if !d.dirty {
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indentOf(d.orig))
	if err := enc.Encode(d.root); err != nil {
		return err
	}
	out := buf.Bytes()
	if bytes.Equal(d.orig, out) {
		return nil
	}
	if err := d.checkUnchanged(); err != nil {
		return err
	}
	return writeFileGuarded(d.path, out, d.mode)
}

// indentOf 从原文件推断缩进风格；没线索时用两空格。
func indentOf(orig []byte) string {
	if bytes.Contains(orig, []byte("\n\t")) {
		return "\t"
	}
	return "  "
}

// writeFileGuarded 原子写入：同目录临时文件 fsync 后 rename 覆盖。
// 平台已安装（配置目录或主配置文件存在）但其子目录缺失时补建（如 ~/.zcode/cli、~/.gemini/config）；
// 未安装的平台在探测阶段就被跳过，绝不会走到这里。
func writeFileGuarded(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建配置目录 %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("写 %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("写 %s: %w", path, err)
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
		return fmt.Errorf("替换 %s: %w", path, err)
	}
	return nil
}
