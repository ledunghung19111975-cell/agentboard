//go:build appapi

// Package appapi 是原生 Mac App 与 Go 引擎之间的短命 JSON 协议层。
// 只有带 appapi 构建标签的 Helper 二进制（AgentBoard.app/Contents/Helpers/agentboard）才注册这个入口；
// 公共 CLI/MCP 二进制默认不编入它，避免非 TTY 进程绕过人工验收闸门。
package appapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"agentboard/internal/board"
	"agentboard/internal/config"
	"agentboard/internal/model"
	"agentboard/internal/store"
	"agentboard/internal/version"
)

// MaxRequestSize 是请求体上限（1 MiB）；超过它一律按 INVALID_ARGUMENTS 拒绝。
const MaxRequestSize = 1 << 20

// Request 是唯一允许的请求外层结构。
type Request struct {
	Op     string          `json:"op"`
	Params json.RawMessage `json:"params"`
}

// ErrorResponse 是失败响应；Hint 省略为空。
type ErrorResponse struct {
	OK      bool   `json:"ok"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

type OKResponse struct {
	OK   bool `json:"ok"`
	Data any  `json:"data"`
}

// ErrorJSON 把业务错误编码成稳定的 JSON 失败响应。
func ErrorJSON(code, message, hint string) []byte {
	out, _ := json.Marshal(ErrorResponse{OK: false, Code: code, Message: message, Hint: hint})
	return out
}

// ErrorJSONFor 把任意错误转成 JSON：业务错误保留错误码与提示，其余归为 INTERNAL。
func ErrorJSONFor(err error) []byte {
	if e, ok := model.AsError(err); ok {
		return ErrorJSON(e.Code, e.Message, e.Hint)
	}
	return ErrorJSON("INTERNAL", err.Error(), "")
}

// Server 在固定的配置与数据目录上处理一次请求。
type Server struct {
	b            *board.Board
	cfg          *config.Config
	configPath   string
	configExists bool
}

func New(b *board.Board, cfg *config.Config, configPath string, configExists bool) *Server {
	return &Server{b: b, cfg: cfg, configPath: configPath, configExists: configExists}
}

// Handle 解析并处理一条请求，永远返回一条 JSON 响应（成功或失败），不会把错误抛给调用方。
func (s *Server) Handle(raw []byte) []byte {
	if len(raw) > MaxRequestSize {
		return ErrorJSON(model.CodeInvalidArgument, "请求超过 1 MiB 上限", "")
	}
	if !utf8.Valid(raw) {
		return ErrorJSON(model.CodeInvalidArgument, "请求不是合法的 UTF-8", "")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var req Request
	if err := dec.Decode(&req); err != nil {
		return ErrorJSON(model.CodeInvalidArgument, "请求 JSON 无法解析："+err.Error(), "")
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return ErrorJSON(model.CodeInvalidArgument, "请求 JSON 末尾有多余内容", "")
	}
	if strings.TrimSpace(req.Op) == "" {
		return ErrorJSON(model.CodeInvalidArgument, "缺少 op", "")
	}
	data, err := s.dispatch(req.Op, req.Params)
	if err != nil {
		return ErrorJSONFor(err)
	}
	out, err := json.Marshal(OKResponse{OK: true, Data: data})
	if err != nil {
		return ErrorJSON("INTERNAL", "序列化响应失败："+err.Error(), "")
	}
	return out
}

func decodeParams(raw json.RawMessage, v any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return model.E(model.CodeInvalidArgument, "params 无法解析：%v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return model.E(model.CodeInvalidArgument, "params 末尾有多余内容")
	}
	return nil
}

func requireSHA(expected string) error {
	if strings.TrimSpace(expected) == "" {
		return model.E(model.CodeMissingField, "expected_sha256 必填")
	}
	return nil
}

func (s *Server) dispatch(op string, params json.RawMessage) (any, error) {
	switch op {
	case "set_main", "main_create", "main_edit", "main_finish", "main_reopen", "main_timeline":
		return s.mainOperation(op, params)
	case "snapshot":
		return s.opSnapshot(params)
	case "resolve_zone":
		return s.opResolveZone(params)
	case "create":
		return s.opCreate(params)
	case "start":
		return s.opStart(params)
	case "submit":
		return s.opSubmit(params)
	case "accept":
		return s.opAccept(params)
	case "batch_accept":
		return s.opBatchAccept(params)
	case "reject":
		return s.opReject(params)
	case "pause":
		return s.opPause(params)
	case "resume":
		return s.opResume(params)
	case "void":
		return s.opVoid(params)
	case "resolve_artifact":
		return s.opResolveArtifact(params)
	case "list_archived":
		return s.opListArchived(params)
	case "edit":
		return s.opEdit(params)
	default:
		return nil, model.E(model.CodeInvalidArgument, "未知操作 %q", op)
	}
}

// ---- 响应模型 ----

type ZoneJSON struct {
	Name       string   `json:"name"`
	AllowRoots []string `json:"allow_roots"`
	DenyRoots  []string `json:"deny_roots"`
}

type CheckJSON struct {
	Checked bool   `json:"checked"`
	Text    string `json:"text"`
}

type SectionJSON struct {
	Title string   `json:"title"`
	Body  []string `json:"body"`
}

// TaskJSON 是完整任务对象：模型全部字段 + 指纹 + 任务书 + 进度与最近记录。
type TaskJSON struct {
	MainID           string        `json:"main_id"`
	MainTitle        string        `json:"main_title"`
	FromTaskID       string        `json:"from_task_id"`
	ID               string        `json:"id"`
	Title            string        `json:"title"`
	Zone             string        `json:"zone"`
	ProjectDir       string        `json:"project_dir"`
	Status           string        `json:"status"`
	Owner            string        `json:"owner"`
	Platform         string        `json:"platform"`
	Next             string        `json:"next"`
	Created          string        `json:"created"`
	Updated          string        `json:"updated"`
	Artifacts        []string      `json:"artifacts"`
	Voided           bool          `json:"voided"`
	PausedReason     string        `json:"paused_reason"`
	ResumeWhen       string        `json:"resume_when"`
	Goal             string        `json:"goal"`
	Checklist        []CheckJSON   `json:"checklist"`
	ChecklistExtra   []string      `json:"checklist_extra"`
	ReviewLog        []string      `json:"review_log"`
	ExtraSections    []SectionJSON `json:"extra_sections"`
	Preamble         string        `json:"preamble"`
	SHA256           string        `json:"sha256"`
	Brief            string        `json:"brief"`
	ProgressDone     int           `json:"progress_done"`
	ProgressTotal    int           `json:"progress_total"`
	LatestReviewNote string        `json:"latest_review_note"`
}

func toTaskJSON(e board.Entry) TaskJSON {
	t := e.Task
	done, total := t.Progress()
	checks := make([]CheckJSON, 0, len(t.Checklist))
	for _, c := range t.Checklist {
		checks = append(checks, CheckJSON{Checked: c.Checked, Text: c.Text})
	}
	extra := make([]SectionJSON, 0, len(t.ExtraSections))
	for _, sec := range t.ExtraSections {
		extra = append(extra, SectionJSON{Title: sec.Title, Body: append([]string{}, sec.Body...)})
	}
	return TaskJSON{
		MainID: t.MainID, MainTitle: e.MainTitle, FromTaskID: t.FromTaskID,
		ID:               t.ID,
		Title:            t.Title,
		Zone:             t.Zone,
		ProjectDir:       t.ProjectDir,
		Status:           string(t.Status),
		Owner:            string(t.Owner),
		Platform:         t.Platform,
		Next:             t.Next,
		Created:          t.Created,
		Updated:          t.Updated,
		Artifacts:        append([]string{}, t.Artifacts...),
		Voided:           t.Voided,
		PausedReason:     t.PausedReason,
		ResumeWhen:       t.ResumeWhen,
		Goal:             t.Goal,
		Checklist:        checks,
		ChecklistExtra:   append([]string{}, t.ChecklistExtra...),
		ReviewLog:        append([]string{}, t.ReviewLog...),
		ExtraSections:    extra,
		Preamble:         t.Preamble,
		SHA256:           e.SHA256,
		Brief:            t.BriefWithContext(e.MainTitle),
		ProgressDone:     done,
		ProgressTotal:    total,
		LatestReviewNote: t.LatestReviewNote(),
	}
}

type SnapshotData struct {
	MainLines    []MainLineSummaryJSON `json:"main_lines"`
	Version      string                `json:"version"`
	DataDir      string                `json:"data_dir"`
	ConfigPath   string                `json:"config_path"`
	ConfigExists bool                  `json:"config_exists"`
	Zones        []ZoneJSON            `json:"zones"`
	Tasks        []TaskJSON            `json:"tasks"`
	Warnings     []string              `json:"warnings"`
}

type ResolveZoneData struct {
	Zone        string `json:"zone"`
	ResolvedDir string `json:"resolved_dir"`
}

type ResolveArtifactData struct {
	Path string `json:"path"`
}

type SimpleResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Voided bool   `json:"voided,omitempty"`
}

// ---- 操作实现 ----

type snapshotParams struct {
	IncludePaused *bool `json:"include_paused"`
}

func (s *Server) opSnapshot(raw json.RawMessage) (any, error) {
	var p snapshotParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	include := true
	if p.IncludePaused != nil {
		include = *p.IncludePaused
	}
	entries, mains, warnings, err := s.b.SnapshotEntries(include)
	if err != nil {
		return nil, err
	}
	tasks := make([]TaskJSON, 0, len(entries))
	for _, e := range entries {
		tasks = append(tasks, toTaskJSON(e))
	}
	if warnings == nil {
		warnings = []string{}
	}
	zones := make([]ZoneJSON, 0, len(s.cfg.Zones))
	for _, z := range s.cfg.Zones {
		zones = append(zones, ZoneJSON{
			Name:       z.Name,
			AllowRoots: append([]string{}, z.AllowRoots...),
			DenyRoots:  append([]string{}, z.DenyRoots...),
		})
	}
	lines := make([]MainLineSummaryJSON, 0, len(mains))
	for _, m := range mains {
		lines = append(lines, mainSummaryJSON(m))
	}
	return SnapshotData{MainLines: lines,
		Version:      version.Version,
		DataDir:      s.cfg.DataDir,
		ConfigPath:   s.configPath,
		ConfigExists: s.configExists,
		Zones:        zones,
		Tasks:        tasks,
		Warnings:     warnings,
	}, nil
}

type resolveZoneParams struct {
	Dir string `json:"dir"`
}

func (s *Server) opResolveZone(raw json.RawMessage) (any, error) {
	var p resolveZoneParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Dir) == "" {
		return nil, model.E(model.CodeMissingField, "dir 必填")
	}
	zone, resolved, err := s.b.ResolveZoneForDir(p.Dir)
	if err != nil {
		return nil, err
	}
	return ResolveZoneData{Zone: zone, ResolvedDir: resolved}, nil
}

type createParams struct {
	MainID     string   `json:"main_id"`
	Title      string   `json:"title"`
	ProjectDir string   `json:"project_dir"`
	Zone       string   `json:"zone"`
	Goal       string   `json:"goal"`
	Owner      string   `json:"owner"`
	Platform   string   `json:"platform"`
	Next       string   `json:"next"`
	Checklist  []string `json:"checklist"`
}

func (s *Server) opCreate(raw json.RawMessage) (any, error) {
	var p createParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ProjectDir) == "" {
		return nil, model.E(model.CodeMissingField, "project_dir 必填")
	}
	e, err := s.b.CreateEntry(model.CreateInput{MainID: p.MainID,
		Title:      p.Title,
		Zone:       p.Zone,
		ProjectDir: p.ProjectDir,
		Owner:      model.Owner(p.Owner),
		Platform:   p.Platform,
		Goal:       p.Goal,
		Checklist:  p.Checklist,
		Next:       p.Next,
	})
	if err != nil {
		return nil, err
	}
	return toTaskJSON(e), nil
}

type startParams struct {
	ID             string `json:"id"`
	ExpectedSHA256 string `json:"expected_sha256"`
	Platform       string `json:"platform"`
	Next           string `json:"next"`
}

func (s *Server) opStart(raw json.RawMessage) (any, error) {
	var p startParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := requireSHA(p.ExpectedSHA256); err != nil {
		return nil, err
	}
	e, err := s.b.StartEntry(p.ID, p.ExpectedSHA256, board.ProgressInput{Platform: p.Platform, NextStep: p.Next})
	if err != nil {
		return nil, err
	}
	return toTaskJSON(e), nil
}

type submitParams struct {
	ID             string   `json:"id"`
	ExpectedSHA256 string   `json:"expected_sha256"`
	Platform       string   `json:"platform"`
	Summary        string   `json:"summary"`
	Verification   string   `json:"verification"`
	Artifacts      []string `json:"artifacts"`
}

func (s *Server) opSubmit(raw json.RawMessage) (any, error) {
	var p submitParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := requireSHA(p.ExpectedSHA256); err != nil {
		return nil, err
	}
	e, err := s.b.SubmitEntry(p.ID, p.ExpectedSHA256, model.SubmitInput{
		Platform:     p.Platform,
		Summary:      p.Summary,
		Verification: p.Verification,
		Artifacts:    p.Artifacts,
	})
	if err != nil {
		return nil, err
	}
	return toTaskJSON(e), nil
}

func (s *Server) opBatchAccept(raw json.RawMessage) (any, error) {
	var p struct {
		Items []board.BatchAcceptItem `json:"items"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	return s.b.BatchAccept(p.Items)
}

