package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentboard/internal/events"
)

// setupE2E 是 CLI 级 enable/disable/status/hook 的端到端沙箱：
// 独立临时 home（--home 注入）+ cliEnv 的临时配置与数据目录（--config/--data-dir 注入），零碰真实配置。
type setupE2E struct {
	t    *testing.T
	e    *cliEnv
	home string
	bin  string
}

func newSetupE2E(t *testing.T) *setupE2E {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	base := setupCLI(t) // cliEnv：XDG_DATA_HOME 隔离 + 临时 config.toml（personal 分区）
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	// 假公共 CLI 放在 home 之外，内容不含 app-api。
	tools := filepath.Join(t.TempDir(), "tools")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(tools, "agentboard")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &setupE2E{t: t, e: base, home: home, bin: bin}
}

// runCLI 执行一条 agentboard 命令（空 stdin），全局参数带 --config/--data-dir。
func (s *setupE2E) runCLI(args ...string) result {
	return s.runCLIStdin("", args...)
}

// runCLIStdin 以指定 stdin 执行一条命令；hook 的会话 JSON 必须经 stdin 传入，不是位置参数。
func (s *setupE2E) runCLIStdin(input string, args ...string) result {
	s.t.Helper()
	full := append([]string{"--config", s.e.cfgPath, "--data-dir", s.e.dataDir}, args...)
	var out, errOut strings.Builder
	c := &cli{out: &out, errW: &errOut, in: strings.NewReader(input)}
	c.isTTY = func() bool { return false }
	code := run(full, c)
	return result{code: code, out: out.String(), err: errOut.String()}
}

// resolvedBin / resolvedHome 是写入配置里的软链解析路径，断言用它对齐。
func (s *setupE2E) resolvedBin() string { return mustResolve(s.t, s.bin) }
func (s *setupE2E) resolvedHome() string {
	return mustResolve(s.t, s.home)
}

func mustResolve(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (s *setupE2E) seedPlatformDirs(dirs ...string) {
	s.t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(s.home, d), 0o755); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s *setupE2E) readHome(rel string) string {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.home, rel))
	if err != nil {
		return ""
	}
	return string(data)
}

func (s *setupE2E) existsHome(rel string) bool {
	_, err := os.Lstat(filepath.Join(s.home, rel))
	return err == nil
}

