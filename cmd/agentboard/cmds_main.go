package main

import (
	"flag"
	"fmt"
	"strings"

	"agentboard/internal/board"
	"agentboard/internal/model"
)

const mainUsage = `用法：agentboard main new --title <标题> [--dir <项目目录>] [--goal <目标>] [--zone <分区>]
      agentboard main ls [--zone <分区>] [--all]
      agentboard main show|finish|reopen <M-NNN>
      agentboard main edit <M-NNN> [--title <标题>] [--goal <目标>]
`

func cmdMain(c *cli, g globalOpts, args []string) error {
	if len(args) == 0 {
		return &usageError{mainUsage}
	}
	op := args[0]
	fs := c.flagSet("main " + op)
	var title, goal, zone, dir string
	var all bool
	want := 1
	switch op {
	case "new", "edit":
		fs.StringVar(&title, "title", "", "主线标题")
		fs.StringVar(&goal, "goal", "", "目标与说明")
		if op == "new" {
			want = 0
			fs.StringVar(&dir, "dir", ".", "默认项目目录")
			fs.StringVar(&zone, "zone", "", "分区")
		}
	case "ls":
		want = 0
		fs.StringVar(&zone, "zone", "", "分区")
		fs.BoolVar(&all, "all", false, "包含已完结主线")
	case "show", "finish", "reopen":
	default:
		return &usageError{mainUsage}
	}
	pos, err := c.parseArgs(fs, args[1:])
	if err != nil || len(pos) != want || op == "new" && strings.TrimSpace(title) == "" || op == "edit" && fs.NFlag() == 0 {
		return &usageError{mainUsage}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	var entry board.MainEntry
	switch op {
	case "new":
		entry, err = b.CreateMainEntry(model.CreateMainInput{Title: title, Goal: goal, ProjectDir: dir, Zone: zone})
	case "ls":
		_, lines, w, err := b.SnapshotEntries(false)
		if err != nil {
			return err
		}
		for _, msg := range w {
			fmt.Fprintln(c.errW, "警告："+msg)
		}
		for _, m := range lines {
			if (zone == "" || m.Main.Zone == zone) && (all || m.Main.Status == model.MainStatusActive) {
				fmt.Fprintf(c.out, "%s  %s  %s  %s  已完成 %d · 待验 %d · 进行中 %d · 待开始 %d · 暂停 %d\n", m.Main.ID, m.Main.Zone, m.Main.Status, m.Main.Title, m.DoneCount, m.ReviewCount, m.DoingCount, m.TodoCount, m.PausedCount)
			}
		}
		return nil
	default:
		timeline, e := b.GetMainTimeline(pos[0])
		if e != nil {
			return e
		}
		entry = timeline.Main.MainEntry
		id, sha := entry.Main.ID, entry.SHA256
		switch op {
		case "show":
			fmt.Fprintf(c.out, "%s  %s · %s · %s\n项目目录：%s\n目标：%s\n", id, entry.Main.Title, entry.Main.Status, entry.Main.Zone, entry.Main.ProjectDir, entry.Main.Goal)
			for _, task := range append(timeline.HistoryTasks, timeline.ActiveTasks...) {
				t := task.Task
				label := string(t.Status)
				if t.Voided {
					label = "已作废"
				}
				fmt.Fprintf(c.out, "%s  %s  %s  %s\n", t.ID, t.Updated, label, t.Title)
			}
			for _, msg := range timeline.Warnings {
				fmt.Fprintln(c.errW, "警告："+msg)
			}
			return nil
		case "edit":
			in := model.EditMainInput{Title: entry.Main.Title}
			fs.Visit(func(f *flag.Flag) {
				if f.Name == "title" {
					in.Title = title
				} else {
					in.Goal = &goal
				}
			})
			entry, err = b.EditMainEntry(id, sha, in)
		case "finish":
			entry, err = b.FinishMainEntry(id, sha)
		case "reopen":
			entry, err = b.ReopenMainEntry(id, sha)
		}
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "%s  %s  %s\n", entry.Main.ID, entry.Main.Status, entry.Main.Title)
	return nil
}
