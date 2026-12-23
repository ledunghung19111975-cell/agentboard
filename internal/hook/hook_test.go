package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentboard/internal/board"
	"agentboard/internal/config"
	"agentboard/internal/events"
	"agentboard/internal/model"
	"agentboard/internal/store"
)

// hookEnv 是 hook 测试沙箱：临时配置 + 数据目录 + 两个分区（personal 可用，work 是另一分区），
// work 里再嵌一个 denyRoot 被 personal 的 deny_roots 排除。
type hookEnv struct {
	t        *testing.T
	root     string
	cfgPath  string
	dataDir  string
	personal string // personal 分区里的项目目录（已解析）
	work     string // work 分区根（已解析）
	denied   string // personal 分区内被 deny_roots 排除的目录（已解析）
	now      time.Time
}

func newHookEnv(t *testing.T) *hookEnv {
	t.Helper()
	root := t.TempDir()
	mkdir := func(parts ...string) string {
		dir := filepath.Join(parts...)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		r, err := model.ResolvePath(dir)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	personal := mkdir(root, "personal", "proj")
	denied := mkdir(root, "personal", "secret")
	work := mkdir(root, "work")
	e := &hookEnv{
		t:        t,
		root:     root,
		cfgPath:  filepath.Join(root, "config.toml"),
		dataDir:  filepath.Join(root, "data"),
		personal: personal,
		work:     work,
		denied:   denied,
		now:      time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
	}
	body := "data_dir = '" + e.dataDir + "'\n\n" +
		"[[zones]]\nname = \"personal\"\nallow_roots = ['" + mkdir(root, "personal") + "']\ndeny_roots = ['" + denied + "']\n\n" +
		"[[zones]]\nname = \"work\"\nallow_roots = ['" + work + "']\n"
	if err := os.WriteFile(e.cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

// run 执行一次 hook，返回 stdout 应输出的那一行（空串 = 零输出）。
func (e *hookEnv) run(provider, event, stdinJSON string) string {
	e.t.Helper()
	return Run(context.Background(), Input{
		Provider:   provider,
		Event:      event,
		Stdin:      strings.NewReader(stdinJSON),
		ConfigPath: e.cfgPath,
		Now:        e.now,
	})
}

// seedTask 直接落一张活跃任务卡到数据目录。
func (e *hookEnv) seedTask(id, zone, projectDir, title, platform string) {
	e.t.Helper()
	t, err := model.NewTask(id, model.CreateInput{
		Title: title, Zone: zone, ProjectDir: projectDir, Platform: platform,
		Checklist: []string{"条款一", "条款二"}, Actor: model.ActorHuman, Now: e.now,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	data, err := model.MarshalTask(t)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.dataDir, "tasks"), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.dataDir, "tasks", id+".md"), data, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// appendEvent 往 events.jsonl 追加一条事件（测试直接写文件，模拟 board 的产出）。
func (e *hookEnv) appendEvent(ev events.Event) {
	e.t.Helper()
	log := events.OpenLog(e.dataDir)
	if err := log.Append(e.now.Add(time.Duration(ev.Seq)*time.Minute), ev.Type, ev.TaskID, ev.Title, ev.Zone, ev.ProjectDir, ev.Platform, ev.Reason); err != nil {
		e.t.Fatal(err)
	}
}

func TestSessionStartWithRelatedCards(t *testing.T) {
	e := newHookEnv(t)
	e.seedTask("T-009", "personal", e.personal, "示例项目-架构图绘制", "Antigravity")
	out := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"s1","cwd":"`+e.personal+`"}`)
	if out == "" {
		t.Fatal("有相关活跃卡时应输出摘要")
	}
	var payload struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("输出不是合法 JSON: %v\n%s", err, out)
	}
	if payload.HookSpecificOutput.HookEventName != EventSessionStart {
		t.Errorf("hookEventName = %s", payload.HookSpecificOutput.HookEventName)
	}
	msg := payload.HookSpecificOutput.AdditionalContext
	for _, want := range []string{"当前分区 personal 活跃任务", "T-009", "示例项目-架构图绘制", "Antigravity", "task_submit_review", "force_new"} {
		if !strings.Contains(msg, want) {
			t.Errorf("摘要缺 %q：%s", want, msg)
		}
	}
	if len([]rune(msg)) > maxMessageRunes {
		t.Errorf("摘要超 400 字：%d", len([]rune(msg)))
	}
	// 游标已初始化为最新事件序号（当前无事件 = 0）。
	cursor := events.CursorFilePath(e.dataDir, ProviderClaude, "s1")
	if seq, err := events.ReadCursor(cursor); err != nil || seq != 0 {
		t.Errorf("SessionStart 游标应初始化为 0：%d %v", seq, err)
	}
}

func TestSessionStartSubdirRelated(t *testing.T) {
	e := newHookEnv(t)
	e.seedTask("T-010", "personal", e.personal, "子目录相关", "Codex")
	docs := filepath.Join(e.personal, "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	// cwd 是 projectDir 的子目录：也算相关。
	out := e.run(ProviderCodex, "", `{"hook_event_name":"SessionStart","session_id":"s2","cwd":"`+docs+`"}`)
	if out == "" || !strings.Contains(out, "T-010") {
		t.Errorf("子目录会话应看到父目录的卡：%s", out)
	}
}

func TestSessionStartNoCards(t *testing.T) {
	e := newHookEnv(t)
	out := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"s3","cwd":"`+e.personal+`"}`)
	if out == "" {
		t.Fatal("无相关卡时应输出单行建卡提醒")
	}
	var payload struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatal(err)
	}
	msg := payload.HookSpecificOutput.AdditionalContext
	if !strings.Contains(msg, "本目录暂无活跃卡") || strings.Contains(msg, "\n") {
		t.Errorf("无卡时应为单行提醒：%q", msg)
	}
}

func TestFailClosedSilent(t *testing.T) {
	e := newHookEnv(t)
	cases := []struct {
		name string
		in   string
	}{
		{"deny_roots 禁区", `{"hook_event_name":"SessionStart","session_id":"x","cwd":"` + e.denied + `"}`},
		{"未命中任何分区", `{"hook_event_name":"SessionStart","session_id":"x","cwd":"` + e.root + `"}`},
		{"不存在的目录", `{"hook_event_name":"SessionStart","session_id":"x","cwd":"` + filepath.Join(e.root, "ghost") + `"}`},
		{"cwd 为空", `{"hook_event_name":"SessionStart","session_id":"x","cwd":""}`},
		{"cwd 缺字段", `{"hook_event_name":"SessionStart","session_id":"x"}`},
		{"session_id 为空", `{"hook_event_name":"SessionStart","session_id":"","cwd":"` + e.personal + `"}`},
		{"session_id 含路径分隔符", `{"hook_event_name":"SessionStart","session_id":"a/b","cwd":"` + e.personal + `"}`},
		{"事件名无法识别", `{"hook_event_name":"PostToolUse","session_id":"x","cwd":"` + e.personal + `"}`},
		{"stdin 非法 JSON", `{broken`},
		{"stdin 空输入", ``},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if out := e.run(ProviderClaude, "", c.in); out != "" {
				t.Errorf("必须静默零输出，得到 %q", out)
			}
		})
	}
	// 禁区调用不得创建游标（不留下任何痕迹）。
	if _, err := os.Stat(filepath.Join(e.dataDir, "hook_cursors")); !os.IsNotExist(err) {
		t.Error("禁区会话不得写入游标目录")
	}
}

