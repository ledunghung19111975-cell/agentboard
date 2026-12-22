// Package mcp 在 stdio 上提供 MCP 服务：自写的 JSON-RPC 2.0 加三个工具，不依赖 SDK。
// stdout 只允许出现协议消息，诊断信息只写 stderr。
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"
)

// maxMessageBytes 是单行消息上限；工具入参可能带较长的说明文本。
const maxMessageBytes = 16 << 20

// JSON-RPC 2.0 预留错误码。
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeNotInitialized = -32000
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// conn 是一条 JSON-RPC 连接：按行收发消息，并支持向对端发请求后等待响应。
type conn struct {
	mu      sync.Mutex
	out     io.Writer
	nextID  int64
	pending map[int64]chan rpcMessage
}

func newConn(out io.Writer) *conn {
	return &conn{out: out, pending: map[int64]chan rpcMessage{}}
}

// write 串行写出一条消息。json.Encoder 一次 Write 写完整行，行与行不会交错。
func (c *conn) write(msg rpcMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	msg.JSONRPC = "2.0"
	return json.NewEncoder(c.out).Encode(msg)
}

// call 向客户端发请求并等待响应，只用于 roots/list 这类客户端必须应答的方法。
func (c *conn) call(ctx context.Context, method string, timeout time.Duration) (json.RawMessage, error) {
	ch := make(chan rpcMessage, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	err := json.NewEncoder(c.out).Encode(rpcMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(strconv.FormatInt(id, 10)),
		Method:  method,
		Params:  json.RawMessage("{}"),
	})
	c.mu.Unlock()
	if err != nil {
		c.take(id)
		return nil, fmt.Errorf("%s: 发送失败: %w", method, err)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, fmt.Errorf("%s: 客户端返回错误: %s", method, resp.Error.Message)
		}
		return resp.Result, nil
	case <-timer.C:
		c.take(id)
		return nil, fmt.Errorf("%s: 等待客户端响应超时", method)
	case <-ctx.Done():
		c.take(id)
		return nil, fmt.Errorf("%s: 已取消", method)
	}
}

// take 取走并删除一个等待者；等待者不存在时返回 nil。
func (c *conn) take(id int64) chan rpcMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := c.pending[id]
	delete(c.pending, id)
	return ch
}

// readLoop 逐行读取客户端消息。响应交还给等待者，请求与通知排进队列另行串行处理：
// 两者不能在同一 goroutine，否则处理工具调用期间等待 roots/list 的响应会把自己卡死。
func (c *conn) readLoop(in io.Reader, reqs chan<- rpcMessage) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), maxMessageBytes)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if line[0] == '[' {
			_ = c.write(rpcMessage{ID: json.RawMessage("null"), Error: &rpcError{
				Code: codeInvalidRequest, Message: "Invalid Request: batch requests are not supported"}})
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			_ = c.write(rpcMessage{ID: json.RawMessage("null"), Error: &rpcError{
				Code: codeParseError, Message: "Parse error: " + err.Error()}})
			continue
		}
		if msg.Method == "" {
			if n, err := strconv.ParseInt(string(msg.ID), 10, 64); err == nil {
				if ch := c.take(n); ch != nil {
					ch <- msg
				}
			}
			continue
		}
		reqs <- msg
	}
	return sc.Err()
}
