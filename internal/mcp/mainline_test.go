package mcp

import (
	"agentboard/internal/model"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMainScopePathDenied(t *testing.T) {
	fx := newFixture(t)
	denied := filepath.Join(fx.personal, "private")
	if err := os.Mkdir(denied, 0700); err != nil {
		t.Fatal(err)
	}
	fx.zones[0].DenyRoots = []string{denied}
	h := start(t, fx, auto(), nil, false)
	defer h.close()
	h.initialize("2025-06-18")
	for _, dir := range []string{denied, fx.work} {
		link := filepath.Join(dir, "link")
		if err := os.Symlink(fx.personal, link); err != nil {
			t.Fatal(err)
		}
		leaf := filepath.Join(fx.personal, "inner-"+filepath.Base(dir))
		if err := os.Symlink(fx.personal, leaf); err != nil {
			t.Fatal(err)
		}
		for _, cwd := range []string{link, filepath.Join(link, filepath.Base(leaf))} {
			wantRejected(t, h.call("task_list", map[string]any{"cwd": cwd}), model.CodeZoneDenied)
		}
	}
}

func TestScopedMainAccess(t *testing.T) {
	fx := newFixture(t)
	h := start(t, fx, auto(), nil, false)
	defer h.close()
	h.initialize("2025-06-18")
	type args = map[string]any
	for _, dir := range []string{fx.personal, fx.work, fx.personal, fx.work} {
		m, err := h.board.CreateMainEntry(model.CreateMainInput{Title: "主线", ProjectDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		if m.Main.ID == "M-003" {
			if _, err = h.board.FinishMainEntry(m.Main.ID, m.SHA256); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(fx.dataDir, "mains", "M-004.md"), []byte("不可泄露内容"), 0600); err != nil {
		t.Fatal(err)
	}
	list := h.call("task_list", args{"cwd": fx.personal})
	wantOK(t, list)
	lines := list.data["main_lines"].([]any)
	if len(lines) != 1 || lines[0].(args)["id"] != "M-001" {
		t.Fatal(list)
	}
	create := args{"cwd": fx.personal, "title": "任务", "needs_review": true, "platform": "Codex", "checklist": []string{"甲", "乙"}, "main_id": "m1"}
	wantOK(t, h.call("task_upsert", create))
	for _, id := range []string{"M-002", "M-003", "M-004", "M-005"} {
		create["main_id"] = id
		r := h.call("task_upsert", create)
		wantRejected(t, r, model.CodeMainNotFound)
		if r.message() != "未找到主线 "+id || strings.Contains(r.message(), fx.work) {
			t.Fatal(r)
		}
	}
	for _, id := range []string{"", "  ", "1", "M-001"} {
		wantOK(t, h.call("task_upsert", args{"cwd": fx.personal, "task_id": "1", "main_id": id, "next_step": "继续"}))
		r := h.call("task_get", args{"cwd": fx.personal, "task_id": "1"})
		if r.data["main_id"] != "M-001" || r.data["main_title"] != "主线" {
			t.Fatal(r)
		}
	}
	wantRejected(t, h.call("task_upsert", args{"cwd": fx.personal, "task_id": "1", "main_id": "2"}), model.CodeForbiddenForMCP)
	other := humanCreate(t, h, "另一个", fx.personal, "一", "二")
	if other.ID != "T-002" {
		t.Fatal("非法主线消耗编号", other.ID)
	}
	for _, id := range []string{"2", "3", "4", "5"} {
		wantRejected(t, h.call("task_upsert", args{"cwd": fx.personal, "task_id": "2", "main_id": id, "platform": "Codex"}), model.CodeMainNotFound)
	}
	wantOK(t, h.call("task_upsert", args{"cwd": fx.personal, "task_id": "2", "main_id": "1", "platform": "Codex"}))
	list = h.call("task_list", args{"cwd": fx.personal})
	if tasks := list.data["tasks"].([]any); len(tasks) != 2 || tasks[1].(args)["main_title"] != "主线" {
		t.Fatal(list)
	}
}