func TestUnknownProviderSilent(t *testing.T) {
	e := newHookEnv(t)
	if out := e.run("gemini", EventSessionStart, `{"conversationId":"x","cwd":"`+e.personal+`"}`); out != "" {
		t.Errorf("未知平台必须静默：%q", out)
	}
}

func TestCrossZoneEventNotDelivered(t *testing.T) {
	e := newHookEnv(t)
	// work 区任务被打回；personal 区会话绝不能收到。
	e.appendEvent(events.Event{Seq: 1, Type: events.TypeRejected, TaskID: "T-099", Title: "工作区任务",
		Zone: "work", ProjectDir: e.work, Platform: "Codex", Reason: "不合格"})
	// 先 SessionStart 建游标（latest=1）。
	e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"s5","cwd":"`+e.personal+`"}`)
	// 追加一条更新的跨区事件，游标之后。
	e.appendEvent(events.Event{Seq: 2, Type: events.TypeRejected, TaskID: "T-099", Title: "工作区任务",
		Zone: "work", ProjectDir: e.work, Platform: "Codex", Reason: "仍不合格"})
	out := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"s5","cwd":"`+e.personal+`"}`)
	if out != "" {
		t.Errorf("跨区事件绝不能投递：%q", out)
	}
}

func TestDeliverRejectedToRelatedSession(t *testing.T) {
	e := newHookEnv(t)
	e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"s6","cwd":"`+e.personal+`"}`)
	e.appendEvent(events.Event{Seq: 1, Type: events.TypeRejected, TaskID: "T-009", Title: "看板",
		Zone: "personal", ProjectDir: e.personal, Platform: "Antigravity", Reason: "接口字段越界"})
	out := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"s6","cwd":"`+e.personal+`"}`)
	if out == "" {
		t.Fatal("相关打回事件应投递")
	}
	var payload struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("非法 JSON: %v", err)
	}
	if payload.HookSpecificOutput.HookEventName != EventUserPrompt {
		t.Errorf("hookEventName = %s", payload.HookSpecificOutput.HookEventName)
	}
	msg := payload.HookSpecificOutput.AdditionalContext
	for _, want := range []string{"T-009", "打回", "接口字段越界", "task_submit_review"} {
		if !strings.Contains(msg, want) {
			t.Errorf("通知缺 %q：%s", want, msg)
		}
	}
	// 同一事件只投递一次：游标推进后二次调用零输出。
	if out := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"s6","cwd":"`+e.personal+`"}`); out != "" {
		t.Errorf("游标推进后应零输出：%q", out)
	}
}

func TestRejectedDeliveredByPlatformAlias(t *testing.T) {
	e := newHookEnv(t)
	// 事件与 cwd 无路径关系，但打回平台是 antigravity：agy 会话按平台别名收到。
	e.run(ProviderAgy, EventSessionStart, `{"conversationId":"a1","workspacePaths":["`+e.personal+`"]}`)
	other := filepath.Join(e.root, "personal", "另一个项目")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	otherResolved, err := model.ResolvePath(other)
	if err != nil {
		t.Fatal(err)
	}
	e.appendEvent(events.Event{Seq: 1, Type: events.TypeRejected, TaskID: "T-020", Title: "别处的卡",
		Zone: "personal", ProjectDir: otherResolved, Platform: "Antigravity", Reason: "改错方向"})
	out := e.run(ProviderAgy, EventPreInvocation, `{"conversationId":"a1","workspacePaths":["`+e.personal+`"]}`)
	if out == "" {
		t.Fatal("打回事件应按平台别名投递给 agy 会话")
	}
	// Claude 会话（同 cwd，同事件）不该收到：路径不相关且平台不匹配。
	e2 := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"c1","cwd":"`+e.personal+`"}`)
	_ = e2
	// c1 的游标建在 latest（1），不会重复收旧事件——直接再补一条 claude 平台的打回来验证投递路径。
	e.appendEvent(events.Event{Seq: 2, Type: events.TypeRejected, TaskID: "T-021", Title: "Claude的卡",
		Zone: "personal", ProjectDir: otherResolved, Platform: "claude", Reason: "错字"})
	out2 := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"c1","cwd":"`+e.personal+`"}`)
	if out2 == "" || !strings.Contains(out2, "T-021") {
		t.Errorf("claude 平台的打回应投递给 claude 会话：%q", out2)
	}
	// agy 输出必须是 injectSteps 结构。
	var agyPayload struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(out), &agyPayload); err != nil {
		t.Fatalf("agy 输出不是合法 injectSteps JSON: %v\n%s", err, out)
	}
	if len(agyPayload.InjectSteps) != 1 || !strings.Contains(agyPayload.InjectSteps[0].SystemMessage.SystemMessage, "T-020") {
		t.Errorf("injectSteps 内容不对：%s", out)
	}
}

func TestColdStartOldSessionNoFlood(t *testing.T) {
	e := newHookEnv(t)
	// 先积累事件，再让「老会话」首次调用 UserPromptSubmit（没有游标）：必须静默初始化，不刷历史。
	e.appendEvent(events.Event{Seq: 1, Type: events.TypeRejected, TaskID: "T-001", Title: "旧事件",
		Zone: "personal", ProjectDir: e.personal, Platform: "Codex", Reason: "历史"})
	out := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"old","cwd":"`+e.personal+`"}`)
	if out != "" {
		t.Errorf("老会话冷启动必须静默：%q", out)
	}
	cursor := events.CursorFilePath(e.dataDir, ProviderClaude, "old")
	if seq, err := events.ReadCursor(cursor); err != nil || seq != 1 {
		t.Errorf("冷启动游标应初始化为 latest=1：%d %v", seq, err)
	}
	// 之后的新事件正常投递。
	e.appendEvent(events.Event{Seq: 2, Type: events.TypeAccepted, TaskID: "T-001", Title: "旧事件",
		Zone: "personal", ProjectDir: e.personal})
	out = e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"old","cwd":"`+e.personal+`"}`)
	if out == "" || !strings.Contains(out, "验收通过") {
		t.Errorf("新事件应投递：%q", out)
	}
}

func TestPathPrefixTrap(t *testing.T) {
	e := newHookEnv(t)
	// 任务在 /root/proj，会话在 /root/proj-other：绝不误判为相关。
	other := filepath.Join(e.root, "personal", "proj-other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	otherResolved, err := model.ResolvePath(other)
	if err != nil {
		t.Fatal(err)
	}
	e.seedTask("T-001", "personal", e.personal, "真项目", "")
	out := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"p1","cwd":"`+otherResolved+`"}`)
	if strings.Contains(out, "T-001") {
		t.Errorf("前缀陷阱：/proj 与 /proj-other 误判为相关：%q", out)
	}
	if out == "" {
		t.Fatal("无相关卡仍应输出单行提醒")
	}
}

