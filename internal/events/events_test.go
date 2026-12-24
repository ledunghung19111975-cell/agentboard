package events

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testLog(t *testing.T) (*Log, string) {
	t.Helper()
	dir := t.TempDir()
	return OpenLog(dir), dir
}

func TestAppendSeqMonotonicAndRead(t *testing.T) {
	log, _ := testLog(t)
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for i, typ := range []string{TypeAccepted, TypeRejected, TypeResumed} {
		reason := ""
		if typ == TypeRejected {
			reason = "接口 字段 越界"
		}
		if err := log.Append(base.Add(time.Duration(i)*time.Minute), typ, "T-00"+string(rune('1'+i)), "标题", "personal", "/tmp/p", "Codex", reason); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	evs, err := log.ReadAll()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if len(evs) != 3 {
		t.Fatalf("期望 3 条事件，得到 %d", len(evs))
	}
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Errorf("第 %d 条 seq = %d，期望 %d", i, ev.Seq, i+1)
		}
	}
	if evs[1].Reason != "接口 字段 越界" {
		t.Errorf("原因未原样保留：%q", evs[1].Reason)
	}
	seq, err := log.LatestSeq()
	if err != nil || seq != 3 {
		t.Errorf("LatestSeq = %d, %v；期望 3, nil", seq, err)
	}
}

func TestAppendReasonTruncatedToOneLine(t *testing.T) {
	log, _ := testLog(t)
	long := strings.Repeat("原", ReasonMaxRunes+50) + "\n第二行"
	if err := log.Append(time.Now(), TypeRejected, "T-001", "t", "personal", "/p", "", long); err != nil {
		t.Fatalf("Append: %v", err)
	}
	evs, _ := log.ReadAll()
	if got := evs[0].Reason; len([]rune(got)) != ReasonMaxRunes || strings.ContainsAny(got, "\n\r") {
		t.Errorf("原因未按 %d 字单行截断：%d 字", ReasonMaxRunes, len([]rune(got)))
	}
}

