// Package native 封装少量系统能力：打开文件、访达定位、写剪贴板、刷新 SwiftBar 插件。
// 一律 exec 传参、不经 shell，中文和空格路径不会被拆开或转义出错。
package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// Open 用系统默认应用打开文件或目录。
func Open(path string) error {
	if runtime.GOOS == "darwin" {
		return run("open", path)
	}
	return run("xdg-open", path)
}

// Reveal 在文件管理器里定位文件；macOS 是访达，Linux 退化为打开所在目录。
func Reveal(path string) error {
	if runtime.GOOS == "darwin" {
		return run("open", "-R", path)
	}
	return run("xdg-open", filepath.Dir(path))
}

// Copy 把文本写入系统剪贴板。
func Copy(text string) error {
	if runtime.GOOS == "darwin" {
		return pipe("pbcopy", text)
	}
	for _, candidate := range [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}} {
		if _, err := exec.LookPath(candidate[0]); err == nil {
			return pipe(candidate[0], text, candidate[1:]...)
		}
	}
	return errors.New("未找到剪贴板工具（需要 wl-copy、xclip 或 xsel）")
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("执行 %s: %w", name, err)
	}
	return nil
}

// RefreshSwiftBar 在 SwiftBar 正在运行时让它刷新一个插件；其余情况一律不动：
// 磁盘上装着 SwiftBar 不代表用户想用它，退出后绝不强行冷启动，也绝不因为刷新卡住业务。
// 任何错误都静默忽略——写盘已经成功，刷新只是锦上添花。
func RefreshSwiftBar(plugin string) {
	if runtime.GOOS != "darwin" || plugin == "" {
		return
	}
	if !swiftBarRunning() {
		return
	}
	launchRefresh("swiftbar://refreshplugin?name=" + url.QueryEscape(plugin))
}

// swiftBarRunning 判定 SwiftBar 是否正在运行。探测限时 300 毫秒，超时按未运行处理。
var swiftBarRunning = func() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	return exec.CommandContext(ctx, "pgrep", "-x", "SwiftBar").Run() == nil
}

// launchRefresh 经 open -g 触发刷新。stdio 显式置空（/dev/null），绝不继承进程的 stderr：
// 否则会打花 mcp 的 JSON-RPC 流或 ui 的整屏画面。子进程交给后台 goroutine 回收，不留僵尸。
var launchRefresh = func(u string) {
	cmd := exec.Command("open", "-g", u)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// pipe 把 text 经标准输入交给命令。
func pipe(name, text string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("执行 %s: %w", name, err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("执行 %s: %w", name, err)
	}
	if _, err := io.WriteString(in, text); err != nil {
		return fmt.Errorf("写入 %s: %w", name, err)
	}
	if err := in.Close(); err != nil {
		return fmt.Errorf("执行 %s: %w", name, err)
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("执行 %s: %w", name, err)
	}
	return nil
}