func TestCorruptStateSilent(t *testing.T) {
	e := newHookEnv(t)
	if err := os.MkdirAll(e.dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// events.jsonl 损坏。
	if err := os.WriteFile(filepath.Join(e.dataDir, "events.jsonl"), []byte("这不是{{json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"c","cwd":"`+e.personal+`"}`); out != "" {
		t.Errorf("事件文件损坏必须静默：%q", out)
	}
	// 配置损坏。
	if err := os.WriteFile(e.cfgPath, []byte("数据坏了 [[["), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"c","cwd":"`+e.personal+`"}`); out != "" {
		t.Errorf("配置损坏必须静默：%q", out)
	}
	// 不 panic 即通过（Run 正常返回）。
}

func TestOverflowFolded(t *testing.T) {
	e := newHookEnv(t)
	e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"o1","cwd":"`+e.personal+`"}`)
	for i := 1; i <= 7; i++ {
		e.appendEvent(events.Event{Seq: int64(i), Type: events.TypeResumed, TaskID: "T-00" + string(rune('0'+i)), Title: "卡",
			Zone: "personal", ProjectDir: e.personal})
	}
	out := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"o1","cwd":"`+e.personal+`"}`)
	if out == "" {
		t.Fatal("有未读事件应投递")
	}
	var payload struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatal(err)
	}
	msg := payload.HookSpecificOutput.AdditionalContext
	if !strings.Contains(msg, "另有 2 条更早变动") {
		t.Errorf("超出 5 条应折叠提示：%s", msg)
	}
	notifyCount := strings.Count(msg, "[AgentBoard 通知]")
	if notifyCount != maxNotifies {
		t.Errorf("应恰好展示 5 条通知，实际 %d：%s", notifyCount, msg)
	}
}

func TestStdinOversizeSilent(t *testing.T) {
	e := newHookEnv(t)
	big := `{"hook_event_name":"SessionStart","session_id":"x","cwd":"` + e.personal + `","pad":"` + strings.Repeat("p", maxStdinBytes) + `"}`
	if out := Run(context.Background(), Input{Provider: ProviderClaude, Stdin: bytes.NewBufferString(big),
		ConfigPath: e.cfgPath, Now: e.now}); out != "" {
		t.Errorf("超过 256KiB 的输入必须静默丢弃：%d 字节输出", len(out))
	}
}

func TestContextDeadlineSilent(t *testing.T) {
	e := newHookEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out := Run(ctx, Input{Provider: ProviderClaude, Stdin: strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"x","cwd":"` + e.personal + `"}`),
		ConfigPath: e.cfgPath, Now: e.now}); out != "" {
		t.Errorf("已取消的上下文必须静默：%q", out)
	}
}

