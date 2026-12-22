package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agentboard/internal/config"
	"agentboard/internal/events"
	"agentboard/internal/store"
)

// MCP 与 Hook 的托管状态。
const (
	stateManaged     = "managed"     // 已托管
	stateManual      = "manual"      // 手工配置（同名但非受管形状）
	stateAbsent      = "absent"      // 未接入
	stateUnsupported = "unsupported" // 平台暂不支持
)

// CLIInfo 是 status 报告的 CLI 解析结果。
type CLIInfo struct {
	Path string `json:"path"`
	OK   bool   `json:"ok"`
	Note string `json:"note,omitempty"`
}

// ConfigInfo 是 status 报告的配置加载结果。
type ConfigInfo struct {
	Path   string `json:"path"`
	Loaded bool   `json:"loaded"`
	Zones  int    `json:"zones"`
	Error  string `json:"error,omitempty"`
}

// DataInfo 是 status 报告的数据目录概况。
type DataInfo struct {
	Path        string `json:"path"`
	ActiveTasks int    `json:"active_tasks"`
	Events      int    `json:"events"`
}

// ProviderReport 是一个平台的接入体检结果。
type ProviderReport struct {
	Provider   string   `json:"provider"`
	Installed  bool     `json:"installed"`
	MCP        string   `json:"mcp"`      // managed | manual | absent
	MCPFile    string   `json:"mcp_file"` // 展示用（~ 缩写）
	Hook       string   `json:"hook"`     // managed | absent | unsupported
	HookFile   string   `json:"hook_file,omitempty"`
	HookEvents []string `json:"hook_events,omitempty"`
}

// Report 是 status 的完整体检报告，--json 时原样输出。
type Report struct {
	CLI       CLIInfo          `json:"cli"`
	Config    ConfigInfo       `json:"config"`
	DataDir   DataInfo         `json:"data_dir"`
	Providers []ProviderReport `json:"providers"`
}

// Status 一屏体检：CLI、配置、数据目录与 4 个平台的托管状态。
func Status(o *Options) (*Report, error) {
	names, err := selectProviders(o)
	if err != nil {
		return nil, err
	}
	all := resolvePaths(o)
	r := &Report{}
	r.CLI = cliInfo(o)
	r.Config = configInfo(o)
	r.DataDir = dataInfo(o)

	for _, p := range all {
		if !contains(names, p.provider) {
			continue
		}
		pr := ProviderReport{Provider: p.provider, Installed: p.installed, MCP: stateAbsent, Hook: stateAbsent}
		target, _ := mcpTargetFile(p)
		pr.MCPFile = displayPath(o.Home, target)
		if p.installed {
			if p.toml {
				scan, err := scanCodexTOML(target)
				if err != nil {
					return nil, err
				}
				switch {
				case scan.beginLine >= 0:
					pr.MCP = stateManaged
				case len(scan.manualLines) > 0:
					pr.MCP = stateManual
				}
			} else {
				// JSON 平台扫描全部候选文件，优先定位实际含 agentboard 条目的文件，避免漏报次选位置（如 agy 的 antigravity/）。
				keys := mcpKeys(p)
				for _, cand := range p.mcpTargets {
					if !fileExists(cand) {
						continue
					}
					doc, err := loadJSONDoc(cand)
					if err != nil {
						return nil, err
					}
					raw, ok := lookup(doc.root, keys)
					if !ok {
						continue
					}
					if managedMCPShape(raw, p.zcodeStyle) {
						pr.MCP = stateManaged
						pr.MCPFile = displayPath(o.Home, cand)
						break
					}
					if pr.MCP == stateAbsent {
						pr.MCP = stateManual
						pr.MCPFile = displayPath(o.Home, cand)
					}
				}
			}
		}
		if p.hookFile == "" {
			pr.Hook = stateUnsupported
		} else {
			pr.HookFile = displayPath(o.Home, p.hookFile)
			managed, err := hookManagedEvents(p.hookFile, hookProviderFlag(p.provider), p.hookEvents)
			if err != nil {
				return nil, err
			}
			pr.HookEvents = managed
			if len(managed) > 0 {
				pr.Hook = stateManaged
			}
		}
		r.Providers = append(r.Providers, pr)
	}
	return r, nil
}

