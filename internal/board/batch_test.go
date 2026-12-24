//go:build appapi

package board

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentboard/internal/events"
	"agentboard/internal/model"
	"agentboard/internal/store"
)

func (e *env) batchItems() []BatchAcceptItem {
	e.t.Helper()
	var items []BatchAcceptItem
	for _, name := range []string{"第一项", "第二项", "第三项"} {
		task := e.reviewTask(name)
		items = append(items, BatchAcceptItem{ID: task.ID, ExpectedSHA: e.sha(task.ID)})
	}
	return items
}

func TestBatchAccept(t *testing.T) {
	e := setup(t)
	items := e.batchItems()
	items[0].ID = " t1 "
	notifications := 0
	e.b.SetOnMutate(func() {
		notifications++
		// 回调内能立即重入目录锁，证明刷新发生在释放锁之后。
		if tasks, _, err := e.b.List(Filter{}); err != nil || len(tasks) != 0 {
			t.Errorf("通知时仍有活跃任务：%+v %v", tasks, err)
		}
	})
	out, err := e.b.BatchAccept(items)
	want := []string{"T-001", "T-002", "T-003"}
	if err != nil || out.Count != 3 || !slices.Equal(out.AcceptedIDs, want) || notifications != 1 || items[0].ID != " t1 " {
		t.Fatalf("结果或通知有误：%+v %v %d", out, err, notifications)
	}
	ev := e.eventsOf()
	if len(ev) != 3 {
		t.Fatalf("事件数：%+v", ev)
	}
	for i, id := range want {
		body := e.read(filepath.Join(store.DirArchiveDone, id+".md"))
		task, err := model.UnmarshalTask([]byte(body), id)
		if err != nil || task.Status != model.StatusDone || !strings.Contains(task.LatestReviewNote(), "[用户 验收通过]") ||
			ev[i].TaskID != id || ev[i].Type != events.TypeAccepted {
			t.Fatalf("归档或事件有误：%s %+v %+v %v", id, task, ev[i], err)
		}
	}
}

func TestBatchAcceptPreflight(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"过期", model.CodeStaleSHA256}, {"进行中", model.CodeInvalidTransition}, {"不存在", model.CodeTaskNotFound},
		{"跨组", model.CodeInvalidArgument}, {"跨区", model.CodeInvalidArgument},
		{"同号暂停残留", model.CodeArchiveConflict},
		{"空", model.CodeInvalidBatchSize}, {"超限", model.CodeInvalidBatchSize}, {"重复", model.CodeInvalidArgument},
		{"缺指纹", model.CodeMissingField}, {"非法编号", model.CodeInvalidField},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			items := e.batchItems()
			second := &items[1]
			switch tc.name {
			case "过期":
				if _, err := e.scope("personal").SubmitReview(SubmitInput{TaskID: second.ID, Summary: "已补交", Verification: "复验"}); err != nil {
					t.Fatal(err)
				}
			case "进行中", "跨组", "跨区":
				if err := e.b.update(second.ID, second.ExpectedSHA, func(task *model.Task) error {
					switch tc.name {
					case "进行中":
						task.Status = model.StatusDoing
					case "跨组":
						task.MainID = "M-001"
					case "跨区":
						task.Zone = "work"
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				second.ExpectedSHA = e.sha(second.ID)
			case "不存在":
				second.ID = "T-888"
			case "同号暂停残留":
				// 模拟暂停已落盘、删除活跃源文件前掉电。
				original := e.read(filepath.Join(store.DirTasks, second.ID+".md"))
				if err := e.b.Pause(second.ID, second.ExpectedSHA, "等反馈", "反馈后"); err != nil {
					t.Fatal(err)
				}
				writeFile(t, e.activePath(second.ID), original)
			case "空":
				items = nil
			case "超限":
				items = make([]BatchAcceptItem, 51)
			case "重复":
				second.ID = "1"
			case "缺指纹":
				second.ExpectedSHA = " \t "
			case "非法编号":
				second.ID = "../"
			}
			before := []string{e.sha("T-001"), e.sha("T-002"), e.sha("T-003")}
			beforeEvents := e.eventsOf()
			e.b.SetOnMutate(func() { t.Error("预检失败不应通知") })
			out, err := e.b.BatchAccept(items)
			wantCode(t, err, tc.code)
			if tc.name == "进行中" && !strings.Contains(err.Error(), second.ID) {
				t.Fatal("状态错误未指明任务", err)
			}
			done, readErr := os.ReadDir(filepath.Join(e.b.DataDir(), store.DirArchiveDone))
			after := []string{e.sha("T-001"), e.sha("T-002"), e.sha("T-003")}
			if readErr != nil || len(done) != 0 || !slices.Equal(before, after) || !slices.Equal(beforeEvents, e.eventsOf()) || out.Count != 0 || len(out.AcceptedIDs) != 0 {
				t.Fatal("预检失败不应改变任何活跃文件、归档或事件", readErr, out)
			}
		})
	}
}

func TestBatchAcceptSameMainAcrossDirectories(t *testing.T) {
	e := setup(t)
	items := e.batchItems()
	for i := range items {
		dir := mkdir(t, e.personal, items[i].ID)
		if err := e.b.update(items[i].ID, items[i].ExpectedSHA, func(task *model.Task) error {
			task.MainID, task.ProjectDir = "M-001", dir
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		items[i].ExpectedSHA = e.sha(items[i].ID)
	}
	if out, err := e.b.BatchAccept(items); err != nil || out.Count != len(items) {
		t.Fatalf("同一条主线的不同目录应可一起验收：%+v %v", out, err)
	}
}

func TestBatchAcceptPartialIOFailure(t *testing.T) {
	e := setup(t)
	items := e.batchItems()
	// 用目录占住第二个归档文件位置，稳定触发 rename 失败。
	if err := os.Mkdir(filepath.Join(e.b.DataDir(), store.DirArchiveDone, items[1].ID+".md"), 0o700); err != nil {
		t.Fatal(err)
	}
	notifications := 0
	e.b.SetOnMutate(func() { notifications++ })
	out, err := e.b.BatchAccept(items)
	if err == nil || !strings.HasPrefix(err.Error(), "已归档 1 项，后续中断，请刷新核对") || !strings.HasSuffix(err.Error(), "T-001") || notifications != 1 ||
		out.Count != 1 || !slices.Equal(out.AcceptedIDs, []string{"T-001"}) || len(e.eventsOf()) != 1 {
		t.Fatalf("中途失败须报告已完成项并刷新：%+v %v", out, err)
	}
	if _, err := os.Stat(e.activePath(items[0].ID)); !os.IsNotExist(err) {
		t.Fatal("第一项仍在活跃目录", err)
	}
	for _, item := range items[1:] {
		if e.sha(item.ID) != item.ExpectedSHA {
			t.Fatal("失败项或后续项被改写", item.ID)
		}
	}
}

func TestBatchAcceptConcurrent(t *testing.T) {
	e := setup(t)
	items := e.batchItems()
	result := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := e.b.BatchAccept(items)
			result <- err
		}()
	}
	a, b := <-result, <-result
	if a == nil {
		a, b = b, a
	}
	wantCode(t, a, model.CodeTaskNotFound)
	if b != nil || len(e.eventsOf()) != 3 {
		t.Fatalf("并发验收应仅成功一次：%v %v", a, b)
	}
}