func TestNotifyLines(t *testing.T) {
	base := events.Event{TaskID: "T-001", Title: "标题", Zone: "personal"}
	cases := []struct {
		ev   events.Event
		want []string
	}{
		{events.Event{Type: events.TypeAccepted, TaskID: "T-012", Title: "A"}, []string{"T-012", "验收通过并归档"}},
		{events.Event{Type: events.TypeVoided, TaskID: "T-010", Title: "A", Reason: "误建"}, []string{"T-010", "作废", "误建"}},
		{events.Event{Type: events.TypePaused, TaskID: "T-008", Title: "A", Reason: "等依赖"}, []string{"T-008", "暂停", "等依赖"}},
		{events.Event{Type: events.TypeResumed, TaskID: "T-008", Title: "A"}, []string{"T-008", "恢复到「进行中」"}},
		{events.Event{Type: events.TypeStarted, TaskID: "T-015", Title: "A", Platform: "ZCode"}, []string{"T-015", "分派开工", "ZCode"}},
		{events.Event{Type: events.TypeStarted, TaskID: "T-015", Title: "A"}, []string{"T-015", "分派开工", "未登记"}},
	}
	for i, c := range cases {
		got := notifyLine(c.ev)
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("用例 %d：%q 缺 %q", i, got, want)
			}
		}
	}
	// 未知类型零输出。
	if got := notifyLine(events.Event{Type: "unknown"}); got != "" {
		t.Errorf("未知事件类型应零输出：%q", got)
	}
	_ = base
}

