package board

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentboard/internal/model"
	"agentboard/internal/store"
)

func (e *env) mainLine(dir string) MainEntry {
	e.t.Helper()
	m, err := e.b.CreateMainEntry(model.CreateMainInput{Title: "长期迭代", ProjectDir: dir})
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

func TestMainLifecycle(t *testing.T) {
	e := setup(t)
	calls := 0
	e.b.SetOnMutate(func() { calls++ })
	m := e.mainLine(e.personal)
	if m.Main.ID != "M-001" || calls != 1 {
		t.Fatal(m, calls)
	}
	same, err := e.b.EditMainEntry("m1", m.SHA256, model.EditMainInput{Title: m.Main.Title})
	if err != nil || same.SHA256 != m.SHA256 || calls != 1 {
		t.Fatal(same, calls, err)
	}
	goal := "里程碑"
	m, err = e.b.EditMainEntry("1", m.SHA256, model.EditMainInput{Title: "新版", Goal: &goal})
	if err != nil || calls != 2 {
		t.Fatal(m, calls, err)
	}
	_, err = e.b.FinishMainEntry("1", same.SHA256)
	wantCode(t, err, model.CodeStaleSHA256)
	task := e.create("卡", e.personal, "", "", "一", "二")
	bound, err := e.b.SetTaskMainEntry(task.ID, e.sha(task.ID), "M-1")
	if err != nil || bound.MainTitle != "新版" || calls != 4 {
		t.Fatal(bound, err, calls)
	}
	sameTask, err := e.b.SetTaskMainEntry(task.ID, bound.SHA256, "M-001")
	if err != nil || sameTask.SHA256 != bound.SHA256 || calls != 4 {
		t.Fatal(sameTask, err, calls)
	}
	done, err := e.b.FinishMainEntry("1", m.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.b.CreateEntry(model.CreateInput{Title: "新卡", MainID: m.Main.ID, ProjectDir: e.personal, Checklist: []string{"甲", "乙"}})
	wantCode(t, err, model.CodeMainArchived)
	entries, _, err := e.b.ListEntries(Filter{})
	if err != nil || len(entries) != 1 || entries[0].MainTitle != "新版" {
		t.Fatal(entries, err)
	}
	stale := e.read("archive/mains/M-001.md")
	reopened, err := e.b.ReopenMainEntry("1", done.SHA256)
	if err != nil || reopened.Main.Status != model.MainStatusActive {
		t.Fatal(err, reopened)
	}
	path := filepath.Join(e.b.DataDir(), "archive/mains/M-001.md")
	writeFile(t, path, stale)
	_, mains, _, err := e.b.SnapshotEntries(true)
	if err != nil || len(mains) != 1 || mains[0].TodoCount != 1 {
		t.Fatal(mains, err)
	}
	_, err = e.b.ReopenMainEntry("1", done.SHA256)
	wantCode(t, err, model.CodeInvalidTransition)
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("未清理双副本", err)
	}
	if err := e.b.Pause(task.ID, "", "暂缓", "稍后"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.b.SetTaskMainEntry(task.ID, "", ""); err == nil {
		t.Fatal("暂停卡被改绑")
	}
}

func TestDamagedActiveHidesStaleArchive(t *testing.T) {
	e := setup(t)
	m := e.mainLine(e.personal)
	src := e.reviewTask("第一棒")
	bound, err := e.b.SetTaskMainEntry(src.ID, "", m.Main.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.b.Accept(src.ID, bound.SHA256); err != nil {
		t.Fatal(err)
	}
	writeFile(t, e.activePath(src.ID), "broken")
	_, lines, w, err := e.b.SnapshotEntries(true)
	if err != nil || len(w) == 0 || len(lines) != 1 || lines[0].DoneCount != 0 {
		t.Fatal(lines, w, err)
	}
	tl, err := e.b.GetMainTimeline(m.Main.ID)
	if err != nil || len(tl.HistoryTasks) != 0 {
		t.Fatal(tl, err)
	}
	if _, err := e.b.FinishMainEntry(m.Main.ID, m.SHA256); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(e.b.DataDir(), "mains", m.Main.ID+".md"), "broken")
	_, lines, w, err = e.b.SnapshotEntries(true)
	if err != nil || len(w) < 2 || len(lines) != 0 {
		t.Fatal(lines, w, err)
	}
}

func TestMainPermissionsNarrowed(t *testing.T) {
	e := setup(t)
	dir := mkdir(t, e.personal, "hidden")
	m := e.mainLine(dir)
	a := e.create("关联", e.personal, "", "", "一", "二")
	b := e.create("独立", e.personal, "", "", "一", "二")
	if _, err := e.b.SetTaskMainEntry(a.ID, "", m.Main.ID); err != nil {
		t.Fatal(err)
	}
	z := e.zone("personal")
	z.DenyRoots = []string{dir}
	s := e.b.Scope(z, e.personal)
	tasks, lines, err := s.ListWithMains(ListInput{})
	if err != nil || len(lines) != 0 || len(tasks) != 2 || tasks[0].MainTitle != "" {
		t.Fatal(tasks, lines, err)
	}
	got, err := s.Get(a.ID)
	if err != nil || got.MainTitle != "" {
		t.Fatal(got, err)
	}
	_, err = s.Upsert(UpsertInput{TaskID: b.ID, MainID: m.Main.ID, Platform: "Codex"})
	wantCode(t, err, model.CodeMainNotFound)
	for _, root := range []string{dir, e.work} {
		link := filepath.Join(root, "bridge")
		leaf := filepath.Base(root)
		if err := os.Symlink(e.personal, link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(e.personal, filepath.Join(e.personal, "inner-"+leaf)); err != nil {
			t.Fatal(err)
		}
		_, err = e.b.CreateMainEntry(model.CreateMainInput{Title: "越界", ProjectDir: filepath.Join(link, "inner-"+leaf)})
		wantCode(t, err, model.CodeZoneDenied)
	}
}

func TestMainSymlinkBoundaries(t *testing.T) {
	for _, kind := range []string{"跨区", "禁区"} {
		t.Run(kind, func(t *testing.T) {
			e := setup(t)
			dir := mkdir(t, e.personal, "项目")
			m := e.mainLine(dir)
			done, err := e.b.FinishMainEntry(m.Main.ID, m.SHA256)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(dir, dir+".old"); err != nil {
				t.Fatal(err)
			}
			target := e.work
			if kind == "禁区" {
				target = e.personal
				e.zone("personal").DenyRoots = []string{dir}
			}
			if err := os.Symlink(target, dir); err != nil {
				t.Fatal(err)
			}
			_, err = e.b.CreateMainEntry(model.CreateMainInput{Title: "拒绝", ProjectDir: dir})
			wantCode(t, err, model.CodeZoneDenied)
			_, err = e.b.ReopenMainEntry(m.Main.ID, done.SHA256)
			wantCode(t, err, model.CodeZoneDenied)
			if e.read("main_counter.txt") != "1\n" {
				t.Fatal("非法主线耗号")
			}
		})
	}
}

func TestRelayAndSnapshot(t *testing.T) {
	for _, status := range []model.Status{model.StatusTodo, model.StatusPaused} {
		t.Run(string(status), func(t *testing.T) {
			e := setup(t)
			m := e.mainLine(e.personal)
			src := e.reviewTask("阶段一")
			bound, err := e.b.SetTaskMainEntry(src.ID, "", m.Main.ID)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			e.b.SetOnMutate(func() { calls++ })
			in := &FollowUpInput{Title: "阶段二", InitialStatus: status}
			_, err = e.b.AcceptWithFollowUp(src.ID, "stale", in)
			wantCode(t, err, model.CodeStaleSHA256)
			out, err := e.b.AcceptWithFollowUp(src.ID, bound.SHA256, in)
			if err != nil || out.Spawned == nil || calls != 1 {
				t.Fatal(out, err, calls)
			}
			next := out.Spawned
			if next.MainTitle != m.Main.Title || next.Task.FromTaskID != src.ID || next.Task.ProjectDir != src.ProjectDir || next.Task.Status != status || next.Task.ID != "T-002" || e.sha(next.Task.ID) != next.SHA256 {
				t.Fatal(next)
			}
			evs := e.eventsOf()
			if len(evs) == 0 || evs[len(evs)-1].Reason != "已派生下一步 T-002" {
				t.Fatal(evs)
			}
			entries, mains, w, err := e.b.SnapshotEntries(false)
			if err != nil || len(w) != 0 || len(mains) != 1 || mains[0].DoneCount != 1 {
				t.Fatal(mains, w, err)
			}
			if status == model.StatusPaused && (mains[0].PausedCount != 1 || len(entries) != 0) {
				t.Fatal(entries, mains)
			}
			if status == model.StatusTodo && (mains[0].TodoCount != 1 || len(entries) != 1) {
				t.Fatal(entries, mains)
			}
			timeline, err := e.b.GetMainTimeline("1")
			if err != nil || len(timeline.HistoryTasks) != 1 || len(timeline.ActiveTasks) != 1 || !strings.Contains(timeline.HistoryTasks[0].Task.LatestReviewNote(), "已派生下一步 T-002（阶段二）") {
				t.Fatal(timeline, err)
			}
			archived, total, _, err := e.b.ListArchivedEntries(ArchivedFilter{Query: m.Main.Title})
			if err != nil || total != 1 || archived[0].MainTitle != m.Main.Title {
				t.Fatal(archived, total, err)
			}
			// 模拟删源中断：两侧均有已发布副本，再次派生必须被拦截。
			data, _ := model.MarshalTask(&bound.Task)
			writeFile(t, e.activePath(src.ID), string(data))
			_, err = e.b.AcceptWithFollowUp(src.ID, "", in)
			wantCode(t, err, model.CodeArchiveConflict)
			if e.read("counter.txt") != "2\n" {
				t.Fatal("重复派生消耗编号")
			}
			_, mains, _, err = e.b.SnapshotEntries(true)
			if err != nil || mains[0].DoneCount != 0 || mains[0].ReviewCount != 1 {
				t.Fatal(mains, err)
			}
		})
	}
}

func TestRelayMainLossAndValidation(t *testing.T) {
	e := setup(t)
	m := e.mainLine(e.personal)
	src := e.reviewTask("源")
	bound, err := e.b.SetTaskMainEntry(src.ID, "", m.Main.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.b.DataDir(), "mains", m.Main.ID+".md")
	orig := e.read("mains/" + m.Main.ID + ".md")
	writeFile(t, path, "损坏")
	_, err = e.b.AcceptWithFollowUp(src.ID, bound.SHA256, &FollowUpInput{Title: "下棒"})
	wantCode(t, err, model.CodeMainFileInvalid)
	writeFile(t, path, orig)
	if _, err := e.b.FinishMainEntry(m.Main.ID, m.SHA256); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []FollowUpInput{{Title: "下棒", MainID: &m.Main.ID}, {Title: "下棒", InitialStatus: model.StatusReview}, {Title: "下棒", Checklist: []string{"一"}}, {Title: "下棒", Owner: "未知"}, {Title: "下棒", Goal: strings.Repeat("x", 2001)}} {
		if _, err := e.b.AcceptWithFollowUp(src.ID, "", &bad); err == nil {
			t.Fatal(bad)
		}
	}
	if e.read("counter.txt") != "1\n" {
		t.Fatal("无效输入消耗编号")
	}
	out, err := e.b.AcceptWithFollowUp(src.ID, bound.SHA256, &FollowUpInput{Title: "下棒"})
	if err != nil || !out.InheritedMainDropped || out.Spawned.Task.MainID != "" {
		t.Fatal(out, err)
	}
}

func TestSnapshotWithoutMainSkipsDone(t *testing.T) {
	e := setup(t)
	done := filepath.Join(e.b.DataDir(), store.DirArchiveDone)
	if err := os.Rename(done, done+".disabled"); err != nil {
		t.Fatal(err)
	}
	if _, _, w, err := e.b.SnapshotEntries(false); err != nil || len(w) > 0 {
		t.Fatal(err, w)
	}
	e.mainLine(e.personal)
	if _, _, _, err := e.b.SnapshotEntries(false); err == nil {
		t.Fatal("有主线时应读取归档")
	}
}

type relayFault struct {
	*store.Tx
	step int
}

func (f relayFault) WriteNewTaskFile(sub, id string, data []byte) error {
	if f.step == 2 {
		return errors.New("模拟写失败")
	}
	err := f.Tx.WriteNewTaskFile(sub, id, data)
	if f.step == 4 && err == nil {
		return errors.Join(store.ErrNewTaskPublished, errors.New("模拟发布后回读失败"))
	}
	return err
}
func (f relayFault) RemoveFile(sub, id string) error {
	if f.step == 3 && sub == store.DirTasks {
		return errors.New("模拟删源失败")
	}
	return f.Tx.RemoveFile(sub, id)
}

func TestPersistRelayFailures(t *testing.T) {
	for _, step := range []int{2, 3, 4} {
		e := setup(t)
		src := e.reviewTask("第一棒")
		next, err := model.NewFollowUpTask("T-002", src.ID, model.FollowUpTaskInput{Zone: src.Zone, ProjectDir: src.ProjectDir, Title: "第二棒", Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if err := model.ApplyAccept(src, time.Now(), model.ActorHuman); err != nil {
			t.Fatal(err)
		}
		err = e.b.st.WithLock(func(tx *store.Tx) error {
			_, err := persistRelay(relayFault{tx, step}, src, next)
			if err == nil {
				t.Fatal("故障未上报")
			}
			orig, _, err := tx.Get(src.ID)
			if err != nil || orig.Status != model.StatusReview {
				t.Fatal("活跃源丢失", orig, err)
			}
			_, _, a := tx.GetDone(src.ID)
			_, _, n := tx.Get(next.ID)
			if step == 2 {
				wantCode(t, a, model.CodeTaskNotFound)
				wantCode(t, n, model.CodeTaskNotFound)
			} else if a != nil || n != nil {
				t.Fatal("发布后校验失败或删源失败不能回滚已发布文件", a, n)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
