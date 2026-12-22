package tui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"agentboard/internal/board"
	"agentboard/internal/model"
	"agentboard/internal/native"
)

// fakeOps 记录看板发起的操作，不碰文件系统。
type fakeOps struct {
	tasks    []model.Task
	accepted []string
	rejected []string
	listArgs []board.Filter
	resolved []string // 每次打开/定位请求的 "编号:序号"
}

func (f *fakeOps) List(fl board.Filter) ([]model.Task, []string, error) {
	f.listArgs = append(f.listArgs, fl)
	var out []model.Task
	for _, t := range f.tasks {
		if fl.Zone != "" && t.Zone != fl.Zone {
			continue
		}
		out = append(out, t)
	}
	return out, nil, nil
}

func (f *fakeOps) Get(id string) (*model.Task, string, error) {
	for i := range f.tasks {
		if f.tasks[i].ID == id {
			return &f.tasks[i], "sha-" + id, nil
		}
	}
	return nil, "", model.E(model.CodeTaskNotFound, "任务 %s 不存在", id)
}

// ResolveArtifact 与真实实现同口径：序号 1-based，越界返回业务错误，路径原样返回（夹具里存的就是绝对路径）。
func (f *fakeOps) ResolveArtifact(id string, index int) (string, error) {
	f.resolved = append(f.resolved, id+":"+string(rune('0'+index)))
	t, _, err := f.Get(id)
	if err != nil {
		return "", err
	}
	if index < 1 || index > len(t.Artifacts) {
		return "", model.E(model.CodeInvalidField, "任务 %s 只有 %d 个产物，没有第 %d 个", id, len(t.Artifacts), index)
	}
	return filepath.Join(t.ProjectDir, t.Artifacts[index-1]), nil
}

func (f *fakeOps) Accept(id, sha string) error {
	if _, cur, err := f.Get(id); err != nil {
		return err
	} else if cur != sha {
		return model.E(model.CodeStaleSHA256, "任务 %s 已被修改", id)
	}
	f.accepted = append(f.accepted, id)
	for i := range f.tasks {
		if f.tasks[i].ID == id {
			f.tasks = append(f.tasks[:i], f.tasks[i+1:]...)
			break
		}
	}
	return nil
}

func (f *fakeOps) Reject(id, sha, reason string) error {
	if _, _, err := f.Get(id); err != nil {
		return err
	}
	f.rejected = append(f.rejected, id+"："+reason)
	for i := range f.tasks {
		if f.tasks[i].ID == id {
			f.tasks[i].Status = model.StatusDoing
			f.tasks[i].Owner = model.OwnerAgent
		}
	}
	return nil
}

func mkTask(id, title string, status model.Status, zone string) model.Task {
	return model.Task{
		ID: id, Title: title, Status: status, Zone: zone,
		Owner: model.OwnerUser, Platform: "Codex", ProjectDir: "/projects/" + zone,
		Checklist: []model.CheckItem{{Text: "条款一", Checked: true}, {Text: "条款二"}},
		Artifacts: []string{"docs/报告 最终.md", "outputs/结果 表格.xlsx"},
		Goal:      "目标正文",
		Next:      "下一步内容",
		ReviewLog: []string{"- 2026-12-20 09:00 [Codex 提交待验收] 完成"},
	}
}

// sampleOps 覆盖四个泳道、两个分区。
func sampleOps() *fakeOps {
	return &fakeOps{tasks: []model.Task{
		mkTask("T-001", "待开始的活", model.StatusTodo, "personal"),
		mkTask("T-002", "进行中的活", model.StatusDoing, "personal"),
		mkTask("T-003", "进行中的第二件", model.StatusDoing, "work"),
		mkTask("T-004", "待验收的活", model.StatusReview, "work"),
		mkTask("T-005", "暂停的活", model.StatusPaused, "personal"),
	}}
}

func key(name string) tea.KeyMsg {
	switch name {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEscape}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(name)}
}

func asModel(t *testing.T, tm tea.Model) Model {
	t.Helper()
	m, ok := tm.(Model)
	if !ok {
		t.Fatalf("Update 返回的不是 Model：%T", tm)
	}
	return m
}

