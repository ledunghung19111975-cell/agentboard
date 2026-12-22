package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentboard/internal/model"
	"agentboard/internal/store"
)

// 归档并回填 updated 日期（直接改归档文件，模拟不同日期的历史任务）。
func (e *env) archiveWithDate(t *testing.T, title string, voided bool, updated string) *model.Task {
	t.Helper()
	task := e.create(title, e.personal, "", "", "条款一", "条款二")
	if voided {
		if err := e.b.Void(task.ID, "", "误建"); err != nil {
			t.Fatal(err)
		}
	} else {
		if _, err := e.b.StartEntry(task.ID, "", ProgressInput{}); err != nil {
			t.Fatal(err)
		}
		if err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "完成", Verification: "已验证"}); err != nil {
			t.Fatal(err)
		}
		if err := e.b.Accept(task.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(e.b.DataDir(), store.DirArchiveDone, task.ID+".md")
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(body), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "updated:") {
			lines[i] = "updated: " + updated
			break
		}
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestGetAnyReadsAllThreeLocations(t *testing.T) {
	e := setup(t)
	done := e.archiveWithDate(t, "已验收归档", false, "2026-12-03")
	voided := e.archiveWithDate(t, "已作废归档", true, "2026-12-01")
	paused := e.create("已暂停", e.personal, "", "", "条款一", "条款二")
	if err := e.b.Pause(paused.ID, "", "等环境", "恢复后"); err != nil {
		t.Fatal(err)
	}
	active := e.create("进行中", e.personal, "", "", "条款一", "条款二")

	t.Run("Get 语义不变：不含 archive/done", func(t *testing.T) {
		_, _, err := e.b.Get(done.ID)
		wantCode(t, err, model.CodeTaskNotFound)
	})
	t.Run("GetAny 命中三处并标记归档", func(t *testing.T) {
		got, sha, archived, err := e.b.GetAny(done.ID)
		if err != nil || !archived || got.Title != "已验收归档" || sha == "" {
			t.Errorf("GetAny 应命中已归档任务：%+v archived=%v %v", got, archived, err)
		}
		_, _, archived, err = e.b.GetAny(voided.ID)
		if err != nil || !archived || !got2Voided(t, e, voided.ID) {
			t.Errorf("GetAny 应命中已作废归档：archived=%v %v", archived, err)
		}
		_, _, archived, err = e.b.GetAny(paused.ID)
		if err != nil || archived {
			t.Errorf("已暂停不算已归档：archived=%v %v", archived, err)
		}
		_, _, archived, err = e.b.GetAny(active.ID)
		if err != nil || archived {
			t.Errorf("活跃任务不算已归档：archived=%v %v", archived, err)
		}
		_, _, _, err = e.b.GetAny("T-999")
		wantCode(t, err, model.CodeTaskNotFound)
	})
}

func got2Voided(t *testing.T, e *env, id string) bool {
	t.Helper()
	got, _, _, err := e.b.GetAny(id)
	return err == nil && got.Voided
}

