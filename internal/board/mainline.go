package board

import (
	"strings"

	"agentboard/internal/model"
	"agentboard/internal/store"
)

type MainEntry = store.MainEntry

func isCode(err error, code string) bool { e, ok := model.AsError(err); return ok && e.Code == code }

func (b *Board) resolveDirForZone(dir, wantZone string) (*model.Zone, string, error) {
	name, resolved, err := b.ResolveZoneForDir(dir)
	if err != nil {
		return nil, "", err
	}
	if wantZone != "" && name != wantZone {
		return nil, "", model.E(model.CodeZoneDenied, "项目目录属于分区「%s」，与指定的「%s」不一致", name, wantZone)
	}
	z, err := b.Zone(name)
	if err != nil {
		return nil, "", err
	}
	if !z.Allows(resolved) {
		return nil, "", model.E(model.CodeZoneDenied, "目录不在允许范围内")
	}
	return z, resolved, nil
}

func (b *Board) CreateMainEntry(in model.CreateMainInput) (MainEntry, error) {
	now := b.now()
	m := model.MainLine{Created: now.Format("2006-01-02"), Status: model.MainStatusActive}
	if _, err := m.Edit(model.EditMainInput{Title: in.Title, Goal: &in.Goal}, now); err != nil {
		return MainEntry{}, err
	}
	var out MainEntry
	err := b.st.WithLock(func(tx *store.Tx) error {
		z, dir, err := b.resolveDirForZone(in.ProjectDir, in.Zone)
		if err != nil {
			return err
		}
		m.ProjectDir, m.Zone = dir, z.Name
		m.ID, err = tx.NextMainID()
		if err != nil {
			return err
		}
		sha, err := tx.SaveMain(&m, "")
		out = MainEntry{Main: m, SHA256: sha}
		return err
	})
	if err != nil {
		return MainEntry{}, err
	}
	b.notifyMutated()
	return out, nil
}

func (b *Board) EditMainEntry(id, expectedSHA string, in model.EditMainInput) (MainEntry, error) {
	id, err := model.CanonicalMainID(id)
	if err != nil {
		return MainEntry{}, err
	}
	var out MainEntry
	var changed bool
	err = b.st.WithLock(func(tx *store.Tx) error {
		m, sha, err := tx.GetMain(id)
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		changed, err = m.Edit(in, b.now())
		if err != nil {
			return err
		}
		if changed {
			sha, err = tx.SaveMain(m, sha)
		}
		out = MainEntry{Main: *m, SHA256: sha}
		return err
	})
	if err != nil {
		return MainEntry{}, err
	}
	if changed {
		b.notifyMutated()
	}
	return out, nil
}

func (b *Board) FinishMainEntry(id, expectedSHA string) (MainEntry, error) {
	return b.moveMain(id, expectedSHA, false)
}
func (b *Board) ReopenMainEntry(id, expectedSHA string) (MainEntry, error) {
	return b.moveMain(id, expectedSHA, true)
}
func (b *Board) moveMain(id, expectedSHA string, reopen bool) (MainEntry, error) {
	id, err := model.CanonicalMainID(id)
	if err != nil {
		return MainEntry{}, err
	}
	var out MainEntry
	err = b.st.WithLock(func(tx *store.Tx) error {
		from, to, status := store.DirMains, store.DirArchiveMains, model.MainStatusDone
		m, sha, err := tx.GetMain(id)
		if reopen {
			if err == nil {
				if err := tx.DropArchivedMain(id); err != nil {
					return err
				}
				return model.E(model.CodeInvalidTransition, "主线 %s 已在进行中", id)
			}
			if !isCode(err, model.CodeMainNotFound) {
				return err
			}
			m, sha, err = tx.GetArchivedMain(id)
			from, to, status = to, from, model.MainStatusActive
		}
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		if reopen {
			if _, _, err = b.resolveDirForZone(m.ProjectDir, m.Zone); err != nil {
				return err
			}
		}
		m.Status, m.Updated = status, b.now().Format("2006-01-02")
		data, err := model.MarshalMain(m)
		if err != nil {
			return err
		}
		if err := tx.MoveMain(id, sha, from, to, data); err != nil {
			return err
		}
		out = MainEntry{Main: *m, SHA256: store.SHA256Hex(data)}
		return nil
	})
	if err != nil {
		return MainEntry{}, err
	}
	b.notifyMutated()
	return out, nil
}

