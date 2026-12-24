package model

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 单行字段的长度上限，按字符计。
const (
	MaxTitleRunes        = 200
	MaxNextRunes         = 300
	MaxNoteRunes         = 200
	MaxItemRunes         = 300
	MaxReasonRunes       = 500
	MaxSummaryRunes      = 1000
	MaxVerificationRunes = 2000
	MinChecklist         = 2
	MaxChecklist         = 5
)

const (
	dateLayout  = "2006-01-02"
	stampLayout = "2006-01-02 15:04"
)

// CheckItem 是一条验收条款。
type CheckItem struct {
	Text    string
	Checked bool
}

// Section 是任务正文中未识别的小节，原样保留。
type Section struct {
	Title string
	Body  []string
}

// Task 是一张任务卡，对应 tasks/ 或 archive/ 下的一个 Markdown 文件。
type Task struct {
	MainID, FromTaskID string
	ID                 string
	Title              string
	Zone               string
	// ProjectDir 是经符号链接解析的项目目录绝对路径，也是 Artifacts 的相对路径基准。
	ProjectDir string
	Status     Status
	Owner      Owner
	Platform   string
	Next       string
	Created    string
	Updated    string
	// Artifacts 是相对 ProjectDir 的规范路径。
	Artifacts []string
	// Voided 标记「已完成（作废）」，此时 Status 仍是已完成。
	Voided       bool
	PausedReason string
	ResumeWhen   string

	Goal      string
	Checklist []CheckItem
	// ChecklistExtra 保留验收清单小节里不是清单项的行，避免手写备注丢失。
	ChecklistExtra []string
	ReviewLog      []string
	ExtraSections  []Section
	Preamble       string
}

// Progress 返回已勾选数与条款总数。
func (t *Task) Progress() (done, total int) {
	for _, it := range t.Checklist {
		if it.Checked {
			done++
		}
	}
	return done, len(t.Checklist)
}

// LatestReviewNote 返回最近一条验收或打回记录，没有时为空。
func (t *Task) LatestReviewNote() string {
	if len(t.ReviewLog) == 0 {
		return ""
	}
	return t.ReviewLog[len(t.ReviewLog)-1]
}

func (t *Task) addLog(now time.Time, format string, args ...any) {
	t.ReviewLog = append(t.ReviewLog, fmt.Sprintf("- %s %s", now.Format(stampLayout), fmt.Sprintf(format, args...)))
}

func (t *Task) touch(now time.Time) {
	t.Updated = now.Format(dateLayout)
}

// NormalizeForceNewReason 仅供有同目录候选的独立建卡使用。理由不足时由调用方返回候选。
func NormalizeForceNewReason(raw string) (string, error) {
	reason := oneLine(raw)
	switch n := utf8.RuneCountInString(reason); {
	case n < 4:
		return "", nil
	case n > MaxNoteRunes:
		return "", E(CodeInvalidField, "force_new_reason 超过 %d 字", MaxNoteRunes)
	}
	return reason, nil
}

func (t *Task) LogIndependentCreation(reason string, now time.Time) {
	t.addLog(now, "[%s 独立建卡理由] %s", t.Platform, oneLine(reason))
}

// CreateInput 是新建任务的入参。ProjectDir 须先经 ResolvePath 规范化。
type CreateInput struct {
	MainID     string
	Title      string
	Zone       string
	ProjectDir string
	Owner      Owner
	Platform   string
	Goal       string
	Checklist  []string
	Next       string
	Note       string
	Actor      Actor
	Now        time.Time
}

