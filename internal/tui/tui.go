// Package tui 是最小四列终端看板：浏览泳道、看清单与产物、复制任务书、验收通过与打回。
// 需要写数据时经 Ops 调用 board，界面本身不碰文件。
package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"agentboard/internal/board"
	"agentboard/internal/model"
	"agentboard/internal/native"
)

// Ops 是看板用到的操作，由 *board.Board 实现；测试时换成假实现。
type Ops interface {
	List(f board.Filter) ([]model.Task, []string, error)
	Get(id string) (*model.Task, string, error)
	ResolveArtifact(id string, index int) (string, error)
	Accept(id, expectedSHA string) error
	Reject(id, expectedSHA, reason string) error
}

// 系统能力经变量调用，测试换成只记录不执行的实现，免得单元测试真的弹出应用或改写剪贴板。
var (
	copyBrief      = native.Copy
	openArtifact   = native.Open
	revealArtifact = native.Reveal
)

type mode int

const (
	modeBoard mode = iota
	modeDetail
	modeConfirmAccept
	modeReject
	modeHelp
)

// 四列泳道用数组声明，len 才是常量，可供下面的版面常量引用。
var (
	columns      = [...]model.Status{model.StatusTodo, model.StatusDoing, model.StatusReview, model.StatusPaused}
	columnTitles = [...]string{"待分派", "进行中", "待验收", "已暂停"}
)

// 版面尺寸。窄于 minWideWidth 时四列放不下，退化为一次只显示一列。
const (
	minColWidth  = 22
	colGap       = 3
	minWideWidth = minColWidth*len(columns) + colGap*(len(columns)-1) + 2
	cardHeight   = 4 // 三行内容加一行间隔
	chromeLines  = 7 // 表头、空行、列标题、溢出行与底部两行占用的行数
	allZones     = "全部"
)

var (
	titleStyle    = lipgloss.NewStyle().Bold(true)
	tabStyle      = lipgloss.NewStyle().Faint(true)
	activeTab     = lipgloss.NewStyle().Bold(true).Underline(true)
	mutedStyle    = lipgloss.NewStyle().Faint(true)
	selectedStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")).Background(lipgloss.Color("7"))
	reviewStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("5"))
	badStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	pointerStyle  = lipgloss.NewStyle().Bold(true)
)

// helpItem 是帮助里的一条：按键与说明。
type helpItem struct{ keys, desc string }

// helpSections 是帮助内容。每行一到两条；终端放不下时先拆成一条一行，再窄就按键与说明上下排。
var helpSections = []struct {
	title string
	rows  [][]helpItem
}{
	{"看板", [][]helpItem{
		{{"h / l 或 ← →", "切换泳道"}, {"j / k 或 ↑ ↓", "选择任务"}},
		{{"Tab", "切换分区（窄终端下切换泳道，分区用 z）"}},
		{{"z", "切换分区，切区会清掉旧的选中状态"}},
		{{"Enter", "查看任务详情"}, {"R", "重新读取"}},
		{{"c", "复制标准化任务书（贴给任意平台的 Agent）"}},
		{{"o", "用默认应用打开第一个产物"}},
		{{"f", "在访达里定位第一个产物"}},
		{{"a", "验收通过并归档（仅待验收，需再按 y 确认）"}},
		{{"r", "填写原因打回重做（仅待验收）"}},
		{{"?", "帮助"}, {"q / Ctrl+C", "退出"}},
	}},
	{"详情", [][]helpItem{
		{{"j / k", "在产物间移动"}, {"o / f", "打开或定位所选产物"}},
		{{"Enter", "打开所选产物"}, {"Esc", "返回看板"}},
	}},
}

const helpKeyWidth = 14 // 按键列宽度，最长的按键是「h / l 或 ← →」

