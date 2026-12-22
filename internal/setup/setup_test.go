package setup

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sha256Sum 返回内容的十六进制指纹。
func sha256Sum(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}

// fakeBin 造一个可执行的假公共 CLI（内容不含 app-api 字样）。
func fakeBin(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// setupEnv 是 setup 测试的沙箱：临时 home + 各平台配置目录 + 假 CLI。
type setupEnv struct {
	t    *testing.T
	root string // 沙箱根（home 的父目录）
	home string
	bin  string
	out  *bytes.Buffer
}

func newSetupEnv(t *testing.T) *setupEnv {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	e := &setupEnv{t: t, root: root, home: home, out: &bytes.Buffer{}}
	e.bin = fakeBin(t, filepath.Join(root, "tools", "agentboard"))
	return e
}

func (e *setupEnv) opts() *Options {
	return &Options{Home: e.home, Bin: e.bin, Out: e.out}
}

// resolvedBin 返回假 CLI 软链解析后的真实路径：validateBin 与写入配置的都是它。
func (e *setupEnv) resolvedBin() string {
	e.t.Helper()
	p, err := filepath.EvalSymlinks(e.bin)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// seedAllDirs 为 4 个平台创建配置目录，让全部平台走「已安装」分支。
func (e *setupEnv) seedAllDirs() {
	e.t.Helper()
	for _, dir := range []string{".claude", ".codex", ".gemini", ".zcode"} {
		if err := os.MkdirAll(filepath.Join(e.home, dir), 0o755); err != nil {
			e.t.Fatal(err)
		}
	}
}

// seed 写入一份平台配置文件（自动建父目录）。
func (e *setupEnv) seed(rel, body string) string {
	e.t.Helper()
	path := filepath.Join(e.home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return path
}

func (e *setupEnv) read(rel string) string {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.home, rel))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		e.t.Fatal(err)
	}
	return string(data)
}

func (e *setupEnv) exists(rel string) bool {
	_, err := os.Lstat(filepath.Join(e.home, rel))
	return err == nil
}

