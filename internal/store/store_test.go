package store

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentboard/internal/model"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatalf("打开数据目录失败: %v", err)
	}
	return st
}

func input() model.CreateInput {
	return model.CreateInput{
		Title: "并发建卡", Zone: "personal", ProjectDir: "/projects/demo", Platform: "Codex",
		Checklist: []string{"条款一", "条款二"}, Actor: model.ActorMCP, Now: time.Now(),
	}
}

func mustCode(t *testing.T, err error, code string) {
	t.Helper()
	e, ok := model.AsError(err)
	if !ok || e.Code != code {
		t.Fatalf("想要业务错误 %s，实际 %v", code, err)
	}
}

// create 在锁内分配编号并落盘一张卡。
func create(st *Store) (string, error) {
	var id string
	err := st.WithLock(func(tx *Tx) error {
		var err error
		if id, err = tx.NextID(); err != nil {
			return err
		}
		task, err := model.NewTask(id, input())
		if err != nil {
			return err
		}
		_, err = tx.Save(task, "")
		return err
	})
	return id, err
}

// 验收 ②：10 个 goroutine 并发建卡，编号零重复且连续。
func TestConcurrentCreateNoIDCollision(t *testing.T) {
	st := newStore(t)
	const workers, perWorker = 10, 10
	ids := make(chan string, workers*perWorker)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id, err := create(st)
				if err != nil {
					t.Errorf("建卡失败: %v", err)
					return
				}
				ids <- id
			}
		}()
	}
	wg.Wait()
	close(ids)

	seen := make(map[string]bool, workers*perWorker)
	for id := range ids {
		if seen[id] {
			t.Errorf("编号重复：%s", id)
		}
		seen[id] = true
	}
	for i := 1; i <= workers*perWorker; i++ {
		if id := fmt.Sprintf("T-%03d", i); !seen[id] {
			t.Errorf("缺少 %s", id)
		}
	}
	var entries []Entry
	var warnings []string
	if err := st.WithLock(func(tx *Tx) error {
		var err error
		entries, warnings, err = tx.List()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(entries) != workers*perWorker || len(warnings) != 0 {
		t.Errorf("落盘任务 %d 个、告警 %d 条，想要 %d 个、0 条：%v", len(entries), len(warnings), workers*perWorker, warnings)
	}
}

// 验收 ②：counter.txt 缺失、滞后或被写坏时，靠目录扫描兜底，不撞号。
func TestNextIDSurvivesBrokenCounter(t *testing.T) {
	st := newStore(t)
	for _, id := range []string{"T-001", "T-002", "T-003"} {
		if err := st.WithLock(func(tx *Tx) error {
			task, err := model.NewTask(id, input())
			if err != nil {
				return err
			}
			_, err = tx.Save(task, "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 模拟切分支或手改文件：直接出现一个更大的编号，counter 仍停在 4。
	if err := st.WithLock(func(tx *Tx) error {
		task, _ := model.NewTask("T-007", input())
		_, err := tx.Save(task, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	counter := filepath.Join(st.Dir(), "counter.txt")

	steps := []struct {
		name string
		arr  func()
	}{
		{"counter 滞后", func() { os.WriteFile(counter, []byte("3\n"), 0o600) }},
		{"counter 缺失", func() { os.Remove(counter) }},
		{"counter 被写成垃圾", func() { os.WriteFile(counter, []byte("不是数字"), 0o600) }},
		{"编号只在已完成归档里", func() {
			if err := st.WithLock(func(tx *Tx) error {
				return tx.Move("T-007", "", DirTasks, DirArchiveDone, []byte("x"))
			}); err != nil {
				t.Fatal(err)
			}
			os.Remove(counter)
		}},
		{"编号只在暂停归档里", func() {
			if err := st.WithLock(func(tx *Tx) error {
				return tx.Move("T-007", "", DirArchiveDone, DirArchivePaused, []byte("x"))
			}); err != nil {
				t.Fatal(err)
			}
			os.WriteFile(counter, []byte("1"), 0o600)
		}},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			step.arr()
			var id string
			if err := st.WithLock(func(tx *Tx) error {
				var err error
				id, err = tx.NextID()
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if id != "T-008" {
				t.Errorf("下一个编号应为 T-008，实际 %s", id)
			}
		})
	}
}

// 验收 ②：CAS 拦住拿着旧指纹的写入。
func TestSaveCAS(t *testing.T) {
	st := newStore(t)
	var task *model.Task
	var first, second string
	if err := st.WithLock(func(tx *Tx) error {
		var err error
		if task, err = model.NewTask("T-001", input()); err != nil {
			return err
		}
		if first, err = tx.Save(task, ""); err != nil {
			return err
		}
		task.Checklist[0].Checked = true
		second, err = tx.Save(task, first)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if first == "" || first == second {
		t.Fatalf("内容变了指纹应变化：%q / %q", first, second)
	}

	err := st.WithLock(func(tx *Tx) error {
		_, err := tx.Save(task, first)
		return err
	})
	mustCode(t, err, model.CodeStaleSHA256)

	// 指纹大小写不敏感；不传指纹表示调用方不做 CAS，放行。
	for _, sha := range []string{strings.ToUpper(second), "", "  " + second + "  "} {
		if err := st.WithLock(func(tx *Tx) error {
			_, err := tx.Save(task, sha)
			return err
		}); err != nil {
			t.Errorf("指纹 %q 应放行: %v", sha, err)
		}
	}

	// 新任务不存在于磁盘，带了指纹则说明调用方的认知已过期。
	err = st.WithLock(func(tx *Tx) error {
		fresh, _ := model.NewTask("T-002", input())
		_, err := tx.Save(fresh, first)
		return err
	})
	mustCode(t, err, model.CodeStaleSHA256)

	err = st.WithLock(func(tx *Tx) error {
		bad, _ := model.NewTask("T-999", input())
		bad.ID = "../逃逸"
		_, err := tx.Save(bad, "")
		return err
	})
	mustCode(t, err, model.CodeInvalidField)
}

func TestMoveArchiveThenRestore(t *testing.T) {
	st := newStore(t)
	var sha string
	var task *model.Task
	if err := st.WithLock(func(tx *Tx) error {
		var err error
		if task, err = model.NewTask("T-001", input()); err != nil {
			return err
		}
		sha, err = tx.Save(task, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	archived, _ := model.MarshalTask(task)

	t.Run("过期指纹不归档", func(t *testing.T) {
		err := st.WithLock(func(tx *Tx) error {
			return tx.Move("T-001", "过期指纹", DirTasks, DirArchivePaused, archived)
		})
		mustCode(t, err, model.CodeStaleSHA256)
		if _, err := os.Stat(filepath.Join(st.Dir(), DirTasks, "T-001.md")); err != nil {
			t.Error("源文件应原样保留")
		}
	})

	t.Run("先写归档并回读，再删源文件", func(t *testing.T) {
		if err := st.WithLock(func(tx *Tx) error {
			return tx.Move("T-001", sha, DirTasks, DirArchivePaused, archived)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(st.Dir(), DirTasks, "T-001.md")); !os.IsNotExist(err) {
			t.Error("归档后源文件应被移除")
		}
		got, err := os.ReadFile(filepath.Join(st.Dir(), DirArchivePaused, "T-001.md"))
		if err != nil || string(got) != string(archived) {
			t.Errorf("归档内容不符：%v", err)
		}
		var paused *model.Task
		var psha string
		if err := st.WithLock(func(tx *Tx) error {
			var err error
			paused, psha, err = tx.GetPaused("T-001")
			return err
		}); err != nil || paused.ID != "T-001" || psha != SHA256Hex(archived) {
			t.Errorf("读取暂停归档失败：%v %v", paused, err)
		}
		err = st.WithLock(func(tx *Tx) error {
			_, _, err := tx.Get("T-001")
			return err
		})
		if err == nil {
			t.Error("归档后不应再出现在活跃任务里")
		}
	})

	t.Run("活跃任务落盘时清掉同编号的归档残留", func(t *testing.T) {
		// 此刻归档里有 T-001、活跃目录里没有；模拟上次归档中断后任务又被原地更新。
		if err := st.WithLock(func(tx *Tx) error {
			task.Status = model.StatusDoing
			_, err := tx.Save(task, "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(st.Dir(), DirArchivePaused, "T-001.md")); !os.IsNotExist(err) {
			t.Error("活跃任务落盘后，归档里的同编号残留应被清掉")
		}
	})

	t.Run("归档目标已有残留时重试会覆盖", func(t *testing.T) {
		stale := filepath.Join(st.Dir(), DirArchiveDone, "T-001.md")
		if err := os.WriteFile(stale, []byte("上次中断留下的旧内容"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := st.WithLock(func(tx *Tx) error {
			return tx.Move("T-001", "", DirTasks, DirArchiveDone, archived)
		}); err != nil {
			t.Fatalf("重试归档不应被残留挡住：%v", err)
		}
		if _, err := os.Stat(filepath.Join(st.Dir(), DirTasks, "T-001.md")); !os.IsNotExist(err) {
			t.Error("归档后源文件应被移除")
		}
		if got, _ := os.ReadFile(stale); string(got) != string(archived) {
			t.Error("重试后归档应是本次写入的内容")
		}
	})

	t.Run("恢复迁回活跃目录", func(t *testing.T) {
		if err := st.WithLock(func(tx *Tx) error {
			return tx.Move("T-001", "", DirArchiveDone, DirTasks, archived)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(st.Dir(), DirTasks, "T-001.md")); err != nil {
			t.Error("恢复后应回到活跃目录")
		}
		if _, err := os.Stat(filepath.Join(st.Dir(), DirArchiveDone, "T-001.md")); !os.IsNotExist(err) {
			t.Error("恢复后归档里不应再留副本")
		}
	})

	t.Run("源文件不存在", func(t *testing.T) {
		err := st.WithLock(func(tx *Tx) error {
			return tx.Move("T-009", "", DirTasks, DirArchiveDone, archived)
		})
		mustCode(t, err, model.CodeTaskNotFound)
	})
}

func TestListSkipsCorruptFiles(t *testing.T) {
	st := newStore(t)
	for _, id := range []string{"T-002", "T-010", "T-001", "T-009"} {
		if err := st.WithLock(func(tx *Tx) error {
			task, _ := model.NewTask(id, input())
			_, err := tx.Save(task, "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"T-005.md": "不是任务文件", "T-008.md": "---\n", "T-000.md": "编号从 1 起，不是任务", "随手笔记.md": "忽略我"} {
		if err := os.WriteFile(filepath.Join(st.Dir(), DirTasks, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var entries []Entry
	var warnings []string
	if err := st.WithLock(func(tx *Tx) error {
		var err error
		entries, warnings, err = tx.List()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range entries {
		ids = append(ids, e.Task.ID)
		if e.SHA256 == "" {
			t.Errorf("%s 应带指纹", e.Task.ID)
		}
	}
	if strings.Join(ids, ",") != "T-001,T-002,T-009,T-010" {
		t.Errorf("应按编号升序跳过坏文件，实际 %v", ids)
	}
	if len(warnings) != 2 || !strings.Contains(warnings[0], "T-005") || !strings.Contains(warnings[1], "T-008") {
		t.Errorf("两个坏文件应各有一条告警，实际 %v", warnings)
	}
}

func TestLockMutualExclusionWithinProcess(t *testing.T) {
	st := newStore(t)
	var inside, overlaps int32
	var wg sync.WaitGroup
	for w := 0; w < 10; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := st.WithLock(func(tx *Tx) error {
					if atomic.AddInt32(&inside, 1) != 1 {
						atomic.AddInt32(&overlaps, 1)
					}
					time.Sleep(100 * time.Microsecond)
					atomic.AddInt32(&inside, -1)
					return nil
				}); err != nil {
					t.Errorf("加锁失败: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if overlaps != 0 {
		t.Errorf("出现 %d 次临界区重叠", overlaps)
	}
}

// TestHelperHoldLock 只在子进程里运行：拿到锁后打印 LOCKED，再持锁一会儿。
func TestHelperHoldLock(t *testing.T) {
	dir := os.Getenv("AGENTBOARD_TEST_LOCK_DIR")
	if dir == "" {
		t.Skip("仅作子进程辅助")
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = st.WithLock(func(tx *Tx) error {
			fmt.Println("LOCKED")
			time.Sleep(1200 * time.Millisecond)
			return nil
		})
	}()
	<-done
}

// MCP、TUI、CLI 是各自独立的进程，锁必须跨进程生效。
func TestLockExcludesOtherProcess(t *testing.T) {
	if testing.Short() {
		t.Skip("短模式跳过子进程测试")
	}
	st := newStore(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldLock$", "-test.v")
	cmd.Env = append(os.Environ(), "AGENTBOARD_TEST_LOCK_DIR="+st.Dir())
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if strings.Contains(sc.Text(), "LOCKED") {
			break
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := st.WithLock(func(tx *Tx) error { return nil }); err != nil {
		t.Fatalf("等待另一进程释放锁后应成功: %v", err)
	}
	if waited := time.Since(start); waited < 500*time.Millisecond {
		t.Errorf("另一进程持锁期间不应进入，实际只等了 %v", waited)
	}
	if err := cmd.Wait(); err != nil {
		t.Errorf("辅助进程异常退出: %v", err)
	}
}

func TestLockRefusesSymlinkAndBadDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, lockName)
	if err := os.Symlink(filepath.Join(t.TempDir(), "别处"), lock); err != nil {
		t.Fatal(err)
	}
	err = st.WithLock(func(tx *Tx) error { return nil })
	if e, ok := model.AsError(err); !ok || e.Code != model.CodeLockFailed {
		t.Errorf(".lock 是符号链接时应拒绝加锁，实际 %v", err)
	}

	// 目录不可写时同样失败，而不是无锁继续。
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "readonly")
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o700)
	if _, err := Open(locked); err == nil {
		t.Error("只读目录不应打开成功")
	}
}

func TestOpenCreatesPrivateLayout(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "data")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"", DirTasks, DirArchiveDone, DirArchivePaused} {
		fi, err := os.Stat(filepath.Join(dir, sub))
		if err != nil || !fi.IsDir() {
			t.Fatalf("%s 应已创建: %v", sub, err)
		}
		if mode := fi.Mode().Perm(); sub != "" && mode != 0o700 {
			t.Errorf("%s 权限应为 0700，实际 %o", sub, mode)
		}
	}
	if err := st.WithLock(func(tx *Tx) error {
		if _, err := tx.NextID(); err != nil {
			return err
		}
		task, _ := model.NewTask("T-001", input())
		_, err := tx.Save(task, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(DirTasks, "T-001.md"), counterName, lockName} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if mode := fi.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s 权限应为 0600，实际 %o", name, mode)
		}
	}
}

func TestCanonicalIDAndHelpers(t *testing.T) {
	for raw, want := range map[string]string{"T-001": "T-001", "t-1": "T-001", " 1 ": "T-001", "T-0001": "T-001", "1000": "T-1000", "t1": "T-001", "T12": "T-012", "007": "T-007"} {
		got, err := CanonicalID(raw)
		if err != nil || got != want {
			t.Errorf("CanonicalID(%q) = %q, %v，想要 %q", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "T-", "T-0", "T-000", "T--1", "T-abc", "T_1", "T-1a", "0"} {
		if got, err := CanonicalID(bad); err == nil {
			t.Errorf("CanonicalID(%q) 不该成功：%q", bad, got)
		}
	}
	for id, want := range map[string]bool{"T-001": true, "T-1000": true, "T-01": false, "T-000": false, "T-0001": false, "T-1.md": false, "../T-001": false, "t-001": false} {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v，想要 %v", id, got, want)
		}
	}
	for id, want := range map[string]int{"T-001": 1, "T-010": 10, "T-1000": 1000} {
		if n, ok := IDNumber(id); !ok || n != want {
			t.Errorf("IDNumber(%q) = %d, %v", id, n, ok)
		}
	}
	if _, ok := IDNumber("随便"); ok {
		t.Error("非任务编号应返回 false")
	}
	if got := SHA256Hex([]byte("abc")); !strings.EqualFold(got, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") {
		t.Errorf("sha256 计算错误：%s", got)
	}
}

func TestGetDoneAndListDone(t *testing.T) {
	st := newStore(t)
	var done, voided *model.Task
	var doneSHA string
	if err := st.WithLock(func(tx *Tx) error {
		var err error
		done, err = model.NewTask("T-001", input())
		if err != nil {
			return err
		}
		if _, err := tx.Save(done, ""); err != nil {
			return err
		}
		data, err := model.MarshalTask(done)
		if err != nil {
			return err
		}
		if err := tx.Move("T-001", "", DirTasks, DirArchiveDone, data); err != nil {
			return err
		}
		doneSHA = SHA256Hex(data)
		voided, err = model.NewTask("T-002", input())
		if err != nil {
			return err
		}
		if _, err := tx.Save(voided, ""); err != nil {
			return err
		}
		data2, err := model.MarshalTask(voided)
		if err != nil {
			return err
		}
		return tx.Move("T-002", "", DirTasks, DirArchiveDone, data2)
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("GetDone 读回归档内容与指纹", func(t *testing.T) {
		var got *model.Task
		var sha string
		err := st.WithLock(func(tx *Tx) error {
			var e error
			got, sha, e = tx.GetDone("T-001")
			return e
		})
		if err != nil || got.ID != "T-001" || sha != doneSHA {
			t.Errorf("GetDone 应读回归档任务：%+v %v %v", got, sha, err)
		}
	})
	t.Run("ListDone 按编号升序且含全部归档", func(t *testing.T) {
		var entries []Entry
		err := st.WithLock(func(tx *Tx) error {
			var w []string
			var e error
			entries, w, e = tx.ListDone()
			if len(w) != 0 {
				t.Errorf("不应有告警：%v", w)
			}
			return e
		})
		if err != nil || len(entries) != 2 || entries[0].Task.ID != "T-001" || entries[1].Task.ID != "T-002" {
			t.Errorf("ListDone 应有 T-001、T-002：%+v %v", entries, err)
		}
	})
	t.Run("活跃与暂停目录里读不到它", func(t *testing.T) {
		err := st.WithLock(func(tx *Tx) error {
			if _, _, err := tx.Get("T-001"); err == nil {
				t.Error("活跃目录不应还有 T-001")
			}
			if _, _, err := tx.GetPaused("T-001"); err == nil {
				t.Error("暂停目录不应有 T-001")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
