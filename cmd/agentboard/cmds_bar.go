package main

import (
	"fmt"

	"agentboard/internal/bar"
)

const barUsage = `用法：agentboard bar [--zone <分区名>]

输出 SwiftBar 菜单栏插件的文本：第一行是顶栏计数，其后是待验收、进行中、待开始三组任务。
通常由插件脚本（agentboard.1h.sh）定时调用；失败时退出码非 0，由插件脚本兜底显示异常。
`

func cmdBar(c *cli, g globalOpts, args []string) error {
	fs := c.flagSet("bar")
	zone := fs.String("zone", "", "只显示某个分区的任务")
	pos, err := c.parseArgs(fs, args)
	if err != nil || len(pos) > 0 {
		return &usageError{barUsage}
	}
	b, err := c.openBoard(g)
	if err != nil {
		return err
	}
	// 写错的分区名直接报错退出，不静默显示成空的「看板 0」。
	if *zone != "" {
		if _, err := b.Zone(*zone); err != nil {
			return err
		}
	}
	out, err := bar.Render(b, *zone)
	if err != nil {
		return err
	}
	fmt.Fprint(c.out, out)
	return nil
}