func getAnyMain(tx *store.Tx, id string) (*model.MainLine, string, error) {
	m, sha, err := tx.GetMain(id)
	if isCode(err, model.CodeMainNotFound) {
		return tx.GetArchivedMain(id)
	}
	return m, sha, err
}

func resolveMainTitle(tx *store.Tx, mainID, wantZone string) string {
	if mainID == "" {
		return ""
	}
	m, _, err := getAnyMain(tx, mainID)
	if err != nil || m.Zone != wantZone {
		return ""
	}
	return m.Title
}

func taskEntry(tx *store.Tx, t *model.Task, sha string) Entry {
	return Entry{Task: *t, SHA256: sha, MainTitle: resolveMainTitle(tx, t.MainID, t.Zone)}
}

// MCP 只允许看到推进中的本区主线。无论读到异区、损坏或已归档，失败响应完全相同。
func (b *Board) validateMainRef(tx *store.Tx, mainID, taskZone string, forMCP bool) (*model.MainLine, error) {
	if mainID == "" {
		return nil, nil
	}
	id, err := model.CanonicalMainID(mainID)
	if err != nil {
		return nil, err
	}
	m, _, err := tx.GetMain(id)
	if err == nil && m.Zone == taskZone {
		if forMCP {
			z, e := b.Zone(taskZone)
			if e != nil || !z.Allows(m.ProjectDir) {
				return nil, model.E(model.CodeMainNotFound, "未找到主线 %s", id)
			}
		}
		return m, nil
	}
	missing := model.E(model.CodeMainNotFound, "未找到主线 %s", id)
	if forMCP {
		return nil, missing
	}
	if err == nil {
		return nil, model.E(model.CodeZoneDenied, "主线 %s 不属于任务分区", id)
	}
	if !isCode(err, model.CodeMainNotFound) {
		return nil, err
	}
	if a, _, e := tx.GetArchivedMain(id); e == nil && a.Zone == taskZone {
		return nil, model.E(model.CodeMainArchived, "主线 %s 已完结", id)
	}
	return nil, missing
}

func (b *Board) SetTaskMainEntry(id, expectedSHA, mainID string) (Entry, error) {
	id, err := model.CanonicalID(id)
	if err != nil {
		return Entry{}, err
	}
	var out Entry
	var changed bool
	err = b.st.WithLock(func(tx *store.Tx) error {
		t, sha, err := tx.Get(id)
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		m, err := b.validateMainRef(tx, mainID, t.Zone, false)
		if err != nil {
			return err
		}
		if m != nil {
			mainID = m.ID
		}
		changed, err = model.ApplySetMain(t, mainID, b.now(), model.ActorHuman)
		if err != nil {
			return err
		}
		if changed {
			sha, err = tx.Save(t, sha)
			if err != nil {
				return err
			}
		}
		out = taskEntry(tx, t, sha)
		return nil
	})
	if err != nil {
		return Entry{}, err
	}
	if changed {
		b.notifyMutated()
	}
	return out, nil
}

type MainView struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	ProjectDir string `json:"project_dir"`
}

func (s *Scope) mainTitle(tx *store.Tx, id string) string {
	if id == "" {
		return ""
	}
	m, _, err := getAnyMain(tx, id)
	if err != nil || m.Zone != s.zone.Name || !s.zone.Allows(m.ProjectDir) {
		return ""
	}
	return m.Title
}

func (s *Scope) bindMissingMain(tx *store.Tx, t *model.Task, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	id, err := model.CanonicalMainID(raw)
	if err != nil {
		return err
	}
	if id == t.MainID {
		return nil
	}
	if t.MainID != "" {
		return model.E(model.CodeForbiddenForMCP, "改绑主线仅限人类在看板中执行")
	}
	m, err := s.b.validateMainRef(tx, id, s.zone.Name, true)
	if err != nil {
		return err
	}
	t.MainID = m.ID
	return nil
}
