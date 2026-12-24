//go:build !appapi

package main

import (
	"reflect"
	"strings"
	"testing"

	"agentboard/internal/board"
)

// 公共 CLI/MCP 二进制（默认构建）不得带 app-api 子命令，也不得在 usage 中提及它。
func TestAppAPINotInPublicBuild(t *testing.T) {
	if _, ok := reflect.TypeOf((*board.Board)(nil)).MethodByName("BatchAccept"); ok {
		t.Error("默认构建不应带批量验收方法，含反射元数据")
	}
	if _, ok := commands["app-api"]; ok {
		t.Fatal("默认构建不应注册 app-api 命令")
	}
	res := run([]string{"app-api"}, &cli{out: &nopWriter{}, errW: &nopWriter{}})
	if res != 2 {
		t.Errorf("默认构建 app-api 应按未知命令退 2，实际 %d", res)
	}
	if strings.Contains(usage, "app-api") {
		t.Error("公共 usage 不应提及 app-api")
	}
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }
