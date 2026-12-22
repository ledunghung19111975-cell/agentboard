package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// Codex config.toml 的受管注释锚点。只做文本级块替换，绝不解析重写整份 TOML，保留用户全部注释与排版。
const (
	tomlBegin    = "# BEGIN agentboard managed"
	tomlEnd      = "# END agentboard managed"
	codexTableID = "mcp_servers.agentboard"
	// codexTableRootKey / codexTableLeafKey 供表头等价写法识别逐段比较。
	codexTableRootKey = "mcp_servers"
	codexTableLeafKey = "agentboard"
)

// codexMCPBlock 是要写入 config.toml 末尾的受管块。
func codexMCPBlock(bin string) string {
	return tomlBegin + "\n" +
		"[" + codexTableID + "]\n" +
		"command = " + tomlQuote(bin) + "\n" +
		"args = [\"mcp\", \"--auto-zone\"]\n" +
		tomlEnd
}

// tomlQuote 按 TOML 基本字符串规则给路径加引号；TOML 基本字符串的转义与 Go 兼容。
func tomlQuote(s string) string {
	return fmt.Sprintf("%q", s)
}

// tomlScan 是 config.toml 的只读扫描结果，orig 保留扫描时的原字节供写前比对。
type tomlScan struct {
	exists      bool
	orig        []byte
	mode        fs.FileMode
	beginLine   int   // 受管块起始行（0-based），-1 表示没有
	endLine     int   // 受管块结束行，-1 表示没有
	manualLines []int // 受管块之外的手工 [mcp_servers.agentboard] 表头行
}

// stripTOMLComment 剥离一行 TOML 里位于引号之外的 # 注释。
func stripTOMLComment(line string) string {
	inBasic := false
	inLiteral := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case inBasic:
			if c == '\\' && i+1 < len(line) {
				i++
			} else if c == '"' {
				inBasic = false
			}
		case inLiteral:
			if c == '\'' {
				inLiteral = false
			}
		default:
			switch c {
			case '"':
				inBasic = true
			case '\'':
				inLiteral = true
			case '#':
				return line[:i]
			}
		}
	}
	return line
}

// splitTOMLDottedKey 按引号感知方式把 TOML 点分键（如 mcp_servers."agentboard".env）拆成各段名。
func splitTOMLDottedKey(s string) ([]string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	var segs []string
	var cur strings.Builder
	inBasic := false
	inLiteral := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inBasic:
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			} else if c == '"' {
				inBasic = false
			}
		case inLiteral:
			cur.WriteByte(c)
			if c == '\'' {
				inLiteral = false
			}
		default:
			switch c {
			case '"':
				inBasic = true
				cur.WriteByte(c)
			case '\'':
				inLiteral = true
				cur.WriteByte(c)
			case '.':
				seg := tomlKeyText(cur.String())
				if seg == "" {
					return nil, false
				}
				segs = append(segs, seg)
				cur.Reset()
			default:
				cur.WriteByte(c)
			}
		}
	}
	if inBasic || inLiteral {
		return nil, false
	}
	seg := tomlKeyText(cur.String())
	if seg == "" {
		return nil, false
	}
	segs = append(segs, seg)
	return segs, true
}

// parseTOMLTableHeader 解析 [a.b] 或 [[a.b]] 表头（已去行尾注释），返回各段键名。
func parseTOMLTableHeader(code string) ([]string, bool) {
	s := strings.TrimSpace(code)
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return nil, false
	}
	inner := s[1 : len(s)-1]
	if strings.HasPrefix(inner, "[") && strings.HasSuffix(inner, "]") {
		inner = inner[1 : len(inner)-1]
	}
	return splitTOMLDottedKey(inner)
}

// parseTOMLKeyLHS 从一行 "key = value" 提取等号左侧的键路径（引号感知）。
func parseTOMLKeyLHS(code string) ([]string, bool) {
	inBasic := false
	inLiteral := false
	eqIdx := -1
	for i := 0; i < len(code); i++ {
		c := code[i]
		switch {
		case inBasic:
			if c == '\\' && i+1 < len(code) {
				i++
			} else if c == '"' {
				inBasic = false
			}
		case inLiteral:
			if c == '\'' {
				inLiteral = false
			}
		default:
			switch c {
			case '"':
				inBasic = true
			case '\'':
				inLiteral = true
			case '=':
				eqIdx = i
			}
		}
		if eqIdx >= 0 {
			break
		}
	}
	if eqIdx <= 0 {
		return nil, false
	}
	return splitTOMLDottedKey(code[:eqIdx])
}

// isAgentboardPath 报告完整 TOML 键路径是否落入 mcp_servers.agentboard（含子表如 .env）。
func isAgentboardPath(segs []string) bool {
	return len(segs) >= 2 && segs[0] == codexTableRootKey && segs[1] == codexTableLeafKey
}

// tomlKeyText 去掉键段两侧空白与成对的单/双引号。
func tomlKeyText(seg string) string {
	seg = strings.TrimSpace(seg)
	if len(seg) >= 2 {
		if (seg[0] == '"' && seg[len(seg)-1] == '"') || (seg[0] == '\'' && seg[len(seg)-1] == '\'') {
			seg = seg[1 : len(seg)-1]
		}
	}
	return seg
}

