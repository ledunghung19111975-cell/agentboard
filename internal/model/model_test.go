package model

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 20, 9, 30, 0, 0, time.Local)

func newTestTask(t *testing.T, status Status, owner Owner) *Task {
	t.Helper()
	task, err := NewTask("T-001", CreateInput{
		Title:      "测试任务",
		Zone:       "personal",
		ProjectDir: "/projects/demo",
		Owner:      owner,
		Platform:   "Codex",
		Checklist:  []string{"条款甲", "条款乙", "条款丙"},
		Actor:      ActorHuman,
		Now:        testNow,
	})
	if err != nil {
		t.Fatalf("建卡失败: %v", err)
	}
	task.Status = status
	return task
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	e, ok := AsError(err)
	if !ok {
		t.Fatalf("想要业务错误 %s，实际是 %v", code, err)
	}
	if e.Code != code {
		t.Fatalf("想要错误码 %s，实际 %s：%v", code, e.Code, err)
	}
}

// 验收 ①：状态机覆盖全转移矩阵。表里是方案第 4 节允许的组合，其余组合必须被拒绝。
func TestTransitionMatrix(t *testing.T) {
	type cell struct {
		from Status
		act  Action
		to   Status
	}
	allowed := map[cell]bool{
		{StatusTodo, ActionDispatch, StatusDoing}:  true,
		{StatusDoing, ActionProgress, StatusDoing}: true,
		{StatusDoing, ActionSubmit, StatusReview}:  true,
		{StatusReview, ActionAccept, StatusDone}:   true,
		{StatusReview, ActionReject, StatusDoing}:  true,
		{StatusTodo, ActionPause, StatusPaused}:    true,
		{StatusDoing, ActionPause, StatusPaused}:   true,
		{StatusReview, ActionPause, StatusPaused}:  true,
		{StatusPaused, ActionResume, StatusDoing}:  true,
		{StatusTodo, ActionVoid, StatusDone}:       true,
		{StatusDoing, ActionVoid, StatusDone}:      true,
		{StatusReview, ActionVoid, StatusDone}:     true,
	}
	statuses := []Status{StatusTodo, StatusDoing, StatusReview, StatusPaused, StatusDone, "乱写的状态"}
	actions := []Action{ActionDispatch, ActionProgress, ActionSubmit, ActionAccept, ActionReject, ActionPause, ActionResume, ActionVoid}
	for _, from := range statuses {
		for _, act := range actions {
			for _, actor := range []Actor{ActorHuman, ActorMCP} {
				got, err := Transition(from, act, actor)
				name := string(from) + "+" + string(act) + "/" + string(actor)
				if humanOnly[act] && actor != ActorHuman {
					if got != "" {
						t.Errorf("%s：MCP 不该拿到目标状态 %q", name, got)
					}
					wantCode(t, err, CodeForbiddenForMCP)
					continue
				}
				var target Status
				for c := range allowed {
					if c.from == from && c.act == act {
						target = c.to
					}
				}
				if target != "" {
					if err != nil || got != target {
						t.Errorf("%s：想要 %q，实际 %q（%v）", name, target, got, err)
					}
					continue
				}
				if got != "" {
					t.Errorf("%s：不该允许，实际得到 %q", name, got)
				}
				wantCode(t, err, CodeInvalidTransition)
			}
		}
	}
	if _, err := Transition(StatusTodo, Action("不存在"), ActorHuman); err == nil {
		t.Error("未知动作应报错")
	}
}

