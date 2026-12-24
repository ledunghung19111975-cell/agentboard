// Package hook 实现 agentboard hook：宿主在 SessionStart / UserPromptSubmit / PreInvocation
// 触发的轻量感知入口。分区 fail-closed，任何失败一律静默退出码 0，零输出、不写 stderr、不阻塞输入。
package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"agentboard/internal/board"
	"agentboard/internal/config"
	"agentboard/internal/events"
	"agentboard/internal/model"
	"agentboard/internal/store"
)

// stdin 上限与上下文预算（防异常宿主输入与锁竞争拖慢会话）。
const (
	maxStdinBytes = 256 << 10
	// maxMessageRunes 限制 SessionStart 摘要总长。
	maxMessageRunes = 400
	// maxTitleRunes 是摘要里单张卡标题的展示上限。
	maxTitleRunes = 40
	// maxNotifies 投递通知一次最多展示最近 5 条。
	maxNotifies = 5
)

// 支持的平台与事件。
const (
	ProviderClaude = "claude"
	ProviderCodex  = "codex"
	ProviderAgy    = "agy"
	ProviderZcode  = "zcode"

	EventSessionStart  = "SessionStart"
	EventUserPrompt    = "UserPromptSubmit"
	EventPreInvocation = "PreInvocation"
)

// providerAliases 是事件按平台投递时的别名表：event.Platform 大小写不敏感匹配。
var providerAliases = map[string][]string{
	ProviderClaude: {"claude", "claude code"},
	ProviderCodex:  {"codex", "openai codex"},
	ProviderAgy:    {"agy", "antigravity"},
	ProviderZcode:  {"zcode"},
}

// Input 是一次 Hook 调用的入参。
type Input struct {
	Provider string // claude | codex | agy | zcode
	// Event 是显式事件名（Antigravity 由 --event 提供）；Claude/Codex/ZCode 从 stdin 的 hook_event_name 解析。
	Event string
	Stdin io.Reader
	// ConfigPath 与 DataDir 覆盖供测试与 CLI 全局参数使用；空 = 默认路径。
	ConfigPath string
	DataDir    string
	// Now 供测试固定时间；零值取真实时间。
	Now time.Time
}

// Run 执行一次 Hook，返回要写到 stdout 的一行 JSON；零输出返回空串。
// 任何失败（stdin 非法、配置损坏、目录缺失、路径越区）一律静默：返回空串且不产生副作用输出。
func Run(ctx context.Context, in Input) string {
	if ctx.Err() != nil {
		return ""
	}
	data := readStdin(ctx, in.Stdin)
	if data == nil || ctx.Err() != nil {
		return ""
	}
	eventName, sessionID, cwdRaw, prompt, ok := parseStdin(in.Provider, in.Event, data)
	if !ok {
		return ""
	}
	cfg := loadConfig(in)
	if cfg == nil {
		return ""
	}
	zoneName, resolved := resolveZone(cfg, cwdRaw)
	if zoneName == "" {
		return ""
	}
	dataDir := cfg.DataDir
	if in.DataDir != "" {
		abs, err := model.AbsPath(in.DataDir)
		if err != nil {
			return ""
		}
		if r, err := model.ResolvePath(abs); err == nil {
			dataDir = r
		} else {
			dataDir = abs
		}
	}
	log := events.OpenLog(dataDir)
	cursor := events.CursorFilePath(dataDir, in.Provider, sessionID)
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}

	switch eventName {
	case EventSessionStart:
		zone, err := cfg.Zones.ByName(zoneName)
		if err != nil {
			return ""
		}
		return sessionStart(ctx, in.Provider, log, cursor, dataDir, zone, resolved, now)
	case EventUserPrompt, EventPreInvocation:
		return handlePromptOrInvoke(ctx, in.Provider, eventName, cfg, log, cursor, dataDir, zoneName, resolved, prompt, now)
	}
	return ""
}

// readStdin 带超时读取 stdin（上限 256 KiB）；超时或超限返回 nil。
func readStdin(ctx context.Context, r io.Reader) []byte {
	if r == nil {
		return nil
	}
	type result struct{ data []byte }
	ch := make(chan result, 1)
	go func() {
		data, _ := io.ReadAll(io.LimitReader(r, maxStdinBytes+1))
		ch <- result{data}
	}()
	select {
	case <-ctx.Done():
		return nil
	case res := <-ch:
		if len(res.data) == 0 || len(res.data) > maxStdinBytes {
			return nil
		}
		return res.data
	}
}