type acceptParams struct {
	FollowUp       *board.FollowUpInput `json:"follow_up"`
	ID             string               `json:"id"`
	ExpectedSHA256 string               `json:"expected_sha256"`
	ConfirmID      string               `json:"confirm_id"`
}

func (s *Server) opAccept(raw json.RawMessage) (any, error) {
	var p acceptParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := requireSHA(p.ExpectedSHA256); err != nil {
		return nil, err
	}
	id, err := store.CanonicalID(p.ID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ConfirmID) == "" {
		return nil, model.E(model.CodeMissingField, "confirm_id 必填")
	}
	confirm, err := store.CanonicalID(p.ConfirmID)
	if err != nil || confirm != id {
		return nil, model.E(model.CodeInvalidField, "confirm_id 与任务编号不一致")
	}
	result, err := s.b.AcceptWithFollowUp(id, p.ExpectedSHA256, p.FollowUp)
	if err != nil {
		return nil, err
	}
	out := AcceptResult{ID: id, Status: string(model.StatusDone), InheritedMainDropped: result.InheritedMainDropped}
	if result.Spawned != nil {
		task := toTaskJSON(*result.Spawned)
		out.Spawned = &task
	}
	return out, nil
}

type rejectParams struct {
	ID             string `json:"id"`
	ExpectedSHA256 string `json:"expected_sha256"`
	Reason         string `json:"reason"`
}