// NewTask 建一张任务卡。人建的卡停在「待开始」等分派；MCP 建的卡即视为 Agent 已开工。
// 全部校验通过才返回任务，不会产出半成品。
func NewTask(id string, in CreateInput) (*Task, error) {
	if in.Zone == "" {
		return nil, E(CodeMissingField, "缺少 zone")
	}
	if !filepath.IsAbs(in.ProjectDir) {
		return nil, E(CodeInvalidField, "project_dir 必须是规范化后的绝对路径")
	}
	f, err := validateCreate(in)
	if err != nil {
		return nil, err
	}
	t := &Task{
		ID:         id,
		MainID:     in.MainID,
		Title:      f.title,
		Zone:       in.Zone,
		ProjectDir: in.ProjectDir,
		Status:     f.status,
		Owner:      f.owner,
		Platform:   f.platform,
		Next:       f.next,
		Created:    in.Now.Format(dateLayout),
		Updated:    in.Now.Format(dateLayout),
		Goal:       strings.TrimSpace(in.Goal),
		Checklist:  make([]CheckItem, len(f.items)),
	}
	for i, text := range f.items {
		t.Checklist[i] = CheckItem{Text: text}
	}
	if f.status == StatusDoing {
		t.addLog(in.Now, "[%s 开工]", f.platform)
	}
	if f.note != "" {
		t.addLog(in.Now, "[%s 建卡] %s", actorLabel(f.platform, in.Actor), f.note)
	}
	return t, nil
}

// ValidateCreate 只校验建卡入参里的纯字段，不看 zone 与 project_dir。
// 人类建卡时分区要等判定项目目录之后才有，所以先跑这一步，让填写错误最先暴露。
func ValidateCreate(in CreateInput) error {
	_, err := validateCreate(in)
	return err
}

// createFields 是校验并规范化后的建卡字段。
type createFields struct {
	title    string
	owner    Owner
	status   Status
	platform string
	items    []string
	next     string
	note     string
}

// validateCreate 校验标题、责任方、平台、清单、下一步与备注，单行字段一律收拢空白。
func validateCreate(in CreateInput) (createFields, error) {
	var f createFields
	if in.MainID != "" && !ValidMainID(in.MainID) {
		return f, E(CodeInvalidField, "无效的 main_id")
	}
	f.title = oneLine(in.Title)
	if err := checkText("title", f.title, MaxTitleRunes); err != nil {
		return f, err
	}
	f.owner = in.Owner
	if f.owner == "" {
		f.owner = OwnerUser
		if in.Actor == ActorMCP {
			f.owner = OwnerAgent
		}
	} else if !f.owner.valid() {
		return f, E(CodeInvalidField, "owner 只能是「用户」「Agent」「外部」之一，现为「%s」", string(f.owner))
	}
	f.status = StatusTodo
	if in.Actor == ActorMCP {
		f.status = StatusDoing
	}
	var err error
	if f.platform, err = NormalizePlatform(in.Platform); err != nil {
		return f, err
	}
	if f.status == StatusDoing && f.platform == "" {
		return f, E(CodeMissingField, "Agent 建卡即开工，必须提供 platform")
	}
	if f.items, err = normalizeChecklist(in.Checklist); err != nil {
		return f, err
	}
	f.next = oneLine(in.Next)
	if strings.TrimSpace(in.Next) != "" {
		if err := checkText("next_step", f.next, MaxNextRunes); err != nil {
			return f, err
		}
	}
	f.note = oneLine(in.Note)
	if utf8.RuneCountInString(f.note) > MaxNoteRunes {
		return f, E(CodeInvalidField, "note 超过 %d 字", MaxNoteRunes)
	}
	return f, nil
}

// ProgressInput 是登记开工与上报进度的入参，零值字段表示不修改。
// 标题不在其中：方案只允许在建卡时定标题，上报进度不改名。
type ProgressInput struct {
	Platform string
	NextStep string
	// CheckItems 的每项是清单序号（与 task_list 返回的 n 一致）或条款原文。
	CheckItems   []string
	AddArtifacts []string
	Note         string
	Actor        Actor
	Now          time.Time
}

// PendingReviewHint 供进度校验和看板写入前的提前拒绝共用。
const PendingReviewHint = "不要用 force_new 另建返工卡。若用户在对话中要求修改，完成后直接对原 task_id 调用 task_submit_review 追加最新摘要、产物与验证说明，或请用户先打回原卡。"

