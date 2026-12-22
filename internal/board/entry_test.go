package board

import (
	"os"
	"path/filepath"
	"testing"

	"agentboard/internal/model"
	"agentboard/internal/store"
)

func TestEntryWritersAndListEntries(t *testing.T) {
	e := setup(t)
	created, err := e.b.CreateEntry(model.CreateInput{Title: "入口任务", ProjectDir: e.personal, Checklist: []string{"甲", "乙"}})
	if err != nil {
		t.Fatal(err)
	}
	_, diskSHA, err := e.b.Get(created.Task.ID)
	if err != nil || diskSHA != created.SHA256 {
		t.Fatalf("CreateEntry 返回的指纹应与磁盘一致：%q vs %q (%v)", created.SHA256, diskSHA, err)
	}
	entries, _, err := e.b.ListEntries(Filter{Zone: "personal"})
	if err != nil || len(entries) != 1 || entries[0].SHA256 != created.SHA256 {
		t.Fatalf("ListEntries 应带指纹：%+v %v", entries, err)
	}

	started, err := e.b.StartEntry(created.Task.ID, created.SHA256, ProgressInput{Platform: "Codex"})
	if err != nil || started.Task.Status != model.StatusDoing || started.SHA256 == created.SHA256 {
		t.Fatalf("StartEntry 应同锁返回新指纹：%+v %v", started, err)
	}
	submitted, err := e.b.SubmitEntry(started.Task.ID, started.SHA256, model.SubmitInput{Summary: "完成", Verification: "核对"})
	if err != nil || submitted.Task.Status != model.StatusReview {
		t.Fatalf("SubmitEntry 应同锁返回新指纹：%+v %v", submitted, err)
	}
	rejected, err := e.b.RejectEntry(submitted.Task.ID, submitted.SHA256, "重做")
	if err != nil || rejected.Task.Status != model.StatusDoing {
		t.Fatalf("RejectEntry 应同锁返回新指纹：%+v %v", rejected, err)
	}
	submitted2, err := e.b.SubmitEntry(rejected.Task.ID, rejected.SHA256, model.SubmitInput{Summary: "再次", Verification: "v2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.b.Accept(submitted2.Task.ID, submitted2.SHA256); err != nil {
		t.Fatal(err)
	}
	donePath := filepath.Join(e.b.DataDir(), store.DirArchiveDone, submitted2.Task.ID+".md")
	if data, err := os.ReadFile(donePath); err != nil || len(data) == 0 {
		t.Fatalf("Accept 后归档文件应存在：%v", err)
	}

	// 暂停 / 恢复 / 作废。
	second, err := e.b.CreateEntry(model.CreateInput{Title: "第二张", ProjectDir: e.personal, Checklist: []string{"甲", "乙"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.b.Pause(second.Task.ID, second.SHA256, "等等", "条件满足"); err != nil {
		t.Fatal(err)
	}
	pausedPath := filepath.Join(e.b.DataDir(), store.DirArchivePaused, second.Task.ID+".md")
	pausedData, err := os.ReadFile(pausedPath)
	if err != nil {
		t.Fatal(err)
	}
	withPaused, _, err := e.b.ListEntries(Filter{IncludePaused: true})
	if err != nil || len(withPaused) != 1 || withPaused[0].SHA256 != store.SHA256Hex(pausedData) {
		t.Fatalf("ListEntries(IncludePaused) 应包含暂停任务且指纹等于归档文件：%+v %v", withPaused, err)
	}
	resumed, err := e.b.ResumeEntry(second.Task.ID, withPaused[0].SHA256)
	if err != nil || resumed.Task.Status != model.StatusDoing {
		t.Fatalf("ResumeEntry 应同锁返回指纹：%+v %v", resumed, err)
	}
	if err := e.b.Void(second.Task.ID, resumed.SHA256, "误建"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.b.DataDir(), store.DirArchiveDone, second.Task.ID+".md")); err != nil {
		t.Fatalf("Void 后归档文件应存在：%v", err)
	}
}

func TestResolveZoneForDir(t *testing.T) {
	e := setup(t)
	// 给 personal 分区加一个 deny_roots 子目录。
	secret := filepath.Join(e.personal, "secret")
	if err := os.MkdirAll(secret, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := *e.b.cfg
	cfg.Zones = model.Zones{
		{Name: "personal", AllowRoots: []string{filepath.Dir(e.personal)}, DenyRoots: []string{secret}},
		{Name: "work", AllowRoots: []string{e.work}},
	}
	b, err := Open(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	zone, resolved, err := b.ResolveZoneForDir(e.personal)
	if err != nil || zone != "personal" || resolved != e.personal {
		t.Fatalf("应命中 personal：%q %q %v", zone, resolved, err)
	}
	if _, _, err := b.ResolveZoneForDir(secret); err == nil {
		t.Fatal("deny_roots 应被拒绝")
	} else if be, ok := model.AsError(err); !ok || be.Code != model.CodeZoneDenied {
		t.Fatalf("deny_roots 应返回 ZONE_DENIED，实际 %v", err)
	}
	if _, _, err := b.ResolveZoneForDir(e.outside); err == nil {
		t.Fatal("分区外应被拒绝")
	} else if be, ok := model.AsError(err); !ok || be.Code != model.CodeZoneNotFound {
		t.Fatalf("分区外应返回 ZONE_NOT_FOUND，实际 %v", err)
	}
	file := filepath.Join(e.personal, "文件.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.ResolveZoneForDir(file); err == nil {
		t.Fatal("文件应被拒绝")
	} else if be, ok := model.AsError(err); !ok || be.Code != model.CodeInvalidField {
		t.Fatalf("文件应返回 INVALID_FIELD，实际 %v", err)
	}

	// deny_root 配置在 allow_roots 之外时，应返回 ZONE_NOT_FOUND 而不是误报 ZONE_DENIED。
	outerDeny := filepath.Join(e.outside, "denied-outside")
	if err := os.MkdirAll(outerDeny, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Zones = model.Zones{
		{Name: "personal", AllowRoots: []string{filepath.Dir(e.personal)}, DenyRoots: []string{secret, outerDeny}},
		{Name: "work", AllowRoots: []string{e.work}},
	}
	bOuter, err := Open(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := bOuter.ResolveZoneForDir(outerDeny); err == nil {
		t.Fatal("allow_roots 外的 deny_root 仍应拒绝")
	} else if be, ok := model.AsError(err); !ok || be.Code != model.CodeZoneNotFound {
		t.Fatalf("allow_roots 外的 deny_root 应返回 ZONE_NOT_FOUND，实际 %v", err)
	}

	resolvedRoot, err := model.ResolvePath(e.root)
	if err != nil {
		t.Fatal(err)
	}
	overlap := &cfg
	overlap.Zones = model.Zones{
		{Name: "a", AllowRoots: []string{resolvedRoot}},
		{Name: "b", AllowRoots: []string{e.personal}},
	}
	b2, err := Open(overlap)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b2.ResolveZoneForDir(e.personal); err == nil {
		t.Fatal("重叠分区应被拒绝")
	} else if be, ok := model.AsError(err); !ok || be.Code != model.CodeZoneAmbiguous {
		t.Fatalf("重叠分区应返回 ZONE_AMBIGUOUS，实际 %v", err)
	}
}

// 确认 ListEntries 读取到的活跃与暂停任务指纹均与磁盘文件一致。
func TestEntrySHAMatchesFile(t *testing.T) {
	e := setup(t)
	active, err := e.b.CreateEntry(model.CreateInput{Title: "校验活跃指纹", ProjectDir: e.personal, Checklist: []string{"甲", "乙"}})
	if err != nil {
		t.Fatal(err)
	}
	pausedTask, err := e.b.CreateEntry(model.CreateInput{Title: "校验暂停指纹", ProjectDir: e.personal, Checklist: []string{"甲", "乙"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.b.Pause(pausedTask.Task.ID, pausedTask.SHA256, "暂缓", "下周"); err != nil {
		t.Fatal(err)
	}
	entries, _, err := e.b.ListEntries(Filter{IncludePaused: true})
	if err != nil || len(entries) != 2 {
		t.Fatalf("ListEntries 应返回 2 条：%+v %v", entries, err)
	}
	activeData, err := os.ReadFile(filepath.Join(e.b.DataDir(), store.DirTasks, active.Task.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	pausedData, err := os.ReadFile(filepath.Join(e.b.DataDir(), store.DirArchivePaused, pausedTask.Task.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].SHA256 != store.SHA256Hex(activeData) || active.SHA256 != store.SHA256Hex(activeData) {
		t.Errorf("活跃任务指纹应与落盘内容一致")
	}
	if entries[1].SHA256 != store.SHA256Hex(pausedData) {
		t.Errorf("暂停任务指纹应与归档文件一致")
	}
}
