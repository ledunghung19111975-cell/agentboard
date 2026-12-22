package config

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// 本工具只用 TOML 的一个子集：单层键值、字符串、整数、布尔、值数组、单层 [table] 与 [[array of tables]]。
// 子集之外的写法一律报错，不猜测语义，避免配置被悄悄读错。

const escLineEnd = rune(-1)

type tomlValue any // string | int64 | bool | []tomlValue

type tomlTable struct {
	keys []string
	vals map[string]tomlValue
}

func newTable() *tomlTable {
	return &tomlTable{vals: map[string]tomlValue{}}
}

func (t *tomlTable) set(key string, v tomlValue) {
	t.keys = append(t.keys, key)
	t.vals[key] = v
}

func (t *tomlTable) get(key string) (tomlValue, bool) {
	v, ok := t.vals[key]
	return v, ok
}

type tomlDoc struct {
	vals *tomlTable              // 顶层键值
	subs map[string]*tomlTable   // [name]
	arrs map[string][]*tomlTable // [[name]]
}

type tomlError struct {
	line int
	msg  string
}

func (e *tomlError) Error() string {
	return fmt.Sprintf("第 %d 行：%s", e.line, e.msg)
}

type tomlParser struct {
	src  []rune
	pos  int
	line int
}

func parseTOML(src string) (*tomlDoc, error) {
	// 部分编辑器会在文件开头写 UTF-8 BOM。
	src = strings.TrimPrefix(src, "\uFEFF")
	p := &tomlParser{src: []rune(src), line: 1}
	return p.document()
}

func (p *tomlParser) errf(format string, args ...any) error {
	return &tomlError{line: p.line, msg: fmt.Sprintf(format, args...)}
}

func (p *tomlParser) eof() bool { return p.pos >= len(p.src) }

// peek 返回当前位置的字符，文件末尾返回 0。
func (p *tomlParser) peek() rune { return p.peekAt(0) }

func (p *tomlParser) peekAt(k int) rune {
	if p.pos+k >= len(p.src) {
		return 0
	}
	return p.src[p.pos+k]
}

func (p *tomlParser) next() rune {
	r := p.src[p.pos]
	p.pos++
	if r == '\n' {
		p.line++
	}
	return r
}

func (p *tomlParser) skipSpace() {
	for p.peek() == ' ' || p.peek() == '\t' {
		p.pos++
	}
}

func (p *tomlParser) skipLine() {
	for !p.eof() && p.peek() != '\n' {
		p.pos++
	}
}

// skipBlank 吃掉空白、换行与注释。
func (p *tomlParser) skipBlank() {
	for !p.eof() {
		switch p.peek() {
		case ' ', '\t', '\n', '\r':
			p.pos++
		case '#':
			p.skipLine()
		default:
			return
		}
	}
}

func (p *tomlParser) document() (*tomlDoc, error) {
	doc := &tomlDoc{vals: newTable(), subs: map[string]*tomlTable{}, arrs: map[string][]*tomlTable{}}
	cur := doc.vals
	for {
		p.skipBlank()
		if p.eof() {
			return doc, nil
		}
		if p.peek() == '[' {
			t, err := p.header(doc)
			if err != nil {
				return nil, err
			}
			cur = t
			continue
		}
		if err := p.keyValue(cur); err != nil {
			return nil, err
		}
	}
}

func (p *tomlParser) header(doc *tomlDoc) (*tomlTable, error) {
	p.next() // '['
	isArray := false
	if p.peek() == '[' {
		p.next()
		isArray = true
	}
	p.skipSpace()
	name, err := p.bareKey()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if p.peek() == '.' {
		return nil, p.errf("不支持多级表头 [%s.…]", name)
	}
	if p.peek() != ']' {
		return nil, p.errf("表头 [%s] 缺少 ]", name)
	}
	p.next()
	if isArray {
		if p.peek() != ']' {
			return nil, p.errf("数表表头 [[%s] 缺少第二个 ]", name)
		}
		p.next()
	}
	if err := p.endOfLine(); err != nil {
		return nil, err
	}
	if isArray {
		t := newTable()
		doc.arrs[name] = append(doc.arrs[name], t)
		return t, nil
	}
	if _, dup := doc.subs[name]; dup {
		return nil, p.errf("表 [%s] 重复定义", name)
	}
	t := newTable()
	doc.subs[name] = t
	return t, nil
}

func (p *tomlParser) keyValue(t *tomlTable) error {
	key, err := p.bareKey()
	if err != nil {
		return err
	}
	p.skipSpace()
	if p.peek() != '=' {
		return p.errf("键 %s 后面需要 =", key)
	}
	p.next()
	p.skipSpace()
	v, err := p.value()
	if err != nil {
		return err
	}
	if err := p.endOfLine(); err != nil {
		return err
	}
	if _, dup := t.vals[key]; dup {
		return p.errf("键 %s 重复定义", key)
	}
	t.set(key, v)
	return nil
}

func (p *tomlParser) bareKey() (string, error) {
	if c := p.peek(); c == '"' || c == '\'' {
		return "", p.errf("不支持带引号的键")
	}
	start := p.pos
	for isKeyChar(p.peek()) {
		p.next()
	}
	if p.pos == start {
		return "", p.errf("这里需要一个键名")
	}
	return string(p.src[start:p.pos]), nil
}

func isKeyChar(c rune) bool {
	return c == '_' || c == '-' || unicode.IsLetter(c) || unicode.IsDigit(c)
}

func (p *tomlParser) value() (tomlValue, error) {
	switch c := p.peek(); {
	case c == '"' || c == '\'':
		return p.string()
	case c == '[':
		return p.array()
	case c == 't' || c == 'f':
		return p.boolean()
	case c == '+' || c == '-' || isDigit(c):
		return p.integer()
	default:
		return nil, p.errf("不支持的值（以 %q 开头）", string(c))
	}
}