// helpText 按终端宽度挑最紧凑又放得下的一种排法；都放不下时上下排，过长的行由 fit 截断。
// 不用 lipgloss 的 Width() 折行，原因见 fit。
func helpText(w int) string {
	// 成对条目的第一列说明定宽，好让第二列对齐；单独成行的长说明不占位。
	pairDesc := 0
	for _, sec := range helpSections {
		for _, row := range sec.rows {
			if len(row) == 2 {
				pairDesc = max(pairDesc, lipgloss.Width(row[0].desc))
			}
		}
	}
	title := titleStyle.Render(" AgentBoard 帮助")
	paired, single, stacked := []string{title}, []string{title}, []string{title}
	for _, sec := range helpSections {
		paired = append(paired, "", " "+sec.title)
		single = append(single, "", " "+sec.title)
		stacked = append(stacked, "", " "+sec.title)
		for _, row := range sec.rows {
			line := "   " + fit(row[0].keys, helpKeyWidth) + " " + row[0].desc
			if len(row) == 2 {
				line = "   " + fit(row[0].keys, helpKeyWidth) + " " + fit(row[0].desc, pairDesc) +
					" " + fit(row[1].keys, helpKeyWidth) + " " + row[1].desc
			}
			paired = append(paired, line)
			for _, it := range row {
				single = append(single, "   "+fit(it.keys, helpKeyWidth)+" "+it.desc)
				stacked = append(stacked, "   "+it.keys, "     "+it.desc)
			}
		}
	}
	for _, lines := range [][]string{paired, single, stacked} {
		if text := strings.Join(lines, "\n"); lipgloss.Width(text) <= w {
			return text
		}
	}
	for i, line := range stacked {
		stacked[i] = fit(line, w)
	}
	return strings.Join(stacked, "\n")
}

type Model struct {
	ops     Ops
	zones   []string // 首项固定为「全部」
	zoneIdx int

	tasks    []model.Task
	warnings []string

	col, row int
	top      int // 当前泳道的滚动起点
	width    int
	height   int

	mode    mode
	back    mode // 确认或输入结束后回到的界面
	input   string
	artIdx  int
	helpTop int // 帮助高过屏幕时的滚动起点

	busy bool
	// status 是最近一次成功操作的提示。
	status string
	// err 是最近一次失败操作的原因，留到下一次操作才清除；
	// 失败后的重新加载不能把它冲掉，否则用户看不到为什么失败。
	err string
	// loadErr 是最近一次读取任务失败的原因，读取成功即清除。
	loadErr string
}

type loadedMsg struct {
	tasks    []model.Task
	warnings []string
	err      error
}

// doneMsg 是一次后台操作的结果；reload 为 true 时重新读取任务。
type doneMsg struct {
	note   string
	err    error
	reload bool
}

// New 建看板模型。zones 是分区名，首个「全部」会自动补上。
func New(ops Ops, zones []string) Model {
	if len(zones) == 0 || zones[0] != allZones {
		zones = append([]string{allZones}, zones...)
	}
	return Model{ops: ops, zones: zones}
}

// Run 启动看板，退出时恢复终端。
func Run(ops Ops, zones []string) error {
	p := tea.NewProgram(New(ops, zones), tea.WithAltScreen())
	_, err := p.Run()
	return err
}

func (m Model) Init() tea.Cmd { return m.loadCmd() }

func (m Model) filter() board.Filter {
	f := board.Filter{IncludePaused: true}
	if m.zoneIdx > 0 && m.zoneIdx < len(m.zones) {
		f.Zone = m.zones[m.zoneIdx]
	}
	return f
}

func (m Model) loadCmd() tea.Cmd {
	ops, f := m.ops, m.filter()
	return func() tea.Msg {
		tasks, warnings, err := ops.List(f)
		return loadedMsg{tasks: tasks, warnings: warnings, err: err}
	}
}