func TestNewTask(t *testing.T) {
	base := CreateInput{
		Title: "  多个   空白\n换行的标题 ", Zone: "personal", ProjectDir: "/projects/demo",
		Checklist: []string{" 条款一 ", "条款二"}, Now: testNow,
	}
	human, err := NewTask("T-001", base)
	if err != nil {
		t.Fatalf("人建卡失败: %v", err)
	}
	if human.Status != StatusTodo || human.Owner != OwnerUser {
		t.Errorf("人建卡应为 待开始/用户，实际 %s/%s", human.Status, human.Owner)
	}
	if human.Title != "多个 空白 换行的标题" || human.Checklist[0].Text != "条款一" {
		t.Errorf("单行字段应收拢空白：标题 %q，条款 %q", human.Title, human.Checklist[0].Text)
	}
	if human.Created != "2026-12-20" || human.Updated != "2026-12-20" {
		t.Errorf("日期字段错误：%s / %s", human.Created, human.Updated)
	}

	mcp := base
	mcp.Actor = ActorMCP
	mcp.Platform = "codex"
	agent, err := NewTask("T-001", mcp)
	if err != nil {
		t.Fatalf("MCP 建卡失败: %v", err)
	}
	if agent.Status != StatusDoing || agent.Owner != OwnerAgent || agent.Platform != "Codex" {
		t.Errorf("MCP 建卡应为 进行中/Agent/Codex，实际 %s/%s/%s", agent.Status, agent.Owner, agent.Platform)
	}
	if n := len(agent.ReviewLog); n != 1 || !strings.Contains(agent.ReviewLog[0], "[Codex 开工]") {
		t.Errorf("MCP 建卡应记一条开工，实际 %v", agent.ReviewLog)
	}

	cases := []struct {
		name string
		mut  func(*CreateInput)
		code string
	}{
		{"缺标题", func(in *CreateInput) { in.Title = "  " }, CodeMissingField},
		{"标题过长", func(in *CreateInput) { in.Title = strings.Repeat("长", MaxTitleRunes+1) }, CodeInvalidField},
		{"缺分区", func(in *CreateInput) { in.Zone = "" }, CodeMissingField},
		{"相对项目目录", func(in *CreateInput) { in.ProjectDir = "demo" }, CodeInvalidField},
		{"未知责任方", func(in *CreateInput) { in.Owner = "路人" }, CodeInvalidField},
		{"MCP 建卡缺平台", func(in *CreateInput) { in.Actor = ActorMCP }, CodeMissingField},
		{"清单只有 1 条", func(in *CreateInput) { in.Checklist = []string{"一"} }, CodeInvalidField},
		{"清单 6 条", func(in *CreateInput) { in.Checklist = []string{"1", "2", "3", "4", "5", "6"} }, CodeInvalidField},
		{"条款为空", func(in *CreateInput) { in.Checklist = []string{"一", " "} }, CodeMissingField},
		{"条款重复", func(in *CreateInput) { in.Checklist = []string{"一", "一"} }, CodeInvalidField},
		{"备注过长", func(in *CreateInput) { in.Note = strings.Repeat("注", MaxNoteRunes+1) }, CodeInvalidField},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.mut(&in)
			if _, err := NewTask("T-001", in); err == nil {
				t.Fatalf("应被拒绝")
			} else {
				wantCode(t, err, tc.code)
			}
		})
	}
}

func TestNormalizePlatform(t *testing.T) {
	for raw, want := range map[string]string{
		" codex ": "Codex", "ZCODE": "ZCode", "antigravity": "Antigravity", "OpenCode": "OpenCode",
		"自制 Agent": "自制 Agent", "": "",
	} {
		got, err := NormalizePlatform(raw)
		if err != nil || got != want {
			t.Errorf("NormalizePlatform(%q) = %q, %v，想要 %q", raw, got, err, want)
		}
	}
	if _, err := NormalizePlatform(strings.Repeat("x", 41)); err == nil {
		t.Error("超长平台名应报错")
	}
}

