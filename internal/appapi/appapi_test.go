//go:build appapi

package appapi

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentboard/internal/board"
	"agentboard/internal/config"
	"agentboard/internal/model"
)

type env struct {
	t                 *testing.T
	root, personal    string
	denied, work, out string
	cfg               *config.Config
	b                 *board.Board
	s                 *Server
}

func setup(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	mk := func(parts ...string) string {
		dir := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		r, err := model.ResolvePath(dir)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	e := &env{t: t, root: root, personal: mk("personal"), work: mk("work"), out: mk("outside")}
	e.denied = mk("personal", "secret")
	e.cfg = &config.Config{
		DataDir: filepath.Join(root, "data"),
		Zones: model.Zones{
			{Name: "personal", AllowRoots: []string{e.personal}, DenyRoots: []string{e.denied}},
			{Name: "work", AllowRoots: []string{e.work}},
		},
	}
	b, err := board.Open(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.b = b
	e.s = New(b, e.cfg, filepath.Join(root, "config.toml"), true)
	return e
}

type resp struct {
	OK      bool            `json:"ok"`
	Data    json.RawMessage `json:"data"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Hint    string          `json:"hint"`
}

func (e *env) raw(body []byte) resp {
	e.t.Helper()
	out := e.s.Handle(body)
	var r resp
	if err := json.Unmarshal(out, &r); err != nil {
		e.t.Fatalf("响应不是合法 JSON：%s", out)
	}
	return r
}

func (e *env) call(op string, params any) resp {
	e.t.Helper()
	req := map[string]any{"op": op}
	if params != nil {
		req["params"] = params
	}
	body, err := json.Marshal(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.raw(body)
}

func (e *env) ok(op string, params any, out any) {
	e.t.Helper()
	r := e.call(op, params)
	if !r.OK {
		e.t.Fatalf("%s 应成功，实际 %s: %s", op, r.Code, r.Message)
	}
	if out != nil {
		if err := json.Unmarshal(r.Data, out); err != nil {
			e.t.Fatalf("%s 响应无法解码：%v", op, err)
		}
	}
}

func (e *env) fail(op string, params any, code string) resp {
	e.t.Helper()
	r := e.call(op, params)
	if r.OK || r.Code != code {
		e.t.Fatalf("%s 应返回 %s，实际 ok=%v code=%s msg=%s", op, code, r.OK, r.Code, r.Message)
	}
	return r
}

func TestRequestValidation(t *testing.T) {
	e := setup(t)
	cases := []struct {
		name string
		raw  []byte
	}{
		{"非法 JSON", []byte("{")},
		{"非 UTF-8", []byte{0xff, 0xfe, '{'}},
		{"超 1 MiB", bytes.Repeat([]byte(" "), MaxRequestSize+1)},
		{"未知外层字段", []byte(`{"op":"snapshot","extra":1}`)},
		{"尾部多余内容", []byte(`{"op":"snapshot"}{}`)},
		{"未知操作", []byte(`{"op":"nope"}`)},
		{"未知 params 字段", []byte(`{"op":"snapshot","params":{"nope":1}}`)},
		{"缺 op", []byte(`{}`)},
		{"空请求", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := e.raw(tc.raw)
			if r.OK || r.Code != model.CodeInvalidArgument || r.Message == "" {
				t.Errorf("应返回 INVALID_ARGUMENTS，实际 ok=%v code=%s msg=%s", r.OK, r.Code, r.Message)
			}
		})
	}
}

func TestResolveZone(t *testing.T) {
	e := setup(t)
	var rz ResolveZoneData
	e.ok("resolve_zone", map[string]any{"dir": e.personal}, &rz)
	if rz.Zone != "personal" || rz.ResolvedDir != e.personal {
		t.Errorf("应命中 personal：%+v", rz)
	}
	e.fail("resolve_zone", map[string]any{"dir": e.denied}, model.CodeZoneDenied)
	e.fail("resolve_zone", map[string]any{"dir": e.out}, model.CodeZoneNotFound)
	file := filepath.Join(e.personal, "文件.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.fail("resolve_zone", map[string]any{"dir": file}, model.CodeInvalidField)
	e.fail("resolve_zone", map[string]any{"dir": ""}, model.CodeMissingField)

	// 重叠分区 → ZONE_AMBIGUOUS。
	resolvedRoot, err := model.ResolvePath(e.root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataDir: filepath.Join(e.root, "data2"), Zones: model.Zones{
		{Name: "a", AllowRoots: []string{resolvedRoot}},
		{Name: "b", AllowRoots: []string{e.personal}},
	}}
	b, err := board.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	overlap := New(b, cfg, filepath.Join(e.root, "c2.toml"), false)
	r := overlap.Handle([]byte(`{"op":"resolve_zone","params":{"dir":"` + e.personal + `"}}`))
	var rr resp
	if err := json.Unmarshal(r, &rr); err != nil || rr.OK || rr.Code != model.CodeZoneAmbiguous {
		t.Errorf("重叠分区应返回 ZONE_AMBIGUOUS：%s", r)
	}
}

func TestCreateSnapshotAndWrites(t *testing.T) {
	e := setup(t)
	artifact := filepath.Join(e.personal, "报告 最终.md")
	if err := os.WriteFile(artifact, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}

	// create
	var task TaskJSON
	e.ok("create", map[string]any{
		"title": "补齐回归评测", "project_dir": e.personal, "goal": "目标正文",
		"checklist": []string{"甲条款", "乙条款"},
	}, &task)
	if task.ID != "T-001" || task.Status != "待开始" || task.Owner != "用户" || task.SHA256 == "" ||
		task.ProgressDone != 0 || task.ProgressTotal != 2 || !strings.Contains(task.Brief, "【任务书】T-001") {
		t.Fatalf("建卡响应不符：%+v", task)
	}

	// snapshot
	var snap SnapshotData
	e.ok("snapshot", nil, &snap)
	if snap.Version == "" || snap.DataDir != e.cfg.DataDir || snap.ConfigPath == "" || !snap.ConfigExists ||
		len(snap.Zones) != 2 || len(snap.Tasks) != 1 || snap.Tasks[0].SHA256 != task.SHA256 {
		t.Fatalf("snapshot 不符：%+v", snap)
	}
	if snap.Tasks[0].Brief == "" || snap.Tasks[0].LatestReviewNote != "" {
		t.Errorf("snapshot 任务应含 brief：%+v", snap.Tasks[0])
	}

	// 7 个写操作空 expected_sha256 一律 MISSING_FIELD。
	for op, params := range map[string]map[string]any{
		"start":  {"id": "T-001", "expected_sha256": "   "},
		"submit": {"id": "T-001", "expected_sha256": "", "summary": "s", "verification": "v"},
		"accept": {"id": "T-001", "expected_sha256": "", "confirm_id": "T-001"},
		"reject": {"id": "T-001", "expected_sha256": "", "reason": "r"},
		"pause":  {"id": "T-001", "expected_sha256": "", "reason": "r", "resume_when": "w"},
		"resume": {"id": "T-001", "expected_sha256": ""},
		"void":   {"id": "T-001", "expected_sha256": "", "reason": "r"},
	} {
		e.fail(op, params, model.CodeMissingField)
	}

	// start：旧/错指纹被 STALE_SHA256 拒绝；正确指纹更新成功且新指纹变化。
	e.fail("start", map[string]any{"id": "T-001", "expected_sha256": "deadbeef"}, model.CodeStaleSHA256)
	var started TaskJSON
	e.ok("start", map[string]any{"id": "T-001", "expected_sha256": task.SHA256, "platform": "Codex"}, &started)
	if started.Status != "进行中" || started.Platform != "Codex" || started.SHA256 == task.SHA256 {
		t.Fatalf("start 响应不符：%+v", started)
	}

	// submit：待验收，产物规范化。
	var submitted TaskJSON
	e.ok("submit", map[string]any{
		"id": "T-001", "expected_sha256": started.SHA256, "platform": "Codex",
		"summary": "做完了", "verification": "已核对", "artifacts": []string{"报告 最终.md"},
	}, &submitted)
	if submitted.Status != "待验收" || len(submitted.Artifacts) != 1 || submitted.Artifacts[0] != "报告 最终.md" {
		t.Fatalf("submit 响应不符：%+v", submitted)
	}

	// resolve_artifact：正常与各种拒绝。
	var ra ResolveArtifactData
	e.ok("resolve_artifact", map[string]any{"id": "T-001", "index": 1}, &ra)
	if ra.Path != artifact {
		t.Errorf("resolve_artifact 应返回真实路径 %s，实际 %s", artifact, ra.Path)
	}
	e.fail("resolve_artifact", map[string]any{"id": "T-001", "index": 2}, model.CodeInvalidField)
	e.fail("resolve_artifact", map[string]any{"id": "T-001", "index": 0}, model.CodeInvalidField)

	// 产物被换成指向分区外的软链 → ARTIFACT_PATH_REJECTED。
	outsideFile := filepath.Join(e.out, "外面.md")
	if err := os.WriteFile(outsideFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, artifact); err != nil {
		t.Fatal(err)
	}
	e.fail("resolve_artifact", map[string]any{"id": "T-001", "index": 1}, model.CodeArtifactRejected)

	// reject：超 300 字的打回原因不能截断。
	longReason := strings.Repeat("打回意见", 80) // 320 字
	var rejected TaskJSON
	e.ok("reject", map[string]any{"id": "T-001", "expected_sha256": submitted.SHA256, "reason": longReason}, &rejected)
	if rejected.Status != "进行中" || !strings.Contains(rejected.Brief, "完整打回原因："+longReason) {
		t.Errorf("长打回原因应完整出现在任务书：status=%s brief=%q", rejected.Status, rejected.Brief)
	}
	if n := len([]rune(rejected.Next)); n > model.MaxNextRunes {
		t.Errorf("下一步应被截断到 %d 字以内，实际 %d", model.MaxNextRunes, n)
	}

	// 再次提交并验收：confirm_id 校验。
	var submitted2 TaskJSON
	e.ok("submit", map[string]any{"id": "T-001", "expected_sha256": rejected.SHA256, "summary": "返工完成", "verification": "v2"}, &submitted2)
	e.fail("accept", map[string]any{"id": "T-001", "expected_sha256": submitted2.SHA256}, model.CodeMissingField)
	e.fail("accept", map[string]any{"id": "T-001", "expected_sha256": submitted2.SHA256, "confirm_id": "T-002"}, model.CodeInvalidField)
	var accepted SimpleResult
	e.ok("accept", map[string]any{"id": "T-001", "expected_sha256": submitted2.SHA256, "confirm_id": "T-001"}, &accepted)
	if accepted.ID != "T-001" || accepted.Status != "已完成" || accepted.Voided {
		t.Errorf("accept 响应不符：%+v", accepted)
	}
	if _, err := os.Stat(filepath.Join(e.cfg.DataDir, "tasks", "T-001.md")); !os.IsNotExist(err) {
		t.Error("验收后活跃文件应移走")
	}
	if _, err := os.Stat(filepath.Join(e.cfg.DataDir, "archive/done/T-001.md")); err != nil {
		t.Errorf("验收后应归档：%v", err)
	}
}

func TestPauseResumeVoidAndSnapshotPaused(t *testing.T) {
	e := setup(t)
	var t1 TaskJSON
	e.ok("create", map[string]any{"title": "暂停恢复", "project_dir": e.personal, "checklist": []string{"甲", "乙"}}, &t1)
	var paused SimpleResult
	e.ok("pause", map[string]any{"id": t1.ID, "expected_sha256": t1.SHA256, "reason": "等等", "resume_when": "条件满足"}, &paused)
	if paused.ID != "T-001" || paused.Status != "已暂停" {
		t.Fatalf("pause 响应不符：%+v", paused)
	}

	var withPaused, withoutPaused SnapshotData
	e.ok("snapshot", map[string]any{"include_paused": true}, &withPaused)
	e.ok("snapshot", map[string]any{"include_paused": false}, &withoutPaused)
	if len(withPaused.Tasks) != 1 || withPaused.Tasks[0].Status != "已暂停" || len(withoutPaused.Tasks) != 0 {
		t.Errorf("include_paused 过滤不符：with=%d without=%d", len(withPaused.Tasks), len(withoutPaused.Tasks))
	}
	pausedSHA := withPaused.Tasks[0].SHA256

	var resumed TaskJSON
	e.ok("resume", map[string]any{"id": t1.ID, "expected_sha256": pausedSHA}, &resumed)
	if resumed.Status != "进行中" || resumed.SHA256 == pausedSHA {
		t.Fatalf("resume 响应不符：%+v", resumed)
	}

	var voided SimpleResult
	e.ok("void", map[string]any{"id": t1.ID, "expected_sha256": resumed.SHA256, "reason": "误建"}, &voided)
	if voided.ID != t1.ID || voided.Status != "已完成" || !voided.Voided {
		t.Fatalf("void 响应不符：%+v", voided)
	}
}

func TestRequestSizeExactBoundary(t *testing.T) {
	e := setup(t)
	prefix := `{"op":"snapshot","params":{"include_paused":true}}`
	exact := append([]byte(prefix), bytes.Repeat([]byte(" "), MaxRequestSize-len(prefix))...)
	if len(exact) != MaxRequestSize {
		t.Fatalf("长度构造错误：%d", len(exact))
	}
	raw := e.s.Handle(exact)
	var env struct {
		OK   bool         `json:"ok"`
		Data SnapshotData `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || !env.OK {
		t.Fatalf("恰好 1 MiB 请求应通过：%s (%v)", raw, err)
	}
	over := append(exact, ' ')
	resp := e.s.Handle(over)
	if !bytes.Contains(resp, []byte(`"ok":false`)) || !bytes.Contains(resp, []byte(`"code":"INVALID_ARGUMENTS"`)) {
		t.Fatalf("超出 1 MiB 请求应拒绝：%s", resp)
	}
}

// 归档一张验收通过或作废的卡并返回最新任务对象。
func (e *env) archiveTask(title string, voided bool) TaskJSON {
	e.t.Helper()
	var created TaskJSON
	e.ok("create", map[string]any{
		"title": title, "project_dir": e.personal, "zone": "personal",
		"checklist": []string{"条款一", "条款二"},
	}, &created)
	if voided {
		var res SimpleResult
		e.ok("void", map[string]any{"id": created.ID, "expected_sha256": created.SHA256, "reason": "误建"}, &res)
		return created
	}
	var started TaskJSON
	e.ok("start", map[string]any{"id": created.ID, "expected_sha256": created.SHA256}, &started)
	var submitted TaskJSON
	e.ok("submit", map[string]any{
		"id": created.ID, "expected_sha256": started.SHA256,
		"summary": "完成", "verification": "已验证",
	}, &submitted)
	var res SimpleResult
	e.ok("accept", map[string]any{"id": created.ID, "expected_sha256": submitted.SHA256, "confirm_id": created.ID}, &res)
	return created
}

func TestListArchived(t *testing.T) {
	e := setup(t)
	t1 := e.archiveTask("旧作废 报表", true)
	t2 := e.archiveTask("新验收 迁移", false)
	t3 := e.archiveTask("另验收 迁移二", false)

	var out ArchivedListData
	e.ok("list_archived", map[string]any{}, &out)
	if out.Total != 3 || len(out.Tasks) != 3 {
		t.Fatalf("应有 3 条归档：total=%d tasks=%d", out.Total, len(out.Tasks))
	}
	if out.Tasks[0].ID != t3.ID || out.Tasks[2].ID != t1.ID {
		t.Errorf("应按最新归档排序：[%s %s %s]", out.Tasks[0].ID, out.Tasks[1].ID, out.Tasks[2].ID)
	}
	if out.Warnings == nil {
		t.Error("warnings 应为空数组而不是 null")
	}

	e.ok("list_archived", map[string]any{"voided": true}, &out)
	if out.Total != 1 || out.Tasks[0].ID != t1.ID || !out.Tasks[0].Voided {
		t.Errorf("voided=true 应只剩作废卡：%+v", out.Tasks)
	}
	e.ok("list_archived", map[string]any{"query": "迁移"}, &out)
	if out.Total != 2 {
		t.Errorf("关键词应命中 2 条：%d", out.Total)
	}
	e.ok("list_archived", map[string]any{"zone": "work"}, &out)
	if out.Total != 0 {
		t.Errorf("work 分区应无归档：%d", out.Total)
	}
	e.ok("list_archived", map[string]any{"limit": 1}, &out)
	if out.Total != 3 || len(out.Tasks) != 1 {
		t.Errorf("limit 截断但 total 不变：total=%d tasks=%d", out.Total, len(out.Tasks))
	}

	// 归档任务的产物也能安全解析（供 App 打开 / 访达 / 预览）。
	write := filepath.Join(e.personal, "归档 产物.md")
	if err := os.WriteFile(write, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(e.b.DataDir(), "archive", "done", t2.ID+".md")
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(body), "created:", "artifacts:\n    - 归档 产物.md\ncreated:", 1)
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	var art ResolveArtifactData
	e.ok("resolve_artifact", map[string]any{"id": t2.ID, "index": 1}, &art)
	if art.Path != write {
		t.Errorf("归档产物应解析为 %s，实际 %s", write, art.Path)
	}
	e.fail("edit", map[string]any{
		"id": t2.ID, "expected_sha256": "x",
		"checklist": []map[string]any{{"source_index": 1, "text": "改"}},
	}, model.CodeTaskNotFound)
}

func TestEditOp(t *testing.T) {
	e := setup(t)
	var created TaskJSON
	e.ok("create", map[string]any{
		"title": "原始标题", "project_dir": e.personal, "zone": "personal",
		"goal": "原始目标", "next": "原始下一步",
		"checklist": []string{"条款一", "条款二"},
	}, &created)

	t.Run("缺 expected_sha256 拒绝", func(t *testing.T) {
		e.fail("edit", map[string]any{"id": created.ID, "title": "x"}, model.CodeMissingField)
	})
	t.Run("过期指纹拒绝", func(t *testing.T) {
		e.fail("edit", map[string]any{
			"id": created.ID, "expected_sha256": "过期", "title": "新标题",
			"checklist": []map[string]any{{"source_index": 1, "text": "条款一"}, {"source_index": 2, "text": "条款二"}},
		}, model.CodeStaleSHA256)
	})
	t.Run("把未勾条款改成已勾在协议层就不存在该字段", func(t *testing.T) {
		// checklist 只有 source_index 与 text，没有 checked 字段：DisallowUnknownFields 应拒绝伪造勾选的请求。
		e.call("edit", map[string]any{
			"id": created.ID, "expected_sha256": created.SHA256, "title": "新标题",
			"checklist": []map[string]any{{"source_index": 1, "text": "条款一", "checked": true}},
		})
		r := e.call("edit", map[string]any{
			"id": created.ID, "expected_sha256": created.SHA256, "title": "新标题",
			"checklist": []map[string]any{{"source_index": 1, "text": "条款一", "checked": true}},
		})
		if r.OK || r.Code != model.CodeInvalidArgument {
			t.Errorf("未知字段 checked 应被拒绝，实际 ok=%v code=%s", r.OK, r.Code)
		}
	})
	t.Run("编辑成功", func(t *testing.T) {
		// app-api 不提供勾选操作（勾选只能由 Agent 经 MCP 完成），这里直接校验编辑回包。
		var edited TaskJSON
		e.ok("edit", map[string]any{
			"id": created.ID, "expected_sha256": created.SHA256,
			"title": "新标题", "goal": "新目标", "next": "新下一步",
			"checklist": []map[string]any{
				{"source_index": 1, "text": "条款一（改写）"},
				{"source_index": nil, "text": "新增条款"},
			},
		}, &edited)
		if edited.Title != "新标题" || edited.Goal != "新目标" || edited.Next != "新下一步" {
			t.Errorf("字段应更新：%+v", edited)
		}
		if len(edited.Checklist) != 2 || edited.Checklist[0].Text != "条款一（改写）" || edited.Checklist[1].Text != "新增条款" {
			t.Errorf("清单应更新：%+v", edited.Checklist)
		}
		if !strings.Contains(edited.LatestReviewNote, "[用户 编辑]") || strings.Contains(edited.LatestReviewNote, "打回") {
			t.Errorf("编辑记录不符：%q", edited.LatestReviewNote)
		}
	})
}

func TestBatchAcceptProtocol(t *testing.T) {
	e := setup(t)
	var items []map[string]string
	for _, title := range []string{"方案", "实现"} {
		var task TaskJSON
		e.ok("create", map[string]any{"title": title, "project_dir": e.personal, "zone": "personal",
			"checklist": []string{"甲", "乙"}}, &task)
		e.ok("start", map[string]any{"id": task.ID, "expected_sha256": task.SHA256}, &task)
		e.ok("submit", map[string]any{"id": task.ID, "expected_sha256": task.SHA256,
			"summary": "完成", "verification": "已验证"}, &task)
		items = append(items, map[string]string{"id": task.ID, "expected_sha256": task.SHA256})
	}
	const op = "batch_accept"
	e.fail(op, nil, "INVALID_ARGUMENT")
	e.fail(op, map[string]any{"items": make([]map[string]string, 51)}, "INVALID_ARGUMENT")
	e.fail(op, map[string]any{"items": items, "extra": true}, model.CodeInvalidArgument)
	p := map[string]any{"items": items}
	items[1]["extra"] = "无效"
	e.fail(op, p, model.CodeInvalidArgument)
	delete(items[1], "extra")
	sha := items[1]["expected_sha256"]
	delete(items[1], "expected_sha256")
	e.fail(op, p, model.CodeMissingField)
	items[1]["expected_sha256"] = "stale"
	e.fail(op, p, model.CodeStaleSHA256)
	items[1]["expected_sha256"] = sha
	var data struct {
		IDs   []string `json:"accepted_ids"`
		Count int      `json:"count"`
	}
	e.ok(op, p, &data)
	if data.Count != 2 || strings.Join(data.IDs, ",") != "T-001,T-002" {
		t.Fatal(data)
	}
	e.fail(op, p, model.CodeTaskNotFound)
}