// feed 把一条消息交给模型，返回更新后的模型与随之产生的命令。
func feed(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	tm, cmd := m.Update(msg)
	return asModel(t, tm), cmd
}

// loaded 建好模型、设定终端尺寸并完成首次加载；系统调用同时换成只记录不执行。
func loaded(t *testing.T, ops *fakeOps, w, h int) Model {
	t.Helper()
	fakeNative(t)
	m := New(ops, []string{"personal", "work"})
	m.width, m.height = w, h
	m, _ = feed(t, m, m.Init()())
	return m
}

// press 依次按键，返回最后的模型与最后一条命令。
func press(t *testing.T, m Model, keys ...string) (Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		m, cmd = feed(t, m, key(k))
	}
	return m, cmd
}

// settle 执行命令并把结果喂回模型，直到不再产生新命令。
func settle(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for i := 0; cmd != nil; i++ {
		if i > 4 {
			t.Fatal("命令链过长，可能在循环")
		}
		m, cmd = feed(t, m, cmd())
	}
	return m
}

func currentID(m Model) string {
	cur, ok := m.current()
	if !ok {
		return ""
	}
	return cur.ID
}

// nativeCalls 记录看板发起的系统调用；fakeNative 把复制、打开、定位换成只记录不执行。
// 看板测试默认都经 loaded 装上它，任何用例都不会真的弹出应用或改写剪贴板。
type nativeCalls struct {
	copied   []string
	opened   []string
	revealed []string
	fail     error // 非空时打开与定位返回这个错误
}

// currentNative 是当前装着的记录器；同一测试里重复调用 fakeNative 复用它。
var currentNative *nativeCalls

func fakeNative(t *testing.T) *nativeCalls {
	t.Helper()
	if currentNative != nil {
		return currentNative
	}
	c := &nativeCalls{}
	currentNative = c
	copyBrief = func(text string) error { c.copied = append(c.copied, text); return nil }
	openArtifact = func(path string) error { c.opened = append(c.opened, path); return c.fail }
	revealArtifact = func(path string) error { c.revealed = append(c.revealed, path); return c.fail }
	t.Cleanup(func() {
		copyBrief, openArtifact, revealArtifact = native.Copy, native.Open, native.Reveal
		currentNative = nil
	})
	return c
}

// 复制任务书、打开与定位产物都经变量调用系统能力，传的是解析后的完整路径；失败时显示原因。
func TestCopyAndOpenArtifacts(t *testing.T) {
	c := fakeNative(t)
	ops := sampleOps()
	m := loaded(t, ops, 120, 40)
	m, _ = press(t, m, "l", "l") // 待验收的 T-004，带两个产物
	first, second := "/projects/work/docs/报告 最终.md", "/projects/work/outputs/结果 表格.xlsx"

	m, cmd := press(t, m, "c")
	m = settle(t, m, cmd)
	if len(c.copied) != 1 || !strings.Contains(c.copied[0], "【任务书】T-004") || !strings.Contains(m.status, "已复制 T-004 的任务书") {
		t.Fatalf("c 应复制 T-004 的任务书并提示：%q status=%q", c.copied, m.status)
	}
	// 看板里 o 与 f 都作用于第一个产物。
	m, cmd = press(t, m, "o")
	m = settle(t, m, cmd)
	m, cmd = press(t, m, "f")
	m = settle(t, m, cmd)
	if len(c.opened) != 1 || c.opened[0] != first || len(c.revealed) != 1 || c.revealed[0] != first {
		t.Fatalf("o 与 f 应作用于第一个产物：opened=%q revealed=%q", c.opened, c.revealed)
	}
	if !strings.Contains(m.status, "已在文件管理器定位 "+first) {
		t.Errorf("定位成功后应说明是定位而不是打开：%q", m.status)
	}
	// 详情里 Enter 打开所选产物，j 移到第二个。
	m, _ = press(t, m, "enter")
	m, cmd = press(t, m, "enter")
	m = settle(t, m, cmd)
	m, cmd = press(t, m, "j", "o")
	m = settle(t, m, cmd)
	if !strings.Contains(m.status, "已打开 "+second) {
		t.Errorf("打开成功后应提示打开了哪个产物：%q", m.status)
	}
	m, cmd = press(t, m, "f")
	m = settle(t, m, cmd)
	if got := c.opened[1:]; len(got) != 2 || got[0] != first || got[1] != second || c.revealed[len(c.revealed)-1] != second {
		t.Fatalf("详情里的打开与定位应跟随所选产物：opened=%q revealed=%q", c.opened, c.revealed)
	}
	if !strings.Contains(m.status, "已在文件管理器定位 "+second) {
		t.Errorf("定位成功后应说明定位了哪个产物：%q", m.status)
	}
	wantSeq := []string{"T-004:1", "T-004:1", "T-004:1", "T-004:2", "T-004:2"} // 看板 o/f、详情 Enter 对第一个，详情 j 后 o/f 对第二个（内部 0-based 已 +1）
	if strings.Join(ops.resolved, " ") != strings.Join(wantSeq, " ") {
		t.Errorf("ResolveArtifact 应收到 1-based 序号 %v，实际 %v", wantSeq, ops.resolved)
	}

	c.fail = errors.New("执行 open: exit status 1")
	m, cmd = press(t, m, "o")
	m = settle(t, m, cmd)
	if m.mode != modeDetail || !strings.Contains(m.View(), "执行 open: exit status 1") {
		t.Errorf("系统调用失败应留在详情并显示原因：mode=%v\n%s", m.mode, m.View())
	}
}