func TestApplyProgress(t *testing.T) {
	t.Run("派单把用户持有的任务交给 Agent", func(t *testing.T) {
		task := newTestTask(t, StatusTodo, OwnerUser)
		err := ApplyProgress(task, ProgressInput{Platform: "zcode", Actor: ActorMCP, Now: testNow})
		if err != nil {
			t.Fatalf("派单失败: %v", err)
		}
		if task.Status != StatusDoing || task.Owner != OwnerAgent || task.Platform != "ZCode" {
			t.Errorf("派单后应为 进行中/Agent/ZCode，实际 %s/%s/%s", task.Status, task.Owner, task.Platform)
		}
		if last := task.LatestReviewNote(); !strings.Contains(last, "[ZCode 开工]") {
			t.Errorf("应记录开工，实际 %q", last)
		}
	})
	t.Run("派单不覆盖显式指定的外部", func(t *testing.T) {
		task := newTestTask(t, StatusTodo, OwnerExtern)
		if err := ApplyProgress(task, ProgressInput{Platform: "Codex", Actor: ActorMCP, Now: testNow}); err != nil {
			t.Fatalf("派单失败: %v", err)
		}
		if task.Owner != OwnerExtern {
			t.Errorf("外部责任方不该被覆盖，实际 %s", task.Owner)
		}
	})
	t.Run("派单必须带平台", func(t *testing.T) {
		task := newTestTask(t, StatusTodo, OwnerUser)
		err := ApplyProgress(task, ProgressInput{Actor: ActorMCP, Now: testNow})
		wantCode(t, err, CodeMissingField)
		if task.Status != StatusTodo {
			t.Error("校验失败后任务不应被改动")
		}
	})
	t.Run("人开工可以不带平台，责任方不变", func(t *testing.T) {
		task := newTestTask(t, StatusTodo, OwnerUser)
		task.Platform = ""
		if err := ApplyProgress(task, ProgressInput{Actor: ActorHuman, Now: testNow}); err != nil {
			t.Fatalf("人开工失败: %v", err)
		}
		if task.Status != StatusDoing || task.Owner != OwnerUser {
			t.Errorf("自己做时责任方应保持用户：%s/%s", task.Status, task.Owner)
		}
		if last := task.LatestReviewNote(); !strings.Contains(last, "[用户 开工]") {
			t.Errorf("应以用户名义记录开工，实际 %q", last)
		}
	})
	t.Run("人指定平台即派给 Agent", func(t *testing.T) {
		task := newTestTask(t, StatusTodo, OwnerUser)
		if err := ApplyProgress(task, ProgressInput{Platform: "codex", Actor: ActorHuman, Now: testNow}); err != nil {
			t.Fatalf("派单失败: %v", err)
		}
		if task.Owner != OwnerAgent || task.Platform != "Codex" {
			t.Errorf("指定平台后应交给该平台的 Agent：%s/%s", task.Owner, task.Platform)
		}
	})
	t.Run("序号与条款原文都能勾选且可重复", func(t *testing.T) {
		task := newTestTask(t, StatusDoing, OwnerAgent)
		in := ProgressInput{
			Actor: ActorMCP, Now: testNow,
			NextStep: "抽查核心指标", Note: "回归已跑通",
			CheckItems:   []string{"1", "条款丙", " 3 "},
			AddArtifacts: []string{"docs/报告.md", "docs/报告.md", "outputs/x.xlsx"},
		}
		if err := ApplyProgress(task, in); err != nil {
			t.Fatalf("上报进度失败: %v", err)
		}
		if done, total := task.Progress(); done != 2 || total != 3 {
			t.Errorf("进度应为 2/3，实际 %d/%d", done, total)
		}
		if task.Next != "抽查核心指标" || task.Owner != OwnerAgent || task.Status != StatusDoing {
			t.Errorf("上报进度不该改状态或责任方：%s/%s/%s", task.Status, task.Owner, task.Next)
		}
		if !reflect.DeepEqual(task.Artifacts, []string{"docs/报告.md", "outputs/x.xlsx"}) {
			t.Errorf("产物应去重合并，实际 %v", task.Artifacts)
		}
		if last := task.LatestReviewNote(); !strings.Contains(last, "[Codex 进度] 回归已跑通") {
			t.Errorf("应记录进度备注，实际 %q", last)
		}
	})
	t.Run("任一清单项匹配失败则整体拒绝", func(t *testing.T) {
		for _, items := range [][]string{{"9"}, {"没有的条款"}, {""}, {"1", "没有的条款"}} {
			task := newTestTask(t, StatusDoing, OwnerAgent)
			err := ApplyProgress(task, ProgressInput{Actor: ActorMCP, CheckItems: items, Now: testNow})
			wantCode(t, err, CodeCheckItemNotFound)
			if done, _ := task.Progress(); done != 0 {
				t.Errorf("check_items %v 失败后不该勾上任何一项", items)
			}
		}
	})
	t.Run("待验收任务禁止上报进度并引导原卡补交", func(t *testing.T) {
		task := newTestTask(t, StatusReview, OwnerUser)
		err := ApplyProgress(task, ProgressInput{Actor: ActorMCP, CheckItems: []string{"1"}, Now: testNow})
		wantCode(t, err, CodeAlreadyPendingReview)
		if e, _ := AsError(err); !strings.Contains(e.Hint, "不要用 force_new") ||
			!strings.Contains(e.Hint, "原 task_id") || !strings.Contains(e.Hint, "task_submit_review") {
			t.Errorf("应引导原卡补交：%q", e.Hint)
		}
		if done, _ := task.Progress(); done != 0 {
			t.Error("被拒后不该勾上清单")
		}
	})
	t.Run("其他非法状态", func(t *testing.T) {
		task := newTestTask(t, StatusPaused, OwnerAgent)
		err := ApplyProgress(task, ProgressInput{Actor: ActorHuman, Now: testNow})
		wantCode(t, err, CodeInvalidTransition)
	})
}