// ApplyProgress 登记开工（待开始 → 进行中）或上报进度（进行中保持不变）。
func ApplyProgress(t *Task, in ProgressInput) error {
	if in.Actor != ActorHuman && t.Status == StatusReview {
		return E(CodeAlreadyPendingReview, "任务 %s 已是「待验收」，不能改回进行中", t.ID).
			WithHint(PendingReviewHint)
	}
	act := ActionProgress
	if t.Status == StatusTodo {
		act = ActionDispatch
	}
	to, err := Transition(t.Status, act, in.Actor)
	if err != nil {
		return err
	}

	platform, err := NormalizePlatform(in.Platform)
	if err != nil {
		return err
	}
	// Agent 登记开工必须说明自己是哪个平台；人开工可以不指定，表示是自己在做或已交给外部。
	if act == ActionDispatch && platform == "" && in.Actor != ActorHuman {
		return E(CodeMissingField, "登记开工必须提供 platform")
	}
	next := oneLine(in.NextStep)
	if strings.TrimSpace(in.NextStep) != "" {
		if err := checkText("next_step", next, MaxNextRunes); err != nil {
			return err
		}
	}
	note := oneLine(in.Note)
	if utf8.RuneCountInString(note) > MaxNoteRunes {
		return E(CodeInvalidField, "note 超过 %d 字", MaxNoteRunes)
	}
	targets, err := resolveCheckItems(t.Checklist, in.CheckItems)
	if err != nil {
		return err
	}

	wasTodo := act == ActionDispatch
	t.Status = to
	if platform != "" {
		t.Platform = platform
	}
	if next != "" {
		t.Next = next
	}
	for i := range t.Checklist {
		if targets[i] {
			t.Checklist[i].Checked = true
		}
	}
	t.Artifacts = mergeStrings(t.Artifacts, in.AddArtifacts)
	if wasTodo {
		// 派给某个平台时不覆盖建卡时显式指定的「外部」；人开工却没指定平台，责任方保持不变。
		if platform != "" && t.Owner == OwnerUser {
			t.Owner = OwnerAgent
		}
		t.addLog(in.Now, "[%s 开工]", actorLabel(t.Platform, in.Actor))
	}
	if note != "" {
		t.addLog(in.Now, "[%s 进度] %s", actorLabel(t.Platform, in.Actor), note)
	}
	t.touch(in.Now)
	return nil
}

// SubmitInput 是提交验收的入参。Artifacts 须先经 NormalizeArtifact 规范化。
type SubmitInput struct {
	Platform     string
	Summary      string
	Verification string
	Artifacts    []string
	Actor        Actor
	Now          time.Time
}

// ApplySubmitReview 把进行中的任务提交为「待验收」并交还用户；
// 任务已是「待验收」时刷新摘要并追加新的产物与验证说明。platform 可省略，沿用开工时登记的平台。
func ApplySubmitReview(t *Task, in SubmitInput) error {
	platform, err := NormalizePlatform(in.Platform)
	if err != nil {
		return err
	}
	summary := oneLine(in.Summary)
	if err := checkText("summary", summary, MaxSummaryRunes); err != nil {
		return err
	}
	verification := oneLine(in.Verification)
	if err := checkText("verification", verification, MaxVerificationRunes); err != nil {
		return err
	}
	// 记录里以谁的名义：本次给的平台，其次开工时登记的平台，再次按发起方写「用户」或「Agent」。
	who := platform
	if who == "" {
		who = t.Platform
	}
	label := actorLabel(who, in.Actor)

	if t.Status != StatusReview {
		to, err := Transition(t.Status, ActionSubmit, in.Actor)
		if err != nil {
			if e, ok := AsError(err); ok {
				return e.WithHint(startHint(in.Actor))
			}
			return err
		}
		t.Status = to
		t.Owner = OwnerUser
		if platform != "" {
			t.Platform = platform
		}
		t.addLog(in.Now, "[%s 提交待验收] %s；验证：%s", label, summary, verification)
	} else {
		t.addLog(in.Now, "[%s 补充待验收] %s；验证：%s", label, summary, verification)
	}
	t.Next = truncate("验收："+summary, MaxNextRunes)
	t.Artifacts = mergeStrings(t.Artifacts, in.Artifacts)
	t.touch(in.Now)
	return nil
}

