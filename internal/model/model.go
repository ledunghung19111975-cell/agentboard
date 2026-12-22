// Package model 定义任务、分区与状态机的业务规则。
// 这里只做判断与内存中的任务变更，不加锁、不读写任务文件；文件与进程交互分别在 store 和入口层。
package model

// Status 是任务状态，取值与任务文件 frontmatter 的 status 字段一致。
type Status string

const (
	StatusTodo   Status = "待开始"
	StatusDoing  Status = "进行中"
	StatusReview Status = "待验收"
	StatusPaused Status = "已暂停"
	StatusDone   Status = "已完成"
)

// Active 报告状态是否仍留在 tasks/ 目录；已暂停与已完成都在 archive/ 下。
func (s Status) Active() bool {
	return s == StatusTodo || s == StatusDoing || s == StatusReview
}

func (s Status) valid() bool {
	return s.Active() || s == StatusPaused || s == StatusDone
}

// Owner 是责任方，只表达下一步由谁执行。
type Owner string

const (
	OwnerUser   Owner = "用户"
	OwnerAgent  Owner = "Agent"
	OwnerExtern Owner = "外部"
)

// OwnerDefault 是人建卡的默认责任方。
const OwnerDefault Owner = OwnerUser

func (o Owner) valid() bool {
	return o == OwnerUser || o == OwnerAgent || o == OwnerExtern
}

// Actor 是动作发起方。验收闸门据此区分人类终端与 MCP，MCP 进程只能以 ActorMCP 身份进入。
type Actor string

const (
	ActorHuman Actor = "human"
	ActorMCP   Actor = "mcp"
)

// Action 是状态机动作。
type Action string

const (
	ActionDispatch Action = "dispatch" // 待开始 → 进行中
	ActionProgress Action = "progress" // 进行中 → 进行中
	ActionSubmit   Action = "submit"   // 进行中 → 待验收
	ActionAccept   Action = "accept"   // 待验收 → 已完成
	ActionReject   Action = "reject"   // 待验收 → 进行中
	ActionPause    Action = "pause"    // 活跃态 → 已暂停
	ActionResume   Action = "resume"   // 已暂停 → 进行中
	ActionVoid     Action = "void"     // 活跃态 → 已完成（作废）
)

// humanOnly 是只允许人类发起的动作。MCP 不暴露这些入口，现有调用方也都传对了发起方，
// 这道校验正常情况下走不到；留着是为了让「Agent 不能结项」由状态机自己保证，
// 不依赖每个入口都记得不把人类动作转交出去。
var humanOnly = map[Action]bool{
	ActionAccept: true,
	ActionReject: true,
	ActionPause:  true,
	ActionResume: true,
	ActionVoid:   true,
}

// Transition 返回在 from 状态下执行 act 的目标状态；不允许的组合返回带错误码的错误。
func Transition(from Status, act Action, actor Actor) (Status, error) {
	if humanOnly[act] && actor != ActorHuman {
		return "", E(CodeForbiddenForMCP, "动作 %s 仅限人类在终端执行", string(act)).
			WithHint("MCP 只能上报进度和提交待验收，不能结项、打回、暂停或作废")
	}
	var ok bool
	var to Status
	switch act {
	case ActionDispatch:
		ok, to = from == StatusTodo, StatusDoing
	case ActionProgress:
		ok, to = from == StatusDoing, StatusDoing
	case ActionSubmit:
		ok, to = from == StatusDoing, StatusReview
	case ActionAccept:
		ok, to = from == StatusReview, StatusDone
	case ActionReject:
		ok, to = from == StatusReview, StatusDoing
	case ActionPause:
		ok, to = from.Active(), StatusPaused
	case ActionResume:
		ok, to = from == StatusPaused, StatusDoing
	case ActionVoid:
		ok, to = from.Active(), StatusDone
	default:
		return "", E(CodeInvalidTransition, "未知动作 %q", string(act))
	}
	if !ok {
		return "", E(CodeInvalidTransition, "任务状态为「%s」，不允许动作 %s", string(from), string(act))
	}
	return to, nil
}
