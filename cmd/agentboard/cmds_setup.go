package main

import (
	"fmt"
	"os"
	"strings"

	"agentboard/internal/config"
	"agentboard/internal/model"
	"agentboard/internal/setup"
)

const enableUsage = `用法：agentboard enable [--dry-run] [--mcp-only] [--provider <claude,codex,agy,zcode>] [--bin <绝对路径>]

自动探测本机已安装的客户端，托管写入 agentboard MCP 与感知 Hook。
--dry-run  只打印探测结果与计划改动，不写磁盘。
--mcp-only 只接入 MCP，不写各平台 Hook。
--provider 逗号分隔过滤平台；省略时探测全部 4 个平台（未安装的自动跳过，不建目录）。
--bin      显式指定公共 CLI 绝对路径；省略时用当前可执行文件或 ~/.local/bin/agentboard。
`

const disableUsage = `用法：agentboard disable [--dry-run] [--provider <claude,codex,agy,zcode>]

精准撤回受管（--managed-by agentboard）的 MCP 与 Hook 配置；
用户手工配置与同事件下其他工具的 Hook 一律保留，通用设置文件绝不删除。
`

const statusUsage = `用法：agentboard status [--provider <claude,codex,agy,zcode>] [--json]

一屏体检：CLI、配置、数据目录与 4 个平台的托管状态。
`

// setupHome 解析用户主目录：--home 显式指定优先（测试与隔离验证用）。
func setupHome(explicit string) (string, error) {
	if explicit != "" {
		home, err := model.AbsPath(explicit)
		if err != nil {
			return "", fmt.Errorf("--home 无效：%v", err)
		}
		return home, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法确定用户主目录：%v", err)
	}
	return home, nil
}

// splitProviders 解析 --provider 逗号列表；空串返回 nil（全选）。
func splitProviders(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if strings.TrimSpace(p) != "" {
			out = append(out, strings.TrimSpace(p))
		}
	}
	return out
}

// setupOverrideDirs 返回 CLAUDE_CONFIG_DIR / CODEX_HOME 覆盖目录。
// 显式传了 --home（隔离测试/沙箱）时不继承进程环境里的目录覆盖，避免误触真实配置。
func setupOverrideDirs(explicitHome string) (claudeDir, codexDir string) {
	if explicitHome != "" {
		return "", ""
	}
	return os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("CODEX_HOME")
}

func cmdEnable(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("enable")
	dryRun := fs.Bool("dry-run", false, "只打印计划不写磁盘")
	mcpOnly := fs.Bool("mcp-only", false, "只接 MCP 不写 Hook")
	bin := fs.String("bin", "", "显式指定公共 CLI 绝对路径")
	providers := fs.String("provider", "", "逗号分隔过滤平台")
	home := fs.String("home", "", "指定用户主目录（测试用）")
	if _, err := c.parseArgs(fs, args); err != nil {
		return &usageError{enableUsage}
	}
	homeDir, err := setupHome(*home)
	if err != nil {
		return err
	}
	claudeDir, codexDir := setupOverrideDirs(*home)
	return setup.Enable(&setup.Options{
		Home:      homeDir,
		ClaudeDir: claudeDir,
		CodexDir:  codexDir,
		Bin:       *bin,
		DryRun:    *dryRun,
		MCPOnly:   *mcpOnly,
		Providers: splitProviders(*providers),
		Out:       c.out,
	})
}

func cmdDisable(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("disable")
	dryRun := fs.Bool("dry-run", false, "只打印计划不写磁盘")
	providers := fs.String("provider", "", "逗号分隔过滤平台")
	home := fs.String("home", "", "指定用户主目录（测试用）")
	if _, err := c.parseArgs(fs, args); err != nil {
		return &usageError{disableUsage}
	}
	homeDir, err := setupHome(*home)
	if err != nil {
		return err
	}
	claudeDir, codexDir := setupOverrideDirs(*home)
	return setup.Disable(&setup.Options{
		Home:      homeDir,
		ClaudeDir: claudeDir,
		CodexDir:  codexDir,
		DryRun:    *dryRun,
		Providers: splitProviders(*providers),
		Out:       c.out,
	})
}

func cmdStatus(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("status")
	providers := fs.String("provider", "", "逗号分隔过滤平台")
	asJSON := fs.Bool("json", false, "输出 JSON")
	home := fs.String("home", "", "指定用户主目录（测试用）")
	if _, err := c.parseArgs(fs, args); err != nil {
		return &usageError{statusUsage}
	}
	homeDir, err := setupHome(*home)
	if err != nil {
		return err
	}
	cfgPath := g.config
	if cfgPath == "" {
		if cfgPath, err = config.DefaultPath(); err != nil {
			return err
		}
	}
	dataDir := ""
	if g.dataDir != "" {
		if dataDir, err = resolveDataDir(g.dataDir); err != nil {
			return err
		}
	} else if cfg, err := config.Load(cfgPath); err == nil {
		dataDir = cfg.DataDir
	} else {
		dataDir = config.Default().DataDir
	}
	claudeDir, codexDir := setupOverrideDirs(*home)
	report, err := setup.Status(&setup.Options{
		Home:       homeDir,
		ClaudeDir:  claudeDir,
		CodexDir:   codexDir,
		Providers:  splitProviders(*providers),
		Out:        c.out,
		ConfigPath: cfgPath,
		DataDir:    dataDir,
	})
	if err != nil {
		return err
	}
	return setup.PrintStatus(&setup.Options{Out: c.out}, report, *asJSON)
}
