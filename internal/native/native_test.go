package native

import "testing"

// RefreshSwiftBar 的守护逻辑：未运行不刷新、空插件名不刷新、运行时 URL 带转义后的插件名。
// 真正的 pgrep 与 open 用桩替掉，测试不发任何真实系统调用。
func TestRefreshSwiftBar(t *testing.T) {
	origProbe, origLaunch := swiftBarRunning, launchRefresh
	t.Cleanup(func() { swiftBarRunning, launchRefresh = origProbe, origLaunch })

	launched := []string{}
	swiftBarRunning = func() bool { return false }
	launchRefresh = func(u string) { launched = append(launched, u) }

	RefreshSwiftBar("")
	RefreshSwiftBar("agentboard")
	if len(launched) != 0 {
		t.Fatalf("SwiftBar 未运行时不应发起刷新，实际 %v", launched)
	}

	swiftBarRunning = func() bool { return true }
	RefreshSwiftBar("agentboard.1h.sh")
	if len(launched) != 1 || launched[0] != "swiftbar://refreshplugin?name=agentboard.1h.sh" {
		t.Fatalf("应刷新一次且插件名原样保留：%v", launched)
	}

	// 配置校验其实禁掉了空格，这里只是确认转义确实发生（QueryEscape 把空格编成 +）。
	RefreshSwiftBar("带 空格")
	if len(launched) != 2 || launched[1] != "swiftbar://refreshplugin?name=%E5%B8%A6+%E7%A9%BA%E6%A0%BC" {
		t.Fatalf("插件名应经 QueryEscape：%v", launched)
	}
}
