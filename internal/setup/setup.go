package setup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 平台标识。
const (
	ProviderClaude = "claude"
	ProviderCodex  = "codex"
	ProviderAgy    = "agy"
	ProviderZcode  = "zcode"
)

// managedMarker 是写入各平台 Hook 命令里的显式受管标记，disable 靠它精准撤回。
const managedMarker = "--managed-by agentboard"

// maxBinScanBytes 是二进制 app-api 字样扫描的上限；超过则拒绝（无法核验即不放行）。
const maxBinScanBytes = 256 << 20

// Options 是一次 enable / disable / status 的入参。Home 及各目录覆盖由 CLI 从环境变量与 --home 组装，
// 测试直接注入临时目录，绝不触碰真实配置。
type Options struct {
	Home      string // 用户主目录
	ClaudeDir string // $CLAUDE_CONFIG_DIR 覆盖；空 = Home/.claude
	CodexDir  string // $CODEX_HOME 覆盖；空 = Home/.codex
	Bin       string // --bin 显式指定的公共 CLI 路径
	DryRun    bool
	MCPOnly   bool
	Providers []string // 空 = 自动探测全部 4 个平台
	Out       io.Writer
	// ConfigPath 与 DataDir 供 status 报告配置与数据状态；空时按默认路径探测。
	ConfigPath string
	DataDir    string
}

// paths 是一个平台的探测结果与配置落点。
type paths struct {
	provider          string
	installed         bool
	mcpTargets        []string // JSON MCP 候选文件（按优先级）；codex 为 TOML 单文件
	toml              bool     // MCP 配置是 Codex TOML
	zcodeStyle        bool     // MCP 条目带 type/enabled 字段
	hookFile          string   // 空 = 平台暂不支持 Hook
	hookEvents        []string
	dedicatedHookFile bool // 专用 Hook 文件：撤空后可整文件删除
}

// resolvePaths 组装平台路径并探测安装状态。未安装的平台不建任何目录。
func resolvePaths(o *Options) []paths {
	claudeDir := o.ClaudeDir
	if claudeDir == "" {
		claudeDir = filepath.Join(o.Home, ".claude")
	}
	codexDir := o.CodexDir
	if codexDir == "" {
		codexDir = filepath.Join(o.Home, ".codex")
	}
	geminiDir := filepath.Join(o.Home, ".gemini")
	zcodeDir := filepath.Join(o.Home, ".zcode")

	// Claude Code 的 MCP 配置默认在主目录 ~/.claude.json；显式设了 CLAUDE_CONFIG_DIR 时严格隔离到该目录，不越界碰 ~/.claude.json。
	claudeMCP := []string{filepath.Join(o.Home, ".claude.json"), filepath.Join(claudeDir, ".claude.json")}
	if o.ClaudeDir != "" {
		claudeMCP = []string{filepath.Join(claudeDir, ".claude.json")}
	}
	all := []paths{
		{
			provider:   ProviderClaude,
			mcpTargets: claudeMCP,
			hookFile:   filepath.Join(claudeDir, "settings.json"),
			hookEvents: []string{"SessionStart", "UserPromptSubmit"},
		},
		{
			provider:          ProviderCodex,
			mcpTargets:        []string{filepath.Join(codexDir, "config.toml")},
			toml:              true,
			hookFile:          filepath.Join(codexDir, "hooks.json"),
			hookEvents:        []string{"SessionStart", "UserPromptSubmit"},
			dedicatedHookFile: true,
		},
		{
			provider:          ProviderAgy,
			mcpTargets:        []string{filepath.Join(geminiDir, "config", "mcp_config.json"), filepath.Join(geminiDir, "antigravity", "mcp_config.json")},
			hookFile:          filepath.Join(geminiDir, "config", "hooks.json"),
			hookEvents:        []string{"SessionStart", "PreInvocation"},
			dedicatedHookFile: true,
		},
		{
			provider:   ProviderZcode,
			mcpTargets: []string{filepath.Join(zcodeDir, "cli", "config.json")},
			zcodeStyle: true,
			hookFile:   filepath.Join(zcodeDir, "cli", "config.json"),
			hookEvents: []string{"SessionStart", "UserPromptSubmit"},
		},
	}
	for i := range all {
		all[i].installed = detectInstalled(all[i], claudeDir, codexDir, geminiDir, zcodeDir)
	}
	return all
}

