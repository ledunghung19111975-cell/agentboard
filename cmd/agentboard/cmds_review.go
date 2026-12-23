package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"agentboard/internal/board"
	"agentboard/internal/model"
	"agentboard/internal/store"
)

// usageError 表示命令参数不对；run 据此打印用法并返回退出码 2。
type usageError struct{ text string }

func (e *usageError) Error() string { return e.text }

const startUsage = `用法：agentboard start <ID> [--platform <平台>] [--next "<下一步>"]

把「待开始」的任务推进到进行中。--platform 表示已派给该平台的 Agent，责任方转为 Agent；
省略表示自己或外部在做，责任方不变。
`

const submitUsage = `用法：agentboard submit <ID> "<完成了什么>" "<已跑的检查与未覆盖项>" [--artifact <路径>] [--platform <平台>]

把「进行中」的任务提交待验收，之后用 agentboard ui 或 agentboard accept 验收。
--artifact 可重复，写相对项目目录或绝对路径。
`

func cmdStart(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("start")
	platform := fs.String("platform", "", "已派给哪个平台的 Agent")
	next := fs.String("next", "", "下一步")
	pos, err := c.parseArgs(fs, args)
	if err != nil || len(pos) != 1 {
		return &usageError{startUsage}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	t, sha, err := b.Get(pos[0])
	if err != nil {
		return err
	}
	started, err := b.Start(t.ID, sha, board.ProgressInput{Platform: *platform, NextStep: *next})
	if err != nil {
		return err
	}
	if *platform != "" {
		fmt.Fprintf(c.out, "已开工 %s，已派给 %s。\n把任务书同步给 Agent：agentboard brief %s --copy\n", started.ID, started.Platform, started.ID)
		return nil
	}
	fmt.Fprintf(c.out, "已开工 %s，任务进入进行中。\n做完后提交验收：agentboard submit %s \"<完成了什么>\" \"<已跑的检查与未覆盖项>\"\n", t.ID, t.ID)
	return nil
}

func cmdSubmit(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("submit")
	platform := fs.String("platform", "", "执行平台名，省略时沿用开工时登记的")
	var artifacts repeatFlag
	fs.Var(&artifacts, "artifact", "待验收的产物路径，可重复")
	pos, err := c.parseArgs(fs, args)
	if err != nil || len(pos) != 3 {
		return &usageError{submitUsage}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	t, sha, err := b.Get(pos[0])
	if err != nil {
		return err
	}
	in := model.SubmitInput{Platform: *platform, Summary: pos[1], Verification: pos[2], Artifacts: artifacts}
	if err := b.Submit(t.ID, sha, in); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "已提交待验收 %s。验收：agentboard ui，或 agentboard accept %s\n", t.ID, t.ID)
	return nil
}

func cmdAccept(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("accept")
	dialog := fs.Bool("dialog", false, "用系统弹窗确认（供菜单栏调用）")
	title := fs.String("next-title", "", "下一步标题")
	status := fs.String("next-status", "todo", "todo 或 paused")
	owner := fs.String("next-owner", string(model.OwnerUser), "下一步责任方")
	mainID := fs.String("next-main", "", "主线编号或 none")
	args, err := c.parseArgs(fs, args)
	used := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { used[f.Name] = true })
	hasNext := used["next-title"] || used["next-status"] || used["next-owner"] || used["next-main"]
	if err != nil || len(args) != 1 || hasNext && (used["dialog"] || strings.TrimSpace(*title) == "") {
		return &usageError{"用法：agentboard accept <ID> [--dialog | --next-title <标题> [--next-status todo|paused] [--next-owner 用户|Agent|外部] [--next-main M-NNN|none]]\n"}
	}
	var follow *board.FollowUpInput
	if hasNext {
		follow = &board.FollowUpInput{Title: strings.Join(strings.Fields(*title), " "), Owner: model.Owner(*owner)}
		switch *status {
		case "todo":
			follow.InitialStatus = model.StatusTodo
		case "paused":
			follow.InitialStatus = model.StatusPaused
		default:
			return &usageError{"--next-status 只接受 todo 或 paused\n"}
		}
		if used["next-main"] {
			if *mainID == "none" {
				*mainID = ""
			} else {
				id, e := model.CanonicalMainID(*mainID)
				if e != nil {
					return &usageError{"--next-main 只接受主线编号或 none\n"}
				}
				*mainID = id
			}
			follow.MainID = mainID
		}
		if err := model.ValidateFollowUp(model.FollowUpTaskInput{Title: follow.Title, Owner: follow.Owner, InitialStatus: follow.InitialStatus}); err != nil {
			return &usageError{err.Error() + "\n"}
		}
	}
	// 这是工作流闸门而非沙箱：终端模式拒绝管道与重定向，防止脚本批量误批；--dialog 是菜单栏入口，用系统弹窗替代输入编号。
	if !*dialog && !c.isTTY() {
		return errors.New("accept 只能在交互式终端执行：标准输入是管道或重定向，已拒绝")
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	entry, _, err := b.GetEntry(args[0], false)
	t, sha := &entry.Task, entry.SHA256
	if err != nil {
		return err
	}
	if t.Status != model.StatusReview {
		return model.E(model.CodeInvalidTransition, "任务 %s 的状态是「%s」，只有「待验收」的任务可以验收通过", t.ID, t.Status)
	}
	if *dialog {
		ok, err := confirmAcceptDialog(t.ID, t.Title)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(c.out, "已取消，任务未改动。")
			return nil
		}
	} else {
		printTask(c.out, entry)
		if follow != nil {
			label := "继承原主线（不可用时转独立卡）"
			if follow.MainID != nil {
				label = *follow.MainID
				if label == "" {
					label = "独立卡"
				}
			}
			fmt.Fprintf(c.out, "\n下一步将创建「%s」 · %s · %s · %s\n", follow.Title, follow.InitialStatus, follow.Owner, label)
		}
		fmt.Fprintf(c.out, "\n输入任务编号 %s 确认验收通过（输入其他内容取消）：", t.ID)
		line, err := readLine(c.in)
		if err != nil {
			return err
		}
		if strings.TrimSpace(line) != t.ID {
			fmt.Fprintln(c.out, "\n已取消，任务未改动。")
			return nil
		}
	}
	outcome, err := b.AcceptWithFollowUp(t.ID, sha, follow)
	if err != nil {
		return err
	}
	if *dialog {
		fmt.Fprintf(c.out, "已验收通过，归档到 %s\n", archivePath(b, store.DirArchiveDone, t.ID))
	} else {
		fmt.Fprintf(c.out, "\n已验收通过，归档到 %s\n", archivePath(b, store.DirArchiveDone, t.ID))
	}
	if outcome.Spawned != nil {
		fmt.Fprintf(c.out, "已派生下一步 %s（%s）\n", outcome.Spawned.Task.ID, outcome.Spawned.Task.Status)
	}
	if outcome.InheritedMainDropped {
		fmt.Fprintln(c.out, "原主线已完结或缺失，下一步为独立卡。")
	}
	return nil
}