// 验收 ①：task_submit_review 幂等追加。
func TestApplySubmitReview(t *testing.T) {
	task := newTestTask(t, StatusDoing, OwnerAgent)
	first := SubmitInput{Platform: "codex", Summary: "完成全部用例", Verification: "跑了回归；未覆盖压测",
		Artifacts: []string{"docs/a.md"}, Actor: ActorMCP, Now: testNow}
	if err := ApplySubmitReview(task, first); err != nil {
		t.Fatalf("提交失败: %v", err)
	}
	if task.Status != StatusReview || task.Owner != OwnerUser {
		t.Errorf("提交后应为 待验收/用户，实际 %s/%s", task.Status, task.Owner)
	}
	if task.Platform != "Codex" || task.Next != "验收：完成全部用例" {
		t.Errorf("平台与下一步错误：%s / %q", task.Platform, task.Next)
	}
	logs := len(task.ReviewLog)

	second := first
	second.Platform = "ZCode"
	second.Summary = "补了压测"
	second.Artifacts = []string{"docs/a.md", "docs/b.md"}
	if err := ApplySubmitReview(task, second); err != nil {
		t.Fatalf("重复提交应幂等，实际 %v", err)
	}
	if task.Status != StatusReview || task.Owner != OwnerUser {
		t.Errorf("重复提交不该改状态或责任方，实际 %s/%s", task.Status, task.Owner)
	}
	if task.Next != "验收：补了压测" {
		t.Errorf("重复提交应刷新验收摘要，实际 %q", task.Next)
	}
	if task.Platform != "Codex" {
		t.Errorf("重复提交不该改写首个提交平台，实际 %s", task.Platform)
	}
	if !reflect.DeepEqual(task.Artifacts, []string{"docs/a.md", "docs/b.md"}) {
		t.Errorf("重复提交应追加产物，实际 %v", task.Artifacts)
	}
	if len(task.ReviewLog) != logs+1 || !strings.Contains(task.LatestReviewNote(), "[ZCode 补充待验收] 补了压测") {
		t.Errorf("重复提交应追加一条记录，实际 %v", task.ReviewLog)
	}
	t.Run("补交长摘要只截断下一步", func(t *testing.T) {
		task := newTestTask(t, StatusReview, OwnerUser)
		in := second
		in.Summary = strings.Repeat("新", MaxNextRunes)
		if err := ApplySubmitReview(task, in); err != nil {
			t.Fatal(err)
		}
		if task.Next != "验收："+strings.Repeat("新", MaxNextRunes-4)+"…" || !strings.Contains(task.LatestReviewNote(), in.Summary) {
			t.Errorf("下一步应按字符截断，补交记录应保留全文：%q / %q", task.Next, task.LatestReviewNote())
		}
	})

	for name, mut := range map[string]func(*SubmitInput){
		"缺 summary":      func(in *SubmitInput) { in.Summary = " " },
		"缺 verification": func(in *SubmitInput) { in.Verification = "" },
	} {
		t.Run(name, func(t *testing.T) {
			task := newTestTask(t, StatusDoing, OwnerAgent)
			in := first
			mut(&in)
			wantCode(t, ApplySubmitReview(task, in), CodeMissingField)
			if task.Status != StatusDoing {
				t.Error("校验失败后任务不应被改动")
			}
		})
	}
	t.Run("平台可省略，沿用开工时登记的平台", func(t *testing.T) {
		task := newTestTask(t, StatusDoing, OwnerAgent) // 开工平台是 Codex
		in := SubmitInput{Summary: "完成", Verification: "已跑", Actor: ActorMCP, Now: testNow}
		if err := ApplySubmitReview(task, in); err != nil {
			t.Fatalf("省略平台应可提交：%v", err)
		}
		if task.Platform != "Codex" || !strings.Contains(task.LatestReviewNote(), "[Codex 提交待验收]") {
			t.Errorf("应以开工平台的名义记录：%s / %v", task.Platform, task.ReviewLog)
		}
		// 人自己做的任务没有平台，记录里写「用户」。
		task = newTestTask(t, StatusDoing, OwnerUser)
		task.Platform = ""
		in.Actor = ActorHuman
		if err := ApplySubmitReview(task, in); err != nil {
			t.Fatalf("提交失败：%v", err)
		}
		if last := task.LatestReviewNote(); !strings.Contains(last, "[用户 提交待验收]") {
			t.Errorf("应以用户名义记录，实际 %q", last)
		}
	})
	t.Run("未开工不能直接提交", func(t *testing.T) {
		task := newTestTask(t, StatusTodo, OwnerUser)
		err := ApplySubmitReview(task, first)
		wantCode(t, err, CodeInvalidTransition)
		if e, _ := AsError(err); !strings.Contains(e.Hint, "登记开工") {
			t.Errorf("应提示先登记开工，实际 %q", e.Hint)
		}
		human := first
		human.Actor = ActorHuman
		err = ApplySubmitReview(task, human)
		if e, _ := AsError(err); !strings.Contains(e.Hint, "agentboard start") {
			t.Errorf("人提交时应提示用 start 开工，实际 %q", e.Hint)
		}
	})
}