func TestAppendRollsOver(t *testing.T) {
	log, _ := testLog(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxLines+10; i++ {
		if err := log.Append(base.Add(time.Duration(i)*time.Second), TypeStarted, "T-001", "t", "personal", "/p", "Codex", ""); err != nil {
			t.Fatalf("Append #%d: %v", i, err)
		}
		if evs, _ := log.ReadAll(); len(evs) > maxLines+1 {
			t.Fatalf("第 %d 次追加后文件有 %d 条，超过单次裁剪余量", i+1, len(evs))
		}
	}
	evs, _ := log.ReadAll()
	if last := evs[len(evs)-1]; last.Seq != maxLines+10 {
		t.Errorf("最后一条 seq = %d，期望 %d", last.Seq, maxLines+10)
	}
	// seq 连续成窗：首条 seq = 末条 - 条数 + 1，裁剪只掐头不去中。
	if evs[0].Seq != evs[len(evs)-1].Seq-int64(len(evs))+1 {
		t.Errorf("事件窗口不连续：首条 %d 末条 %d 共 %d 条", evs[0].Seq, evs[len(evs)-1].Seq, len(evs))
	}
	if len(evs) < keepLines || len(evs) > maxLines {
		t.Errorf("滚动裁剪后条数应在 %d~%d 之间，实际 %d", keepLines, maxLines, len(evs))
	}
}

func TestAppendTrimsByAge(t *testing.T) {
	log, _ := testLog(t)
	// 170 条事件每小时一条：未到 200 条上限，但在第 169 条时最旧一条已超 7 天 → 按年龄裁剪。
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 170; i++ {
		if err := log.Append(base.Add(time.Duration(i)*time.Hour), TypeStarted, "T-001", "t", "personal", "/p", "Codex", ""); err != nil {
			t.Fatalf("Append #%d: %v", i, err)
		}
	}
	evs, _ := log.ReadAll()
	if len(evs) != keepLines {
		t.Fatalf("按年龄裁剪后应保留 %d 条，实际 %d 条", keepLines, len(evs))
	}
	if evs[0].Seq != 170-keepLines+1 {
		t.Errorf("裁剪后首条 seq = %d，期望 %d", evs[0].Seq, 170-keepLines+1)
	}
	// 不足保留条数时按字面语义全保留：最近 100 条窗口内的旧事件不丢。
	log2, _ := testLog(t)
	old := base.Add(-maxAge - 24*time.Hour)
	if err := log2.Append(old, TypeAccepted, "T-001", "旧", "personal", "/p", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := log2.Append(old.Add(maxAge+25*time.Hour), TypeAccepted, "T-002", "新", "personal", "/p", "", ""); err != nil {
		t.Fatal(err)
	}
	evs2, _ := log2.ReadAll()
	if len(evs2) != 2 {
		t.Errorf("窗口内不足 %d 条时应全部保留，得到 %d 条", keepLines, len(evs2))
	}
}

func TestReadAllMissingAndCorrupt(t *testing.T) {
	log, dir := testLog(t)
	evs, err := log.ReadAll()
	if err != nil || len(evs) != 0 {
		t.Fatalf("文件缺失应返回空且无错误：%v %v", evs, err)
	}
	seq, err := log.LatestSeq()
	if err != nil || seq != 0 {
		t.Fatalf("无事件 LatestSeq 应为 0：%d %v", seq, err)
	}
	// 损坏行与半行跳过，有效行保留。
	body := "{\"seq\":1,\"type\":\"accepted\"}\n半行{\"seq\":\n{\"seq\":2,\"type\":\"resumed\",\"task_id\":\"T-002\"}\n"
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	evs, err = log.ReadAll()
	if err != nil || len(evs) != 2 {
		t.Fatalf("损坏行应被跳过：%d %v", len(evs), err)
	}
	// 追加在损坏文件之后：seq 接最后一条有效记录。
	if err := log.Append(time.Now(), TypePaused, "T-003", "t", "personal", "/p", "", "r"); err != nil {
		t.Fatal(err)
	}
	evs, _ = log.ReadAll()
	if evs[len(evs)-1].Seq != 3 {
		t.Errorf("损坏文件后追加的 seq 应为 3，得到 %d", evs[len(evs)-1].Seq)
	}
}

func TestAppendFailureDoesNotPanicOnReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 不受目录权限限制")
	}
	log, dir := testLog(t)
	// 把事件文件换成目录，让追加必然失败；board 层会对这类失败做容错降级。
	if err := os.MkdirAll(filepath.Join(dir, fileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := log.Append(time.Now(), TypeAccepted, "T-001", "t", "personal", "/p", "", ""); err == nil {
		t.Fatal("事件文件是目录时应当报错")
	}
}

func TestCursorRoundTrip(t *testing.T) {
	_, dir := testLog(t)
	path := CursorFilePath(dir, "claude", "sess-abc")
	if path == CursorFilePath(dir, "codex", "sess-abc") || path == CursorFilePath(dir, "claude", "sess-abd") {
		t.Fatal("不同 provider 或 session 的游标路径必须不同")
	}
	if _, err := ReadCursor(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("游标缺失应返回 ErrNotExist：%v", err)
	}
	if err := WriteCursor(path, 42); err != nil {
		t.Fatalf("WriteCursor: %v", err)
	}
	if got, err := ReadCursor(path); err != nil || got != 42 {
		t.Fatalf("ReadCursor = %d, %v；期望 42, nil", got, err)
	}
	if err := WriteCursor(path, 50); err != nil {
		t.Fatal(err)
	}
	if got, _ := ReadCursor(path); got != 50 {
		t.Fatalf("覆盖写后应读到 50，得到 %d", got)
	}
	for _, raw := range []string{"不是数字", "-1", ""} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadCursor(path); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("损坏游标 %q 应与文件缺失区分：%v", raw, err)
		}
	}
	// 游标目录与文件权限收紧到 0600/0700。
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("游标文件权限应为 0600：%v", info.Mode().Perm())
	}
}