func TestNavigation(t *testing.T) {
	m := loaded(t, sampleOps(), 120, 40)
	steps := []struct {
		keys []string
		want string
	}{
		{[]string{"j"}, "T-001"},                // 只有一张卡，停在原处
		{[]string{"l"}, "T-002"},                // 进行中
		{[]string{"j"}, "T-003"},                // 第二张
		{[]string{"j"}, "T-003"},                // 到底后停住
		{[]string{"k"}, "T-002"},                // 回到第一张
		{[]string{"right", "k", "up"}, "T-004"}, // 待验收只有一张，k 与 up 不越界
		{[]string{"left"}, "T-002"},             // 方向键与 h/l 等价
		{[]string{"h", "h"}, "T-005"},           // 回到待分派，再绕到最后一列
		{[]string{"down"}, "T-005"},             // 最后一列也只有一张
	}
	for _, step := range steps {
		var cmd tea.Cmd
		m, cmd = press(t, m, step.keys...)
		if cmd != nil {
			t.Errorf("按 %v 不该触发命令", step.keys)
		}
		if got := currentID(m); got != step.want {
			t.Errorf("按 %v 后应选中 %q，实际 %q", step.keys, step.want, got)
		}
	}
}

func TestEmptyColumn(t *testing.T) {
	solo := &fakeOps{tasks: []model.Task{mkTask("T-001", "唯一的活", model.StatusTodo, "personal")}}
	m := loaded(t, solo, 120, 40)
	m, _ = press(t, m, "l")
	if _, ok := m.current(); ok {
		t.Error("空泳道不该有选中任务")
	}
	m, cmd := press(t, m, "enter", "j", "a", "r")
	if m.mode != modeBoard || cmd != nil {
		t.Errorf("空泳道上不应进入详情或触发命令：mode=%v cmd=%v", m.mode, cmd)
	}
	if view := m.View(); !strings.Contains(view, "（空）") {
		t.Errorf("空泳道应有占位：\n%s", view)
	}
	// 任务被全部移走后，光标不应指向不存在的卡片。
	solo.tasks = nil
	m, _ = feed(t, m, m.loadCmd())
	if m.row != 0 {
		t.Errorf("列表清空后光标应归零，实际 row=%d", m.row)
	}
	_ = m.View()
}

