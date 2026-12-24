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

func TestParseAcceptCommand(t *testing.T) {
	cases := []struct {
		prompt      string
		wantID      string
		wantFollow  bool
		wantMatched bool
	}{
		{"通过：", "", false, true},
		{"通过:", "", false, true},
		{"  通过 ：  接着补齐安全兜底分支", "", true, true},
		{"通过:继续做下一步", "", true, true},
		{"通过 T-024", "T-024", false, true},
		{"通过 t-24  \n ", "T-024", false, true},
		{"通过\u3000T-024：继续做清单调整", "T-024", true, true},
		{"通过 T-024:", "T-024", false, true},
		{"通过 T-024:   ", "T-024", false, true},
		{"通过 T-024：第一步\n第二步", "T-024", true, true},
		// 冒号后紧跟编号按显式编号严格解析，绝不退回无编号自动匹配
		{"通过：T-024", "T-024", false, true},
		{"通过：\nT-024", "T-024", false, true},
		{"通过:\u00a0t-24：继续", "T-024", true, true},
		{"通过：\r\nt-000", "", false, false},
		{"通过：\nT-024 的日志", "", false, false},
		{"通过：【T-999】", "", false, false},
		{"通过：_T-999_", "", false, false},
		{"通过：__t-42__", "", false, false},
		{"通过：继续核对 GPT-5 的结果", "", true, true},
		{"通过：请验收 t-24", "", false, false},
		{"通过 T-024：接着处理 T-025", "T-024", true, true},
		{"通过：t-24  ", "T-024", false, true},
		{"通过：T-024：继续做下一项", "T-024", true, true},
		{"通过：T-024 的日志", "", false, false},
		{"通过：T-000", "", false, false},
		// 仅剥离单个命令分隔冒号，双冒号时保留正文里的第二个冒号
		{"通过：:", "", true, true},
		{"通过:：", "", true, true},
		// 以下自然语言或模糊表述绝不能误触发不可逆归档
		{"通过", "", false, false},
		{"通过。", "", false, false},
		{"通过了", "", false, false},
		{"通过了，继续做下一个", "", false, false},
		{"通过 CLI 跑一下测试", "", false, false},
		{"通过这个方法改一下", "", false, false},
		{"通过 T-024 的日志查一下原因", "", false, false},
		{"通过 T-024\n帮我看看哪里漏了", "", false, false},
		{"通过 T-024 T-025", "", false, false},
		{"通过 T-000：非法编号", "", false, false},
		{"通过 T-abc：非法编号", "", false, false},
		{"请通过：T-024", "", false, false},
		{"打回：不是通过", "", false, false},
	}
	for _, tc := range cases {
		id, follow, matched := parseAcceptCommand(tc.prompt)
		if id != tc.wantID || follow != tc.wantFollow || matched != tc.wantMatched {
			t.Errorf("parseAcceptCommand(%q) = (%q, %v, %v), want (%q, %v, %v)",
				tc.prompt, id, follow, matched, tc.wantID, tc.wantFollow, tc.wantMatched)
		}
	}
}