func TestHumanOnlyActions(t *testing.T) {
	t.Run("验收通过", func(t *testing.T) {
		task := newTestTask(t, StatusReview, OwnerUser)
		if err := ApplyAccept(task, testNow, ActorMCP); err == nil {
			t.Fatal("MCP 不能验收通过")
		} else {
			wantCode(t, err, CodeForbiddenForMCP)
		}
		if err := ApplyAccept(task, testNow, ActorHuman); err != nil {
			t.Fatalf("验收失败: %v", err)
		}
		if task.Status != StatusDone || task.Voided {
			t.Errorf("验收后应为 已完成且未作废，实际 %s/%v", task.Status, task.Voided)
		}
		if !strings.Contains(task.LatestReviewNote(), "[用户 验收通过]") {
			t.Errorf("应记录验收，实际 %v", task.ReviewLog)
		}
	})
	t.Run("打回必须填原因", func(t *testing.T) {
		task := newTestTask(t, StatusReview, OwnerUser)
		wantCode(t, ApplyReject(task, "  ", testNow, ActorHuman), CodeMissingField)
		if err := ApplyReject(task, "核心指标未抽查", testNow, ActorHuman); err != nil {
			t.Fatalf("打回失败: %v", err)
		}
		if task.Status != StatusDoing || task.Owner != OwnerAgent || task.Next != "返工：核心指标未抽查" {
			t.Errorf("打回后应为 进行中/Agent/返工，实际 %s/%s/%q", task.Status, task.Owner, task.Next)
		}
	})
	t.Run("暂停必须填原因与恢复条件", func(t *testing.T) {
		task := newTestTask(t, StatusDoing, OwnerAgent)
		wantCode(t, ApplyPause(task, "等环境", "", testNow, ActorHuman), CodeMissingField)
		wantCode(t, ApplyPause(task, "", "环境恢复", testNow, ActorHuman), CodeMissingField)
		if err := ApplyPause(task, "等环境", "环境恢复", testNow, ActorHuman); err != nil {
			t.Fatalf("暂停失败: %v", err)
		}
		if task.Status != StatusPaused || task.PausedReason != "等环境" || task.ResumeWhen != "环境恢复" {
			t.Errorf("暂停字段错误：%s / %q / %q", task.Status, task.PausedReason, task.ResumeWhen)
		}
	})
	t.Run("恢复", func(t *testing.T) {
		task := newTestTask(t, StatusPaused, OwnerAgent)
		task.PausedReason, task.ResumeWhen = "等环境", "环境恢复"
		if err := ApplyResume(task, testNow, ActorHuman); err != nil {
			t.Fatalf("恢复失败: %v", err)
		}
		if task.Status != StatusDoing || task.PausedReason != "" || task.ResumeWhen != "" {
			t.Errorf("恢复后应为 进行中并清掉暂停字段，实际 %s / %q / %q", task.Status, task.PausedReason, task.ResumeWhen)
		}
		wantCode(t, ApplyResume(task, testNow, ActorMCP), CodeForbiddenForMCP)
	})
	t.Run("作废", func(t *testing.T) {
		for _, from := range []Status{StatusTodo, StatusDoing, StatusReview} {
			task := newTestTask(t, from, OwnerAgent)
			if err := ApplyVoid(task, "", testNow, ActorHuman); err != nil {
				t.Fatalf("从 %s 作废失败: %v", from, err)
			}
			if task.Status != StatusDone || !task.Voided {
				t.Errorf("作废后应为 已完成（作废），实际 %s/%v", task.Status, task.Voided)
			}
			if !strings.Contains(task.LatestReviewNote(), "误建卡撤销") {
				t.Errorf("未填原因时应写默认原因，实际 %v", task.ReviewLog)
			}
		}
		wantCode(t, ApplyVoid(newTestTask(t, StatusDoing, OwnerAgent), "", testNow, ActorMCP), CodeForbiddenForMCP)
		wantCode(t, ApplyVoid(newTestTask(t, StatusPaused, OwnerAgent), "", testNow, ActorHuman), CodeInvalidTransition)
	})
}

func TestBriefAndViews(t *testing.T) {
	task := newTestTask(t, StatusTodo, OwnerUser)
	task.ID = "T-007"
	task.Goal = "完成固定回归"
	task.Checklist[1].Checked = true
	brief := task.Brief()
	for _, want := range []string{"【任务书】T-007 测试任务", "项目目录：/projects/demo", "分区：personal", "完成固定回归",
		"1. [ ] 条款甲", "2. [x] 条款乙", "3. [ ] 条款丙", "task_list", "task_upsert", "task_submit_review", "不要自行结项"} {
		if !strings.Contains(brief, want) {
			t.Errorf("任务书缺少 %q：\n%s", want, brief)
		}
	}
	if done, total := task.Progress(); done != 1 || total != 3 {
		t.Errorf("进度应为 1/3，实际 %d/%d", done, total)
	}
	if task.LatestReviewNote() != "" {
		t.Error("没有记录时最近记录应为空")
	}
	review := newTestTask(t, StatusReview, OwnerUser).Brief()
	if strings.Contains(review, "不要试图修改待验收") || !strings.Contains(review, "禁止用 force_new") ||
		!strings.Contains(review, "原 task_id 调用 task_submit_review") || !strings.Contains(review, "先打回原卡") {
		t.Errorf("复制待验收任务书应指引原卡补交或人工打回：\n%s", review)
	}
	if data, err := json.Marshal(E("X", "消息").WithHint("提示")); err != nil || !strings.Contains(string(data), `"hint":"提示"`) {
		t.Errorf("业务错误应可序列化给 MCP：%s %v", data, err)
	}
}

// ---- 任务文件编解码 ----

// planSample 是方案第 3.1 节的样例原文，日期不带引号，用来验证手写文件能读。
const planSample = `---
id: T-001
title: 补齐离线回归评测
zone: personal
project_dir: /path/to/project
status: 待验收
owner: 用户
platform: Codex
next: 验收：回归结果与异常样本清单
created: 2026-12-20
updated: 2026-12-20
artifacts:
  - docs/report.md
  - outputs/eval.xlsx
---

## 目标与范围
完成固定回归并输出差异报告。

## 验收清单
- [x] 跑通固定回归脚本
- [x] 核对错例并输出报告
- [ ] 人工抽查核心指标

## 验收与打回记录
- 2026-12-20 [Codex 提交待验收] 已完成全部用例；未覆盖项：暂未跑延迟压测。
`

