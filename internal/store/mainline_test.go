package store

import (
	"os"
	"path/filepath"
	"testing"

	"agentboard/internal/model"
)

func TestMainStorageAndLightCounts(t *testing.T) {
	st := newStore(t)
	err := st.WithLock(func(tx *Tx) error {
		id, err := tx.NextMainID()
		if err != nil || id != "M-001" {
			t.Fatal(id, err)
		}
		m := &model.MainLine{ID: id, Title: "演示", Zone: "demo", ProjectDir: st.Dir(), Status: model.MainStatusActive}
		sha, err := tx.SaveMain(m, "")
		if err != nil {
			return err
		}
		if tasks, _, err := tx.List(); err != nil || len(tasks) != 0 {
			t.Fatal(tasks, err)
		}
		m.Status = model.MainStatusDone
		data, _ := model.MarshalMain(m)
		if err := tx.MoveMain(id, sha, DirMains, DirArchiveMains, data); err != nil {
			return err
		}
		if _, s, err := tx.GetArchivedMain(id); err != nil || s != SHA256Hex(data) {
			t.Fatal(err, s)
		}
		if err := os.Remove(filepath.Join(st.Dir(), mainCounterName)); err != nil {
			return err
		}
		if next, err := tx.NextMainID(); err != nil || next != "M-002" {
			t.Fatal(next, err)
		}
		if err := tx.DropArchivedMain(id); err != nil {
			return err
		}
		if _, _, err := tx.GetArchivedMain(id); err == nil {
			t.Fatal("残留未清理")
		}
		for _, tid := range []string{"T-001", "T-002", "T-003", "T-004"} {
			task, err := model.NewTask(tid, input())
			if err != nil {
				return err
			}
			task.Status = model.StatusDone
			if tid != "T-004" {
				task.MainID = id
			}
			task.Voided = tid == "T-003"
			data, _ := model.MarshalTask(task)
			if err := tx.WriteArchiveFile(DirArchiveDone, tid, data); err != nil {
				return err
			}
		}
		d, v, w, err := tx.ScanDoneMainCounts(map[string]bool{"T-002": true})
		if err != nil || len(w) != 0 || len(d) != 1 || d[id] != 1 || v[id] != 1 {
			t.Fatal(d, v, w, err)
		}
		d, v, w, err = tx.ScanDoneMainCountsByZone(nil, map[string]string{id: "other"})
		if err != nil || len(w) != 0 || len(d) != 0 || len(v) != 0 {
			t.Fatal(d, v, w, err)
		}
		if err := tx.WriteNewTaskFile(DirTasks, "T-005", []byte("原文")); err != nil {
			return err
		}
		mustCode(t, tx.WriteNewTaskFile(DirTasks, "T-005", []byte("覆盖")), model.CodeArchiveConflict)
		if data, _ := os.ReadFile(tx.path(DirTasks, "T-005")); string(data) != "原文" {
			t.Fatal("覆盖既有卡")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