// parseStdin 按平台协议解析事件名、会话 ID、cwd 与可选的用户输入 prompt。
func parseStdin(provider, explicitEvent string, data []byte) (event, sessionID, cwd, prompt string, ok bool) {
	switch provider {
	case ProviderClaude, ProviderCodex, ProviderZcode:
		var payload struct {
			HookEventName string `json:"hook_event_name"`
			SessionID     string `json:"session_id"`
			CWD           string `json:"cwd"`
			Prompt        string `json:"prompt"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return "", "", "", "", false
		}
		if payload.HookEventName != EventSessionStart && payload.HookEventName != EventUserPrompt {
			return "", "", "", "", false
		}
		if !validSessionID(payload.SessionID) {
			return "", "", "", "", false
		}
		return payload.HookEventName, payload.SessionID, payload.CWD, payload.Prompt, true
	case ProviderAgy:
		if explicitEvent != EventSessionStart && explicitEvent != EventPreInvocation {
			return "", "", "", "", false
		}
		var payload struct {
			ConversationID     string   `json:"conversationId"`
			RootConversationID string   `json:"rootConversationId"`
			SessionID          string   `json:"sessionId"`
			WorkspacePaths     []string `json:"workspacePaths"`
			CWD                string   `json:"cwd"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return "", "", "", "", false
		}
		sid := payload.ConversationID
		if !validSessionID(sid) {
			sid = payload.RootConversationID
		}
		if !validSessionID(sid) {
			sid = payload.SessionID
		}
		if !validSessionID(sid) {
			return "", "", "", "", false
		}
		cwd = payload.CWD
		// workspacePaths[0] 为非空绝对路径时优先。
		if len(payload.WorkspacePaths) > 0 {
			wp := strings.TrimSpace(payload.WorkspacePaths[0])
			if wp != "" && filepath.IsAbs(wp) {
				cwd = wp
			}
		}
		return explicitEvent, sid, cwd, "", true
	}
	return "", "", "", "", false
}

// validSessionID 校验会话 ID 非空且不含路径分隔符。
func validSessionID(id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	return !strings.ContainsAny(id, "/\\\x00") && id != "." && id != ".."
}

// loadConfig 加载配置；任何失败返回 nil（静默）。
func loadConfig(in Input) *config.Config {
	path := in.ConfigPath
	if path == "" {
		var err error
		if path, err = config.DefaultPath(); err != nil {
			return nil
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil
	}
	return cfg
}

// resolveZone 把 cwd 解析为分区：仅接受绝对路径（或 ~/），过 AbsPath → ResolvePath → Zones.Resolve，
// 并补齐跨区与禁区符号链接校验（防 deny_roots/work 下软链指向 personal 时越区泄密或打回）。
func resolveZone(cfg *config.Config, cwdRaw string) (zoneName, resolved string) {
	cwdTrim := strings.TrimSpace(cwdRaw)
	if cwdTrim == "" || (!filepath.IsAbs(cwdTrim) && !strings.HasPrefix(cwdTrim, "~/")) {
		return "", ""
	}
	abs, err := model.AbsPath(cwdTrim)
	if err != nil {
		return "", ""
	}
	res, err := model.ResolvePath(abs)
	if err != nil {
		return "", ""
	}
	if info, err := os.Stat(res); err != nil || !info.IsDir() {
		return "", ""
	}
	zone, err := cfg.Zones.Resolve(res)
	if err != nil {
		return "", ""
	}
	if cfg.Zones.CheckLexicalPath(abs, res, zone) != nil {
		return "", ""
	}
	return zone.Name, res
}

// taskSummary 是摘要里的一张活跃卡。
type taskSummary struct {
	id         string
	status     string
	done       int
	total      int
	title      string
	platform   string
	projectDir string
}

// listZoneTasks 无锁只读扫描 tasks/ 里属于 zone 的活跃任务；单文件损坏跳过不影响其余。
// hook 不能取数据目录锁（500ms 预算装不下 5s 的锁等待），读到的半行任务文件按损坏跳过。
func listZoneTasks(dataDir, zone string) []taskSummary {
	entries, err := os.ReadDir(filepath.Join(dataDir, store.DirTasks))
	if err != nil {
		return nil
	}
	var out []taskSummary
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".md")
		if !store.ValidID(id) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dataDir, store.DirTasks, e.Name()))
		if err != nil {
			continue
		}
		t, err := model.UnmarshalTask(data, id)
		if err != nil || t.Zone != zone {
			continue
		}
		done, total := t.Progress()
		out = append(out, taskSummary{
			id: t.ID, status: string(t.Status), done: done, total: total,
			title: t.Title, platform: t.Platform, projectDir: t.ProjectDir,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := store.IDNumber(out[i].id)
		b, _ := store.IDNumber(out[j].id)
		return a < b
	})
	return out
}