func TestListArchivedEntries(t *testing.T) {
	e := setup(t)
	e.archiveWithDate(t, "旧作废 采购流程", true, "2026-12-01")  // T-001
	e.archiveWithDate(t, "新验收 报表", false, "2026-12-03")   // T-002
	e.archiveWithDate(t, "同日验收 报表二", false, "2026-12-03") // T-003
	paused := e.create("暂停中不出现", e.personal, "", "", "条款一", "条款二")
	if err := e.b.Pause(paused.ID, "", "等环境", "恢复后"); err != nil {
		t.Fatal(err)
	}
	e.archiveWithDate(t, "中验收 外部协同", false, "2026-12-02") // T-005

	t.Run("排序：Updated 降序，同日期编号降序", func(t *testing.T) {
		entries, total, _, err := e.b.ListArchivedEntries(ArchivedFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if total != 4 {
			t.Fatalf("应有 4 条归档，实际 %d", total)
		}
		got := make([]string, 0, len(entries))
		for _, en := range entries {
			got = append(got, en.Task.ID)
		}
		want := []string{"T-003", "T-002", "T-005", "T-001"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("排序应为 %v，实际 %v", want, got)
		}
	})
	t.Run("筛选已作废与已通过", func(t *testing.T) {
		yes := true
		no := false
		entries, total, _, err := e.b.ListArchivedEntries(ArchivedFilter{Voided: &yes})
		if err != nil || total != 1 || entries[0].Task.ID != "T-001" || !entries[0].Task.Voided {
			t.Errorf("voided=true 应只剩 T-001：%d %v", total, err)
		}
		_, total, _, err = e.b.ListArchivedEntries(ArchivedFilter{Voided: &no})
		if err != nil || total != 3 {
			t.Errorf("voided=false 应剩 3 条：%d %v", total, err)
		}
	})
	t.Run("分区与关键词筛选", func(t *testing.T) {
		_, total, _, err := e.b.ListArchivedEntries(ArchivedFilter{Zone: "work"})
		if err != nil || total != 0 {
			t.Errorf("work 分区应无归档：%d %v", total, err)
		}
		_, total, _, err = e.b.ListArchivedEntries(ArchivedFilter{Query: "报表"})
		if err != nil || total != 2 {
			t.Errorf("关键词「报表」应命中 2 条：%d %v", total, err)
		}
		_, total, _, err = e.b.ListArchivedEntries(ArchivedFilter{Query: "T-005"})
		if err != nil || total != 1 {
			t.Errorf("按编号搜索应命中 1 条：%d %v", total, err)
		}
		_, total, _, err = e.b.ListArchivedEntries(ArchivedFilter{Query: "误建"})
		if err != nil || total != 0 {
			t.Errorf("作废原因不在搜索字段范围内，应命中 0 条：%d %v", total, err)
		}
	})
	t.Run("Limit 截断但 total 保留全量", func(t *testing.T) {
		entries, total, _, err := e.b.ListArchivedEntries(ArchivedFilter{Limit: 2})
		if err != nil || total != 4 || len(entries) != 2 {
			t.Errorf("limit=2 应截断为 2 条且 total=4：%d %d %v", total, len(entries), err)
		}
	})
	t.Run("跳过与活跃撞号的异常残留", func(t *testing.T) {
		active := e.create("撞号残留对照组", e.personal, "", "", "条款一", "条款二")
		src, err := os.ReadFile(filepath.Join(e.b.DataDir(), store.DirArchiveDone, "T-002.md"))
		if err != nil {
			t.Fatal(err)
		}
		stale := strings.Replace(string(src), "id: T-002", "id: "+active.ID, 1)
		if err := os.WriteFile(filepath.Join(e.b.DataDir(), store.DirArchiveDone, active.ID+".md"), []byte(stale), 0o600); err != nil {
			t.Fatal(err)
		}
		entries, total, _, err := e.b.ListArchivedEntries(ArchivedFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if total != 4 {
			t.Fatalf("撞号残留应被跳过，实际 total=%d", total)
		}
		for _, en := range entries {
			if en.Task.ID == active.ID {
				t.Errorf("撞号残留 %s 不应出现在归档列表", en.Task.ID)
			}
		}
		// 以活跃为准：GetAny 优先命中活跃文件。
		got, _, archived, err := e.b.GetAny(active.ID)
		if err != nil || archived || got.Status.Active() != true {
			t.Errorf("撞号时应优先读到活跃任务：archived=%v %v", archived, err)
		}
	})
}

func TestResolveArtifactSupportsArchived(t *testing.T) {
	e := setup(t)
	task := e.create("归档带产物", e.personal, "personal", model.OwnerAgent, "条款一", "条款二")
	if _, err := e.b.StartEntry(task.ID, "", ProgressInput{}); err != nil {
		t.Fatal(err)
	}
	docDir := filepath.Join(e.personal, "docs")
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(docDir, "归档 报告.md")
	if err := os.WriteFile(real, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(e.work, "越区.md"), filepath.Join(docDir, "归档越区.md")); err != nil {
		t.Fatal(err)
	}
	// 直接把产物写进任务文件再归档（与现役 ResolveArtifact 测试同款注入方式）。
	p := e.activePath(task.ID)
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	block := "artifacts:\n    - docs/归档 报告.md\n    - docs/归档越区.md\n"
	s := strings.Replace(string(body), "created:", block+"created:", 1)
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.b.Submit(task.ID, "", model.SubmitInput{Summary: "完成", Verification: "已验证"}); err != nil {
		t.Fatal(err)
	}
	if err := e.b.Accept(task.ID, ""); err != nil {
		t.Fatal(err)
	}

	t.Run("归档任务的正常产物放行", func(t *testing.T) {
		got, err := e.b.ResolveArtifact(task.ID, 1)
		if err != nil || got != real {
			t.Errorf("归档产物应解析为 %s，实际 %s %v", real, got, err)
		}
	})
	t.Run("归档任务的软链越区产物拒绝", func(t *testing.T) {
		_, err := e.b.ResolveArtifact(task.ID, 2)
		wantCode(t, err, model.CodeArtifactRejected)
	})
	t.Run("归档任务写操作仍拒绝", func(t *testing.T) {
		wantCode(t, e.b.Reject(task.ID, "", "原因"), model.CodeTaskNotFound)
		_, err := e.b.EditEntry(task.ID, "", editTestInput("改", "改", "改"))
		wantCode(t, err, model.CodeTaskNotFound)
	})
}

// editTestInput 构造一份最小编辑入参（标题/目标/下一步同名复用，清单原样继承两条）。
func editTestInput(title, goal, next string) model.EditInput {
	first, second := 1, 2
	return model.EditInput{
		Title: title, Goal: goal, Next: next,
		Checklist: []model.CheckEditItem{
			{SourceIndex: &first, Text: "条款一"},
			{SourceIndex: &second, Text: "条款二"},
		},
	}
}

func TestEditEntry(t *testing.T) {
	e := setup(t)
	task := e.create("待编辑", e.personal, "", "", "条款一", "条款二")

	t.Run("CAS 指纹校验", func(t *testing.T) {
		_, err := e.b.EditEntry(task.ID, "过期指纹", editTestInput("新标题", "新目标", ""))
		wantCode(t, err, model.CodeStaleSHA256)
	})
	t.Run("编辑成功并追加编辑日志", func(t *testing.T) {
		e2, err := e.b.EditEntry(task.ID, "", editTestInput("新标题", "新目标", "新下一步"))
		if err != nil {
			t.Fatal(err)
		}
		if e2.Task.Title != "新标题" || e2.Task.Goal != "新目标" || e2.Task.Next != "新下一步" {
			t.Errorf("字段应更新：%+v", e2.Task)
		}
		last := e2.Task.ReviewLog[len(e2.Task.ReviewLog)-1]
		if !strings.Contains(last, "[用户 编辑] 更新了标题、目标、下一步") {
			t.Errorf("编辑日志不符：%q", last)
		}
		if strings.Contains(strings.Join(e2.Task.ReviewLog, "\n"), "[用户 打回]") {
			t.Error("编辑日志绝不能出现打回字样")
		}
	})
	t.Run("无字段变化幂等成功且不追加日志", func(t *testing.T) {
		before := len(e.sha2Logs(t, task.ID))
		if _, err := e.b.EditEntry(task.ID, "", editTestInput("新标题", "新目标", "新下一步")); err != nil {
			t.Fatalf("幂等编辑应成功: %v", err)
		}
		if after := len(e.sha2Logs(t, task.ID)); after != before {
			t.Errorf("幂等编辑不得追加日志：前 %d 条，后 %d 条", before, after)
		}
	})
	t.Run("已暂停迁出活跃区后拒绝编辑", func(t *testing.T) {
		paused := e.create("暂停编辑对照", e.personal, "", "", "条款一", "条款二")
		if err := e.b.Pause(paused.ID, "", "原因", "条件"); err != nil {
			t.Fatal(err)
		}
		_, err := e.b.EditEntry(paused.ID, "", editTestInput("改", "改", "改"))
		wantCode(t, err, model.CodeTaskNotFound)
	})
}

// sha2Logs 读回任务的全部记录行。
func (e *env) sha2Logs(t *testing.T, id string) []string {
	t.Helper()
	got, _, err := e.b.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return got.ReviewLog
}

func TestScopeGetTaskDetail(t *testing.T) {
	e := setup(t)
	active := e.create("活跃详情", e.personal, "", "", "条款一", "条款二")
	if _, err := e.b.StartEntry(active.ID, "", ProgressInput{Platform: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if err := e.b.Submit(active.ID, "", model.SubmitInput{Summary: "完成", Verification: "已验证"}); err != nil {
		t.Fatal(err)
	}
	done := e.create("归档详情", e.personal, "", "", "条款一", "条款二")
	if _, err := e.b.StartEntry(done.ID, "", ProgressInput{}); err != nil {
		t.Fatal(err)
	}
	if err := e.b.Submit(done.ID, "", model.SubmitInput{Summary: "完成", Verification: "已验证"}); err != nil {
		t.Fatal(err)
	}
	if err := e.b.Accept(done.ID, ""); err != nil {
		t.Fatal(err)
	}
	paused := e.create("暂停详情", e.personal, "", "", "条款一", "条款二")
	if err := e.b.Pause(paused.ID, "", "等环境", "恢复后"); err != nil {
		t.Fatal(err)
	}
	other := e.create("别的分区", e.work, "", "", "条款一", "条款二")
	otherVoid := e.create("别的分区作废", e.work, "", "", "条款一", "条款二")
	if err := e.b.Void(otherVoid.ID, "", "误建"); err != nil {
		t.Fatal(err)
	}

	s := e.scope("personal")

	t.Run("活跃任务返回可用指纹", func(t *testing.T) {
		d, err := s.Get(active.ID)
		if err != nil {
			t.Fatal(err)
		}
		if d.Archived || d.Goal == "" || d.SHA256 == "" || len(d.ReviewLog) == 0 {
			t.Errorf("活跃详情应带目标、指纹与记录：archived=%v sha=%q logs=%d", d.Archived, d.SHA256, len(d.ReviewLog))
		}
		if d.Status != string(model.StatusReview) {
			t.Errorf("状态应为待验收，实际 %s", d.Status)
		}
	})
	t.Run("已暂停任务指纹置空", func(t *testing.T) {
		d, err := s.Get(paused.ID)
		if err != nil {
			t.Fatal(err)
		}
		if d.Archived || d.SHA256 != "" || d.PausedReason != "等环境" || d.ResumeWhen != "恢复后" {
			t.Errorf("暂停详情应带暂停字段且指纹置空：archived=%v sha=%q", d.Archived, d.SHA256)
		}
	})
	t.Run("已归档任务带 archived 标记与完整记录", func(t *testing.T) {
		d, err := s.Get(done.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !d.Archived || d.SHA256 != "" || d.Voided {
			t.Errorf("验收归档应 archived=true voided=false 指纹空：%+v", d.TaskView)
		}
		if !strings.Contains(d.LatestReviewNote, "验收通过") {
			t.Errorf("应能读回验收记录：%q", d.LatestReviewNote)
		}
	})
	t.Run("跨区活跃与归档一律 TASK_NOT_FOUND", func(t *testing.T) {
		_, err := s.Get(other.ID)
		wantCode(t, err, model.CodeTaskNotFound)
		_, err = s.Get(otherVoid.ID)
		wantCode(t, err, model.CodeTaskNotFound)
	})
	t.Run("不存在的编号同样 TASK_NOT_FOUND", func(t *testing.T) {
		_, err := s.Get("T-999")
		wantCode(t, err, model.CodeTaskNotFound)
	})
}

func TestCorruptedActiveFileDoesNotDrillDown(t *testing.T) {
	e := setup(t)
	task := e.archiveWithDate(t, "损坏对照", false, "2026-12-03")
	// 模拟 Move 中断残留：活跃文件被写坏，归档目录里还有同号副本。
	writeFile(t, e.activePath(task.ID), "这不是合法的任务文件")
	_, _, _, err := e.b.GetAny(task.ID)
	wantCode(t, err, model.CodeTaskFileInvalid)
	_, err = e.scope("personal").Get(task.ID)
	wantCode(t, err, model.CodeTaskFileInvalid)
}

func TestEditEntryIdempotentSkipsMutate(t *testing.T) {
	e := setup(t)
	task := e.create("幂等通知对照", e.personal, "", "", "条款一", "条款二")
	count := 0
	e.b.SetOnMutate(func() { count++ })
	in := editTestInput(task.Title, task.Goal, task.Next)
	if _, err := e.b.EditEntry(task.ID, "", in); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("幂等编辑不应触发写盘通知，实际 %d 次", count)
	}
	if _, err := e.b.EditEntry(task.ID, "", editTestInput("改个标题", task.Goal, task.Next)); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("有实质变化的编辑应恰好通知 1 次，实际 %d 次", count)
	}
}