// snapshotHash 对整个 home 做逐文件内容指纹，用于 --dry-run 零写入断言。
func (e *setupEnv) snapshotHash() map[string]string {
	snap := map[string]string{}
	err := filepath.WalkDir(e.home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snap[path] = fmt.Sprintf("%d:%x", len(data), sha256Sum(data))
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return snap
}

func TestValidateBin(t *testing.T) {
	// 正常可执行文件：返回软链解析后的真实路径（临时目录在 /var/folders 下，解析后带 /private 前缀）。
	raw := fakeBin(t, filepath.Join(t.TempDir(), "agentboard"))
	want, err := filepath.EvalSymlinks(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := validateBin(raw)
	if err != nil || got != want {
		t.Fatalf("validateBin(%s) = %s, %v；期望 %s", raw, got, err, want)
	}
	// 不存在。
	if _, err := validateBin(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("不存在的路径应当拒绝")
	}
	// 不可执行。
	ro := filepath.Join(t.TempDir(), "noexec")
	if err := os.WriteFile(ro, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := validateBin(ro); err == nil {
		t.Error("无可执行权限的文件应当拒绝")
	}
}

func TestValidateBinRejectsHelperPath(t *testing.T) {
	root := t.TempDir()
	helper := fakeBin(t, filepath.Join(root, "AgentBoard.app", "Contents", "Helpers", "agentboard"))
	if _, err := validateBin(helper); err == nil {
		t.Fatal("位于 .app/Contents/Helpers 的二进制必须拒绝")
	}
	// 字面路径正常、软链指进 Helper：解析后必须拦住。
	link := filepath.Join(root, "agentboard-link")
	if err := os.Symlink(helper, link); err != nil {
		t.Fatal(err)
	}
	if _, err := validateBin(link); err == nil {
		t.Fatal("软链指向 Helper 的路径必须拒绝")
	}
}

func TestValidateBinRejectsAppAPIContent(t *testing.T) {
	root := t.TempDir()
	helper := filepath.Join(root, "helper")
	if err := os.WriteFile(helper, []byte("\x00go1.24 build\x00 app-api\x00main.main"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := validateBin(helper); err == nil {
		t.Fatal("内容含 app-api 的二进制必须拒绝")
	}
}

func TestResolveBinFallsBackToLocalBin(t *testing.T) {
	e := newSetupEnv(t)
	// 当前可执行文件是测试二进制，内容含 app-api 字样（本包源码里有该字面量），必然被拒；
	// 于是回退到 home/.local/bin/agentboard。
	localBin := fakeBin(t, filepath.Join(e.home, ".local", "bin", "agentboard"))
	wantLocal, err := filepath.EvalSymlinks(localBin)
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolveBin(&Options{Home: e.home})
	if err != nil {
		t.Fatalf("resolveBin: %v", err)
	}
	if got != wantLocal {
		t.Fatalf("应回退到 %s，得到 %s", wantLocal, got)
	}
	// --bin 显式指定优先。
	explicit := fakeBin(t, filepath.Join(e.root, "other", "agentboard"))
	wantExplicit, err := filepath.EvalSymlinks(explicit)
	if err != nil {
		t.Fatal(err)
	}
	got, err = resolveBin(&Options{Home: e.home, Bin: explicit})
	if err != nil || got != wantExplicit {
		t.Fatalf("--bin 应优先：%s, %v", got, err)
	}
	// 全部候选都不可用时报错。
	if _, err := resolveBin(&Options{Home: filepath.Join(e.root, "empty-home")}); err == nil {
		t.Fatal("无可用 CLI 时应当报错")
	}
}

// claudeJSONFixture 是带用户既有 MCP 与特殊键序的 ~/.claude.json。
const claudeJSONFixture = "{\n\t\"mcpServers\": {\n\t\t\"xiaohongshu-mcp\": {\"command\": \"/usr/bin/node\", \"args\": [\"xhs.js\"]}\n\t},\n\t\"numStartups\": 3\n}"

// settingsJSONFixture 是带 cross-ping Hook 的 ~/.claude/settings.json。
const settingsJSONFixture = `{
  "hooks": {
    "SessionStart": [
      {
        "matcher": "",
        "hooks": [
          {"type": "command", "command": "'/usr/local/bin/cross-ping' watch --managed-by cross-ping", "timeout": 10}
        ]
      }
    ]
  },
  "model": "opus"
}`

func TestEnableClaudePreservesUserConfig(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".claude.json", claudeJSONFixture)
	e.seed(".claude/settings.json", settingsJSONFixture)

	o := e.opts()
	o.Providers = []string{ProviderClaude}
	if err := Enable(o); err != nil {
		t.Fatalf("Enable: %v", err)
	}

	// MCP：xiaohongshu-mcp 原样保留，agentboard 受管写入。
	var claudeCfg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(e.read(".claude.json")), &claudeCfg); err != nil {
		t.Fatalf("配置损坏: %v", err)
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(claudeCfg["mcpServers"], &servers); err != nil {
		t.Fatal(err)
	}
	if _, ok := servers["xiaohongshu-mcp"]; !ok {
		t.Error("用户既有 xiaohongshu-mcp 必须原样保留")
	}
	if !managedMCPShape(servers["agentboard"], false) {
		t.Errorf("agentboard 条目不是受管形状：%s", servers["agentboard"])
	}
	if _, ok := claudeCfg["numStartups"]; !ok {
		t.Error("未知字段 numStartups 不得丢失")
	}

	// Hook：cross-ping 条目保留，agentboard 条目追加且带受管标记。
	settings := e.read(".claude/settings.json")
	if !strings.Contains(settings, "cross-ping") {
		t.Error("用户既有 cross-ping Hook 必须保留")
	}
	if !strings.Contains(settings, managedMarker) {
		t.Error("Hook 命令必须携带 --managed-by agentboard")
	}
	var hooks struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
				Type    string `json:"type"`
			} `json:"hooks"`
		} `json:"hooks"`
		Model string `json:"model"`
	}
	if err := json.Unmarshal([]byte(settings), &hooks); err != nil {
		t.Fatalf("settings.json 损坏: %v", err)
	}
	if hooks.Model != "opus" {
		t.Error("未知字段 model 不得丢失")
	}
	resolvedBin, err := filepath.EvalSymlinks(e.bin)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []string{"SessionStart", "UserPromptSubmit"} {
		entries := hooks.Hooks[ev]
		// SessionStart 原有 cross-ping 1 条；UserPromptSubmit 是新事件，只有我们 1 条。
		wantCount := 1
		if ev == "SessionStart" {
			wantCount = 2
		}
		if len(entries) != wantCount {
			t.Errorf("%s 应有 %d 个条目，实际 %d", ev, wantCount, len(entries))
		}
		found := false
		for _, en := range entries {
			for _, h := range en.Hooks {
				if strings.Contains(h.Command, managedMarker) {
					found = true
					if h.Type != "command" || h.Timeout != 5 {
						t.Errorf("受管 Hook 应为 type=command timeout=5：%+v", h)
					}
					if !strings.Contains(h.Command, "'"+resolvedBin+"'") {
						t.Errorf("命令里应是单引号包裹的 bin 路径：%s", h.Command)
					}
				}
			}
		}
		if !found {
			t.Errorf("%s 缺少受管 agentboard 条目", ev)
		}
	}
}

func TestEnableIdempotent(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".claude.json", claudeJSONFixture)
	e.seed(".claude/settings.json", settingsJSONFixture)
	o := e.opts()
	o.Providers = []string{ProviderClaude}
	if err := Enable(o); err != nil {
		t.Fatal(err)
	}
	firstJSON := e.read(".claude.json")
	firstSettings := e.read(".claude/settings.json")
	if err := Enable(e.opts()); err != nil {
		t.Fatal(err)
	}
	if second := e.read(".claude.json"); second != firstJSON {
		t.Errorf("重复 enable 后 .claude.json 应逐字节不变：\n第一次：%s\n第二次：%s", firstJSON, second)
	}
	if second := e.read(".claude/settings.json"); second != firstSettings {
		t.Errorf("重复 enable 后 settings.json 应逐字节不变：\n第一次：%s\n第二次：%s", firstSettings, second)
	}
	// 条目不翻倍。
	var hooks struct {
		Hooks map[string][]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(e.read(".claude/settings.json")), &hooks); err != nil {
		t.Fatal(err)
	}
	for ev, entries := range hooks.Hooks {
		want := 1
		if ev == "SessionStart" {
			want = 2 // cross-ping + agentboard
		}
		if len(entries) != want {
			t.Errorf("%s 重复 enable 后仍应只有 %d 个条目，实际 %d", ev, want, len(entries))
		}
	}
}