// detectInstalled 报告平台是否已安装：配置目录或任一 MCP 配置文件已存在。
// 绝不替未安装的软件创建目录。
func detectInstalled(p paths, claudeDir, codexDir, geminiDir, zcodeDir string) bool {
	switch p.provider {
	case ProviderClaude:
		if dirExists(claudeDir) {
			return true
		}
	case ProviderCodex:
		if dirExists(codexDir) {
			return true
		}
	case ProviderAgy:
		if dirExists(geminiDir) {
			return true
		}
	case ProviderZcode:
		if dirExists(zcodeDir) {
			return true
		}
	}
	for _, t := range p.mcpTargets {
		if fileExists(t) {
			return true
		}
	}
	return false
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func fileExists(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

// selectProviders 按 --provider 过滤并保序去重；未指定时全选。
func selectProviders(o *Options) ([]string, error) {
	if len(o.Providers) == 0 {
		return []string{ProviderClaude, ProviderCodex, ProviderAgy, ProviderZcode}, nil
	}
	valid := map[string]bool{ProviderClaude: true, ProviderCodex: true, ProviderAgy: true, ProviderZcode: true}
	seen := map[string]bool{}
	var out []string
	for _, raw := range o.Providers {
		p := strings.TrimSpace(raw)
		if !valid[p] {
			return nil, fmt.Errorf("未知平台 %q（只支持 claude、codex、agy、zcode）", raw)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out, nil
}

// mcpTargetFile 选出本次要编辑的 MCP 配置文件：优先已存在的候选；都不存在时用首选（其父目录必须已存在，否则视为未安装场景）。
func mcpTargetFile(p paths) (string, bool) {
	for _, t := range p.mcpTargets {
		if fileExists(t) {
			return t, true
		}
	}
	return p.mcpTargets[0], false
}

// Enable 托管接入：写入 MCP（以及 Hook，除非 MCPOnly）。DryRun 时只打印计划不写磁盘。
func Enable(o *Options) error {
	names, err := selectProviders(o)
	if err != nil {
		return err
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	all := resolvePaths(o)
	bin, err := resolveBin(o)
	if err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "写入的 CLI：%s（已核验为公共 CLI）\n", displayPath(o.Home, bin))

	anyErr := false
	codexHookWritten := false
	zcodeHooksDisabled := ""
	for _, p := range all {
		if !contains(names, p.provider) {
			continue
		}
		if !p.installed {
			fmt.Fprintf(o.Out, "%s: 未安装（未检测到配置目录），已跳过\n", p.provider)
			continue
		}
		if o.DryRun {
			printEnablePlan(o, p)
			continue
		}
		mcpNote, err := enableMCP(o, p, bin)
		if err != nil {
			anyErr = true
			fmt.Fprintf(o.Out, "%s: MCP 接入失败：%v\n", p.provider, err)
			continue
		}
		if p.hookFile == "" || o.MCPOnly {
			hookNote := "Hook 暂不支持，已跳过"
			if o.MCPOnly && p.hookFile != "" {
				hookNote = "按 --mcp-only 跳过 Hook"
			}
			fmt.Fprintf(o.Out, "%s: %s；%s\n", p.provider, mcpNote, hookNote)
			continue
		}
		registered, err := enableHooks(p.hookFile, bin, hookProviderFlag(p.provider), p.hookEvents)
		if err != nil {
			anyErr = true
			fmt.Fprintf(o.Out, "%s: %s；Hook 接入失败：%v\n", p.provider, mcpNote, err)
			continue
		}
		if p.provider == ProviderCodex && len(registered) > 0 {
			codexHookWritten = true
		}
		if p.provider == ProviderZcode && len(registered) > 0 && isZcodeHooksDisabled(p.hookFile) {
			zcodeHooksDisabled = displayPath(o.Home, p.hookFile)
		}
		fmt.Fprintf(o.Out, "%s: %s；Hook 已托管 %s（%s）\n",
			p.provider, mcpNote, displayPath(o.Home, p.hookFile), strings.Join(registered, "、"))
	}
	if codexHookWritten {
		fmt.Fprintln(o.Out, "提示：Codex 首次启用新 Hook 时，请在 Codex 会话中运行 /hooks 信任 agentboard hook。")
	}
	if zcodeHooksDisabled != "" {
		fmt.Fprintf(o.Out, "提示：检测到 %s 中 hooks.enabled 为 false，已保留原值；如需 ZCode Hook 生效请改为 true 或在 ZCode 设置 → Hooks 中开启。\n", zcodeHooksDisabled)
	}
	if anyErr {
		return errors.New("部分平台接入失败，见上方逐条说明")
	}
	return nil
}

func printEnablePlan(o *Options, p paths) {
	target, _ := mcpTargetFile(p)
	kind := "JSON"
	if p.toml {
		kind = "TOML 受管注释块"
	}
	fmt.Fprintf(o.Out, "%s: 已安装；MCP → %s（%s）", p.provider, displayPath(o.Home, target), kind)
	if p.hookFile == "" {
		fmt.Fprintf(o.Out, "；Hook 暂不支持\n")
		return
	}
	if o.MCPOnly {
		fmt.Fprintf(o.Out, "；按 --mcp-only 跳过 Hook\n")
		return
	}
	fmt.Fprintf(o.Out, "；Hook → %s（%s）\n", displayPath(o.Home, p.hookFile), strings.Join(p.hookEvents, "、"))
}

// Disable 精准撤回受管的 MCP 与 Hook 配置，绝不碰用户手工配置，绝不删通用设置文件。
func Disable(o *Options) error {
	names, err := selectProviders(o)
	if err != nil {
		return err
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	all := resolvePaths(o)
	anyErr := false
	for _, p := range all {
		if !contains(names, p.provider) {
			continue
		}
		if !p.installed {
			fmt.Fprintf(o.Out, "%s: 未安装，已跳过\n", p.provider)
			continue
		}
		if o.DryRun {
			target, _ := mcpTargetFile(p)
			fmt.Fprintf(o.Out, "%s: 将撤回 MCP（%s）", p.provider, displayPath(o.Home, target))
			if p.hookFile != "" {
				fmt.Fprintf(o.Out, " 与 Hook（%s）", displayPath(o.Home, p.hookFile))
			}
			fmt.Fprintln(o.Out)
			continue
		}
		mcpNote, err := disableMCP(o, p)
		if err != nil {
			anyErr = true
			fmt.Fprintf(o.Out, "%s: MCP 撤回失败：%v\n", p.provider, err)
			continue
		}
		if p.hookFile == "" {
			fmt.Fprintf(o.Out, "%s: %s；Hook 暂不支持\n", p.provider, mcpNote)
			continue
		}
		removed, err := disableHooks(p.hookFile, hookProviderFlag(p.provider), p.hookEvents, p.dedicatedHookFile)
		if err != nil {
			anyErr = true
			fmt.Fprintf(o.Out, "%s: %s；Hook 撤回失败：%v\n", p.provider, mcpNote, err)
			continue
		}
		if len(removed) == 0 && mcpNote == "未发现受管配置" {
			fmt.Fprintf(o.Out, "%s: 未发现受管配置\n", p.provider)
			continue
		}
		fmt.Fprintf(o.Out, "%s: %s", p.provider, mcpNote)
		if len(removed) > 0 {
			fmt.Fprintf(o.Out, "；已撤回 Hook（%s）", strings.Join(removed, "、"))
		}
		fmt.Fprintln(o.Out)
	}
	if anyErr {
		return errors.New("部分平台撤回失败，见上方逐条说明")
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// hookProviderFlag 是 Hook 命令里 --provider 的取值。
func hookProviderFlag(provider string) string {
	return provider // claude / codex / agy / zcode 与平台标识一致
}