// startHint 是任务尚未开工时随错误给出的下一步，按发起方区分入口。
func startHint(actor Actor) string {
	if actor == ActorHuman {
		return "任务尚未开工：先执行 agentboard start <ID>"
	}
	return "任务尚未开工：先调用 task_upsert 传入 task_id 与 platform 登记开工"
}

// ApplyAccept 验收通过并归档，仅限人类。
func ApplyAccept(t *Task, now time.Time, actor Actor) error {
	return ApplyAcceptWithNote(t, "", now, actor)
}

func ApplyAcceptWithNote(t *Task, note string, now time.Time, actor Actor) error {
	to, err := Transition(t.Status, ActionAccept, actor)
	if err != nil {
		return err
	}
	t.Status = to
	if note = oneLine(note); note != "" {
		note = " " + note
	}
	t.addLog(now, "[用户 验收通过]%s", note)
	t.touch(now)
	return nil
}

// ApplyReject 打回重做，仅限人类；原因必填并写入打回记录。
func ApplyReject(t *Task, reason string, now time.Time, actor Actor) error {
	to, err := Transition(t.Status, ActionReject, actor)
	if err != nil {
		return err
	}
	reason = oneLine(reason)
	if err := checkText("打回原因", reason, MaxReasonRunes); err != nil {
		return err
	}
	t.Status = to
	t.Owner = OwnerAgent
	t.Next = truncate("返工："+reason, MaxNextRunes)
	t.addLog(now, "[%s 打回] 原因：%s", string(OwnerUser), reason)
	t.touch(now)
	return nil
}

// ApplyPause 暂停并移出活跃区，仅限人类；暂停原因与恢复条件都必填。
func ApplyPause(t *Task, reason, resumeWhen string, now time.Time, actor Actor) error {
	to, err := Transition(t.Status, ActionPause, actor)
	if err != nil {
		return err
	}
	reason = oneLine(reason)
	if err := checkText("暂停原因", reason, MaxReasonRunes); err != nil {
		return err
	}
	resumeWhen = oneLine(resumeWhen)
	if err := checkText("恢复条件", resumeWhen, MaxReasonRunes); err != nil {
		return err
	}
	t.Status = to
	t.PausedReason = reason
	t.ResumeWhen = resumeWhen
	t.addLog(now, "[%s 暂停] 原因：%s；恢复条件：%s", string(OwnerUser), reason, resumeWhen)
	t.touch(now)
	return nil
}

// ApplyResume 把已暂停的任务恢复为进行中，仅限人类。
// 原项目目录是否仍存在由调用方在文件系统上确认。
func ApplyResume(t *Task, now time.Time, actor Actor) error {
	to, err := Transition(t.Status, ActionResume, actor)
	if err != nil {
		return err
	}
	t.Status = to
	t.PausedReason = ""
	t.ResumeWhen = ""
	t.addLog(now, "[%s 恢复] 已从暂停回到进行中", string(OwnerUser))
	t.touch(now)
	return nil
}

// CheckEditItem 是编辑验收清单的一行：SourceIndex 非 nil 表示改写原条款（1-based，继承原勾选状态），
// nil 表示在清单末尾新增一条未勾选条款。
type CheckEditItem struct {
	SourceIndex *int
	Text        string
}

// EditInput 是人工轻量编辑的入参：改标题、目标、下一步与验收清单文本。
// 勾选状态只能经 SourceIndex 从原条款继承，新增条款一律未勾——人定条款、Agent 勾进度、人把验收关。
type EditInput struct {
	MainID    *string
	Title     string
	Goal      string
	Next      string
	Checklist []CheckEditItem
	Actor     Actor
	Now       time.Time
}