// opCmd 在后台执行一次写操作：fn 返回被操作的任务编号，成功后用 note 加编号作为提示并重新读取。
func opCmd(ops Ops, note string, fn func(Ops) (string, error)) tea.Cmd {
	return func() tea.Msg {
		id, err := fn(ops)
		if err != nil {
			return doneMsg{err: err, reload: true}
		}
		return doneMsg{note: note + id, reload: true}
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case loadedMsg:
		if msg.err != nil {
			m.loadErr = msg.err.Error()
			return m, nil
		}
		m.tasks, m.warnings, m.loadErr = msg.tasks, msg.warnings, ""
		m.clampCursor()
		// 正在看的那张卡被归档或移走后，退回看板。
		if _, ok := m.current(); !ok && m.mode == modeDetail {
			m.mode = modeBoard
		}
		return m, nil
	case doneMsg:
		m.busy = false
		if msg.err != nil {
			m.err, m.status = msg.err.Error(), ""
		} else {
			m.status, m.err = msg.note, ""
		}
		if msg.reload {
			return m, m.loadCmd()
		}
		return m, nil
	case tea.KeyMsg:
		return m.onKey(msg)
	}
	return m, nil
}

// onKey 处理一次按键。终端会把同一次读到的连续字符合成一条消息（快速连按、按住重复、
// 输入法一次上屏），逐键比较字符串会整组匹配失败。填写原因时整组照收；
// 其余界面拆成单个字符依次处理，界面一变就丢弃余下的，避免一组字符跨界面误触。
// 带粘贴标记的内容保持原样：粘贴的文字不该触发快捷键。
func (m Model) onKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Paste || msg.Type != tea.KeyRunes || msg.Alt || len(msg.Runes) < 2 || m.mode == modeReject {
		return m.oneKey(msg)
	}
	var cmds []tea.Cmd
	for _, r := range msg.Runes {
		from := m.mode
		next, cmd := m.oneKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(Model)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
		if m.mode != from {
			break
		}
	}
	return m, tea.Batch(cmds...)
}

func (m Model) oneKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if key == "?" && m.mode != modeReject {
		if m.mode == modeHelp {
			m.mode = modeBoard
		} else {
			m.mode, m.helpTop = modeHelp, 0
		}
		return m, nil
	}
	switch m.mode {
	case modeHelp:
		switch key {
		case "esc", "enter", "q":
			m.mode = modeBoard
		case "j", "down":
			m.helpTop++
		case "k", "up":
			if m.helpTop > 0 {
				m.helpTop--
			}
		}
		return m, nil
	case modeBoard:
		return m.boardKey(msg)
	case modeDetail:
		return m.detailKey(msg)
	case modeConfirmAccept:
		return m.confirmKey(key)
	case modeReject:
		return m.rejectKey(msg)
	}
	return m, nil
}

func (m Model) boardKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "q" {
		return m, tea.Quit
	}
	if key == "R" {
		return m, m.loadCmd()
	}
	// 宽终端 Tab 切分区；窄终端 Tab 切泳道，分区统一用 z。
	if key == "z" || (key == "tab" && m.wide()) {
		return m.nextZone()
	}
	switch key {
	case "h", "left":
		m.col, m.row, m.top = (m.col+len(columns)-1)%len(columns), 0, 0
	case "l", "right", "tab":
		m.col, m.row, m.top = (m.col+1)%len(columns), 0, 0
	case "j", "down":
		if m.row < len(m.cards(m.col))-1 {
			m.row++
			if m.row >= m.top+m.capacity() {
				m.top++
			}
		}
	case "k", "up":
		if m.row > 0 {
			m.row--
			if m.row < m.top {
				m.top = m.row
			}
		}
	case "enter", " ":
		if _, ok := m.current(); ok {
			m.mode, m.artIdx = modeDetail, 0
		}
	case "c":
		if t, ok := m.current(); ok {
			return m, m.copyCmd(t)
		}
	case "o", "f":
		if t, ok := m.current(); ok && len(t.Artifacts) > 0 {
			return m, m.openCmd(t, 0, key == "f")
		}
	case "a":
		if t, ok := m.current(); ok && t.Status == model.StatusReview && !m.busy {
			m.mode, m.back = modeConfirmAccept, modeBoard
		}
	case "r":
		if t, ok := m.current(); ok && t.Status == model.StatusReview && !m.busy {
			m.mode, m.back, m.input = modeReject, modeBoard, ""
		}
	}
	return m, nil
}

