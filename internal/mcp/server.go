package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"time"

	"agentboard/internal/board"
	"agentboard/internal/model"
	"agentboard/internal/version"
)

// protocolVersion 是客户端没有给出可识别版本号时回给它的协议版本。
const protocolVersion = "2025-06-18"

// rootsTimeout 是等待客户端应答 roots/list 的时间；客户端不应答时退回只信入参 cwd。
const rootsTimeout = 2 * time.Second

// instructionsFor 返回随 initialize 交给模型的调用指引，Agent 遵守它是回写闭环成立的前提。
// 两种模式对 cwd 的要求不同，按实际启动模式说明。
func (s *server) instructionsFor() string {
	var cwd string
	if s.autoZone {
		cwd = "每次调用都必须传 cwd（工作目录的绝对路径），由它确定本次能读写的分区；cwd 落不进分区时会被拒绝。\n"
	} else {
		cwd = "本服务锁定在分区 " + s.fixed.Name + "：task_list 可以不传 cwd，task_upsert 与 task_submit_review 必须传，" +
			"且只能操作该分区内的项目目录。\n"
	}
	return "AgentBoard 是人工验收闸门：Agent 只能上报进度和提交待验收，不能结项。\n" +
		"流程：task_list 确认 task_id → task_upsert 登记开工并回写进度 → 完成后 task_submit_review " +
		"提交 summary、artifacts、verification → 等待人工验收，被打回就按打回原因继续。\n" +
		cwd +
		"任务进入「待验收」后不要再修改它。"
}

var versionRe = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// Options 是启动 MCP 服务的参数。
type Options struct {
	// AutoZone 对应 --auto-zone：每次调用按 cwd 锁定分区。与 ZoneName 二选一。
	AutoZone bool
	// ZoneName 对应 --zone：进程级锁定一个分区。
	ZoneName string
	Board    *board.Board
	// ErrW 是诊断输出，应传 stderr；stdout 只能放协议消息。
	ErrW io.Writer
}

// Run 在 in/out 上运行 MCP 服务直到 in 读到 EOF。
func Run(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	switch {
	case opts.AutoZone && opts.ZoneName != "":
		return fmt.Errorf("mcp 启动参数错误：--zone 与 --auto-zone 只能指定一个")
	case !opts.AutoZone && opts.ZoneName == "":
		return fmt.Errorf("mcp 启动参数错误：必须指定 --zone <分区名> 或 --auto-zone")
	}
	s := &server{
		conn:     newConn(out),
		b:        opts.Board,
		autoZone: opts.AutoZone,
		ctx:      ctx,
		errW:     opts.ErrW,
	}
	if opts.ZoneName != "" {
		zone, err := opts.Board.Zone(opts.ZoneName)
		if err != nil {
			return err
		}
		s.fixed = zone
	}
	reqs := make(chan rpcMessage, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for req := range reqs {
			s.handle(req)
		}
	}()
	readErr := s.conn.readLoop(in, reqs)
	close(reqs)
	<-done
	return readErr
}

type server struct {
	conn *conn
	b    *board.Board
	// autoZone 为 true 时每次调用按 cwd 定区，否则用 fixed。
	autoZone bool
	fixed    *model.Zone
	// ready 在收到 initialize 后置位。
	ready bool
	// hasRoots 在客户端声明 roots 能力后置位，此后才会向它发 roots/list。
	hasRoots bool
	ctx      context.Context
	errW     io.Writer
}

func (s *server) logf(format string, args ...any) {
	if s.errW != nil {
		fmt.Fprintf(s.errW, "agentboard mcp: "+format+"\n", args...)
	}
}

// handle 串行处理一条请求或通知。
func (s *server) handle(msg rpcMessage) {
	if len(msg.ID) == 0 {
		s.notify(msg)
		return
	}
	var result any
	var rpcErr *rpcError
	if !s.ready && msg.Method != "initialize" && msg.Method != "ping" {
		rpcErr = &rpcError{Code: codeNotInitialized, Message: "Server not initialized"}
	} else {
		switch msg.Method {
		case "initialize":
			result, rpcErr = s.initialize(msg.Params)
		case "ping":
			result = map[string]any{}
		case "tools/list":
			result = map[string]any{"tools": toolDefinitions(s.autoZone)}
		case "tools/call":
			result, rpcErr = s.toolsCall(msg.Params)
		default:
			rpcErr = &rpcError{Code: codeMethodNotFound, Message: "Method not found: " + msg.Method}
		}
	}
	if rpcErr != nil {
		_ = s.conn.write(rpcMessage{ID: msg.ID, Error: rpcErr})
		return
	}
	_ = s.conn.write(rpcMessage{ID: msg.ID, Result: mustJSON(result)})
}

func (s *server) notify(msg rpcMessage) {
	switch msg.Method {
	case "notifications/initialized", "notifications/roots/list_changed", "notifications/cancelled":
	default:
		s.logf("忽略通知 %s", msg.Method)
	}
}

func (s *server) initialize(raw json.RawMessage) (any, *rpcError) {
	var p struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: " + err.Error()}
		}
	}
	_, s.hasRoots = p.Capabilities["roots"]
	// 各版本的 tools 接口一致，客户端给的版本号原样回给它，避免它因版本不匹配降级。
	proto := p.ProtocolVersion
	if !versionRe.MatchString(proto) {
		proto = protocolVersion
	}
	s.ready = true
	return map[string]any{
		"protocolVersion": proto,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": "agentboard", "version": version.Version},
		"instructions":    s.instructionsFor(),
	}, nil
}

func mustJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return data
}

// scope 为一次工具调用锁定分区。required 为 true 时 cwd 必填。
func (s *server) scope(cwd string, required bool) (*board.Scope, error) {
	if s.autoZone {
		return s.autoScope(cwd)
	}
	if cwd == "" {
		if required {
			return nil, model.E(model.CodeMissingCWD, "缺少 cwd（工作目录的绝对路径）")
		}
		return s.b.Scope(s.fixed, ""), nil
	}
	abs, resolved, err := resolveCWD(cwd)
	if err != nil {
		return nil, err
	}
	zone, err := s.lockZone(abs, resolved, s.fixed)
	if err != nil {
		return nil, err
	}
	return s.b.Scope(zone, resolved), nil
}

// autoScope 在 --auto-zone 模式下按 cwd 定区，cwd 每次必填：定区的依据只能是 Agent 报上来的工作目录，
// 不拿客户端声明的工作区根代替。客户端声明了 roots 能力时，cwd 还必须落在它声明的根之内。
// 每次调用最多向客户端查一次；客户端不应答时只按 cwd 定区，分区的 fail-closed 规则不变。
func (s *server) autoScope(cwd string) (*board.Scope, error) {
	if cwd == "" {
		return nil, model.E(model.CodeMissingCWD,
			"缺少 cwd：--auto-zone 模式下每次调用都要提供工作目录的绝对路径")
	}
	abs, resolved, err := resolveCWD(cwd)
	if err != nil {
		return nil, err
	}
	var roots []string
	if s.hasRoots {
		roots, _ = s.clientRoots()
	}
	// 客户端声明的根是最外层边界，先于分区判定。
	if len(roots) > 0 && !model.WithinAny(roots, resolved) {
		return nil, model.E(model.CodeZoneDenied, "cwd %s 不在客户端声明的工作区根之内", cwd)
	}
	zone, err := s.lockZone(abs, resolved, nil)
	if err != nil {
		return nil, err
	}
	return s.b.Scope(zone, resolved), nil
}

// resolveCWD 返回 cwd 的字面绝对路径与解析后的真实路径；路径必须已经存在且是文件夹。
// 它既是分区判定的依据，也是新建任务的 project_dir：指向文件的话任务建得出来，产物却永远登记不上。
func resolveCWD(cwd string) (abs, resolved string, err error) {
	if abs, err = model.AbsPath(cwd); err != nil {
		return "", "", model.E(model.CodeZoneDenied, "cwd 无法解析：%v", err)
	}
	if resolved, err = model.ResolvePath(abs); err != nil {
		return "", "", model.E(model.CodeZoneDenied, "cwd 无法解析：%v", err)
	}
	if fi, statErr := os.Stat(resolved); statErr != nil || !fi.IsDir() {
		return "", "", model.E(model.CodeZoneDenied, "cwd 不是文件夹：%s", cwd)
	}
	return abs, resolved, nil
}

// lockZone 判定已解析的 cwd 归属哪个分区。真实路径必须唯一命中一个分区；
// expected 非空时命中的还必须是它。字面位置若落在另一个分区，说明路径上有跨区符号链接，直接拒绝。
func (s *server) lockZone(abs, resolved string, expected *model.Zone) (*model.Zone, error) {
	zones := s.b.Zones()
	zone, err := zones.Resolve(resolved)
	if err != nil {
		if e, ok := model.AsError(err); expected != nil && ok && e.Code == model.CodeZoneNotFound {
			return nil, model.E(model.CodeZoneDenied, "cwd %s 不在分区「%s」的允许范围内", abs, expected.Name)
		}
		return nil, err
	}
	if lexical := model.LexicalPath(abs); lexical != resolved {
		if lexicalZone, err := zones.MatchLexical(lexical); err != nil {
			return nil, err
		} else if lexicalZone != nil && lexicalZone.Name != zone.Name {
			return nil, model.E(model.CodeZoneDenied,
				"cwd %s 经符号链接跨区：字面位置在分区「%s」，真实位置在「%s」", abs, lexicalZone.Name, zone.Name)
		}
	}
	if expected != nil && zone.Name != expected.Name {
		return nil, model.E(model.CodeZoneDenied,
			"cwd %s 不在分区「%s」内，实际属于「%s」", abs, expected.Name, zone.Name)
	}
	return zone, nil
}

// clientRoots 向客户端查询工作区根，返回解析后的真实路径；查不到或不应答时返回错误。
func (s *server) clientRoots() ([]string, error) {
	raw, err := s.conn.call(s.ctx, "roots/list", rootsTimeout)
	if err != nil {
		return nil, err
	}
	var res struct {
		Roots []struct {
			URI string `json:"uri"`
		} `json:"roots"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range res.Roots {
		u, err := url.Parse(r.URI)
		if err != nil || u.Scheme != "file" {
			continue
		}
		if p, err := model.ResolvePath(u.Path); err == nil {
			out = append(out, p)
		}
	}
	return out, nil
}