func TestCleanupCursors(t *testing.T) {
	_, dir := testLog(t)
	oldPath := CursorFilePath(dir, "claude", "old")
	freshPath := CursorFilePath(dir, "claude", "fresh")
	for _, p := range []string{oldPath, freshPath} {
		if err := WriteCursor(p, 1); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-maxAge - time.Hour)
	if err := os.Chtimes(oldPath, past, past); err != nil {
		t.Fatal(err)
	}
	CleanupCursors(dir, time.Now(), 20)
	if _, err := os.Stat(oldPath); !errors.Is(err, fs.ErrNotExist) {
		t.Error("过期游标应被删除")
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Errorf("未过期游标不应删除：%v", err)
	}
	// max=1 时一次最多删一个。
	if err := WriteCursor(oldPath, 1); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(oldPath, past, past); err != nil {
		t.Fatal(err)
	}
	another := CursorFilePath(dir, "codex", "stale")
	if err := WriteCursor(another, 1); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(another, past, past); err != nil {
		t.Fatal(err)
	}
	CleanupCursors(dir, time.Now(), 1)
	if _, err := os.Stat(oldPath); err == nil {
		t.Error("max=1 时应删除一个过期游标")
	}
}

func TestRelated(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},   // a 是 b 的祖先
		{"/a/b/c", "/a/b", true},   // b 是 a 的后代
		{"/a/b", "/a/bc", false},   // 前缀陷阱
		{"/a/b", "/a/b2/x", false}, // 前缀陷阱嵌套
		{"/a/b", "/a", true},
		{"/a", "/x", false},
	}
	for _, c := range cases {
		if got := Related(c.a, c.b); got != c.want {
			t.Errorf("Related(%q, %q) = %v，期望 %v", c.a, c.b, got, c.want)
		}
	}
}

func TestHighWaterSeqSurvivesTruncationAndOversizedLine(t *testing.T) {
	log, dir := testLog(t)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := log.Append(base, TypeStarted, "T-001", "t", "personal", "/p", "Codex", ""); err != nil {
			t.Fatal(err)
		}
	}
	// 清空 events.jsonl（但 events_seq.txt 保留高水位 3）→ 下一次 Append 必须从 4 开始，绝不回退到 1。
	if err := os.WriteFile(filepath.Join(dir, fileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	seq, err := log.AppendSeq(base, TypeAccepted, "T-002", "t2", "personal", "/p", "Codex", "")
	if err != nil {
		t.Fatalf("AppendSeq after truncate: %v", err)
	}
	if seq != 4 {
		t.Fatalf("清空日志后 seq 应单调续接为 4，得到 %d", seq)
	}

	// 写入超过 1 MiB 的单行损坏数据，确认 ReadAll 与 AppendSeq 跳过超长行而不失败。
	oversized := strings.Repeat("x", maxLineSize+4096) + "\n"
	valid := `{"seq":4,"ts":"2026-12-22T10:00:00Z","type":"accepted","task_id":"T-002","title":"t2","zone":"personal","project_dir":"/p"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(oversized+valid), 0o600); err != nil {
		t.Fatal(err)
	}
	evs, err := log.ReadAll()
	if err != nil {
		t.Fatalf("超长损坏行不应导致 ReadAll 报错：%v", err)
	}
	if len(evs) != 1 || evs[0].Seq != 4 {
		t.Fatalf("应跳过超长损坏行并保留有效记录：%+v", evs)
	}
	seq2, err := log.AppendSeq(base, TypeRejected, "T-003", "t3", "personal", "/p", "Codex", "r")
	if err != nil || seq2 != 5 {
		t.Fatalf("超长损坏行后 AppendSeq 应成功且 seq=5，得到 seq=%d err=%v", seq2, err)
	}
}
