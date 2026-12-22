package bar

import (
	"fmt"
	"strings"
	"testing"

	"agentboard/internal/board"
	"agentboard/internal/model"
)

type fakeOps struct {
	tasks  []model.Task
	filter board.Filter
}

func (f *fakeOps) List(fl board.Filter) ([]model.Task, []string, error) {
	f.filter = fl
	var out []model.Task
	for _, t := range f.tasks {
		if fl.Zone != "" && t.Zone != fl.Zone {
			continue
		}
		out = append(out, t)
	}
	return out, nil, nil
}

func task(id string, status model.Status, owner model.Owner, platform string, artifacts int, title string) model.Task {
	t := model.Task{ID: id, Title: title, Status: status, Owner: owner, Platform: platform,
		ProjectDir: "/tmp/proj", Checklist: []model.CheckItem{{Checked: true}, {Checked: false}}}
	for i := 0; i < artifacts; i++ {
		t.Artifacts = append(t.Artifacts, fmt.Sprintf("产物 %d.md", i+1))
	}
	return t
}

func TestBarHead(t *testing.T) {
	cases := []struct {
		name  string
		tasks []model.Task
		want  string
	}{
		{"空看板", nil, "看板 0 | color=" + colorIdle},
		{"只有待开始", []model.Task{task("T-001", model.StatusTodo, model.OwnerUser, "", 0, "x")}, "待开始 1"},
		{"只有进行中", []model.Task{task("T-001", model.StatusDoing, model.OwnerAgent, "Codex", 0, "x")}, "进行中 1"},
		{"有待验收", []model.Task{
			task("T-001", model.StatusDoing, model.OwnerAgent, "Codex", 0, "x"),
			task("T-002", model.StatusReview, model.OwnerUser, "", 1, "y"),
		}, "待验 1 · 进行中 1 | color=" + colorAlert},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Render(&fakeOps{tasks: tc.tasks}, "")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.SplitN(out, "\n", 2)[0]; got != tc.want {
				t.Errorf("顶栏应为 %q，实际 %q", tc.want, got)
			}
		})
	}
}

// 三组与状态机 1:1：任何活跃任务必落入恰好一组，空组整段隐藏。
func TestBarGroups(t *testing.T) {
	f := &fakeOps{tasks: []model.Task{
		task("T-001", model.StatusReview, model.OwnerUser, "", 1, "甲"),
		task("T-002", model.StatusDoing, model.OwnerExtern, "", 0, "乙"),
		task("T-003", model.StatusDoing, model.OwnerAgent, "Codex", 2, "丙"),
		task("T-004", model.StatusTodo, model.OwnerUser, "", 0, "丁"),
	}}
	out, err := Render(f, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"待验收（1）| disabled=true", "进行中（2）| disabled=true", "待开始（1）| disabled=true"} {
		if !strings.Contains(out, want) {
			t.Errorf("应包含组标题 %q：\n%s", want, out)
		}
	}
	// 每个任务一行主操作，待验收任务另有 [收]/[退] 两行。
	if n := strings.Count(out, "terminal=false"); n != len(f.tasks)+2 {
		t.Errorf("应 6 行可点击项（4 任务 + 待验收 2 动作），实际 %d 行：\n%s", n, out)
	}
	for _, want := range []string{
		"[收] 验收通过 T-001 | bash=",
		"param1=accept param2=T-001 param3=--dialog terminal=false",
		"[退] 打回 T-001 | bash=",
		"param1=reject param2=T-001 param3=--dialog terminal=false",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("待验收任务应有处理入口 %q：\n%s", want, out)
		}
	}
	if strings.Contains(out, "验收通过 T-002") || strings.Contains(out, "打回 T-002") || strings.Contains(out, "验收通过 T-004") {
		t.Errorf("非待验收任务不应有验收/打回入口：\n%s", out)
	}
	if !strings.Contains(out, "T-002 乙 · 外部 1/2") {
		t.Errorf("进行中+外部的任务不能丢，且应标外部：\n%s", out)
	}
	if !strings.Contains(out, "T-003 丙 · Codex 1/2") {
		t.Errorf("有平台时归属应显示平台且带进度：\n%s", out)
	}
	if f.filter.Zone != "" {
		t.Errorf("zone 为空应统计全部分区：%v", f.filter)
	}
	// 只有一个待验收时，进行中/待开始两组不出现。
	out, err = Render(&fakeOps{tasks: f.tasks[:1]}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "进行中（") || strings.Contains(out, "待开始（") {
		t.Errorf("空组应隐藏：\n%s", out)
	}
}

