package mcp

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentboard/internal/board"
	"agentboard/internal/config"
	"agentboard/internal/model"
	"agentboard/internal/version"
)

// fixture 是两个分区的临时目录：personal 里有一个项目目录，work 是另一个分区。
type fixture struct {
	dataDir  string
	zones    model.Zones
	personal string // personal 分区里的项目目录，已解析
	literal  string // personal 的未解析写法；macOS 临时目录在系统软链下，两者并不相等
	root     string // personal 分区根，未解析写法
	work     string // work 分区根，已解析
	outside  string // 不属于任何分区，已解析
	link     string // 分区内的跨区软链：字面在 personal，真实在 work
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base := t.TempDir()
	mk := func(name string) (resolved, literal string) {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		r, err := model.ResolvePath(dir)
		if err != nil {
			t.Fatal(err)
		}
		return r, dir
	}
	personalRoot, rootLiteral := mk("personal")
	personal, personalLiteral := mk(filepath.Join("personal", "项目 目录"))
	work, _ := mk("work")
	outside, _ := mk("outside")
	link := filepath.Join(rootLiteral, "到work的软链")
	if err := os.Symlink(work, link); err != nil {
		t.Fatal(err)
	}
	return &fixture{
		dataDir:  filepath.Join(base, "data"),
		zones:    model.Zones{{Name: "personal", AllowRoots: []string{personalRoot}}, {Name: "work", AllowRoots: []string{work}}},
		personal: personal,
		literal:  personalLiteral,
		root:     rootLiteral,
		work:     work,
		outside:  outside,
		link:     link,
	}
}

// harness 扮演 MCP 客户端：把请求写进服务端 stdin，收集 stdout，并按需应答服务端发来的 roots/list。
type harness struct {
	t         *testing.T
	stdin     *io.PipeWriter
	board     *board.Board
	out       chan string
	roots     []string
	declare   bool // 是否在 initialize 里声明 roots 能力
	decline   bool // 收到 roots/list 时不应答，模拟不守约的客户端
	next      int32
	serverReq int32
	done      chan error
}

func fixed(zone string) Options { return Options{ZoneName: zone} }
func auto() Options             { return Options{AutoZone: true} }

func start(t *testing.T, fx *fixture, opts Options, roots []string, declare bool) *harness {
	t.Helper()
	b, err := board.Open(&config.Config{DataDir: fx.dataDir, Zones: fx.zones})
	if err != nil {
		t.Fatal(err)
	}
	opts.Board = b
	pr, pw := io.Pipe()
	h := &harness{t: t, stdin: pw, board: b, out: make(chan string, 64), roots: roots, declare: declare, done: make(chan error, 1)}
	go func() { h.done <- Run(context.Background(), pr, h, opts) }()
	return h
}

// Write 收集服务端输出的每一行。json.Encoder 一次写完整行，所以每次调用对应一条消息。
func (h *harness) Write(p []byte) (int, error) {
	h.out <- strings.TrimRight(string(p), "\n")
	return len(p), nil
}

func (h *harness) send(v any) {
	h.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.stdin.Write(append(data, '\n')); err != nil {
		h.t.Fatal(err)
	}
}

// reply 应答服务端发来的请求。
func (h *harness) reply(id float64, method string) {
	result := map[string]any{}
	if method == "roots/list" {
		roots := []map[string]any{}
		for _, r := range h.roots {
			roots = append(roots, map[string]any{"uri": "file://" + r, "name": filepath.Base(r)})
		}
		result["roots"] = roots
	}
	h.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (h *harness) request(method string, params any) map[string]any {
	h.t.Helper()
	id := int(atomic.AddInt32(&h.next, 1))
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	h.send(msg)

	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		select {
		case line := <-h.out:
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				h.t.Fatalf("服务端输出了非 JSON 行：%q", line)
			}
			if m["jsonrpc"] != "2.0" {
				h.t.Fatalf("消息缺少 jsonrpc 2.0：%s", line)
			}
			if reqMethod, _ := m["method"].(string); reqMethod != "" {
				if rid, ok := m["id"].(float64); ok {
					atomic.AddInt32(&h.serverReq, 1)
					if !h.decline {
						h.reply(rid, reqMethod)
					}
				}
				continue
			}
			if n, ok := m["id"].(float64); ok && int(n) == id {
				return m
			}
			h.t.Fatalf("收到意料之外的消息：%s", line)
		case <-timer.C:
			h.t.Fatalf("等待 %s 的响应超时", method)
		case err := <-h.done:
			h.t.Fatalf("服务端提前退出：%v", err)
		}
	}
}