// readLine 读一行输入；没有换行的结尾片段也算一行。
func readLine(f io.Reader) (string, error) {
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		if errors.Is(err, io.EOF) {
			return "", errors.New("没有读到确认输入，已取消")
		}
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func cmdReject(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("reject")
	dialog := fs.Bool("dialog", false, "用系统弹窗填写打回原因（供菜单栏调用）")
	pos, err := c.parseArgs(fs, args)
	if err != nil || (*dialog && len(pos) != 1) || (!*dialog && len(pos) != 2) {
		return &usageError{"用法：agentboard reject <ID> \"<打回原因>\"\n       agentboard reject <ID> --dialog\n"}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	t, sha, err := b.Get(pos[0])
	if err != nil {
		return err
	}
	if t.Status != model.StatusReview {
		return model.E(model.CodeInvalidTransition, "任务 %s 的状态是「%s」，只有「待验收」的任务可以打回", t.ID, t.Status)
	}
	reason := ""
	if *dialog {
		r, ok, err := promptRejectDialog(t.ID, t.Title)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(c.out, "已取消，任务未改动。")
			return nil
		}
		reason = r
	} else {
		reason = pos[1]
	}
	if err := b.Reject(t.ID, sha, reason); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "已打回 %s，任务回到进行中并交给 Agent。\n把新任务书同步给 Agent：agentboard brief %s --copy\n", t.ID, t.ID)
	return nil
}

func cmdPause(c *cli, g globalOpts, args []string) error {
	args, err := c.parseArgs(c.flagSet("pause"), args)
	if err != nil || len(args) != 3 {
		return &usageError{"用法：agentboard pause <ID> \"<暂停原因>\" \"<恢复条件>\"\n"}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	t, sha, err := b.Get(args[0])
	if err != nil {
		return err
	}
	if err := b.Pause(t.ID, sha, args[1], args[2]); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "已暂停 %s，归档到 %s\n恢复时：agentboard resume %s\n", t.ID, archivePath(b, store.DirArchivePaused, t.ID), t.ID)
	return nil
}

func cmdResume(c *cli, g globalOpts, args []string) error {
	args, err := c.parseArgs(c.flagSet("resume"), args)
	if err != nil || len(args) != 1 {
		return &usageError{"用法：agentboard resume <ID>\n"}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	t, sha, err := b.Get(args[0])
	if err != nil {
		return err
	}
	if err := b.Resume(t.ID, sha); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "已恢复 %s，任务回到进行中。\n把任务书同步给 Agent：agentboard brief %s --copy\n", t.ID, t.ID)
	return nil
}

func cmdVoid(c *cli, g globalOpts, args []string) error {
	args, err := c.parseArgs(c.flagSet("void"), args)
	if err != nil || len(args) < 1 || len(args) > 2 {
		return &usageError{"用法：agentboard void <ID> [\"<作废原因>\"]\n"}
	}
	reason := ""
	if len(args) == 2 {
		reason = args[1]
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	t, sha, err := b.Get(args[0])
	if err != nil {
		return err
	}
	if err := b.Void(t.ID, sha, reason); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "已作废 %s，归档到 %s（编号不回收）\n", t.ID, archivePath(b, store.DirArchiveDone, t.ID))
	return nil
}
