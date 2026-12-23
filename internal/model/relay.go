package model

import (
	"strings"
	"time"
	"unicode/utf8"
)

type FollowUpTaskInput struct {
	Title, Zone, ProjectDir, MainID, Goal, Next, PausedReason, ResumeWhen string
	InitialStatus                                                         Status
	Owner                                                                 Owner
	Checklist                                                             []string
	Now                                                                   time.Time
}

func ValidateFollowUp(in FollowUpTaskInput) error {
	_, err := prepareFollowUp("T-001", &in)
	return err
}

func prepareFollowUp(srcID string, in *FollowUpTaskInput) (CreateInput, error) {
	if len(in.Checklist) == 0 {
		in.Checklist = []string{"承接 " + srcID + " 交付物完成本阶段目标", "整理产出并提交人工验收"}
	}
	if oneLine(in.Next) == "" {
		in.Next = "承接自 " + srcID + " 验收通过"
	}
	if err := validateGoal(in.Goal); err != nil {
		return CreateInput{}, err
	}
	reason, when := oneLine(in.PausedReason), oneLine(in.ResumeWhen)
	switch in.InitialStatus {
	case "", StatusTodo:
		if reason != "" || when != "" {
			return CreateInput{}, E(CodeInvalidField, "待开始任务不能填写暂停原因或恢复条件")
		}
	case StatusPaused:
		if reason == "" {
			reason = "暂缓（承接自 " + srcID + "）"
		}
		if when == "" {
			when = "待条件成熟后手动恢复"
		}
		if err := checkText("暂停原因", reason, MaxReasonRunes); err != nil {
			return CreateInput{}, err
		}
		if err := checkText("恢复条件", when, MaxReasonRunes); err != nil {
			return CreateInput{}, err
		}
		in.PausedReason, in.ResumeWhen = reason, when
	default:
		return CreateInput{}, E(CodeInvalidField, "下一步只能待开始或已暂停")
	}
	create := CreateInput{Title: in.Title, Zone: in.Zone, ProjectDir: in.ProjectDir, MainID: in.MainID, Owner: in.Owner, Goal: in.Goal, Next: in.Next, Checklist: in.Checklist, Actor: ActorHuman, Now: in.Now}
	return create, ValidateCreate(create)
}

func NewFollowUpTask(id, srcID string, in FollowUpTaskInput) (*Task, error) {
	if !ValidID(id) || !ValidID(srcID) || id == srcID {
		return nil, E(CodeInvalidField, "接力来源编号无效")
	}
	create, err := prepareFollowUp(srcID, &in)
	if err != nil {
		return nil, err
	}
	t, err := NewTask(id, create)
	if err != nil {
		return nil, err
	}
	if in.InitialStatus == StatusPaused {
		t.Status, t.PausedReason, t.ResumeWhen = StatusPaused, in.PausedReason, in.ResumeWhen
	}
	t.FromTaskID = srcID
	t.addLog(in.Now, "[用户 接力建卡] 承接自 %s 验收通过", srcID)
	return t, nil
}

func validateGoal(goal string) error {
	goal = strings.TrimSpace(goal)
	if utf8.RuneCountInString(goal) > MaxMainGoalRunes {
		return E(CodeInvalidField, "目标超过 %d 字", MaxMainGoalRunes)
	}
	// 用同一 Markdown 解析器确认后续清单、验收记录或手写小节不会被未闭合的围栏吞掉。
	_, sections, openFence := scanSections(goal)
	if len(sections) != 0 || openFence || strings.ContainsRune(goal, '\x00') {
		return E(CodeInvalidField, "目标不能含二级标题、未闭合的代码围栏或空字符")
	}
	return nil
}

func ApplySetMain(t *Task, mainID string, now time.Time, actor Actor) (bool, error) {
	if actor != ActorHuman {
		return false, E(CodeForbiddenForMCP, "改绑主线仅限人类执行")
	}
	if !t.Status.Active() {
		return false, E(CodeInvalidTransition, "仅活跃任务支持改绑主线")
	}
	if mainID != "" && !ValidMainID(mainID) {
		return false, E(CodeInvalidField, "无效的 main_id")
	}
	if t.MainID == mainID {
		return false, nil
	}
	label := mainID
	if label == "" {
		label = "解除与 " + t.MainID + " 的绑定"
	}
	t.MainID = mainID
	t.touch(now)
	t.addLog(now, "[用户 改绑主线] %s", label)
	return true, nil
}
