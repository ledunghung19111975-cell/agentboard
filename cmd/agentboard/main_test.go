package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentboard/internal/board"
	"agentboard/internal/model"
	"agentboard/internal/native"
	"agentboard/internal/store"
	"agentboard/internal/version"
)

type cliEnv struct {
	t        *testing.T
	root     string
	cfgPath  string
	dataDir  string
	personal string // 分区根，已解析
	sys      *systemCalls
}

// systemCalls 记录命令行发起的系统调用。所有命令行测试默认用它代替真实实现，
// 这样任何用例都不会真的弹出应用或改写剪贴板。
type systemCalls struct {
	copied   []string
	opened   []string
	revealed []string
	// 弹窗确认的桩：默认不确认，避免测试意外通过验收。
	acceptAnswer  bool
	acceptErr     error
	rejectReason  string
	rejectOK      bool
	rejectErr     error
	acceptDialogs []string
	rejectDialogs []string
}

func fakeSystem(t *testing.T) *systemCalls {
	t.Helper()
	c := &systemCalls{}
	copyToClipboard = func(text string) error { c.copied = append(c.copied, text); return nil }
	openFile = func(path string) error { c.opened = append(c.opened, path); return nil }
	revealFile = func(path string) error { c.revealed = append(c.revealed, path); return nil }
	confirmAcceptDialog = func(id, title string) (bool, error) {
		c.acceptDialogs = append(c.acceptDialogs, id+" "+title)
		return c.acceptAnswer, c.acceptErr
	}
	promptRejectDialog = func(id, title string) (string, bool, error) {
		c.rejectDialogs = append(c.rejectDialogs, id+" "+title)
		return c.rejectReason, c.rejectOK, c.rejectErr
	}
	t.Cleanup(func() {
		copyToClipboard, openFile, revealFile = native.Copy, native.Open, native.Reveal
		confirmAcceptDialog, promptRejectDialog = askConfirmDialog, askRejectDialog
	})
	return c
}