// sessionStart 分支 A：初始化游标后注入当前目录相关的活跃卡摘要。
func sessionStart(ctx context.Context, provider string, log *events.Log, cursor, dataDir string, zone *model.Zone, resolved string, now time.Time) string {
	latest, err := log.LatestSeq()
	if err != nil {
		return ""
	}
	// 先落游标：会话开启前的历史事件不再当成新通知，防止刷屏。
	if err := events.WriteCursor(cursor, latest); err != nil {
		return ""
	}
	events.CleanupCursors(dataDir, now, 20)
	if ctx.Err() != nil {
		return ""
	}
	msg := buildSessionStartMessage(zone.Name, resolved, listZoneTasks(dataDir, zone.Name))
	msg = appendRelatedMains(ctx, msg, dataDir, zone, resolved)
	if msg == "" {
		return ""
	}
	return encodeOutput(provider, eventNameFor(provider, EventSessionStart), msg)
}

// buildSessionStartMessage 拼装开场摘要：总长严格控制在 400 字以内。
// 方案 §4.2 的两段模板即输出契约；分区待验收计数在模板里没有落点，为守预算不额外铺陈。
func buildSessionStartMessage(zoneName, resolved string, tasks []taskSummary) string {
	var related []taskSummary
	for _, t := range tasks {
		if events.Related(t.projectDir, resolved) {
			related = append(related, t)
		}
	}
	if len(related) == 0 {
		return "[AgentBoard] 当前分区 " + zoneName + "（本目录暂无活跃卡）。" +
			"动手改动文件/环境或产出需验收结果前，请用 task_upsert 建卡开工（cwd 优先填具体子目录），完成后调 task_submit_review。"
	}
	header := "[AgentBoard] 当前分区 " + zoneName + " 活跃任务（与本目录相关）："
	rule := "规则：凡动手改动文件/环境或产出需验收结果，先调 task_list / task_upsert" +
		"（cwd 填具体子目录，同一交付物复用原卡，同目录独立并行核对后传 force_new: true 和 force_new_reason），完成后调 task_submit_review。"
	const overflowFormat = "- …另有 %d 张相关卡，可调 task_list 查看"
	// 折叠行预留按最坏情况（全部放不下）计算，保证总长严格不超预算。
	overflowReserve := len([]rune(fmt.Sprintf(overflowFormat, len(related)))) + 1
	budget := maxMessageRunes - len([]rune(header)) - len([]rune(rule)) - 2 // 换行 2 个
	var lines []string
	shown := 0
	for _, t := range related {
		line := taskLine(t)
		n := len([]rune(line))
		leave := 0
		if shown+1 < len(related) {
			leave = overflowReserve
		}
		if n+leave > budget {
			break
		}
		lines = append(lines, line)
		budget -= n + 1
		shown++
	}
	if shown < len(related) {
		lines = append(lines, fmt.Sprintf(overflowFormat, len(related)-shown))
	}
	return header + "\n" + strings.Join(lines, "\n") + "\n" + rule
}

// taskLine 拼一张卡的摘要行。
func taskLine(t taskSummary) string {
	var b strings.Builder
	b.WriteString("- ")
	b.WriteString(t.id)
	b.WriteString(" [")
	b.WriteString(t.status)
	b.WriteString(" ")
	b.WriteString(strings.Join([]string{itoa(t.done), itoa(t.total)}, "/"))
	b.WriteString("] ")
	b.WriteString(truncateRunes(t.title, maxTitleRunes))
	if t.platform != "" {
		b.WriteString("（平台：")
		b.WriteString(t.platform)
		b.WriteString("）")
	}
	return b.String()
}

