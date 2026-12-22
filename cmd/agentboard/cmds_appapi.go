//go:build appapi

package main

import (
	"io"
	"os"

	"agentboard/internal/appapi"
	"agentboard/internal/board"
	"agentboard/internal/config"
	"agentboard/internal/model"
)

// app-api 只在带 appapi 标签构建的 App Helper 里注册；公共 CLI/MCP 二进制不编入，也不出现在公共 usage 中。
func init() {
	commands["app-api"] = cmdAppAPI
}

// cmdAppAPI 读取 stdin 的 JSON 请求并把 JSON 响应写到 stdout。
// 所有错误（包括配置读取、数据目录打开失败）都编码成 JSON 返回 nil，避免 main 往 stderr 写纯文本。
func cmdAppAPI(c *cli, g globalOpts, args []string) error {
	write := func(data []byte) error {
		_, err := c.out.Write(data)
		return err
	}
	if len(args) > 0 {
		_ = write(appapi.ErrorJSON(model.CodeInvalidArgument, "app-api 不接受命令行参数", ""))
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(c.in, int64(appapi.MaxRequestSize)+1))
	if err != nil {
		_ = write(appapi.ErrorJSON("INTERNAL", "读取请求失败："+err.Error(), ""))
		return nil
	}
	path := g.config
	if path == "" {
		if path, err = config.DefaultPath(); err != nil {
			_ = write(appapi.ErrorJSON("INTERNAL", "无法确定配置文件路径："+err.Error(), ""))
			return nil
		}
	} else if abs, err := model.AbsPath(path); err == nil {
		path = abs
	}
	cfg, err := config.Load(path)
	if err != nil {
		_ = write(appapi.ErrorJSONFor(err))
		return nil
	}
	if g.dataDir != "" {
		dir, err := resolveDataDir(g.dataDir)
		if err != nil {
			_ = write(appapi.ErrorJSON(model.CodeInvalidArgument, "数据目录无效："+err.Error(), ""))
			return nil
		}
		cfg.DataDir = dir
	}
	b, err := board.Open(cfg)
	if err != nil {
		_ = write(appapi.ErrorJSONFor(err))
		return nil
	}
	_, statErr := os.Stat(path)
	_ = write(appapi.New(b, cfg, path, statErr == nil).Handle(raw))
	return nil
}