func setupCLI(t *testing.T) *cliEnv {
	t.Helper()
	// 回退到默认配置时，数据目录跟着 XDG_DATA_HOME 走。指到临时目录，测试才不会去真实主目录建目录、抢锁。
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	e := &cliEnv{t: t}
	e.sys = fakeSystem(t)
	root := t.TempDir()
	dir := filepath.Join(root, "personal")
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	personal, err := model.ResolvePath(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.root, e.dataDir, e.personal = root, filepath.Join(root, "data"), personal
	e.cfgPath = filepath.Join(root, "config.toml")
	body := "data_dir = '" + e.dataDir + "'\n\n[[zones]]\nname = \"personal\"\nallow_roots = ['" + personal + "']\n"
	if err := os.WriteFile(e.cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(personal, "docs", "报告 最终.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

type result struct {
	code int
	out  string
	err  string
}

// run 以标准输入为管道执行一条命令；useRealTTY 为 true 时用真实终端探测而不是指定结果。
func (e *cliEnv) run(input string, isTTY bool, useRealTTY bool, args ...string) result {
	e.t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := w.WriteString(input); err != nil {
		e.t.Fatal(err)
	}
	w.Close()
	var out, errOut bytes.Buffer
	c := &cli{out: &out, errW: &errOut, in: r}
	if !useRealTTY {
		c.isTTY = func() bool { return isTTY }
	}
	code := run(append([]string{"--config", e.cfgPath}, args...), c)
	return result{code: code, out: out.String(), err: errOut.String()}
}

func (e *cliEnv) newTask(title string) result {
	e.t.Helper()
	return e.run("", false, false, "new", "--title", title, "--dir", e.personal,
		"--check", "条款一", "--check", "条款二", "--check", "条款三", "--goal", "目标正文")
}

// submitForReview 让任务走到待验收：相当于 Agent 领单、提交。
func (e *cliEnv) submitForReview(id string) {
	e.t.Helper()
	b, err := (&cli{}).openBoard(globalOpts{config: e.cfgPath})
	if err != nil {
		e.t.Fatal(err)
	}
	zone, err := b.Zone("personal")
	if err != nil {
		e.t.Fatal(err)
	}
	s := b.Scope(zone, e.personal)
	if _, err := s.Upsert(board.UpsertInput{TaskID: id, Platform: "Codex", CheckItems: []string{"1", "2"},
		AddArtifacts: []string{"docs/报告 最终.md"}}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := s.SubmitReview(board.SubmitInput{TaskID: id, Platform: "Codex", Summary: "完成全部用例", Verification: "跑了回归"}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *cliEnv) read(rel string) (string, error) {
	return readFile(filepath.Join(e.dataDir, rel))
}

func readFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	return string(data), err
}

// 验收 ⑤：accept 拒绝非 TTY 管道，任务保持原样。
func TestAcceptRefusesNonTTY(t *testing.T) {
	e := setupCLI(t)
	if res := e.newTask("待验收的任务"); res.code != 0 {
		t.Fatalf("建卡失败：%d %s", res.code, res.err)
	}
	e.submitForReview("T-001")

	cases := []struct {
		name       string
		input      string
		useRealTTY bool
	}{
		{"管道里送入正确编号", "T-001\n", false},
		{"空管道", "", false},
		{"真实终端探测：管道不是终端", "T-001\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := e.run(tc.input, false, tc.useRealTTY, "accept", "T-001")
			if res.code != 1 || !strings.Contains(res.err, "交互式终端") {
				t.Errorf("应被拒绝并说明原因，实际 exit=%d stderr=%q", res.code, res.err)
			}
			if strings.Contains(res.out, "已验收通过") {
				t.Errorf("不应出现验收通过的输出：%q", res.out)
			}
			if body, err := e.read("tasks/T-001.md"); err != nil || !strings.Contains(body, "status: 待验收") {
				t.Errorf("任务应原样留在 tasks/：%v\n%s", err, body)
			}
			if _, err := os.Stat(filepath.Join(e.dataDir, store.DirArchiveDone, "T-001.md")); !os.IsNotExist(err) {
				t.Error("不应产生归档")
			}
		})
	}
	// 重定向自 /dev/null：它是字符设备但不是终端，同样拒绝。
	res := e.run("", true, true, "accept", "T-001")
	if res.code != 1 {
		t.Errorf("/dev/null 重定向应被拒绝，实际 exit=%d", res.code)
	}
}

// 验收 ⑤：交互输对任务编号后原子归档。
func TestAcceptInTTY(t *testing.T) {
	t.Run("输对编号后归档", func(t *testing.T) {
		e := setupCLI(t)
		e.newTask("待验收的任务")
		e.submitForReview("T-001")
		res := e.run("T-001\n", true, false, "accept", "T-001")
		if res.code != 0 || !strings.Contains(res.out, "已验收通过") {
			t.Fatalf("应验收通过：exit=%d out=%q err=%q", res.code, res.out, res.err)
		}
		// 确认前应把任务全文打出来供人核对。
		for _, want := range []string{"T-001  待验收的任务", "[x] 条款一", "1. docs/报告 最终.md", "确认验收通过"} {
			if !strings.Contains(res.out, want) {
				t.Errorf("输出缺少 %q：\n%s", want, res.out)
			}
		}
		if _, err := os.Stat(filepath.Join(e.dataDir, store.DirTasks, "T-001.md")); !os.IsNotExist(err) {
			t.Error("归档后 tasks/ 不应再留原文件")
		}
		body, err := e.read("archive/done/T-001.md")
		if err != nil || !strings.Contains(body, "status: 已完成") || !strings.Contains(body, "[用户 验收通过]") {
			t.Errorf("归档内容不符：%v\n%s", err, body)
		}
		if !strings.Contains(res.out, filepath.Join(store.DirArchiveDone, "T-001.md")) {
			t.Errorf("应告知归档位置：%s", res.out)
		}
		// 再验收一次：任务已不在活跃区。
		if again := e.run("T-001\n", true, false, "accept", "T-001"); again.code != 1 {
			t.Errorf("重复验收应失败，实际 exit=%d", again.code)
		}
	})
	t.Run("编号输错则取消", func(t *testing.T) {
		e := setupCLI(t)
		e.newTask("待验收的任务")
		e.submitForReview("T-001")
		for _, input := range []string{"T-002\n", "t-001\n", "T-001 多打了字\n", "是\n"} {
			res := e.run(input, true, false, "accept", "T-001")
			if res.code != 0 || !strings.Contains(res.out, "已取消") {
				t.Errorf("输入 %q 应取消：exit=%d out=%q err=%q", input, res.code, res.out, res.err)
			}
			if body, err := e.read("tasks/T-001.md"); err != nil || !strings.Contains(body, "status: 待验收") {
				t.Errorf("取消后任务应原样：%v", err)
			}
		}
	})
	t.Run("没有读到输入", func(t *testing.T) {
		e := setupCLI(t)
		e.newTask("待验收的任务")
		e.submitForReview("T-001")
		res := e.run("", true, false, "accept", "T-001")
		if res.code != 1 || !strings.Contains(res.err, "没有读到确认输入") {
			t.Errorf("应失败并取消：exit=%d err=%q", res.code, res.err)
		}
		if _, err := os.Stat(filepath.Join(e.dataDir, store.DirTasks, "T-001.md")); err != nil {
			t.Error("任务应原样保留")
		}
	})
	t.Run("不是待验收的任务直接拒绝，不进入确认", func(t *testing.T) {
		e := setupCLI(t)
		e.newTask("还没做完的任务")
		res := e.run("T-001\n", true, false, "accept", "T-001")
		if res.code != 1 || !strings.Contains(res.err, "只有「待验收」的任务可以验收通过") || strings.Contains(res.out, "确认验收通过") {
			t.Errorf("应直接拒绝：exit=%d out=%q err=%q", res.code, res.out, res.err)
		}
	})
	t.Run("任务不存在", func(t *testing.T) {
		e := setupCLI(t)
		if res := e.run("T-001\n", true, false, "accept", "T-009"); res.code != 1 || !strings.Contains(res.err, "不存在") {
			t.Errorf("应报不存在：exit=%d err=%q", res.code, res.err)
		}
		if res := e.run("T-001\n", true, false, "accept", "乱写"); res.code != 1 || !strings.Contains(res.err, "T-001") {
			t.Errorf("应提示编号格式：exit=%d err=%q", res.code, res.err)
		}
	})
}

func TestCommandLifecycle(t *testing.T) {
	e := setupCLI(t)
	if res := e.newTask("补齐离线回归评测"); res.code != 0 || !strings.Contains(res.out, "已建卡 T-001") || !strings.Contains(res.out, "agentboard brief T-001 --copy") {
		t.Fatalf("建卡失败：%+v", res)
	}
	res := e.run("", false, false, "ls")
	for _, want := range []string{"T-001", "待开始", "用户", "0/3", "补齐离线回归评测"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("ls 缺少 %q：\n%s", want, res.out)
		}
	}
	res = e.run("", false, false, "show", "T-001")
	for _, want := range []string{"目标正文", "1. [ ] 条款一", "3. [ ] 条款三", "（无）"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("show 缺少 %q：\n%s", want, res.out)
		}
	}
	res = e.run("", false, false, "brief", "t1")
	for _, want := range []string{"【任务书】T-001 补齐离线回归评测", "项目目录：" + e.personal, "1. [ ] 条款一", "task_submit_review"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("brief 缺少 %q：\n%s", want, res.out)
		}
	}

	// 待开始不能打回；先让 Agent 领单并提交。
	if res := e.run("", false, false, "reject", "T-001", "原因"); res.code != 1 {
		t.Errorf("待开始的任务不应能打回：%+v", res)
	}
	e.submitForReview("T-001")

	res = e.run("", false, false, "reject", "T-001", "核心指标还没抽查")
	if res.code != 0 || !strings.Contains(res.out, "已打回 T-001") {
		t.Errorf("打回失败：%+v", res)
	}
	if body, _ := e.read("tasks/T-001.md"); !strings.Contains(body, "status: 进行中") || !strings.Contains(body, "[用户 打回] 原因：核心指标还没抽查") {
		t.Errorf("打回后文件不符：\n%s", body)
	}
	if res := e.run("", false, false, "reject", "T-001", ""); res.code != 1 {
		t.Errorf("空原因应失败：%+v", res)
	}

	res = e.run("", false, false, "pause", "T-001", "等联调环境", "环境恢复后")
	if res.code != 0 || !strings.Contains(res.out, "agentboard resume T-001") {
		t.Errorf("暂停失败：%+v", res)
	}
	if res := e.run("", false, false, "ls"); strings.Contains(res.out, "T-001") {
		t.Errorf("默认列表不应包含已暂停任务：\n%s", res.out)
	}
	if res := e.run("", false, false, "ls", "--paused"); !strings.Contains(res.out, "已暂停") {
		t.Errorf("--paused 应列出已暂停任务：\n%s", res.out)
	}
	if res := e.run("", false, false, "reject", "T-001", "原因"); res.code != 1 {
		t.Errorf("已暂停的任务不应能打回：%+v", res)
	}

	res = e.run("", false, false, "resume", "T-001")
	if res.code != 0 || !strings.Contains(res.out, "已恢复 T-001") {
		t.Errorf("恢复失败：%+v", res)
	}
	if body, _ := e.read("tasks/T-001.md"); !strings.Contains(body, "status: 进行中") {
		t.Errorf("恢复后文件不符：\n%s", body)
	}

	res = e.run("", false, false, "void", "T-002")
	if res.code != 1 {
		t.Errorf("作废不存在的任务应失败：%+v", res)
	}
	e.newTask("误建的卡")
	res = e.run("", false, false, "void", "T-002", "重复建的")
	if res.code != 0 || !strings.Contains(res.out, "编号不回收") {
		t.Errorf("作废失败：%+v", res)
	}
	if body, _ := e.read("archive/done/T-002.md"); !strings.Contains(body, "voided: true") || !strings.Contains(body, "重复建的") {
		t.Errorf("作废归档不符：\n%s", body)
	}
	res = e.run("", false, false, "ls")
	if strings.Contains(res.out, "T-002") {
		t.Errorf("作废后不应再列出：\n%s", res.out)
	}
}

func TestNewDefaultsToCurrentDir(t *testing.T) {
	e := setupCLI(t)
	// 切到项目目录的子目录：--dir 省略时取当前目录，--zone 省略时按目录定区。
	sub := filepath.Join(e.personal, "子项目")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	res := e.run("", false, false, "new", "--title", "当前目录的任务", "--check", "a", "--check", "b", "--owner", "外部")
	if res.code != 0 {
		t.Fatalf("建卡失败：%+v", res)
	}
	body, _ := e.read("tasks/T-001.md")
	resolved, _ := model.ResolvePath(sub)
	if !strings.Contains(body, "project_dir: "+resolved) || !strings.Contains(body, "owner: 外部") {
		t.Errorf("应以当前目录为项目目录并保留外部责任方：\n%s", body)
	}
}

func TestOpenValidation(t *testing.T) {
	e := setupCLI(t)
	e.newTask("带产物的任务")
	if err := os.MkdirAll(filepath.Join(e.dataDir, store.DirTasks), 0o700); err != nil {
		t.Fatal(err)
	}
	body, _ := e.read("tasks/T-001.md")
	body = strings.Replace(body, "created:", "artifacts:\n    - docs/报告 最终.md\n    - docs/不存在.md\ncreated:", 1)
	if err := os.WriteFile(filepath.Join(e.dataDir, store.DirTasks, "T-001.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		wantMsg  string
	}{
		{"序号超出范围", []string{"open", "T-001", "3"}, 1, "只有 2 个产物"},
		{"序号不是正整数", []string{"open", "T-001", "0"}, 2, "用法"},
		{"产物已不存在", []string{"open", "T-001", "2"}, 1, "产物不存在"},
		{"任务不存在", []string{"open", "T-009"}, 1, "不存在"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := e.run("", false, false, tc.args...)
			if res.code != tc.wantCode || !strings.Contains(res.err, tc.wantMsg) {
				t.Errorf("想要 exit=%d 且含 %q，实际 exit=%d err=%q", tc.wantCode, tc.wantMsg, res.code, res.err)
			}
		})
	}
}

func TestUsageAndExitCodes(t *testing.T) {
	e := setupCLI(t)
	cases := []struct {
		name string
		args []string
		code int
		out  string
	}{
		{"没有命令", nil, 2, "agentboard <命令>"},
		{"未知命令", []string{"nope"}, 2, "未知命令"},
		{"version", []string{"version"}, 0, "agentboard " + version.Version},
		{"--version", []string{"--version"}, 0, "agentboard " + version.Version},
		{"help", []string{"help"}, 0, "四列终端看板"},
		{"version 写在全局参数之后", []string{"--config", e.cfgPath, "version"}, 0, "agentboard " + version.Version},
		{"--help 写在最前面", []string{"--help"}, 0, "四列终端看板"},
		{"new 缺标题", []string{"new"}, 2, "用法：agentboard new"},
		{"new 清单不足", []string{"new", "--title", "x", "--check", "a"}, 1, "2~5"},
		{"show 缺编号", []string{"show"}, 2, "用法：agentboard show"},
		{"reject 缺原因", []string{"reject", "T-001"}, 2, "用法：agentboard reject"},
		{"pause 缺恢复条件", []string{"pause", "T-001", "原因"}, 2, "恢复条件"},
		{"ui 多余参数", []string{"ui", "x"}, 2, "用法：agentboard ui"},
		{"mcp 没指定模式", []string{"mcp"}, 2, "--zone <分区名>"},
		{"mcp 同时指定两种模式", []string{"mcp", "--zone", "personal", "--auto-zone"}, 2, "只能"},
		{"mcp 未配置的分区", []string{"mcp", "--zone", "nope"}, 1, "未配置分区"},
		{"未知全局参数", []string{"--nope", "ls"}, 2, ""},
		{"配置文件不存在时回退默认值", []string{"--config", e.cfgPath + ".nope", "ls"}, 0, "没有符合条件"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := e.run("", false, false, tc.args...)
			if res.code != tc.code {
				t.Errorf("想要 exit=%d，实际 %d：out=%q err=%q", tc.code, res.code, res.out, res.err)
			}
			if tc.out != "" && !strings.Contains(res.out+res.err, tc.out) {
				t.Errorf("输出应包含 %q：out=%q err=%q", tc.out, res.out, res.err)
			}
		})
	}
	t.Run("配置文件存在但非法时不回退默认值", func(t *testing.T) {
		bad := filepath.Join(e.root, "bad.toml")
		if err := os.WriteFile(bad, []byte("unknown_key = 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		res := e.run("", false, false, "--config", bad, "ls")
		if res.code != 1 || !strings.Contains(res.err, "未知配置项") {
			t.Errorf("应加载失败而不是用默认配置继续：exit=%d err=%q", res.code, res.err)
		}
	})
	t.Run("数据目录可用 --data-dir 覆盖", func(t *testing.T) {
		other := filepath.Join(e.root, "另一数据目录")
		res := e.run("", false, false, "--data-dir", other, "new", "--title", "换个地方", "--dir", e.personal, "--check", "a", "--check", "b")
		if res.code != 0 {
			t.Fatalf("建卡失败：%+v", res)
		}
		if _, err := os.Stat(filepath.Join(other, store.DirTasks, "T-001.md")); err != nil {
			t.Errorf("任务应落在 --data-dir 指定的目录：%v", err)
		}
		if _, err := os.Stat(filepath.Join(e.dataDir, store.DirTasks, "T-001.md")); err == nil {
			t.Error("配置里的数据目录不应被写入")
		}
	})
}

// 参数可以写在位置参数的前后：工具自己给出的提示都是 agentboard brief T-001 --copy 这种顺序，
// 标准库的参数解析却会在这里停下并报用法错误。
func TestFlagsAfterPositionalArgs(t *testing.T) {
	e := setupCLI(t)
	if res := e.newTask("参数顺序"); res.code != 0 {
		t.Fatalf("建卡失败：%+v", res)
	}
	if res := e.run("", false, false, "new", "--title", "参数穿插", "--check", "条款一", "--dir", e.personal, "--check", "条款二"); res.code != 0 ||
		!strings.Contains(res.out, "已建卡 T-002") {
		t.Errorf("参数按任意顺序都应可用：%+v", res)
	}
	artifact := filepath.Join(e.personal, "docs", "报告 最终.md")
	if res := e.run("", false, false, "start", "T-002"); res.code != 0 {
		t.Fatalf("开工失败：%+v", res)
	}
	if res := e.run("", false, false, "submit", "T-002", "做完了", "跑了测试", "--artifact", "docs/报告 最终.md"); res.code != 0 {
		t.Fatalf("提交失败：%+v", res)
	}

	cases := []struct {
		args []string
		want string // 期望的系统调用：copied / opened / revealed
	}{
		{[]string{"brief", "T-001", "--copy"}, "copied"},
		{[]string{"brief", "--copy", "T-001"}, "copied"},
		{[]string{"brief", "--copy=true", "T-001"}, "copied"},
		{[]string{"open", "T-002", "--reveal"}, "revealed"},
		{[]string{"open", "--reveal", "T-002"}, "revealed"},
		{[]string{"open", "T-002", "1", "--reveal"}, "revealed"},
		{[]string{"open", "T-002"}, "opened"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			e.sys.copied, e.sys.opened, e.sys.revealed = nil, nil, nil
			res := e.run("", false, false, tc.args...)
			got := map[string][]string{"copied": e.sys.copied, "opened": e.sys.opened, "revealed": e.sys.revealed}[tc.want]
			if res.code != 0 || len(got) != 1 {
				t.Fatalf("应恰好触发一次 %s：exit=%d err=%q out=%q 调用=%q", tc.want, res.code, res.err, res.out, got)
			}
			if tc.want == "copied" && !strings.Contains(got[0], "【任务书】T-001") {
				t.Errorf("应复制 T-001 的任务书：%q", got[0])
			}
			if tc.want != "copied" && got[0] != artifact {
				t.Errorf("应传入解析后的完整路径：%q", got[0])
			}
			if n := len(e.sys.copied) + len(e.sys.opened) + len(e.sys.revealed); n != 1 {
				t.Errorf("不应触发别的系统调用：%+v", e.sys)
			}
		})
	}

	// 没有参数开关的命令同样认 "--"：以 "-" 开头的原因要这样传。
	if res := e.run("", false, false, "reject", "T-002", "--", "-开头的原因"); res.code != 0 {
		t.Errorf("\"--\" 写在中间应可用：%+v", res)
	}
	if body, _ := e.read("tasks/T-002.md"); !strings.Contains(body, "-开头的原因") {
		t.Errorf("打回原因应原样落盘：\n%s", body)
	}
	// 值以 "-" 开头时属于前一个参数；"--" 之后一律是位置参数；不认识的参数仍是用法错误。
	if res := e.run("", false, false, "new", "--title", "-开头的标题", "--dir", e.personal, "--check", "a", "--check", "b"); res.code != 0 ||
		!strings.Contains(res.out, "已建卡 T-003") {
		t.Errorf("以 - 开头的值应正常接受：%+v", res)
	}
	if res := e.run("", false, false, "show", "--", "T-003"); res.code != 0 || !strings.Contains(res.out, "-开头的标题") {
		t.Errorf("\"--\" 之后应按位置参数处理：%+v", res)
	}
	for _, args := range [][]string{
		{"brief", "T-001", "--nope"}, {"new", "--title"}, {"open", "T-002", "--reveal", "多余"},
	} {
		if res := e.run("", false, false, args...); res.code != 2 {
			t.Errorf("%v 应为用法错误，实际 exit=%d：%s", args, res.code, res.out)
		}
	}
}

// 人自己执行的任务用 start 与 submit 走到待验收。
func TestHumanStartAndSubmitCommands(t *testing.T) {
	e := setupCLI(t)
	e.newTask("自己做的活")

	if res := e.run("", false, false, "submit", "T-001", "做完了", "跑了测试"); res.code != 1 || !strings.Contains(res.err, "尚未开工") {
		t.Errorf("没开工不应能提交：%+v", res)
	}
	res := e.run("", false, false, "start", "T-001", "--next", "先搭环境")
	if res.code != 0 || !strings.Contains(res.out, "已开工 T-001") {
		t.Fatalf("开工失败：%+v", res)
	}
	if body, _ := e.read("tasks/T-001.md"); !strings.Contains(body, "status: 进行中") || !strings.Contains(body, "owner: 用户") ||
		!strings.Contains(body, "next: 先搭环境") || !strings.Contains(body, "[用户 开工]") {
		t.Errorf("开工后文件不符：\n%s", body)
	}
	if res := e.run("", false, false, "start", "T-001"); res.code != 1 {
		t.Errorf("已开工的任务不应再开工：%+v", res)
	}

	res = e.run("", false, false, "submit", "T-001", "做完了", "跑了测试", "--artifact", "docs/报告 最终.md")
	if res.code != 0 || !strings.Contains(res.out, "已提交待验收 T-001") {
		t.Fatalf("提交失败：%+v", res)
	}
	if body, _ := e.read("tasks/T-001.md"); !strings.Contains(body, "status: 待验收") || !strings.Contains(body, "owner: 用户") ||
		!strings.Contains(body, "docs/报告 最终.md") || !strings.Contains(body, "[用户 提交待验收] 做完了；验证：跑了测试") {
		t.Errorf("提交后文件不符：\n%s", body)
	}
	for _, args := range [][]string{
		{"submit", "T-001", "只有一项"}, {"submit", "T-001", "", "跑了测试"}, {"start"}, {"start", "T-001", "--nope"},
		{"submit", "T-001", "补了", "同上", "--artifact", "docs/没有这个.md"},
	} {
		if res := e.run("", false, false, args...); res.code < 1 {
			t.Errorf("%v 应失败，实际 exit=%d：%s", args, res.code, res.out)
		}
	}

	e.newTask("派出去的活")
	res = e.run("", false, false, "start", "--platform", "codex", "T-002")
	if res.code != 0 || !strings.Contains(res.out, "已派给 Codex") || !strings.Contains(res.out, "agentboard brief T-002 --copy") {
		t.Errorf("指定平台开工应提示同步任务书：%+v", res)
	}
	if body, _ := e.read("tasks/T-002.md"); !strings.Contains(body, "owner: Agent") || !strings.Contains(body, "platform: Codex") {
		t.Errorf("派单后文件不符：\n%s", body)
	}
}

// 配置文件不存在时会回退默认配置，数据目录跟着默认值走。测试里这个默认值必须落在临时目录：
// 否则每跑一次测试，就去真实主目录里建目录、抢真实数据目录的锁。
func TestDefaultConfigUsesTempDataDir(t *testing.T) {
	e := setupCLI(t)
	xdg := os.Getenv("XDG_DATA_HOME")
	if xdg == "" {
		t.Fatal("测试没有把 XDG_DATA_HOME 指到临时目录，回退默认配置时会碰真实主目录")
	}
	res := e.run("", false, false, "--config", e.cfgPath+".nope", "ls")
	if res.code != 0 {
		t.Fatalf("回退默认配置后 ls 应成功：exit=%d out=%q err=%q", res.code, res.out, res.err)
	}
	if _, err := os.Stat(filepath.Join(xdg, "agentboard", "tasks")); err != nil {
		t.Fatalf("默认数据目录应建在测试指定的 XDG_DATA_HOME 下：%v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if xdg == filepath.Join(home, ".local", "share") {
		t.Fatalf("XDG_DATA_HOME 指到了真实主目录的默认位置：%s", xdg)
	}
}

func TestBarCommand(t *testing.T) {
	e := setupCLI(t)
	e.newTask("菜单栏任务")
	res := e.run("", false, false, "bar")
	if res.code != 0 || !strings.Contains(res.out, "待开始 1") {
		t.Fatalf("bar 应输出待开始计数：exit=%d out=%q err=%q", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "[复] T-001 ") || !strings.Contains(res.out, "param1=brief param2=T-001 param3=--copy terminal=false") {
		t.Errorf("无产物任务应是 [复] 行：\n%s", res.out)
	}
	if !strings.Contains(res.out, "待开始（1）| disabled=true") || !strings.Contains(res.out, "立即刷新 | refresh=true") {
		t.Errorf("应有组标题与固定区：\n%s", res.out)
	}
	if res := e.run("", false, false, "bar", "--zone", "nope"); res.code != 1 {
		t.Errorf("未知分区应退出码 1：exit=%d err=%q", res.code, res.err)
	}
	if res := e.run("", false, false, "bar", "多余"); res.code != 2 {
		t.Errorf("多余位置参数应退出码 2：exit=%d", res.code)
	}
	// 提交待验收后，顶栏计数切到「待验」，该行变成 [开]。
	body, _ := e.read("tasks/T-001.md")
	body = strings.Replace(body, "created:", "artifacts:\n    - docs/报告 最终.md\ncreated:", 1)
	if err := os.WriteFile(filepath.Join(e.dataDir, store.DirTasks, "T-001.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	e.submitForReview("T-001")
	res = e.run("", false, false, "bar")
	if !strings.Contains(res.out, "待验 1 · 进行中 0 | color=#ff9500") {
		t.Errorf("提交后顶栏应显示待验：\n%s", res.out)
	}
	if !strings.Contains(res.out, "[开] T-001 ") || !strings.Contains(res.out, "param1=open param2=T-001 param3=1 terminal=false") {
		t.Errorf("有产物任务应是 [开] 行：\n%s", res.out)
	}
	if !strings.Contains(res.out, "[收] 验收通过 T-001 | bash=") || !strings.Contains(res.out, "param1=accept param2=T-001 param3=--dialog terminal=false") {
		t.Errorf("待验收任务应有 [收] 行：\n%s", res.out)
	}
	if !strings.Contains(res.out, "[退] 打回 T-001 | bash=") || !strings.Contains(res.out, "param1=reject param2=T-001 param3=--dialog terminal=false") {
		t.Errorf("待验收任务应有 [退] 行：\n%s", res.out)
	}
}

// 菜单栏（无终端）用 --dialog 走系统弹窗确认：人点确认才生效，取消或原因空都不改任务。
func TestDialogAcceptAndReject(t *testing.T) {
	e := setupCLI(t)
	e.newTask("待验收的任务")
	e.submitForReview("T-001")

	// 取消验收：任务不动。
	e.sys.acceptAnswer = false
	res := e.run("", false, false, "accept", "T-001", "--dialog")
	if res.code != 0 || !strings.Contains(res.out, "已取消") || len(e.sys.acceptDialogs) != 1 {
		t.Fatalf("取消应成功返回且不改任务：exit=%d out=%q dialogs=%v", res.code, res.out, e.sys.acceptDialogs)
	}
	if body, err := e.read("tasks/T-001.md"); err != nil || !strings.Contains(body, "status: 待验收") {
		t.Errorf("取消后任务应原样：%v", err)
	}

	// 确认验收：归档。
	e.sys.acceptAnswer = true
	res = e.run("", false, false, "accept", "T-001", "--dialog")
	if res.code != 0 || !strings.Contains(res.out, "已验收通过") {
		t.Fatalf("确认应验收通过：exit=%d out=%q err=%q", res.code, res.out, res.err)
	}
	if body, err := e.read("archive/done/T-001.md"); err != nil || !strings.Contains(body, "[用户 验收通过]") {
		t.Errorf("应归档：%v\n%s", err, body)
	}

	// 打回：取消不改，确认并有原因才打回。
	e.newTask("第二张待验收")
	e.submitForReview("T-002")
	e.sys.rejectOK = false
	res = e.run("", false, false, "reject", "T-002", "--dialog")
	if res.code != 0 || !strings.Contains(res.out, "已取消") {
		t.Fatalf("取消打回应成功返回：exit=%d out=%q", res.code, res.out)
	}
	if body, err := e.read("tasks/T-002.md"); err != nil || !strings.Contains(body, "status: 待验收") {
		t.Errorf("取消打回后任务应原样：%v", err)
	}
	e.sys.rejectOK = true
	e.sys.rejectReason = ""
	res = e.run("", false, false, "reject", "T-002", "--dialog")
	if res.code != 1 || !strings.Contains(res.err, "不能为空") {
		t.Fatalf("空原因应被拒绝：exit=%d err=%q", res.code, res.err)
	}
	if body, err := e.read("tasks/T-002.md"); err != nil || !strings.Contains(body, "status: 待验收") {
		t.Errorf("空原因后任务应原样：%v", err)
	}
	e.sys.rejectReason = "缺 核心 指标"
	res = e.run("", false, false, "reject", "T-002", "--dialog")
	if res.code != 0 || !strings.Contains(res.out, "已打回 T-002") {
		t.Fatalf("确认打回应成功：exit=%d out=%q err=%q", res.code, res.out, res.err)
	}
	if body, err := e.read("tasks/T-002.md"); err != nil || !strings.Contains(body, "status: 进行中") || !strings.Contains(body, "缺 核心 指标") {
		t.Errorf("打回原因应落盘：%v\n%s", err, body)
	}

	// 没有 --dialog 时，非终端仍拒绝。
	e.newTask("第三张待验收")
	e.submitForReview("T-003")
	if res := e.run("", false, false, "accept", "T-003"); res.code != 1 || !strings.Contains(res.err, "交互式终端") {
		t.Errorf("不带 --dialog 的非终端调用应被拒：exit=%d err=%q", res.code, res.err)
	}
	// --dialog 仍要校验状态与参数。
	if res := e.run("", false, false, "reject", "T-001", "--dialog", "多余"); res.code != 2 {
		t.Errorf("--dialog 不接受多余位置参数：exit=%d", res.code)
	}

	// 弹窗执行失败要报错，不能假装取消。
	e.sys.acceptErr = errors.New("弹出系统确认框失败：boom")
	res = e.run("", false, false, "accept", "T-003", "--dialog")
	if res.code != 1 || !strings.Contains(res.err, "弹出系统确认框失败") {
		t.Errorf("弹窗失败应返回错误：exit=%d err=%q", res.code, res.err)
	}
	if body, err := e.read("tasks/T-003.md"); err != nil || !strings.Contains(body, "status: 待验收") {
		t.Errorf("弹窗失败后任务应原样：%v", err)
	}
	e.sys.acceptErr = nil
	e.sys.rejectErr = errors.New("弹出系统确认框失败：boom")
	if res := e.run("", false, false, "reject", "T-003", "--dialog"); res.code != 1 || !strings.Contains(res.err, "弹出系统确认框失败") {
		t.Errorf("打回弹窗失败应返回错误：exit=%d err=%q", res.code, res.err)
	}
	e.sys.rejectErr = nil

	// 非待验收任务不弹窗，直接拒绝。
	e.newTask("还没提交的任务")
	accepts, rejects := len(e.sys.acceptDialogs), len(e.sys.rejectDialogs)
	if res := e.run("", false, false, "accept", "T-004", "--dialog"); res.code != 1 || !strings.Contains(res.err, "只有「待验收」") {
		t.Errorf("非待验收的 accept 应直接拒绝：exit=%d err=%q", res.code, res.err)
	}
	if res := e.run("", false, false, "reject", "T-004", "--dialog"); res.code != 1 || !strings.Contains(res.err, "只有「待验收」") {
		t.Errorf("非待验收的 reject 应直接拒绝：exit=%d err=%q", res.code, res.err)
	}
	if len(e.sys.acceptDialogs) != accepts || len(e.sys.rejectDialogs) != rejects {
		t.Errorf("非待验收任务不应弹窗：accept=%d reject=%d", len(e.sys.acceptDialogs)-accepts, len(e.sys.rejectDialogs)-rejects)
	}
}