// handlePromptOrInvoke 处理 UserPromptSubmit / PreInvocation：
// 先投递已有未读事件，再在 UserPromptSubmit 命中用户显式「打回：」/「通过：」口令时执行对应流转。
func handlePromptOrInvoke(ctx context.Context, provider, eventName string, cfg *config.Config, log *events.Log, cursor, dataDir, zoneName, resolved, prompt string, now time.Time) string {
	var parts []string
	msg, prevLatest, cursorSynced := collectNotifications(ctx, provider, log, cursor, dataDir, zoneName, resolved, now)
	if msg != "" {
		parts = append(parts, msg)
	}
	if eventName == EventUserPrompt && ctx.Err() == nil {
		if explicitID, reason, matched := parseRejectCommand(prompt); matched {
			out := executePromptReject(ctx, cfg, dataDir, zoneName, resolved, explicitID, reason)
			if out.Message != "" {
				parts = append(parts, out.Message)
			}
			// 仅当游标已正常同步且未发生并发插队（selfSeq == prevLatest + 1）时才越过自触发事件；若期间有其他外部事件写入或原游标不可读，绝不覆盖游标吞事件。
			if cursorSynced && out.Rejected && out.SelfSeq > 0 && out.SelfSeq == prevLatest+1 {
				_ = events.WriteCursor(cursor, out.SelfSeq)
			}
		} else if explicitID, hasFollowUp, matched := parseAcceptCommand(prompt); matched {
			out := executePromptAccept(ctx, cfg, dataDir, zoneName, resolved, explicitID, hasFollowUp)
			if out.Message != "" {
				parts = append(parts, out.Message)
			}
			if cursorSynced && out.Accepted && out.SelfSeq > 0 && out.SelfSeq == prevLatest+1 {
				_ = events.WriteCursor(cursor, out.SelfSeq)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return encodeOutput(provider, eventNameFor(provider, eventName), strings.Join(parts, "\n"))
}

// cutColon 剥离单个全角或半角命令冒号，避免连续 TrimPrefix 误吞用户正文开头的第二个冒号。
func cutColon(s string) (string, bool) {
	if rest, ok := strings.CutPrefix(s, "："); ok {
		return rest, true
	}
	if rest, ok := strings.CutPrefix(s, ":"); ok {
		return rest, true
	}
	return s, false
}

// parseRejectCommand 识别用户在对话框中显式输入的打回口令：
// - 「打回：<原因>」或「打回:<原因>」（自动匹配当前目录唯一待验收卡）
// - 「打回 T-002：<原因>」或「打回 T-002:<原因>」（指定任务编号，必须带冒号防普通问句误触发）
func parseRejectCommand(prompt string) (explicitID, reason string, matched bool) {
	s := strings.TrimLeft(prompt, " \t\r\n\u3000")
	if !strings.HasPrefix(s, "打回") {
		return "", "", false
	}
	rest := strings.TrimPrefix(s, "打回")
	// 形式 1：打回：原因 / 打回 : 原因
	trimmedSep := strings.TrimLeft(rest, " \t\u3000")
	if raw, ok := cutColon(trimmedSep); ok {
		return "", normalizeRejectReason(raw), true
	}
	// 形式 2：打回 T-002：原因（支持半角/全角空格，必须带 T-/t- 编号与冒号防普通句子误判）
	if len(rest) == 0 {
		return "", "", false
	}
	firstRune, _ := utf8.DecodeRuneInString(rest)
	if !strings.ContainsRune(" \t\u3000", firstRune) {
		return "", "", false
	}
	afterSpace := strings.TrimLeft(rest, " \t\u3000")
	end := strings.IndexAny(afterSpace, " \t\r\n\u3000:：")
	if end < 0 {
		return "", "", false
	}
	token := afterSpace[:end]
	tail := strings.TrimLeft(afterSpace[end:], " \t\u3000")
	raw, ok := cutColon(tail)
	if !ok {
		return "", "", false
	}
	if !strings.HasPrefix(token, "T-") && !strings.HasPrefix(token, "t-") {
		return "", "", false
	}
	id, err := store.CanonicalID(token)
	if err != nil {
		return "", "", false
	}
	return id, normalizeRejectReason(raw), true
}

func normalizeRejectReason(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var kept []string
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			kept = append(kept, t)
		}
	}
	s := strings.Join(kept, "；")
	if s == "" {
		return "用户在对话中提出修改意见"
	}
	return truncateRunes(s, model.MaxReasonRunes)
}

// executePromptReject 在当前分区安全执行人类口令打回（单次持锁 + ctx 500ms 预算 + 零外部子进程）。
func executePromptReject(ctx context.Context, cfg *config.Config, dataDir, zoneName, resolved, explicitID, reason string) board.HookRejectOutcome {
	if ctx.Err() != nil {
		return board.HookRejectOutcome{}
	}
	// 数据目录尚不存在时不预建空目录，直接提示无待验收任务。
	if fi, err := os.Stat(filepath.Join(dataDir, store.DirTasks)); err != nil || !fi.IsDir() {
		if explicitID != "" {
			return board.HookRejectOutcome{Message: "[AgentBoard] 未在当前分区找到可打回的任务 " + explicitID + "（仅支持打回当前分区的「待验收」任务）。"}
		}
		return board.HookRejectOutcome{Message: "[AgentBoard] 当前目录没有「待验收」任务，未执行打回。"}
	}
	cfgCopy := *cfg
	cfgCopy.DataDir = dataDir
	cfgCopy.SwiftBarPlugin = "" // 绝不在 500ms Hook 热路径拉起外部子进程
	b, err := board.Open(&cfgCopy)
	if err != nil {
		return board.HookRejectOutcome{}
	}
	b.SetOnMutate(nil)
	return b.RejectForHook(ctx, zoneName, resolved, explicitID, reason)
}

var taskMention = regexp.MustCompile(`(?i)(^|[^a-z0-9])T-[0-9]`)

// parseAcceptCommand 识别用户在对话框中显式输入的验收通过口令：
// - 「通过：」或「通过：<下一步需求>」（自动匹配当前目录唯一待验收卡；必须带冒号防普通问句或介词短语误触发）
// - 「通过 T-002」或「通过 T-002：<下一步需求>」（指定编号；编号后若接非空白内容，必须带冒号防「通过 T-002 的日志…」误触发）
// - 「通过：T-002」/「通过：T-002：<下一步需求>」按显式编号严格解析，绝不退回无编号自动匹配而误归档其他卡
func parseAcceptCommand(prompt string) (explicitID string, hasFollowUp bool, matched bool) {
	s := strings.TrimLeft(prompt, " \t\r\n\u3000")
	if !strings.HasPrefix(s, "通过") {
		return "", false, false
	}
	rest := strings.TrimPrefix(s, "通过")
	// 形式 1：通过：... / 通过 : ...
	trimmedSep := strings.TrimLeft(rest, " \t\u3000")
	if raw, ok := cutColon(trimmedSep); ok {
		afterColon := strings.TrimSpace(raw)
		// 若冒号后紧跟 T-/t- 编号（如用户习惯写了「通过：T-024」），按显式编号严格解析，防止误归档同目录其他卡。
		if strings.HasPrefix(afterColon, "T-") || strings.HasPrefix(afterColon, "t-") {
			return parseExplicitAcceptTail(afterColon)
		}
		// 正文里另有编号时意图不明，不能回退到当前目录唯一卡。
		if taskMention.MatchString(afterColon) {
			return "", false, false
		}
		return "", afterColon != "", true
	}
	// 形式 2 & 3：通过 T-002 / 通过 T-002：...
	if len(rest) == 0 {
		return "", false, false
	}
	firstRune, _ := utf8.DecodeRuneInString(rest)
	if !strings.ContainsRune(" \t\u3000", firstRune) {
		return "", false, false
	}
	afterSpace := strings.TrimLeft(rest, " \t\u3000")
	return parseExplicitAcceptTail(afterSpace)
}

func parseExplicitAcceptTail(s string) (explicitID string, hasFollowUp bool, matched bool) {
	end := strings.IndexAny(s, " \t\r\n\u3000:：")
	var token, tail string
	if end < 0 {
		token = s
	} else {
		token = s[:end]
		tail = strings.TrimLeft(s[end:], " \t\u3000")
	}
	if !strings.HasPrefix(token, "T-") && !strings.HasPrefix(token, "t-") {
		return "", false, false
	}
	id, err := store.CanonicalID(token)
	if err != nil {
		return "", false, false
	}
	// 纯编号确认（尾部全空白）
	if strings.TrimSpace(tail) == "" {
		return id, false, true
	}
	// 带后续指令时必须以冒号引导
	raw, ok := cutColon(tail)
	if !ok {
		return "", false, false
	}
	return id, strings.TrimSpace(raw) != "", true
}

// executePromptAccept 在当前分区安全执行人类口令验收归档（单次持锁 + ctx 500ms 预算 + 零外部子进程）。
func executePromptAccept(ctx context.Context, cfg *config.Config, dataDir, zoneName, resolved, explicitID string, hasFollowUp bool) board.HookAcceptOutcome {
	if ctx.Err() != nil {
		return board.HookAcceptOutcome{}
	}
	// 数据目录尚不存在时不预建空目录，直接提示无待验收任务。
	if fi, err := os.Stat(filepath.Join(dataDir, store.DirTasks)); err != nil || !fi.IsDir() {
		if explicitID != "" {
			return board.HookAcceptOutcome{Message: "[AgentBoard] 未在当前分区找到可验收的任务 " + explicitID + "（仅支持验收当前分区的「待验收」任务），未执行归档，请告知用户。"}
		}
		return board.HookAcceptOutcome{Message: "[AgentBoard] 当前目录没有「待验收」任务，未执行归档，请告知用户。"}
	}
	cfgCopy := *cfg
	cfgCopy.DataDir = dataDir
	cfgCopy.SwiftBarPlugin = "" // 绝不在 500ms Hook 热路径拉起外部子进程
	b, err := board.Open(&cfgCopy)
	if err != nil {
		return board.HookAcceptOutcome{}
	}
	b.SetOnMutate(nil)
	return b.AcceptForHook(ctx, zoneName, resolved, explicitID, hasFollowUp)
}

// collectNotifications 分支 B：按会话游标收集未读事件，返回通知文本、当前已知最新 seq 及游标是否已可靠同步。
func collectNotifications(ctx context.Context, provider string, log *events.Log, cursor, dataDir, zoneName, resolved string, now time.Time) (string, int64, bool) {
	all, err := log.ReadAll()
	if err != nil {
		return "", 0, false
	}
	latest := int64(0)
	if len(all) > 0 {
		latest = all[len(all)-1].Seq
	}
	last, err := events.ReadCursor(cursor)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			// 游标文件读取失败（权限等）：静默，且不标记 cursorSynced，防止后续口令覆写游标吞掉未读事件。
			return "", latest, false
		}
		// 老会话刚接入：游标初始化为当前 latest，历史事件不刷屏。
		synced := events.WriteCursor(cursor, latest) == nil
		events.CleanupCursors(dataDir, now, 20)
		return "", latest, synced
	}
	if ctx.Err() != nil {
		return "", latest, false
	}
	// 防御性自愈：若 events.jsonl 曾被手工清空导致 latest < last，重置游标避免会话永久失聪。
	reset := latest < last
	if reset {
		last = 0
	}
	var unread []events.Event
	for _, ev := range all {
		if ev.Seq > last && ev.Zone == zoneName {
			unread = append(unread, ev)
		}
	}
	var relevant []events.Event
	for _, ev := range unread {
		if events.Related(ev.ProjectDir, resolved) ||
			(ev.Type == events.TypeRejected && platformMatches(ev.Platform, provider)) {
			relevant = append(relevant, ev)
		}
	}
	// 无论是否投递，都把游标推到最新：空轮次也不重复扫描旧事件。
	synced := true
	if reset || latest > last {
		synced = events.WriteCursor(cursor, latest) == nil
	}
	if len(relevant) == 0 {
		return "", latest, synced
	}
	sort.Slice(relevant, func(i, j int) bool { return relevant[i].Seq < relevant[j].Seq })
	return buildNotifications(relevant), latest, synced
}

