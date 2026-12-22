package model

import (
	"strings"
	"testing"
)

func mustEditTask(t *testing.T) *Task {
	t.Helper()
	task, err := NewTask("T-001", CreateInput{
		Title: "原始标题", Zone: "personal", ProjectDir: "/projects/demo",
		Goal: "原始目标", Checklist: []string{"已勾条款", "未勾条款"}, Now: testNow,
	})
	if err != nil {
		t.Fatalf("建卡失败: %v", err)
	}
	// 模拟 Agent 已勾掉第 1 条：只有这条路径能把条款置为已勾。
	if err := ApplyProgress(task, ProgressInput{Platform: "Codex", CheckItems: []string{"1"}, Actor: ActorMCP, Now: testNow}); err != nil {
		t.Fatalf("勾选失败: %v", err)
	}
	return task
}

func editInput(mut func(*EditInput)) EditInput {
	first, second := 1, 2
	in := EditInput{
		Title: "新标题", Goal: "新目标", Next: "新下一步",
		Checklist: []CheckEditItem{
			{SourceIndex: &first, Text: "已勾条款（改写）"},
			{SourceIndex: &second, Text: "未勾条款（改写）"},
			{SourceIndex: nil, Text: "新增条款"},
		},
		Actor: ActorHuman, Now: testNow,
	}
	if mut != nil {
		mut(&in)
	}
	return in
}

func TestApplyEditInheritsCheckedState(t *testing.T) {
	task := mustEditTask(t)
	if err := ApplyEdit(task, editInput(nil)); err != nil {
		t.Fatalf("编辑失败: %v", err)
	}
	if task.Title != "新标题" || task.Goal != "新目标" || task.Next != "新下一步" {
		t.Errorf("字段应更新：%q %q %q", task.Title, task.Goal, task.Next)
	}
	if len(task.Checklist) != 3 {
		t.Fatalf("清单应有 3 条，实际 %d", len(task.Checklist))
	}
	if !task.Checklist[0].Checked {
		t.Error("经 SourceIndex 继承的原已勾条款必须保持已勾")
	}
	if task.Checklist[1].Checked {
		t.Error("经 SourceIndex 继承的原未勾条款绝不能被置为已勾（防伪造勾选）")
	}
	if task.Checklist[2].Checked {
		t.Error("新增条款必须保持未勾")
	}
	if !strings.Contains(task.ReviewLog[len(task.ReviewLog)-1], "[用户 编辑] 更新了标题、目标、下一步、验收清单") {
		t.Errorf("应追加一条不含「打回」字样的编辑日志：%v", task.ReviewLog)
	}
	if task.Updated != "2026-12-20" {
		t.Errorf("编辑后应刷新 Updated，实际 %s", task.Updated)
	}
}

func TestApplyEditIdempotentNoLog(t *testing.T) {
	task := mustEditTask(t)
	before := strings.Join(task.ReviewLog, "\n")
	unchanged := EditInput{
		Title: task.Title, Goal: task.Goal, Next: task.Next,
		Checklist: []CheckEditItem{
			{SourceIndex: intPtr(1), Text: task.Checklist[0].Text},
			{SourceIndex: intPtr(2), Text: task.Checklist[1].Text},
		},
		Actor: ActorHuman, Now: testNow,
	}
	if err := ApplyEdit(task, unchanged); err != nil {
		t.Fatalf("无任何字段变化也应幂等成功: %v", err)
	}
	if after := strings.Join(task.ReviewLog, "\n"); after != before {
		t.Errorf("幂等编辑不得追加日志：\n前：%s\n后：%s", before, after)
	}
}

func TestApplyEditRejects(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*EditInput)
		code string
	}{
		{"MCP 编辑拒绝", func(in *EditInput) { in.Actor = ActorMCP }, CodeForbiddenForMCP},
		{"清单只有 1 条", func(in *EditInput) { in.Checklist = in.Checklist[:1] }, CodeInvalidField},
		{"清单 6 条", func(in *EditInput) {
			in.Checklist = []CheckEditItem{
				{Text: "一"}, {Text: "二"}, {Text: "三"}, {Text: "四"}, {Text: "五"}, {Text: "六"},
			}
		}, CodeInvalidField},
		{"空条款", func(in *EditInput) { in.Checklist[2].Text = "  " }, CodeMissingField},
		{"条款重复（忽略大小写与首尾空白）", func(in *EditInput) { in.Checklist[2].Text = " 已勾条款（改写） " }, CodeInvalidField},
		{"来源序号越界", func(in *EditInput) { in.Checklist[2].SourceIndex = intPtr(9) }, CodeInvalidField},
		{"来源序号为 0", func(in *EditInput) { in.Checklist[2].SourceIndex = intPtr(0) }, CodeInvalidField},
		{"重复引用同一来源", func(in *EditInput) { in.Checklist[2].SourceIndex = intPtr(1) }, CodeInvalidField},
		{"标题为空", func(in *EditInput) { in.Title = " " }, CodeMissingField},
		{"标题超长", func(in *EditInput) { in.Title = strings.Repeat("长", MaxTitleRunes+1) }, CodeInvalidField},
		{"下一步超长", func(in *EditInput) { in.Next = strings.Repeat("长", MaxNextRunes+1) }, CodeInvalidField},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := mustEditTask(t)
			in := editInput(nil)
			tc.mut(&in)
			if err := ApplyEdit(task, in); err == nil {
				t.Fatalf("应被拒绝")
			} else {
				wantCode(t, err, tc.code)
			}
		})
	}

	t.Run("非法状态拒绝", func(t *testing.T) {
		paused := mustEditTask(t)
		if err := ApplyPause(paused, "原因", "条件", testNow, ActorHuman); err != nil {
			t.Fatal(err)
		}
		wantCode(t, ApplyEdit(paused, editInput(nil)), CodeInvalidTransition)

		done := mustEditTask(t)
		if err := ApplySubmitReview(done, SubmitInput{Summary: "完成", Verification: "已验证", Actor: ActorHuman, Now: testNow}); err != nil {
			t.Fatal(err)
		}
		if err := ApplyAccept(done, testNow, ActorHuman); err != nil {
			t.Fatal(err)
		}
		wantCode(t, ApplyEdit(done, editInput(nil)), CodeInvalidTransition)
	})
	t.Run("待验收仍属活跃态可编辑", func(t *testing.T) {
		review := mustEditTask(t)
		if err := ApplySubmitReview(review, SubmitInput{Summary: "完成", Verification: "已验证", Actor: ActorHuman, Now: testNow}); err != nil {
			t.Fatal(err)
		}
		if err := ApplyEdit(review, editInput(nil)); err != nil {
			t.Fatalf("待验收任务应可编辑: %v", err)
		}
	})
}

func intPtr(i int) *int { return &i }