// ApplyEdit 应用人工编辑，仅限人类且仅限活跃态任务。
// 安全不变量：edit 绝不允许把原本未勾选的条款置为已勾选。
// 所有字段与原值完全一致时幂等成功，不改动任务、不追加编辑日志。
func ApplyEdit(t *Task, in EditInput) error {
	if in.Actor != ActorHuman {
		return E(CodeForbiddenForMCP, "任务编辑仅限人类执行").
			WithHint("MCP 不能编辑标题、目标、下一步或验收清单")
	}
	if !t.Status.Active() {
		return E(CodeInvalidTransition, "任务 %s 的状态是「%s」，仅支持编辑待开始、进行中或待验收的任务", t.ID, t.Status)
	}
	title := oneLine(in.Title)
	if err := checkText("title", title, MaxTitleRunes); err != nil {
		return err
	}
	goal := strings.TrimSpace(in.Goal)
	next := oneLine(in.Next)
	if strings.TrimSpace(in.Next) != "" {
		if err := checkText("next_step", next, MaxNextRunes); err != nil {
			return err
		}
	}
	if len(in.Checklist) < MinChecklist || len(in.Checklist) > MaxChecklist {
		return E(CodeInvalidField, "验收清单须为 %d~%d 条（现 %d 条）", MinChecklist, MaxChecklist, len(in.Checklist))
	}
	usedSource := make(map[int]bool, len(in.Checklist))
	items := make([]CheckItem, 0, len(in.Checklist))
	seen := make(map[string]bool, len(in.Checklist))
	for i, raw := range in.Checklist {
		text := oneLine(raw.Text)
		if text == "" {
			return E(CodeMissingField, "验收清单第 %d 条为空", i+1)
		}
		if utf8.RuneCountInString(text) > MaxItemRunes {
			return E(CodeInvalidField, "验收清单第 %d 条超过 %d 字", i+1, MaxItemRunes)
		}
		key := strings.ToLower(text)
		if seen[key] {
			return E(CodeInvalidField, "验收清单第 %d 条与前面的条款重复", i+1)
		}
		seen[key] = true
		checked := false
		if raw.SourceIndex != nil {
			idx := *raw.SourceIndex
			if idx < 1 || idx > len(t.Checklist) {
				return E(CodeInvalidField, "验收清单第 %d 条的来源序号 %d 超出范围（原清单共 %d 条）", i+1, idx, len(t.Checklist))
			}
			if usedSource[idx] {
				return E(CodeInvalidField, "验收清单第 %d 条重复引用了来源序号 %d", i+1, idx)
			}
			usedSource[idx] = true
			checked = t.Checklist[idx-1].Checked
		}
		items = append(items, CheckItem{Text: text, Checked: checked})
	}

	// 幂等：与原值完全一致就不算一次变更，避免空编辑日志与无意义写盘。
	mainID := t.MainID
	if in.MainID != nil {
		mainID = *in.MainID
		if mainID != "" && !ValidMainID(mainID) {
			return E(CodeInvalidField, "无效的 main_id")
		}
	}
	if mainID == t.MainID && t.Title == title && t.Goal == goal && t.Next == next && sameChecklist(t.Checklist, items) {
		return nil
	}

	var changed []string
	if mainID != t.MainID {
		changed = append(changed, "所属主线")
		t.MainID = mainID
	}
	if t.Title != title {
		changed = append(changed, "标题")
	}
	if t.Goal != goal {
		changed = append(changed, "目标")
	}
	if t.Next != next {
		changed = append(changed, "下一步")
	}
	if !sameChecklist(t.Checklist, items) {
		changed = append(changed, "验收清单")
	}
	t.Title = title
	t.Goal = goal
	t.Next = next
	t.Checklist = items
	// 编辑是人工改条款，不是验收动作：日志绝不能写成「打回」，否则会干扰任务书与记录解析。
	t.addLog(in.Now, "[%s 编辑] 更新了%s", string(OwnerUser), strings.Join(changed, "、"))
	t.touch(in.Now)
	return nil
}

// sameChecklist 逐条比较条款文本与勾选状态。
func sameChecklist(a, b []CheckItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Text != b[i].Text || a[i].Checked != b[i].Checked {
			return false
		}
	}
	return true
}

// ApplyVoid 作废误建的任务并归档，仅限人类；编号不回收。
func ApplyVoid(t *Task, reason string, now time.Time, actor Actor) error {
	to, err := Transition(t.Status, ActionVoid, actor)
	if err != nil {
		return err
	}
	reason = oneLine(reason)
	if reason == "" {
		reason = "误建卡撤销"
	}
	if utf8.RuneCountInString(reason) > MaxReasonRunes {
		return E(CodeInvalidField, "作废原因超过 %d 字", MaxReasonRunes)
	}
	t.Status = to
	t.Voided = true
	t.addLog(now, "[%s 作废] %s", string(OwnerUser), reason)
	t.touch(now)
	return nil
}

