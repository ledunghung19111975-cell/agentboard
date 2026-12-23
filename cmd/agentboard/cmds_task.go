package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"

	"agentboard/internal/board"
	"agentboard/internal/model"
)

const newUsage = `用法：agentboard new --title "<标题>" --dir <项目目录> --check "<条款>" --check "<条款>"
      [--zone <分区>] [--main M-NNN] [--goal "<目标与范围>"] [--owner 用户|Agent|外部] [--next "<下一步>"] [--platform <平台名>]

--check 须写 2~5 条；--dir 省略时取当前目录；--zone 省略时按项目目录自动判定。
`

const lsUsage = `用法：agentboard ls [--zone <分区>] [--status 待开始|进行中|待验收|已暂停] [--owner 用户|Agent|外部] [--paused]
`

const openUsage = `用法：agentboard open <ID> [序号] [--reveal]

序号从 1 起，对应 show 列出的产物；--reveal 在访达里定位而不是打开。
`

// repeatFlag 收集可重复的参数，比如多个 --check。
type repeatFlag []string

func (f *repeatFlag) String() string { return strings.Join(*f, " | ") }

func (f *repeatFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

func cmdNew(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("new")
	var checks repeatFlag
	mainID := fs.String("main", "", "挂载推进中的长期主线")
	title := fs.String("title", "", "任务标题")
	dir := fs.String("dir", ".", "项目目录")
	zone := fs.String("zone", "", "分区名")
	goal := fs.String("goal", "", "目标与范围")
	owner := fs.String("owner", string(model.OwnerDefault), "责任方")
	platform := fs.String("platform", "", "平台名")
	next := fs.String("next", "", "下一步")
	fs.Var(&checks, "check", "验收条款，可重复")
	pos, err := c.parseArgs(fs, args)
	if err != nil || len(pos) > 0 {
		return &usageError{newUsage}
	}
	// 标题必填，先于打开数据目录和判定分区报错。
	if strings.TrimSpace(*title) == "" {
		return &usageError{"new 必须提供 --title。\n\n" + newUsage}
	}
	projectDir := *dir
	if projectDir == "." {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		projectDir = wd
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	t, err := b.Create(model.CreateInput{MainID: *mainID,
		Title:      *title,
		ProjectDir: projectDir,
		Zone:       *zone,
		Goal:       *goal,
		Owner:      model.Owner(*owner),
		Platform:   *platform,
		Next:       *next,
		Checklist:  checks,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "已建卡 %s  %s\n", t.ID, t.Title)
	fmt.Fprintf(c.out, "状态：%s · 责任方：%s · 验收清单 %d 条 · 分区 %s\n",
		t.Status, t.Owner, len(t.Checklist), t.Zone)
	fmt.Fprintf(c.out, "下一步：agentboard brief %s --copy  复制任务书，贴给任意平台的 Agent\n", t.ID)
	return nil
}

func cmdLS(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("ls")
	zone := fs.String("zone", "", "只看某个分区")
	status := fs.String("status", "", "只看某个状态")
	owner := fs.String("owner", "", "只看某个责任方")
	paused := fs.Bool("paused", false, "包含已暂停的任务")
	pos, err := c.parseArgs(fs, args)
	if err != nil || len(pos) > 0 {
		return &usageError{lsUsage}
	}
	f := board.Filter{Zone: *zone, IncludePaused: *paused}
	if *status != "" {
		f.Status = model.Status(*status)
	}
	if *owner != "" {
		f.Owner = model.Owner(*owner)
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	tasks, warnings, err := b.List(f)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		fmt.Fprintln(c.errW, "警告："+w)
	}
	if len(tasks) == 0 {
		fmt.Fprintln(c.out, "（没有符合条件的任务）")
		return nil
	}
	t := table.New().Headers("编号", "状态", "责任方", "平台", "进度", "标题")
	for _, task := range tasks {
		done, total := task.Progress()
		t.Row(task.ID, string(task.Status), string(task.Owner), task.Platform,
			fmt.Sprintf("%d/%d", done, total), task.Title)
	}
	// 单元格左右各留一格，列宽按显示宽度计算，中文列才对得齐。
	cell := lipgloss.NewStyle().Padding(0, 1)
	t.Border(lipgloss.Border{}).BorderTop(false).BorderBottom(false)
	t.StyleFunc(func(row, _ int) lipgloss.Style {
		if row == table.HeaderRow {
			return cell.Bold(true)
		}
		return cell
	})
	fmt.Fprintln(c.out, t.Render())
	return nil
}

func cmdShow(c *cli, g globalOpts, args []string) error {
	args, err := c.parseArgs(c.flagSet("show"), args)
	if err != nil || len(args) != 1 {
		return &usageError{"用法：agentboard show <ID>\n"}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	e, _, err := b.GetEntry(args[0], false)
	if err != nil {
		return err
	}
	printTask(c.out, e)
	return nil
}

func cmdBrief(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("brief")
	copy := fs.Bool("copy", false, "直接复制到剪贴板")
	pos, err := c.parseArgs(fs, args)
	if err != nil || len(pos) != 1 {
		return &usageError{"用法：agentboard brief <ID> [--copy]\n"}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	e, _, err := b.GetEntry(pos[0], false)
	if err != nil {
		return err
	}
	t := &e.Task
	if !*copy {
		fmt.Fprint(c.out, t.BriefWithContext(e.MainTitle))
		return nil
	}
	if err := copyToClipboard(t.BriefWithContext(e.MainTitle)); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "已把 %s 的任务书复制到剪贴板\n", t.ID)
	return nil
}

func cmdOpen(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("open")
	reveal := fs.Bool("reveal", false, "在访达里定位")
	pos, err := c.parseArgs(fs, args)
	if err != nil || len(pos) < 1 || len(pos) > 2 {
		return &usageError{openUsage}
	}
	index := 1
	if len(pos) == 2 {
		n, err := strconv.Atoi(pos[1])
		if err != nil || n < 1 {
			return &usageError{openUsage}
		}
		index = n
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	// 打开与定位统一走 ResolveArtifact：索引、分区、软链都在锁外一次校验完。
	path, err := b.ResolveArtifact(pos[0], index)
	if err != nil {
		return err
	}
	if *reveal {
		return revealFile(path)
	}
	return openFile(path)
}