func TestPlatformAliasMatching(t *testing.T) {
	cases := []struct {
		platform, provider string
		want               bool
	}{
		{"Antigravity", "agy", true},
		{"antigravity", "agy", true},
		{"AGY", "agy", true},
		{"Codex", "codex", true},
		{"claude", "claude", true},
		{"ZCode", "zcode", true},
		{"Antigravity", "claude", false},
		{"ZCode", "agy", false},
		{"", "agy", false},
	}
	for _, c := range cases {
		if got := platformMatches(c.platform, c.provider); got != c.want {
			t.Errorf("platformMatches(%q, %q) = %v，期望 %v", c.platform, c.provider, got, c.want)
		}
	}
}

func TestAgyWorkspacePathsPreferred(t *testing.T) {
	e := newHookEnv(t)
	// cwd 字段指向别处，workspacePaths[0] 优先：以 workspacePaths 判分区。
	stdin := `{"conversationId":"w1","workspacePaths":["` + e.personal + `"],"cwd":"` + e.work + `"}`
	out := e.run(ProviderAgy, EventSessionStart, stdin)
	if out == "" || !strings.Contains(out, "personal") {
		t.Errorf("应按 workspacePaths[0] 判分区（personal）：%q", out)
	}
}

func TestSessionStartBudgetStrict(t *testing.T) {
	e := newHookEnv(t)
	// 10 张相关卡、每张超长标题：总长必须严格 ≤ 400 字，且折叠行提示存在。
	for i := 1; i <= 10; i++ {
		id := "T-" + fmt.Sprintf("%03d", i)
		e.seedTask(id, "personal", e.personal, "超长标题卡片"+strings.Repeat("细", 60), "Codex")
	}
	out := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"b1","cwd":"`+e.personal+`"}`)
	var payload struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("非法 JSON: %v", err)
	}
	msg := payload.HookSpecificOutput.AdditionalContext
	if n := len([]rune(msg)); n > maxMessageRunes {
		t.Errorf("摘要 %d 字超过 %d 上限：%s", n, maxMessageRunes, msg)
	}
	if !strings.Contains(msg, "另有 ") || !strings.Contains(msg, " 张相关卡") {
		t.Errorf("多卡场景应展示准确折叠计数：%s", msg)
	}
	if !strings.Contains(msg, "规则：凡动手改动文件") {
		t.Errorf("规则行必须保留：%s", msg)
	}
}

func TestParseRejectCommand(t *testing.T) {
	cases := []struct {
		prompt  string
		wantID  string
		wantMsg string
		wantOK  bool
	}{
		{"打回：只要逐行审核\n删掉成本率", "", "只要逐行审核；删掉成本率", true},
		{"  打回: 改一下格式", "", "改一下格式", true},
		{"打回 T-002：删掉上期比较", "T-002", "删掉上期比较", true},
		{"打回 t-2：改一下表头", "T-002", "改一下表头", true},
		{"打回　T-002：全角空格后指定编号", "T-002", "全角空格后指定编号", true},
		{"打回：", "", "用户在对话中提出修改意见", true},
		{"打回 T-002 为什么还没过？", "", "", false},
		{"打回 T-002", "", "", false},
		{"打回之后怎么处理？", "", "", false},
		{"帮我看看这个表为什么被打了回", "", "", false},
		{"正常对话内容", "", "", false},
	}
	for _, tc := range cases {
		id, reason, ok := parseRejectCommand(tc.prompt)
		if ok != tc.wantOK || id != tc.wantID || reason != tc.wantMsg {
			t.Errorf("parseRejectCommand(%q) = (%q,%q,%v), want (%q,%q,%v)",
				tc.prompt, id, reason, ok, tc.wantID, tc.wantMsg, tc.wantOK)
		}
	}
}

func TestUserPromptRejectCommandEndToEnd(t *testing.T) {
	e := newHookEnv(t)
	// 用 board 建卡并推进到待验收
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := b.Create(model.CreateInput{
		Title:      "审核荐药结果",
		ProjectDir: e.personal,
		Checklist:  []string{"条款1", "条款2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t1.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "完成", Verification: "已查"}); err != nil {
		t.Fatal(err)
	}
	// 先建一张 work 分区待验收卡，检验跨区不可打回
	tw, err := b.Create(model.CreateInput{
		Title:      "公司机密任务",
		ProjectDir: e.work,
		Checklist:  []string{"a", "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(tw.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(tw.ID, "", model.SubmitInput{Summary: "完成", Verification: "已查"}); err != nil {
		t.Fatal(err)
	}

	// 初始化会话游标
	_ = e.run(ProviderCodex, "", `{"hook_event_name":"SessionStart","session_id":"rj1","cwd":"`+e.personal+`"}`)

	// 跨区打回必须被拦截，且不泄密
	outCross := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"rj1","cwd":"`+e.personal+`","prompt":"打回 `+tw.ID+`：试试跨区"}`)
	if !strings.Contains(outCross, "未在当前分区找到") || strings.Contains(outCross, "公司机密任务") {
		t.Fatalf("跨区打回应拒绝且不泄密：%s", outCross)
	}
	if got, _, err := b.Get(tw.ID); err != nil || got.Status != model.StatusReview {
		t.Fatalf("跨区任务不应被改动：%v %v", got, err)
	}

	// 同目录唯一待验收卡：无编号口令自动打回
	out := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"rj1","cwd":"`+e.personal+`","prompt":"打回：只要逐行审核\n删掉成本率"}`)
	if !strings.Contains(out, "已按用户口令自动打回 "+t1.ID) || !strings.Contains(out, "只要逐行审核；删掉成本率") {
		t.Fatalf("应返回自动打回确认：%s", out)
	}
	got, _, err := b.Get(t1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusDoing || got.Owner != model.OwnerAgent {
		t.Fatalf("任务应退回进行中并交还 Agent：status=%s owner=%s", got.Status, got.Owner)
	}

	// 下一轮普通输入：不应重复投递刚才自触发的打回事件
	outNext := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"rj1","cwd":"`+e.personal+`","prompt":"继续"}`)
	if outNext != "" {
		t.Fatalf("自触发打回后下一轮不应重复刷屏：%s", outNext)
	}

	// 同目录存在 2 张待验收卡时，无编号「打回：」绝不猜测，提示指定编号；指定编号可精准打回
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "重交", Verification: "复核"}); err != nil {
		t.Fatal(err)
	}
	t2, err := b.Create(model.CreateInput{Title: "第二张卡", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t2.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(t2.ID, "", model.SubmitInput{Summary: "完成", Verification: "已查"}); err != nil {
		t.Fatal(err)
	}
	outAmb := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"rj1","cwd":"`+e.personal+`","prompt":"打回：再改一下"}`)
	if !strings.Contains(outAmb, "多个「待验收」任务") || !strings.Contains(outAmb, t1.ID) || !strings.Contains(outAmb, t2.ID) {
		t.Fatalf("多张待验收卡应提示指定编号：%s", outAmb)
	}
	outExplicit := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"rj1","cwd":"`+e.personal+`","prompt":"打回 `+t2.ID+`：改第二张"}`)
	if !strings.Contains(outExplicit, "已按用户口令自动打回 "+t2.ID) {
		t.Fatalf("显式指定编号应精准打回：%s", outExplicit)
	}
	if got2, _, err := b.Get(t2.ID); err != nil || got2.Status != model.StatusDoing {
		t.Fatalf("指定卡应退回进行中：%v %v", got2, err)
	}
	if got1, _, err := b.Get(t1.ID); err != nil || got1.Status != model.StatusReview {
		t.Fatalf("未指定卡应仍留在待验收：%v %v", got1, err)
	}
}