func TestUnmarshalPlanSample(t *testing.T) {
	task, err := UnmarshalTask([]byte(planSample), "T-001")
	if err != nil {
		t.Fatalf("样例解析失败: %v", err)
	}
	if task.Created != "2026-12-20" || task.Updated != "2026-12-20" {
		t.Errorf("不带引号的日期应读成字符串：%q / %q", task.Created, task.Updated)
	}
	if task.Status != StatusReview || task.Owner != OwnerUser || task.Platform != "Codex" {
		t.Errorf("状态类字段错误：%s/%s/%s", task.Status, task.Owner, task.Platform)
	}
	if task.Goal != "完成固定回归并输出差异报告。" || task.Next != "验收：回归结果与异常样本清单" {
		t.Errorf("正文与下一步错误：%q / %q", task.Goal, task.Next)
	}
	if done, total := task.Progress(); done != 2 || total != 3 || task.Checklist[2].Text != "人工抽查核心指标" {
		t.Errorf("清单错误：%d/%d %v", done, total, task.Checklist)
	}
	if !reflect.DeepEqual(task.Artifacts, []string{"docs/report.md", "outputs/eval.xlsx"}) {
		t.Errorf("产物错误：%v", task.Artifacts)
	}
	if n := len(task.ReviewLog); n != 1 || !strings.HasPrefix(task.ReviewLog[0], "- 2026-12-20 [Codex 提交待验收]") {
		t.Errorf("记录错误：%v", task.ReviewLog)
	}
}

func TestMarshalMatchesPlanLayout(t *testing.T) {
	task, err := UnmarshalTask([]byte(planSample), "T-001")
	if err != nil {
		t.Fatalf("样例解析失败: %v", err)
	}
	data, err := MarshalTask(task)
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	for _, want := range []string{
		"---\nid: T-001\ntitle: 补齐离线回归评测\nzone: personal\nproject_dir: /path/to/project\nstatus: 待验收\nowner: 用户\nplatform: Codex\n",
		"artifacts:\n    - docs/report.md\n    - outputs/eval.xlsx\n---\n\n## 目标与范围\n",
		"\n## 验收清单\n- [x] 跑通固定回归脚本\n- [x] 核对错例并输出报告\n- [ ] 人工抽查核心指标\n",
		"\n## 验收与打回记录\n- 2026-12-20 [Codex 提交待验收] 已完成全部用例；未覆盖项：暂未跑延迟压测。\n",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("输出缺少 %q：\n%s", want, data)
		}
	}
	again, err := UnmarshalTask(data, "T-001")
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if !reflect.DeepEqual(task, again) {
		t.Error("编码再解码应得到相同任务")
	}
}

func TestTaskFileRoundTripTrickyText(t *testing.T) {
	task, err := NewTask("T-012", CreateInput{
		Title: `标题带 "引号"、#井号 和: 冒号 2026-12-20 true`, Zone: "personal", ProjectDir: "/projects/demo",
		Owner: OwnerExtern, Platform: "OpenCode", Next: "下一步: 做 \"A/B\" #1",
		Checklist: []string{"条款: 带冒号", "条款 #2 是 [方括号]"}, Goal: "第一行\n\n```md\n## 代码块里的标题\n```\n最后一行",
		Actor: ActorHuman, Now: testNow,
	})
	if err != nil {
		t.Fatalf("建卡失败: %v", err)
	}
	task.Artifacts = []string{"产物 空格.md", `带"引号".txt`}
	task.Status = StatusReview
	task.ReviewLog = []string{"- 2026-12-20 09:30 [用户 打回] 原因：再查"}
	data, err := MarshalTask(task)
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	again, err := UnmarshalTask(data, "T-012")
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if !reflect.DeepEqual(task, again) {
		t.Errorf("往返后不一致：\n%+v\n%+v", task, again)
	}
	if task.Goal == "" || !strings.Contains(again.Goal, "## 代码块里的标题") {
		t.Error("代码块里的 ## 不该被当成小节标题")
	}
}

func TestUnmarshalKeepsHandwrittenContent(t *testing.T) {
	raw := strings.Replace(planSample, "## 验收与打回记录",
		"  - 备注：这条不是清单项\n\n## 自定义小节\n保留我\n\n## 验收与打回记录", 1)
	raw = strings.Replace(raw, "---\n\n## 目标与范围", "---\n\n正文开头的手写说明。\n\n## 目标与范围", 1)
	task, err := UnmarshalTask([]byte(raw), "T-001")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !reflect.DeepEqual(task.ChecklistExtra, []string{"  - 备注：这条不是清单项"}) {
		t.Errorf("清单小节里的非清单行应保留：%q", task.ChecklistExtra)
	}
	if len(task.ExtraSections) != 1 || task.ExtraSections[0].Title != "自定义小节" || task.ExtraSections[0].Body[0] != "保留我" {
		t.Errorf("未识别小节应原样保留：%+v", task.ExtraSections)
	}
	if task.Preamble != "正文开头的手写说明。" {
		t.Errorf("frontmatter 之后的说明应保留：%q", task.Preamble)
	}
	out, err := MarshalTask(task)
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	for _, want := range []string{"  - 备注：这条不是清单项", "## 自定义小节\n保留我", "正文开头的手写说明。"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("重新编码后丢失 %q：\n%s", want, out)
		}
	}
	// 再读一次应稳定：写回不会丢内容。
	if _, err := UnmarshalTask(out, "T-001"); err != nil {
		t.Fatalf("二次解析失败: %v", err)
	}
}

