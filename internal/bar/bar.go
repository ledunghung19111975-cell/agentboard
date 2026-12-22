// Package bar 生成 SwiftBar 菜单栏插件的文本：一行与看板同口径的顶栏计数，加按状态划分的三组扁平任务。
// 只生成文本，不调系统；调系统（打开产物、复制任务书）交给 SwiftBar 点击后再执行 agentboard 子命令。
package bar

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"agentboard/internal/board"
	"agentboard/internal/model"
)

// Ops 是 bar 需要的读操作，由 *board.Board 实现；测试时换成假实现。
type Ops interface {
	List(f board.Filter) ([]model.Task, []string, error)
}

// 顶栏文案的颜色。有任务待验收时用醒目的橙，空看板用灰。
const (
	colorAlert = "#ff9500"
	colorIdle  = "#8e8e93"
)

// Render 生成插件全文。zone 为空表示统计全部分区。
func Render(ops Ops, zone string) (string, error) {
	tasks, _, err := ops.List(board.Filter{Zone: zone})
	if err != nil {
		return "", err
	}
	qbin, err := quotedBinary()
	if err != nil {
		return "", err
	}
	var review, doing, todo []model.Task
	for _, t := range tasks {
		switch t.Status {
		case model.StatusReview:
			review = append(review, t)
		case model.StatusDoing:
			doing = append(doing, t)
		default:
			todo = append(todo, t)
		}
	}
	// 顶栏口径与看板一致：待验是唯一要人处理的事，有就亮出来。
	var head string
	switch {
	case len(tasks) == 0:
		head = "看板 0 | color=" + colorIdle
	case len(review) > 0:
		head = fmt.Sprintf("待验 %d · 进行中 %d | color=%s", len(review), len(doing), colorAlert)
	case len(doing) > 0:
		head = fmt.Sprintf("进行中 %d", len(doing))
	default:
		head = fmt.Sprintf("待开始 %d", len(todo))
	}
	var b strings.Builder
	b.WriteString(head + "\n---\n")
	writeGroup(&b, "待验收", review, qbin)
	writeGroup(&b, "进行中", doing, qbin)
	writeGroup(&b, "待开始", todo, qbin)
	b.WriteString("---\n")
	b.WriteString("终端看板：在终端运行 agentboard ui | disabled=true\n")
	b.WriteString("立即刷新 | refresh=true\n")
	return b.String(), nil
}

func writeGroup(b *strings.Builder, title string, tasks []model.Task, qbin string) {
	if len(tasks) == 0 {
		return
	}
	fmt.Fprintf(b, "%s（%d）| disabled=true\n", title, len(tasks))
	for _, t := range tasks {
		b.WriteString(taskLine(t, qbin))
		if t.Status == model.StatusReview {
			b.WriteString(decisionLines(t, qbin))
		}
	}
}

// decisionLines 是待验收任务的处理入口：点击后弹出系统确认框，再调用 agentboard 验收或打回。
// 只有待验收任务会出现这两行；命令只带任务编号这类 ASCII 参数，标题不经命令行传递。
func decisionLines(t model.Task, qbin string) string {
	return fmt.Sprintf("[收] 验收通过 %s | bash=%s param1=accept param2=%s param3=--dialog terminal=false\n", t.ID, qbin, t.ID) +
		fmt.Sprintf("[退] 打回 %s | bash=%s param1=reject param2=%s param3=--dialog terminal=false\n", t.ID, qbin, t.ID)
}

// taskLine 是一行任务：行首前缀写明点击行为，所见即所得，也天然阻断以 -- 开头的标题被 SwiftBar 误解析。
func taskLine(t model.Task, qbin string) string {
	label, params := "[开] ", fmt.Sprintf("bash=%s param1=open param2=%s param3=1 terminal=false", qbin, t.ID)
	if len(t.Artifacts) == 0 {
		label, params = "[复] ", fmt.Sprintf("bash=%s param1=brief param2=%s param3=--copy terminal=false", qbin, t.ID)
	}
	text := t.ID + " " + sanitize(t.Title) + ownerMark(t) + progressMark(t)
	return label + text + " | " + params + "\n"
}

func ownerMark(t model.Task) string {
	if t.Platform != "" {
		return " · " + sanitize(t.Platform)
	}
	switch t.Owner {
	case model.OwnerUser:
		return " · 我"
	case model.OwnerAgent:
		return " · Agent"
	case model.OwnerExtern:
		return " · 外部"
	}
	return ""
}

func progressMark(t model.Task) string {
	done, total := t.Progress()
	if total == 0 {
		return ""
	}
	return fmt.Sprintf(" %d/%d", done, total)
}

// sanitize 清洗进入 SwiftBar 行的文本：控制字符全部去掉，竖线换成全角斜杠（| 是 SwiftBar 的参数分隔符），超长按 rune 截断。
func sanitize(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) { // 含 \r \n \t
			return -1
		}
		if r == '|' {
			return '／'
		}
		return r
	}, s)
	if runes := []rune(s); len(runes) > 36 {
		s = string(runes[:36])
	}
	return s
}

// execPath 返回当前二进制的绝对路径；变量是为了在测试里注入非法路径。
var execPath = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// quotedBinary 返回可直接写进 bash= 的二进制路径；不可用时返回错误，由插件脚本兜底显示。
func quotedBinary() (string, error) {
	bin, err := execPath()
	if err != nil {
		return "", err
	}
	q, ok := quoteParam(bin)
	if !ok {
		return "", fmt.Errorf("二进制路径含 SwiftBar 不支持的字符：%s", bin)
	}
	return q, nil
}

// quoteParam 把值编码成 SwiftBar 的 bash=/param= 取值：拒绝引号、反斜杠、竖线与控制字符，
// 含空格时整体包双引号。第二个返回值为 false 表示该值不可用。
func quoteParam(v string) (string, bool) {
	if v == "" {
		return "", false
	}
	for _, r := range v {
		if r == '"' || r == '\'' || r == '\\' || r == '|' || unicode.IsControl(r) {
			return "", false
		}
	}
	if strings.ContainsAny(v, " ") {
		return `"` + v + `"`, true
	}
	return v, true
}
