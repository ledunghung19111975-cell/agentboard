package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"agentboard/internal/board"
	"agentboard/internal/model"
)

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type contentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// toolResult 是 tools/call 的返回体；业务规则拒绝时 IsError 为 true，正文带稳定的 code。
type toolResult struct {
	Content []contentItem `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func strArrayProp(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func checkItemsProp(desc string) map[string]any {
	return map[string]any{
		"type": "array",
		"items": map[string]any{"anyOf": []any{
			map[string]any{"type": "integer", "minimum": 1},
			map[string]any{"type": "string", "minLength": 1},
		}},
		"description": desc,
	}
}

func schema(required []string, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

const deliverableRule = "按交付物建卡，不按对话轮次建卡。同一文档、流程图或功能的多轮补齐、微调均复用原卡，进行中用 task_upsert，待验收直接用原 task_id 调 task_submit_review 补交。线框、方案、实现、发布优先合并为一张卡的验收清单，或按主线阶段合并。"
const forceNewRule = "同目录已有活跃卡时，核对候选后仅为独立并行的新交付物传 force_new=true 和 force_new_reason，严禁用于待验收或进行中任务的返工或补充。"

// toolDefinitions 声明 MCP 工具。结项、打回、暂停与作废仅限人工操作。
// autoZone 决定 task_list 的 cwd 是否必填：固定分区下可以省略，传了仍会校验。
func toolDefinitions(autoZone bool) []toolDef {
	listRequired := []string{}
	if autoZone {
		listRequired = []string{"cwd"}
	}
	getRequired := []string{"task_id"}
	if autoZone {
		getRequired = []string{"cwd", "task_id"}
	}
	return []toolDef{
		{
			Name: "task_list",
			Description: "列出当前分区的活跃任务。开工前先调用它确认 task_id 和最新的 sha256" +
				"（更新时作为 expected_sha256 传入）。",
			InputSchema: schema(listRequired, map[string]any{
				"cwd":    strProp("工作目录的绝对路径"),
				"status": strProp("只看某个状态：待开始、进行中、待验收"),
				"owner":  strProp("只看某个责任方：用户、Agent、外部"),
			}),
		},
		{
			Name: "task_upsert",
			Description: "登记开工或上报进度，勾选清单、登记产物、写下一步。待开始或进行中任务请带原 task_id。" +
				"待验收任务拒绝上报进度（ALREADY_PENDING_REVIEW），返工后请直接对原 task_id 调用 task_submit_review。" +
				"task_id 留空表示新建，须传 cross_session=true 或 needs_review=true。cwd 优先传具体子项目目录，同目录已有活跃任务时默认返回候选。" +
				deliverableRule + forceNewRule,
			InputSchema: schema([]string{"cwd"}, map[string]any{
				"cwd":              strProp("项目目录的绝对路径（优先传具体子项目目录），每次调用必填"),
				"task_id":          strProp("要更新的任务编号（如 T-003），先调用 task_list 确认；留空表示新建"),
				"expected_sha256":  strProp("task_list 返回的 sha256。勾选清单或修改字段时建议传入，任务已被改过则拒绝写入"),
				"platform":         strProp("执行平台名，如 ZCode、Antigravity、Codex、OpenCode"),
				"title":            strProp("任务标题，新建时必填；更新已有任务时不使用，标题不能经 MCP 修改"),
				"next_step":        strProp("下一步要做什么"),
				"check_items":      checkItemsProp("更新已有任务时要勾选的验收清单项：序号（task_list 返回的 checklist.n）或条款原文，任何一项匹配失败整体拒绝；新建时不能传"),
				"add_artifacts":    strArrayProp("要登记的产物路径，相对项目目录或绝对路径；必须已存在且位于项目目录内"),
				"checklist":        strArrayProp("新建时的验收清单，2~5 条条款"),
				"cross_session":    boolProp("新建时：这项工作需要跨会话继续"),
				"needs_review":     boolProp("新建时：这项工作完成后需要人工验收"),
				"main_id":          strProp("task_list 返回的本区推进中主线编号。仅建卡或为尚未绑定的卡补充，空值保留原绑定，禁止改绑或解绑"),
				"force_new":        boolProp("默认 false，先核对同目录 candidates。" + forceNewRule + "标题引用同目录待验收编号时仍会跳过建卡。"),
				"force_new_reason": strProp("仅同目录已有活跃卡且 force_new=true 时必填。用 4–200 字说明为何不能复用原卡，写入新卡验收记录。"),
				"note":             strProp("进度备注，不超过 200 字，写入验收与打回记录"),
			}),
		},
		{
			Name: "task_submit_review",
			Description: "完成工作后提交人工验收，任务转为「待验收」并交还用户，不得自行结项。" +
				"待验收任务返工或补充后，直接对原 task_id 重复调用，禁止用 force_new 另建卡。每次补交会刷新摘要、合并去重产物并追加验证记录。",
			InputSchema: schema([]string{"cwd", "task_id", "summary", "verification"}, map[string]any{
				"cwd":          strProp("工作目录的绝对路径，每次调用必填"),
				"task_id":      strProp("任务编号，如 T-003"),
				"platform":     strProp("执行平台名，如 ZCode、Antigravity、Codex、OpenCode；省略时沿用登记开工时的平台"),
				"summary":      strProp("完成了什么"),
				"artifacts":    strArrayProp("待验收的产物路径，相对项目目录或绝对路径；必须已存在且位于项目目录内"),
				"verification": strProp("已跑的检查与未覆盖项"),
			}),
		},
		{
			Name: "task_get",
			Description: "只读查询单个任务的完整详情：可查当前分区的活跃、已暂停或已归档任务，" +
				"返回目标、验收清单、产物与完整验收/打回记录，能看出任务最终是验收通过还是已作废。" +
				"适合在提交待验收后回查状态，或确认历史任务的结论。无任何副作用；" +
				"已归档与已暂停任务的 sha256 为空，不可用于写回。其他分区或不存在的编号统一返回 TASK_NOT_FOUND。",
			InputSchema: schema(getRequired, map[string]any{
				"cwd":     strProp("工作目录的绝对路径；auto-zone 模式必填，固定分区模式可省略，传了仍会校验分区"),
				"task_id": strProp("任务编号，如 T-012"),
			}),
		},
	}
}

// 各工具的入参。类型不对时标准库会报出具体字段名，直接作为错误返回。
type listArgs struct {
	CWD    string `json:"cwd"`
	Status string `json:"status"`
	Owner  string `json:"owner"`
}

type upsertArgs struct {
	MainID         string   `json:"main_id"`
	CWD            string   `json:"cwd"`
	TaskID         string   `json:"task_id"`
	ExpectedSHA    string   `json:"expected_sha256"`
	Platform       string   `json:"platform"`
	Title          string   `json:"title"`
	NextStep       string   `json:"next_step"`
	CheckItems     []any    `json:"check_items"`
	AddArtifacts   []string `json:"add_artifacts"`
	Checklist      []string `json:"checklist"`
	CrossSession   bool     `json:"cross_session"`
	NeedsReview    bool     `json:"needs_review"`
	ForceNew       bool     `json:"force_new"`
	ForceNewReason string   `json:"force_new_reason"`
	Note           string   `json:"note"`
}

type submitArgs struct {
	CWD          string   `json:"cwd"`
	TaskID       string   `json:"task_id"`
	Platform     string   `json:"platform"`
	Summary      string   `json:"summary"`
	Artifacts    []string `json:"artifacts"`
	Verification string   `json:"verification"`
}

type getArgs struct {
	CWD    string `json:"cwd"`
	TaskID string `json:"task_id"`
}

func (s *server) toolsCall(raw json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Name == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: tools/call 需要 name"}
	}
	s.logf("tools/call %s", p.Name)
	var payload any
	var err error
	switch p.Name {
	case "task_list":
		payload, err = s.toolList(p.Arguments)
	case "task_upsert":
		payload, err = s.toolUpsert(p.Arguments)
	case "task_submit_review":
		payload, err = s.toolSubmitReview(p.Arguments)
	case "task_get":
		payload, err = s.toolGet(p.Arguments)
	default:
		return nil, &rpcError{Code: codeInvalidParams, Message: "Unknown tool: " + p.Name}
	}
	if err != nil {
		return s.failure(err), nil
	}
	return toolResult{Content: []contentItem{{Type: "text", Text: indentJSON(payload)}}}, nil
}

// failure 把错误包成 isError 结果。业务错误带稳定的 code 与提示，其余归为 INTERNAL。
func (s *server) failure(err error) toolResult {
	payload := map[string]string{"code": "INTERNAL", "message": err.Error()}
	if e, ok := model.AsError(err); ok {
		payload = map[string]string{"code": e.Code, "message": e.Message}
		if e.Hint != "" {
			payload["hint"] = e.Hint
		}
		if e.Code == "INTERNAL" {
			s.logf("内部错误: %v", err)
		}
	}
	return toolResult{Content: []contentItem{{Type: "text", Text: indentJSON(payload)}}, IsError: true}
}

func decodeInto(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(v); err != nil {
		return model.E(model.CodeInvalidArgument, "arguments 类型不正确：%v", err)
	}
	return nil
}

func indentJSON(v any) string {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"code":"INTERNAL","message":%q}`, err.Error())
	}
	return string(data)
}

