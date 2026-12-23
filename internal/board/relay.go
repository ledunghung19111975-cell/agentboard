package board

import (
	"errors"
	"fmt"

	"agentboard/internal/events"
	"agentboard/internal/model"
	"agentboard/internal/store"
)

type FollowUpInput struct {
	Title         string       `json:"title"`
	InitialStatus model.Status `json:"initial_status"`
	Owner         model.Owner  `json:"owner"`
	MainID        *string      `json:"main_id"`
	Goal          string       `json:"goal"`
	Next          string       `json:"next"`
	Checklist     []string     `json:"checklist"`
	PausedReason  string       `json:"paused_reason"`
	ResumeWhen    string       `json:"resume_when"`
}

type AcceptOutcome struct {
	AcceptedID           string
	Spawned              *Entry
	InheritedMainDropped bool
}

func (b *Board) AcceptWithFollowUp(id, expectedSHA string, follow *FollowUpInput) (AcceptOutcome, error) {
	id, err := model.CanonicalID(id)
	if err != nil {
		return AcceptOutcome{}, err
	}
	out := AcceptOutcome{AcceptedID: id}
	if follow == nil {
		if err := b.Accept(id, expectedSHA); err != nil {
			return AcceptOutcome{}, err
		}
		return out, nil
	}
	in := model.FollowUpTaskInput{Title: follow.Title, InitialStatus: follow.InitialStatus, Owner: follow.Owner,
		Goal: follow.Goal, Next: follow.Next, Checklist: follow.Checklist, PausedReason: follow.PausedReason, ResumeWhen: follow.ResumeWhen}
	if err := model.ValidateFollowUp(in); err != nil {
		return AcceptOutcome{}, err
	}
	err = b.st.WithLock(func(tx *store.Tx) error {
		src, sha, err := tx.Get(id)
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		if _, err := model.Transition(src.Status, model.ActionAccept, model.ActorHuman); err != nil {
			return err
		}
		// 先检查两个物理目录，不能因同号残留而跳过已存在的接力卡。
		for _, list := range []func() ([]store.Entry, []string, error){tx.List, tx.ListPaused} {
			tasks, w, err := list()
			if err != nil {
				return err
			}
			for _, e := range tasks {
				if e.Task.FromTaskID == id {
					return model.E(model.CodeArchiveConflict, "已存在承接自 %s 的未归档任务 %s，请先核对", id, e.Task.ID)
				}
			}
			if len(w) > 0 {
				return model.E(model.CodeTaskFileInvalid, "无法确认接力是否重复，请先检查：%s", w[0])
			}
		}
		_, dir, err := b.resolveDirForZone(src.ProjectDir, src.Zone)
		if err != nil {
			return err
		}
		in.Zone, in.ProjectDir, in.Now = src.Zone, dir, b.now()
		if follow.MainID != nil {
			m, err := b.validateMainRef(tx, *follow.MainID, src.Zone, false)
			if err != nil {
				return err
			}
			if m != nil {
				in.MainID = m.ID
			}
		} else if src.MainID != "" {
			m, _, err := tx.GetMain(src.MainID)
			switch {
			case isCode(err, model.CodeMainNotFound):
				out.InheritedMainDropped = true
			case err != nil:
				return err
			case m.Zone != src.Zone:
				return model.E(model.CodeZoneDenied, "原主线不属于任务分区")
			default:
				in.MainID = m.ID
			}
		}
		nextID, err := tx.NextID()
		if err != nil {
			return err
		}
		next, err := model.NewFollowUpTask(nextID, id, in)
		if err != nil {
			return err
		}
		notice := "已派生下一步 " + nextID
		if err := model.ApplyAcceptWithNote(src, notice+"（"+next.Title+"）", in.Now, model.ActorHuman); err != nil {
			return err
		}
		nextSHA, err := persistRelay(tx, src, next)
		if err != nil {
			return err
		}
		b.emitEvent(&eventSpec{typ: events.TypeAccepted, reason: notice}, src)
		spawned := taskEntry(tx, next, nextSHA)
		out.Spawned = &spawned
		return nil
	})
	if err != nil {
		return AcceptOutcome{}, err
	}
	b.notifyMutated()
	return out, nil
}

type relayFiles interface {
	WriteArchiveFile(string, string, []byte) error
	WriteNewTaskFile(string, string, []byte) error
	RemoveFile(string, string) error
}

// 前两步写盘并回读。第二步失败时只回滚本次归档。新卡已落盘后不可再删，重试靠 from_task_id 防重。
func persistRelay(tx relayFiles, src, next *model.Task) (string, error) {
	data, err := model.MarshalTask(next)
	if err != nil {
		return "", err
	}
	archive, err := model.MarshalTask(src)
	if err != nil {
		return "", err
	}
	target := store.DirTasks
	if next.Status == model.StatusPaused {
		target = store.DirArchivePaused
	}
	if err := tx.WriteArchiveFile(store.DirArchiveDone, src.ID, archive); err != nil {
		return "", err
	}
	if err := tx.WriteNewTaskFile(target, next.ID, data); err != nil {
		if errors.Is(err, store.ErrNewTaskPublished) {
			return "", fmt.Errorf("源卡 %s，下一步 %s：%w", src.ID, next.ID, err)
		}
		return "", errors.Join(err, tx.RemoveFile(store.DirArchiveDone, src.ID))
	}
	// 曾中断恢复留下的暂停副本，也不能在移除活跃卡后重新出现。
	for _, dir := range []string{store.DirArchivePaused, store.DirTasks} {
		if err := tx.RemoveFile(dir, src.ID); err != nil {
			return "", fmt.Errorf("已派生 %s，清理源卡 %s 失败：%w", next.ID, src.ID, err)
		}
	}
	return store.SHA256Hex(data), nil
}