// 标题里的竖线、换行、制表符、-- 开头与超长都不能破坏 SwiftBar 行结构。
func TestBarSanitize(t *testing.T) {
	long := strings.Repeat("长", 50)
	f := &fakeOps{tasks: []model.Task{
		task("T-001", model.StatusReview, model.OwnerUser, "", 1, "a|b\nc\td"+long),
		task("T-002", model.StatusTodo, model.OwnerUser, "", 0, "--看起来像分隔线"),
	}}
	out, err := Render(f, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, ln := range strings.Split(out, "\n") {
		if !strings.HasPrefix(ln, "[开] ") && !strings.HasPrefix(ln, "[复] ") {
			continue
		}
		i := strings.Index(ln, " | ")
		if i < 0 {
			t.Fatalf("每行都应有参数段：%q", ln)
		}
		text := ln[:i]
		if strings.Count(text, "|") != 0 {
			t.Errorf("正文里的竖线应换成全角：%q", text)
		}
		if strings.ContainsAny(text, "\n\t") {
			t.Errorf("正文不应有换行或制表符：%q", text)
		}
		// 36 字上限约束的是标题本身；编号、归属与进度另算。
		rest := strings.TrimPrefix(text, "[开] T-001 ")
		if title := strings.SplitN(rest, " · ", 2)[0]; len([]rune(title)) > 36 {
			t.Errorf("标题超长未截断：%d 字 %q", len([]rune(title)), title)
		}
	}
	if !strings.Contains(out, "[复] T-002 --看起来像分隔线") {
		t.Errorf("以 -- 开头的标题应有固定前缀挡住：\n%s", out)
	}
}

// 行内参数只含子命令与编号，不含任何路径或中文；二进制按需加引号。
func TestBarParams(t *testing.T) {
	f := &fakeOps{tasks: []model.Task{
		task("T-001", model.StatusReview, model.OwnerUser, "", 1, "甲"),
		task("T-002", model.StatusTodo, model.OwnerUser, "", 0, "乙"),
	}}
	out, err := Render(f, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "bash=") || !strings.Contains(out, " param1=open param2=T-001 param3=1 terminal=false") {
		t.Errorf("[开] 行应调用 open <ID> 1：\n%s", out)
	}
	if !strings.Contains(out, "param1=brief param2=T-002 param3=--copy terminal=false") {
		t.Errorf("[复] 行应调用 brief <ID> --copy：\n%s", out)
	}
}

func TestQuoteParam(t *testing.T) {
	if got, ok := quoteParam("/bin/agentboard"); !ok || got != "/bin/agentboard" {
		t.Errorf("普通路径原样：got=%q ok=%v", got, ok)
	}
	if got, ok := quoteParam("/opt/my tools/agentboard"); !ok || got != `"/opt/my tools/agentboard"` {
		t.Errorf("含空格应整体加双引号：got=%q ok=%v", got, ok)
	}
	for _, bad := range []string{`/a"b`, "/a'b", `/a\b`, "a|b", "a\tb", "a\nb", "", "a\x01b"} {
		if _, ok := quoteParam(bad); ok {
			t.Errorf("含不安全字符的路径应拒绝：%q", bad)
		}
	}
}

// 二进制路径不可用时整体报错，由插件脚本兜底显示，不输出坏语法。
func TestRenderRejectsBadBinary(t *testing.T) {
	orig := execPath
	execPath = func() (string, error) { return `/bad"path/agentboard`, nil }
	t.Cleanup(func() { execPath = orig })
	if _, err := Render(&fakeOps{}, ""); err == nil {
		t.Fatal("非法二进制路径应报错")
	}
}