func isDigit(c rune) bool { return c >= '0' && c <= '9' }

func (p *tomlParser) boolean() (tomlValue, error) {
	start := p.pos
	for unicode.IsLetter(p.peek()) {
		p.next()
	}
	switch word := string(p.src[start:p.pos]); word {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return nil, p.errf("不支持的值 %s（布尔值只写 true 或 false）", word)
	}
}

func (p *tomlParser) integer() (tomlValue, error) {
	start := p.pos
	if p.peek() == '+' || p.peek() == '-' {
		p.next()
	}
	digits := p.pos
	for isDigit(p.peek()) {
		p.next()
	}
	if p.pos == digits {
		return nil, p.errf("这里需要一个整数")
	}
	n, err := strconv.ParseInt(string(p.src[start:p.pos]), 10, 64)
	if err != nil {
		return nil, p.errf("整数超出范围：%s", string(p.src[start:p.pos]))
	}
	return n, nil
}

func (p *tomlParser) string() (tomlValue, error) {
	q := p.next()
	if p.peek() == q && p.peekAt(1) == q {
		p.next()
		p.next()
		return p.multiline(q)
	}
	if q == '"' {
		return p.basicString()
	}
	// 字面字符串：原样取到下一个单引号，不处理转义，适合写 Windows 风格路径。
	start := p.pos
	for {
		if p.eof() {
			return "", p.errf("字符串没有结束的单引号")
		}
		c := p.next()
		if c == '\n' {
			return "", p.errf("单行字符串不能换行，多行请用三引号")
		}
		if c == q {
			return string(p.src[start : p.pos-1]), nil
		}
	}
}

func (p *tomlParser) basicString() (tomlValue, error) {
	var b strings.Builder
	for {
		if p.eof() {
			return "", p.errf("字符串没有结束的双引号")
		}
		c := p.next()
		switch {
		case c == '"':
			return b.String(), nil
		case c == '\n':
			return "", p.errf("单行字符串不能换行，多行请用三引号")
		case c == '\\':
			r, err := p.escape()
			if err != nil {
				return "", err
			}
			if r == escLineEnd {
				return "", p.errf("行尾反斜杠只能用于三引号字符串")
			}
			b.WriteRune(r)
		case c == '\t' || c >= 0x20:
			b.WriteRune(c)
		default:
			return "", p.errf("字符串里有未转义的控制字符")
		}
	}
}

// escape 处理已读到反斜杠之后的转义。行尾反斜杠连同其后所有空白一起吃掉，返回 escLineEnd。
func (p *tomlParser) escape() (rune, error) {
	if p.eof() {
		return 0, p.errf("转义不完整")
	}
	c := p.next()
	switch c {
	case 'b':
		return '\b', nil
	case 't':
		return '\t', nil
	case 'n':
		return '\n', nil
	case 'f':
		return '\f', nil
	case 'r':
		return '\r', nil
	case '"':
		return '"', nil
	case '\\':
		return '\\', nil
	case 'u':
		return p.unicode(4)
	case 'U':
		return p.unicode(8)
	case ' ', '\t', '\n', '\r':
		p.skipBlank()
		return escLineEnd, nil
	default:
		return 0, p.errf("不认识的转义 \\%s", string(c))
	}
}

func (p *tomlParser) unicode(n int) (rune, error) {
	start := p.pos
	for i := 0; i < n; i++ {
		if !isHex(p.peek()) {
			return 0, p.errf("\\%s 转义需要 %d 位十六进制数字", strings.ToLower(string(p.src[start-1])), n)
		}
		p.next()
	}
	v, err := strconv.ParseInt(string(p.src[start:p.pos]), 16, 32)
	if err != nil || v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF) {
		return 0, p.errf("无效的 Unicode 转义 \\%s", string(p.src[start-1:p.pos]))
	}
	return rune(v), nil
}

func isHex(c rune) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func (p *tomlParser) multiline(q rune) (tomlValue, error) {
	// 紧跟起始三引号的第一个换行不计入内容。
	if p.peek() == '\r' {
		p.next()
	}
	if p.peek() == '\n' {
		p.next()
	}
	var b strings.Builder
	for {
		if p.eof() {
			return "", p.errf("多行字符串没有结束的三引号")
		}
		// 遇到结束三引号即关闭；内容里的引号用 \" 转义（字面多行字符串则不能以引号结尾）。
		if p.peek() == q && p.peekAt(1) == q && p.peekAt(2) == q {
			p.next()
			p.next()
			p.next()
			return b.String(), nil
		}
		c := p.next()
		if q == '"' && c == '\\' {
			r, err := p.escape()
			if err != nil {
				return "", err
			}
			if r != escLineEnd {
				b.WriteRune(r)
			}
			continue
		}
		b.WriteRune(c)
	}
}

func (p *tomlParser) array() (tomlValue, error) {
	p.next() // '['
	out := []tomlValue{}
	for {
		p.skipBlank()
		if p.eof() {
			return nil, p.errf("数组没有结束的 ]")
		}
		if p.peek() == ']' {
			p.next()
			return out, nil
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		p.skipBlank()
		switch p.peek() {
		case ',':
			p.next()
		case ']':
			p.next()
			return out, nil
		default:
			return nil, p.errf("数组元素之间需要逗号")
		}
	}
}

// endOfLine 确认一条语句之后只剩注释或换行。
func (p *tomlParser) endOfLine() error {
	p.skipSpace()
	switch c := p.peek(); c {
	case 0, '\n', '\r':
		return nil
	case '#':
		p.skipLine()
		return nil
	default:
		return p.errf("值或表头之后有多余内容（以 %q 开头）", string(c))
	}
}