func TestUnmarshalRejectsBadFiles(t *testing.T) {
	cases := map[string]struct {
		raw  string
		code string
	}{
		"缺起始分隔线":         {strings.Replace(planSample, "---\n", "", 1), CodeTaskFileInvalid},
		"缺结束分隔线":         {strings.Replace(planSample, "\n---\n\n## 目标与范围", "\n\n## 目标与范围", 1), CodeTaskFileInvalid},
		"编号不一致":          {planSample, CodeTaskFileInvalid},
		"未知状态":           {strings.Replace(planSample, "status: 待验收", "status: 搁置", 1), CodeTaskFileInvalid},
		"未知责任方":          {strings.Replace(planSample, "owner: 用户", "owner: 路人", 1), CodeTaskFileInvalid},
		"相对项目目录":         {strings.Replace(planSample, "project_dir: /path/to/project", "project_dir: project", 1), CodeTaskFileInvalid},
		"未知字段":           {strings.Replace(planSample, "zone: personal", "zone: personal\npriority: high", 1), CodeTaskFileInvalid},
		"重复字段":           {strings.Replace(planSample, "zone: personal", "zone: personal\nzone: work", 1), CodeTaskFileInvalid},
		"frontmatter 非法": {strings.Replace(planSample, "title: 补齐离线回归评测", "title: [没有闭合", 1), CodeTaskFileInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			id := "T-001"
			if name == "编号不一致" {
				id = "T-002"
			}
			_, err := UnmarshalTask([]byte(tc.raw), id)
			wantCode(t, err, tc.code)
		})
	}
}

func TestUnmarshalToleratesCRLF(t *testing.T) {
	task, err := UnmarshalTask([]byte(strings.ReplaceAll(planSample, "\n", "\r\n")), "T-001")
	if err != nil {
		t.Fatalf("CRLF 文件应能解析: %v", err)
	}
	if done, total := task.Progress(); done != 2 || total != 3 {
		t.Errorf("CRLF 下清单错误：%d/%d", done, total)
	}
}

// ---- 路径与分区 ----

func TestZones(t *testing.T) {
	root := t.TempDir()
	personal, work := filepath.Join(root, "个人"), filepath.Join(root, "工作")
	secret := filepath.Join(personal, "密钥")
	for _, d := range []string{personal, work, secret} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rp, err := ResolvePath(personal)
	if err != nil {
		t.Fatal(err)
	}
	rw, err := ResolvePath(work)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := ResolvePath(secret)
	if err != nil {
		t.Fatal(err)
	}
	zones := Zones{
		{Name: "personal", AllowRoots: []string{rp}, DenyRoots: []string{rs}},
		{Name: "work", AllowRoots: []string{rw}},
	}
	if err := zones.Validate(); err != nil {
		t.Fatalf("分区表应合法: %v", err)
	}
	zone, err := zones.Resolve(rp + "/子项目")
	if err != nil || zone.Name != "personal" {
		t.Errorf("应命中 personal：%v %v", zone, err)
	}
	_, err = zones.Resolve(rs + "/id_rsa")
	wantCode(t, err, CodeZoneNotFound)
	_, err = zones.Resolve(root)
	wantCode(t, err, CodeZoneNotFound)

	if z, err := zones.ByName("work"); err != nil || z.Name != "work" {
		t.Errorf("按名取分区失败：%v %v", z, err)
	}
	_, err = zones.ByName("nope")
	wantCode(t, err, CodeZoneNotFound)

	rr, err := ResolvePath(root)
	if err != nil {
		t.Fatal(err)
	}
	overlap := append(zones, Zone{Name: "all", AllowRoots: []string{rr}})
	_, err = overlap.Resolve(rw)
	wantCode(t, err, CodeZoneAmbiguous)

	for name, bad := range map[string]Zones{
		"空表":    {},
		"没有允许根": {{Name: "a"}},
		"重名":    {{Name: "a", AllowRoots: []string{rp}}, {Name: "a", AllowRoots: []string{rw}}},
		"非法分区名": {{Name: "a/b", AllowRoots: []string{rp}}},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%s 应校验失败", name)
		}
	}
}

func TestWithin(t *testing.T) {
	for p, want := range map[string]bool{
		"/a/b": true, "/a/b/c": true, "/a/bc": false, "/a": false, "/a/b/../b/c": true, "/a/../b/c": false,
	} {
		if got := Within("/a/b", p); got != want {
			t.Errorf("Within(/a/b, %s) = %v，想要 %v", p, got, want)
		}
	}
}

