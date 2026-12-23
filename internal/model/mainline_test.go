package model

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestMainFilesAndOptionalFields(t *testing.T) {
	for _, raw := range []string{"M-1", "m1", "001"} {
		if id, err := CanonicalMainID(raw); err != nil || id != "M-001" {
			t.Fatal(id, err)
		}
	}
	for _, id := range []string{"M-000", "M-0001", "M-01", "M-１２３", "M-001.md", "T-001", "M-9223372036854775808"} {
		if ValidMainID(id) {
			t.Fatal(id)
		}
	}
	m := MainLine{ID: "M-001", Title: "迭代", Zone: "demo", ProjectDir: t.TempDir(), Status: MainStatusActive, Goal: "下一版", Preamble: "备注", ExtraSections: []Section{{"手记", []string{"保留"}}}}
	data, err := MarshalMain(&m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalMain(data, m.ID)
	if err != nil || got.Preamble != m.Preamble || got.Goal != m.Goal || len(got.ExtraSections) != 1 || got.ExtraSections[0].Body[0] != "保留" {
		t.Fatal(got, err)
	}
	for _, bad := range [][]byte{bytes.Replace(data, []byte("title:"), []byte("key: x\ntitle:"), 1), bytes.Replace(data, []byte("M-001"), []byte("M-002"), 1)} {
		if _, err := UnmarshalMain(bad, m.ID); err == nil {
			t.Fatal("应拒绝未知字段或编号不符")
		}
	}
	old := &Task{ID: "T-001", Title: "卡", Zone: m.Zone, ProjectDir: m.ProjectDir, Status: StatusTodo, Owner: OwnerUser}
	raw, _ := MarshalTask(old)
	task, err := UnmarshalTask(raw, old.ID)
	if err != nil || bytes.Contains(raw, []byte("main_id:")) || bytes.Contains(raw, []byte("from_task_id:")) || task.Brief() != task.BriefWithContext("未挂载") {
		t.Fatal(string(raw), err)
	}
	for _, field := range []string{"main_id: M-1", "from_task_id: T-001", "from_task_id: 1"} {
		if _, err := UnmarshalTask(bytes.Replace(raw, []byte("title:"), []byte(field+"\ntitle:"), 1), old.ID); err == nil {
			t.Error(field)
		}
	}
}

func TestRelayGoalBoundaries(t *testing.T) {
	in := FollowUpTaskInput{Title: "接力", Zone: "demo", ProjectDir: t.TempDir(), Now: time.Now()}
	for _, goal := range []string{"~~~", "前言\n```swift\nlet a = 1", "## 覆盖小节"} {
		in.Goal = goal
		if err := ValidateFollowUp(in); err == nil {
			t.Errorf("接力目标应拒绝 %q", goal)
		}
		if _, err := new(MainLine).Edit(EditMainInput{Title: "主线", Goal: &goal}, in.Now); err == nil {
			t.Errorf("主线目标应拒绝 %q", goal)
		}
	}
	in.Goal = "~~~\n## 示例\n~~~"
	task, err := NewFollowUpTask("T-002", "T-001", in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := MarshalTask(task)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalTask(raw, task.ID)
	if err != nil || got.Goal != in.Goal || len(got.Checklist) != 2 || len(got.ReviewLog) != 1 {
		t.Fatal(got, err)
	}
}

func TestRelayRules(t *testing.T) {
	now := time.Now()
	in := FollowUpTaskInput{Title: "下一步", Zone: "demo", ProjectDir: t.TempDir(), MainID: "M-001", InitialStatus: StatusPaused, Now: now}
	task, err := NewFollowUpTask("T-002", "T-001", in)
	if err != nil || task.Status != StatusPaused || task.PausedReason == "" || task.ResumeWhen == "" || task.Platform != "" || task.Owner != OwnerUser || len(task.Checklist) != 2 {
		t.Fatal(task, err)
	}
	if brief := task.BriefWithContext("迭代"); !strings.Contains(brief, "所属主线：M-001 · 迭代") || strings.Contains(brief, "接力来源：") {
		t.Error(brief)
	}
	task.Next = "继续"
	if !strings.Contains(task.Brief(), "接力来源：承接自 T-001") {
		t.Error(task.Brief())
	}
	if _, err := ApplySetMain(task, "", now, ActorHuman); err == nil {
		t.Error("暂停卡不可改绑")
	}
	in.InitialStatus = StatusTodo
	in.ResumeWhen = "稍后"
	if err := ValidateFollowUp(in); err == nil {
		t.Error("待开始误收暂停条件")
	}
	task.Status = StatusTodo
	if changed, err := ApplySetMain(task, "M-001", now, ActorHuman); changed || err != nil {
		t.Error(err)
	}
	if changed, err := ApplySetMain(task, "M-002", now, ActorHuman); !changed || err != nil {
		t.Error(err)
	}
	edit := EditInput{Title: task.Title, Goal: task.Goal, Next: task.Next, Actor: ActorHuman, Now: now, MainID: new(string)}
	for i, c := range task.Checklist {
		n := i + 1
		edit.Checklist = append(edit.Checklist, CheckEditItem{SourceIndex: &n, Text: c.Text})
	}
	for range 2 {
		if err := ApplyEdit(task, edit); err != nil {
			t.Fatal(err)
		}
	}
	if task.MainID != "" || len(task.ReviewLog) != 3 || !strings.Contains(task.LatestReviewNote(), "所属主线") {
		t.Fatal(task)
	}
	task.Status = StatusReview
	if err := ApplyAcceptWithNote(task, "下一步\n测试", now, ActorHuman); err != nil || !strings.HasSuffix(task.LatestReviewNote(), "[用户 验收通过] 下一步 测试") {
		t.Fatal(task.ReviewLog, err)
	}
}