func TestZoneSwitchClearsSelection(t *testing.T) {
	ops := sampleOps()
	m := loaded(t, ops, 120, 40)
	m, _ = press(t, m, "l", "j")
	m, cmd := press(t, m, "z")
	if m.zoneIdx != 1 || m.col != 0 || m.row != 0 || m.tasks != nil {
		t.Errorf("切区应清掉选中态与旧列表：zone=%d col=%d row=%d tasks=%d", m.zoneIdx, m.col, m.row, len(m.tasks))
	}
	if cmd == nil {
		t.Fatal("切区后应重新加载")
	}
	m = settle(t, m, cmd)
	if m.zoneIdx != 1 || len(m.tasks) != 3 {
		t.Errorf("personal 分区应有 3 张卡：zone=%d tasks=%d", m.zoneIdx, len(m.tasks))
	}
	if n := len(ops.listArgs); n == 0 || ops.listArgs[n-1].Zone != "personal" || !ops.listArgs[n-1].IncludePaused {
		t.Errorf("应带分区条件重新加载：%+v", ops.listArgs)
	}
	// 宽终端下 Tab 等同于切区，依次经过 work 回到全部。
	m, cmd = press(t, m, "tab")
	m = settle(t, m, cmd)
	if m.zoneIdx != 2 || len(m.tasks) != 2 {
		t.Errorf("应切到 work 并有 2 张卡：zone=%d tasks=%d", m.zoneIdx, len(m.tasks))
	}
	m, cmd = press(t, m, "tab")
	m = settle(t, m, cmd)
	if m.zoneIdx != 0 || len(m.tasks) != 5 {
		t.Errorf("应回到全部并有 5 张卡：zone=%d tasks=%d", m.zoneIdx, len(m.tasks))
	}
}

// 终端会把同一次读到的连续字符合成一条消息（快速连按、按住重复、输入法一次上屏、粘贴），
// 不能因为字符串对不上单键就整组丢掉。
func TestGroupedRunes(t *testing.T) {
	ops := sampleOps()
	m := loaded(t, ops, 120, 40)
	m, _ = press(t, m, "l")
	m, cmd := press(t, m, "hh")
	if got := currentID(m); got != "T-005" || cmd != nil {
		t.Fatalf("成组的 hh 应当作两次左移：%q cmd=%v", got, cmd)
	}
	m, _ = press(t, m, "ljl")
	if got := currentID(m); got != "T-002" {
		t.Fatalf("成组的 ljl 应当作三次移动：%q", got)
	}

	// 一组字符不能跨界面：进了帮助或确认，余下的字符丢弃。
	m, _ = press(t, m, "l")
	m, cmd = press(t, m, "?q")
	if m.mode != modeHelp || cmd != nil {
		t.Fatalf("成组的 ?q 只应打开帮助，不能接着退出：mode=%v cmd=%v", m.mode, cmd)
	}
	m, cmd = press(t, m, "hq")
	if m.mode != modeBoard || cmd != nil {
		t.Fatalf("帮助里成组的 hq 只应关闭帮助：mode=%v cmd=%v", m.mode, cmd)
	}
	m, cmd = press(t, m, "ay")
	if m.mode != modeConfirmAccept || cmd != nil || len(ops.accepted) != 0 {
		t.Fatalf("成组的 ay 只应进入确认，不能直接归档：mode=%v cmd=%v accepted=%v", m.mode, cmd, ops.accepted)
	}

	// 粘贴的文字不是按键：看板里不触发任何操作，原因输入里整段照收。
	paste := func(text string) tea.KeyMsg {
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true}
	}
	m, cmd = feed(t, m, paste("n"))
	m, cmd = feed(t, m, paste("cq?hh"))
	if m.mode != modeBoard || cmd != nil || m.col != 2 {
		t.Fatalf("粘贴内容不该触发按键：mode=%v cmd=%v col=%d", m.mode, cmd, m.col)
	}
	m, _ = press(t, m, "r")
	m, _ = feed(t, m, paste("缺 核心 指标"))
	if m.mode != modeReject || m.input != "缺 核心 指标" {
		t.Fatalf("粘贴的原因应整段收下：mode=%v input=%q", m.mode, m.input)
	}
}