func (m Model) detailKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t, _ := m.current()
	n := len(t.Artifacts)
	switch msg.String() {
	case "esc", "backspace", "q":
		m.mode = modeBoard
	case "z":
		return m.nextZone()
	case "enter", " ":
		if n > 0 {
			return m, m.openCmd(t, m.artIdx, false)
		}
	case "j", "down", "tab":
		if n > 0 {
			m.artIdx = (m.artIdx + 1) % n
		}
	case "k", "up", "shift+tab":
		if n > 0 {
			m.artIdx = (m.artIdx + n - 1) % n
		}
	case "o":
		if n > 0 {
			return m, m.openCmd(t, m.artIdx, false)
		}
	case "f":
		if n > 0 {
			return m, m.openCmd(t, m.artIdx, true)
		}
	case "c":
		return m, m.copyCmd(t)
	case "a":
		if t.Status == model.StatusReview && !m.busy {
			m.mode, m.back = modeConfirmAccept, modeDetail
		}
	case "r":
		if t.Status == model.StatusReview && !m.busy {
			m.mode, m.back, m.input = modeReject, modeDetail, ""
		}
	}
	return m, nil
}

func (m Model) confirmKey(key string) (tea.Model, tea.Cmd) {
	t, ok := m.current()
	if key == "y" || key == "Y" {
		if !ok {
			m.mode = modeBoard
			return m, nil
		}
		m.mode, m.busy, m.err = m.back, true, ""
		id := t.ID
		return m, opCmd(m.ops, "已验收通过并归档 ", func(ops Ops) (string, error) {
			_, sha, err := ops.Get(id)
			if err != nil {
				return "", err
			}
			return id, ops.Accept(id, sha)
		})
	}
	m.mode = m.back
	return m, nil
}

func (m Model) rejectKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t, _ := m.current()
	switch msg.String() {
	case "esc":
		m.mode, m.input = m.back, ""
	case "enter":
		reason := strings.TrimSpace(m.input)
		if reason == "" {
			return m, nil
		}
		m.mode, m.busy, m.err, m.input = m.back, true, "", ""
		id := t.ID
		return m, opCmd(m.ops, "已打回 ", func(ops Ops) (string, error) {
			_, sha, err := ops.Get(id)
			if err != nil {
				return "", err
			}
			return id, ops.Reject(id, sha, reason)
		})
	case "backspace":
		if r := []rune(m.input); len(r) > 0 {
			m.input = string(r[:len(r)-1])
		}
	case " ":
		// 空格键不是普通字符类型，要单独接住，否则原因里打不出空格。
		m.input += " "
	default:
		if msg.Type == tea.KeyRunes {
			m.input += string(msg.Runes)
		}
	}
	return m, nil
}

func (m Model) nextZone() (tea.Model, tea.Cmd) {
	m.zoneIdx = (m.zoneIdx + 1) % len(m.zones)
	// 切区即清掉旧的筛选与选中状态。
	m.col, m.row, m.top, m.artIdx = 0, 0, 0, 0
	m.mode, m.status, m.err = modeBoard, "", ""
	m.tasks = nil
	return m, m.loadCmd()
}

func (m Model) copyCmd(t model.Task) tea.Cmd {
	brief := t.Brief()
	id := t.ID
	return func() tea.Msg {
		if err := copyBrief(brief); err != nil {
			return doneMsg{err: err}
		}
		return doneMsg{note: "已复制 " + id + " 的任务书"}
	}
}

func (m Model) openCmd(t model.Task, idx int, reveal bool) tea.Cmd {
	id := t.ID
	index := idx + 1 // 界面内部 0-based，ResolveArtifact 统一收 1-based 序号
	return func() tea.Msg {
		// 每次打开都重新解析：经分区与软链校验的路径才交给系统。
		path, err := m.ops.ResolveArtifact(id, index)
		if err != nil {
			return doneMsg{err: err}
		}
		if reveal {
			if err := revealArtifact(path); err != nil {
				return doneMsg{err: err}
			}
			return doneMsg{note: "已在文件管理器定位 " + path}
		}
		if err := openArtifact(path); err != nil {
			return doneMsg{err: err}
		}
		return doneMsg{note: "已打开 " + path}
	}
}

// wide 报告终端是否放得下四列。
func (m Model) wide() bool { return m.width >= minWideWidth }

