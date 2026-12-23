package board

import (
	"sort"

	"agentboard/internal/model"
	"agentboard/internal/store"
)

type MainSummary struct {
	MainEntry
	DoneCount, VoidedCount, ReviewCount, DoingCount, TodoCount, PausedCount int
}
type MainTimeline struct {
	Main                      MainSummary
	ActiveTasks, HistoryTasks []Entry
	Warnings                  []string
}

func (m *MainSummary) count(t model.Task) {
	switch t.Status {
	case model.StatusReview:
		m.ReviewCount++
	case model.StatusDoing:
		m.DoingCount++
	case model.StatusTodo:
		m.TodoCount++
	case model.StatusPaused:
		m.PausedCount++
	case model.StatusDone:
		if t.Voided {
			m.VoidedCount++
		} else {
			m.DoneCount++
		}
	}
}

// 活跃副本优先。暂停卡即使不显示也参与阶段计数和归档去重。
func liveTasks(tx *store.Tx, includePaused bool) ([]store.Entry, map[string]bool, []string, error) {
	tasks, w, err := tx.List()
	if err != nil {
		return nil, nil, nil, err
	}
	ids := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		ids[t.Task.ID] = true
	}
	if len(w) > 0 && includePaused {
		ids, err = tx.OccupiedIDs(store.DirTasks)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if includePaused {
		paused, pw, err := tx.ListPaused()
		if err != nil {
			return nil, nil, nil, err
		}
		w = append(w, pw...)
		for _, p := range paused {
			if !ids[p.Task.ID] {
				tasks = append(tasks, p)
				ids[p.Task.ID] = true
			}
		}
		if len(pw) > 0 {
			occupied, err := tx.OccupiedIDs(store.DirArchivePaused)
			if err != nil {
				return nil, nil, nil, err
			}
			for id := range occupied {
				ids[id] = true
			}
		}
		sort.Slice(tasks, func(i, j int) bool { return lessTaskID(tasks[i].Task, tasks[j].Task) })
	}
	return tasks, ids, w, nil
}
func lessTaskID(a, b model.Task) bool {
	i, _ := model.IDNumber(a.ID)
	j, _ := model.IDNumber(b.ID)
	return i < j
}

func (b *Board) SnapshotEntries(includePaused bool) (tasks []Entry, mains []MainSummary, warnings []string, err error) {
	err = b.st.WithLock(func(tx *store.Tx) error {
		active, w, err := tx.ListMains()
		if err != nil {
			return err
		}
		archived, aw, err := tx.ListArchivedMains()
		if err != nil {
			return err
		}
		warnings = append(w, aw...)
		var occupied map[string]bool
		if len(w) > 0 {
			occupied, err = tx.OccupiedIDs(store.DirMains)
			if err != nil {
				return err
			}
		}
		index := make(map[string]int)
		for _, m := range append(active, archived...) {
			if m.Main.Status == model.MainStatusDone && occupied[m.Main.ID] {
				continue
			}
			if _, found := index[m.Main.ID]; found {
				continue
			}
			index[m.Main.ID] = len(mains)
			mains = append(mains, MainSummary{MainEntry: m})
		}
		live, ids, lw, err := liveTasks(tx, includePaused || len(mains) > 0)
		if err != nil {
			return err
		}
		warnings = append(warnings, lw...)
		for _, e := range live {
			t := e.Task
			item := Entry{Task: t, SHA256: e.SHA256}
			if i, ok := index[t.MainID]; ok && mains[i].Main.Zone == t.Zone {
				mains[i].count(t)
				item.MainTitle = mains[i].Main.Title
			}
			if includePaused || t.Status != model.StatusPaused {
				tasks = append(tasks, item)
			}
		}
		if len(mains) == 0 {
			return nil
		}
		zones := make(map[string]string, len(mains))
		for _, m := range mains {
			zones[m.Main.ID] = m.Main.Zone
		}
		done, voided, dw, err := tx.ScanDoneMainCountsByZone(ids, zones)
		if err != nil {
			return err
		}
		warnings = append(warnings, dw...)
		for id, i := range index {
			mains[i].DoneCount = done[id]
			mains[i].VoidedCount = voided[id]
		}
		return nil
	})
	return
}

func (b *Board) GetMainTimeline(mainID string) (MainTimeline, error) {
	id, err := model.CanonicalMainID(mainID)
	if err != nil {
		return MainTimeline{}, err
	}
	var out MainTimeline
	err = b.st.WithLock(func(tx *store.Tx) error {
		m, sha, err := getAnyMain(tx, id)
		if err != nil {
			return err
		}
		out.Main.MainEntry = MainEntry{Main: *m, SHA256: sha}
		live, ids, w, err := liveTasks(tx, true)
		if err != nil {
			return err
		}
		done, dw, err := tx.ListDone()
		if err != nil {
			return err
		}
		out.Warnings = append(w, dw...)
		add := func(dst *[]Entry, e store.Entry) {
			if e.Task.MainID != id || e.Task.Zone != m.Zone {
				return
			}
			out.Main.count(e.Task)
			*dst = append(*dst, Entry{Task: e.Task, SHA256: e.SHA256, MainTitle: m.Title})
		}
		for _, e := range live {
			add(&out.ActiveTasks, e)
		}
		for _, e := range done {
			if !ids[e.Task.ID] {
				add(&out.HistoryTasks, e)
			}
		}
		sort.SliceStable(out.HistoryTasks, func(i, j int) bool { return out.HistoryTasks[i].Task.Updated < out.HistoryTasks[j].Task.Updated })
		return nil
	})
	return out, err
}