func TestUserPromptAcceptCommand(t *testing.T) {
	e := newHookEnv(t)
	// 数据目录 tasks 尚不存在时不预建空目录，并给出友好提示（无编号与带编号两条分支）
	outEmpty := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac0","cwd":"`+e.personal+`","prompt":"通过：继续"}`)
	if !strings.Contains(outEmpty, "没有「待验收」任务") {
		t.Fatalf("空目录应提示无待验收任务：%s", outEmpty)
	}
	outEmptyID := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac0","cwd":"`+e.personal+`","prompt":"通过 T-999"}`)
	if !strings.Contains(outEmptyID, "未在当前分区找到可验收的任务 T-999") {
		t.Fatalf("空目录带编号应提示未找到：%s", outEmptyID)
	}
	if _, err := os.Stat(filepath.Join(e.dataDir, store.DirTasks)); !os.IsNotExist(err) {
		t.Fatalf("空目录执行口令验收不应预建 tasks 目录：%v", err)
	}

	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := b.Create(model.CreateInput{Title: "上一阶段交付", ProjectDir: e.personal, Checklist: []string{"条款一", "条款二"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t1.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	// 仅有进行中任务时，无编号与带编号均不得归档
	outDoingNoID := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过：继续"}`)
	if !strings.Contains(outDoingNoID, "没有「待验收」任务") {
		t.Fatalf("仅有进行中任务时无编号通过应提示无待验收：%s", outDoingNoID)
	}
	outDoing := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过 `+t1.ID+`"}`)
	if !strings.Contains(outDoing, "不是「待验收」") {
		t.Fatalf("进行中任务不应被口令归档：%s", outDoing)
	}
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "完成", Verification: "已测"}); err != nil {
		t.Fatal(err)
	}
	// 初始化本会话与同目录另一会话游标
	_ = e.run(ProviderCodex, "", `{"hook_event_name":"SessionStart","session_id":"ac1","cwd":"`+e.personal+`"}`)
	_ = e.run(ProviderClaude, "", `{"hook_event_name":"SessionStart","session_id":"ac-peer","cwd":"`+e.personal+`"}`)

	// 显式编号前的换行不能让唯一的待验收卡被当成目标。
	if out := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过：_T-999_"}`); out != "" {
		t.Fatal("带格式的编号不能触发无编号验收", out)
	}
	missing := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过：\nT-999"}`)
	if got, _, err := b.Get(t1.ID); err != nil || got.Status != model.StatusReview || !strings.Contains(missing, "未在当前分区找到可验收的任务 T-999") {
		t.Fatalf("编号不匹配时不得归档当前卡：%s，%v", missing, err)
	}

	// 单卡「通过：继续做下一步」自动归档并提示建新卡，同时不污染归档正文
	outAccept := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过：接着补齐下一分支"}`)
	if !strings.Contains(outAccept, "已按用户口令自动验收通过并归档 "+t1.ID) || !strings.Contains(outAccept, "请继续处理用户随后的新请求") {
		t.Fatalf("应返回验收通过与续作指引：%s", outAccept)
	}
	if _, _, err := b.Get(t1.ID); err == nil {
		t.Fatalf("归档后活跃目录不应再存在 %s", t1.ID)
	}
	donePath := filepath.Join(e.dataDir, store.DirArchiveDone, t1.ID+".md")
	doneData, err := os.ReadFile(donePath)
	if err != nil {
		t.Fatalf("归档目录应存在 %s：%v", t1.ID, err)
	}
	if strings.Contains(string(doneData), "接着补齐下一分支") {
		t.Fatalf("归档正文不应混入下一任务需求文本：%s", string(doneData))
	}
	archived, err := model.UnmarshalTask(doneData, t1.ID)
	if err != nil || archived.Status != model.StatusDone || !strings.Contains(archived.LatestReviewNote(), "通过口令验收") {
		t.Fatalf("归档内容不符合预期：status=%v note=%q err=%v", archived.Status, archived.LatestReviewNote(), err)
	}
	// 校验 events.jsonl 写入内容及同目录另一会话收到的通知
	evList, err := events.OpenLog(e.dataDir).ReadAll()
	if err != nil || len(evList) == 0 {
		t.Fatalf("应写入验收事件：%v %v", evList, err)
	}
	lastEv := evList[len(evList)-1]
	if lastEv.Type != events.TypeAccepted || lastEv.TaskID != t1.ID || lastEv.Reason != "对话口令验收" {
		t.Fatalf("事件内容不符合预期：%+v", lastEv)
	}
	outPeer := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac-peer","cwd":"`+e.personal+`","prompt":"看看进度"}`)
	if !strings.Contains(outPeer, t1.ID) || !strings.Contains(outPeer, "对话口令验收") {
		t.Fatalf("同目录另一会话应收到验收通知：%s", outPeer)
	}

	// 已归档、已暂停、不存在编号均应拒绝且提示未找到
	outAlreadyDone := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过 `+t1.ID+`"}`)
	if !strings.Contains(outAlreadyDone, "未在当前分区找到可验收的任务 "+t1.ID) {
		t.Fatalf("已归档卡不应重复归档：%s", outAlreadyDone)
	}
	outMissing := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过 T-999"}`)
	if !strings.Contains(outMissing, "未在当前分区找到可验收的任务 T-999") {
		t.Fatalf("不存在编号应报未找到：%s", outMissing)
	}
	tPaused, err := b.Create(model.CreateInput{Title: "暂停中的卡", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Pause(tPaused.ID, "", "暂缓", "下周"); err != nil {
		t.Fatal(err)
	}
	outPaused := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过 `+tPaused.ID+`"}`)
	if !strings.Contains(outPaused, "未在当前分区找到可验收的任务 "+tPaused.ID) {
		t.Fatalf("已暂停任务不应被口令归档：%s", outPaused)
	}

	// 下一轮普通输入：不应重复投递刚才自触发的验收事件
	if outNext := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"继续"}`); outNext != "" {
		t.Fatalf("自触发通过后下一轮不应重复刷屏：%s", outNext)
	}

	// 同目录多张待验收卡：无编号「通过：」绝不猜测；指定编号「通过 T-xxx」与「通过 T-xxx：<下一步>」分别精准归档
	t2, err := b.Create(model.CreateInput{Title: "第二张卡", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	t3, err := b.Create(model.CreateInput{Title: "第三张卡", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	t4, err := b.Create(model.CreateInput{Title: "第四张卡", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{t2.ID, t3.ID, t4.ID} {
		if _, err := b.StartEntry(id, "", board.ProgressInput{Platform: "Claude"}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.SubmitEntry(id, "", model.SubmitInput{Summary: "ok", Verification: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	outAmb := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac2","cwd":"`+e.personal+`","prompt":"通过：继续"}`)
	if !strings.Contains(outAmb, "多个「待验收」任务") || !strings.Contains(outAmb, t2.ID) || !strings.Contains(outAmb, t3.ID) {
		t.Fatalf("多张待验收卡必须拒绝猜测并列号提示：%s", outAmb)
	}
	// 「通过：T-999」冒号接不存在编号绝不退回无编号自动匹配误归档其他卡
	outColonWrongID := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac2","cwd":"`+e.personal+`","prompt":"通过：T-999"}`)
	if !strings.Contains(outColonWrongID, "未在当前分区找到可验收的任务 T-999") {
		t.Fatalf("通过：T-999 应按显式编号严格报错：%s", outColonWrongID)
	}
	// 「通过 T-004：做第五张」指定编号 + 续作
	outExplicitFollow := e.run(ProviderClaude, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac2","cwd":"`+e.personal+`","prompt":"通过 `+t4.ID+`：继续做第五张"}`)
	if !strings.Contains(outExplicitFollow, "已按用户口令自动验收通过并归档 "+t4.ID) || !strings.Contains(outExplicitFollow, "请继续处理用户随后的新请求") {
		t.Fatalf("指定编号带续作应归档并输出续作指引：%s", outExplicitFollow)
	}
	if _, _, err := b.Get(t4.ID); err == nil {
		t.Fatalf("%s 应已归档", t4.ID)
	}
	// 纯编号「通过 T-002」精准归档第二张卡（不带续作文案）
	outPure := e.run(ProviderZcode, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac3","cwd":"`+e.personal+`","prompt":"通过 `+t2.ID+`"}`)
	if !strings.Contains(outPure, "已按用户口令自动验收通过并归档 "+t2.ID) || strings.Contains(outPure, "请继续处理用户随后的新请求") {
		t.Fatalf("纯编号通过应归档且不带多余续作文案：%s", outPure)
	}
	if _, _, err := b.Get(t2.ID); err == nil {
		t.Fatalf("%s 应已归档", t2.ID)
	}
	if got3, _, err := b.Get(t3.ID); err != nil || got3.Status != model.StatusReview {
		t.Fatalf("未指定的 %s 应仍留在待验收：%v %v", t3.ID, got3, err)
	}

	// 同号暂停残留冲突必须阻止归档
	pausedDir := filepath.Join(e.dataDir, store.DirArchivePaused)
	if err := os.MkdirAll(pausedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pausedDir, t3.ID+".md"), []byte("stale paused copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	outConflict := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过 `+t3.ID+`"}`)
	if !strings.Contains(outConflict, "同时存在活跃和暂停副本") {
		t.Fatalf("同号暂停残留应阻止自动归档：%s", outConflict)
	}
	if got3, _, err := b.Get(t3.ID); err != nil || got3.Status != model.StatusReview {
		t.Fatalf("冲突拦截后 %s 应保持待验收：%v %v", t3.ID, got3, err)
	}

	// 跨区任务绝不泄露存在性
	workTask, err := b.Create(model.CreateInput{Title: "工作区机密", ProjectDir: e.work, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(workTask.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(workTask.ID, "", model.SubmitInput{Summary: "ok", Verification: "ok"}); err != nil {
		t.Fatal(err)
	}
	outCross := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"ac1","cwd":"`+e.personal+`","prompt":"通过 `+workTask.ID+`"}`)
	if !strings.Contains(outCross, "未在当前分区找到可验收的任务 "+workTask.ID) || strings.Contains(outCross, "工作区机密") {
		t.Fatalf("跨区指定编号应统一报未找到且不泄密：%s", outCross)
	}
	if gotW, _, err := b.Get(workTask.ID); err != nil || gotW.Status != model.StatusReview {
		t.Fatalf("跨区任务不得被归档：%v %v", gotW, err)
	}
}

func TestPromptAcceptDoesNotSwallowConcurrentEvent(t *testing.T) {
	e := newHookEnv(t)
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := b.Create(model.CreateInput{Title: "待口令验收卡", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t1.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "ok", Verification: "ok"}); err != nil {
		t.Fatal(err)
	}
	_ = e.run(ProviderCodex, "", `{"hook_event_name":"SessionStart","session_id":"conc-ac1","cwd":"`+e.personal+`"}`)

	log := events.OpenLog(e.dataDir)
	if err := log.Append(e.now, events.TypeRejected, "T-088", "并发打回卡", "personal", e.personal, "Codex", "补测"); err != nil {
		t.Fatal(err)
	}
	// 持有目录锁，等 Hook 处理完已有通知，再让另一条事件抢在口令归档之前写入。
	st, err := store.Open(e.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	cursor := events.CursorFilePath(e.dataDir, ProviderCodex, "conc-ac1")
	before, err := log.LatestSeq()
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan string, 1)
	err = st.WithLock(func(*store.Tx) error {
		go func() {
			result <- e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"conc-ac1","cwd":"`+e.personal+`","prompt":"通过：继续做下一步"}`)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if seq, err := events.ReadCursor(cursor); err == nil && seq == before {
				return log.Append(e.now, events.TypeRejected, "T-089", "锁内插队", "personal", e.personal, "Codex", "补测")
			}
			time.Sleep(time.Millisecond)
		}
		return fmt.Errorf("等待本轮通知扫描结束超时")
	})
	if err != nil {
		t.Fatal(err)
	}
	out := <-result
	if strings.Contains(out, "T-089") {
		t.Fatal("插队事件不能出现在扫描已结束的本轮通知中", out)
	}
	next := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"conc-ac1","cwd":"`+e.personal+`","prompt":"继续"}`)
	if !strings.Contains(next, "T-089") {
		t.Fatal("归档时不能把插队的事件标成已读", next)
	}
	if !strings.Contains(out, "已按用户口令自动验收通过并归档 "+t1.ID) {
		t.Fatalf("应返回自动通过确认：%s", out)
	}
	if !strings.Contains(out, "T-088") || !strings.Contains(out, "并发打回卡") {
		t.Fatalf("同轮到达的未读事件不得被吞掉：%s", out)
	}
}

func TestAcceptCommandRespectsCtxTimeoutUnderContendedLock(t *testing.T) {
	e := newHookEnv(t)
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := b.Create(model.CreateInput{Title: "验收锁竞争", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t1.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "完成", Verification: "已查"}); err != nil {
		t.Fatal(err)
	}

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
	released := false
	unlock := func() {
		if !released {
			released = true
			close(release)
			<-done
		}
	}
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_ = Run(ctx, Input{
		Provider:   ProviderCodex,
		ConfigPath: e.cfgPath,
		DataDir:    e.dataDir,
		Stdin:      strings.NewReader(`{"hook_event_name":"UserPromptSubmit","session_id":"lock-ac1","cwd":"` + e.personal + `","prompt":"通过：测锁超时"}`),
	})
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("锁竞争下应尊重 ctx 超时快速返回，实际耗时 %v", elapsed)
	}
	unlock()
	if got, _, err := b.Get(t1.ID); err != nil || got.Status != model.StatusReview {
		t.Fatalf("锁超时后任务应保持待验收：%v %v", got, err)
	}
}

func TestAcceptCommandDirectoryIsolationAndAgyGuard(t *testing.T) {
	e := newHookEnv(t)
	subA := filepath.Join(e.personal, "sub-a")
	subB := filepath.Join(e.personal, "sub-b")
	proj := filepath.Join(e.personal, "proj")
	projOther := filepath.Join(e.personal, "proj-other")
	for _, d := range []string{subA, subB, proj, projOther} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	mkReview := func(title, dir string) string {
		tk, err := b.Create(model.CreateInput{Title: title, ProjectDir: dir, Checklist: []string{"1", "2"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.StartEntry(tk.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.SubmitEntry(tk.ID, "", model.SubmitInput{Summary: "ok", Verification: "ok"}); err != nil {
			t.Fatal(err)
		}
		return tk.ID
	}

	// 1. 父目录绝不自动归档子目录唯一待验收卡
	childID := mkReview("子目录任务", subA)
	file := filepath.Join(subA, "notes.md")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"file","cwd":"`+file+`","prompt":"通过："}`); out != "" {
		t.Fatalf("cwd 是文件时不应触发口令或输出：%s", out)
	}
	outParent := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"dir1","cwd":"`+e.personal+`","prompt":"通过：继续"}`)
	if !strings.Contains(outParent, "子目录存在待验收任务") || !strings.Contains(outParent, childID) {
		t.Fatalf("父目录不应自动归档子目录卡，应列号提示：%s", outParent)
	}
	if got, _, err := b.Get(childID); err != nil || got.Status != model.StatusReview {
		t.Fatalf("子目录任务 %s 必须保持待验收：%v %v", childID, got, err)
	}

	// 2. 兄弟前缀目录 proj vs proj-other 严格隔离
	projOtherID := mkReview("兄弟前缀任务", projOther)
	outPrefix := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"dir2","cwd":"`+proj+`","prompt":"通过：继续"}`)
	if !strings.Contains(outPrefix, "没有「待验收」任务") {
		t.Fatalf("兄弟前缀目录不应命中：%s", outPrefix)
	}
	if got, _, err := b.Get(projOtherID); err != nil || got.Status != model.StatusReview {
		t.Fatalf("兄弟前缀目录任务不得被归档：%v %v", got, err)
	}

	// 3. Antigravity PreInvocation 即使带 prompt=通过： 也绝不触发归档
	outAgy := e.run(ProviderAgy, EventPreInvocation, `{"conversationId":"agy1","workspacePaths":["`+subA+`"],"prompt":"通过："}`)
	if strings.Contains(outAgy, "自动验收通过") {
		t.Fatalf("Antigravity PreInvocation 不应触发口令验收：%s", outAgy)
	}
	if got, _, err := b.Get(childID); err != nil || got.Status != model.StatusReview {
		t.Fatalf("Agy PreInvocation 后任务必须保持待验收：%v %v", got, err)
	}

	// 4. 跨区软链与禁区 cwd 携带「通过：」必须静默拒绝
	denyLink := filepath.Join(e.denied, "link-to-sub")
	if err := os.Symlink(subA, denyLink); err != nil {
		t.Fatal(err)
	}
	if outDeny := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"dir3","cwd":"`+denyLink+`","prompt":"通过："}`); outDeny != "" {
		t.Fatalf("禁区软链携带口令必须静默拒绝：%q", outDeny)
	}
	if got, _, err := b.Get(childID); err != nil || got.Status != model.StatusReview {
		t.Fatalf("禁区软链不得归档任务：%v %v", got, err)
	}

	// 5. 父目录恰有 1 张精确匹配待验收卡时，直接归档该卡而不被子目录其他卡干扰
	parentID := mkReview("父目录精确任务", e.personal)
	outExact := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"dir4","cwd":"`+e.personal+`","prompt":"通过："}`)
	if !strings.Contains(outExact, "已按用户口令自动验收通过并归档 "+parentID) {
		t.Fatalf("精确匹配应优先归档父目录自身卡：%s", outExact)
	}
	if _, _, err := b.Get(parentID); err == nil {
		t.Fatalf("%s 应已归档", parentID)
	}
	if got, _, err := b.Get(childID); err != nil || got.Status != model.StatusReview {
		t.Fatalf("子目录卡 %s 不应受影响：%v %v", childID, got, err)
	}

	// 6. 子目录会话在无直接绑定卡时，可安全命中所属父项目的唯一待验收卡
	parentID2 := mkReview("父项目待验收", e.personal)
	outSub := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"dir5","cwd":"`+subB+`","prompt":"通过："}`)
	if !strings.Contains(outSub, "已按用户口令自动验收通过并归档 "+parentID2) {
		t.Fatalf("子目录会话应命中父项目唯一待验收卡：%s", outSub)
	}
	if _, _, err := b.Get(parentID2); err == nil {
		t.Fatalf("%s 应已归档", parentID2)
	}
}