// capacity 是一列一屏能放下的任务数。
func (m Model) capacity() int {
	chrome := chromeLines
	if !m.wide() {
		chrome++ // 窄终端多一行泳道切换条
	}
	n := (m.height - chrome) / cardHeight
	if n < 1 {
		n = 1
	}
	return n
}

// cards 返回第 col 列泳道里的任务。
func (m Model) cards(col int) []model.Task {
	var out []model.Task
	for _, t := range m.tasks {
		if t.Status == columns[col] {
			out = append(out, t)
		}
	}
	return out
}

// current 返回选中的任务；该列没有任务时返回 false。
func (m Model) current() (model.Task, bool) {
	cards := m.cards(m.col)
	if m.row < 0 || m.row >= len(cards) {
		return model.Task{}, false
	}
	return cards[m.row], true
}

func (m *Model) clampCursor() {
	if m.row >= len(m.cards(m.col)) {
		m.row = len(m.cards(m.col)) - 1
	}
	if m.row < 0 {
		m.row = 0
	}
	if m.top > m.row {
		m.top = m.row
	}
}

func (m Model) View() string {
	if m.width == 0 {
		return "正在加载看板…"
	}
	var body, help string
	switch m.mode {
	case modeHelp:
		// 帮助全文每帧只排一次版，页面和按键提示共用。
		help = helpText(m.width)
		body = m.helpPage(help)
	case modeBoard:
		body = m.boardView()
	default:
		body = m.detailView()
	}
	return body + "\n" + m.statusLine(help)
}

// helpPage 返回当前显示的帮助。帮助高过屏幕时只显示从 helpTop 起的一屏，用 j/k 滚动；
// 整页交给渲染器的话它会丢掉最上面的行，小窗口里就看不到开头。
func (m Model) helpPage(text string) string {
	if !m.helpScrollable(text) {
		return text
	}
	lines := strings.Split(text, "\n")
	top := min(m.helpTop, len(lines)-m.helpLines())
	return strings.Join(lines[top:top+m.helpLines()], "\n")
}

// helpScrollable 报告帮助是否高过屏幕。
func (m Model) helpScrollable(text string) bool {
	return strings.Count(text, "\n")+1 > m.helpLines()
}

// helpLines 是屏幕上放得下的帮助行数；底部两行留给按键提示与操作结果。
func (m Model) helpLines() int {
	return max(1, m.height-2)
}

func (m Model) boardView() string {
	w := m.width - 2
	var blocks []string
	if m.wide() {
		colW := (w - colGap*(len(columns)-1)) / len(columns)
		var cols []string
		for i := range columns {
			cols = append(cols, m.columnView(i, colW))
		}
		lines := 0
		for _, col := range cols {
			if h := lipgloss.Height(col); h > lines {
				lines = h
			}
		}
		sep := strings.TrimSuffix(strings.Repeat(strings.Repeat(" ", colGap-1)+"│\n", lines), "\n")
		for i, col := range cols {
			if i > 0 {
				blocks = append(blocks, sep)
			}
			blocks = append(blocks, col)
		}
	} else {
		blocks = append(blocks, m.laneTabs(w)+"\n"+m.columnView(m.col, w))
	}
	return m.header() + "\n\n" + lipgloss.JoinHorizontal(lipgloss.Top, blocks...)
}

// laneTabs 是窄终端下的泳道切换条。
func (m Model) laneTabs(w int) string {
	parts := make([]string, 0, len(columns))
	for i, title := range columnTitles {
		label := fmt.Sprintf("%s %d", title, len(m.cards(i)))
		if i == m.col {
			parts = append(parts, pointerStyle.Render(label))
		} else {
			parts = append(parts, label)
		}
	}
	return fit(strings.Join(parts, " · "), w)
}