func TestCrossZoneAndDenyRootSymlinksRejected(t *testing.T) {
	e := newHookEnv(t)
	e.seedTask("T-001", "personal", e.personal, "个人隐私任务", "Codex")

	// work/link -> personal（跨区软链必须 fail-closed 拦截）
	crossLink := filepath.Join(e.work, "cross-link")
	if err := os.Symlink(e.personal, crossLink); err != nil {
		t.Fatal(err)
	}
	if out := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"sym1","cwd":"`+crossLink+`"}`); out != "" {
		t.Errorf("跨区软链必须静默拒绝且不泄密，得到：%q", out)
	}

	// denied/link -> personal（deny_roots 下软链必须 fail-closed 拦截）
	denyLink := filepath.Join(e.denied, "deny-link")
	if err := os.Symlink(e.personal, denyLink); err != nil {
		t.Fatal(err)
	}
	if out := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"sym2","cwd":"`+denyLink+`"}`); out != "" {
		t.Errorf("deny_roots 软链必须静默拒绝且不泄密，得到：%q", out)
	}

	// 相对路径 cwd 必须 fail-closed 拒绝
	if out := e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"rel1","cwd":"relative/path"}`); out != "" {
		t.Errorf("相对路径 cwd 必须静默拒绝，得到：%q", out)
	}
}

func TestAgyRootConversationIDFallback(t *testing.T) {
	e := newHookEnv(t)
	out := e.run(ProviderAgy, EventSessionStart, `{"rootConversationId":"root-conv-1","workspacePaths":["`+e.personal+`"]}`)
	if out == "" || !strings.Contains(out, "injectSteps") {
		t.Fatalf("应支持 rootConversationId 兜底：%q", out)
	}
	if _, err := os.Stat(events.CursorFilePath(e.dataDir, ProviderAgy, "root-conv-1")); err != nil {
		t.Fatalf("应为 rootConversationId 建游标：%v", err)
	}
}

func TestRejectCommandRespectsCtxTimeoutUnderContendedLock(t *testing.T) {
	e := newHookEnv(t)
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := b.Create(model.CreateInput{Title: "锁竞争测试", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t1.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "完成", Verification: "已查"}); err != nil {
		t.Fatal(err)
	}

	// 在另一 goroutine 中持续占住数据目录锁，确认 Hook 在 150ms ctx 超时内快速返回而不卡死 5s。
	st, err := store.Open(e.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = st.WithLock(func(*store.Tx) error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	defer func() {
		close(release)
		<-done
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_ = Run(ctx, Input{
		Provider:   ProviderCodex,
		ConfigPath: e.cfgPath,
		DataDir:    e.dataDir,
		Stdin:      strings.NewReader(`{"hook_event_name":"UserPromptSubmit","session_id":"lock1","cwd":"` + e.personal + `","prompt":"打回：测锁超时"}`),
	})
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("锁竞争下应尊重 ctx 超时快速返回，实际耗时 %v", elapsed)
	}
}

func TestPromptRejectDoesNotSwallowConcurrentEvent(t *testing.T) {
	e := newHookEnv(t)
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := b.Create(model.CreateInput{Title: "待打回卡", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t1.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "ok", Verification: "ok"}); err != nil {
		t.Fatal(err)
	}
	// 初始化游标到当前 latestSeq
	_ = e.run(ProviderCodex, "", `{"hook_event_name":"SessionStart","session_id":"conc1","cwd":"`+e.personal+`"}`)

	// 先在后台写一条未读事件（如另一张卡被验收）
	log := events.OpenLog(e.dataDir)
	if err := log.Append(e.now, events.TypeAccepted, "T-099", "并发验收卡", "personal", e.personal, "Codex", ""); err != nil {
		t.Fatal(err)
	}

	// 用户发「打回：」触发自动打回：既应打回 T-001，也应投递未读事件 T-099（不吞掉并发事件）。
	out := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"conc1","cwd":"`+e.personal+`","prompt":"打回：改一下"}`)
	if !strings.Contains(out, "已按用户口令自动打回 "+t1.ID) {
		t.Fatalf("应返回自动打回确认：%s", out)
	}
	if !strings.Contains(out, "T-099") || !strings.Contains(out, "并发验收卡") {
		t.Fatalf("与打回同轮到达的未读事件不得被吞掉：%s", out)
	}
}