var knownPlatforms = map[string]string{
	"zcode":       "ZCode",
	"antigravity": "Antigravity",
	"codex":       "Codex",
	"opencode":    "OpenCode",
}

// NormalizePlatform 规范平台名：已知平台统一大小写，其余去空白后原样保留；空串表示未登记。
func NormalizePlatform(p string) (string, error) {
	p = oneLine(p)
	if p == "" {
		return "", nil
	}
	if canonical, ok := knownPlatforms[strings.ToLower(p)]; ok {
		return canonical, nil
	}
	if utf8.RuneCountInString(p) > 40 {
		return "", E(CodeInvalidField, "平台名超过 40 字")
	}
	return p, nil
}

var checkIndexRe = regexp.MustCompile(`^[1-9][0-9]*$`)

// resolveCheckItems 把序号或条款原文解析成清单下标；任何一项匹配失败都整体拒绝，避免记成假进度。
func resolveCheckItems(items []CheckItem, reqs []string) (map[int]bool, error) {
	targets := make(map[int]bool)
	for _, raw := range reqs {
		s := strings.TrimSpace(raw)
		if s == "" {
			return nil, E(CodeCheckItemNotFound, "check_items 含空项")
		}
		if checkIndexRe.MatchString(s) {
			n, _ := strconv.Atoi(s)
			if n > len(items) {
				return nil, E(CodeCheckItemNotFound, "清单序号 %d 超出范围（共 %d 条）", n, len(items)).
					WithHint("序号见 task_list 返回的 checklist.n")
			}
			targets[n-1] = true
			continue
		}
		hit := -1
		for i, it := range items {
			if it.Text == s {
				if hit >= 0 {
					return nil, E(CodeCheckItemNotFound, "清单文本「%s」不唯一，请改用序号", s)
				}
				hit = i
			}
		}
		if hit < 0 {
			return nil, E(CodeCheckItemNotFound, "没有文本为「%s」的清单项", s)
		}
		targets[hit] = true
	}
	return targets, nil
}

func normalizeChecklist(items []string) ([]string, error) {
	if len(items) < MinChecklist || len(items) > MaxChecklist {
		return nil, E(CodeInvalidField, "验收清单须为 %d~%d 条（现 %d 条）", MinChecklist, MaxChecklist, len(items))
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for i, raw := range items {
		s := oneLine(raw)
		if s == "" {
			return nil, E(CodeMissingField, "验收清单第 %d 条为空", i+1)
		}
		if utf8.RuneCountInString(s) > MaxItemRunes {
			return nil, E(CodeInvalidField, "验收清单第 %d 条超过 %d 字", i+1, MaxItemRunes)
		}
		if seen[s] {
			return nil, E(CodeInvalidField, "验收清单第 %d 条与前面的条款重复", i+1)
		}
		seen[s] = true
		out = append(out, s)
	}
	return out, nil
}

// oneLine 把多行文本压成单行并收拢空白。清单项、标题、备注等单行字段写入前都要经过它。
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func checkText(name, s string, max int) error {
	if s == "" {
		return E(CodeMissingField, "%s 不能为空", name)
	}
	if n := utf8.RuneCountInString(s); n > max {
		return E(CodeInvalidField, "%s 超过 %d 字（现 %d 字）", name, max, n)
	}
	return nil
}

func truncate(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}

func mergeStrings(base, add []string) []string {
	out := append([]string(nil), base...)
	seen := make(map[string]bool, len(out)+len(add))
	for _, s := range out {
		seen[s] = true
	}
	for _, s := range add {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// actorLabel 给记录行署名：有平台名用平台名，否则人类记「用户」。
func actorLabel(platform string, actor Actor) string {
	if platform != "" {
		return platform
	}
	if actor == ActorHuman {
		return string(OwnerUser)
	}
	return string(OwnerAgent)
}
