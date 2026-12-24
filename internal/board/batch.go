//go:build appapi

package board

import (
	"strings"

	"agentboard/internal/events"
	"agentboard/internal/model"
	"agentboard/internal/store"
)

// 批量验收只编入原生 App 的 Helper，公共构建也不保留方法元数据。
type BatchAcceptItem struct {
	ID          string `json:"id"`
	ExpectedSHA string `json:"expected_sha256"`
}

type BatchAcceptResult struct {
	AcceptedIDs []string `json:"accepted_ids"`
	Count       int      `json:"count"`
}

// BatchAccept 在同一把目录锁内先核对整组快照，再逐卡归档。
// 预检失败不写入。归档期间若发生 IO 故障，返回已成功的前缀，不能假定整批回滚。
func (b *Board) BatchAccept(items []BatchAcceptItem) (BatchAcceptResult, error) {
	var out BatchAcceptResult
	if len(items) == 0 || len(items) > 50 {
		return out, model.E(model.CodeInvalidBatchSize, "一次批量验收须包含 1–50 项")
	}
	ids := make([]string, len(items))
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		id, err := store.CanonicalID(item.ID)
		if err != nil {
			return out, err
		}
		if seen[id] {
			return out, model.E(model.CodeInvalidArgument, "重复任务 %s", id)
		}
		if strings.TrimSpace(item.ExpectedSHA) == "" {
			return out, model.E(model.CodeMissingField, "任务 %s 的 expected_sha256 必填", id)
		}
		ids[i], seen[id] = id, true
	}
	err := b.st.WithLock(func(tx *store.Tx) error {
		// 暂停归档残留会在移走活跃源文件后遮住已完成副本，整批先拒绝。
		paused, err := tx.OccupiedIDs(store.DirArchivePaused)
		if err != nil {
			return err
		}
		tasks := make([]*model.Task, len(items))
		for i, id := range ids {
			t, sha, err := tx.Get(id)
			if err != nil {
				return err
			}
			if err := store.CheckSHA(items[i].ExpectedSHA, sha, id); err != nil {
				return err
			}
			if t.Status != model.StatusReview {
				return model.E(model.CodeInvalidTransition, "任务 %s 当前为「%s」，只能验收待验收任务", id, t.Status)
			}
			if paused[id] {
				return model.E(model.CodeArchiveConflict, "任务 %s 同时存在活跃和暂停副本，请先核对，本批未归档", id)
			}
			tasks[i] = t
			first := tasks[0]
			if t.Zone != first.Zone || t.MainID != first.MainID || (t.MainID == "" && t.ProjectDir != first.ProjectDir) {
				return model.E(model.CodeInvalidArgument, "任务 %s 与 %s 不在同一验收组", id, first.ID)
			}
		}

		now := b.now()
		for i, t := range tasks {
			if err := model.ApplyAccept(t, now, model.ActorHuman); err != nil {
				return err
			}
			data, err := model.MarshalTask(t)
			if err != nil {
				return err
			}
			// Move 再次校验源文件，原子写入并回读目标后才删除源文件。
			if err := tx.Move(t.ID, items[i].ExpectedSHA, store.DirTasks, store.DirArchiveDone, data); err != nil {
				return err
			}
			b.emitEvent(&eventSpec{typ: events.TypeAccepted}, t)
			out.AcceptedIDs = append(out.AcceptedIDs, t.ID)
			out.Count++
		}
		return nil
	})
	if out.Count > 0 {
		b.notifyMutated()
		if err != nil {
			code := "INTERNAL"
			if e, ok := model.AsError(err); ok {
				code = e.Code
			}
			err = model.E(code, "已归档 %d 项，后续中断，请刷新核对。%v。已归档编号：%s", out.Count, err, strings.Join(out.AcceptedIDs, "、"))
		}
	}
	return out, err
}
