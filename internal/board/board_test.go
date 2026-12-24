package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentboard/internal/config"
	"agentboard/internal/model"
	"agentboard/internal/store"
)

type env struct {
	t        *testing.T
	root     string
	personal string // 个人分区里的项目目录，已解析
	work     string // 工作分区根，已解析
	outside  string // 不属于任何分区，已解析
	b        *Board
}

func setup(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	mkdir := func(parts ...string) string {
		dir := filepath.Join(parts...)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		r, err := model.ResolvePath(dir)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	e := &env{
		t:        t,
		root:     root,
		personal: mkdir(root, "personal", "项目 目录"),
		work:     mkdir(root, "work"),
		outside:  mkdir(root, "outside"),
	}
	b, err := Open(&config.Config{
		DataDir: filepath.Join(root, "data"),
		Zones: model.Zones{
			{Name: "personal", AllowRoots: []string{mkdir(root, "personal")}},
			{Name: "work", AllowRoots: []string{e.work}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.b = b
	return e
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	e, ok := model.AsError(err)
	if !ok || e.Code != code {
		t.Fatalf("想要业务错误 %s，实际 %v", code, err)
	}
}

func (e *env) create(title, projectDir, zone string, owner model.Owner, checklist ...string) *model.Task {
	e.t.Helper()
	task, err := e.b.Create(model.CreateInput{
		Title: title, ProjectDir: projectDir, Zone: zone, Owner: owner,
		Goal: "目标正文", Checklist: checklist,
	})
	if err != nil {
		e.t.Fatalf("建卡 %s 失败: %v", title, err)
	}
	return task
}

func (e *env) zone(name string) *model.Zone {
	e.t.Helper()
	z, err := e.b.Zone(name)
	if err != nil {
		e.t.Fatal(err)
	}
	return z
}

// scope 返回不带 cwd 的分区视图，用于只操作已有任务的用例。
func (e *env) scope(zone string) *Scope {
	return e.b.Scope(e.zone(zone), "")
}

func (e *env) activePath(id string) string {
	return filepath.Join(e.b.DataDir(), store.DirTasks, id+".md")
}

func (e *env) read(rel string) string {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.b.DataDir(), rel))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

func (e *env) sha(id string) string {
	e.t.Helper()
	_, sha, err := e.b.Get(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return sha
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mkdir 建目录并返回其路径。
func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// with 返回 base 的副本并按 mut 修改。
func with[T any](base T, mut func(*T)) T {
	out := base
	mut(&out)
	return out
}

func checked(t *model.Task) int {
	d, _ := t.Progress()
	return d
}

func TestCreateInfersZone(t *testing.T) {
	e := setup(t)
	personal := e.create("个人任务", e.personal, "", "", "条款一", "条款二")
	work := e.create("工作任务", e.work, "work", model.OwnerExtern, "条款一", "条款二")

	if personal.Zone != "personal" || personal.Status != model.StatusTodo || personal.Owner != model.OwnerUser {
		t.Errorf("个人任务字段错误：%s/%s/%s", personal.Zone, personal.Status, personal.Owner)
	}
	if personal.ID != "T-001" || work.ID != "T-002" {
		t.Errorf("编号应连续递增：%s %s", personal.ID, work.ID)
	}
	if work.Owner != model.OwnerExtern {
		t.Errorf("显式指定的责任方应保留：%s", work.Owner)
	}
	if strings.HasPrefix(personal.Created, "0001") || personal.Created == "" {
		t.Errorf("人建卡的日期应为当天：%q", personal.Created)
	}
	body := e.read("tasks/T-001.md")
	if !strings.Contains(body, "title: 个人任务") || !strings.Contains(body, "- [ ] 条款一") || !strings.Contains(body, "目标正文") {
		t.Errorf("落盘内容不符：\n%s", body)
	}
}

func TestCreateRejectsBadDirOrZone(t *testing.T) {
	e := setup(t)
	file := filepath.Join(e.root, "是个文件")
	writeFile(t, file, "x")

	cases := []struct {
		name string
		dir  string
		zone string
		code string
	}{
		{"项目目录不在任何分区", e.outside, "", model.CodeZoneNotFound},
		{"项目目录与指定分区不一致", e.work, "personal", model.CodeZoneDenied},
		{"项目目录是文件不是目录", file, "", model.CodeInvalidField},
		{"项目目录不存在", filepath.Join(e.root, "没有这个目录"), "", model.CodeInvalidField},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.b.Create(model.CreateInput{Title: "x", ProjectDir: tc.dir, Zone: tc.zone, Checklist: []string{"a", "b"}})
			wantCode(t, err, tc.code)
		})
	}
	t.Run("校验失败不占编号", func(t *testing.T) {
		if _, err := e.b.Create(model.CreateInput{Title: "清单不够", ProjectDir: e.personal, Checklist: []string{"只有一条"}}); err == nil {
			t.Fatal("应被拒绝")
		}
		task := e.create("下一张", e.personal, "", "", "条款一", "条款二")
		if task.ID != "T-001" {
			t.Errorf("失败的建卡不应消耗编号，实际 %s", task.ID)
		}
	})
}

func TestHumanLifecycle(t *testing.T) {
	e := setup(t)
	task := e.create("走完整闭环", e.personal, "", "", "条款一", "条款二")

	t.Run("只有待验收能验收通过", func(t *testing.T) {
		wantCode(t, e.b.Accept(task.ID, ""), model.CodeInvalidTransition)
	})
	t.Run("待开始不能打回", func(t *testing.T) {
		wantCode(t, e.b.Reject(task.ID, "", "原因"), model.CodeInvalidTransition)
	})
	t.Run("暂停后移出活跃区", func(t *testing.T) {
		wantCode(t, e.b.Pause(task.ID, "", "等环境", ""), model.CodeMissingField)
		if err := e.b.Pause(task.ID, "", "等联调环境", "环境恢复后"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(e.activePath(task.ID)); !os.IsNotExist(err) {
			t.Error("暂停后不应留在 tasks/")
		}
		body := e.read("archive/paused/" + task.ID + ".md")
		for _, want := range []string{"status: 已暂停", "paused_reason: 等联调环境", "resume_when: 环境恢复后", "[用户 暂停]"} {
			if !strings.Contains(body, want) {
				t.Errorf("暂停归档缺少 %q：\n%s", want, body)
			}
		}
		active, _, err := e.b.List(Filter{})
		if err != nil || len(active) != 0 {
			t.Errorf("默认列表不应包含已暂停任务：%v %v", active, err)
		}
		withPaused, _, _ := e.b.List(Filter{IncludePaused: true})
		if len(withPaused) != 1 || withPaused[0].Status != model.StatusPaused {
			t.Errorf("含暂停的列表应能看到它：%+v", withPaused)
		}
	})
	// 任务已迁入归档，指纹随之改变；之后的操作要带归档文件的指纹。
	pausedSHA := e.sha(task.ID)
	t.Run("暂停前的旧指纹不能恢复", func(t *testing.T) {
		wantCode(t, e.b.Resume(task.ID, "过期指纹"), model.CodeStaleSHA256)
		if _, err := os.Stat(filepath.Join(e.b.DataDir(), store.DirArchivePaused, task.ID+".md")); err != nil {
			t.Error("被拒后归档应原样保留")
		}
	})
	t.Run("原项目目录消失时不能恢复", func(t *testing.T) {
		if err := os.RemoveAll(task.ProjectDir); err != nil {
			t.Fatal(err)
		}
		wantCode(t, e.b.Resume(task.ID, pausedSHA), model.CodeInvalidField)
		if err := os.MkdirAll(task.ProjectDir, 0o755); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("恢复迁回进行中", func(t *testing.T) {
		if err := e.b.Resume(task.ID, pausedSHA); err != nil {
			t.Fatal(err)
		}
		got, _, err := e.b.Get(task.ID)
		if err != nil || got.Status != model.StatusDoing || got.PausedReason != "" {
			t.Errorf("恢复后应为 进行中并清掉暂停字段：%+v %v", got, err)
		}
		if _, err := os.Stat(e.activePath(task.ID)); err != nil {
			t.Error("恢复后应回到 tasks/")
		}
		if _, err := os.Stat(filepath.Join(e.b.DataDir(), store.DirArchivePaused, task.ID+".md")); !os.IsNotExist(err) {
			t.Error("恢复后暂停归档里不应再留副本")
		}
	})
	t.Run("作废进已完成归档", func(t *testing.T) {
		if err := e.b.Void(task.ID, "", "误建卡"); err != nil {
			t.Fatal(err)
		}
		body := e.read("archive/done/" + task.ID + ".md")
		if !strings.Contains(body, "status: 已完成") || !strings.Contains(body, "voided: true") || !strings.Contains(body, "[用户 作废] 误建卡") {
			t.Errorf("作废归档内容不符：\n%s", body)
		}
		wantCode(t, e.b.Accept(task.ID, ""), model.CodeTaskNotFound)
		wantCode(t, e.b.Reject(task.ID, "", "原因"), model.CodeTaskNotFound)
	})
	t.Run("编号不回收", func(t *testing.T) {
		next := e.create("作废之后新建", e.personal, "", "", "条款一", "条款二")
		if next.ID != "T-002" {
			t.Errorf("作废后的编号不应复用，实际 %s", next.ID)
		}
	})
	t.Run("人输入的编号写法会被规范", func(t *testing.T) {
		for _, raw := range []string{" t2 ", "T-2", "t0002"} {
			got, _, err := e.b.Get(raw)
			if err != nil || got.ID != "T-002" {
				t.Errorf("%q 应能定位 T-002：%v %v", raw, got, err)
			}
		}
		_, _, err := e.b.Get("不是编号")
		wantCode(t, err, model.CodeInvalidField)
	})
}

// 人自己执行的任务也要走得完：开工、提交待验收、验收通过。
func TestHumanStartAndSubmit(t *testing.T) {
	e := setup(t)
	writeFile(t, filepath.Join(e.personal, "docs", "报告.md"), "x")
	task := e.create("自己做的活", e.personal, "", "", "条款一", "条款二")

	t.Run("没开工不能提交，提示先开工", func(t *testing.T) {
		err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "x", Verification: "y"})
		wantCode(t, err, model.CodeInvalidTransition)
		if e, _ := model.AsError(err); !strings.Contains(e.Hint, "agentboard start") {
			t.Errorf("应提示人用 start 开工，实际 %q", e.Hint)
		}
	})
	t.Run("开工不带平台，责任方不变", func(t *testing.T) {
		if _, err := e.b.Start(task.ID, "", ProgressInput{NextStep: "先搭环境"}); err != nil {
			t.Fatalf("开工失败：%v", err)
		}
		got, sha, err := e.b.Get(task.ID)
		if err != nil || got.Status != model.StatusDoing || got.Owner != model.OwnerUser || got.Platform != "" || got.Next != "先搭环境" {
			t.Fatalf("开工后字段错误：%+v %v", got, err)
		}
		_, startErr := e.b.Start(task.ID, sha, ProgressInput{})
		wantCode(t, startErr, model.CodeInvalidTransition)
	})
	t.Run("提交时校验指纹与产物", func(t *testing.T) {
		_, sha, _ := e.b.Get(task.ID)
		in := model.SubmitInput{Summary: "做完了", Verification: "跑了测试", Artifacts: []string{"docs/报告.md"}}
		wantCode(t, e.b.Submit(task.ID, "过期指纹", in), model.CodeStaleSHA256)
		wantCode(t, e.b.Submit(task.ID, sha, with(in, func(in *model.SubmitInput) { in.Artifacts = []string{"docs/没有这个.md"} })),
			model.CodeArtifactNotFound)
		if err := e.b.Submit(task.ID, sha, in); err != nil {
			t.Fatalf("提交失败：%v", err)
		}
		got, _, _ := e.b.Get(task.ID)
		if got.Status != model.StatusReview || got.Owner != model.OwnerUser || len(got.Artifacts) != 1 || got.Next != "验收：做完了" {
			t.Errorf("提交后字段错误：%+v", got)
		}
		if last := got.LatestReviewNote(); !strings.Contains(last, "[用户 提交待验收] 做完了；验证：跑了测试") {
			t.Errorf("应以用户名义记录，实际 %q", last)
		}
	})
	t.Run("重复提交幂等追加", func(t *testing.T) {
		if err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "补了文档", Verification: "同上"}); err != nil {
			t.Fatalf("重复提交失败：%v", err)
		}
		got, _, _ := e.b.Get(task.ID)
		if got.Status != model.StatusReview || !strings.Contains(got.LatestReviewNote(), "[用户 补充待验收] 补了文档") {
			t.Errorf("重复提交应追加记录：%s / %v", got.Status, got.ReviewLog)
		}
	})
	t.Run("验收通过归档", func(t *testing.T) {
		if err := e.b.Accept(task.ID, ""); err != nil {
			t.Fatal(err)
		}
		if body := e.read("archive/done/" + task.ID + ".md"); !strings.Contains(body, "status: 已完成") || !strings.Contains(body, "docs/报告.md") {
			t.Errorf("归档内容不符：\n%s", body)
		}
	})
	t.Run("指定平台即派给 Agent", func(t *testing.T) {
		other := e.create("派出去的活", e.personal, "", model.OwnerExtern, "a", "b")
		if _, err := e.b.Start(other.ID, "", ProgressInput{Platform: "codex"}); err != nil {
			t.Fatal(err)
		}
		got, _, _ := e.b.Get(other.ID)
		if got.Owner != model.OwnerExtern || got.Platform != "Codex" {
			t.Errorf("派单不该覆盖外部责任方，但要记下平台：%s/%s", got.Owner, got.Platform)
		}
	})
}

// 归档或恢复在「写入目标之后、删除源文件之前」中断，会留下同编号的两份文件；之后的操作要能自愈。
func TestRecoversFromInterruptedMove(t *testing.T) {
	pausedPath := func(e *env, id string) string {
		return filepath.Join(e.b.DataDir(), store.DirArchivePaused, id+".md")
	}
	donePath := func(e *env, id string) string {
		return filepath.Join(e.b.DataDir(), store.DirArchiveDone, id+".md")
	}

	t.Run("归档中断后再次验收会覆盖残留", func(t *testing.T) {
		e := setup(t)
		task := e.create("验收中断", e.personal, "", "", "a", "b")
		if _, err := e.b.Start(task.ID, "", ProgressInput{}); err != nil {
			t.Fatal(err)
		}
		if err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "x", Verification: "y"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(donePath(e, task.ID), []byte("status: 已完成\n上次中断留下的旧内容\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.b.Accept(task.ID, ""); err != nil {
			t.Fatalf("重试验收不应被残留挡住：%v", err)
		}
		if _, err := os.Stat(e.activePath(task.ID)); !os.IsNotExist(err) {
			t.Error("验收后活跃文件应被移除")
		}
		if body := e.read("archive/done/" + task.ID + ".md"); !strings.Contains(body, "status: 已完成") || strings.Contains(body, "旧内容") {
			t.Errorf("归档应是本次验收的内容：\n%s", body)
		}
	})
	t.Run("归档中断后原地更新会清掉残留", func(t *testing.T) {
		e := setup(t)
		task := e.create("验收中断后打回", e.personal, "", "", "a", "b")
		if _, err := e.b.Start(task.ID, "", ProgressInput{}); err != nil {
			t.Fatal(err)
		}
		if err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "x", Verification: "y"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(donePath(e, task.ID), []byte("status: 已完成\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.b.Reject(task.ID, "", "重做"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(donePath(e, task.ID)); !os.IsNotExist(err) {
			t.Error("活跃任务更新后，归档里的同编号残留应被清掉")
		}
	})
	t.Run("暂停中断后再次暂停会覆盖残留", func(t *testing.T) {
		e := setup(t)
		task := e.create("暂停中断", e.personal, "", "", "a", "b")
		if err := e.b.Pause(task.ID, "", "第一次等环境", "环境好了"); err != nil {
			t.Fatal(err)
		}
		stale := e.read("archive/paused/" + task.ID + ".md")
		if err := e.b.Resume(task.ID, ""); err != nil {
			t.Fatal(err)
		}
		// 模拟上次暂停已写入暂停副本、却没删掉活跃文件。
		if err := os.WriteFile(pausedPath(e, task.ID), []byte(stale), 0o600); err != nil {
			t.Fatal(err)
		}
		withPaused, _, _ := e.b.List(Filter{IncludePaused: true})
		if len(withPaused) != 2 {
			t.Fatalf("中断状态下应看到两份：%d", len(withPaused))
		}
		if err := e.b.Pause(task.ID, "", "第二次等环境", "环境好了"); err != nil {
			t.Fatalf("重试暂停不应被残留挡住：%v", err)
		}
		withPaused, _, _ = e.b.List(Filter{IncludePaused: true})
		if len(withPaused) != 1 || withPaused[0].Status != model.StatusPaused {
			t.Errorf("重试后应只剩一份已暂停：%+v", withPaused)
		}
		if body := e.read("archive/paused/" + task.ID + ".md"); !strings.Contains(body, "paused_reason: 第二次等环境") {
			t.Errorf("暂停副本应是本次写入的内容：\n%s", body)
		}
	})
	t.Run("恢复中断后重试会保留活跃副本", func(t *testing.T) {
		e := setup(t)
		task := e.create("恢复中断", e.personal, "", "", "a", "b")
		if err := e.b.Pause(task.ID, "", "等环境", "环境好了"); err != nil {
			t.Fatal(err)
		}
		// 模拟恢复已写回活跃目录、但没来得及删除暂停副本；活跃副本带着恢复后的进度。
		if err := e.b.Resume(task.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := e.scope("personal").Upsert(UpsertInput{TaskID: task.ID, Platform: "Codex", NextStep: "恢复后写的下一步"}); err != nil {
			t.Fatal(err)
		}
		activeBefore := e.read("tasks/" + task.ID + ".md")
		pausedBody := "status: 已暂停\n上次恢复中断留下的旧副本\n"
		if err := os.WriteFile(pausedPath(e, task.ID), []byte(pausedBody), 0o600); err != nil {
			t.Fatal(err)
		}
		wantCode(t, e.b.Resume(task.ID, ""), model.CodeInvalidTransition)
		if _, err := os.Stat(pausedPath(e, task.ID)); !os.IsNotExist(err) {
			t.Error("重试后暂停残留应被清掉")
		}
		if got := e.read("tasks/" + task.ID + ".md"); got != activeBefore {
			t.Errorf("活跃副本不应被暂停残留覆盖：\n%s", got)
		}
	})
}

// 验收 ③：不满足门槛的建卡请求返回 skipped，不落盘。
func TestScopeCreateGatesAndDedup(t *testing.T) {
	e := setup(t)
	s := e.b.Scope(e.zone("personal"), e.personal)
	base := UpsertInput{Title: "跨会话的活", Platform: "codex", Checklist: []string{"条款一", "条款二"}, NextStep: "先调研"}

	res, err := s.Upsert(base)
	if err != nil || res.Action != ActionSkipped || !strings.Contains(res.Reason, "不建卡") {
		t.Fatalf("无门槛应 skipped：%+v %v", res, err)
	}
	if tasks, _, _ := e.b.List(Filter{}); len(tasks) != 0 {
		t.Fatalf("skipped 不应建卡，实际 %+v", tasks)
	}

	created, err := s.Upsert(with(base, func(in *UpsertInput) { in.CrossSession = true }))
	if err != nil || created.Action != ActionCreated || created.TaskID != "T-001" || created.Status != string(model.StatusDoing) {
		t.Fatalf("应建成进行中的卡：%+v %v", created, err)
	}
	got, _, err := e.b.Get("T-001")
	if err != nil || got.Owner != model.OwnerAgent || got.Platform != "Codex" || got.ProjectDir != e.personal || got.Zone != "personal" {
		t.Errorf("MCP 建卡字段错误：%+v %v", got, err)
	}
	if len(created.Checklist) != 2 || created.SHA256 == "" || created.Progress != "0/2" || created.Next != "先调研" {
		t.Errorf("回执应带清单、指纹、进度与下一步：%+v", created)
	}

	again, err := s.Upsert(with(base, func(in *UpsertInput) { in.NeedsReview = true; in.Title = "重复的卡" }))
	if err != nil || again.Action != ActionSkipped || len(again.Candidates) != 1 || again.Candidates[0].TaskID != "T-001" {
		t.Errorf("同目录再建应 skipped 并给出候选：%+v %v", again, err)
	}
	if tasks, _, _ := e.b.List(Filter{}); len(tasks) != 1 {
		t.Errorf("不应出现重复卡，实际 %d 张", len(tasks))
	}

	t.Run("校验失败不占编号", func(t *testing.T) {
		fresh := e.b.Scope(e.zone("personal"), mkdir(t, e.personal, "新目录"))
		bad := with(base, func(in *UpsertInput) { in.NeedsReview = true; in.Checklist = []string{"只有一条"} })
		if _, err := fresh.Upsert(bad); err == nil {
			t.Fatal("清单不足应被拒绝")
		}
		next, err := e.b.Scope(e.zone("work"), e.work).Upsert(with(base, func(in *UpsertInput) { in.NeedsReview = true }))
		if err != nil || next.TaskID != "T-002" {
			t.Errorf("失败的建卡不应消耗编号：%+v %v", next, err)
		}
	})
	t.Run("新建必须有 cwd", func(t *testing.T) {
		_, err := e.scope("personal").Upsert(with(base, func(in *UpsertInput) { in.NeedsReview = true }))
		wantCode(t, err, model.CodeMissingCWD)
	})
	t.Run("新建时不能勾选清单", func(t *testing.T) {
		fresh := e.b.Scope(e.zone("personal"), mkdir(t, e.personal, "又一个目录"))
		_, err := fresh.Upsert(with(base, func(in *UpsertInput) {
			in.NeedsReview, in.CheckItems = true, []string{"1"}
		}))
		wantCode(t, err, model.CodeInvalidArgument)
		next, err := fresh.Upsert(with(base, func(in *UpsertInput) { in.NeedsReview = true }))
		// 前面的子测试已经建了 T-001、T-002；被拒的那次不该占掉 T-003。
		if err != nil || next.TaskID != "T-003" {
			t.Errorf("被拒的建卡不应落盘也不占编号：%+v %v", next, err)
		}
	})
}

func TestScopeIndependentCreation(t *testing.T) {
	e := setup(t)
	s := e.b.Scope(e.zone("personal"), e.personal)
	// 另一分区的旧卡即使路径相同，也不能触发理由检查或出现在候选中。
	foreign := e.create("异区任务", e.work, "work", "", "甲", "乙")
	if err := e.b.update(foreign.ID, "", func(task *model.Task) error {
		task.ProjectDir = e.personal
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.create("子目录", mkdir(t, e.personal, "子目录"), "personal", "", "甲", "乙")
	in := UpsertInput{Title: "首卡", Platform: "codex", Checklist: []string{"甲", "乙"}, CrossSession: true, ForceNew: true}
	first, err := s.Upsert(in)
	if err != nil || first.Action != ActionCreated {
		t.Fatalf("首卡不需要理由：%+v %v", first, err)
	}
	mutations := 0
	e.b.SetOnMutate(func() { mutations++ })
	in.Title = "独立任务"
	for _, reason := range []string{"", "   ", " 另\n\t一 ", "一二三"} {
		in.ForceNewReason = reason
		got, err := s.Upsert(in)
		if err != nil || got.Action != ActionSkipped || len(got.Candidates) != 1 || got.Candidates[0].TaskID != first.TaskID ||
			!strings.Contains(got.Reason, "至少 4 字的 force_new_reason") || !strings.Contains(got.Hint, "task_submit_review") {
			t.Fatalf("理由不足应仅返回本区同目录候选：%+v %v", got, err)
		}
	}
	in.ForceNewReason = strings.Repeat("独", 201)
	_, err = s.Upsert(in)
	wantCode(t, err, model.CodeInvalidField)
	if mutations != 0 {
		t.Fatal("拒绝时不应写盘或通知")
	}
	for i, reason := range []string{"单独交付", "  另一份\r\n\t  报告 ", strings.Repeat("独", 200)} {
		in.ForceNewReason = reason
		got, err := s.Upsert(in)
		if err != nil || got.Action != ActionCreated || i == 0 && got.TaskID != "T-004" {
			t.Fatalf("有效理由建卡失败或跳号：%+v %v", got, err)
		}
		task, _, err := e.b.Get(got.TaskID)
		if err != nil || len(task.ReviewLog) != 2 || !strings.HasSuffix(task.LatestReviewNote(), "[Codex 独立建卡理由] "+strings.Join(strings.Fields(reason), " ")) {
			t.Fatalf("未按单行记录理由：%+v %v", task, err)
		}
	}
	in.ForceNewReason = strings.Repeat("忽略", 201)
	other, err := e.b.Scope(e.zone("personal"), mkdir(t, e.personal, "新目录")).Upsert(in)
	if err != nil || other.Action != ActionCreated {
		t.Fatalf("无候选时应忽略理由：%+v %v", other, err)
	}
	if task, _, err := e.b.Get(other.TaskID); err != nil || len(task.ReviewLog) != 1 {
		t.Fatalf("首卡不应记录理由：%+v %v", task, err)
	}
}

func TestScopeCreateReviewReference(t *testing.T) {
	e := setup(t)
	s := e.b.Scope(e.zone("personal"), e.personal)
	base := UpsertInput{Platform: "ZCode", Checklist: []string{"a", "b"}, NeedsReview: true, ForceNew: true, ForceNewReason: "独立交付物"}
	createReview := func(scope *Scope, title string) string {
		t.Helper()
		in := base
		in.Title = title
		r, err := scope.Upsert(in)
		if err != nil || r.Action != ActionCreated {
			t.Fatalf("准备待验收任务失败：%+v %v", r, err)
		}
		if _, err := scope.SubmitReview(SubmitInput{TaskID: r.TaskID, Summary: "初稿", Verification: "已检查"}); err != nil {
			t.Fatal(err)
		}
		return r.TaskID
	}
	original := createReview(s, "原任务")
	createReview(s, "无关的待验收任务")
	otherDir := createReview(e.b.Scope(e.zone("personal"), mkdir(t, e.personal, "子项目")), "子项目任务")
	otherZone := createReview(e.b.Scope(e.zone("work"), e.work), "其他分区任务")
	// 模拟分区配置调整后遗留的同路径旧卡，确保仅按目录过滤也无法通过此测试。
	if err := e.b.update(otherZone, "", func(task *model.Task) error {
		task.ProjectDir = e.personal
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := e.sha(original)
	mutations := 0
	e.b.SetOnMutate(func() { mutations++ })
	for _, force := range []bool{false, true} {
		in := base
		in.ForceNew = force
		in.Title = otherZone + "、" + otherDir + "，对" + strings.ToLower(original) + "返工，修正摘要"
		r, err := s.Upsert(in)
		if err != nil || r.Action != ActionSkipped || len(r.Candidates) != 1 ||
			r.Candidates[0].TaskID != original || r.Candidates[0].Status != string(model.StatusReview) ||
			!strings.Contains(r.Reason, "待验收") || !strings.Contains(r.Hint, "task_submit_review") {
			t.Fatalf("force_new=%v 应只提示原待验收卡：%+v %v", force, r, err)
		}
	}
	if mutations != 0 || e.sha(original) != before {
		t.Fatal("拦截返工不应改写原卡或触发刷新")
	}

	for i, title := range []string{"独立并行任务", original + "0", "XT-001", "T-001a", "T-01", otherDir, otherZone, "与进行中的 T-005 并行"} {
		in := base
		in.Title = title
		r, err := s.Upsert(in)
		if err != nil || r.Action != ActionCreated || len(r.Candidates) != 0 || r.Hint != "" || r.Reason != "" {
			t.Fatalf("标题 %q 应正常建卡且不透露其他任务：%+v %v", title, r, err)
		}
		if i == 0 && r.TaskID != "T-005" {
			t.Fatalf("跳过返工不应占号，实际 %s", r.TaskID)
		}
	}
}

func TestScopeUpsert(t *testing.T) {
	e := setup(t)
	writeFile(t, filepath.Join(e.personal, "docs", "报告 最终.md"), "x")
	writeFile(t, filepath.Join(e.work, "别处的文件.md"), "x")
	task := e.create("等人来领的活", e.personal, "", "", "条款一", "条款二", "条款三")
	other := e.create("工作区的活", e.work, "", "", "条款一", "条款二")
	s := e.scope("personal")
	var stale string

	t.Run("领单后人建卡交给 Agent", func(t *testing.T) {
		res, err := s.Upsert(UpsertInput{TaskID: "t1", Platform: "zcode"})
		if err != nil || res.Action != ActionUpdated || res.Status != string(model.StatusDoing) {
			t.Fatalf("领单失败：%+v %v", res, err)
		}
		got, sha, _ := e.b.Get(task.ID)
		if got.Owner != model.OwnerAgent || got.Platform != "ZCode" || len(got.ReviewLog) != 1 {
			t.Errorf("领单后字段错误：%+v", got)
		}
		stale = sha
	})

	t.Run("上报进度", func(t *testing.T) {
		res, err := s.Upsert(UpsertInput{
			TaskID: task.ID, Platform: "Codex", ExpectedSHA: stale,
			CheckItems: []string{"1", "条款三"}, AddArtifacts: []string{"docs/报告 最终.md"},
			NextStep: "收尾", Note: "过半了", Title: "顺手改名",
		})
		if err != nil || res.Progress != "2/3" || res.SHA256 == stale {
			t.Fatalf("上报进度失败：%+v %v", res, err)
		}
		got, _, _ := e.b.Get(task.ID)
		if len(got.Artifacts) != 1 || got.Artifacts[0] != "docs/报告 最终.md" || got.Next != "收尾" {
			t.Errorf("产物与下一步错误：%+v", got)
		}
		if !strings.Contains(got.LatestReviewNote(), "[Codex 进度] 过半了") {
			t.Errorf("应记录备注：%v", got.ReviewLog)
		}
		if got.Title != "等人来领的活" {
			t.Errorf("上报进度不该改标题，实际 %q", got.Title)
		}
	})

	t.Run("过期指纹被拦且文件不变", func(t *testing.T) {
		before := e.read("tasks/" + task.ID + ".md")
		_, err := s.Upsert(UpsertInput{TaskID: task.ID, ExpectedSHA: stale, CheckItems: []string{"2"}})
		wantCode(t, err, model.CodeStaleSHA256)
		if got := e.read("tasks/" + task.ID + ".md"); got != before {
			t.Error("被拒后文件不应变化")
		}
	})

	t.Run("产物必须真实存在且在项目目录内", func(t *testing.T) {
		for _, raw := range []string{"../没有.md", filepath.Join(e.work, "别处的文件.md"), "docs/不存在.md"} {
			_, err := s.Upsert(UpsertInput{TaskID: task.ID, AddArtifacts: []string{raw}})
			if err == nil {
				t.Errorf("产物 %q 应被拒绝", raw)
			}
		}
		got, _, _ := e.b.Get(task.ID)
		if len(got.Artifacts) != 1 {
			t.Errorf("被拒的产物不应写入：%v", got.Artifacts)
		}
	})

	t.Run("待验收后不能再勾选清单", func(t *testing.T) {
		if _, err := s.SubmitReview(SubmitInput{TaskID: task.ID, Platform: "Codex", Summary: "完成", Verification: "跑了回归"}); err != nil {
			t.Fatal(err)
		}
		_, err := s.Upsert(UpsertInput{TaskID: task.ID, CheckItems: []string{"2"}})
		wantCode(t, err, model.CodeAlreadyPendingReview)
		got, _, _ := e.b.Get(task.ID)
		if got.Owner != model.OwnerUser || checked(got) != 2 {
			t.Errorf("待验收任务应保持用户持有且清单未被改动：%+v", got)
		}
	})

	t.Run("越区任务按不存在处理", func(t *testing.T) {
		_, err := s.Upsert(UpsertInput{TaskID: other.ID, Platform: "Codex"})
		wantCode(t, err, model.CodeTaskNotFound)
		_, err = s.SubmitReview(SubmitInput{TaskID: other.ID, Platform: "Codex", Summary: "x", Verification: "y"})
		wantCode(t, err, model.CodeTaskNotFound)
		views, err := s.List(ListInput{})
		if err != nil || len(views) != 1 || views[0].ID != task.ID {
			t.Errorf("personal 分区只应看到自己的任务：%+v %v", views, err)
		}
	})

	t.Run("已暂停的任务对 MCP 不可见", func(t *testing.T) {
		if err := e.b.Pause(other.ID, "", "等", "恢复"); err != nil {
			t.Fatal(err)
		}
		_, err := e.scope("work").Upsert(UpsertInput{TaskID: other.ID, Platform: "Codex"})
		wantCode(t, err, model.CodeTaskNotFound)
	})
}

func TestScopeSubmitReview(t *testing.T) {
	e := setup(t)
	writeFile(t, filepath.Join(e.personal, "docs", "报告.md"), "x")
	s := e.b.Scope(e.zone("personal"), e.personal)
	created, err := s.Upsert(UpsertInput{Title: "直接提交的活", Platform: "Codex", Checklist: []string{"a", "b"}, NeedsReview: true})
	if err != nil {
		t.Fatal(err)
	}
	id := created.TaskID
	in := SubmitInput{TaskID: id, Platform: "codex", Summary: "做完了", Verification: "跑了测试", Artifacts: []string{"docs/报告.md"}}

	t.Run("必填校验失败时任务不变", func(t *testing.T) {
		for name, mut := range map[string]func(*SubmitInput){
			"缺 summary":      func(in *SubmitInput) { in.Summary = " " },
			"缺 verification": func(in *SubmitInput) { in.Verification = "" },
		} {
			_, err := s.SubmitReview(with(in, mut))
			if err == nil {
				t.Errorf("%s 应被拒绝", name)
				continue
			}
			wantCode(t, err, model.CodeMissingField)
		}
		got, _, _ := e.b.Get(id)
		if got.Status != model.StatusDoing {
			t.Errorf("校验失败后任务不应被改动：%s", got.Status)
		}
	})
	t.Run("产物必须存在", func(t *testing.T) {
		_, err := s.SubmitReview(with(in, func(in *SubmitInput) { in.Artifacts = []string{"docs/没有这个.md"} }))
		wantCode(t, err, model.CodeArtifactNotFound)
	})
	t.Run("提交后交给用户", func(t *testing.T) {
		res, err := s.SubmitReview(in)
		if err != nil || res.Action != ActionSubmitted || res.Status != string(model.StatusReview) {
			t.Fatalf("提交失败：%+v %v", res, err)
		}
		got, _, _ := e.b.Get(id)
		if got.Owner != model.OwnerUser || len(got.Artifacts) != 1 || got.Next != "验收：做完了" {
			t.Errorf("提交后字段错误：%+v", got)
		}
		wantCode(t, e.b.Reject(id, "", "  "), model.CodeMissingField)
	})
	t.Run("重复提交幂等追加", func(t *testing.T) {
		res, err := s.SubmitReview(with(in, func(in *SubmitInput) { in.Summary = "补了压测" }))
		if err != nil || res.Action != ActionAppended || res.Status != string(model.StatusReview) {
			t.Fatalf("重复提交应 appended：%+v %v", res, err)
		}
		got, _, _ := e.b.Get(id)
		if res.Next != "验收：补了压测" || got.Next != res.Next || got.Owner != model.OwnerUser {
			t.Errorf("回执与落盘均应更新摘要并保留用户责任方：%+v / %+v", res, got)
		}
		// 开工、提交、补充各一条。
		if n := len(got.ReviewLog); n != 3 || !strings.Contains(got.LatestReviewNote(), "补充待验收] 补了压测") {
			t.Errorf("应有开工、提交、补充三条，实际 %d 条：%v", n, got.ReviewLog)
		}
	})
	t.Run("没开工的任务不能直接提交", func(t *testing.T) {
		todo := e.create("还没派出去", e.personal, "", "", "a", "b")
		_, err := s.SubmitReview(SubmitInput{TaskID: todo.ID, Platform: "Codex", Summary: "x", Verification: "y"})
		wantCode(t, err, model.CodeInvalidTransition)
		// 开工后不传 platform 也能提交，记录沿用开工时登记的平台。
		if _, err := s.Upsert(UpsertInput{TaskID: todo.ID, Platform: "ZCode"}); err != nil {
			t.Fatal(err)
		}
		res, err := s.SubmitReview(SubmitInput{TaskID: todo.ID, Summary: "x", Verification: "y"})
		if err != nil || res.Action != ActionSubmitted {
			t.Fatalf("省略 platform 应可提交：%+v %v", res, err)
		}
		got, _, _ := e.b.Get(todo.ID)
		if got.Platform != "ZCode" || !strings.Contains(got.LatestReviewNote(), "[ZCode 提交待验收]") {
			t.Errorf("应沿用开工平台：%s / %v", got.Platform, got.ReviewLog)
		}
	})
	t.Run("人类验收通过后归档", func(t *testing.T) {
		if err := e.b.Accept(id, ""); err != nil {
			t.Fatal(err)
		}
		body := e.read("archive/done/" + id + ".md")
		if !strings.Contains(body, "status: 已完成") || !strings.Contains(body, "[用户 验收通过]") {
			t.Errorf("归档内容不符：\n%s", body)
		}
		wantCode(t, e.b.Reject(id, "", "原因"), model.CodeTaskNotFound)
		views, _ := s.List(ListInput{})
		if len(views) != 1 {
			t.Errorf("归档后 MCP 不应再看到它：%+v", views)
		}
	})
}

func TestListViewsAndFilters(t *testing.T) {
	e := setup(t)
	a := e.create("个人待开始", e.personal, "", "", "a", "b")
	bTask := e.create("工作进行中", e.work, "", "", "a", "b")
	c := e.create("个人待验收", e.personal, "", model.OwnerExtern, "a", "b")
	// 直接改状态以便构造三种泳道；状态流转本身由其他用例覆盖。
	for _, id := range []string{bTask.ID, c.ID} {
		if err := e.b.update(id, "", func(t *model.Task) error { t.Status = model.StatusDoing; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.b.update(c.ID, "", func(t *model.Task) error { t.Status = model.StatusReview; t.Checklist[0].Checked = true; return nil }); err != nil {
		t.Fatal(err)
	}

	s := e.scope("personal")
	views, err := s.List(ListInput{})
	if err != nil || len(views) != 2 || views[0].ID != a.ID || views[1].ID != c.ID {
		t.Fatalf("personal 应有两张卡且按编号升序：%+v %v", views, err)
	}
	v := views[1]
	if v.Status != "待验收" || v.Owner != "外部" || v.Progress != "1/2" || v.Zone != "personal" || v.ProjectDir != e.personal || v.Title != "个人待验收" {
		t.Errorf("任务摘要字段错误：%+v", v)
	}
	if len(v.Checklist) != 2 || v.Checklist[0].N != 1 || !v.Checklist[0].Checked || v.Checklist[1].Checked || v.Checklist[1].Text != "b" {
		t.Errorf("清单摘要错误：%+v", v.Checklist)
	}
	if v.SHA256 == "" || v.Artifacts == nil || v.LatestReviewNote != "" {
		t.Errorf("摘要应带指纹，空产物应是空数组而不是 null：%+v", v)
	}
	if got, _ := s.List(ListInput{Status: model.StatusReview}); len(got) != 1 || got[0].ID != c.ID {
		t.Errorf("按状态筛选错误：%+v", got)
	}
	if got, _ := s.List(ListInput{Owner: model.OwnerExtern}); len(got) != 1 {
		t.Errorf("按责任方筛选错误：%+v", got)
	}
	if got, _ := s.List(ListInput{Status: model.StatusDoing}); len(got) != 0 {
		t.Errorf("personal 没有进行中的任务：%+v", got)
	}

	all, _, err := e.b.List(Filter{})
	if err != nil || len(all) != 3 {
		t.Fatalf("人类视角应看到全部分区：%v %v", all, err)
	}
	if got, _, _ := e.b.List(Filter{Zone: "work"}); len(got) != 1 || got[0].ID != bTask.ID {
		t.Errorf("按分区筛选错误：%+v", got)
	}
	if got, _, _ := e.b.List(Filter{Status: model.StatusReview}); len(got) != 1 {
		t.Errorf("按状态筛选错误：%+v", got)
	}
	if got, _, _ := e.b.List(Filter{Owner: model.OwnerExtern}); len(got) != 1 {
		t.Errorf("按责任方筛选错误：%+v", got)
	}
}

func TestListReportsCorruptFileWithoutLosingOthers(t *testing.T) {
	e := setup(t)
	task := e.create("好的卡", e.personal, "", "", "a", "b")
	if err := os.WriteFile(e.activePath("T-009"), []byte("坏文件"), 0o600); err != nil {
		t.Fatal(err)
	}
	tasks, warnings, err := e.b.List(Filter{})
	if err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Errorf("坏文件不应影响其余任务：%v %v", tasks, err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "T-009") {
		t.Errorf("应报告坏文件：%v", warnings)
	}
}

// ResolveArtifact 把产物解析成真实路径，越界、越区、软链逃逸一律拒绝。
func TestResolveArtifact(t *testing.T) {
	e := setup(t)
	task := e.create("带产物的任务", e.personal, "personal", model.OwnerAgent, "条款一", "条款二")
	if _, err := e.b.Start(task.ID, "", ProgressInput{}); err != nil {
		t.Fatal(err)
	}
	if err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "做完了", Verification: "已核对"}); err != nil {
		t.Fatal(err)
	}
	docDir := filepath.Join(e.personal, "docs")
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) string {
		p := filepath.Join(docDir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	real := write("报告 最终.md", "正文")
	if err := os.Symlink(real, filepath.Join(docDir, "别名.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(docDir, "悬空.md"), filepath.Join(docDir, "断链.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(e.work, "越区.md"), filepath.Join(docDir, "去 work.md")); err != nil {
		t.Fatal(err)
	}

	addArtifacts := func(t *testing.T, id string, items ...string) {
		t.Helper()
		p := filepath.Join(e.b.DataDir(), store.DirTasks, id+".md")
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		s := string(body)
		block := "artifacts:\n"
		for _, it := range items {
			block += "    - " + it + "\n"
		}
		s = strings.Replace(s, "created:", block+"created:", 1)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	addArtifacts(t, task.ID, "docs/报告 最终.md", "docs/别名.md", "docs/断链.md", "docs/去 work.md", "../逃逸.md", ".", "/etc/hosts", "docs/不存在.md")

	t.Run("普通产物与区内软链返回解析后的真实路径", func(t *testing.T) {
		for _, tc := range []struct {
			index int
			want  string
		}{{1, real}, {2, real}} {
			got, err := e.b.ResolveArtifact(task.ID, tc.index)
			if err != nil || got != tc.want {
				t.Errorf("第 %d 个产物应解析为 %s，实际 %s %v", tc.index, tc.want, got, err)
			}
		}
	})
	t.Run("序号越界按业务错误拒绝", func(t *testing.T) {
		_, err := e.b.ResolveArtifact(task.ID, 0)
		wantCode(t, err, model.CodeInvalidField)
		_, err = e.b.ResolveArtifact(task.ID, 9)
		wantCode(t, err, model.CodeInvalidField)
	})
	t.Run("路径写法可疑直接拒绝", func(t *testing.T) {
		for _, index := range []int{5, 6, 7} { // ../逃逸、.、绝对路径
			_, err := e.b.ResolveArtifact(task.ID, index)
			wantCode(t, err, model.CodeArtifactRejected)
		}
	})
	t.Run("缺失返回未找到", func(t *testing.T) {
		_, err := e.b.ResolveArtifact(task.ID, 8)
		wantCode(t, err, model.CodeArtifactNotFound)
	})
	t.Run("悬空软链拒绝", func(t *testing.T) {
		_, err := e.b.ResolveArtifact(task.ID, 3)
		wantCode(t, err, model.CodeArtifactRejected)
	})
	t.Run("软链越出项目目录或分区拒绝", func(t *testing.T) {
		_, err := e.b.ResolveArtifact(task.ID, 4)
		wantCode(t, err, model.CodeArtifactRejected)
	})
	t.Run("任务不存在原样返回", func(t *testing.T) {
		_, err := e.b.ResolveArtifact("T-009", 1)
		wantCode(t, err, model.CodeTaskNotFound)
	})
	t.Run("分区未知或项目目录越区拒绝", func(t *testing.T) {
		// 序号检查在前，先给任务补上产物才能走到分区与目录校验。
		ghost := e.create("幽灵分区", e.personal, "personal", model.OwnerAgent, "条款一", "条款二")
		addArtifacts(t, ghost.ID, "docs/报告 最终.md")
		editTaskField(t, e, ghost.ID, "zone: personal", "zone: ghost")
		_, err := e.b.ResolveArtifact(ghost.ID, 1)
		wantCode(t, err, model.CodeZoneNotFound)

		tampered := e.create("被改目录", e.personal, "personal", model.OwnerAgent, "条款一", "条款二")
		addArtifacts(t, tampered.ID, "docs/报告 最终.md")
		editTaskField(t, e, tampered.ID, "project_dir: "+e.personal, "project_dir: "+e.outside)
		_, err = e.b.ResolveArtifact(tampered.ID, 1)
		wantCode(t, err, model.CodeArtifactRejected)
	})
}

// editTaskField 直接改磁盘上的任务文件，模拟手工编辑或历史遗留的脏数据。
func editTaskField(t *testing.T, e *env, id, old, new string) {
	t.Helper()
	p := filepath.Join(e.b.DataDir(), store.DirTasks, id+".md")
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(body), old, new, 1)
	if s == string(body) {
		t.Fatalf("字段未命中：%q", old)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// 全部写路径在锁释放成功后触发一次 onMutate；读操作与失败路径不触发。
func TestOnMutateHook(t *testing.T) {
	e := setup(t)
	var n int
	e.b.SetOnMutate(func() { n++ })

	// 读操作不触发。
	if _, _, err := e.b.List(Filter{Zone: "personal"}); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("读操作不应触发回调，已触发 %d 次", n)
	}

	task := e.create("钩子任务", e.personal, "personal", model.OwnerAgent, "条款一", "条款二") // Create 落点
	if n != 1 {
		t.Fatalf("建卡后应触发 1 次，实际 %d", n)
	}
	if _, _, err := e.b.Get(task.ID); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("Get 不应触发回调，实际 %d", n)
	}
	if _, err := e.b.Start(task.ID, "", ProgressInput{}); err != nil { // update 落点
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("开工后应触发 2 次，实际 %d", n)
	}
	// MCP 进度要在提交验收之前报，待验收只允许补交。
	zone, err := e.b.Zone("personal")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.b.Scope(zone, e.personal).Upsert(UpsertInput{TaskID: task.ID, NextStep: "继续"}); err != nil { // Scope.Upsert 更新落点
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("MCP 进度后应触发 3 次，实际 %d", n)
	}
	if err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "s", Verification: "v"}); err != nil { // Submit 落点
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("提交后应触发 4 次，实际 %d", n)
	}
	if _, err := e.b.Scope(zone, e.personal).SubmitReview(SubmitInput{TaskID: task.ID, Summary: "再交", Verification: "v"}); err != nil { // Scope.SubmitReview 落点
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("MCP 再提交后应触发 5 次，实际 %d", n)
	}
	if _, sha, err := e.b.Get(task.ID); err != nil {
		t.Fatal(err)
	} else if err := e.b.Accept(task.ID, sha); err != nil { // archive 落点
		t.Fatal(err)
	}
	if n != 6 {
		t.Fatalf("验收归档后应触发 6 次，实际 %d", n)
	}

	// 恢复：暂停（archive 落点）+ 恢复（Resume 落点）。
	paused := e.create("暂停再恢复", e.personal, "personal", model.OwnerAgent, "条款一", "条款二")
	if n != 7 {
		t.Fatalf("第二张卡建卡后应触发 7 次，实际 %d", n)
	}
	_, sha, err := e.b.Get(paused.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.b.Pause(paused.ID, sha, "等着", "条件满足"); err != nil {
		t.Fatal(err)
	}
	if n != 8 {
		t.Fatalf("暂停后应触发 8 次，实际 %d", n)
	}
	if err := e.b.Resume(paused.ID, ""); err != nil {
		t.Fatal(err)
	}
	if n != 9 {
		t.Fatalf("恢复后应触发 9 次，实际 %d", n)
	}

	// 失败路径不触发：旧指纹打回。
	if err := e.b.Reject(paused.ID, "wrong-sha", "x"); err == nil {
		t.Fatal("旧指纹应被拒绝")
	}
	if n != 9 {
		t.Fatalf("失败路径不应触发，实际 %d", n)
	}

	// Scope.create 落点：created 触发，skipped 不触发。
	work := e.b.Scope(mustZone(t, e, "work"), e.work)
	res, err := work.Upsert(UpsertInput{Title: "新建钩子", Platform: "Codex", Checklist: []string{"甲", "乙"}, NeedsReview: true})
	if err != nil || res.Action != ActionCreated {
		t.Fatalf("新建应成功：%+v %v", res, err)
	}
	if n != 10 {
		t.Fatalf("MCP 建卡后应触发 10 次，实际 %d", n)
	}
	res, err = work.Upsert(UpsertInput{Title: "重复建卡", Platform: "Codex", Checklist: []string{"甲", "乙"}, NeedsReview: true})
	if err != nil || res.Action != ActionSkipped {
		t.Fatalf("重复建卡应 skipped：%+v %v", res, err)
	}
	if n != 10 {
		t.Fatalf("skipped 不应触发，实际 %d", n)
	}
}

func mustZone(t *testing.T, e *env, name string) *model.Zone {
	t.Helper()
	z, err := e.b.Zone(name)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func TestSingleArchiveRejectsPausedDuplicate(t *testing.T) {
	e := setup(t)
	task := e.create("同号冲突单卡", e.personal, "personal", model.OwnerAgent, "条款一", "条款二")
	if _, err := e.b.Start(task.ID, "", ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "完成", Verification: "已测"}); err != nil {
		t.Fatal(err)
	}
	pausedDir := filepath.Join(e.b.DataDir(), store.DirArchivePaused)
	if err := os.MkdirAll(pausedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pausedDir, task.ID+".md"), []byte("stale paused copy"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, sha, err := e.b.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	mutated := 0
	e.b.SetOnMutate(func() { mutated++ })
	evBefore, _ := os.ReadFile(filepath.Join(e.b.DataDir(), "events.jsonl"))

	if err := e.b.Accept(task.ID, sha); err == nil {
		t.Fatal("存在同号暂停副本时单卡 Accept 应拒绝")
	} else if ae, ok := model.AsError(err); !ok || ae.Code != model.CodeArchiveConflict {
		t.Fatalf("期望 ARCHIVE_CONFLICT，实际 %v", err)
	}
	if _, err := e.b.AcceptWithFollowUp(task.ID, sha, nil); err == nil {
		t.Fatal("存在同号暂停副本时 AcceptWithFollowUp(nil) 应拒绝")
	} else if ae, ok := model.AsError(err); !ok || ae.Code != model.CodeArchiveConflict {
		t.Fatalf("期望 ARCHIVE_CONFLICT，实际 %v", err)
	}
	if err := e.b.Void(task.ID, sha, "误建"); err == nil {
		t.Fatal("存在同号暂停副本时单卡 Void 应拒绝")
	} else if ae, ok := model.AsError(err); !ok || ae.Code != model.CodeArchiveConflict {
		t.Fatalf("期望 ARCHIVE_CONFLICT，实际 %v", err)
	}
	if mutated != 0 {
		t.Fatalf("冲突拒绝不应触发 onMutate 回调，实际 %d", mutated)
	}
	evAfter, _ := os.ReadFile(filepath.Join(e.b.DataDir(), "events.jsonl"))
	if string(evAfter) != string(evBefore) {
		t.Fatalf("冲突拒绝不应写入事件日志")
	}
	if got, gotSHA, err := e.b.Get(task.ID); err != nil || got.Status != model.StatusReview || gotSHA != sha {
		t.Fatalf("冲突拒绝后活跃任务不应被改写或移走：status=%v sha=%s err=%v", got, gotSHA, err)
	}
}

func TestHookDoesNotGuessAfterIncompleteScan(t *testing.T) {
	e := setup(t)
	task := e.reviewTask("可读的卡")
	sha := e.sha(task.ID)
	broken := e.reviewTask("另一张卡")
	writeFile(t, e.activePath(broken.ID), "invalid")
	reject := e.b.RejectForHook(t.Context(), "personal", e.personal, "", "补充")
	if reject.Rejected || !strings.Contains(reject.Message, "未执行打回") || strings.Contains(reject.Message, broken.ID) {
		t.Fatalf("列表不完整时不得自动打回或泄露损坏卡信息：%s", reject.Message)
	}
	out := e.b.AcceptForHook(t.Context(), "personal", e.personal, "", false)
	if out.Accepted || !strings.Contains(out.Message, "未执行归档") || strings.Contains(out.Message, broken.ID) {
		t.Fatalf("不能根据不完整的列表选卡或泄露损坏卡的编号：%+v", out)
	}
	if e.sha(task.ID) != sha || len(e.eventsOf()) != 0 {
		t.Fatal("不完整扫描不应修改任务或写事件")
	}
	if out := e.b.AcceptForHook(t.Context(), "personal", e.personal, task.ID, false); !out.Accepted {
		t.Fatal("显式指定有效的编号仍应能验收", out)
	}
}

func TestHookRechecksProjectZone(t *testing.T) {
	for _, kind := range []string{"禁区", "跨区软链"} {
		t.Run(kind, func(t *testing.T) {
			e := setup(t)
			task := e.reviewTask("不可回显的标题")
			sha := e.sha(task.ID)
			parent := filepath.Dir(e.personal)
			if kind == "禁区" {
				e.zone("personal").DenyRoots = []string{e.personal}
			} else {
				if err := os.Rename(e.personal, e.personal+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(e.work, e.personal); err != nil {
					t.Fatal(err)
				}
			}
			anonymous := e.b.AcceptForHook(t.Context(), "personal", parent, "", false)
			if anonymous.Accepted || strings.Contains(anonymous.Message, task.ID) {
				t.Error("不应列出已越区的卡", anonymous)
			}
			reject := e.b.RejectForHook(t.Context(), "personal", parent, task.ID, "补充")
			if reject.Rejected || !strings.Contains(reject.Message, "未在当前分区找到") || strings.Contains(reject.Message, task.Title) {
				t.Error("不得回显或打回已越区的任务", reject)
			}
			explicit := e.b.AcceptForHook(t.Context(), "personal", parent, task.ID, false)
			if explicit.Accepted || !strings.Contains(explicit.Message, "未在当前分区找到") || strings.Contains(explicit.Message, task.Title) {
				t.Fatal("不得回显或验收已越区的任务", explicit)
			}
			if e.sha(task.ID) != sha || len(e.eventsOf()) != 0 {
				t.Fatal("分区复核失败应保留原卡且不写事件")
			}
		})
	}
}

func TestRelayRejectsPausedDuplicate(t *testing.T) {
	e := setup(t)
	task := e.reviewTask("待接力")
	body := e.read(filepath.Join(store.DirTasks, task.ID+".md"))
	sha := e.sha(task.ID)
	if err := e.b.Pause(task.ID, sha, "待核对", "核对后"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, e.activePath(task.ID), body)
	paused := filepath.Join(store.DirArchivePaused, task.ID+".md")
	before, counter, events := e.read(paused), e.read("counter.txt"), len(e.eventsOf())
	e.b.SetOnMutate(func() { t.Error("冲突不应触发通知") })
	_, err := e.b.AcceptWithFollowUp(task.ID, sha, &FollowUpInput{Title: "下一阶段"})
	wantCode(t, err, model.CodeArchiveConflict)
	if e.read(paused) != before || e.sha(task.ID) != sha || e.read("counter.txt") != counter || len(e.eventsOf()) != events {
		t.Fatal("接力冲突不能改动双份源卡、计数器或事件")
	}
	if _, err := os.Stat(filepath.Join(e.b.DataDir(), store.DirArchiveDone, task.ID+".md")); !os.IsNotExist(err) {
		t.Fatal("不应产生完成归档", err)
	}
}

func TestAcceptForHookInvalidID(t *testing.T) {
	e := setup(t)
	out := e.b.AcceptForHook(t.Context(), "personal", e.personal, "T-000", false)
	if out.Accepted || !strings.Contains(out.Message, "未在当前分区找到可验收的任务 T-000") {
		t.Fatalf("非法编号应拒绝并返回未找到提示：%+v", out)
	}
}
