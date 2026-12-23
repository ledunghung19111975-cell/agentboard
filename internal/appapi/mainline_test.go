//go:build appapi

package appapi

import (
	"agentboard/internal/model"
	"strings"
	"testing"
)

func TestMainProtocol(t *testing.T) {
	e := setup(t)
	type params = map[string]any
	for _, op := range []string{"main_create", "main_edit", "main_finish", "main_reopen", "main_timeline", "set_main", "accept", "edit", "create", "snapshot"} {
		e.fail(op, params{"unknown": true}, model.CodeInvalidArgument)
	}
	for _, op := range []string{"main_edit", "main_finish", "main_reopen", "set_main", "accept", "edit"} {
		e.fail(op, params{"id": "1"}, model.CodeMissingField)
	}
	e.fail("accept", params{"follow_up": params{"invalid": "x"}}, model.CodeInvalidArgument)
	e.fail("main_edit", params{"project_dir": e.personal}, model.CodeInvalidArgument)
	var m MainLineJSON
	e.ok("main_create", params{"title": "迭代", "goal": "说明", "project_dir": e.personal, "zone": "personal"}, &m)
	if m.ID != "M-001" || m.SHA256 == "" {
		t.Fatal(m)
	}
	e.ok("main_edit", params{"title": "新版", "goal": "目标", "id": m.ID, "expected_sha256": m.SHA256}, &m)
	e.ok("main_edit", params{"title": "改名", "id": m.ID, "expected_sha256": m.SHA256}, &m)
	if m.Goal != "目标" {
		t.Fatal("改名不应清空目标", m)
	}
	e.ok("main_edit", params{"title": "新版", "goal": "", "id": m.ID, "expected_sha256": m.SHA256}, &m)
	if m.Goal != "" {
		t.Fatal("显式清空目标失败", m)
	}
	var card TaskJSON
	e.ok("create", params{"title": "第一棒", "project_dir": e.personal, "main_id": "m1", "checklist": []string{"一", "二"}}, &card)
	if card.MainTitle != m.Title || !strings.Contains(card.Brief, "所属主线：M-001 · 新版") {
		t.Fatal(card)
	}
	write := func() params { return params{"id": card.ID, "expected_sha256": card.SHA256} }
	e.fail("set_main", write(), model.CodeMissingField)
	p := write()
	p["main_id"] = ""
	e.ok("set_main", p, &card)
	if card.MainID != "" {
		t.Fatal(card)
	}
	p = write()
	p["title"] = card.Title
	p["main_id"] = m.ID
	p["checklist"] = []params{{"text": "甲"}, {"text": "乙"}}
	e.ok("edit", p, &card)
	e.ok("start", write(), &card)
	p = write()
	p["summary"] = "完成"
	p["verification"] = "复验"
	e.ok("submit", p, &card)
	p = write()
	p["confirm_id"] = card.ID
	p["follow_up"] = params{"title": "第二棒", "initial_status": "已暂停", "owner": "外部"}
	var out AcceptResult
	e.ok("accept", p, &out)
	if out.Spawned == nil || out.Spawned.MainID != m.ID || out.Spawned.FromTaskID != card.ID || out.Spawned.ResumeWhen == "" || out.InheritedMainDropped {
		t.Fatal(out)
	}
	var snap SnapshotData
	e.ok("snapshot", params{"include_paused": false}, &snap)
	if len(snap.Tasks) != 0 || len(snap.MainLines) != 1 || snap.MainLines[0].PausedCount != 1 || snap.MainLines[0].DoneCount != 1 {
		t.Fatal(snap)
	}
	var timeline struct {
		Main    MainLineSummaryJSON
		Active  []TaskJSON `json:"active_tasks"`
		History []TaskJSON `json:"history_tasks"`
	}
	e.ok("main_timeline", params{"id": m.ID}, &timeline)
	if len(timeline.Active) != 1 || len(timeline.History) != 1 || timeline.Main.Title != m.Title {
		t.Fatal(timeline)
	}
	for _, op := range []string{"main_finish", "main_reopen"} {
		e.fail(op, params{"id": m.ID, "expected_sha256": "stale"}, model.CodeStaleSHA256)
		e.ok(op, params{"id": m.ID, "expected_sha256": m.SHA256}, &m)
	}
}
