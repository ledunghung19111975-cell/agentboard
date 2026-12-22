package model

import (
	"strings"
	"testing"
	"time"
)

// 打回原因超过「下一步」上限（300 字）时，任务书必须把完整原因补回来，不能截丢后半段意见。
func TestBriefKeepsFullRejectReason(t *testing.T) {
	long := strings.Repeat("意见", 160) // 320 字，超过「下一步」上限 300
	short := &Task{ID: "T-001", Title: "短原因", ProjectDir: "/tmp/demo", Zone: "personal", Status: StatusReview}
	if err := ApplyReject(short, "小问题", time.Now(), ActorHuman); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(short.Brief(), "完整打回原因：") {
		t.Errorf("短原因不应补完整行：\n%s", short.Brief())
	}

	// 边界：298 字原因本身 ≤ 300，但加上「返工：」前缀后达到 301 字被截断，也应补完整行。
	borderline := strings.Repeat("字", 298)
	bTask := &Task{ID: "T-003", Title: "边界原因", ProjectDir: "/tmp/demo", Zone: "personal", Status: StatusReview}
	if err := ApplyReject(bTask, borderline, time.Now(), ActorHuman); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(bTask.Next, "…") {
		t.Fatalf("前置条件：298 字加前缀后应被截断：%q", bTask.Next)
	}
	if !strings.Contains(bTask.Brief(), "完整打回原因："+borderline) {
		t.Errorf("298 字边界原因应补完整打回原因：\n%s", bTask.Brief())
	}

	task := &Task{ID: "T-002", Title: "长原因", ProjectDir: "/tmp/demo", Zone: "personal", Status: StatusReview}
	if err := ApplyReject(task, long, time.Now(), ActorHuman); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(task.Next, "…") {
		t.Fatalf("前置条件：该原因应使「下一步」被截断：%q", task.Next)
	}
	brief := task.Brief()
	if !strings.Contains(brief, "完整打回原因："+long) {
		t.Errorf("任务书应补完整打回原因：\n%s", brief)
	}

	// 最新一条不是打回记录时，即使正文引用了「 打回] 原因：」也不得误补。
	spoof := &Task{
		ID:         "T-004",
		Title:      "非打回记录",
		ProjectDir: "/tmp/demo",
		Zone:       "personal",
		Status:     StatusReview,
		Next:       "验收：核对引用文本",
		ReviewLog: []string{
			"- 2026-12-21 10:00 [Codex 提交待验收] 正文提到 打回] 原因：" + long,
		},
	}
	if strings.Contains(spoof.Brief(), "完整打回原因：") {
		t.Errorf("非打回记录不应误补完整打回原因：\n%s", spoof.Brief())
	}
}