func TestEnableClaudeSkipsManualMCP(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".claude.json", `{"mcpServers":{"agentboard":{"command":"/custom/agentboard","args":["mcp","serve"],"env":{"X":"1"}}}}`)
	o := e.opts()
	o.Providers = []string{ProviderClaude}
	if err := Enable(o); err != nil {
		t.Fatalf("手工同名 MCP 不应报错阻断: %v", err)
	}
	if out := e.out.String(); !strings.Contains(out, "手工配置") {
		t.Errorf("应提示检测到手工配置：%s", out)
	}
	// 原配置原样保留。
	if body := e.read(".claude.json"); !strings.Contains(body, `"/custom/agentboard"`) || !strings.Contains(body, `"serve"`) {
		t.Errorf("手工配置被改动：%s", body)
	}
}

func TestEnableCodexTOMLAndHooks(t *testing.T) {
	e := newSetupEnv(t)
	userTOML := "# 用户自己的注释\nmodel = \"gpt-6\"\n\n[mcp_servers.other]\ncommand = \"x\"\n"
	e.seed(".codex/config.toml", userTOML)
	o := e.opts()
	o.Providers = []string{ProviderCodex}
	if err := Enable(o); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	body := e.read(".codex/config.toml")
	if !strings.HasPrefix(body, userTOML[:20]) || !strings.Contains(body, "model = \"gpt-6\"") || !strings.Contains(body, "[mcp_servers.other]") {
		t.Errorf("用户原有 TOML 内容被破坏：%s", body)
	}
	if !strings.Contains(body, tomlBegin) || !strings.Contains(body, tomlEnd) {
		t.Error("受管锚点块缺失")
	}
	if strings.Count(body, tomlBegin) != 1 {
		t.Error("受管块出现多次")
	}
	if !strings.Contains(body, "command = "+tomlQuote(e.resolvedBin())) {
		t.Errorf("受管块 command 不正确：%s", body)
	}
	// Hook 文件带 --provider codex。
	hooks := e.read(".codex/hooks.json")
	if !strings.Contains(hooks, "--provider codex") || !strings.Contains(hooks, managedMarker) {
		t.Errorf("codex hooks.json 内容不对：%s", hooks)
	}
	if out := e.out.String(); !strings.Contains(out, "/hooks 信任") {
		t.Errorf("应输出 Codex /hooks 信任提示：%s", out)
	}
	// 幂等：块不翻倍，原字节不变。
	first := body
	if err := Enable(e.opts()); err != nil {
		t.Fatal(err)
	}
	if second := e.read(".codex/config.toml"); second != first {
		t.Errorf("重复 enable 后 config.toml 应不变：\n%s\n---\n%s", first, second)
	}
}