// buildNotifications 拼装通知文本：最多展示最近 5 条，更早的折叠成一行提示。
func buildNotifications(relevant []events.Event) string {
	if len(relevant) == 0 {
		return ""
	}
	shown := relevant
	overflow := 0
	if len(shown) > maxNotifies {
		overflow = len(shown) - maxNotifies
		shown = shown[len(shown)-maxNotifies:]
	}
	var lines []string
	if overflow > 0 {
		lines = append(lines, "另有 "+itoa(overflow)+" 条更早变动，可调 task_list / task_get 查看")
	}
	for _, ev := range shown {
		if line := notifyLine(ev); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// notifyLine 按事件类型生成一行通知。
func notifyLine(ev events.Event) string {
	title := ev.Title
	task := ev.TaskID
	reason := ""
	if ev.Reason != "" {
		reason = "（原因：" + ev.Reason + "）"
	}
	switch ev.Type {
	case events.TypeRejected:
		return "[AgentBoard 通知] 任务 " + task + "「" + title + "」已被用户打回" + reason +
			"，已退回「进行中」，请结合打回原因返工并重新 task_submit_review。"
	case events.TypeAccepted:
		if ev.Reason != "" {
			reason = "（" + ev.Reason + "）"
		}
		return "[AgentBoard 通知] 任务 " + task + "「" + title + "」已被用户验收通过并归档" + reason + "。"
	case events.TypeVoided:
		return "[AgentBoard 通知] 任务 " + task + "「" + title + "」已被用户作废归档" + reason + "。"
	case events.TypePaused:
		return "[AgentBoard 通知] 任务 " + task + "「" + title + "」已被用户暂停" + reason + "。"
	case events.TypeResumed:
		return "[AgentBoard 通知] 任务 " + task + "「" + title + "」已被用户恢复到「进行中」。"
	case events.TypeStarted:
		platform := ev.Platform
		if platform == "" {
			platform = "未登记"
		}
		return "[AgentBoard 通知] 任务 " + task + "「" + title + "」已被分派开工（平台：" + platform + "）。"
	}
	return ""
}

// platformMatches 报告事件平台是否属于当前 provider 的别名表（大小写不敏感）。
func platformMatches(platform, provider string) bool {
	for _, alias := range providerAliases[provider] {
		if strings.EqualFold(strings.TrimSpace(platform), alias) {
			return true
		}
	}
	return false
}

// eventNameFor 是输出 JSON 里 hookEventName 的取值；Antigravity 走 injectSteps 不需要。
func eventNameFor(provider, event string) string {
	if provider == ProviderClaude || provider == ProviderCodex || provider == ProviderZcode {
		return event
	}
	return ""
}

// encodeOutput 按平台协议封装输出 JSON（单行、不转义 HTML 字符）。
func encodeOutput(provider, eventName, message string) string {
	var out []byte
	switch provider {
	case ProviderClaude, ProviderCodex, ProviderZcode:
		payload := map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName":     eventName,
				"additionalContext": message,
			},
		}
		out, _ = marshalCompact(payload)
	case ProviderAgy:
		payload := map[string]any{
			"injectSteps": []any{
				map[string]any{
					"systemMessage": map[string]any{
						"systemMessage": message,
					},
				},
			},
		}
		out, _ = marshalCompact(payload)
	default:
		return ""
	}
	if out == nil {
		return ""
	}
	return string(out)
}

func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// 不打开看板、不取锁。先完整保留任务摘要，剩余预算只追加能放下的整行。
func appendRelatedMains(ctx context.Context, msg, dataDir string, z *model.Zone, resolved string) string {
	dir := filepath.Join(dataDir, store.DirMains)
	files, err := os.ReadDir(dir)
	if err != nil {
		return msg
	}
	shown := 0
	for _, f := range files {
		if ctx.Err() != nil || shown == 2 {
			break
		}
		id, ok := strings.CutSuffix(f.Name(), ".md")
		if !ok || !f.Type().IsRegular() || !model.ValidMainID(id) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			continue
		}
		m, err := model.UnmarshalMain(data, id)
		if err != nil || m.Zone != z.Name || m.Status != model.MainStatusActive || !z.Allows(m.ProjectDir) || !events.Related(m.ProjectDir, resolved) {
			continue
		}
		line := "\n关联主线：" + id + "「" + truncateRunes(m.Title, 24) + "」（建子卡可传 main_id）"
		if utf8.RuneCountInString(msg)+utf8.RuneCountInString(line) <= maxMessageRunes {
			msg += line
			shown++
		}
	}
	return msg
}
