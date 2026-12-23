package store

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agentboard/internal/model"
)

const (
	DirMains        = "mains"
	DirArchiveMains = "archive/mains"
	mainCounterName = "main_counter.txt"
)

func (tx *Tx) NextMainID() (string, error) {
	return tx.nextID(mainCounterName, "M", model.MainIDNumber, DirMains, DirArchiveMains)
}

type MainEntry struct {
	Main   model.MainLine
	SHA256 string
}

func (tx *Tx) GetMain(id string) (*model.MainLine, string, error) { return tx.readMain(DirMains, id) }
func (tx *Tx) GetArchivedMain(id string) (*model.MainLine, string, error) {
	return tx.readMain(DirArchiveMains, id)
}

func (tx *Tx) readMain(sub, id string) (*model.MainLine, string, error) {
	if !model.ValidMainID(id) {
		return nil, "", model.E(model.CodeInvalidField, "无效的主线编号")
	}
	path := tx.path(sub, id)
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", model.E(model.CodeMainNotFound, "未找到主线 %s", id)
	}
	if err != nil {
		return nil, "", err
	}
	if !fi.Mode().IsRegular() {
		return nil, "", model.E(model.CodeMainFileInvalid, "主线 %s 不是常规文件", id)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	m, err := model.UnmarshalMain(data, id)
	if err != nil {
		return nil, "", err
	}
	if (sub == DirMains) != (m.Status == model.MainStatusActive) {
		return nil, "", model.E(model.CodeMainFileInvalid, "主线 %s 状态与目录不符", id)
	}
	return m, SHA256Hex(data), nil
}

func (tx *Tx) ListMains() ([]MainEntry, []string, error) { return tx.listMains(DirMains) }
func (tx *Tx) ListArchivedMains() ([]MainEntry, []string, error) {
	return tx.listMains(DirArchiveMains)
}
func (tx *Tx) listMains(sub string) ([]MainEntry, []string, error) {
	files, err := os.ReadDir(filepath.Join(tx.s.dir, sub))
	if err != nil {
		return nil, nil, err
	}
	var out []MainEntry
	var warnings []string
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".md")
		if !ok || f.IsDir() || !model.ValidMainID(id) {
			continue
		}
		m, sha, err := tx.readMain(sub, id)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s/%s 无法读取：%v", sub, f.Name(), err))
			continue
		}
		out = append(out, MainEntry{*m, sha})
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := model.MainIDNumber(out[i].Main.ID)
		b, _ := model.MainIDNumber(out[j].Main.ID)
		return a < b
	})
	return out, warnings, nil
}

func (tx *Tx) SaveMain(m *model.MainLine, expectedSHA string) (string, error) {
	if !model.ValidMainID(m.ID) || m.Status != model.MainStatusActive {
		return "", model.E(model.CodeInvalidField, "无效的活跃主线")
	}
	if err := tx.checkSHA(DirMains, m.ID, expectedSHA); err != nil {
		return "", err
	}
	data, err := model.MarshalMain(m)
	if err != nil {
		return "", err
	}
	if err := tx.writeChecked(DirMains, m.ID, data, false); err != nil {
		return "", err
	}
	if err := tx.DropArchivedMain(m.ID); err != nil {
		return "", err
	}
	return SHA256Hex(data), nil
}

func (tx *Tx) DropArchivedMain(id string) error {
	if !model.ValidMainID(id) {
		return model.E(model.CodeInvalidField, "无效的主线编号")
	}
	return tx.remove(DirArchiveMains, id)
}

func (tx *Tx) MoveMain(id, expectedSHA, fromDir, toDir string, updated []byte) error {
	if !(fromDir == DirMains && toDir == DirArchiveMains || fromDir == DirArchiveMains && toDir == DirMains) {
		return model.E(model.CodeInvalidField, "非法的主线迁移目录")
	}
	_, sha, err := tx.readMain(fromDir, id)
	if err != nil {
		return err
	}
	if err := CheckSHA(expectedSHA, sha, id); err != nil {
		return err
	}
	m, err := model.UnmarshalMain(updated, id)
	if err != nil {
		return err
	}
	if (toDir == DirMains) != (m.Status == model.MainStatusActive) {
		return model.E(model.CodeMainFileInvalid, "主线状态与目标目录不符")
	}
	return tx.moveChecked(id, fromDir, toDir, updated)
}

func (tx *Tx) WriteArchiveFile(sub, id string, data []byte) error {
	if sub != DirArchiveDone || !model.ValidID(id) {
		return model.E(model.CodeInvalidField, "无效的归档目标")
	}
	return tx.writeChecked(sub, id, data, false)
}
func (tx *Tx) WriteNewTaskFile(sub, id string, data []byte) error {
	if (sub != DirTasks && sub != DirArchivePaused) || !model.ValidID(id) {
		return model.E(model.CodeInvalidField, "无效的接力目标")
	}
	return tx.writeChecked(sub, id, data, true)
}
func (tx *Tx) RemoveFile(sub, id string) error {
	if (sub != DirTasks && sub != DirArchiveDone && sub != DirArchivePaused) || !model.ValidID(id) {
		return model.E(model.CodeInvalidField, "非法的任务路径")
	}
	return tx.remove(sub, id)
}

// ScanDoneMainCounts 只解码有关联的归档头部，跳过活跃与暂停目录中仍然存在的编号。
func (tx *Tx) ScanDoneMainCounts(skipIDs map[string]bool) (done, voided map[string]int, warnings []string, err error) {
	return tx.ScanDoneMainCountsByZone(skipIDs, nil)
}

// ScanDoneMainCountsByZone 排除手改文件导致的跨分区误绑，与阶段链保持一致。
func (tx *Tx) ScanDoneMainCountsByZone(skipIDs map[string]bool, mainZones map[string]string) (done, voided map[string]int, warnings []string, err error) {
	files, err := os.ReadDir(filepath.Join(tx.s.dir, DirArchiveDone))
	if err != nil {
		return nil, nil, nil, err
	}
	done, voided = map[string]int{}, map[string]int{}
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".md")
		if !ok || f.IsDir() || !model.ValidID(id) || skipIDs[id] {
			continue
		}
		data, e := os.ReadFile(tx.path(DirArchiveDone, id))
		if e == nil && !bytes.Contains(data, []byte("main_id:")) {
			continue
		}
		var t *model.Task
		if e == nil {
			t, e = model.UnmarshalTaskHeader(data, id)
		}
		if e != nil {
			warnings = append(warnings, fmt.Sprintf("%s/%s 无法读取：%v", DirArchiveDone, f.Name(), e))
			continue
		}
		if t.MainID == "" || t.Status != model.StatusDone || (mainZones != nil && mainZones[t.MainID] != t.Zone) {
			continue
		}
		if t.Voided {
			voided[t.MainID]++
		} else {
			done[t.MainID]++
		}
	}
	return
}
