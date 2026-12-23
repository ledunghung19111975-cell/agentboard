package model

import (
	"fmt"
	"regexp"
	"strings"
)

// execGuide 是贴在每份任务书末尾的执行约定。Agent 遵守它是 MCP 回写闭环成立的前提。
const execGuide = `
执行约定（通过 agentboard MCP 回写，不要自行结项）
1. 先调用 task_list 确认上面的任务编号和状态。返工、修正或补充请沿用原 task_id，禁止用 force_new 另建卡。
2. 对「待开始」或「进行中」的任务，用 task_upsert 传入 task_id、cwd 和 platform 登记开工或上报进度。用 check_items（序号或条款原文）勾选清单，add_artifacts 登记产物，next_step 写下一步。
3. 完成后调用 task_submit_review 提交 summary、artifacts、verification（已跑的检查与未覆盖项），交由人工验收。
4. 任务进入「待验收」后，不得用 task_upsert 改回进行中。用户在对话中要求修改时，改完直接对原 task_id 调用 task_submit_review 补交最新摘要、产物与验证，或请用户先打回原卡。被打回后按打回原因继续。
`

var rejectLogRe = regexp.MustCompile(`^- \d{4}-\d{2}-\d{2} \d{2}:\d{2} \[[^\]]+ 打回\] 原因：`)

// latestRejectReason 返回最新一条打回记录里的完整原因；最新一条不是打回记录时返回空。
func latestRejectReason(t *Task) string {
	if len(t.ReviewLog) == 0 {
		return ""
	}
	line := t.ReviewLog[len(t.ReviewLog)-1]
	loc := rejectLogRe.FindStringIndex(line)
	if loc == nil {
		return ""
	}
	return line[loc[1]:]
}

// Brief 返回标准化任务书：贴给任意平台的 Agent，Agent 按末尾约定经 MCP 回写进度。
func (t *Task) Brief() string { return t.BriefWithContext("") }

func (t *Task) BriefWithContext(mainTitle string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【任务书】%s %s\n", t.ID, t.Title)
	fmt.Fprintf(&b, "项目目录：%s\n分区：%s\n", t.ProjectDir, t.Zone)
	if t.MainID != "" {
		fmt.Fprintf(&b, "所属主线：%s", t.MainID)
		if mainTitle != "" {
			fmt.Fprintf(&b, " · %s", mainTitle)
		}
		b.WriteByte('\n')
	}
	if t.FromTaskID != "" && !strings.Contains(t.Next, t.FromTaskID) {
		fmt.Fprintf(&b, "接力来源：承接自 %s 验收通过\n", t.FromTaskID)
	}
	if t.Next != "" {
		fmt.Fprintf(&b, "下一步：%s\n", t.Next)
		// 打回原因上限 500 字，但「下一步」只容得下 300 字；被截断时把完整原因补在任务书里。
		if full := latestRejectReason(t); full != "" && truncate("返工："+full, MaxNextRunes) != "返工："+full {
			fmt.Fprintf(&b, "完整打回原因：%s\n", full)
		}
	}

	b.WriteString("\n目标与范围\n")
	if t.Goal == "" {
		b.WriteString("（未填写）\n")
	} else {
		b.WriteString(t.Goal + "\n")
	}

	b.WriteString("\n验收清单\n")
	for i, it := range t.Checklist {
		mark := " "
		if it.Checked {
			mark = "x"
		}
		fmt.Fprintf(&b, "%d. [%s] %s\n", i+1, mark, it.Text)
	}
	b.WriteString(execGuide)
	return b.String()
}
