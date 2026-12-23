// Command agentboard 是面向多 Agent 的任务看板：人在终端建卡、分派、验收，Agent 经本地 MCP 回写进度。
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/x/term"

	"agentboard/internal/board"
	"agentboard/internal/config"
	"agentboard/internal/model"
	"agentboard/internal/native"
	"agentboard/internal/version"
)

const usage = `agentboard <命令> [参数]

  new      建任务卡：--title --dir --check（2~5 条，可重复）
           [--main M-NNN]
  main     长期主线 new | ls | show | edit | finish | reopen
  ls       列出任务：--zone --status --owner --paused
  show     查看任务全文：<ID>
  brief    输出标准化任务书：<ID> [--copy 直接进剪贴板]
  open     打开产物：<ID> [序号] [--reveal 在访达定位]
  start    开工：<ID> [--platform <平台>]，把待开始的任务推进到进行中
  submit   提交待验收：<ID> "<完成了什么>" "<已跑的检查与未覆盖项>" [--artifact <路径>]
  accept   验收通过并归档（终端里需输入任务编号确认；菜单栏用 --dialog）：<ID> [--dialog]
           或 accept <ID> --next-title <标题> [--next-status todo|paused] [--next-owner 用户|Agent|外部] [--next-main M-NNN|none]
  reject   打回重做：<ID> "<原因>" 或 <ID> --dialog（弹窗填原因，菜单栏用）
  pause    暂停：<ID> "<原因>" "<恢复条件>"
  resume   恢复已暂停的任务：<ID>
  void     作废误建的任务：<ID> ["<原因>"]
  ui       四列终端看板
  bar      输出 SwiftBar 菜单栏插件文本：[--zone <分区>]
  mcp      启动 MCP 服务：--zone <分区> 或 --auto-zone
  enable   一键托管接入：自动探测 Claude Code / Codex / Antigravity / ZCode，
           写入 MCP 与感知 Hook（--dry-run 只看计划；--mcp-only 只接 MCP；--provider 过滤；--bin 指定 CLI）
  disable  精准撤回受管的 MCP 与 Hook：[--dry-run] [--provider ...]，手工配置与其他工具的 Hook 不受影响
  status   一屏体检客户端接入状态：[--provider ...] [--json]
  hook     Hook 感知入口（由 enable 写入的 Hook 配置自动调用，一般无需手动执行）
  version  显示版本

全局参数放在命令之前：--config <配置文件> --data-dir <数据目录>
子命令的参数可以写在任务编号等位置参数的前面或后面。
`

var commands = map[string]func(*cli, globalOpts, []string) error{
	"new":     cmdNew,
	"main":    cmdMain,
	"ls":      cmdLS,
	"show":    cmdShow,
	"brief":   cmdBrief,
	"open":    cmdOpen,
	"start":   cmdStart,
	"submit":  cmdSubmit,
	"accept":  cmdAccept,
	"bar":     cmdBar,
	"reject":  cmdReject,
	"pause":   cmdPause,
	"resume":  cmdResume,
	"void":    cmdVoid,
	"mcp":     cmdMCP,
	"ui":      cmdUI,
	"enable":  cmdEnable,
	"disable": cmdDisable,
	"status":  cmdStatus,
	"hook":    cmdHook,
}

// 系统能力经变量调用，测试换成只记录不执行的实现，免得单元测试真的弹出应用或改写剪贴板。
var (
	copyToClipboard = native.Copy
	openFile        = native.Open
	revealFile      = native.Reveal
)

// cli 是一次命令执行依赖的输入输出，测试时可替换。
type cli struct {
	out   io.Writer
	errW  io.Writer
	in    io.Reader
	isTTY func() bool
}

// globalOpts 是子命令之前的全局参数。
type globalOpts struct {
	config  string
	dataDir string
	version bool
}

func main() {
	c := &cli{out: os.Stdout, errW: os.Stderr, in: os.Stdin}
	os.Exit(run(os.Args[1:], c))
}

// run 解析并执行命令，返回进程退出码：0 成功，1 业务失败，2 用法错误。
func run(argv []string, c *cli) int {
	if c.isTTY == nil {
		if f, ok := c.in.(*os.File); ok {
			c.isTTY = func() bool { return term.IsTerminal(f.Fd()) }
		} else {
			c.isTTY = func() bool { return false }
		}
	}
	g, args, err := parseGlobal(argv)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(c.out, usage)
		return 0
	}
	if err != nil {
		fmt.Fprintln(c.errW, "agentboard:", err)
		fmt.Fprint(c.errW, usage)
		return 2
	}
	if g.version {
		fmt.Fprintf(c.out, "agentboard %s\n", version.Version)
		return 0
	}
	if len(args) == 0 {
		fmt.Fprint(c.errW, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version":
		fmt.Fprintf(c.out, "agentboard %s\n", version.Version)
		return 0
	case "help":
		fmt.Fprint(c.out, usage)
		return 0
	}
	fn, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(c.errW, "agentboard: 未知命令 %q\n\n%s", cmd, usage)
		return 2
	}
	if err := fn(c, g, rest); err != nil {
		var ue *usageError
		if errors.As(err, &ue) {
			fmt.Fprint(c.errW, ue.text)
			return 2
		}
		fmt.Fprintln(c.errW, "agentboard:", err)
		return 1
	}
	return 0
}