func (h *harness) initialize(protocol string) map[string]any {
	h.t.Helper()
	caps := map[string]any{}
	if h.declare {
		caps["roots"] = map[string]any{"listChanged": true}
	}
	r := h.request("initialize", map[string]any{
		"protocolVersion": protocol, "capabilities": caps,
		"clientInfo": map[string]any{"name": "测试客户端", "version": "0"},
	})
	result, ok := r["result"].(map[string]any)
	if !ok {
		h.t.Fatalf("initialize 失败：%v", r)
	}
	h.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return result
}

func (h *harness) close() {
	h.t.Helper()
	h.stdin.Close()
	select {
	case err := <-h.done:
		if err != nil {
			h.t.Errorf("stdin 关闭后应正常退出，实际 %v", err)
		}
	case <-time.After(5 * time.Second):
		h.t.Fatal("关闭 stdin 后服务端没有退出")
	}
}

type toolReply struct {
	isError bool
	data    map[string]any
}

func (r toolReply) code() string {
	c, _ := r.data["code"].(string)
	return c
}

func (r toolReply) message() string {
	m, _ := r.data["message"].(string)
	return m
}

func (r toolReply) taskIDs() []string {
	var ids []string
	if tasks, ok := r.data["tasks"].([]any); ok {
		for _, raw := range tasks {
			ids = append(ids, raw.(map[string]any)["id"].(string))
		}
	}
	return ids
}