func TestCodexManualTableNotOverwritten(t *testing.T) {
	e := newSetupEnv(t)
	manual := "[mcp_servers.agentboard]\ncommand = \"/my/own/agentboard\"\nargs = [\"mcp\"]\n"
	e.seed(".codex/config.toml", manual)
	o := e.opts()
	o.Providers = []string{ProviderCodex}
	if err := Enable(o); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if out := e.out.String(); !strings.Contains(out, "已保留原配置不覆盖") {
		t.Errorf("应提示保留手工配置：%s", out)
	}
	if body := e.read(".codex/config.toml"); body != manual {
		t.Errorf("手工配置的表头被改动：\n%s\n---\n%s", manual, body)
	}
	// Hook 照常写入（手工 MCP 不阻断其他接入）。
	if !strings.Contains(e.read(".codex/hooks.json"), managedMarker) {
		t.Error("手工 MCP 不应阻断 Hook 接入")
	}
	// disable 只删受管块（本例没有），手工表头绝不动。
	o2 := e.opts()
	o2.Providers = []string{ProviderCodex}
	if err := Disable(o2); err != nil {
		t.Fatal(err)
	}
	if body := e.read(".codex/config.toml"); body != manual {
		t.Errorf("disable 改动了手工配置：\n%s\n---\n%s", manual, body)
	}
}

func TestEnableAgy(t *testing.T) {
	e := newSetupEnv(t)
	if err := os.MkdirAll(filepath.Join(e.home, ".gemini"), 0o755); err != nil {
		t.Fatal(err)
	}
	o := e.opts()
	o.Providers = []string{ProviderAgy}
	if err := Enable(o); err != nil {
		t.Fatal(err)
	}
	if body := e.read(".gemini/config/mcp_config.json"); !strings.Contains(body, e.resolvedBin()) {
		t.Errorf("默认应写入 config/mcp_config.json：%s", body)
	}
	hooks := e.read(".gemini/config/hooks.json")
	if !strings.Contains(hooks, "--provider agy --managed-by agentboard --event SessionStart") ||
		!strings.Contains(hooks, "--event PreInvocation") {
		t.Errorf("agy hooks.json 应带 --event 标记：%s", hooks)
	}
	// 校验符合 Antigravity 官方扁平格式：顶层 "agentboard" 下事件为直接 handler 数组（非 {"matcher","hooks"}）。
	var agyHooks map[string]map[string][]struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	if err := json.Unmarshal([]byte(hooks), &agyHooks); err != nil {
		t.Fatalf("agy hooks.json 应为官方扁平格式：%v\n%s", err, hooks)
	}
	if len(agyHooks["agentboard"]["SessionStart"]) != 1 || len(agyHooks["agentboard"]["PreInvocation"]) != 1 {
		t.Errorf("agy hooks.json 应写入顶层 agentboard 扁平数组：%s", hooks)
	}
	// 已存在 antigravity/mcp_config.json 时优先用它。
	e2 := newSetupEnv(t)
	if err := os.MkdirAll(filepath.Join(e2.home, ".gemini", "antigravity"), 0o755); err != nil {
		t.Fatal(err)
	}
	e2.seed(".gemini/antigravity/mcp_config.json", `{"mcpServers":{"foo":{"command":"f"}}}`)
	o2 := e2.opts()
	o2.Providers = []string{ProviderAgy}
	if err := Enable(o2); err != nil {
		t.Fatal(err)
	}
	if body := e2.read(".gemini/antigravity/mcp_config.json"); !managedInBody(t, body) {
		t.Errorf("应写入已存在的 antigravity/mcp_config.json：%s", body)
	}
	if e2.exists(".gemini/config/mcp_config.json") {
		t.Error("不应另写 config/mcp_config.json")
	}
}

func managedInBody(t *testing.T, body string) bool {
	t.Helper()
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &root); err != nil {
		return false
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(root["mcpServers"], &servers); err != nil {
		return false
	}
	return managedMCPShape(servers["agentboard"], false)
}