func (s *server) toolList(raw json.RawMessage) (any, error) {
	var a listArgs
	if err := decodeInto(raw, &a); err != nil {
		return nil, err
	}
	in := board.ListInput{}
	if a.Status != "" {
		switch model.Status(a.Status) {
		case model.StatusTodo, model.StatusDoing, model.StatusReview:
			in.Status = model.Status(a.Status)
		default:
			return nil, model.E(model.CodeInvalidArgument, "status 只能是「待开始」「进行中」「待验收」之一，现为「%s」", a.Status)
		}
	}
	if a.Owner != "" {
		switch model.Owner(a.Owner) {
		case model.OwnerUser, model.OwnerAgent, model.OwnerExtern:
			in.Owner = model.Owner(a.Owner)
		default:
			return nil, model.E(model.CodeInvalidArgument, "owner 只能是「用户」「Agent」「外部」之一，现为「%s」", a.Owner)
		}
	}
	scope, err := s.scope(a.CWD, false)
	if err != nil {
		return nil, err
	}
	views, mains, err := scope.ListWithMains(in)
	if err != nil {
		return nil, err
	}
	if views == nil {
		views = []board.TaskView{}
	}
	return map[string]any{"zone": scope.ZoneName(), "tasks": views, "main_lines": mains}, nil
}