func TestEnableStatusDisableE2E(t *testing.T) {
	s := newSetupE2E(t)
	s.seedPlatformDirs(".claude", ".codex", ".gemini", ".zcode")
	binFlag, binPath := "--bin", s.resolvedBin()
	homeFlag, homePath := "--home", s.resolvedHome()

	// dry-run：零写入。
	before := dirSnapshot(t, s.home)
	if r := s.runCLI("enable", "--dry-run", binFlag, binPath, homeFlag, homePath); r.code != 0 {
		t.Fatalf("enable --dry-run 退出码 %d：%s%s", r.code, r.out, r.err)
	}
	after := dirSnapshot(t, s.home)
	if len(before) != len(after) {
		t.Fatalf("dry-run 改变了文件数：%d → %d", len(before), len(after))
	}
	for path, size := range before {
		if after[path] != size {
			t.Errorf("dry-run 改动了 %s", path)
		}
	}

	// 实际接入 4 平台。
	r := s.runCLI("enable", binFlag, binPath, homeFlag, homePath)
	if r.code != 0 {
		t.Fatalf("enable 退出码 %d：%s%s", r.code, r.out, r.err)
	}
	for _, want := range []string{"claude:", "codex:", "agy:", "zcode:", "/hooks 信任"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("enable 输出缺 %q：%s", want, r.out)
		}
	}
	if !strings.Contains(s.readHome(".claude/settings.json"), "--managed-by agentboard") {
		t.Error("settings.json 应含受管 Hook")
	}
	if !strings.Contains(s.readHome(".codex/config.toml"), "# BEGIN agentboard managed") {
		t.Error("config.toml 应含受管块")
	}
	if !strings.Contains(s.readHome(".claude/settings.json"), binPath) {
		t.Error("Hook 命令里应是解析后的 bin 路径")
	}

	// 幂等：重复 enable 后文件逐字节不变。
	firstSettings := s.readHome(".claude/settings.json")
	if r := s.runCLI("enable", binFlag, binPath, homeFlag, homePath); r.code != 0 {
		t.Fatalf("重复 enable 失败：%s%s", r.out, r.err)
	}
	if second := s.readHome(".claude/settings.json"); second != firstSettings {
		t.Error("重复 enable 改写了 settings.json")
	}

	// status：全托管。
	r = s.runCLI("status", homeFlag, homePath)
	if r.code != 0 {
		t.Fatalf("status 退出码 %d：%s%s", r.code, r.out, r.err)
	}
	for _, want := range []string{"已托管", "SessionStart, UserPromptSubmit", "SessionStart, PreInvocation"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("status 输出缺 %q：%s", want, r.out)
		}
	}
	// status --json 合法。
	r = s.runCLI("status", "--json", homeFlag, homePath)
	if r.code != 0 {
		t.Fatal(r.err)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(r.out), &report); err != nil {
		t.Fatalf("status --json 非法：%v\n%s", err, r.out)
	}

	// disable：受管撤回，通用文件保留。
	r = s.runCLI("disable", homeFlag, homePath)
	if r.code != 0 {
		t.Fatalf("disable 退出码 %d：%s%s", r.code, r.out, r.err)
	}
	if strings.Contains(s.readHome(".claude/settings.json"), "--managed-by agentboard") {
		t.Error("受管 Hook 应撤回")
	}
	for _, keep := range []string{".claude/settings.json", ".claude.json", ".codex/config.toml", ".zcode/cli/config.json"} {
		if !s.existsHome(keep) {
			t.Errorf("通用设置文件 %s 绝不能删除", keep)
		}
	}
	for _, gone := range []string{".codex/hooks.json", ".gemini/config/hooks.json"} {
		if s.existsHome(gone) {
			t.Errorf("撤空后的专用文件 %s 应删除", gone)
		}
	}
}

func dirSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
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
		snap[path] = fmt.Sprintf("%d", len(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestHookE2E(t *testing.T) {
	s := newSetupE2E(t)
	personal := s.e.personal
	hookArgs := []string{"hook", "--provider", "claude", "--managed-by", "agentboard"}

	// SessionStart：注入摘要 + 建游标。
	stdin := fmt.Sprintf(`{"hook_event_name":"SessionStart","session_id":"e2e-1","cwd":%q}`, personal)
	r := s.runCLIStdin(stdin, hookArgs...)
	if r.code != 0 || r.err != "" {
		t.Fatalf("hook 退出码 %d err=%q out=%q", r.code, r.err, r.out)
	}
	if !strings.Contains(r.out, "hookSpecificOutput") || !strings.Contains(r.out, "SessionStart") {
		t.Errorf("SessionStart 应输出协议 JSON：%q", r.out)
	}
	cursor := events.CursorFilePath(s.e.dataDir, "claude", "e2e-1")
	if _, err := os.Stat(cursor); err != nil {
		t.Fatalf("游标应已创建：%v", err)
	}

	// 走真实写路径：建卡 → 提交待验收 → 人工 accept，产生 accepted 事件。
	if res := s.e.newTask("被验收的任务"); res.code != 0 {
		t.Fatalf("建卡失败：%s%s", res.out, res.err)
	}
	s.e.submitForReview("T-001")
	if res := s.e.run("T-001\n", true, false, "accept", "T-001"); res.code != 0 {
		t.Fatalf("验收失败：%s%s", res.out, res.err)
	}
	log := events.OpenLog(s.e.dataDir)
	evs, err := log.ReadAll()
	if err != nil || len(evs) == 0 || evs[0].Type != events.TypeAccepted {
		t.Fatalf("accept 应在写盘锁内产生 accepted 事件：%+v %v", evs, err)
	}

	// UserPromptSubmit：投递验收通知，且只投递一次。
	promptStdin := fmt.Sprintf(`{"hook_event_name":"UserPromptSubmit","session_id":"e2e-1","cwd":%q}`, personal)
	r = s.runCLIStdin(promptStdin, hookArgs...)
	if r.code != 0 || r.err != "" {
		t.Fatalf("hook 投递退出码 %d err=%q", r.code, r.err)
	}
	if !strings.Contains(r.out, "验收通过并归档") || !strings.Contains(r.out, "T-001") {
		t.Errorf("应投递验收通知：%q", r.out)
	}
	if r := s.runCLIStdin(promptStdin, hookArgs...); r.out != "" {
		t.Errorf("同一事件二次调用必须零输出：%q", r.out)
	}

	// 反向：越区 cwd 静默退出 0、零输出、不写 stderr。
	r = s.runCLIStdin(`{"hook_event_name":"SessionStart","session_id":"x","cwd":"/tmp"}`, hookArgs...)
	if r.code != 0 || r.out != "" || r.err != "" {
		t.Errorf("越区必须静默退出 0：%d %q %q", r.code, r.out, r.err)
	}

	// 用法错误：缺 --managed-by → 退出码 2。
	r = s.runCLIStdin(stdin, "hook", "--provider", "claude")
	if r.code != 2 {
		t.Errorf("缺 --managed-by 应退出码 2，得到 %d", r.code)
	}
}

func TestHookE2EAgyProtocol(t *testing.T) {
	s := newSetupE2E(t)
	hookArgs := []string{"hook", "--provider", "agy", "--managed-by", "agentboard", "--event", "SessionStart"}
	stdin := fmt.Sprintf(`{"conversationId":"agy-1","workspacePaths":[%q]}`, s.e.personal)
	r := s.runCLIStdin(stdin, hookArgs...)
	if r.code != 0 || r.err != "" {
		t.Fatalf("agy hook 退出码 %d err=%q", r.code, r.err)
	}
	if !strings.Contains(r.out, "injectSteps") || !strings.Contains(r.out, "systemMessage") {
		t.Errorf("agy 应输出 injectSteps 协议：%q", r.out)
	}
}

func TestHookE2EZcodeProtocol(t *testing.T) {
	s := newSetupE2E(t)
	hookArgs := []string{"hook", "--provider", "zcode", "--managed-by", "agentboard"}
	stdin := fmt.Sprintf(`{"hook_event_name":"SessionStart","session_id":"zcode-1","cwd":%q}`, s.e.personal)
	r := s.runCLIStdin(stdin, hookArgs...)
	if r.code != 0 || r.err != "" {
		t.Fatalf("zcode hook 退出码 %d err=%q", r.code, r.err)
	}
	if !strings.Contains(r.out, "hookSpecificOutput") || !strings.Contains(r.out, "SessionStart") {
		t.Errorf("zcode 应输出 hookSpecificOutput 协议：%q", r.out)
	}
}

func TestEnableE2ERejectsHelperBin(t *testing.T) {
	s := newSetupE2E(t)
	s.seedPlatformDirs(".claude")
	helper := filepath.Join(s.home, "Fake.app", "Contents", "Helpers", "agentboard")
	if err := os.MkdirAll(filepath.Dir(helper), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := s.runCLI("enable", "--bin", mustResolve(t, helper), "--home", s.resolvedHome())
	if r.code == 0 {
		t.Fatalf("Helper 路径必须被拒绝：%s", r.out)
	}
	if !strings.Contains(r.err+r.out, "Helper") {
		t.Errorf("应说明拒绝原因：%s%s", r.out, r.err)
	}
	// 被拒绝后不得写任何配置。
	if s.existsHome(".claude/settings.json") {
		t.Error("被拒绝后不得写任何配置")
	}
}