// scanCodexTOML 扫描 config.toml：受管锚点是否成对、是否存在受管块之外的手工 mcp_servers.agentboard 配置
// （覆盖表头含注释、子表 [mcp_servers.agentboard.env]、点分键与 [mcp_servers] 下内联表）。
func scanCodexTOML(path string) (tomlScan, error) {
	s := tomlScan{beginLine: -1, endLine: -1, mode: newFileMode}
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return s, fmt.Errorf("读取 %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return s, fmt.Errorf("%s 是符号链接，拒绝编辑", path)
	}
	if !fi.Mode().IsRegular() {
		return s, fmt.Errorf("%s 不是常规文件，拒绝编辑", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return s, fmt.Errorf("读取 %s: %w", path, err)
	}
	s.exists = true
	s.orig = data
	s.mode = fi.Mode().Perm()
	inBlock := false
	var currentSection []string
	for i, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == tomlBegin:
			if s.beginLine >= 0 {
				return s, fmt.Errorf("%s 里出现多个 %s 锚点，拒绝编辑", path, tomlBegin)
			}
			s.beginLine, inBlock = i, true
		case trimmed == tomlEnd:
			if !inBlock {
				return s, fmt.Errorf("%s 的 %s 锚点缺少起始锚点，拒绝编辑", path, tomlEnd)
			}
			s.endLine, inBlock = i, false
		case !inBlock:
			code := strings.TrimSpace(stripTOMLComment(line))
			if code == "" {
				continue
			}
			if segs, ok := parseTOMLTableHeader(code); ok {
				currentSection = segs
				if isAgentboardPath(segs) {
					s.manualLines = append(s.manualLines, i)
				}
				continue
			}
			if lhs, ok := parseTOMLKeyLHS(code); ok {
				full := make([]string, 0, len(currentSection)+len(lhs))
				full = append(full, currentSection...)
				full = append(full, lhs...)
				if isAgentboardPath(full) {
					s.manualLines = append(s.manualLines, i)
				}
			}
		}
	}
	if inBlock {
		return s, fmt.Errorf("%s 的 %s 锚点缺少结束锚点，拒绝编辑", path, tomlBegin)
	}
	return s, nil
}

// applyCodexTOML 对 config.toml 应用增（add=true，写入或原地更新受管块）与删（add=false，仅移除受管块）。
// 返回 (changed, skippedManual)。检测到手工配置且无受管块时跳过写入，绝不覆盖。
func applyCodexTOML(path, bin string, add bool) (bool, bool, error) {
	scan, err := scanCodexTOML(path)
	if err != nil {
		return false, false, err
	}
	if !add {
		if scan.beginLine < 0 {
			return false, false, nil
		}
		return true, false, writeCodexTOML(path, scan, removeManagedBlock(scan))
	}
	if scan.beginLine >= 0 {
		// 已有受管块：原地整体替换（幂等更新二进制路径）。
		lines := strings.Split(string(scan.orig), "\n")
		var out []string
		out = append(out, lines[:scan.beginLine]...)
		out = append(out, strings.Split(codexMCPBlock(bin), "\n")...)
		out = append(out, lines[scan.endLine+1:]...)
		return true, false, writeCodexTOML(path, scan, joinTOMLLines(out))
	}
	if len(scan.manualLines) > 0 {
		// 手工配置的同名表头：保留原配置，不覆盖也不报错。
		return false, true, nil
	}
	content := codexMCPBlock(bin) + "\n"
	if scan.exists && len(bytes.TrimSpace(scan.orig)) > 0 {
		// 追加到末尾，确保与用户原有内容之间有空行。
		prefix := scan.orig
		if !bytes.HasSuffix(prefix, []byte("\n\n")) {
			if !bytes.HasSuffix(prefix, []byte("\n")) {
				prefix = append(prefix, '\n')
			}
			prefix = append(prefix, '\n')
		}
		content = string(prefix) + content
	}
	return true, false, writeCodexTOML(path, scan, content)
}

// removeManagedBlock 从扫描结果里移除受管块行，并只收敛块自身留下的接缝空行，
// 绝不动用户其他内容的排版。
func removeManagedBlock(scan tomlScan) string {
	lines := strings.Split(string(scan.orig), "\n")
	var out []string
	out = append(out, lines[:scan.beginLine]...)
	out = append(out, lines[scan.endLine+1:]...)
	// 块前是我们写入时补的空行：块删掉后若前后都空行，去掉一个。
	if scan.beginLine > 0 && scan.beginLine-1 < len(out) && strings.TrimSpace(out[scan.beginLine-1]) == "" &&
		scan.beginLine < len(out) && strings.TrimSpace(out[scan.beginLine]) == "" {
		out = append(out[:scan.beginLine-1], out[scan.beginLine:]...)
	}
	// 块在文件头时，其后的一行空行是接缝，一并去掉。
	if scan.beginLine == 0 {
		for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
			out = out[1:]
		}
	}
	return joinTOMLLines(out)
}

// joinTOMLLines 拼回文件文本：去掉尾部多余空行后以单个换行收尾；空文件返回空串。
func joinTOMLLines(lines []string) string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// writeCodexTOML 写入前复核文件类型与扫描时的原字节，防并发覆写、并发新建或软链替换；保留原文件权限。
func writeCodexTOML(path string, scan tomlScan, content string) error {
	out := []byte(content)
	if bytes.Equal(scan.orig, out) {
		return nil
	}
	fi, err := os.Lstat(path)
	if !scan.exists {
		if !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return fmt.Errorf("复核 %s: %w", path, err)
			}
			return errConcurrentEdit
		}
	} else {
		if err != nil {
			return fmt.Errorf("复核 %s: %w", path, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s 是符号链接，拒绝编辑", path)
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s 不是常规文件，拒绝编辑", path)
		}
		cur, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("复核 %s: %w", path, err)
		}
		if !bytes.Equal(cur, scan.orig) {
			return errConcurrentEdit
		}
	}
	return writeFileGuarded(path, out, scan.mode)
}
