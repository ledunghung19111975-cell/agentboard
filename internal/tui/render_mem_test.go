package tui

import (
	"bytes"
	"io"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// 帮助按终端宽度选排法：放得下就一行两条，放不下一行一条，再窄就按键与说明上下排。
func TestHelpLayouts(t *testing.T) {
	sameLine := func(view string, a, b string) bool {
		for _, line := range strings.Split(view, "\n") {
			if strings.Contains(line, a) && strings.Contains(line, b) {
				return true
			}
		}
		return false
	}
	m := loaded(t, sampleOps(), 120, 40)
	m, _ = press(t, m, "?")
	view := m.View()
	if !sameLine(view, "查看任务详情", "重新读取") || !sameLine(view, "帮助", "退出") {
		t.Errorf("120 列应一行放两条：\n%s", view)
	}
	for _, want := range []string{"AgentBoard 帮助", " 看板", " 详情", "需再按 y 确认", "Esc 或 q 返回"} {
		if !strings.Contains(view, want) {
			t.Errorf("帮助缺少 %q：\n%s", want, view)
		}
	}

	m.width = 70
	if view := m.View(); !sameLine(view, "查看任务详情", "重新读取") || !sameLine(view, "帮助", "退出") {
		t.Errorf("70 列仍放得下成对条目：\n%s", view)
	}
	m.width = 60
	view = m.View()
	if sameLine(view, "查看任务详情", "重新读取") || !strings.Contains(view, "需再按 y 确认") {
		t.Errorf("60 列应一条一行且不截断说明：\n%s", view)
	}
	m.width = 40
	var trimmed []string
	for _, line := range strings.Split(m.View(), "\n") {
		if lipgloss.Width(line) > 40 {
			t.Errorf("40 列下仍有超宽的行：%q", line)
			break
		}
		trimmed = append(trimmed, strings.TrimRight(line, " "))
	}
	view = strings.Join(trimmed, "\n")
	if !strings.Contains(view, "\n   Enter\n     查看任务详情\n") || !strings.Contains(view, "\n   a\n     验收通过") {
		t.Errorf("40 列应按键与说明上下排：\n%s", view)
	}

	// 帮助高过屏幕时按屏显示，j/k 滚动，不丢开头。
	m = loaded(t, sampleOps(), 120, 12)
	m, _ = press(t, m, "?")
	view = m.View()
	if !strings.HasPrefix(view, " AgentBoard 帮助\n") || !strings.Contains(view, "j/k 滚动 · Esc 或 q 返回") ||
		strings.Count(view, "\n") != 11 {
		t.Errorf("矮终端应只显示放得下的一屏并提示可滚动：\n%s", view)
	}
	m, _ = press(t, m, "j")
	if view := m.View(); strings.Contains(view, "AgentBoard 帮助") || !strings.Contains(view, " 看板") {
		t.Errorf("按 j 应向下滚一行：\n%s", view)
	}
	m, _ = press(t, m, "k")
	if !strings.Contains(m.View(), " AgentBoard 帮助") {
		t.Errorf("按 k 应滚回开头：\n%s", m.View())
	}
	m, _ = press(t, m, strings.Repeat("j", 40))
	view = m.View()
	if !strings.HasPrefix(view, "   c ") || !strings.Contains(view, "打开所选产物") || strings.Contains(view, "AgentBoard 帮助") {
		t.Errorf("滚到底应停在最后一屏：\n%s", view)
	}
	m, _ = press(t, m, "q")
	if m.mode != modeBoard {
		t.Errorf("q 应关闭帮助：%v", m.mode)
	}
}

// 界面连续重绘不能把堆撑大：方案要求常驻内存不超过 25 MB，而 Go 按存活堆的两倍定堆目标。
// 曾经踩过的坑是 lipgloss 的 Width() 折行会从对象池取自带 4 MB 缓冲的解析器，存活堆按 4 MB 一步上涨。
// 这里跑完整的 bubbletea 程序处理两千多次按键，每轮都重绘看板、详情与帮助，采样堆的峰值。
func TestRenderKeepsHeapSmall(t *testing.T) {
	if testing.Short() {
		t.Skip("Short 模式跳过")
	}
	sys := fakeNative(t)
	// 每轮：→ ↓ 进详情 回看板 → 开帮助 回看板 重新读取，轮末停在看板。
	// 相邻的可打印字符会被并成一组（见 onKey），所以字母之间都用方向键隔开；
	// 转义序列是天然的消息边界，末尾的 q 因此是单独一次按键。
	const round = "\x1b[C\x1b[B\rq\x1b[C?\rR"
	const rounds = 400
	var input bytes.Buffer
	for i := 0; i < rounds; i++ {
		input.WriteString(round)
	}
	input.WriteString("\x1b[Dq")

	var peak atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var ms runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			runtime.ReadMemStats(&ms)
			for cur := peak.Load(); ms.HeapInuse > cur && !peak.CompareAndSwap(cur, ms.HeapInuse); cur = peak.Load() {
			}
		}
	}()
	// 没有终端时不会收到尺寸消息，先给定尺寸才会真正渲染。
	m := New(sampleOps(), []string{"personal", "work"})
	m.width, m.height = 120, 40
	p := tea.NewProgram(m, tea.WithInput(&input), tea.WithOutput(io.Discard))
	var rescued atomic.Bool
	watchdog := time.AfterFunc(20*time.Second, func() {
		rescued.Store(true)
		p.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
	})
	defer watchdog.Stop()
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	close(stop)
	<-done
	if rescued.Load() {
		t.Fatal("处理完输入后程序没有自行退出，最后的 q 没有生效")
	}
	if n := len(sys.copied) + len(sys.opened) + len(sys.revealed); n != 0 {
		t.Fatalf("这组按键不该触发复制或打开，实际 %d 次：copied=%q opened=%q revealed=%q", n, sys.copied, sys.opened, sys.revealed)
	}
	// 正常峰值在 5 MB 上下；出问题时是 12 MB 以上。
	const keys = rounds * 8
	if got := peak.Load(); got > 12<<20 {
		t.Errorf("处理 %d 次按键期间堆峰值达 %.1f MB，界面在累积内存", keys, float64(got)/(1<<20))
	}
	t.Logf("处理 %d 次按键期间堆峰值 %.1f MB", keys, float64(peak.Load())/(1<<20))
}
