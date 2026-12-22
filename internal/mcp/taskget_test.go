package mcp

import (
	"strings"
	"testing"

	"agentboard/internal/board"
	"agentboard/internal/model"
)

// 归档到 archive/done 的两条路径：验收通过 / 作废。
func acceptViaBoard(t *testing.T, h *harness, id string) {
	t.Helper()
	if _, err := h.board.StartEntry(id, "", board.ProgressInput{}); err != nil {
		t.Fatal(err)
	}
	if err := h.board.Submit(id, "", model.SubmitInput{Summary: "完成", Verification: "已验证"}); err != nil {
		t.Fatal(err)
	}
	if err := h.board.Accept(id, ""); err != nil {
		t.Fatal(err)
	}
}

func TestMCPTaskGet(t *testing.T) {
	fx := newFixture(t)
	h := start(t, fx, auto(), nil, false)
	h.initialize("2025-06-18")

	personal := humanCreate(t, h, "要查的任务", fx.personal, "条款一", "条款二")
	workTask := humanCreate(t, h, "别区任务", fx.work, "条款一", "条款二")
	acceptViaBoard(t, h, personal.ID)
	if err := h.board.Void(workTask.ID, "", "误建"); err != nil {
		t.Fatal(err)
	}

	t.Run("工具清单含 task_get 且 auto-zone 必填 cwd 与 task_id", func(t *testing.T) {
		req := toolRequired(t, h, "task_get")
		if len(req) != 2 || !contains(req, "cwd") || !contains(req, "task_id") {
			t.Errorf("task_get 必填参数应含 cwd 与 task_id：%v", req)
		}
	})
	t.Run("查活跃任务带可用指纹", func(t *testing.T) {
		live := humanCreate(t, h, "活跃对照", fx.personal, "条款一", "条款二")
		r := h.call("task_get", map[string]any{"cwd": fx.personal, "task_id": live.ID})
		wantOK(t, r)
		if r.data["archived"] != false || r.data["status"] != "待开始" {
			t.Errorf("活跃详情标志错误：%v", r.data)
		}
		if sha, _ := r.data["sha256"].(string); sha == "" {
			t.Errorf("活跃任务应返回可用指纹：%v", r.data["sha256"])
		}
		if _, ok := r.data["goal"]; !ok {
			t.Errorf("详情应含 goal 字段：%v", r.data)
		}
	})
	t.Run("查已验收归档任务", func(t *testing.T) {
		r := h.call("task_get", map[string]any{"cwd": fx.personal, "task_id": personal.ID})
		wantOK(t, r)
		if r.data["archived"] != true || r.data["status"] != "已完成" || r.data["voided"] == true {
			t.Errorf("归档详情标志错误：%v", r.data)
		}
		if sha, _ := r.data["sha256"].(string); sha != "" {
			t.Errorf("已归档任务的指纹应置空（不可用于写回 CAS）：%q", sha)
		}
		logs, _ := r.data["review_log"].([]any)
		found := false
		for _, l := range logs {
			if s, _ := l.(string); strings.Contains(s, "验收通过") {
				found = true
			}
		}
		if !found {
			t.Errorf("应能读回验收记录：%v", logs)
		}
	})
	t.Run("查已作废归档任务", func(t *testing.T) {
		voided := humanCreate(t, h, "作废对照", fx.personal, "条款一", "条款二")
		if err := h.board.Void(voided.ID, "", "误建"); err != nil {
			t.Fatal(err)
		}
		r := h.call("task_get", map[string]any{"cwd": fx.personal, "task_id": voided.ID})
		wantOK(t, r)
		if r.data["voided"] != true || r.data["archived"] != true {
			t.Errorf("作废详情应 voided=true archived=true：%v", r.data)
		}
	})
	t.Run("跨区活跃与归档一律 TASK_NOT_FOUND", func(t *testing.T) {
		wantRejected(t, h.call("task_get", map[string]any{"cwd": fx.personal, "task_id": workTask.ID}), model.CodeTaskNotFound)
	})
	t.Run("编号写法会被规范", func(t *testing.T) {
		raw := strings.TrimPrefix(personal.ID, "T-")
		r := h.call("task_get", map[string]any{"cwd": fx.personal, "task_id": raw})
		wantOK(t, r)
		if r.data["id"] != personal.ID {
			t.Errorf("%q 应规范为 %s：%v", raw, personal.ID, r.data["id"])
		}
	})
	t.Run("缺 task_id 与坏编号报业务错误", func(t *testing.T) {
		wantRejected(t, h.call("task_get", map[string]any{"cwd": fx.personal}), model.CodeMissingField)
		wantRejected(t, h.call("task_get", map[string]any{"cwd": fx.personal, "task_id": "不是编号"}), model.CodeInvalidField)
		wantRejected(t, h.call("task_get", map[string]any{"task_id": personal.ID}), model.CodeMissingCWD)
	})
	h.close()
}

func TestMCPTaskGetFixedZone(t *testing.T) {
	fx := newFixture(t)
	h := start(t, fx, fixed("personal"), nil, false)
	h.initialize("2025-06-18")

	personal := humanCreate(t, h, "固定分区查询", fx.personal, "条款一", "条款二")
	if req := toolRequired(t, h, "task_get"); !contains(req, "task_id") || contains(req, "cwd") {
		t.Errorf("固定分区下 task_get 只必填 task_id：%v", req)
	}
	r := h.call("task_get", map[string]any{"task_id": personal.ID})
	wantOK(t, r)
	if r.data["id"] != personal.ID {
		t.Errorf("省略 cwd 应按固定分区查询：%v", r.data["id"])
	}
	// 传了 cwd 仍校验分区：指向别的分区一样拒绝。
	wantRejected(t, h.call("task_get", map[string]any{"cwd": fx.work, "task_id": personal.ID}), model.CodeZoneDenied)

	// 已归档任务在固定分区同样可查。
	acceptViaBoard(t, h, personal.ID)
	r = h.call("task_get", map[string]any{"task_id": personal.ID})
	wantOK(t, r)
	if r.data["archived"] != true {
		t.Errorf("固定分区应能查到已归档任务：%v", r.data["archived"])
	}
	h.close()
}