func TestNormalizeArtifact(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "项目 目录")
	outside := filepath.Join(root, "项目 目录外")
	private := filepath.Join(project, "docs", "private")
	for _, d := range []string{filepath.Join(project, "docs"), outside, private} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	report := filepath.Join(project, "docs", "回归 报告.md")
	write(report)
	write(filepath.Join(outside, "secret.txt"))
	write(filepath.Join(private, "token.txt"))
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(project, "逃逸.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(report, filepath.Join(project, "内部.txt")); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolvePath(project)
	if err != nil {
		t.Fatal(err)
	}
	rprivate, err := ResolvePath(private)
	if err != nil {
		t.Fatal(err)
	}
	zone := &Zone{Name: "personal", AllowRoots: []string{resolved}, DenyRoots: []string{rprivate}}

	cases := []struct {
		name string
		raw  string
		rel  string
		code string
	}{
		{"相对路径", "docs/回归 报告.md", "docs/回归 报告.md", ""},
		{"带 ./ 与冗余分量", "./docs/./回归 报告.md", "docs/回归 报告.md", ""},
		{"未解析的绝对路径（系统软链下）", report, "docs/回归 报告.md", ""},
		{"解析后的绝对路径", filepath.Join(resolved, "docs", "回归 报告.md"), "docs/回归 报告.md", ""},
		{"分区内软链", "内部.txt", "内部.txt", ""},
		{"相对 .. 越界", "../项目 目录外/secret.txt", "", CodeArtifactRejected},
		{"绝对路径越界", filepath.Join(outside, "secret.txt"), "", CodeArtifactRejected},
		{"软链指向项目外", "逃逸.txt", "", CodeArtifactRejected},
		{"落在拒绝范围", "docs/private/token.txt", "", CodeArtifactRejected},
		{"不存在", "docs/没有.md", "", CodeArtifactNotFound},
		{"项目目录本身", ".", "", CodeArtifactRejected},
		{"空路径", "  ", "", CodeArtifactRejected},
		{"中间夹换行", "docs/a\nb.md", "", CodeArtifactRejected},
		{"首尾空白被剪掉后按正常路径处理", "  docs/没有.md \n", "", CodeArtifactNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rel, err := NormalizeArtifact(resolved, tc.raw, zone)
			if tc.code != "" {
				wantCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatalf("应通过: %v", err)
			}
			if rel != tc.rel {
				t.Errorf("想要 %q，实际 %q", tc.rel, rel)
			}
		})
	}
	t.Run("不传分区时只做项目目录检查", func(t *testing.T) {
		if _, err := NormalizeArtifact(resolved, "docs/private/token.txt", nil); err != nil {
			t.Errorf("没有分区沙箱时应放行: %v", err)
		}
	})
}

func TestLexicalPath(t *testing.T) {
	// 显式构造临时目录别名，不依赖系统临时目录本身是否为软链。
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "alias")
	if err := os.Symlink(t.TempDir(), root); err != nil {
		t.Fatal(err)
	}
	personal := filepath.Join(root, "personal")
	work := filepath.Join(root, "work")
	mid := filepath.Join(personal, "中间目录")
	for _, d := range []string{personal, work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plain := filepath.Join(personal, "文件.md")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(work, "文件.md")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(work, filepath.Join(personal, "到work")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(work, mid); err != nil {
		t.Fatal(err)
	}
	rp, err := ResolvePath(personal)
	if err != nil {
		t.Fatal(err)
	}
	rplain, err := ResolvePath(plain)
	if err != nil {
		t.Fatal(err)
	}

	// 这里没有项目内软链，最深的软链分量是临时目录别名。
	if got := LexicalPath(plain); got != plain || plain == rplain {
		t.Errorf("字面位置应保持输入形式：%q（真实 %q）", got, rplain)
	}
	leaf, _ := ResolvePath(filepath.Join(personal, "到work"))
	if got := LexicalPath(filepath.Join(personal, "到work")); got != filepath.Join(rp, "到work") || got == leaf {
		t.Errorf("叶子软链应保留字面位置：%q（真实 %q）", got, leaf)
	}
	got := LexicalPath(filepath.Join(mid, "文件.md"))
	if want := filepath.Join(rp, "中间目录", "文件.md"); got != want {
		t.Errorf("中间目录软链应保留其下的字面尾巴：%q，想要 %q", got, want)
	}
}

func TestAbsPathAndResolvePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("没有主目录")
	}
	if got, err := AbsPath("~/x/../y"); err != nil || got != filepath.Join(home, "y") {
		t.Errorf("AbsPath 应展开 ~ 并清洗：%q %v", got, err)
	}
	if _, err := AbsPath("  "); err == nil {
		t.Error("空路径应报错")
	}
	if _, err := ResolvePath(filepath.Join(t.TempDir(), "不存在")); err == nil {
		t.Error("不存在的路径应报错")
	}
	if _, err := ResolvePath(""); err == nil {
		t.Error("空路径应报错")
	}
}
