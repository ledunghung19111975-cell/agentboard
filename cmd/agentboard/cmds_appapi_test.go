//go:build appapi

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// -tags appapi 构建必须注册 app-api，并对所有输入输出合法 JSON（包括失败路径）。
func TestAppAPICommand(t *testing.T) {
	e := setupCLI(t)
	if _, ok := commands["app-api"]; !ok {
		t.Fatal("appapi 构建应注册 app-api")
	}
	if strings.Contains(usage, "app-api") {
		t.Error("公共 usage 不应提及 app-api")
	}

	res := e.run(`{"op":"snapshot"}`, false, false, "app-api")
	if res.code != 0 || res.err != "" {
		t.Fatalf("app-api 应退出 0 且不写 stderr：exit=%d err=%q", res.code, res.err)
	}
	var snap struct {
		OK   bool `json:"ok"`
		Data struct {
			ConfigExists bool  `json:"config_exists"`
			Zones        []any `json:"zones"`
			Tasks        []any `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(res.out), &snap); err != nil || !snap.OK || !snap.Data.ConfigExists || len(snap.Data.Zones) != 1 {
		t.Fatalf("snapshot 响应不符：%s (%v)", res.out, err)
	}

	// 非法请求返回 JSON 失败响应，退出码仍为 0，不污染 stderr。
	res = e.run(`{`, false, false, "app-api")
	if res.code != 0 || res.err != "" || !strings.Contains(res.out, `"ok":false`) || !strings.Contains(res.out, `"code":"INVALID_ARGUMENTS"`) {
		t.Fatalf("非法 JSON 应返回 JSON 错误：exit=%d out=%q err=%q", res.code, res.out, res.err)
	}
	// 配置不存在时回退默认配置（不是错误）；配置写坏时必须返回 JSON 错误而不是纯文本 stderr。
	bad := filepath.Join(e.root, "bad.toml")
	if err := os.WriteFile(bad, []byte("unknown_key = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res = e.run(`{"op":"snapshot"}`, false, false, "--config", bad, "app-api")
	if res.code != 0 || res.err != "" || !strings.Contains(res.out, `"ok":false`) {
		t.Fatalf("配置错误应输出 JSON：exit=%d out=%q err=%q", res.code, res.out, res.err)
	}
	// 超 1 MiB 请求在 CLI 入口也必须返回 JSON 错误（用临时文件作 stdin，避免管道缓冲区 64 KiB 死锁）。
	bigFile := filepath.Join(e.root, "oversize.json")
	oversize := `{"op":"snapshot"}` + strings.Repeat(" ", 1<<20)
	if err := os.WriteFile(bigFile, []byte(oversize), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(bigFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var bigOut, bigErr bytes.Buffer
	bigCode := run([]string{"--config", e.cfgPath, "app-api"}, &cli{out: &bigOut, errW: &bigErr, in: f, isTTY: func() bool { return false }})
	if bigCode != 0 || bigErr.Len() != 0 || !strings.Contains(bigOut.String(), `"code":"INVALID_ARGUMENTS"`) {
		t.Fatalf("超限请求应输出 INVALID_ARGUMENTS JSON：exit=%d out=%q err=%q", bigCode, bigOut.String(), bigErr.String())
	}
	// --data-dir 指向普通文件时，board.Open 失败也应输出 JSON 错误。
	fileAsDir := filepath.Join(e.root, "not-a-dir")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	res = e.run(`{"op":"snapshot"}`, false, false, "--data-dir", fileAsDir, "app-api")
	if res.code != 0 || res.err != "" || !strings.Contains(res.out, `"ok":false`) {
		t.Fatalf("数据目录失败应输出 JSON：exit=%d out=%q err=%q", res.code, res.out, res.err)
	}
}