func TestAcceptFlow(t *testing.T) {
	ops := sampleOps()
	m := loaded(t, ops, 120, 40)

	m, cmd := press(t, m, "a")
	if m.mode != modeBoard || cmd != nil {
		t.Fatalf("非待验收任务不能验收：mode=%v", m.mode)
	}
	m, _ = press(t, m, "l", "l")
	m, cmd = press(t, m, "a")
	if m.mode != modeConfirmAccept || cmd != nil {
		t.Fatalf("按 a 应进入确认而不是直接归档：mode=%v cmd=%v", m.mode, cmd)
	}
	if view := m.View(); !strings.Contains(view, "验收通过并归档 T-004？按 y 确认") {
		t.Errorf("确认界面应写明任务与按键：\n%s", view)
	}
	m, cmd = press(t, m, "n")
	if m.mode != modeBoard || cmd != nil || len(ops.accepted) != 0 {
		t.Fatalf("按其他键应取消：mode=%v accepted=%v", m.mode, ops.accepted)
	}

	m, cmd = press(t, m, "a", "y")
	if !m.busy || cmd == nil || len(ops.accepted) != 0 {
		t.Fatalf("按 y 应发起后台验收：busy=%v cmd=%v accepted=%v", m.busy, cmd, ops.accepted)
	}
	m = settle(t, m, cmd)
	if len(ops.accepted) != 1 || ops.accepted[0] != "T-004" {
		t.Fatalf("应恰好归档 T-004：%v", ops.accepted)
	}
	if m.busy || !strings.Contains(m.status, "已验收通过并归档 T-004") {
		t.Errorf("成功后应提示并结束忙碌：busy=%v status=%q", m.busy, m.status)
	}
	if len(m.cards(2)) != 0 {
		t.Errorf("归档后待验收泳道应清空，实际 %d 张", len(m.cards(2)))
	}

	t.Run("在详情页验收后回到看板", func(t *testing.T) {
		ops := sampleOps()
		m := loaded(t, ops, 120, 40)
		m, _ = press(t, m, "l", "l", "enter")
		if m.mode != modeDetail {
			t.Fatalf("应进入详情：%v", m.mode)
		}
		m, cmd := press(t, m, "a")
		if m.mode != modeConfirmAccept || m.back != modeDetail {
			t.Fatalf("应从详情进入确认：mode=%v back=%v", m.mode, m.back)
		}
		m, cmd = press(t, m, "Y")
		m = settle(t, m, cmd)
		if m.mode != modeBoard || len(ops.accepted) != 1 {
			t.Errorf("任务归档后应回到看板：mode=%v accepted=%v", m.mode, ops.accepted)
		}
	})

	t.Run("操作失败时显示原因", func(t *testing.T) {
		ops := sampleOps()
		m := loaded(t, ops, 120, 40)
		m, _ = press(t, m, "l", "l")
		m, cmd := press(t, m, "a", "y")
		ops.tasks = ops.tasks[:3] // 命令执行前，任务已被别的会话归档。
		m = settle(t, m, cmd)
		if len(ops.accepted) != 0 || m.busy || m.mode != modeBoard {
			t.Fatalf("失败后不应归档，且应结束忙碌并回到看板：accepted=%v busy=%v mode=%v", ops.accepted, m.busy, m.mode)
		}
		if !strings.Contains(m.View(), "任务 T-004 不存在") {
			t.Errorf("应显示失败原因：\n%s", m.View())
		}
	})
}