func TestEventsTruncatedDoesNotStallCursor(t *testing.T) {
	e := newHookEnv(t)
	log := events.OpenLog(e.dataDir)
	for i := 0; i < 5; i++ {
		if err := log.Append(e.now, events.TypeStarted, "T-001", "旧任务", "personal", e.personal, "Codex", ""); err != nil {
			t.Fatal(err)
		}
	}
	// 会话游标停在 seq=5
	_ = e.run(ProviderCodex, "", `{"hook_event_name":"SessionStart","session_id":"tr1","cwd":"`+e.personal+`"}`)
	// 模拟 events.jsonl 被外部清空（但 events_seq.txt 保留，或即使也被删除也能自愈）
	if err := os.Remove(filepath.Join(e.dataDir, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.dataDir, "events_seq.txt")); err != nil {
		t.Fatal(err)
	}
	// 此时新事件从 seq=1 重新产生，旧会话游标（5 > 1）必须自愈并投递新事件。
	if err := log.Append(e.now, events.TypeAccepted, "T-002", "清空后新验收", "personal", e.personal, "Codex", ""); err != nil {
		t.Fatal(err)
	}
	out := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"tr1","cwd":"`+e.personal+`"}`)
	if !strings.Contains(out, "T-002") || !strings.Contains(out, "清空后新验收") {
		t.Fatalf("events.jsonl 被重建后旧会话游标应自愈并投递新事件：%q", out)
	}
}

func TestZcodeSessionAndPromptReject(t *testing.T) {
	e := newHookEnv(t)
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := b.Create(model.CreateInput{Title: "ZCode 任务", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t1.ID, "", board.ProgressInput{Platform: "ZCode"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "ok", Verification: "ok"}); err != nil {
		t.Fatal(err)
	}
	outStart := e.run(ProviderZcode, "", `{"hook_event_name":"SessionStart","session_id":"zc1","cwd":"`+e.personal+`"}`)
	if !strings.Contains(outStart, "hookSpecificOutput") || !strings.Contains(outStart, t1.ID) {
		t.Fatalf("ZCode SessionStart 应注入摘要：%q", outStart)
	}
	outReject := e.run(ProviderZcode, "", `{"hook_event_name":"UserPromptSubmit","session_id":"zc1","cwd":"`+e.personal+`","prompt":"打回：表格精简一下"}`)
	if !strings.Contains(outReject, "已按用户口令自动打回 "+t1.ID) || !strings.Contains(outReject, "表格精简一下") {
		t.Fatalf("ZCode UserPromptSubmit 应支持口令打回：%q", outReject)
	}
	if got, _, err := b.Get(t1.ID); err != nil || got.Status != model.StatusDoing {
		t.Fatalf("ZCode 口令打回后任务应退回进行中：%v %v", got, err)
	}
}

func TestMainContextAndAcceptedNotice(t *testing.T) {
	ev := events.Event{Type: events.TypeAccepted, TaskID: "T-001", Title: "阶段"}
	if line := notifyLine(ev); !strings.HasSuffix(line, "已被用户验收通过并归档。") {
		t.Fatal(line)
	}
	ev.Reason = "已派生下一步 T-002"
	if line := notifyLine(ev); !strings.HasSuffix(line, "已被用户验收通过并归档（已派生下一步 T-002）。") {
		t.Fatal(line)
	}
	e := newHookEnv(t)
	st, err := store.Open(e.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	err = st.WithLock(func(tx *store.Tx) error {
		for i, dir := range []string{e.personal, e.personal, e.personal, e.denied} {
			m := &model.MainLine{ID: fmt.Sprintf("M-%03d", i+1), Title: strings.Repeat("长", 200), Status: model.MainStatusActive, Zone: "personal", ProjectDir: dir}
			if _, err := tx.SaveMain(m, ""); err != nil {
				return err
			}
		}
		read := func(cwd string) string {
			return e.run(ProviderClaude, "", fmt.Sprintf(`{"hook_event_name":"SessionStart","session_id":"demo","cwd":%q}`, cwd))
		}
		if out := read(e.denied); out != "" {
			t.Fatalf("禁区输出 %s", out)
		}
		out := read(e.personal)
		if !strings.Contains(out, "本目录暂无活跃卡") || strings.Count(out, "关联主线：") != 2 || strings.Contains(out, strings.Repeat("长", 24)) || !strings.Contains(out, "main_id") {
			t.Fatal(out)
		}
		for i := 1; i <= 12; i++ {
			e.seedTask(fmt.Sprintf("T-%03d", i), "personal", e.personal, strings.Repeat("测", 100), "Codex")
		}
		var resp struct {
			Output struct {
				Msg string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(read(e.personal)), &resp); err != nil {
			return err
		}
		if len([]rune(resp.Output.Msg)) > 400 || !strings.Contains(resp.Output.Msg, "T-001") {
			t.Fatal(resp)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