func (s *Server) opReject(raw json.RawMessage) (any, error) {
	var p rejectParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := requireSHA(p.ExpectedSHA256); err != nil {
		return nil, err
	}
	e, err := s.b.RejectEntry(p.ID, p.ExpectedSHA256, p.Reason)
	if err != nil {
		return nil, err
	}
	return toTaskJSON(e), nil
}

type pauseParams struct {
	ID             string `json:"id"`
	ExpectedSHA256 string `json:"expected_sha256"`
	Reason         string `json:"reason"`
	ResumeWhen     string `json:"resume_when"`
}

func (s *Server) opPause(raw json.RawMessage) (any, error) {
	var p pauseParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := requireSHA(p.ExpectedSHA256); err != nil {
		return nil, err
	}
	id, err := store.CanonicalID(p.ID)
	if err != nil {
		return nil, err
	}
	if err := s.b.Pause(id, p.ExpectedSHA256, p.Reason, p.ResumeWhen); err != nil {
		return nil, err
	}
	return SimpleResult{ID: id, Status: string(model.StatusPaused)}, nil
}

type resumeParams struct {
	ID             string `json:"id"`
	ExpectedSHA256 string `json:"expected_sha256"`
}

func (s *Server) opResume(raw json.RawMessage) (any, error) {
	var p resumeParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := requireSHA(p.ExpectedSHA256); err != nil {
		return nil, err
	}
	e, err := s.b.ResumeEntry(p.ID, p.ExpectedSHA256)
	if err != nil {
		return nil, err
	}
	return toTaskJSON(e), nil
}

