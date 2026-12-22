package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// 菜单栏（SwiftBar）的动作没有终端，accept / reject 的 --dialog 模式改用 macOS 原生弹窗确认：
// 人仍然要点一下按钮或填原因才算数，和终端里输入任务编号是同一道人工闸门，只是换了确认方式。
// 变量便于测试替换成桩，避免单元测试真的弹窗。
var (
	confirmAcceptDialog = askConfirmDialog
	promptRejectDialog  = askRejectDialog
	dialogGOOS          = runtime.GOOS
	runOSA              = runOSAScript
	// osascriptPath 写死绝对路径：不让调用方的 PATH 决定弹窗程序，否则伪造的 osascript 能绕过确认。
	osascriptPath = "/usr/bin/osascript"
	dialogTimeout = 5 * time.Minute
)

const dialogTitle = "AgentBoard"

// dialogCancel 是脚本捕获「按 Esc 或关闭窗口」（AppleScript 错误 -128）后返回的标记，
// 与弹窗本身执行失败区分开：取消是正常结果，执行失败要报错。
const dialogCancel = "cancel"

// appleScriptLiteral 把任意文本包成 AppleScript 字符串字面量：转义反斜杠与双引号，换行压成空格。
func appleScriptLiteral(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", " ", "\n", " ").Replace(s)
	return `"` + s + `"`
}

// runOSAScript 逐行以 -e 运行 osascript，只取标准输出；超时或出错都按执行失败返回。
func runOSAScript(lines ...string) (string, error) {
	args := make([]string, 0, len(lines)*2)
	for _, l := range lines {
		args = append(args, "-e", l)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dialogTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, osascriptPath, args...).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

// runDialog 运行弹窗脚本；用户取消由脚本返回 dialogCancel，不算错误。
func runDialog(lines ...string) (string, error) {
	if dialogGOOS != "darwin" {
		return "", errors.New("--dialog 仅支持 macOS")
	}
	out, err := runOSA(lines...)
	if err != nil {
		return "", fmt.Errorf("弹出系统确认框失败：%v", err)
	}
	return out, nil
}

// askConfirmDialog 弹出确认框：点「验收通过」返回 true；点「取消」、关闭或按 Esc 返回 false。
func askConfirmDialog(id, title string) (bool, error) {
	msg := "验收通过 " + id + "「" + title + "」？验收后任务归档，编号不回收。"
	out, err := runDialog(
		"try",
		"set d to display dialog "+appleScriptLiteral(msg)+` buttons {"取消", "验收通过"} default button "取消" with title "`+dialogTitle+`"`,
		"return button returned of d",
		"on error number -128",
		"return "+appleScriptLiteral(dialogCancel),
		"end try",
	)
	if err != nil {
		return false, err
	}
	return out == "验收通过", nil
}

// askRejectDialog 弹出带输入框的弹窗收集打回原因。第二个返回值 false 表示用户取消；
// 点了「打回」但没填原因时返回空串与 true，由调用方交给业务规则拒绝。
func askRejectDialog(id, title string) (string, bool, error) {
	msg := "打回 " + id + "「" + title + "」：请输入打回原因（会写入任务记录，任务回到进行中）"
	out, err := runDialog(
		"try",
		"set d to display dialog "+appleScriptLiteral(msg)+` default answer "" buttons {"取消", "打回"} default button "打回" with title "`+dialogTitle+`"`,
		"return (button returned of d) & linefeed & (text returned of d)",
		"on error number -128",
		"return "+appleScriptLiteral(dialogCancel),
		"end try",
	)
	if err != nil {
		return "", false, err
	}
	return parseRejectDialogOutput(out)
}

// parseRejectDialogOutput 解析打回弹窗的返回值：确认时脚本输出「打回\n原因」，其余一律视为取消。
func parseRejectDialogOutput(out string) (string, bool, error) {
	button, reason, found := strings.Cut(out, "\n")
	if !found || button != "打回" {
		return "", false, nil
	}
	return strings.TrimSpace(reason), true, nil
}
