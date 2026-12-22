package board

import (
	"os"
	"path/filepath"
	"testing"

	"agentboard/internal/events"
	"agentboard/internal/model"
)

// reviewTask 造一张走到待验收的任务，供验收/打回类用例使用。
func (e *env) reviewTask(title string) *model.Task {
	e.t.Helper()
	t := e.create(title, e.personal, "personal", model.OwnerUser, "条款一", "条款二")
	s := e.scope("personal")
	if _, err := s.Upsert(UpsertInput{TaskID: t.ID, Platform: "Codex", CheckItems: []string{"1"}}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := s.SubmitReview(SubmitInput{TaskID: t.ID, Platform: "Codex", Summary: "完成", Verification: "已验"}); err != nil {
		e.t.Fatal(err)
	}
	fresh, _, err := e.b.Get(t.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return fresh
}

// eventsOf 读取数据目录里的全部事件。
func (e *env) eventsOf() []events.Event {
	e.t.Helper()
	log := events.OpenLog(e.b.DataDir())
	evs, err := log.ReadAll()
	if err != nil {
		e.t.Fatalf("读取事件: %v", err)
	}
	return evs
}

func TestWriteOpsAppendEvents(t *testing.T) {
	type step struct {
		name string
		run  func(e *env) error
		want events.Event
		// total 是本次操作序列应产生的事件总数；前置操作（如暂停）的事件也计入。
		total int
	}
	steps := []step{
		{
			name: "验收通过",
			run: func(e *env) error {
				t := e.reviewTask("被验收")
				return e.b.Accept(t.ID, e.sha(t.ID))
			},
			want:  events.Event{Type: events.TypeAccepted, Title: "被验收", Zone: "personal", Platform: "Codex"},
			total: 1,
		},
		{
			name: "打回",
			run: func(e *env) error {
				t := e.reviewTask("被打回")
				_, err := e.b.RejectEntry(t.ID, e.sha(t.ID), "字段 越界 返工")
				return err
			},
			want:  events.Event{Type: events.TypeRejected, Title: "被打回", Reason: "字段 越界 返工", Zone: "personal", Platform: "Codex"},
			total: 1,
		},
		{
			name: "作废",
			run: func(e *env) error {
				t := e.create("被作废", e.personal, "personal", model.OwnerUser, "a", "b")
				return e.b.Void(t.ID, e.sha(t.ID), "误建")
			},
			want:  events.Event{Type: events.TypeVoided, Title: "被作废", Reason: "误建", Zone: "personal"},
			total: 1,
		},
		{
			name: "暂停",
			run: func(e *env) error {
				t := e.create("被暂停", e.personal, "personal", model.OwnerUser, "a", "b")
				return e.b.Pause(t.ID, e.sha(t.ID), "等依赖", "依赖就绪")
			},
			want:  events.Event{Type: events.TypePaused, Title: "被暂停", Reason: "等依赖", Zone: "personal"},
			total: 1,
		},
		{
			name: "恢复",
			run: func(e *env) error {
				t := e.create("被恢复", e.personal, "personal", model.OwnerUser, "a", "b")
				if err := e.b.Pause(t.ID, e.sha(t.ID), "等依赖", "依赖就绪"); err != nil {
					return err
				}
				_, err := e.b.ResumeEntry(t.ID, e.sha(t.ID))
				return err
			},
			want:  events.Event{Type: events.TypeResumed, Title: "被恢复", Zone: "personal"},
			total: 2, // 前置的暂停也各发一条
		},
		{
			name: "开工带平台",
			run: func(e *env) error {
				t := e.create("被派发", e.personal, "personal", model.OwnerUser, "a", "b")
				_, err := e.b.StartEntry(t.ID, e.sha(t.ID), ProgressInput{Platform: "Antigravity"})
				return err
			},
			want:  events.Event{Type: events.TypeStarted, Title: "被派发", Zone: "personal", Platform: "Antigravity"},
			total: 1,
		},
	}
	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			e := setup(t)
			if err := st.run(e); err != nil {
				t.Fatalf("操作失败: %v", err)
			}
			evs := e.eventsOf()
			if len(evs) != st.total {
				t.Fatalf("应恰好追加 %d 条事件，得到 %d 条：%+v", st.total, len(evs), evs)
			}
			got := evs[len(evs)-1]
			want := st.want
			if got.Type != want.Type {
				t.Errorf("Type = %s，期望 %s", got.Type, want.Type)
			}
			if got.Title != want.Title {
				t.Errorf("Title = %q，期望 %q", got.Title, want.Title)
			}
			if got.Reason != want.Reason {
				t.Errorf("Reason = %q，期望 %q", got.Reason, want.Reason)
			}
			if got.Zone != want.Zone {
				t.Errorf("Zone = %q，期望 %q", got.Zone, want.Zone)
			}
			if got.Platform != want.Platform {
				t.Errorf("Platform = %q，期望 %q", got.Platform, want.Platform)
			}
			if got.ProjectDir != e.personal {
				t.Errorf("ProjectDir = %q，期望 %q", got.ProjectDir, e.personal)
			}
			if got.TaskID == "" || got.Seq != int64(st.total) || got.Timestamp == "" {
				t.Errorf("事件元数据不完整：%+v", got)
			}
		})
	}
}

func TestStartWithoutPlatformEmitsNothing(t *testing.T) {
	e := setup(t)
	tk := e.create("自开工", e.personal, "personal", model.OwnerUser, "a", "b")
	if _, err := e.b.StartEntry(tk.ID, e.sha(tk.ID), ProgressInput{}); err != nil {
		t.Fatalf("开工失败: %v", err)
	}
	if evs := e.eventsOf(); len(evs) != 0 {
		t.Errorf("未指定平台的开工不应产生事件：%+v", evs)
	}
}

func TestEventFailureDoesNotFailOperation(t *testing.T) {
	e := setup(t)
	// 把事件文件换成目录，让事件追加必然失败；主操作必须照常成功（容错降级）。
	if err := os.MkdirAll(filepath.Join(e.b.DataDir(), "events.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	tk := e.create("照常验收", e.personal, "personal", model.OwnerUser, "a", "b")
	if err := e.b.Void(tk.ID, e.sha(tk.ID), "误建"); err != nil {
		t.Fatalf("事件写入失败时主操作不应失败: %v", err)
	}
	if _, _, _, err := e.b.GetAny(tk.ID); err != nil {
		t.Fatalf("作废后的任务应可读: %v", err)
	}
}