type voidParams struct {
	ID             string `json:"id"`
	ExpectedSHA256 string `json:"expected_sha256"`
	Reason         string `json:"reason"`
}

func (s *Server) opVoid(raw json.RawMessage) (any, error) {
	var p voidParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := requireSHA(p.ExpectedSHA256); err != nil {
		return nil, err
	}
	id, err := store.CanonicalID(p.ID)
	if err != nil {
		return nil, err
	}
	if err := s.b.Void(id, p.ExpectedSHA256, p.Reason); err != nil {
		return nil, err
	}
	return SimpleResult{ID: id, Status: string(model.StatusDone), Voided: true}, nil
}

type resolveArtifactParams struct {
	ID    string `json:"id"`
	Index int    `json:"index"`
}

func (s *Server) opResolveArtifact(raw json.RawMessage) (any, error) {
	var p resolveArtifactParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ID) == "" {
		return nil, model.E(model.CodeMissingField, "id 必填")
	}
	if p.Index < 1 {
		return nil, model.E(model.CodeInvalidField, "index 必须从 1 开始")
	}
	path, err := s.b.ResolveArtifact(p.ID, p.Index)
	if err != nil {
		return nil, err
	}
	return ResolveArtifactData{Path: path}, nil
}

type listArchivedParams struct {
	Zone   string `json:"zone"`
	Query  string `json:"query"`
	Voided *bool  `json:"voided"`
	Limit  int    `json:"limit"`
}

