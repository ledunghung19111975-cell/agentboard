// Package board 编排任务操作：在数据目录锁内「读取 → 应用业务规则 → 落盘」。
// 人类入口（CLI、TUI）面向全部分区；MCP 入口走 Scope，每次调用先锁定一个分区，只能读写该分区的任务与产物。
package board

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"agentboard/internal/config"
	"agentboard/internal/events"
	"agentboard/internal/model"
	"agentboard/internal/native"
	"agentboard/internal/store"
)

// Result.Action 的取值。
const (
	ActionCreated   = "created"
	ActionUpdated   = "updated"
	ActionSkipped   = "skipped"
	ActionSubmitted = "submitted"
	ActionAppended  = "appended"
)

// Board 是一个数据目录上的操作入口。
type Board struct {
	cfg *config.Config
	st  *store.Store
	now func() time.Time
	// onMutate 在任一写操作成功落盘、锁已释放后触发；为 nil 表示不通知。
	onMutate func()
	// evt 是写盘锁内顺手追加的轻量事件信箱，供 Hook 按会话游标感知验收与打回。
	evt *events.Log
}

// Open 打开数据目录。配置了 swiftbar_plugin 时，默认在每次写盘后刷新对应的菜单栏插件。
func Open(cfg *config.Config) (*Board, error) {
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	b := &Board{cfg: cfg, st: st, now: time.Now, evt: events.OpenLog(cfg.DataDir)}
	if cfg.SwiftBarPlugin != "" {
		b.SetOnMutate(func() { native.RefreshSwiftBar(cfg.SwiftBarPlugin) })
	}
	return b, nil
}

// SetOnMutate 注入写盘后的回调；测试用它换计数桩，调用方也可覆盖默认的 SwiftBar 刷新。
func (b *Board) SetOnMutate(fn func()) { b.onMutate = fn }

// notifyMutated 在释放目录锁后调用；批量操作若已归档部分任务也要刷新。
func (b *Board) notifyMutated() {
	if b.onMutate != nil {
		b.onMutate()
	}
}

// DataDir 返回数据目录。
func (b *Board) DataDir() string { return b.st.Dir() }

// Zones 返回分区表。
func (b *Board) Zones() model.Zones { return b.cfg.Zones }

// Zone 按名称取分区。
func (b *Board) Zone(name string) (*model.Zone, error) { return b.cfg.Zones.ByName(name) }

// ResolveZoneForDir 只读预检目录属于哪个分区：解析真实路径并确认是文件夹。
// 落在 deny_roots 返回 ZONE_DENIED，多分区重叠返回 ZONE_AMBIGUOUS，未命中任何分区返回 ZONE_NOT_FOUND。
func (b *Board) ResolveZoneForDir(dir string) (zoneName, resolvedDir string, err error) {
	abs, err := model.AbsPath(dir)
	if err != nil {
		return "", "", model.E(model.CodeInvalidField, "项目目录无效：%v", err)
	}
	resolved, err := model.ResolvePath(abs)
	if err != nil {
		return "", "", model.E(model.CodeInvalidField, "项目目录无效：%v", err)
	}
	if fi, err := os.Stat(resolved); err != nil || !fi.IsDir() {
		return "", "", model.E(model.CodeInvalidField, "项目目录不是文件夹：%s", resolved)
	}
	zone, err := b.cfg.Zones.Resolve(resolved)
	if err == nil {
		if err := b.cfg.Zones.CheckLexicalPath(abs, resolved, zone); err != nil {
			return "", "", err
		}
		return zone.Name, resolved, nil
	}
	if e, ok := model.AsError(err); ok && e.Code == model.CodeZoneNotFound {
		var denied []string
		for i := range b.cfg.Zones {
			if model.WithinAny(b.cfg.Zones[i].AllowRoots, resolved) && model.WithinAny(b.cfg.Zones[i].DenyRoots, resolved) {
				denied = append(denied, b.cfg.Zones[i].Name)
			}
		}
		if len(denied) > 0 {
			return "", "", model.E(model.CodeZoneDenied,
				"目录 %s 位于分区「%s」的禁止范围 deny_roots 内", resolved, strings.Join(denied, "、"))
		}
	}
	return "", "", err
}

// ResolveArtifact 把任务第 index（1-based）个产物解析成真实绝对路径，供命令行与看板打开、定位、预览统一使用。
// 经 GetAny 兼容历史归档任务；其余安全校验一字不减：
// 全程 fail-closed：索引越界、分区未知、项目目录逃逸、路径写法可疑、软链越出项目目录或分区，一律拒绝，
// 绝不把可疑路径直接交给系统打开。
func (b *Board) ResolveArtifact(id string, index int) (string, error) {
	t, _, _, err := b.GetAny(id)
	if err != nil {
		return "", err
	}
	if index < 1 || index > len(t.Artifacts) {
		return "", model.E(model.CodeInvalidField, "任务 %s 只有 %d 个产物，没有第 %d 个", t.ID, len(t.Artifacts), index)
	}
	zone, err := b.cfg.Zones.ByName(t.Zone)
	if err != nil {
		return "", err
	}
	// project_dir 可能被人手改过，也可能任务建好后才出现软链：重新解析并按分区复核。
	projDir, err := model.ResolvePath(t.ProjectDir)
	if err != nil {
		return "", model.E(model.CodeArtifactRejected, "项目目录无法解析：%v", err)
	}
	if !zone.Allows(projDir) {
		return "", model.E(model.CodeArtifactRejected, "项目目录 %s 不在分区「%s」内", projDir, zone.Name)
	}
	raw := t.Artifacts[index-1]
	clean := filepath.Clean(raw)
	if raw == "" || filepath.IsAbs(raw) || clean == "." || !model.Within(projDir, filepath.Join(projDir, clean)) {
		return "", model.E(model.CodeArtifactRejected, "产物路径不合法：%s", raw)
	}
	cand := filepath.Join(projDir, clean)
	if _, err := os.Lstat(cand); err != nil {
		return "", model.E(model.CodeArtifactNotFound, "产物不存在：%s", cand)
	}
	// Lstat 不追软链：悬空软链在这里是能通过的，真正拦它的是下一步 ResolvePath；不要“简化”掉那一步。
	resolved, err := model.ResolvePath(cand)
	if err != nil {
		return "", model.E(model.CodeArtifactRejected, "产物路径无法解析：%v", err)
	}
	if resolved == projDir || !model.Within(projDir, resolved) || !zone.Allows(resolved) {
		return "", model.E(model.CodeArtifactRejected, "产物经软链越出了项目目录或分区：%s", raw)
	}
	return resolved, nil
}