func (h *harness) call(name string, args map[string]any) toolReply {
	h.t.Helper()
	r := h.request("tools/call", map[string]any{"name": name, "arguments": args})
	if e, ok := r["error"].(map[string]any); ok {
		h.t.Fatalf("tools/call %s 返回协议错误：%v", name, e)
	}
	result := r["result"].(map[string]any)
	items := result["content"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["type"] != "text" {
		h.t.Fatalf("应返回恰好一段 text 内容：%v", result)
	}
	tr := toolReply{isError: result["isError"] == true}
	if err := json.Unmarshal([]byte(items[0].(map[string]any)["text"].(string)), &tr.data); err != nil {
		h.t.Fatalf("工具结果正文不是 JSON：%v", items[0])
	}
	return tr
}

func wantRejected(t *testing.T, r toolReply, code string) {
	t.Helper()
	if !r.isError || r.code() != code {
		t.Fatalf("想要 isError 且错误码 %s，实际 isError=%v code=%q msg=%q", code, r.isError, r.code(), r.message())
	}
}

func wantOK(t *testing.T, r toolReply) {
	t.Helper()
	if r.isError {
		t.Fatalf("想要成功，实际被拒：%s %s", r.code(), r.message())
	}
}

// humanCreate 由人类经 board 建一张待开始的卡。
func humanCreate(t *testing.T, h *harness, title, projectDir string, checklist ...string) *model.Task {
	t.Helper()
	task, err := h.board.Create(model.CreateInput{Title: title, ProjectDir: projectDir, Checklist: checklist})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func toolRequired(t *testing.T, h *harness, name string) []string {
	t.Helper()
	tools := h.request("tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	for _, raw := range tools {
		tool := raw.(map[string]any)
		if tool["name"] != name {
			continue
		}
		req, _ := tool["inputSchema"].(map[string]any)["required"].([]any)
		out := make([]string, 0, len(req))
		for _, r := range req {
			out = append(out, r.(string))
		}
		return out
	}
	t.Fatalf("没有工具 %s", name)
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestMCPProtocol(t *testing.T) {
	h := start(t, newFixture(t), fixed("personal"), nil, false)
	init := h.initialize("2025-11-25")
	if init["protocolVersion"] != "2025-11-25" {
		t.Errorf("应回显客户端的协议版本，实际 %v", init["protocolVersion"])
	}
	if _, ok := init["capabilities"].(map[string]any)["tools"]; !ok {
		t.Errorf("应声明 tools 能力：%v", init["capabilities"])
	}
	if si := init["serverInfo"].(map[string]any); si["name"] != "agentboard" || si["version"] != version.Version {
		t.Errorf("serverInfo 错误：%v", si)
	}
	if instr, _ := init["instructions"].(string); !strings.Contains(instr, "不能结项") ||
		!strings.Contains(instr, "锁定在分区 personal") || !strings.Contains(instr, "task_list 可以不传 cwd") {
		t.Errorf("固定分区应给出本模式的调用指引：%q", instr)
	}
	if instr := init["instructions"].(string); !strings.Contains(instr, "原 task_id") ||
		!strings.Contains(instr, "按交付物建卡") || !strings.Contains(instr, "force_new_reason") ||
		!strings.Contains(instr, "返工") || strings.Contains(instr, "不要再修改它") {
		t.Errorf("初始化应说明待验收返工走原卡：%q", instr)
	}
	autoH := start(t, newFixture(t), auto(), nil, false)
	if instr, _ := autoH.initialize("2025-06-18")["instructions"].(string); !strings.Contains(instr, "每次调用都必须传 cwd") ||
		strings.Contains(instr, "可以不传 cwd") {
		t.Errorf("自动定区应要求每次调用都传 cwd：%q", instr)
	}

	if r := h.request("ping", nil); r["result"] == nil {
		t.Errorf("ping 应返回 result：%v", r)
	}
	tools := h.request("tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	var names []string
	for _, raw := range tools {
		tool := raw.(map[string]any)
		names = append(names, tool["name"].(string))
		schema := tool["inputSchema"].(map[string]any)
		if schema["type"] != "object" || len(tool["description"].(string)) < 20 {
			t.Errorf("%s 的 schema 或描述不完整：%v", tool["name"], schema)
		}
		desc := tool["description"].(string)
		switch tool["name"] {
		case "task_upsert":
			if schema["properties"].(map[string]any)["force_new_reason"] == nil || !strings.Contains(desc, "不按对话轮次") {
				t.Fatal("建卡协议缺少独立建卡理由或交付物指引")
			}
			force := schema["properties"].(map[string]any)["force_new"].(map[string]any)["description"].(string)
			for _, text := range []string{desc, force} {
				if !strings.Contains(text, "独立") || !strings.Contains(text, "返工") || !strings.Contains(text, "待验收") {
					t.Errorf("建卡和 force_new 应限制返工另开卡：%q", text)
				}
			}
		case "task_submit_review":
			if !strings.Contains(desc, "原 task_id") || !strings.Contains(desc, "摘要") {
				t.Errorf("应指引原卡补交并刷新摘要：%q", desc)
			}
		}
		for _, humanOnly := range []string{"accept", "reject", "pause", "resume", "void"} {
			if strings.Contains(tool["name"].(string), humanOnly) {
				t.Errorf("MCP 不得暴露人类专用动作：%s", tool["name"])
			}
		}
	}
	if strings.Join(names, ",") != "task_list,task_upsert,task_submit_review,task_get" {
		t.Errorf("工具清单错误：%v", names)
	}

	t.Run("协议错误", func(t *testing.T) {
		if e := h.request("no/such_method", nil)["error"].(map[string]any); e["code"] != float64(-32601) {
			t.Errorf("未知方法应 -32601：%v", e)
		}
		if e := h.request("tools/call", map[string]any{"name": "nope"})["error"].(map[string]any); e["code"] != float64(-32602) || !strings.Contains(e["message"].(string), "Unknown tool") {
			t.Errorf("未知工具应 -32602：%v", e)
		}
		if e := h.request("tools/call", nil)["error"].(map[string]any); e["code"] != float64(-32602) {
			t.Errorf("缺 name 应 -32602：%v", e)
		}
		// 批量请求与无法解析的行按 JSON-RPC 规定回应，id 为 null。
		h.stdin.Write([]byte("[{}]\n"))
		h.stdin.Write([]byte("{不是 json}\n"))
		for _, want := range []float64{-32600, -32700} {
			select {
			case line := <-h.out:
				var m map[string]any
				if err := json.Unmarshal([]byte(line), &m); err != nil {
					t.Fatalf("非 JSON：%q", line)
				}
				e, _ := m["error"].(map[string]any)
				if m["id"] != nil || e["code"] != want {
					t.Errorf("想要 id 为 null 的 %v 错误，实际 %s", want, line)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("没有收到 %v 错误响应", want)
			}
		}
	})
	t.Run("通知与空行不产生响应，字符串 id 原样回显", func(t *testing.T) {
		h.stdin.Write([]byte("\n\n  \n"))
		h.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/roots/list_changed"})
		h.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/没有见过的"})
		h.request("ping", nil) // 它的响应被取走；此前此后都不该有多余输出。
		h.send(map[string]any{"jsonrpc": "2.0", "id": "abc-1", "method": "ping"})
		select {
		case line := <-h.out:
			if !strings.Contains(line, `"id":"abc-1"`) {
				t.Errorf("应原样回显字符串 id：%s", line)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("没有收到响应")
		}
		select {
		case line := <-h.out:
			t.Errorf("通知不该有响应，却收到：%s", line)
		case <-time.After(100 * time.Millisecond):
		}
	})
	h.close()
}

func TestMCPBeforeInitialize(t *testing.T) {
	h := start(t, newFixture(t), fixed("personal"), nil, false)
	if e := h.request("tools/list", nil)["error"].(map[string]any); e["code"] != float64(-32000) {
		t.Errorf("未初始化应 -32000：%v", e)
	}
	// ping 不要求先初始化。
	h.request("ping", nil)
	h.initialize("2025-06-18")
	h.request("tools/list", nil)
	h.close()
}

func TestMCPStartupValidation(t *testing.T) {
	for name, opts := range map[string]Options{
		"两种模式都没指定": {},
		"两种模式同时指定": {AutoZone: true, ZoneName: "personal"},
	} {
		t.Run(name, func(t *testing.T) {
			h := start(t, newFixture(t), opts, nil, false)
			defer h.stdin.Close()
			select {
			case err := <-h.done:
				if err == nil {
					t.Error("应启动失败")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("应立即返回错误而不是等待输入")
			}
		})
	}
	t.Run("未配置的分区", func(t *testing.T) {
		h := start(t, newFixture(t), fixed("nope"), nil, false)
		defer h.stdin.Close()
		select {
		case err := <-h.done:
			if e, ok := model.AsError(err); !ok || e.Code != model.CodeZoneNotFound {
				t.Errorf("应报分区不存在：%v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("应立即返回错误")
		}
	})
}

// 验收 ④（固定分区）：缺失 cwd、跨区路径与越区软链都被拦截。
func TestMCPFixedZone(t *testing.T) {
	fx := newFixture(t)
	h := start(t, fx, fixed("personal"), nil, false)
	h.initialize("2025-06-18")
	personal := humanCreate(t, h, "个人的活", fx.personal, "条款一", "条款二", "条款三")
	workTask := humanCreate(t, h, "工作的活", fx.work, "条款一", "条款二")

	if req := toolRequired(t, h, "task_list"); len(req) != 0 {
		t.Errorf("固定分区下 task_list 的 cwd 应可省略，实际必填 %v", req)
	}
	for _, name := range []string{"task_upsert", "task_submit_review"} {
		if req := toolRequired(t, h, name); !contains(req, "cwd") {
			t.Errorf("%s 的 cwd 应必填：%v", name, req)
		}
	}

	wantOK(t, h.call("task_list", nil))
	wantOK(t, h.call("task_list", map[string]any{"cwd": fx.personal}))
	wantOK(t, h.call("task_list", map[string]any{"cwd": fx.literal}))
	for _, cwd := range []string{fx.work, fx.outside, fx.link, filepath.Join(fx.outside, "不存在")} {
		wantRejected(t, h.call("task_list", map[string]any{"cwd": cwd}), model.CodeZoneDenied)
	}
	if r := h.call("task_list", map[string]any{"cwd": fx.link}); !strings.Contains(r.message(), "符号链接跨区") {
		t.Errorf("跨区软链应说明原因：%q", r.message())
	}
	wantRejected(t, h.call("task_upsert", map[string]any{"task_id": personal.ID}), model.CodeMissingCWD)
	wantRejected(t, h.call("task_submit_review", map[string]any{
		"task_id": personal.ID, "platform": "Codex", "summary": "x", "verification": "y",
	}), model.CodeMissingCWD)
	wantRejected(t, h.call("task_upsert", map[string]any{"task_id": workTask.ID, "platform": "Codex"}), model.CodeMissingCWD)
	// 即使 cwd 正确，别的分区的任务也按不存在处理，不泄露其存在。
	wantRejected(t, h.call("task_upsert", map[string]any{
		"task_id": workTask.ID, "platform": "Codex", "cwd": fx.personal,
	}), model.CodeTaskNotFound)
	wantRejected(t, h.call("task_submit_review", map[string]any{
		"task_id": workTask.ID, "platform": "Codex", "summary": "x", "verification": "y", "cwd": fx.personal,
	}), model.CodeTaskNotFound)

	r := h.call("task_list", map[string]any{"cwd": fx.personal})
	wantOK(t, r)
	if ids := r.taskIDs(); len(ids) != 1 || ids[0] != personal.ID || r.data["zone"] != "personal" {
		t.Errorf("固定分区只应看到本区任务：%v %v", ids, r.data["zone"])
	}

	t.Run("完整闭环", func(t *testing.T) {
		r := h.call("task_upsert", map[string]any{"task_id": personal.ID, "platform": "codex", "cwd": fx.personal})
		wantOK(t, r)
		if r.data["action"] != "updated" || r.data["status"] != "进行中" {
			t.Errorf("领单回执错误：%v", r.data)
		}
		sha, _ := r.data["sha256"].(string)
		if sha == "" {
			t.Fatalf("回执应带最新指纹：%v", r.data)
		}
		r = h.call("task_upsert", map[string]any{
			"task_id": personal.ID, "platform": "Codex", "cwd": fx.personal, "expected_sha256": sha,
			"check_items": []any{1, "条款二"}, "note": "过半",
		})
		wantOK(t, r)
		if r.data["progress"] != "2/3" {
			t.Errorf("进度应为 2/3：%v", r.data["progress"])
		}
		// 拿着上一步之前的旧指纹再写，被 CAS 拦下。
		wantRejected(t, h.call("task_upsert", map[string]any{
			"task_id": personal.ID, "cwd": fx.personal, "expected_sha256": sha, "check_items": []any{3},
		}), model.CodeStaleSHA256)

		wantRejected(t, h.call("task_submit_review", map[string]any{
			"task_id": personal.ID, "platform": "Codex", "cwd": fx.personal, "summary": "x",
		}), model.CodeMissingField)
		r = h.call("task_submit_review", map[string]any{
			"task_id": personal.ID, "platform": "Codex", "cwd": fx.personal,
			"summary": "完成", "verification": "跑了回归；未覆盖压测",
		})
		wantOK(t, r)
		if r.data["action"] != "submitted" || r.data["status"] != "待验收" {
			t.Errorf("提交回执错误：%v", r.data)
		}
		r = h.call("task_upsert", map[string]any{
			"task_id": personal.ID, "cwd": fx.personal, "check_items": []any{3},
		})
		wantRejected(t, r, model.CodeAlreadyPendingReview)
		if hint, _ := r.data["hint"].(string); !strings.Contains(hint, "不要用 force_new") ||
			!strings.Contains(hint, "原 task_id") || !strings.Contains(hint, "task_submit_review") {
			t.Errorf("应引导在原卡上补交：%q", hint)
		}
		got, _, err := h.board.Get(personal.ID)
		if err != nil || got.Owner != model.OwnerUser || len(got.Checklist) != 3 || got.Checklist[2].Checked {
			t.Errorf("被拒的勾选不应生效：%+v %v", got.Checklist, err)
		}
		r = h.call("task_submit_review", map[string]any{
			"task_id": personal.ID, "platform": "ZCode", "cwd": fx.personal, "summary": "补了压测", "verification": "通过",
		})
		wantOK(t, r)
		if r.data["action"] != "appended" || r.data["next"] != "验收：补了压测" {
			t.Errorf("重复提交应 appended 并更新摘要：%v", r.data)
		}
	})
	t.Run("参数类型错误", func(t *testing.T) {
		wantRejected(t, h.call("task_list", map[string]any{"cwd": 123}), model.CodeInvalidArgument)
		wantRejected(t, h.call("task_list", map[string]any{"status": "乱写"}), model.CodeInvalidArgument)
		wantRejected(t, h.call("task_list", map[string]any{"owner": "路人"}), model.CodeInvalidArgument)
		wantRejected(t, h.call("task_upsert", map[string]any{"cwd": fx.personal, "check_items": []any{1.5, "x"}}), model.CodeInvalidArgument)
		wantRejected(t, h.call("task_upsert", map[string]any{"cwd": fx.personal, "cross_session": "是"}), model.CodeInvalidArgument)
	})
	h.close()
}

// 验收 ④（--auto-zone）：客户端没有声明 roots 时的拦截。
func TestMCPAutoZoneWithoutClientRoots(t *testing.T) {
	fx := newFixture(t)
	h := start(t, fx, auto(), nil, false)
	h.initialize("2025-06-18")
	personal := humanCreate(t, h, "个人的活", fx.personal, "条款一", "条款二")
	workTask := humanCreate(t, h, "工作的活", fx.work, "条款一", "条款二")

	if req := toolRequired(t, h, "task_list"); !contains(req, "cwd") {
		t.Errorf("auto-zone 下 task_list 的 cwd 应必填：%v", req)
	}
	wantRejected(t, h.call("task_list", map[string]any{}), model.CodeMissingCWD)
	wantRejected(t, h.call("task_upsert", map[string]any{"task_id": personal.ID}), model.CodeMissingCWD)
	wantRejected(t, h.call("task_submit_review", map[string]any{
		"task_id": personal.ID, "platform": "Codex", "summary": "x", "verification": "y",
	}), model.CodeMissingCWD)
	wantRejected(t, h.call("task_list", map[string]any{"cwd": fx.outside}), model.CodeZoneNotFound)
	wantRejected(t, h.call("task_list", map[string]any{"cwd": fx.link}), model.CodeZoneDenied)

	r := h.call("task_list", map[string]any{"cwd": fx.literal})
	wantOK(t, r)
	if ids := r.taskIDs(); len(ids) != 1 || ids[0] != personal.ID || r.data["zone"] != "personal" {
		t.Errorf("personal 目录下只应看到 personal 的任务：%v %v", ids, r.data["zone"])
	}
	r = h.call("task_list", map[string]any{"cwd": fx.work})
	wantOK(t, r)
	if ids := r.taskIDs(); len(ids) != 1 || ids[0] != workTask.ID || r.data["zone"] != "work" {
		t.Errorf("work 目录下只应看到 work 的任务：%v %v", ids, r.data["zone"])
	}
	wantRejected(t, h.call("task_upsert", map[string]any{
		"task_id": personal.ID, "platform": "Codex", "cwd": fx.work,
	}), model.CodeTaskNotFound)

	t.Run("按 cwd 定区新建", func(t *testing.T) {
		r := h.call("task_upsert", map[string]any{
			"cwd": fx.outside, "title": "x", "platform": "Codex", "checklist": []any{"a", "b"}, "needs_review": true,
		})
		wantRejected(t, r, model.CodeZoneNotFound)
		sub := mkdir(t, fx.work, "新项目")
		r = h.call("task_upsert", map[string]any{
			"cwd": sub, "title": "工作区新项目", "platform": "codex", "checklist": []any{"a", "b"}, "cross_session": true,
		})
		wantOK(t, r)
		if r.data["action"] != "created" || r.data["task_id"] != "T-003" {
			t.Errorf("应在 work 分区建成 T-003：%v", r.data)
		}
		got, _, err := h.board.Get("T-003")
		if err != nil || got.Zone != "work" || got.ProjectDir != sub || got.Status != model.StatusDoing {
			t.Errorf("新卡应归属 work 分区：%+v %v", got, err)
		}
		// 验收 ③：没过门槛的建卡请求返回 skipped 且不落盘。
		r = h.call("task_upsert", map[string]any{"cwd": sub, "title": "小事", "platform": "Codex", "checklist": []any{"a", "b"}})
		wantOK(t, r)
		if r.data["action"] != "skipped" {
			t.Errorf("无门槛应 skipped：%v", r.data)
		}
		r = h.call("task_upsert", map[string]any{
			"cwd": sub, "title": "重复", "platform": "Codex", "checklist": []any{"a", "b"}, "needs_review": true,
		})
		wantOK(t, r)
		if cands, _ := r.data["candidates"].([]any); r.data["action"] != "skipped" || len(cands) != 1 {
			t.Errorf("同目录再建应 skipped 并给候选：%v", r.data)
		}
		tasks, _, err := h.board.List(board.Filter{})
		if err != nil || len(tasks) != 3 {
			t.Errorf("两次 skipped 都不应建卡，实际 %d 张：%v", len(tasks), err)
		}
	})
	if n := atomic.LoadInt32(&h.serverReq); n != 0 {
		t.Errorf("客户端没声明 roots 能力时不应发 roots/list，实际发了 %d 次", n)
	}
	h.close()
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// 验收 ④（--auto-zone）：客户端声明 roots 时，cwd 还要落在它声明的根之内。
func TestMCPAutoZoneWithClientRoots(t *testing.T) {
	t.Run("声明了唯一根时 cwd 仍必填", func(t *testing.T) {
		fx := newFixture(t)
		h := start(t, fx, auto(), []string{fx.root}, true)
		defer h.stdin.Close()
		h.initialize("2025-06-18")
		personal := humanCreate(t, h, "个人的活", fx.personal, "条款一", "条款二")
		// 定区只认 Agent 报上来的 cwd，不拿客户端声明的根代替。
		wantRejected(t, h.call("task_list", map[string]any{}), model.CodeMissingCWD)
		r := h.call("task_list", map[string]any{"cwd": fx.personal})
		wantOK(t, r)
		if ids := r.taskIDs(); len(ids) != 1 || ids[0] != personal.ID || r.data["zone"] != "personal" {
			t.Errorf("应按 cwd 定区：%v %v", ids, r.data["zone"])
		}
		if atomic.LoadInt32(&h.serverReq) == 0 {
			t.Error("客户端声明了 roots 能力时至少应查询一次 roots/list")
		}
		// 根之外的路径被拒绝；根之内的字面写法照常放行。
		wantRejected(t, h.call("task_list", map[string]any{"cwd": fx.work}), model.CodeZoneDenied)
		wantRejected(t, h.call("task_list", map[string]any{"cwd": fx.link}), model.CodeZoneDenied)
		wantOK(t, h.call("task_list", map[string]any{"cwd": fx.literal}))
	})

	t.Run("多个根时 cwd 必填且须落在某个根内", func(t *testing.T) {
		fx := newFixture(t)
		h := start(t, fx, auto(), []string{fx.root, fx.work}, true)
		defer h.stdin.Close()
		h.initialize("2025-06-18")
		personal := humanCreate(t, h, "个人的活", fx.personal, "条款一", "条款二")
		workTask := humanCreate(t, h, "工作的活", fx.work, "条款一", "条款二")
		wantRejected(t, h.call("task_list", map[string]any{}), model.CodeMissingCWD)
		wantRejected(t, h.call("task_list", map[string]any{"cwd": fx.outside}), model.CodeZoneDenied)
		wantRejected(t, h.call("task_list", map[string]any{"cwd": fx.link}), model.CodeZoneDenied)
		r := h.call("task_list", map[string]any{"cwd": fx.work})
		wantOK(t, r)
		if ids := r.taskIDs(); len(ids) != 1 || ids[0] != workTask.ID {
			t.Errorf("work 下只应看到 work 的任务：%v", ids)
		}
		r = h.call("task_list", map[string]any{"cwd": fx.personal})
		wantOK(t, r)
		if ids := r.taskIDs(); len(ids) != 1 || ids[0] != personal.ID {
			t.Errorf("personal 下只应看到 personal 的任务：%v", ids)
		}
	})

	t.Run("客户端不应答 roots/list 时退回只信入参", func(t *testing.T) {
		fx := newFixture(t)
		h := start(t, fx, auto(), []string{fx.root}, true)
		h.decline = true
		defer h.stdin.Close()
		h.initialize("2025-06-18")
		personal := humanCreate(t, h, "个人的活", fx.personal, "条款一", "条款二")
		begin := time.Now()
		r := h.call("task_list", map[string]any{"cwd": fx.literal})
		wantOK(t, r)
		if ids := r.taskIDs(); len(ids) != 1 || ids[0] != personal.ID {
			t.Errorf("超时后应按入参 cwd 放行：%v", ids)
		}
		if waited := time.Since(begin); waited > 6*time.Second {
			t.Errorf("等待不应答的耗时过长：%v", waited)
		}
		// 没有 cwd 又拿不到根：仍然拒绝，而不是放行到任意分区。
		wantRejected(t, h.call("task_list", map[string]any{}), model.CodeMissingCWD)
	})
}

// cwd 指向普通文件时一律拒绝：它既是分区判定依据，也是新建任务的 project_dir，
// 放行的话卡建得出来，产物却永远登记不上。
func TestMCPRejectsFileAsCWD(t *testing.T) {
	for name, opts := range map[string]Options{"固定分区": fixed("personal"), "自动定区": auto()} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			h := start(t, fx, opts, nil, false)
			h.initialize("2025-06-18")
			file := filepath.Join(fx.personal, "一个文件.txt")
			if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			wantRejected(t, h.call("task_list", map[string]any{"cwd": file}), model.CodeZoneDenied)
			wantRejected(t, h.call("task_upsert", map[string]any{
				"cwd": file, "title": "指向文件的卡", "checklist": []string{"a", "b"}, "needs_review": true,
			}), model.CodeZoneDenied)
			if tasks, _, err := h.board.List(board.Filter{}); err != nil || len(tasks) != 0 {
				t.Errorf("被拒的调用不应留下任务：%+v %v", tasks, err)
			}
			h.close()
		})
	}
}

// 同目录新交付物须给出独立理由，且仍受 needs_review/cross_session 门禁约束。
func TestMCPUpsertForceNew(t *testing.T) {
	fx := newFixture(t)
	h := start(t, fx, auto(), nil, false)
	defer h.close()
	h.initialize("2025-06-18")

	// 第一张卡正常创建
	r1 := h.call("task_upsert", map[string]any{
		"cwd": fx.personal, "platform": "Antigravity", "title": "任务一", "checklist": []string{"条款1", "条款2"}, "needs_review": true,
	})
	wantOK(t, r1)
	if r1.data["action"] != board.ActionCreated || r1.data["task_id"] != "T-001" {
		t.Fatalf("首卡应创建成功：%v", r1.data)
	}

	// 默认（force_new=false）同目录建第二张卡应跳过并返回候选
	r2 := h.call("task_upsert", map[string]any{
		"cwd": fx.personal, "platform": "ZCode", "title": "任务二", "checklist": []string{"条款A", "条款B"}, "needs_review": true,
	})
	wantOK(t, r2)
	cands, _ := r2.data["candidates"].([]any)
	if r2.data["action"] != board.ActionSkipped || len(cands) != 1 || cands[0].(map[string]any)["task_id"] != "T-001" {
		t.Fatalf("默认应返回同目录候选：%v", r2.data)
	}

	// force_new=true 但缺 needs_review/cross_session 仍应跳过，不可绕过建卡闸门
	rSkip := h.call("task_upsert", map[string]any{
		"cwd": fx.personal, "platform": "ZCode", "title": "小事", "checklist": []string{"a", "b"}, "force_new": true,
	})
	wantOK(t, rSkip)
	if rSkip.data["action"] != board.ActionSkipped {
		t.Fatalf("force_new 不能绕过 needs_review/cross_session：%v", rSkip.data)
	}

	wantOK(t, h.call("task_submit_review", map[string]any{
		"cwd": fx.personal, "task_id": r1.data["task_id"], "summary": "初稿", "verification": "已检查",
	}))
	dup := h.call("task_upsert", map[string]any{
		"cwd": fx.personal, "platform": "ZCode", "title": "T-001 返工：修正摘要",
		"checklist": []string{"a", "b"}, "needs_review": true, "force_new": true,
	})
	wantOK(t, dup)
	cands, _ = dup.data["candidates"].([]any)
	if dup.data["action"] != board.ActionSkipped || len(cands) != 1 || cands[0].(map[string]any)["task_id"] != "T-001" ||
		!strings.Contains(dup.data["hint"].(string), "task_submit_review") {
		t.Fatalf("force_new 不得绕过待验收返工保护：%v", dup.data)
	}

	missing := h.call("task_upsert", map[string]any{
		"cwd": fx.personal, "platform": "ZCode", "title": "任务二", "checklist": []string{"甲", "乙"}, "needs_review": true, "force_new": true,
	})
	wantOK(t, missing)
	if missing.data["action"] != board.ActionSkipped || !strings.Contains(missing.data["reason"].(string), "force_new_reason") {
		t.Fatalf("无理由应跳过：%v", missing.data)
	}
	// 确认独立交付物后建出 T-002。
	r3 := h.call("task_upsert", map[string]any{
		"cwd": fx.personal, "platform": "ZCode", "title": "任务二", "checklist": []string{"条款A", "条款B"}, "needs_review": true, "force_new": true,
		"force_new_reason": "另一份独立报告",
	})
	wantOK(t, r3)
	if r3.data["action"] != board.ActionCreated || r3.data["task_id"] != "T-002" {
		t.Fatalf("force_new=true 应建出 T-002：%v", r3.data)
	}

	tasks, _, err := h.board.List(board.Filter{})
	if err != nil || len(tasks) != 2 {
		t.Fatalf("期望 2 张活跃卡，实际 %d (err=%v)", len(tasks), err)
	}
	task, _, err := h.board.Get("T-002")
	if err != nil || !strings.Contains(task.LatestReviewNote(), "[ZCode 独立建卡理由] 另一份独立报告") {
		t.Fatalf("MCP 未透传理由：%+v %v", task, err)
	}
}