// columnView 渲染一列泳道，宽度固定为 w；当前列按 top 滚动，其余列从第一张显示。
func (m Model) columnView(idx, w int) string {
	cards := m.cards(idx)
	capacity, top := m.capacity(), 0
	if idx == m.col {
		top = m.top
	}
	if top > 0 && top >= len(cards) {
		top = 0
	}
	lines := []string{fit(fmt.Sprintf("%s %d", columnTitles[idx], len(cards)), w)}
	if len(cards) == 0 {
		lines = append(lines, fit(mutedStyle.Render("（空）"), w))
	}
	end := top + capacity
	if end > len(cards) {
		end = len(cards)
	}
	for i := top; i < end; i++ {
		body := cardText(cards[i])
		style := lipgloss.NewStyle()
		if idx == m.col && i == m.row {
			style = selectedStyle
		}
		for _, ln := range strings.Split(body, "\n") {
			lines = append(lines, fit(style.Render(ln), w))
		}
		lines = append(lines, strings.Repeat(" ", w))
	}
	if end < len(cards) {
		lines = append(lines, fit(mutedStyle.Render(fmt.Sprintf("…还有 %d 项", len(cards)-end)), w))
	}
	return strings.Join(lines, "\n")
}

// cardText 是一张卡片的三行：编号与标题、平台或责任方、进度条与产物数。
func cardText(t model.Task) string {
	done, total := t.Progress()
	who := t.Platform
	if who == "" {
		who = string(t.Owner)
	} else if t.Owner == model.OwnerExtern {
		who += " · 外部"
	}
	third := strings.Repeat("█", done) + strings.Repeat("░", total-done) + fmt.Sprintf(" %d/%d", done, total)
	if n := len(t.Artifacts); n > 0 {
		third += fmt.Sprintf(" · 产物 %d", n)
	}
	return fmt.Sprintf("%s %s\n%s\n%s", t.ID, t.Title, who, third)
}

func (m Model) header() string {
	tabs := make([]string, 0, len(m.zones))
	for i, z := range m.zones {
		if i == m.zoneIdx {
			tabs = append(tabs, activeTab.Render(" "+z+" "))
		} else {
			tabs = append(tabs, tabStyle.Render(" "+z+" "))
		}
	}
	right := fmt.Sprintf("待验 %d · 在办 %d", len(m.cards(2)), len(m.cards(1)))
	return fit(titleStyle.Render(" AgentBoard")+"  "+strings.Join(tabs, "│")+"   "+right, m.width)
}

// statusLine 是底部两行：按键提示，以及操作结果、失败原因或读取告警。
// 两行分开，提示再长也不会把后面的结果挤掉。
func (m Model) statusLine(help string) string {
	line := fit(mutedStyle.Render(m.hints(help)), m.width) + "\n"
	switch {
	case m.err != "":
		return line + fit(badStyle.Render("✗ ")+m.err, m.width)
	case m.loadErr != "":
		return line + fit(badStyle.Render("✗ 读取任务失败：")+m.loadErr, m.width)
	case m.busy:
		return line + fit(mutedStyle.Render("处理中…"), m.width)
	}
	msg := m.status
	if len(m.warnings) > 0 {
		note := "警告：" + m.warnings[0]
		if len(m.warnings) > 1 {
			note += fmt.Sprintf("（共 %d 条）", len(m.warnings))
		}
		if msg != "" {
			msg += "　"
		}
		msg += note
	}
	return line + fit(mutedStyle.Render(msg), m.width)
}

// hints 是底部按键提示；help 是当前宽度下的帮助全文，只有帮助模式用得到。
func (m Model) hints(help string) string {
	switch m.mode {
	case modeBoard:
		if m.wide() {
			return "h/l 列 · j/k 卡 · Enter 详情 · c 任务书 · o 开 · f 访达 · a 通过 · r 打回 · Tab 分区 · ? 帮助 · q 退出"
		}
		return "h/l 列 · j/k 卡 · Enter 详情 · a 通过 · r 打回 · Tab 列 · z 分区 · ? 帮助"
	case modeDetail:
		return "j/k 选产物 · o 打开 · f 访达 · c 任务书 · a 通过 · r 打回 · Esc 返回"
	case modeConfirmAccept, modeReject:
		return ""
	default:
		if m.helpScrollable(help) {
			return "j/k 滚动 · Esc 或 q 返回"
		}
		return "Esc 或 q 返回"
	}
}