// Filter 是人类列表的筛选条件，零值表示不限。
type Filter struct {
	Zone          string
	Status        model.Status
	Owner         model.Owner
	IncludePaused bool
}

// Entry 是一条任务及其磁盘指纹。
type Entry struct {
	MainTitle string
	Task      model.Task
	SHA256    string
}

// ListEntries 在单次持锁内返回带磁盘指纹的任务，按编号升序；默认只含活跃任务。
func (b *Board) ListEntries(f Filter) ([]Entry, []string, error) {
	var entries []Entry
	var warnings []string
	err := b.st.WithLock(func(tx *store.Tx) error {
		active, w, err := tx.List()
		if err != nil {
			return err
		}
		warnings = append(warnings, w...)
		for _, e := range active {
			entries = append(entries, taskEntry(tx, &e.Task, e.SHA256))
		}
		if f.IncludePaused {
			paused, w, err := tx.ListPaused()
			if err != nil {
				return err
			}
			warnings = append(warnings, w...)
			for _, e := range paused {
				entries = append(entries, taskEntry(tx, &e.Task, e.SHA256))
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	kept := entries[:0]
	for _, e := range entries {
		t := e.Task
		if (f.Zone == "" || t.Zone == f.Zone) &&
			(f.Status == "" || t.Status == f.Status) &&
			(f.Owner == "" || t.Owner == f.Owner) {
			kept = append(kept, e)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool {
		a, _ := store.IDNumber(kept[i].Task.ID)
		b, _ := store.IDNumber(kept[j].Task.ID)
		return a < b
	})
	return kept, warnings, nil
}

// List 返回全部分区的任务，按编号升序；默认只含活跃任务。
func (b *Board) List(f Filter) ([]model.Task, []string, error) {
	entries, warnings, err := b.ListEntries(f)
	if err != nil {
		return nil, nil, err
	}
	tasks := make([]model.Task, 0, len(entries))
	for _, e := range entries {
		tasks = append(tasks, e.Task)
	}
	return tasks, warnings, nil
}

// ArchivedFilter 是历史归档列表（archive/done/）的筛选条件，零值表示不限。
type ArchivedFilter struct {
	Zone   string
	Query  string // 大小写不敏感匹配 ID / Title / Platform / Goal / Next
	Voided *bool  // nil=全部；false=仅验收通过；true=仅已作废
	Limit  int    // <=0 默认 100；上限 500
}

// ListArchivedEntries 返回历史归档任务：跳过与 tasks/ 或 archive/paused/ 撞号的异常残留（以活跃/暂停为准），
// 按 Updated 降序、同日期按编号降序排序（最新归档排最前），total 为筛选后的总数，entries 按 Limit 截断。
func (b *Board) ListArchivedEntries(f ArchivedFilter) (entries []Entry, total int, warnings []string, err error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	q := strings.ToLower(strings.TrimSpace(f.Query))
	err = b.st.WithLock(func(tx *store.Tx) error {
		// 只扫文件名即可拿到活跃与暂停的编号集合，用于跳过归档目录里的撞号残留。
		live, e := tx.OccupiedIDs(store.DirTasks)
		if e != nil {
			return e
		}
		paused, e := tx.OccupiedIDs(store.DirArchivePaused)
		if e != nil {
			return e
		}
		for id := range paused {
			live[id] = true
		}
		done, w, e := tx.ListDone()
		if e != nil {
			return e
		}
		warnings = append(warnings, w...)
		matched := make([]Entry, 0, len(done))
		for _, en := range done {
			t := en.Task
			if live[t.ID] {
				continue
			}
			if f.Zone != "" && t.Zone != f.Zone {
				continue
			}
			if f.Voided != nil && t.Voided != *f.Voided {
				continue
			}
			entry := taskEntry(tx, &t, en.SHA256)
			if q != "" {
				hay := strings.ToLower(strings.Join([]string{t.ID, t.Title, t.Platform, t.Goal, t.Next, t.MainID, entry.MainTitle}, "\n"))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			matched = append(matched, entry)
		}
		total = len(matched)
		sort.SliceStable(matched, func(i, j int) bool {
			if matched[i].Task.Updated != matched[j].Task.Updated {
				return matched[i].Task.Updated > matched[j].Task.Updated
			}
			ai, _ := store.IDNumber(matched[i].Task.ID)
			aj, _ := store.IDNumber(matched[j].Task.ID)
			return ai > aj
		})
		if len(matched) > limit {
			matched = matched[:limit]
		}
		entries = matched
		return nil
	})
	if err != nil {
		return nil, 0, nil, err
	}
	return entries, total, warnings, nil
}

// Get 读取活跃或已暂停的任务，同时返回磁盘指纹。语义刻意不含 archive/done/：
// 写操作的入口都走它，避免任何写路径误碰已归档文件；要读历史归档请用 GetAny。
func (b *Board) Get(id string) (*model.Task, string, error) {
	e, _, err := b.GetEntry(id, false)
	if err != nil {
		return nil, "", err
	}
	return &e.Task, e.SHA256, nil
}

// GetAny 保留原有返回值，需任务书或主线标题的入口使用 GetEntry。
func (b *Board) GetAny(id string) (*model.Task, string, bool, error) {
	e, archived, err := b.GetEntry(id, true)
	if err != nil {
		return nil, "", false, err
	}
	return &e.Task, e.SHA256, archived, nil
}

func (b *Board) GetEntry(id string, includeDone bool) (Entry, bool, error) {
	id, err := model.CanonicalID(id)
	if err != nil {
		return Entry{}, false, err
	}
	var out Entry
	var archived bool
	err = b.st.WithLock(func(tx *store.Tx) error {
		t, sha, err := tx.Get(id)
		if isCode(err, model.CodeTaskNotFound) {
			t, sha, err = tx.GetPaused(id)
		}
		if includeDone && isCode(err, model.CodeTaskNotFound) {
			t, sha, err = tx.GetDone(id)
			archived = err == nil
		}
		if err != nil {
			return err
		}
		out = taskEntry(tx, t, sha)
		return nil
	})
	return out, archived, err
}

func (b *Board) Create(in model.CreateInput) (*model.Task, error) {
	e, err := b.CreateEntry(in)
	if err != nil {
		return nil, err
	}
	return &e.Task, nil
}

// CreateEntry 与人建卡相同，但在同一个文件锁内返回落盘后的任务与最新指纹。
func (b *Board) CreateEntry(in model.CreateInput) (Entry, error) {
	in.Actor = model.ActorHuman
	in.Now = b.now()
	// 先校验标题、清单等纯字段，再去碰文件系统和分区，让最常见的填写错误最先暴露。
	if in.MainID != "" {
		id, err := model.CanonicalMainID(in.MainID)
		if err != nil {
			return Entry{}, err
		}
		in.MainID = id
	}
	if err := model.ValidateCreate(in); err != nil {
		return Entry{}, err
	}
	zone, projectDir, err := b.resolveDirForZone(in.ProjectDir, in.Zone)
	if err != nil {
		return Entry{}, err
	}
	in.ProjectDir = projectDir
	in.Zone = zone.Name
	var out Entry
	err = b.st.WithLock(func(tx *store.Tx) error {
		if _, err := b.validateMainRef(tx, in.MainID, in.Zone, false); err != nil {
			return err
		}
		id, err := tx.NextID()
		if err != nil {
			return err
		}
		t, err := model.NewTask(id, in)
		if err != nil {
			return err
		}
		sha, err := tx.Save(t, "")
		if err != nil {
			return err
		}
		out = taskEntry(tx, t, sha)
		return nil
	})
	if err != nil {
		return Entry{}, err
	}
	b.notifyMutated()
	return out, nil
}

// zoneFor 确定项目目录所属分区：真实路径必须唯一命中；调用方指定了分区时还要与之一致。
type eventSpec struct {
	typ    string
	reason string
	// requirePlatform 为 true 时，任务没有登记平台就不发事件（对应「开工且指定了平台」）。
	requirePlatform bool
}

// emitEvent 在数据目录写锁内、主任务落盘成功之后追加事件，返回事件 seq（失败返回 0）。
// 事件信箱是旁路能力：任何写入失败都只降级，绝不影响已完成的任务状态变更。
func (b *Board) emitEvent(spec *eventSpec, t *model.Task) int64 {
	if b.evt == nil || spec == nil {
		return 0
	}
	if spec.requirePlatform && t.Platform == "" {
		return 0
	}
	seq, _ := b.evt.AppendSeq(b.now(), spec.typ, t.ID, t.Title, t.Zone, t.ProjectDir, t.Platform, spec.reason)
	return seq
}

// Accept 人工验收通过，任务移入 archive/done/。
func (b *Board) Accept(id, expectedSHA string) error {
	_, err := b.archiveEntry(id, expectedSHA, store.DirArchiveDone, func(t *model.Task) error {
		return model.ApplyAccept(t, b.now(), model.ActorHuman)
	}, &eventSpec{typ: events.TypeAccepted})
	return err
}

// Void 人工作废误建的任务，任务移入 archive/done/，编号不回收。
func (b *Board) Void(id, expectedSHA, reason string) error {
	_, err := b.archiveEntry(id, expectedSHA, store.DirArchiveDone, func(t *model.Task) error {
		return model.ApplyVoid(t, reason, b.now(), model.ActorHuman)
	}, &eventSpec{typ: events.TypeVoided, reason: reason})
	return err
}

// Pause 人工暂停，任务移入 archive/paused/。
func (b *Board) Pause(id, expectedSHA, reason, resumeWhen string) error {
	_, err := b.archiveEntry(id, expectedSHA, store.DirArchivePaused, func(t *model.Task) error {
		return model.ApplyPause(t, reason, resumeWhen, b.now(), model.ActorHuman)
	}, &eventSpec{typ: events.TypePaused, reason: reason})
	return err
}

// Reject 人工打回重做，任务回到进行中并交给 Agent。
func (b *Board) Reject(id, expectedSHA, reason string) error {
	_, err := b.RejectEntry(id, expectedSHA, reason)
	return err
}

// RejectEntry 与 Reject 相同，并在同一个文件锁内返回落盘后的任务与最新指纹。
func (b *Board) RejectEntry(id, expectedSHA, reason string) (Entry, error) {
	return b.updateEntryEvent(id, expectedSHA, func(t *model.Task) error {
		return model.ApplyReject(t, reason, b.now(), model.ActorHuman)
	}, &eventSpec{typ: events.TypeRejected, reason: reason})
}

// ProgressInput 是人推进任务的入参，零值字段表示不修改。
type ProgressInput struct {
	Platform string
	NextStep string
}

// Start 人把待开始的任务推进到进行中，返回开工后的任务。给了平台表示已派给该平台的 Agent，
// 责任方为用户时转为 Agent；没给说明是自己在做或已交给外部，责任方保持不变。
func (b *Board) Start(id, expectedSHA string, in ProgressInput) (*model.Task, error) {
	e, err := b.StartEntry(id, expectedSHA, in)
	if err != nil {
		return nil, err
	}
	return &e.Task, nil
}

// HookRejectOutcome 描述单次持锁内完成聊天口令打回的结果。
type HookRejectOutcome struct {
	Entry    Entry
	SelfSeq  int64
	Message  string // 给模型的回复文案（含成功确认、未命中、多卡歧义等）
	Rejected bool
}

// 任务建好后分区规则或目录指向可能改变，不能只信任务文件里的旧分区名。
func (b *Board) hookTaskInZone(t *model.Task, zoneName string) bool {
	if t.Zone != zoneName {
		return false
	}
	_, dir, err := b.resolveDirForZone(t.ProjectDir, zoneName)
	return err == nil && dir == t.ProjectDir
}

// RejectForHook 在单次带 ctx 截止时间的目录锁事务内完成「定位待验收卡 → 分区校验 → ApplyReject → Save → 写事件」，
// 避免双次加锁 TOCTOU 与 5s 默认锁超时击穿 Hook 的 500ms 硬预算。
func (b *Board) RejectForHook(ctx context.Context, zoneName, resolvedDir, explicitID, reason string) HookRejectOutcome {
	var out HookRejectOutcome
	err := b.st.WithLockContext(ctx, func(tx *store.Tx) error {
		var t *model.Task
		var sha string
		if explicitID != "" {
			id, err := store.CanonicalID(explicitID)
			if err != nil {
				out.Message = "[AgentBoard] 未在当前分区找到可打回的任务 " + explicitID + "（仅支持打回当前分区的「待验收」任务）。"
				return nil
			}
			got, gsha, err := tx.Get(id)
			if err != nil || !b.hookTaskInZone(got, zoneName) {
				out.Message = "[AgentBoard] 未在当前分区找到可打回的任务 " + id + "（仅支持打回当前分区的「待验收」任务）。"
				return nil
			}
			if got.Status != model.StatusReview {
				out.Message = "[AgentBoard] 任务 " + got.ID + " 当前状态为「" + string(got.Status) + "」，不是「待验收」，未执行打回。"
				return nil
			}
			t, sha = got, gsha
		} else {
			entries, warnings, err := tx.List()
			if err != nil {
				return err
			}
			if len(warnings) > 0 {
				out.Message = "[AgentBoard] 无法确认待验收任务是否唯一，未执行打回。请核对后指定任务编号。"
				return nil
			}
			var related []store.Entry
			for _, e := range entries {
				if e.Task.Status == model.StatusReview && events.Related(e.Task.ProjectDir, resolvedDir) && b.hookTaskInZone(&e.Task, zoneName) {
					related = append(related, e)
				}
			}
			switch len(related) {
			case 0:
				out.Message = "[AgentBoard] 当前目录没有「待验收」任务，未执行打回。"
				return nil
			case 1:
				cp := related[0].Task
				t, sha = &cp, related[0].SHA256
			default:
				ids := make([]string, 0, len(related))
				for _, e := range related {
					ids = append(ids, e.Task.ID)
				}
				out.Message = "[AgentBoard] 当前目录有多个「待验收」任务（" + strings.Join(ids, "、") + "），请用「打回 T-xxx：原因」指定编号。"
				return nil
			}
		}
		if err := model.ApplyReject(t, reason, b.now(), model.ActorHuman); err != nil {
			return err
		}
		newSHA, err := tx.Save(t, sha)
		if err != nil {
			return err
		}
		out.SelfSeq = b.emitEvent(&eventSpec{typ: events.TypeRejected, reason: reason}, t)
		out.Entry = taskEntry(tx, t, newSHA)
		out.Rejected = true
		out.Message = "[AgentBoard] 已按用户口令自动打回 " + t.ID + "「" + t.Title + "」（原因：" + reason + "），任务已退回「进行中」并交还 Agent，请结合上述修改意见返工并在完成后重新 task_submit_review。"
		return nil
	})
	if err != nil {
		return HookRejectOutcome{}
	}
	return out
}

// HookAcceptOutcome 描述单次持锁内完成聊天口令验收归档的结果。
type HookAcceptOutcome struct {
	Entry    Entry
	SelfSeq  int64
	Message  string // 给模型的回复文案（含成功确认、未命中、多卡歧义、冲突拦截等）
	Accepted bool
}

// AcceptForHook 在单次带 ctx 截止时间的目录锁事务内完成「定位待验收卡 → 分区校验 → 同号暂停冲突校验 → ApplyAcceptWithNote → Move → 写事件」，
// 避免双次加锁 TOCTOU 与 5s 默认锁超时击穿 Hook 的 500ms 硬预算。
// 无编号匹配采用分层安全策略：优先当前目录精确匹配，其次祖先项目目录匹配；绝不从父目录自动归档严格子目录的任务。
func (b *Board) AcceptForHook(ctx context.Context, zoneName, resolvedDir, explicitID string, hasFollowUp bool) HookAcceptOutcome {
	var out HookAcceptOutcome
	err := b.st.WithLockContext(ctx, func(tx *store.Tx) error {
		var t *model.Task
		var sha string
		if explicitID != "" {
			id, err := store.CanonicalID(explicitID)
			if err != nil {
				out.Message = "[AgentBoard] 未在当前分区找到可验收的任务 " + explicitID + "（仅支持验收当前分区的「待验收」任务），未执行归档，请告知用户。"
				return nil
			}
			got, gsha, err := tx.Get(id)
			if err != nil || !b.hookTaskInZone(got, zoneName) {
				out.Message = "[AgentBoard] 未在当前分区找到可验收的任务 " + id + "（仅支持验收当前分区的「待验收」任务），未执行归档，请告知用户。"
				return nil
			}
			if got.Status != model.StatusReview {
				out.Message = "[AgentBoard] 任务 " + got.ID + " 当前状态为「" + string(got.Status) + "」，不是「待验收」，未执行归档，请告知用户。"
				return nil
			}
			t, sha = got, gsha
		} else {
			entries, warnings, err := tx.List()
			if err != nil {
				return err
			}
			// 不完整的列表不能证明只有一张待验收卡。警告可能包含其他分区的信息。
			if len(warnings) > 0 {
				out.Message = "[AgentBoard] 无法确认待验收任务是否唯一，未执行归档。请核对后用「通过 T-xxx」指定编号。"
				return nil
			}
			var exact, ancestors, children []store.Entry
			for _, e := range entries {
				if err := ctx.Err(); err != nil {
					return err
				}
				if e.Task.Status != model.StatusReview || !events.Related(e.Task.ProjectDir, resolvedDir) || !b.hookTaskInZone(&e.Task, zoneName) {
					continue
				}
				switch {
				case e.Task.ProjectDir == resolvedDir:
					exact = append(exact, e)
				case model.Within(e.Task.ProjectDir, resolvedDir):
					ancestors = append(ancestors, e)
				default:
					children = append(children, e)
				}
			}
			candidates := exact
			if len(candidates) == 0 {
				candidates = ancestors
			}
			switch len(candidates) {
			case 0:
				if len(children) > 0 {
					ids := make([]string, 0, len(children))
					for _, e := range children {
						ids = append(ids, e.Task.ID)
					}
					out.Message = "[AgentBoard] 当前目录没有直接绑定的「待验收」任务；子目录存在待验收任务（" + strings.Join(ids, "、") + "），请先告知用户未执行归档，并请用户用「通过 T-xxx」显式确认。"
					return nil
				}
				out.Message = "[AgentBoard] 当前目录没有「待验收」任务，未执行归档，请告知用户。"
				return nil
			case 1:
				cp := candidates[0].Task
				t, sha = &cp, candidates[0].SHA256
			default:
				ids := make([]string, 0, len(candidates))
				for _, e := range candidates {
					ids = append(ids, e.Task.ID)
				}
				out.Message = "[AgentBoard] 当前目录有多个「待验收」任务（" + strings.Join(ids, "、") + "），请先告知用户未执行归档，并请用户用「通过 T-xxx」或「通过 T-xxx：下一步内容」指定编号。"
				return nil
			}
		}
		if err := checkPausedDuplicate(tx, t.ID); err != nil {
			if isCode(err, model.CodeArchiveConflict) {
				out.Message = "[AgentBoard] 任务 " + t.ID + " 同时存在活跃和暂停副本，请先告知用户未执行归档并在看板核对。"
				return nil
			}
			return err
		}
		if err := model.ApplyAcceptWithNote(t, "用户在对话中通过口令验收", b.now(), model.ActorHuman); err != nil {
			return err
		}
		data, err := model.MarshalTask(t)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tx.Move(t.ID, sha, store.DirTasks, store.DirArchiveDone, data); err != nil {
			return err
		}
		out.SelfSeq = b.emitEvent(&eventSpec{typ: events.TypeAccepted, reason: "对话口令验收"}, t)
		out.Entry = taskEntry(tx, t, store.SHA256Hex(data))
		out.Accepted = true
		if hasFollowUp {
			out.Message = "[AgentBoard] 已按用户口令自动验收通过并归档 " + t.ID + "「" + t.Title + "」。请继续处理用户随后的新请求（若涉及新交付物，请先调 task_list / task_upsert 建新卡，勿再修改已归档的 " + t.ID + "）。"
		} else {
			out.Message = "[AgentBoard] 已按用户口令自动验收通过并归档 " + t.ID + "「" + t.Title + "」。"
		}
		return nil
	})
	if err != nil {
		if ctx.Err() == nil {
			return HookAcceptOutcome{Message: "[AgentBoard] 自动归档遇到异常，未确认归档完成，请告知用户在看板核对。"}
		}
		return HookAcceptOutcome{}
	}
	return out
}

// StartEntry 与 Start 相同，并在同一个文件锁内返回落盘后的任务与最新指纹。
// 只有显式指定了平台才发 started 事件：人给自己开工不产生 Agent 感知的派分通知。
func (b *Board) StartEntry(id, expectedSHA string, in ProgressInput) (Entry, error) {
	var spec *eventSpec
	if strings.TrimSpace(in.Platform) != "" {
		spec = &eventSpec{typ: events.TypeStarted, requirePlatform: true}
	}
	return b.updateEntryEvent(id, expectedSHA, func(t *model.Task) error {
		if t.Status != model.StatusTodo {
			return model.E(model.CodeInvalidTransition, "任务 %s 的状态是「%s」，只有「待开始」的任务可以开工", t.ID, t.Status)
		}
		return model.ApplyProgress(t, model.ProgressInput{
			Platform: in.Platform, NextStep: in.NextStep,
			Actor: model.ActorHuman, Now: b.now(),
		})
	}, spec)
}

// Submit 人把进行中的任务提交为待验收；已是待验收时幂等追加。产物路径先按任务所在分区校验。
func (b *Board) Submit(id, expectedSHA string, in model.SubmitInput) error {
	_, err := b.SubmitEntry(id, expectedSHA, in)
	return err
}

// SubmitEntry 与 Submit 相同，并在同一个文件锁内返回落盘后的任务与最新指纹。
func (b *Board) SubmitEntry(id, expectedSHA string, in model.SubmitInput) (Entry, error) {
	id, err := store.CanonicalID(id)
	if err != nil {
		return Entry{}, err
	}
	var out Entry
	if err := b.st.WithLock(func(tx *store.Tx) error {
		t, sha, err := tx.Get(id)
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		zone, err := b.cfg.Zones.ByName(t.Zone)
		if err != nil {
			return err
		}
		artifacts := make([]string, 0, len(in.Artifacts))
		for _, raw := range in.Artifacts {
			rel, err := model.NormalizeArtifact(t.ProjectDir, raw, zone)
			if err != nil {
				return err
			}
			artifacts = append(artifacts, rel)
		}
		in.Artifacts, in.Actor, in.Now = artifacts, model.ActorHuman, b.now()
		if err := model.ApplySubmitReview(t, in); err != nil {
			return err
		}
		newSHA, err := tx.Save(t, sha)
		if err != nil {
			return err
		}
		out = taskEntry(tx, t, newSHA)
		return nil
	}); err != nil {
		return Entry{}, err
	}
	b.notifyMutated()
	return out, nil
}

// Resume 人工恢复已暂停的任务，迁回 tasks/；原项目目录必须仍然存在。
func (b *Board) Resume(id, expectedSHA string) error {
	_, err := b.ResumeEntry(id, expectedSHA)
	return err
}

// ResumeEntry 与 Resume 相同，并在同一个文件锁内返回迁回后的任务与最新指纹。
func (b *Board) ResumeEntry(id, expectedSHA string) (Entry, error) {
	id, err := store.CanonicalID(id)
	if err != nil {
		return Entry{}, err
	}
	var out Entry
	if err := b.st.WithLock(func(tx *store.Tx) error {
		// 上次恢复若在写回 tasks/ 之后、删除暂停副本之前中断，两边会各有一份；活跃的那份是最新的，保留它并清掉残留。
		if _, _, err := tx.Get(id); err == nil {
			if err := tx.DropArchived(id); err != nil {
				return err
			}
			return model.E(model.CodeInvalidTransition, "任务 %s 已在进行中，不在暂停状态", id)
		}
		t, sha, err := tx.GetPaused(id)
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		if fi, err := os.Stat(t.ProjectDir); err != nil || !fi.IsDir() {
			return model.E(model.CodeInvalidField, "原项目目录已不存在，无法恢复：%s", t.ProjectDir)
		}
		if err := model.ApplyResume(t, b.now(), model.ActorHuman); err != nil {
			return err
		}
		data, err := model.MarshalTask(t)
		if err != nil {
			return err
		}
		if err := tx.Move(id, sha, store.DirArchivePaused, store.DirTasks, data); err != nil {
			return err
		}
		b.emitEvent(&eventSpec{typ: events.TypeResumed}, t)
		out = taskEntry(tx, t, store.SHA256Hex(data))
		return nil
	}); err != nil {
		return Entry{}, err
	}
	b.notifyMutated()
	return out, nil
}

// EditEntry 人工轻量编辑活跃任务的标题、目标、下一步与验收清单。
// 锁内校验 CAS 指纹后应用 ApplyEdit；无任何字段变化时幂等成功：
// 不写盘、不推进指纹、不触发写盘通知（updateEntry 的通用路径做不到这一点，故单独实现）。
func (b *Board) EditEntry(id, expectedSHA string, in model.EditInput) (Entry, error) {
	in.Actor = model.ActorHuman
	in.Now = b.now()
	id, err := store.CanonicalID(id)
	if err != nil {
		return Entry{}, err
	}
	var out Entry
	changed := false
	err = b.st.WithLock(func(tx *store.Tx) error {
		t, sha, err := tx.Get(id)
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		if in.MainID != nil {
			m, err := b.validateMainRef(tx, *in.MainID, t.Zone, false)
			if err != nil {
				return err
			}
			if m != nil {
				in.MainID = &m.ID
			}
		}
		before, err := model.MarshalTask(t)
		if err != nil {
			return err
		}
		if err := model.ApplyEdit(t, in); err != nil {
			return err
		}
		after, err := model.MarshalTask(t)
		if err != nil {
			return err
		}
		if bytes.Equal(before, after) {
			out = taskEntry(tx, t, sha)
			return nil
		}
		newSHA, err := tx.Save(t, sha)
		if err != nil {
			return err
		}
		changed = true
		out = taskEntry(tx, t, newSHA)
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

// 同号暂停副本可能包含尚未核对的内容，写入完成归档前一律保留两份源文件。
func checkPausedDuplicate(tx *store.Tx, id string) error {
	paused, err := tx.OccupiedIDs(store.DirArchivePaused)
	if err != nil {
		return err
	}
	if paused[id] {
		return model.E(model.CodeArchiveConflict, "任务 %s 同时存在活跃和暂停副本，请先核对，未执行归档", id)
	}
	return nil
}

// archiveEntry 在锁内校验指纹、应用规则，再把更新后的任务移入 toDir，并返回落盘后的任务与归档指纹。
// ev 非空时在移动成功后于锁内追加事件。
func (b *Board) archiveEntry(id, expectedSHA, toDir string, apply func(*model.Task) error, ev *eventSpec) (Entry, error) {
	id, err := store.CanonicalID(id)
	if err != nil {
		return Entry{}, err
	}
	var out Entry
	if err := b.st.WithLock(func(tx *store.Tx) error {
		t, sha, err := tx.Get(id)
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		if err := apply(t); err != nil {
			return err
		}
		if toDir == store.DirArchiveDone {
			if err := checkPausedDuplicate(tx, id); err != nil {
				return err
			}
		}
		data, err := model.MarshalTask(t)
		if err != nil {
			return err
		}
		if err := tx.Move(id, sha, store.DirTasks, toDir, data); err != nil {
			return err
		}
		b.emitEvent(ev, t)
		out = taskEntry(tx, t, store.SHA256Hex(data))
		return nil
	}); err != nil {
		return Entry{}, err
	}
	b.notifyMutated()
	return out, nil
}

// updateEntry 在锁内校验指纹、应用规则，再原地写回活跃任务，并返回落盘后的任务与最新指纹。
func (b *Board) updateEntry(id, expectedSHA string, apply func(*model.Task) error) (Entry, error) {
	return b.updateEntryEvent(id, expectedSHA, apply, nil)
}

// updateEntryEvent 与 updateEntry 相同，另在写盘成功后于锁内追加 ev 描述的事件。
func (b *Board) updateEntryEvent(id, expectedSHA string, apply func(*model.Task) error, ev *eventSpec) (Entry, error) {
	id, err := store.CanonicalID(id)
	if err != nil {
		return Entry{}, err
	}
	var out Entry
	if err := b.st.WithLock(func(tx *store.Tx) error {
		t, sha, err := tx.Get(id)
		if err != nil {
			return err
		}
		if err := store.CheckSHA(expectedSHA, sha, id); err != nil {
			return err
		}
		if err := apply(t); err != nil {
			return err
		}
		newSHA, err := tx.Save(t, sha)
		if err != nil {
			return err
		}
		b.emitEvent(ev, t)
		out = taskEntry(tx, t, newSHA)
		return nil
	}); err != nil {
		return Entry{}, err
	}
	b.notifyMutated()
	return out, nil
}

// update 是 updateEntry 的 error-only 便捷封装，保留给包内测试构造状态使用。
func (b *Board) update(id, expectedSHA string, apply func(*model.Task) error) error {
	_, err := b.updateEntry(id, expectedSHA, apply)
	return err
}

// Scope 是锁定在单个分区上的操作视图，供 MCP 使用。
type Scope struct {
	b    *Board
	zone *model.Zone
	// cwd 是本次调用解析出的工作目录，也是新建任务的 project_dir；仅 task_list 在固定分区模式下可为空。
	cwd string
}

// Scope 返回锁定在 zone 分区上的操作视图。
func (b *Board) Scope(zone *model.Zone, cwd string) *Scope {
	return &Scope{b: b, zone: zone, cwd: cwd}
}

// ZoneName 返回锁定的分区名。
func (s *Scope) ZoneName() string { return s.zone.Name }

// ListInput 是 MCP task_list 的筛选条件，零值表示不限。
type ListInput struct {
	Status model.Status
	Owner  model.Owner
}

// CheckView 是回给 MCP 的一条验收条款。
type CheckView struct {
	N       int    `json:"n"`
	Checked bool   `json:"checked"`
	Text    string `json:"text"`
}

// TaskView 是回给 MCP 的任务摘要。
type TaskView struct {
	MainID           string      `json:"main_id,omitempty"`
	MainTitle        string      `json:"main_title,omitempty"`
	ID               string      `json:"id"`
	Title            string      `json:"title"`
	Zone             string      `json:"zone"`
	ProjectDir       string      `json:"project_dir"`
	Status           string      `json:"status"`
	Owner            string      `json:"owner"`
	Platform         string      `json:"platform"`
	Progress         string      `json:"progress"`
	Next             string      `json:"next"`
	Checklist        []CheckView `json:"checklist"`
	Artifacts        []string    `json:"artifacts"`
	SHA256           string      `json:"sha256"`
	LatestReviewNote string      `json:"latest_review_note"`
}

// TaskDetailView 是 MCP task_get 回给 Agent 的任务完整详情：TaskView 全部字段 + 目标、时间与验收记录。
type TaskDetailView struct {
	FromTaskID string `json:"from_task_id,omitempty"`
	TaskView
	Goal         string   `json:"goal"`
	Created      string   `json:"created"`
	Updated      string   `json:"updated"`
	Voided       bool     `json:"voided"`
	Archived     bool     `json:"archived"`
	PausedReason string   `json:"paused_reason,omitempty"`
	ResumeWhen   string   `json:"resume_when,omitempty"`
	ReviewLog    []string `json:"review_log"`
}

// Candidate 是建卡查重时返回的同目录活跃任务。
type Candidate struct {
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// Result 是 MCP 写操作的回执。
type Result struct {
	Action     string      `json:"action"`
	TaskID     string      `json:"task_id,omitempty"`
	SHA256     string      `json:"sha256,omitempty"`
	Status     string      `json:"status,omitempty"`
	Progress   string      `json:"progress,omitempty"`
	Next       string      `json:"next,omitempty"`
	Checklist  []CheckView `json:"checklist,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	Hint       string      `json:"hint,omitempty"`
	Candidates []Candidate `json:"candidates,omitempty"`
}

func view(t *model.Task, sha string) TaskView {
	done, total := t.Progress()
	v := TaskView{
		MainID:           t.MainID,
		ID:               t.ID,
		Title:            t.Title,
		Zone:             t.Zone,
		ProjectDir:       t.ProjectDir,
		Status:           string(t.Status),
		Owner:            string(t.Owner),
		Platform:         t.Platform,
		Progress:         progress(done, total),
		Next:             t.Next,
		Checklist:        []CheckView{},
		Artifacts:        []string{},
		SHA256:           sha,
		LatestReviewNote: t.LatestReviewNote(),
	}
	for i, it := range t.Checklist {
		v.Checklist = append(v.Checklist, CheckView{N: i + 1, Checked: it.Checked, Text: it.Text})
	}
	v.Artifacts = append(v.Artifacts, t.Artifacts...)
	return v
}

func detailView(t *model.Task, sha string, archived bool) TaskDetailView {
	return TaskDetailView{
		FromTaskID:   t.FromTaskID,
		TaskView:     view(t, sha),
		Goal:         t.Goal,
		Created:      t.Created,
		Updated:      t.Updated,
		Voided:       t.Voided,
		Archived:     archived,
		PausedReason: t.PausedReason,
		ResumeWhen:   t.ResumeWhen,
		ReviewLog:    append([]string{}, t.ReviewLog...),
	}
}

func progress(done, total int) string {
	return strconv.Itoa(done) + "/" + strconv.Itoa(total)
}

func (v TaskView) result(action string) Result {
	return Result{
		Action:    action,
		TaskID:    v.ID,
		SHA256:    v.SHA256,
		Status:    v.Status,
		Progress:  v.Progress,
		Next:      v.Next,
		Checklist: v.Checklist,
	}
}

// List 返回锁定分区内的活跃任务。
func (s *Scope) List(in ListInput) ([]TaskView, error) {
	out, _, err := s.ListWithMains(in)
	return out, err
}

func (s *Scope) ListWithMains(in ListInput) ([]TaskView, []MainView, error) {
	out := []TaskView{}
	mains := []MainView{}
	err := s.b.st.WithLock(func(tx *store.Tx) error {
		entries, _, err := tx.List()
		if err != nil {
			return err
		}
		for _, e := range entries {
			t := &e.Task
			if t.Zone != s.zone.Name || (in.Status != "" && t.Status != in.Status) || (in.Owner != "" && t.Owner != in.Owner) {
				continue
			}
			v := view(t, e.SHA256)
			v.MainTitle = s.mainTitle(tx, t.MainID)
			out = append(out, v)
		}
		lines, _, err := tx.ListMains()
		if err != nil {
			return err
		}
		for _, e := range lines {
			m := e.Main
			if m.Zone == s.zone.Name && s.zone.Allows(m.ProjectDir) {
				mains = append(mains, MainView{m.ID, m.Title, m.ProjectDir})
			}
		}
		return nil
	})
	return out, mains, err
}

// Get 只读返回锁定分区内的单个任务详情（活跃、已暂停或已归档）。
// 越区或不存在一律按 notInZone 返回 TASK_NOT_FOUND，绝不泄露其他分区是否存在该编号。
// 已归档与已暂停任务的 sha256 置空：明确表明它不可用于写回 CAS。
func (s *Scope) Get(taskID string) (TaskDetailView, error) {
	id, err := store.CanonicalID(taskID)
	if err != nil {
		return TaskDetailView{}, err
	}
	var out TaskDetailView
	err = s.b.st.WithLock(func(tx *store.Tx) error {
		var t *model.Task
		var sha string
		var err error
		if t, sha, err = tx.Get(id); err == nil {
			if t.Zone != s.zone.Name {
				return notInZone(id, s.zone.Name)
			}
			out = detailView(t, sha, false)
			out.MainTitle = s.mainTitle(tx, t.MainID)
			return nil
		}
		if e, ok := model.AsError(err); !ok || e.Code != model.CodeTaskNotFound {
			return err
		}
		if t, sha, err = tx.GetPaused(id); err == nil {
			if t.Zone != s.zone.Name {
				return notInZone(id, s.zone.Name)
			}
			out = detailView(t, "", false)
			out.MainTitle = s.mainTitle(tx, t.MainID)
			return nil
		}
		if e, ok := model.AsError(err); !ok || e.Code != model.CodeTaskNotFound {
			return err
		}
		t, sha, err = tx.GetDone(id)
		if err != nil {
			if e, ok := model.AsError(err); ok && e.Code == model.CodeTaskNotFound {
				return notInZone(id, s.zone.Name)
			}
			return err
		}
		if t.Zone != s.zone.Name {
			return notInZone(id, s.zone.Name)
		}
		out = detailView(t, "", true)
		out.MainTitle = s.mainTitle(tx, t.MainID)
		return nil
	})
	if err != nil {
		return TaskDetailView{}, err
	}
	return out, nil
}

// UpsertInput 是 MCP task_upsert 的入参。
type UpsertInput struct {
	MainID         string
	TaskID         string
	ExpectedSHA    string
	Platform       string
	Title          string
	NextStep       string
	CheckItems     []string
	AddArtifacts   []string
	Checklist      []string
	CrossSession   bool
	NeedsReview    bool
	ForceNew       bool
	ForceNewReason string
	Note           string
}

// Upsert 更新已有任务（登记开工或上报进度），TaskID 为空时新建。
// 新建必须 cross_session 或 needs_review，同目录已有活跃任务时默认返回候选。
func (s *Scope) Upsert(in UpsertInput) (Result, error) {
	if in.TaskID == "" {
		return s.create(in)
	}
	id, err := store.CanonicalID(in.TaskID)
	if err != nil {
		return Result{}, err
	}
	var res Result
	err = s.b.st.WithLock(func(tx *store.Tx) error {
		t, sha, err := s.load(tx, id)
		if err != nil {
			return err
		}
		if t.Status == model.StatusReview {
			return alreadyPending(t)
		}
		if err := store.CheckSHA(in.ExpectedSHA, sha, id); err != nil {
			return err
		}
		if err := s.bindMissingMain(tx, t, in.MainID); err != nil {
			return err
		}
		artifacts := make([]string, 0, len(in.AddArtifacts))
		for _, raw := range in.AddArtifacts {
			rel, err := model.NormalizeArtifact(t.ProjectDir, raw, s.zone)
			if err != nil {
				return err
			}
			artifacts = append(artifacts, rel)
		}
		err = model.ApplyProgress(t, model.ProgressInput{
			Platform:     in.Platform,
			NextStep:     in.NextStep,
			CheckItems:   in.CheckItems,
			AddArtifacts: artifacts,
			Note:         in.Note,
			Actor:        model.ActorMCP,
			Now:          s.b.now(),
		})
		if err != nil {
			return err
		}
		newSHA, err := tx.Save(t, in.ExpectedSHA)
		if err != nil {
			return err
		}
		res = view(t, newSHA).result(ActionUpdated)
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	s.b.notifyMutated()
	return res, nil
}

// ASCII 单词边界允许编号紧邻中文，同时避免 T-001 命中 T-0010 或 XT-001。
var titleTaskID = regexp.MustCompile(`\bT-[0-9]{3,}\b`)

func (s *Scope) create(in UpsertInput) (Result, error) {
	if !in.CrossSession && !in.NeedsReview {
		return Result{
			Action: ActionSkipped,
			Reason: "一次性会话内小事不建卡",
			Hint:   "只有跨会话继续或需要人工验收的工作才建卡；确实需要时传 cross_session=true 或 needs_review=true",
		}, nil
	}
	if s.cwd == "" {
		return Result{}, model.E(model.CodeMissingCWD, "新建任务需要 cwd 作为项目目录")
	}
	// 新建的清单全部未勾选；带 check_items 多半是想更新已有任务，静默忽略会让调用方以为已经勾上。
	if len(in.CheckItems) > 0 {
		return Result{}, model.E(model.CodeInvalidArgument, "新建任务不能同时勾选验收清单").
			WithHint("先建卡；要勾选清单请带 task_id 调用 task_upsert")
	}
	newInput := model.CreateInput{
		Title:      in.Title,
		Zone:       s.zone.Name,
		ProjectDir: s.cwd,
		Platform:   in.Platform,
		Checklist:  in.Checklist,
		Next:       in.NextStep,
		Note:       in.Note,
		Actor:      model.ActorMCP,
		Now:        s.b.now(),
	}
	titleIDs := titleTaskID.FindAllString(strings.ToUpper(in.Title), model.MaxTitleRunes)
	var res Result
	err := s.b.st.WithLock(func(tx *store.Tx) error {
		m, err := s.b.validateMainRef(tx, strings.TrimSpace(in.MainID), s.zone.Name, true)
		if err != nil {
			return err
		}
		if m != nil {
			newInput.MainID = m.ID
		}
		entries, _, err := tx.List()
		if err != nil {
			return err
		}
		var cands, referenced []Candidate
		for _, e := range entries {
			t := &e.Task
			if t.Zone != s.zone.Name || t.ProjectDir != s.cwd {
				continue
			}
			c := Candidate{TaskID: t.ID, Title: t.Title, Status: string(t.Status)}
			cands = append(cands, c)
			// 仅在同分区、同目录的候选中比对规范编号，绝不按标题里的编号查库。
			if t.Status == model.StatusReview && slices.Contains(titleIDs, t.ID) {
				referenced = append(referenced, c)
			}
		}
		if len(referenced) > 0 {
			res = Result{
				Action:     ActionSkipped,
				Reason:     "标题引用了同目录的待验收任务，返工或补充不另建卡",
				Hint:       "请直接对 candidates 中的原 task_id 调用 task_submit_review，追加最新改动、产物与验证说明。不要用 force_new 另建重复卡。",
				Candidates: referenced,
			}
			return nil
		}
		if len(cands) > 0 && !in.ForceNew {
			res = Result{
				Action:     ActionSkipped,
				Reason:     "该项目目录已有活跃任务，未建重复卡",
				Hint:       "待开始或进行中的任务请带原 task_id 调用 task_upsert。待验收任务返工后直接对原 task_id 调用 task_submit_review。仅独立并行的新交付物可传 force_new=true 和 force_new_reason。",
				Candidates: cands,
			}
			return nil
		}
		var reason string
		if len(cands) > 0 && in.ForceNew {
			reason, err = model.NormalizeForceNewReason(in.ForceNewReason)
			if err != nil {
				return err
			}
			if reason == "" {
				res = Result{
					Action:     ActionSkipped,
					Reason:     "同目录已有活跃任务，force_new=true 必须提供至少 4 字的 force_new_reason 说明为何不能复用原卡",
					Hint:       "同一交付物、同一张图或同一功能的续改请复用原卡。进行中用 task_upsert，待验收直接对原 task_id 调用 task_submit_review 补交。确属独立并行新交付物再补传 force_new_reason。",
					Candidates: cands,
				}
				return nil
			}
		}
		// 先校验再占编号：校验失败不消耗编号。
		if _, err := model.NewTask("T-000", newInput); err != nil {
			return err
		}
		id, err := tx.NextID()
		if err != nil {
			return err
		}
		t, err := model.NewTask(id, newInput)
		if err != nil {
			return err
		}
		if reason != "" {
			t.LogIndependentCreation(reason, newInput.Now)
		}
		sha, err := tx.Save(t, "")
		if err != nil {
			return err
		}
		res = view(t, sha).result(ActionCreated)
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	// skipped（同目录已有活跃任务）没有写盘，不触发刷新。
	if res.Action == ActionCreated {
		s.b.notifyMutated()
	}
	return res, nil
}

// SubmitInput 是 MCP task_submit_review 的入参。
type SubmitInput struct {
	TaskID       string
	Platform     string
	Summary      string
	Artifacts    []string
	Verification string
}

// SubmitReview 把进行中的任务提交为待验收；已是待验收时幂等追加产物与验证说明。
func (s *Scope) SubmitReview(in SubmitInput) (Result, error) {
	id, err := store.CanonicalID(in.TaskID)
	if err != nil {
		return Result{}, err
	}
	var res Result
	err = s.b.st.WithLock(func(tx *store.Tx) error {
		t, _, err := s.load(tx, id)
		if err != nil {
			return err
		}
		artifacts := make([]string, 0, len(in.Artifacts))
		for _, raw := range in.Artifacts {
			rel, err := model.NormalizeArtifact(t.ProjectDir, raw, s.zone)
			if err != nil {
				return err
			}
			artifacts = append(artifacts, rel)
		}
		appending := t.Status == model.StatusReview
		err = model.ApplySubmitReview(t, model.SubmitInput{
			Platform:     in.Platform,
			Summary:      in.Summary,
			Verification: in.Verification,
			Artifacts:    artifacts,
			Actor:        model.ActorMCP,
			Now:          s.b.now(),
		})
		if err != nil {
			return err
		}
		sha, err := tx.Save(t, "")
		if err != nil {
			return err
		}
		action := ActionSubmitted
		if appending {
			action = ActionAppended
		}
		res = view(t, sha).result(action)
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	s.b.notifyMutated()
	return res, nil
}

// load 读取活跃任务，并确认它属于本次调用锁定的分区；越区任务按不存在处理，不泄露其他分区的信息。
func (s *Scope) load(tx *store.Tx, id string) (*model.Task, string, error) {
	t, sha, err := tx.Get(id)
	if err != nil {
		if _, ok := model.AsError(err); ok {
			return nil, "", notInZone(id, s.zone.Name)
		}
		return nil, "", err
	}
	if t.Zone != s.zone.Name {
		return nil, "", notInZone(id, s.zone.Name)
	}
	return t, sha, nil
}

func notInZone(id, zone string) error {
	return model.E(model.CodeTaskNotFound, "任务 %s 不存在或不在当前分区「%s」", id, zone).
		WithHint("先调用 task_list 查看当前分区的任务")
}

func alreadyPending(t *model.Task) error {
	return model.E(model.CodeAlreadyPendingReview, "任务 %s 已是「待验收」，不能用 task_upsert 改回进行中", t.ID).
		WithHint(model.PendingReviewHint)
}