// ArchivedListData 是 list_archived 的响应：已归档任务、筛选后总数与读取告警。
type ArchivedListData struct {
	Tasks    []TaskJSON `json:"tasks"`
	Total    int        `json:"total"`
	Warnings []string   `json:"warnings"`
}

func (s *Server) opListArchived(raw json.RawMessage) (any, error) {
	var p listArchivedParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	entries, total, warnings, err := s.b.ListArchivedEntries(board.ArchivedFilter{
		Zone:   p.Zone,
		Query:  p.Query,
		Voided: p.Voided,
		Limit:  p.Limit,
	})
	if err != nil {
		return nil, err
	}
	tasks := make([]TaskJSON, 0, len(entries))
	for _, e := range entries {
		tasks = append(tasks, toTaskJSON(e))
	}
	if warnings == nil {
		warnings = []string{}
	}
	return ArchivedListData{Tasks: tasks, Total: total, Warnings: warnings}, nil
}

type editCheckParams struct {
	SourceIndex *int   `json:"source_index"`
	Text        string `json:"text"`
}

type editParams struct {
	MainID         *string           `json:"main_id"`
	ID             string            `json:"id"`
	ExpectedSHA256 string            `json:"expected_sha256"`
	Title          string            `json:"title"`
	Goal           string            `json:"goal"`
	Next           string            `json:"next"`
	Checklist      []editCheckParams `json:"checklist"`
}

func (s *Server) opEdit(raw json.RawMessage) (any, error) {
	var p editParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := requireSHA(p.ExpectedSHA256); err != nil {
		return nil, err
	}
	in := model.EditInput{MainID: p.MainID, Title: p.Title, Goal: p.Goal, Next: p.Next}
	for _, c := range p.Checklist {
		in.Checklist = append(in.Checklist, model.CheckEditItem{SourceIndex: c.SourceIndex, Text: c.Text})
	}
	e, err := s.b.EditEntry(p.ID, p.ExpectedSHA256, in)
	if err != nil {
		return nil, err
	}
	return toTaskJSON(e), nil
}