func TestEnableZcodeMCPAndHooks(t *testing.T) {
	e := newSetupEnv(t)
	if err := os.MkdirAll(filepath.Join(e.home, ".zcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	o := e.opts()
	o.Providers = []string{ProviderZcode}
	if err := Enable(o); err != nil {
		t.Fatal(err)
	}
	body := e.read(".zcode/cli/config.json")
	var cfg struct {
		MCP struct {
			Servers map[string]struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Enabled bool   `json:"enabled"`
			} `json:"servers"`
		} `json:"mcp"`
		Hooks struct {
			Enabled bool                       `json:"enabled"`
			Events  map[string]json.RawMessage `json:"events"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(body), &cfg); err != nil {
		t.Fatalf("config.json 损坏: %v", err)
	}
	got := cfg.MCP.Servers["agentboard"]
	if got.Type != "stdio" || got.Command != e.resolvedBin() || !got.Enabled {
		t.Errorf("zcode MCP 条目不正确：%+v", got)
	}
	if !cfg.Hooks.Enabled {
		t.Errorf("zcode 首次接入应自动设置 hooks.enabled=true：%s", body)
	}
	if len(cfg.Hooks.Events["SessionStart"]) == 0 || len(cfg.Hooks.Events["UserPromptSubmit"]) == 0 {
		t.Errorf("zcode hooks.events 应写入 SessionStart 与 UserPromptSubmit：%s", body)
	}
	if !strings.Contains(body, "--provider zcode --managed-by agentboard") {
		t.Errorf("zcode Hook 命令缺少 --provider zcode：%s", body)
	}

	// 幂等：重复 enable 文件逐字节不变。
	if err := Enable(e.opts()); err != nil {
		t.Fatal(err)
	}
	if second := e.read(".zcode/cli/config.json"); second != body {
		t.Errorf("重复 enable 改写了 zcode config.json")
	}

	// 用户显式设置 hooks.enabled=false 时绝不强改，并输出明确提示。
	e2 := newSetupEnv(t)
	e2.seed(".zcode/cli/config.json", `{"hooks":{"enabled":false}}`)
	o2 := e2.opts()
	o2.Providers = []string{ProviderZcode}
	if err := Enable(o2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e2.read(".zcode/cli/config.json"), `"enabled": false`) {
		t.Errorf("用户显式 hooks.enabled=false 不应被强改：%s", e2.read(".zcode/cli/config.json"))
	}
	if !strings.Contains(e2.out.String(), "hooks.enabled 为 false") {
		t.Errorf("应提示用户开启 hooks.enabled：%s", e2.out.String())
	}

	// Disable 仅移除受管条目与空 events 容器，保留 config.json 与原 hooks.enabled。
	o3 := e.opts()
	o3.Providers = []string{ProviderZcode}
	if err := Disable(o3); err != nil {
		t.Fatal(err)
	}
	afterDisable := e.read(".zcode/cli/config.json")
	if !e.exists(".zcode/cli/config.json") {
		t.Fatal("zcode config.json 绝不能删除")
	}
	if strings.Contains(afterDisable, managedMarker) {
		t.Errorf("zcode 受管 Hook 应已撤回：%s", afterDisable)
	}
}

func TestEnableSkipsNotInstalled(t *testing.T) {
	e := newSetupEnv(t)
	// home 下没有任何平台目录。
	o := e.opts()
	if err := Enable(o); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"claude", "codex", "agy", "zcode"} {
		if !strings.Contains(e.out.String(), p+": 未安装") {
			t.Errorf("%s 应标记未安装跳过：%s", p, e.out.String())
		}
	}
	// 未安装平台的目录绝不被创建。
	if e.exists(".claude") || e.exists(".codex") || e.exists(".gemini") || e.exists(".zcode") {
		t.Error("不得替未安装的平台建目录")
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".claude.json", claudeJSONFixture)
	e.seed(".claude/settings.json", settingsJSONFixture)
	if err := os.MkdirAll(filepath.Join(e.home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.seed(".codex/config.toml", "model = \"x\"\n")
	before := e.snapshotHash()
	o := e.opts()
	o.DryRun = true
	if err := Enable(o); err != nil {
		t.Fatal(err)
	}
	after := e.snapshotHash()
	if len(before) != len(after) {
		t.Fatalf("dry-run 改变了文件数量：%d → %d", len(before), len(after))
	}
	for path, sum := range before {
		if after[path] != sum {
			t.Errorf("dry-run 改动了 %s", path)
		}
	}
	if out := e.out.String(); !strings.Contains(out, e.bin) || !strings.Contains(out, "claude") {
		t.Errorf("dry-run 应打印计划：%s", out)
	}
}

func TestDisableCleanup(t *testing.T) {
	e := newSetupEnv(t)
	e.seedAllDirs()
	e.seed(".claude.json", claudeJSONFixture)
	e.seed(".claude/settings.json", settingsJSONFixture)
	e.seed(".codex/config.toml", "model = \"gpt\"\n")
	// 四平台全量接入。
	if err := Enable(e.opts()); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	// codex 的 hooks.json 只含受管条目；claude 的 settings.json 还有用户 model 字段与 cross-ping。
	if err := Disable(e.opts()); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	// 通用设置文件绝不删除。
	if !e.exists(".claude/settings.json") {
		t.Error("settings.json 绝不能删除")
	}
	if !e.exists(".claude.json") {
		t.Error(".claude.json 绝不能删除")
	}
	if !e.exists(".codex/config.toml") {
		t.Error("config.toml 绝不能删除")
	}
	if !e.exists(".zcode/cli/config.json") {
		t.Error("config.json 绝不能删除")
	}
	// 专用 Hook 文件撤空后删除。
	if e.exists(".codex/hooks.json") {
		t.Error("撤空后的 codex hooks.json 应删除")
	}
	if e.exists(".gemini/config/hooks.json") {
		t.Error("撤空后的 agy hooks.json 应删除")
	}
	// claude settings.json 保留 cross-ping，受管条目消失。
	settings := e.read(".claude/settings.json")
	if !strings.Contains(settings, "cross-ping") {
		t.Error("cross-ping Hook 必须保留")
	}
	if strings.Contains(settings, managedMarker) {
		t.Error("受管 Hook 条目应已移除")
	}
	// .claude.json 保留用户其他键与 mcpServers 容器。
	claudeCfg := e.read(".claude.json")
	if !strings.Contains(claudeCfg, "xiaohongshu-mcp") || !strings.Contains(claudeCfg, "numStartups") {
		t.Errorf("用户既有 MCP 或未知字段丢失：%s", claudeCfg)
	}
	// codex config.toml 保留用户内容，受管块消失。
	toml := e.read(".codex/config.toml")
	if !strings.Contains(toml, "model = \"gpt\"") || strings.Contains(toml, tomlBegin) {
		t.Errorf("codex config.toml 撤回后状态不对：%s", toml)
	}
	// zcode 保留 mcp 容器。
	if body := e.read(".zcode/cli/config.json"); strings.Contains(body, "agentboard") {
		t.Errorf("zcode agentboard 条目应移除：%s", body)
	}
}

func TestDisablePreservesOtherHooksAndManual(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".claude.json", claudeJSONFixture)
	e.seed(".claude/settings.json", settingsJSONFixture)
	// codex 手工配置 + hooks.json 里用户自己的条目。
	manual := "model = \"gpt\"\n[mcp_servers.agentboard]\ncommand = \"/mine\"\n"
	e.seed(".codex/config.toml", manual)
	e.seed(".codex/hooks.json", `{"hooks":{"SessionStart":[{"matcher":"","hooks":[{"type":"command","command":"'x' --managed-by cross-ping"}]}]}}`)
	if err := Enable(e.opts()); err != nil {
		t.Fatal(err)
	}
	if err := Disable(e.opts()); err != nil {
		t.Fatal(err)
	}
	if body := e.read(".codex/config.toml"); !strings.Contains(body, "[mcp_servers.agentboard]") || !strings.Contains(body, "/mine") {
		t.Errorf("手工 TOML 配置被删：%s", body)
	}
	hooks := e.read(".codex/hooks.json")
	if !strings.Contains(hooks, "cross-ping") {
		t.Error("用户自己的 Hook 条目必须保留")
	}
	if strings.Contains(hooks, managedMarker) {
		t.Error("受管 Hook 应移除")
	}
	// hooks.json 还有用户条目：文件不得删除。
	if !e.exists(".codex/hooks.json") {
		t.Error("仍有用户条目时 hooks.json 不得删除")
	}
}

func TestJSONDocConcurrentEditDetected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg.json")
	if err := os.WriteFile(path, []byte("{\"a\":1,\"keep\":{\"b\":2}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := loadJSONDoc(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.setValue("x", "keep", "c"); err != nil {
		t.Fatal(err)
	}
	// 模拟编辑期间文件被其他进程改动。
	if err := os.WriteFile(path, []byte("{\"a\":9,\"keep\":{\"b\":2}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := doc.save(); !errors.Is(err, errConcurrentEdit) {
		t.Fatalf("应检出并发修改并拒绝覆盖，得到 %v", err)
	}
	// 文件保持他人改动后的内容。
	if body := readFile(t, path); !strings.Contains(body, `"a":9`) {
		t.Errorf("他人改动被覆盖：%s", body)
	}
}

func TestTOMLConcurrentEditDetected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("model = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scan, err := scanCodexTOML(path)
	if err != nil {
		t.Fatal(err)
	}
	// 扫描之后、写入之前文件被改。
	if err := os.WriteFile(path, []byte("model = \"y\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeCodexTOML(path, scan, "model = \"x\"\n"+codexMCPBlock("/bin/agentboard")+"\n"); !errors.Is(err, errConcurrentEdit) {
		t.Fatalf("应检出并发修改，得到 %v", err)
	}
	if body := readFile(t, path); !strings.Contains(body, `"y"`) {
		t.Errorf("他人改动被覆盖：%s", body)
	}
}

func TestLoadJSONDocRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := loadJSONDoc(link); err == nil {
		t.Fatal("符号链接配置文件必须拒绝编辑")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStatusAfterEnable(t *testing.T) {
	e := newSetupEnv(t)
	e.seedAllDirs()
	if err := Enable(e.opts()); err != nil {
		t.Fatal(err)
	}
	o := e.opts()
	o.Providers = nil
	report, err := Status(o)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	seen := map[string]ProviderReport{}
	for _, p := range report.Providers {
		seen[p.Provider] = p
	}
	for name, want := range map[string]struct{ mcp, hook string }{
		ProviderClaude: {stateManaged, stateManaged},
		ProviderCodex:  {stateManaged, stateManaged},
		ProviderAgy:    {stateManaged, stateManaged},
		ProviderZcode:  {stateManaged, stateManaged},
	} {
		got, ok := seen[name]
		if !ok {
			t.Fatalf("缺平台 %s", name)
		}
		if got.MCP != want.mcp {
			t.Errorf("%s MCP = %s，期望 %s", name, got.MCP, want.mcp)
		}
		if got.Hook != want.hook {
			t.Errorf("%s Hook = %s，期望 %s", name, got.Hook, want.hook)
		}
	}
	// 文本输出一屏可读。
	o2 := e.opts()
	if err := PrintStatus(o2, report, false); err != nil {
		t.Fatal(err)
	}
	text := e.out.String()
	for _, want := range []string{"AgentBoard 状态诊断", "已托管", "SessionStart, UserPromptSubmit", "SessionStart, PreInvocation"} {
		if !strings.Contains(text, want) {
			t.Errorf("status 文本缺 %q：%s", want, text)
		}
	}
	// --json 输出合法 JSON。
	e.out.Reset()
	if err := PrintStatus(e.opts(), report, true); err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(e.out.Bytes(), &back); err != nil {
		t.Fatalf("--json 输出不是合法 JSON: %v\n%s", err, e.out.String())
	}
	if len(back.Providers) != 4 {
		t.Errorf("JSON providers 应有 4 项，实际 %d", len(back.Providers))
	}
}

func TestStatusManualAndAbsent(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".claude.json", `{"mcpServers":{"agentboard":{"command":"/custom","args":["other"]}}}`)
	if err := os.MkdirAll(filepath.Join(e.home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.seed(".codex/config.toml", "model = \"x\"\n")
	o := e.opts()
	report, err := Status(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range report.Providers {
		switch p.Provider {
		case ProviderClaude:
			if p.MCP != stateManual {
				t.Errorf("claude 手工配置应报 manual，得到 %s", p.MCP)
			}
		case ProviderCodex:
			if p.MCP != stateAbsent {
				t.Errorf("codex 无受管块应报 absent，得到 %s", p.MCP)
			}
		}
	}
}

func TestCodexManualTOMLVariantsProtected(t *testing.T) {
	variants := []struct {
		name string
		body string
	}{
		{"inline_comment", "[mcp_servers.agentboard] # user note\ncommand = \"/mine\"\n"},
		{"subtable_env", "[mcp_servers.agentboard.env]\nFOO = \"bar\"\n"},
		{"dotted_key", "mcp_servers.agentboard.command = \"/mine\"\n"},
		{"under_mcp_servers_table", "[mcp_servers]\nagentboard = { command = \"/mine\" }\n"},
	}
	for _, tc := range variants {
		t.Run(tc.name, func(t *testing.T) {
			e := newSetupEnv(t)
			e.seed(".codex/config.toml", tc.body)
			o := e.opts()
			o.Providers = []string{ProviderCodex}
			if err := Enable(o); err != nil {
				t.Fatalf("Enable: %v", err)
			}
			if got := e.read(".codex/config.toml"); got != tc.body {
				t.Errorf("手工配置变体 %s 被意外改写：\n原：%s\n现：%s", tc.name, tc.body, got)
			}
			if !strings.Contains(e.out.String(), "已保留原配置不覆盖") {
				t.Errorf("应提示保留手工配置：%s", e.out.String())
			}
		})
	}
}

func TestMixedMatcherGroupPreservesOtherHandlersAndStrictMarker(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".claude.json", claudeJSONFixture)
	// 同一个 matcher 分组里混有 cross-ping、带相似前缀的第三方命令、以及 agentboard 受管命令。
	mixed := `{
  "model": "sonnet",
  "hooks": {
    "SessionStart": [
      {
        "matcher": "startup",
        "hooks": [
          {"type": "command", "command": "/usr/local/bin/cross-ping hook --flag & echo 1"},
          {"type": "command", "command": "/usr/local/bin/other hook --managed-by agentboard-v2"},
          {"type": "command", "command": "'/old/bin/agentboard' hook --provider claude --managed-by agentboard", "timeout": 5}
        ]
      }
    ]
  }
}`
	e.seed(".claude/settings.json", mixed)
	o := e.opts()
	o.Providers = []string{ProviderClaude}
	if err := Enable(o); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	afterEnable := e.read(".claude/settings.json")
	if !strings.Contains(afterEnable, "cross-ping hook --flag & echo 1") {
		t.Errorf("同分组 cross-ping 或原样 & 字符丢失：%s", afterEnable)
	}
	if !strings.Contains(afterEnable, "--managed-by agentboard-v2") {
		t.Errorf("非精确标记的第三方命令被误删：%s", afterEnable)
	}
	if strings.Contains(afterEnable, "/old/bin/agentboard") {
		t.Errorf("旧的受管命令应被剥离替换：%s", afterEnable)
	}

	// Disable 只移除 agentboard 自己的命令，完整保留同分组的其他 handler。
	o2 := e.opts()
	o2.Providers = []string{ProviderClaude}
	if err := Disable(o2); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	afterDisable := e.read(".claude/settings.json")
	if !strings.Contains(afterDisable, "cross-ping hook --flag & echo 1") || !strings.Contains(afterDisable, "--managed-by agentboard-v2") {
		t.Errorf("Disable 不得误删同分组其他工具：%s", afterDisable)
	}
	if strings.Contains(afterDisable, "--managed-by agentboard\"") {
		t.Errorf("agentboard 受管命令应已撤回：%s", afterDisable)
	}
}

func TestDisableDoesNotDeletePreexistingEmptyHooksFile(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".codex/hooks.json", "{\"hooks\":{}}\n")
	o := e.opts()
	o.Providers = []string{ProviderCodex}
	if err := Disable(o); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if !e.exists(".codex/hooks.json") {
		t.Error("未移除任何受管条目时，不得删除用户原本的空 hooks.json")
	}
}

func TestJSONDocConcurrentCreateAndDeleteGuard(t *testing.T) {
	// 并发新建拦截：loadJSONDoc 时不存在，save 前被他人创建。
	p1 := filepath.Join(t.TempDir(), "new.json")
	doc, err := loadJSONDoc(p1)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.setValue(1, "a"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p1, []byte(`{"other":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := doc.save(); !errors.Is(err, errConcurrentEdit) {
		t.Fatalf("并发新建应返回 errConcurrentEdit，得到 %v", err)
	}

	// 删除前并发修改拦截：removeIfUnchanged 拒绝删除已被他人改写的文件。
	p2 := filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(p2, []byte(`{"hooks":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	doc2, err := loadJSONDoc(p2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, []byte(`{"hooks":{"other":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := doc2.removeIfUnchanged(); !errors.Is(err, errConcurrentEdit) {
		t.Fatalf("删除前并发修改应返回 errConcurrentEdit，得到 %v", err)
	}
	if _, err := os.Stat(p2); err != nil {
		t.Error("被并发修改的文件不得被删除")
	}
}

func TestDryRunMCPOnlyOutputAndBinWithQuote(t *testing.T) {
	e := newSetupEnv(t)
	e.seed(".claude.json", claudeJSONFixture)
	o := e.opts()
	o.DryRun = true
	o.MCPOnly = true
	o.Providers = []string{ProviderClaude}
	if err := Enable(o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.out.String(), "按 --mcp-only 跳过 Hook") {
		t.Errorf("dry-run + --mcp-only 应明确提示跳过 Hook：%s", e.out.String())
	}

	// 含空格与单引号路径的受管 Hook 命令仍能被精确识别与撤回。
	weirdBin := filepath.Join(e.root, "my 'dir'", "agentboard")
	fakeBin(t, weirdBin)
	e2 := newSetupEnv(t)
	e2.bin = weirdBin
	e2.seed(".claude.json", claudeJSONFixture)
	o2 := e2.opts()
	o2.Providers = []string{ProviderClaude}
	if err := Enable(o2); err != nil {
		t.Fatalf("含空格与单引号路径 Enable 失败：%v", err)
	}
	if err := Disable(e2.opts()); err != nil {
		t.Fatalf("含空格与单引号路径 Disable 失败：%v", err)
	}
	if strings.Contains(e2.read(".claude/settings.json"), managedMarker) {
		t.Error("含空格与单引号路径的受管 Hook 应能精准撤回")
	}
}
