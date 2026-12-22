package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"agentboard/internal/mcp"
	"agentboard/internal/tui"
)

const mcpUsage = `用法：agentboard mcp --zone <分区名>
      agentboard mcp --auto-zone [--verbose]

--zone      按工作区绑定固定分区，适合支持项目级 MCP 配置的客户端
--auto-zone 全局单一配置使用：每次工具调用按 cwd 锁定分区，cwd 缺失或歧义一律拒绝

两种模式必须且只能选一个。
`

func cmdMCP(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("mcp")
	zone := fs.String("zone", "", "固定分区名")
	auto := fs.Bool("auto-zone", false, "按每次调用的 cwd 定区")
	verbose := fs.Bool("verbose", false, "把请求日志写到 stderr")
	pos, err := c.parseArgs(fs, args)
	if err != nil || len(pos) > 0 {
		return &usageError{mcpUsage}
	}
	if *auto == (*zone != "") {
		return &usageError{mcpUsage}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	// stdout 只能放协议消息，诊断信息一律走 stderr。
	var errW io.Writer
	if *verbose {
		errW = c.errW
	}
	return mcp.Run(context.Background(), c.in, os.Stdout, mcp.Options{
		AutoZone: *auto,
		ZoneName: *zone,
		Board:    b,
		ErrW:     errW,
	})
}

func cmdUI(c *cli, g globalOpts, args []string) error {
	if len(args) > 0 {
		return &usageError{"用法：agentboard ui\n"}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	zones := b.Zones()
	names := make([]string, 0, len(zones)) // 首项「全部」由 tui.New 补上
	for _, z := range zones {
		names = append(names, z.Name)
	}
	if err := tui.Run(b, names); err != nil {
		return fmt.Errorf("启动看板界面: %w", err)
	}
	return nil
}