func (s *server) toolUpsert(raw json.RawMessage) (any, error) {
	var a upsertArgs
	if err := decodeInto(raw, &a); err != nil {
		return nil, err
	}
	in := board.UpsertInput{MainID: a.MainID,
		TaskID:         a.TaskID,
		ExpectedSHA:    a.ExpectedSHA,
		Platform:       a.Platform,
		Title:          a.Title,
		NextStep:       a.NextStep,
		AddArtifacts:   a.AddArtifacts,
		Checklist:      a.Checklist,
		CrossSession:   a.CrossSession,
		NeedsReview:    a.NeedsReview,
		ForceNew:       a.ForceNew,
		ForceNewReason: a.ForceNewReason,
		Note:           a.Note,
	}
	for i, item := range a.CheckItems {
		switch v := item.(type) {
		case string:
			in.CheckItems = append(in.CheckItems, v)
		case float64:
			if v < 1 || v != float64(int64(v)) {
				return nil, model.E(model.CodeInvalidArgument, "check_items[%d] 必须是正整数序号或条款原文", i)
			}
			in.CheckItems = append(in.CheckItems, strconv.Itoa(int(v)))
		default:
			return nil, model.E(model.CodeInvalidArgument, "check_items[%d] 必须是正整数序号或条款原文", i)
		}
	}
	scope, err := s.scope(a.CWD, true)
	if err != nil {
		return nil, err
	}
	return scope.Upsert(in)
}

func (s *server) toolSubmitReview(raw json.RawMessage) (any, error) {
	var a submitArgs
	if err := decodeInto(raw, &a); err != nil {
		return nil, err
	}
	scope, err := s.scope(a.CWD, true)
	if err != nil {
		return nil, err
	}
	return scope.SubmitReview(board.SubmitInput{
		TaskID:       a.TaskID,
		Platform:     a.Platform,
		Summary:      a.Summary,
		Artifacts:    a.Artifacts,
		Verification: a.Verification,
	})
}

// toolGet 只读查询单个任务详情。cwd 的要求与 task_list 相同：auto-zone 必填，固定分区可省略。
func (s *server) toolGet(raw json.RawMessage) (any, error) {
	var a getArgs
	if err := decodeInto(raw, &a); err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.TaskID) == "" {
		return nil, model.E(model.CodeMissingField, "task_id 必填")
	}
	scope, err := s.scope(a.CWD, false)
	if err != nil {
		return nil, err
	}
	return scope.Get(a.TaskID)
}