// PrintStatus 按 --json 或人读格式输出体检报告。
func PrintStatus(o *Options, r *Report, asJSON bool) error {
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if asJSON {
		enc := json.NewEncoder(o.Out)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(r)
	}
	fmt.Fprintln(o.Out, "AgentBoard 状态诊断")
	if r.CLI.OK {
		fmt.Fprintf(o.Out, "  CLI 路径：%s（公共 CLI，不含 Helper 入口）\n", r.CLI.Path)
	} else {
		fmt.Fprintf(o.Out, "  CLI 路径：%s（%s）\n", r.CLI.Path, r.CLI.Note)
	}
	if r.Config.Loaded {
		fmt.Fprintf(o.Out, "  配置文件：%s（已加载，%d 个分区）\n", r.Config.Path, r.Config.Zones)
	} else {
		fmt.Fprintf(o.Out, "  配置文件：%s（未加载：%s）\n", r.Config.Path, r.Config.Error)
	}
	fmt.Fprintf(o.Out, "  数据目录：%s（活跃任务 %d，事件 %d 条）\n", r.DataDir.Path, r.DataDir.ActiveTasks, r.DataDir.Events)
	fmt.Fprintln(o.Out)
	fmt.Fprintln(o.Out, "客户端接入：")
	for _, p := range r.Providers {
		mcpText := mcpStateText(p.MCP)
		if !p.Installed {
			mcpText += "（未安装）"
		}
		hookText := hookStateText(p)
		fmt.Fprintf(o.Out, "  %-8s MCP: %-12s Hook: %s\n", p.Provider, mcpText, hookText)
	}
	return nil
}

func mcpStateText(state string) string {
	switch state {
	case stateManaged:
		return "已托管"
	case stateManual:
		return "手工配置"
	default:
		return "未接入"
	}
}

func hookStateText(p ProviderReport) string {
	switch p.Hook {
	case stateManaged:
		return fmt.Sprintf("已托管 (%s)", strings.Join(p.HookEvents, ", "))
	case stateUnsupported:
		return "暂不支持"
	default:
		return "未接入"
	}
}

func cliInfo(o *Options) CLIInfo {
	if p, err := resolveBin(o); err == nil {
		return CLIInfo{Path: displayPath(o.Home, p), OK: true}
	}
	// status 不强求 CLI 可用：如实报告解析失败原因。
	if o.Bin != "" {
		return CLIInfo{Path: o.Bin, OK: false, Note: "校验未通过"}
	}
	fallback := filepath.Join(o.Home, ".local", "bin", "agentboard")
	if exe, err := os.Executable(); err == nil {
		return CLIInfo{Path: displayPath(o.Home, exe), OK: false, Note: "当前可执行文件不可作为公共 CLI 写入；候选 " + fallback + " 不存在或未通过校验"}
	}
	return CLIInfo{Path: fallback, OK: false, Note: "不存在"}
}

func configInfo(o *Options) ConfigInfo {
	path := o.ConfigPath
	if path == "" {
		return ConfigInfo{Path: "（未指定，status 经 --config 传入）", Loaded: false, Error: "未指定配置文件"}
	}
	info := ConfigInfo{Path: displayPath(o.Home, path)}
	if _, err := os.Stat(path); err != nil {
		info.Error = "文件不存在（未初始化配置）"
		return info
	}
	cfg, err := config.Load(path)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.Loaded = true
	info.Zones = len(cfg.Zones)
	return info
}

func dataInfo(o *Options) DataInfo {
	dir := o.DataDir
	if dir == "" {
		return DataInfo{Path: "（未指定，status 经 --data-dir 传入）"}
	}
	info := DataInfo{Path: displayPath(o.Home, dir)}
	entries, err := os.ReadDir(filepath.Join(dir, "tasks"))
	if err == nil {
		for _, e := range entries {
			if store.ValidID(strings.TrimSuffix(e.Name(), ".md")) {
				info.ActiveTasks++
			}
		}
	}
	log := events.OpenLog(dir)
	if evs, err := log.ReadAll(); err == nil {
		info.Events = len(evs)
	}
	return info
}