func TestRejectFlow(t *testing.T) {
	ops := sampleOps()
	m := loaded(t, ops, 120, 40)

	m, cmd := press(t, m, "r")
	if m.mode != modeBoard || cmd != nil {
		t.Fatalf("非待验收任务不能打回：%v", m.mode)
	}
	m, _ = press(t, m, "l", "l", "r")
	if m.mode != modeReject || m.input != "" {
		t.Fatalf("按 r 应进入原因输入：mode=%v input=%q", m.mode, m.input)
	}
	m, cmd = press(t, m, "enter")
	if m.mode != modeReject || cmd != nil || m.input != "" {
		t.Fatalf("空原因不应提交：mode=%v cmd=%v input=%q", m.mode, cmd, m.input)
	}
	// 只有空白的原因为同样不算填了。
	m, cmd = press(t, m, "space", "tab", "enter")
	if m.mode != modeReject || cmd != nil {
		t.Fatalf("纯空白原因不应提交：mode=%v cmd=%v input=%q", m.mode, cmd, m.input)
	}
	m, _ = press(t, m, "backspace", "backspace")
	if m.input != "" {
		t.Fatalf("退格应清掉空白：%q", m.input)
	}
	// 中文逐字输入，空格与退格正常。
	m, _ = press(t, m, "核", "心", "space", "指", "标", "backspace", "未抽查")
	if m.input != "核心 指未抽查" {
		t.Fatalf("输入内容不符：%q", m.input)
	}
	if view := m.View(); !strings.Contains(view, "打回原因（Enter 提交，Esc 取消）：核心 指未抽查") {
		t.Errorf("应显示正在输入的原因：\n%s", view)
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeBoard || m.input != "" || len(ops.rejected) != 0 {
		t.Fatalf("Esc 应放弃输入：mode=%v input=%q rejected=%v", m.mode, m.input, ops.rejected)
	}

	m, _ = press(t, m, "r")
	m, cmd = press(t, m, "核", "心", "space", "指", "标", "未抽查", "enter")
	if cmd == nil || len(ops.rejected) != 0 {
		t.Fatalf("Enter 应发起打回：cmd=%v rejected=%v", cmd, ops.rejected)
	}
	m = settle(t, m, cmd)
	if len(ops.rejected) != 1 || ops.rejected[0] != "T-004：核心 指标未抽查" {
		t.Errorf("应带原因打回 T-004：%v", ops.rejected)
	}
	if !strings.Contains(m.status, "已打回 T-004") || len(m.cards(2)) != 0 {
		t.Errorf("打回后应提示且待验收泳道清空：status=%q 剩余=%d", m.status, len(m.cards(2)))
	}
}

func TestDetailView(t *testing.T) {
	m := loaded(t, sampleOps(), 120, 40)
	m, _ = press(t, m, "l", "l", "enter")
	if m.mode != modeDetail {
		t.Fatalf("应进入详情：%v", m.mode)
	}
	view := m.View()
	for _, want := range []string{
		"T-004  待验收的活", "状态：待验收", "责任方：用户", "平台：Codex", "进度 1/2",
		"/projects/work（分区 work）", "下一步：下一步内容", "目标正文",
		"☑ 1. 条款一", "☐ 2. 条款二",
		"› 1. docs/报告 最终.md", "  2. outputs/结果 表格.xlsx",
		"验收与打回记录", "[Codex 提交待验收] 完成",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("详情缺少 %q：\n%s", want, view)
		}
	}
	// 产物间循环移动。
	steps := []struct {
		keys []string
		want int
	}{
		{[]string{"j"}, 1}, {[]string{"j"}, 0}, {[]string{"tab"}, 1},
		{[]string{"k"}, 0}, {[]string{"shift+tab"}, 1}, {[]string{"down"}, 0}, {[]string{"up"}, 1},
	}
	for _, step := range steps {
		m, _ = press(t, m, step.keys...)
		if m.artIdx != step.want {
			t.Errorf("按 %v 后产物光标应为 %d，实际 %d", step.keys, step.want, m.artIdx)
		}
	}
	m, _ = press(t, m, "q")
	if m.mode != modeBoard {
		t.Errorf("q 应返回看板：%v", m.mode)
	}
	m, _ = press(t, m, "enter", "esc")
	if m.mode != modeBoard {
		t.Errorf("Esc 应返回看板：%v", m.mode)
	}
}

// 任何界面在任何常见终端尺寸下都不该有超出终端宽度的行。
func TestViewsFitTerminal(t *testing.T) {
	sizes := [][2]int{{120, 40}, {100, 24}, {80, 20}, {60, 12}, {40, 8}}
	for _, size := range sizes {
		m := loaded(t, sampleOps(), size[0], size[1])
		views := map[string]string{}
		views["看板"] = m.View()
		detail, _ := press(t, m, "l", "l", "enter")
		views["详情"] = detail.View()
		confirm, _ := press(t, detail, "a")
		views["确认"] = confirm.View()
		reject, _ := press(t, m, "l", "l", "r")
		reject, _ = press(t, reject, "原因")
		views["打回输入"] = reject.View()
		help, _ := press(t, m, "?")
		views["帮助"] = help.View()
		for name, view := range views {
			for i, line := range strings.Split(view, "\n") {
				if w := lipgloss.Width(line); w > size[0] {
					t.Errorf("%dx%d 的%s视图第 %d 行宽 %d 超出终端：\n%s", size[0], size[1], name, i+1, w, view)
					break
				}
			}
		}
	}
}

func TestWideAndNarrowLayout(t *testing.T) {
	wide := loaded(t, sampleOps(), 120, 40)
	if !wide.wide() {
		t.Fatal("120 列应显示四列")
	}
	view := wide.View()
	for _, want := range []string{"待分派 1", "进行中 2", "待验收 1", "已暂停 1", "T-004 待验收的活",
		"█░ 1/2", "产物 2", "待验 1 · 在办 2", "全部", "personal", "work"} {
		if !strings.Contains(view, want) {
			t.Errorf("宽版面缺少 %q：\n%s", want, view)
		}
	}
	// 四个泳道标题应在同一行，说明四列并排。
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "待分派 1") {
			for _, title := range []string{"进行中 2", "待验收 1", "已暂停 1"} {
				if !strings.Contains(line, title) {
					t.Errorf("泳道标题应并排，同一行缺少 %q：%q", title, line)
				}
			}
		}
	}

	narrow := loaded(t, sampleOps(), 80, 40)
	if narrow.wide() {
		t.Fatal("80 列放不下四列，应退化为单列")
	}
	view = narrow.View()
	if strings.Contains(view, "T-004 待验收的活") || strings.Contains(view, "T-002 进行中的活") {
		t.Errorf("窄版面一次只显示当前泳道：\n%s", view)
	}
	for _, want := range []string{"T-001 待开始的活", "待分派 1", "进行中 2", "待验收 1", "已暂停 1"} {
		if !strings.Contains(view, want) {
			t.Errorf("窄版面缺少 %q：\n%s", want, view)
		}
	}
	// 窄终端下 Tab 切泳道，分区仍用 z。
	narrow, cmd := press(t, narrow, "tab")
	if cmd != nil || narrow.col != 1 || narrow.zoneIdx != 0 {
		t.Fatalf("Tab 应切泳道而不是切区：col=%d zone=%d", narrow.col, narrow.zoneIdx)
	}
	if view := narrow.View(); !strings.Contains(view, "T-002 进行中的活") {
		t.Errorf("切到进行中后应显示该泳道：\n%s", view)
	}
	narrow, cmd = press(t, narrow, "z")
	narrow = settle(t, narrow, cmd)
	if narrow.zoneIdx != 1 || narrow.col != 0 {
		t.Errorf("z 应切区并复位泳道：zone=%d col=%d", narrow.zoneIdx, narrow.col)
	}
}

func TestHelpAndLoadErrors(t *testing.T) {
	ops := sampleOps()
	m := loaded(t, ops, 120, 40)
	m, _ = press(t, m, "?")
	if m.mode != modeHelp || !strings.Contains(m.View(), "AgentBoard 帮助") {
		t.Fatalf("? 应打开帮助：%v", m.mode)
	}
	m, _ = press(t, m, "esc")
	if m.mode != modeBoard {
		t.Errorf("Esc 应关闭帮助：%v", m.mode)
	}

	m, _ = feed(t, m, loadedMsg{err: errors.New("数据目录被占用")})
	if !strings.Contains(m.View(), "数据目录被占用") {
		t.Errorf("加载失败应显示原因：\n%s", m.View())
	}
	m, _ = feed(t, m, loadedMsg{tasks: ops.tasks, warnings: []string{"T-009.md 无法读取"}})
	if m.err != "" || !strings.Contains(m.View(), "T-009.md 无法读取") {
		t.Errorf("恢复后应清除错误并显示告警：err=%q\n%s", m.err, m.View())
	}

	// 还不知道终端尺寸时给出加载提示，不崩。
	fresh := New(ops, nil)
	if len(fresh.zones) != 1 || fresh.zones[0] != allZones {
		t.Errorf("没有分区时应自动补上「全部」：%v", fresh.zones)
	}
	if view := fresh.View(); view != "正在加载看板…" {
		t.Errorf("尺寸未知时的视图不符：%q", view)
	}
	if _, cmd := press(t, m, "ctrl+c"); cmd == nil {
		t.Error("Ctrl+C 应退出")
	}
}