// parseGlobal 解析子命令之前的全局参数；遇到第一个非参数项即停，其余留给子命令。
func parseGlobal(argv []string) (globalOpts, []string, error) {
	fs := flag.NewFlagSet("agentboard", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var g globalOpts
	fs.StringVar(&g.config, "config", "", "配置文件路径")
	fs.StringVar(&g.dataDir, "data-dir", "", "数据目录")
	fs.BoolVar(&g.version, "version", false, "显示版本")
	fs.BoolVar(&g.version, "v", false, "显示版本")
	if err := fs.Parse(argv); err != nil {
		return g, nil, err
	}
	return g, fs.Args(), nil
}

// flagSet 建子命令的参数集；用法由各命令自己打印。
func (c *cli) flagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// parseArgs 解析子命令参数并返回位置参数。参数可以写在位置参数的前面或后面：
// 标准库遇到第一个位置参数就停止解析，而本工具给出的提示都是 agentboard brief T-001 --copy 这种顺序。
// "--" 之后的内容一律当作位置参数。
func (c *cli) parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(a) < 2 || !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name = name[:eq]
		}
		f := fs.Lookup(name)
		if f == nil {
			return nil, fmt.Errorf("未定义的参数 %s", a)
		}
		flags = append(flags, a)
		if !isBoolFlag(f.Value) && !strings.Contains(a, "=") {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("参数 %s 后面缺少值", a)
			}
			i++
			flags = append(flags, args[i])
		}
	}
	return positional, fs.Parse(flags)
}

// isBoolFlag 报告一个参数后面是否不跟值。
func isBoolFlag(v flag.Value) bool {
	b, ok := v.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// openBoard 按全局参数加载配置并打开数据目录。
func (c *cli) openBoard(g globalOpts) (*board.Board, error) {
	path := g.config
	if path == "" {
		var err error
		if path, err = config.DefaultPath(); err != nil {
			return nil, err
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	if g.dataDir != "" {
		dir, err := resolveDataDir(g.dataDir)
		if err != nil {
			return nil, err
		}
		cfg.DataDir = dir
	}
	return board.Open(cfg)
}

func resolveDataDir(raw string) (string, error) {
	dir, err := model.AbsPath(raw)
	if err != nil {
		return "", err
	}
	if resolved, err := model.ResolvePath(dir); err == nil {
		dir = resolved
	}
	return dir, nil
}

// printTask 输出任务全文，供 show 与验收确认前核对。
func printTask(w io.Writer, e board.Entry) {
	t := &e.Task
	done, total := t.Progress()
	fmt.Fprintf(w, "%s  %s\n", t.ID, t.Title)
	fmt.Fprintf(w, "状态：%s · 责任方：%s", t.Status, t.Owner)
	if t.Platform != "" {
		fmt.Fprintf(w, " · 平台：%s", t.Platform)
	}
	fmt.Fprintf(w, " · 进度：%d/%d\n", done, total)
	fmt.Fprintf(w, "项目目录：%s（分区 %s）\n", t.ProjectDir, t.Zone)
	if t.MainID != "" {
		fmt.Fprintf(w, "所属主线：%s", t.MainID)
		if e.MainTitle != "" {
			fmt.Fprintf(w, " · %s", e.MainTitle)
		}
		fmt.Fprintln(w)
	}
	if t.FromTaskID != "" {
		fmt.Fprintln(w, "接力来源："+t.FromTaskID)
	}
	if t.Next != "" {
		fmt.Fprintf(w, "下一步：%s\n", t.Next)
	}
	if t.Status == model.StatusPaused {
		fmt.Fprintf(w, "暂停原因：%s\n恢复条件：%s\n", t.PausedReason, t.ResumeWhen)
	}
	if t.Voided {
		fmt.Fprint(w, "此任务已作废\n")
	}
	fmt.Fprint(w, "\n目标与范围\n")
	if t.Goal == "" {
		fmt.Fprint(w, "（未填写）\n")
	} else {
		fmt.Fprintln(w, t.Goal)
	}
	fmt.Fprint(w, "\n验收清单\n")
	for i, it := range t.Checklist {
		mark := " "
		if it.Checked {
			mark = "x"
		}
		fmt.Fprintf(w, "%d. [%s] %s\n", i+1, mark, it.Text)
	}
	fmt.Fprint(w, "\n产物\n")
	if len(t.Artifacts) == 0 {
		fmt.Fprint(w, "（无）\n")
	}
	for i, a := range t.Artifacts {
		fmt.Fprintf(w, "%d. %s\n", i+1, a)
	}
	if len(t.ReviewLog) > 0 {
		fmt.Fprint(w, "\n验收与打回记录\n")
		for _, ln := range t.ReviewLog {
			fmt.Fprintln(w, ln)
		}
	}
}

func archivePath(b *board.Board, dir, id string) string {
	return filepath.Join(b.DataDir(), dir, id+".md")
}