func TestCorruptCursorPreservesUnreadEvents(t *testing.T) {
	e := newHookEnv(t)
	cursor := events.CursorFilePath(e.dataDir, ProviderCodex, "corrupt")
	if err := events.WriteCursor(cursor, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursor, []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.appendEvent(events.Event{Type: events.TypeRejected, TaskID: "T-088", Title: "未读", Zone: "personal", ProjectDir: e.personal})
	input := `{"hook_event_name":"UserPromptSubmit","session_id":"corrupt","cwd":"` + e.personal + `","prompt":"继续"}`
	if out := e.run(ProviderCodex, "", input); out != "" {
		t.Fatal("游标损坏时应静默", out)
	}
	if data, err := os.ReadFile(cursor); err != nil || string(data) != "bad" {
		t.Fatalf("损坏的游标不能按首次接入处理：%q %v", data, err)
	}
	if err := events.WriteCursor(cursor, 0); err != nil {
		t.Fatal(err)
	}
	if out := e.run(ProviderCodex, "", input); !strings.Contains(out, "T-088") {
		t.Fatal("恢复游标后必须投递尚未消费的事件", out)
	}
}

func TestPromptAcceptDoesNotOverwriteUnreadableCursor(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 进程不受 chmod 0000 读权限限制")
	}
	e := newHookEnv(t)
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := b.Create(model.CreateInput{Title: "待验收卡", ProjectDir: e.personal, Checklist: []string{"1", "2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartEntry(t1.ID, "", board.ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SubmitEntry(t1.ID, "", model.SubmitInput{Summary: "ok", Verification: "ok"}); err != nil {
		t.Fatal(err)
	}
	// 初始化会话游标，记录当前基线 seq
	_ = e.run(ProviderCodex, "", `{"hook_event_name":"SessionStart","session_id":"perm1","cwd":"`+e.personal+`"}`)
	cursorPath := events.CursorFilePath(e.dataDir, ProviderCodex, "perm1")
	beforeSeq, err := events.ReadCursor(cursorPath)
	if err != nil {
		t.Fatal(err)
	}
	// 写入两条未读事件
	log := events.OpenLog(e.dataDir)
	if err := log.Append(e.now, events.TypeStarted, "T-080", "未读事件一", "personal", e.personal, "Codex", ""); err != nil {
		t.Fatal(err)
	}
	if err := log.Append(e.now, events.TypeRejected, "T-081", "未读事件二", "personal", e.personal, "Codex", "原因"); err != nil {
		t.Fatal(err)
	}
	// 模拟游标文件暂时不可读
	if err := os.Chmod(cursorPath, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(cursorPath, 0o600)

	// 触发口令验收产生新事件；因原游标不可读，绝不能覆写游标而吞掉 T-080/T-081
	out := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"perm1","cwd":"`+e.personal+`","prompt":"通过："}`)
	if !strings.Contains(out, "已按用户口令自动验收通过并归档 "+t1.ID) {
		t.Fatalf("口令验收本身应成功：%s", out)
	}
	if err := os.Chmod(cursorPath, 0o600); err != nil {
		t.Fatal(err)
	}
	seq, err := events.ReadCursor(cursorPath)
	if err != nil || seq != beforeSeq {
		t.Fatalf("不可读游标不得被口令操作覆写：seq=%d before=%d err=%v", seq, beforeSeq, err)
	}
	// 权限恢复后下一轮必须仍能收到 seq=1..2 的未读事件
	outRecover := e.run(ProviderCodex, "", `{"hook_event_name":"UserPromptSubmit","session_id":"perm1","cwd":"`+e.personal+`","prompt":"继续"}`)
	if !strings.Contains(outRecover, "T-080") || !strings.Contains(outRecover, "T-081") {
		t.Fatalf("权限恢复后不得丢失未读事件：%s", outRecover)
	}
}
