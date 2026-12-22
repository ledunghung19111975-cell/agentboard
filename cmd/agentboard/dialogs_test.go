package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppleScriptLiteral(t *testing.T) {
	cases := []struct{ in, want string }{
		{`plain`, `"plain"`},
		{`a"b`, `"a\"b"`},
		{`a\b`, `"a\\b"`},
		{`a\"b`, `"a\\\"b"`},
		{"第一行\n第二行\r第三行", `"第一行 第二行 第三行"`},
		{`{}|;`, `"{}|;"`},
	}
	for _, tc := range cases {
		if got := appleScriptLiteral(tc.in); got != tc.want {
			t.Errorf("appleScriptLiteral(%q) = %s，想要 %s", tc.in, got, tc.want)
		}
	}
}

func TestParseRejectDialogOutput(t *testing.T) {
	cases := []struct {
		out     string
		reason  string
		confirm bool
	}{
		{"打回\n缺 核心 指标", "缺 核心 指标", true},
		{"打回\n  前后空格  ", "前后空格", true},
		{"打回\n", "", true},
		{"取消\n", "", false},
		{"cancel", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		reason, ok, err := parseRejectDialogOutput(tc.out)
		if err != nil || reason != tc.reason || ok != tc.confirm {
			t.Errorf("%q → (%q,%v,%v)，想要 (%q,%v)", tc.out, reason, ok, err, tc.reason, tc.confirm)
		}
	}
}

func TestDialogScripts(t *testing.T) {
	origGOOS, origRun := dialogGOOS, runOSA
	t.Cleanup(func() { dialogGOOS, runOSA = origGOOS, origRun })

	dialogGOOS = "linux"
	if _, err := askConfirmDialog("T-001", "标题"); err == nil || !strings.Contains(err.Error(), "仅支持 macOS") {
		t.Fatalf("非 darwin 应报错：%v", err)
	}
	if _, _, err := askRejectDialog("T-001", "标题"); err == nil || !strings.Contains(err.Error(), "仅支持 macOS") {
		t.Fatalf("非 darwin 应报错：%v", err)
	}

	dialogGOOS = "darwin"
	var gotLines []string
	next := "验收通过"
	runOSA = func(lines ...string) (string, error) {
		gotLines = lines
		return next, nil
	}
	ok, err := askConfirmDialog("T-001", "含\"引号\\与换行\n标题")
	if err != nil || !ok {
		t.Fatalf("确认应返回 true：%v %v", ok, err)
	}
	script := strings.Join(gotLines, "\n")
	if !strings.Contains(script, `display dialog "验收通过 T-001「含\"引号\\与换行 标题」？`) {
		t.Errorf("脚本应转义标题并压平换行：\n%s", script)
	}
	if !strings.Contains(script, `buttons {"取消", "验收通过"}`) || !strings.Contains(script, `default button "取消"`) || !strings.Contains(script, "on error number -128") {
		t.Errorf("确认脚本内容不符：\n%s", script)
	}
	next = "取消"
	if ok, err := askConfirmDialog("T-001", "t"); err != nil || ok {
		t.Errorf("点取消应返回 false：%v %v", ok, err)
	}
	next = dialogCancel
	if ok, err := askConfirmDialog("T-001", "t"); err != nil || ok {
		t.Errorf("Esc 应返回 false：%v %v", ok, err)
	}
	runOSA = func(...string) (string, error) { return "", errors.New("boom") }
	if _, err := askConfirmDialog("T-001", "t"); err == nil || !strings.Contains(err.Error(), "弹出系统确认框失败") {
		t.Errorf("osascript 失败应返回错误：%v", err)
	}

	runOSA = func(lines ...string) (string, error) { gotLines = lines; return "打回\n原因", nil }
	reason, ok, err := askRejectDialog("T-002", "标题")
	if err != nil || !ok || reason != "原因" {
		t.Fatalf("打回应解析出原因：%q %v %v", reason, ok, err)
	}
	script = strings.Join(gotLines, "\n")
	if !strings.Contains(script, `default answer ""`) || !strings.Contains(script, `buttons {"取消", "打回"}`) || !strings.Contains(script, `default button "打回"`) {
		t.Errorf("打回脚本内容不符：\n%s", script)
	}
}

// runOSAScript 用 PATH 里的假 osascript 验证参数传递与失败路径，不弹真窗口。
func TestRunOSAScript(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "args.log")
	fake := filepath.Join(dir, "osascript")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$OSA_LOG\"\nif [ -n \"$OSA_FAIL\" ]; then exit 1; fi\nprintf '验收通过\\n'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	origPath := osascriptPath
	if origPath != "/usr/bin/osascript" {
		t.Fatalf("默认 osascript 路径应为 /usr/bin/osascript，实际 %q", origPath)
	}
	osascriptPath = fake
	t.Cleanup(func() { osascriptPath = origPath })
	t.Setenv("OSA_LOG", logPath)
	t.Setenv("OSA_FAIL", "")

	out, err := runOSAScript("try", "return 1", "end try")
	if err != nil || out != "验收通过" {
		t.Fatalf("应返回去掉换行的输出：%q %v", out, err)
	}
	raw, _ := os.ReadFile(logPath)
	if string(raw) != "-e\ntry\n-e\nreturn 1\n-e\nend try\n" {
		t.Errorf("应逐行传 -e：%q", string(raw))
	}
	t.Setenv("OSA_FAIL", "1")
	if _, err := runOSAScript("x"); err == nil {
		t.Error("osascript 非 0 退出应返回错误")
	}
}
