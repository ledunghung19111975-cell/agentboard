package main

import (
	"context"
	"fmt"
	"time"

	"agentboard/internal/hook"
)

const hookUsage = `用法：agentboard hook --provider <claude|codex|agy|zcode> --managed-by agentboard [--event <SessionStart|UserPromptSubmit|PreInvocation>]

Hook 感知入口，由各客户端的 Hook 配置自动调用（见 agentboard enable），一般无需手动执行。
读 stdin 的会话与工作目录，按分区判定后注入任务摘要或投递验收/打回通知。
分区外、禁区或任何异常都静默退出码 0，绝不阻塞输入。
`

// hookTimeout 是进程内硬超时；宿主配置里另有 timeout: 5 秒兜底。
const hookTimeout = 500 * time.Millisecond

func cmdHook(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("hook")
	provider := fs.String("provider", "", "claude | codex | agy | zcode")
	managedBy := fs.String("managed-by", "", "受管标记，必须是 agentboard")
	event := fs.String("event", "", "显式事件名（Antigravity 用）")
	validProvider := map[string]bool{"claude": true, "codex": true, "agy": true, "zcode": true}
	if pos, err := c.parseArgs(fs, args); err != nil || len(pos) > 0 ||
		!validProvider[*provider] || *managedBy != "agentboard" {
		return &usageError{hookUsage}
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	out := hook.Run(ctx, hook.Input{
		Provider:   *provider,
		Event:      *event,
		Stdin:      c.in,
		ConfigPath: g.config,
		DataDir:    g.dataDir,
	})
	if out != "" {
		// 按平台协议输出一行 JSON + 完整换行；零输出时一个字节也不写。
		fmt.Fprintln(c.out, out)
	}
	return nil
}
