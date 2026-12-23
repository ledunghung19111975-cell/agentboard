package main

import (
	"strings"
	"testing"
)

func TestMainCommandsAndRelay(t *testing.T) {
	e := setupCLI(t)
	ok := func(args ...string) string {
		t.Helper()
		r := e.run("T-001\n", true, false, args...)
		if r.code != 0 {
			t.Fatal(r, args)
		}
		return r.out
	}
	ok("main", "new", "--title", "迭代", "--dir", e.personal)
	ok("main", "edit", "1", "--title", "新主线")
	ok("new", "--title", "起步", "--dir", e.personal, "--main", "1", "--check", "一", "--check", "二")
	for _, cmd := range []string{"brief", "show"} {
		if out := ok(cmd, "1"); !strings.Contains(out, "所属主线：M-001 · 新主线") {
			t.Fatal(out)
		}
	}
	e.submitForReview("T-001")
	for _, flags := range [][]string{{"--next-status", "todo"}, {"--next-owner", "用户"}, {"--next-main", "none"}, {"--dialog", "--next-title", "不可用"}, {"--next-title", " "}, {"--next-title", "继续", "--next-status", "doing"}} {
		if r := e.run("T-001\n", true, false, append([]string{"accept", "1"}, flags...)...); r.code != 2 || !strings.HasSuffix(r.err, "\n") {
			t.Fatal(r)
		}
	}
	out := ok("accept", "1", "--next-title", "下一棒", "--next-status", "paused", "--next-owner", "外部")
	summary, prompt := strings.Index(out, "下一步将创建「下一棒」"), strings.Index(out, "输入任务编号")
	if !strings.Contains(out, "已派生下一步 T-002") || summary < 0 || prompt < 0 || summary >= prompt {
		t.Fatal(out)
	}
	if out := ok("main", "show", "1"); !strings.Contains(out, "下一棒") {
		t.Fatal(out)
	}
	ok("main", "finish", "1")
	if out := ok("main", "ls", "--all"); !strings.Contains(out, "已完成") {
		t.Fatal(out)
	}
	ok("main", "reopen", "1")
}