// detailView 是任务详情；确认与输入状态下换成紧凑摘要，保证提示行不被挤出屏幕。
func (m Model) detailView() string {
	t, _ := m.current()
	var b strings.Builder
	line := func(format string, a ...any) {
		b.WriteString(fit(fmt.Sprintf(format, a...), m.width))
		b.WriteString("\n")
	}
	done, total := t.Progress()
	status := string(t.Status)
	if t.Status == model.StatusReview {
		status = reviewStyle.Render(status)
	}
	line(" %s  %s   %s", t.ID, t.Title, status)
	if m.mode == modeConfirmAccept || m.mode == modeReject {
		return m.promptView(t, b.String())
	}
	line(" 状态：%s · 责任方：%s · 进度 %d/%d", t.Status, t.Owner, done, total)
	if t.Platform != "" {
		line(" 平台：%s", t.Platform)
	}
	line(" 项目目录：%s（分区 %s）", t.ProjectDir, t.Zone)
	if t.Next != "" {
		line(" 下一步：%s", t.Next)
	}
	if t.Status == model.StatusPaused {
		line(" 暂停原因：%s", t.PausedReason)
		line(" 恢复条件：%s", t.ResumeWhen)
	}
	if t.Voided {
		line(" 已作废")
	}
	line("")
	line(" 目标与范围")
	writeLines(&b, t.Goal, 12, m.width)
	line("")
	line(" 验收清单")
	for i, it := range t.Checklist {
		mark := "☐"
		if it.Checked {
			mark = "☑"
		}
		line("   %s %d. %s", mark, i+1, it.Text)
	}
	line("")
	line(" 产物")
	if len(t.Artifacts) == 0 {
		line("   （无）")
	}
	for i, a := range t.Artifacts {
		pointer := "  "
		if i == m.artIdx {
			pointer = pointerStyle.Render("› ")
		}
		line(" %s%d. %s", pointer, i+1, a)
	}
	if n := len(t.ReviewLog); n > 0 {
		line("")
		line(" 验收与打回记录")
		start := n - 6
		if start < 0 {
			start = 0
		}
		for _, ln := range t.ReviewLog[start:] {
			line("   %s", ln)
		}
	}
	return b.String()
}

// promptView 在标题摘要下追加确认或输入提示。
func (m Model) promptView(t model.Task, head string) string {
	done, total := t.Progress()
	var b strings.Builder
	b.WriteString(head)
	b.WriteString(fit(fmt.Sprintf(" 状态：%s · 责任方：%s · 清单 %d/%d", t.Status, t.Owner, done, total), m.width) + "\n")
	if last := t.LatestReviewNote(); last != "" {
		b.WriteString(fit(" 最近记录："+last, m.width) + "\n")
	}
	switch m.mode {
	case modeConfirmAccept:
		b.WriteString(fit(fmt.Sprintf("\n 验收通过并归档 %s？按 y 确认，其他键取消", t.ID), m.width))
	case modeReject:
		b.WriteString(fit("\n 打回原因（Enter 提交，Esc 取消）："+m.input+"▌", m.width))
	}
	return b.String()
}

// writeLines 输出多行文本，最多保留前 max 行。
func writeLines(b *strings.Builder, text string, max, width int) {
	if strings.TrimSpace(text) == "" {
		b.WriteString(fit("   （未填写）", width) + "\n")
		return
	}
	all := strings.Split(text, "\n")
	for _, ln := range all {
		if max <= 0 {
			b.WriteString(fit(mutedStyle.Render("   …"), width) + "\n")
			return
		}
		b.WriteString(fit("   "+ln, width) + "\n")
		max--
	}
}

// fit 把单行文本截断并补齐到 w 个显示宽度，中文按两格计。
// 故意只用 MaxWidth 截断再手动补空格：lipgloss 设了 Width() 会走折行，每次从对象池取解析器，
// 而池里的解析器自带 4 MB 缓冲，常驻内存会随帧数涨到几十 MB（方案要求界面不超过 25 MB）。
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = lipgloss.NewStyle().MaxWidth(w).Render(s)
	if pad := w - lipgloss.Width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}
