import AppKit
import SwiftUI
import Darwin

@main
struct AgentBoardAppMain {
    static func main() {
        signal(SIGPIPE, SIG_IGN)
        let app = NSApplication.shared
        let delegate = AppDelegate()
        app.delegate = delegate
        app.setActivationPolicy(.accessory)
        app.run()
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private let wakeNotification = Notification.Name("local.agentboard.app.wake")
    private var store: BoardStore!
    private var loginItem: LoginItemManager!
    private var statusBar: StatusBarController!
    private var watcher: FileWatcher!
    private var newTaskController: NewTaskWindowController?
    private var mainWindowController: MainWindowController?
    private var fallbackTimer: Timer?
    private var wakeObserver: NSObjectProtocol?

    func applicationDidFinishLaunching(_ notification: Notification) {
        // 单实例保护：动态读取 Bundle ID，同实例已运行时唤醒它并退出；裸二进制跳过。
        if let bundleID = Bundle.main.bundleIdentifier, !bundleID.isEmpty {
            let others = NSRunningApplication.runningApplications(withBundleIdentifier: bundleID)
                .filter { $0.processIdentifier != ProcessInfo.processInfo.processIdentifier }
            if !others.isEmpty {
                DistributedNotificationCenter.default().postNotificationName(wakeNotification, object: nil, userInfo: nil, deliverImmediately: true)
                NSApp.terminate(nil)
                return
            }
        }

        store = BoardStore()
        loginItem = LoginItemManager()
        loginItem.refresh()
        buildMainMenu()
        statusBar = StatusBarController(store: store, loginItem: loginItem)
        watcher = FileWatcher { [weak self] in
            self?.store.refresh(source: "fsevent")
        }
        // 启动即兜底监听默认 configPath 与 dataDir，即使首次加载因配置损坏失败，修好配置后也能立刻自愈。
        watcher.update(dataDir: store.dataDir, configPath: store.configPath)
        store.onSnapshot = { [weak self] snap in
            self?.watcher.update(dataDir: snap.dataDir, configPath: snap.configPath)
            self?.mainWindowController?.didRefresh()
        }

        newTaskController = NewTaskWindowController(store: store)
        newTaskController?.onWindowClosed = { [weak self] closing in
            self?.updateActivationPolicy(excluding: closing)
        }
        newTaskController?.onCreated = { [weak self] createdID in
            if let self, self.mainWindowController?.isVisible() == true, let id = createdID {
                self.mainWindowController?.selectTask(id)
            }
        }

        mainWindowController = MainWindowController(
            store: store,
            loginItem: loginItem,
            onNewTask: { [weak self] main in self?.openNewTaskWindow(main: main) },
            onCopyMCPConfig: { [weak self] in self?.copyMCPConfig() }
        )
        mainWindowController?.onWindowClosed = { [weak self] closing in
            self?.updateActivationPolicy(excluding: closing)
        }

        statusBar.onNewTask = { [weak self] in self?.openNewTaskWindow() }
        statusBar.onOpenMainWindow = { [weak self] in self?.openMainWindow() }
        statusBar.onSelectTask = { [weak self] taskID in
            self?.openMainWindow(selecting: taskID)
        }
        statusBar.onCopyMCPConfig = { [weak self] in self?.copyMCPConfig() }
        statusBar.onQuit = { NSApp.terminate(nil) }

        wakeObserver = DistributedNotificationCenter.default().addObserver(forName: wakeNotification, object: nil, queue: .main) { [weak self] _ in
            Task { @MainActor in self?.handleWake() }
        }

        store.refresh(source: "launch")
        fallbackTimer = Timer.scheduledTimer(withTimeInterval: 30, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.store.refresh(source: "timer") }
        }
    }

    func applicationWillTerminate(_ notification: Notification) {
        fallbackTimer?.invalidate()
        watcher?.stop()
        if let obs = wakeObserver {
            DistributedNotificationCenter.default().removeObserver(obs)
        }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        openMainWindow()
        return true
    }

    private func handleWake() {
        if mainWindowController?.isVisible() == true {
            mainWindowController?.bringToFront()
        } else if newTaskController?.isVisible() == true {
            newTaskController?.bringToFront()
        } else {
            openMainWindow()
        }
    }

    func openMainWindow(selecting taskID: String? = nil) {
        statusBar.closePopover()
        store.refresh(source: "window-open")
        mainWindowController?.show(selecting: taskID)
        updateActivationPolicy()
    }

    func openNewTaskWindow(main: MainLineInfo? = nil) {
        statusBar.closePopover()
        newTaskController?.show(main: main)
        updateActivationPolicy()
    }

    private func updateActivationPolicy(excluding closingWindow: NSWindow? = nil) {
        let anyVisible = (mainWindowController?.isVisible(excluding: closingWindow) == true) ||
            (newTaskController?.isVisible(excluding: closingWindow) == true)
        if anyVisible {
            NSApp.setActivationPolicy(.regular)
            NSApp.activate(ignoringOtherApps: true)
        } else {
            NSApp.setActivationPolicy(.accessory)
        }
    }

    // MARK: - 主菜单（显式构建，保证输入框 Cmd+C/V/X/A/Z 可用）

    private func makeItem(_ title: String, _ action: Selector, _ key: String,
                          _ modifiers: NSEvent.ModifierFlags = [.command], target: AnyObject? = nil) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: action, keyEquivalent: key)
        item.keyEquivalentModifierMask = modifiers
        item.target = target
        return item
    }

    private func buildMainMenu() {
        let main = NSMenu()

        let appItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(makeItem("关于 AgentBoard", #selector(NSApplication.orderFrontStandardAboutPanel(_:)), "", target: NSApp))
        appMenu.addItem(.separator())
        appMenu.addItem(makeItem("退出 AgentBoard", #selector(NSApplication.terminate(_:)), "q", target: NSApp))
        appItem.submenu = appMenu
        main.addItem(appItem)

        let taskItem = NSMenuItem()
        let taskMenu = NSMenu(title: "任务")
        taskMenu.addItem(makeItem("打开看板主窗口", #selector(menuOpenMainWindow), "0", target: self))
        taskMenu.addItem(makeItem("新建任务", #selector(menuNewTask), "n", target: self))
        taskMenu.addItem(makeItem("搜索任务", #selector(menuFocusSearch), "f", target: self))
        taskMenu.addItem(makeItem("切换长期主线抽屉", #selector(menuMainDrawer), "l", [.command, .shift], target: self))
        taskMenu.addItem(makeItem("历史归档", #selector(menuShowArchiveBrowser), "a", [.command, .shift], target: self))
        taskMenu.addItem(makeItem("刷新", #selector(menuRefresh), "r", target: self))
        taskMenu.addItem(.separator())
        taskMenu.addItem(makeItem("复制通用 MCP 配置", #selector(menuCopyMCPConfig), "", target: self))
        taskItem.submenu = taskMenu
        main.addItem(taskItem)

        // Edit 菜单：First Responder 标准 selector，输入框的 Cmd+C/V/X/A/Z 全靠它。
        let editItem = NSMenuItem()
        let editMenu = NSMenu(title: "编辑")
        editMenu.addItem(makeItem("撤销", Selector(("undo:")), "z"))
        editMenu.addItem(makeItem("重做", Selector(("redo:")), "z", [.command, .shift]))
        editMenu.addItem(.separator())
        editMenu.addItem(makeItem("剪切", #selector(NSText.cut(_:)), "x"))
        editMenu.addItem(makeItem("复制", #selector(NSText.copy(_:)), "c"))
        editMenu.addItem(makeItem("粘贴", #selector(NSText.paste(_:)), "v"))
        editMenu.addItem(makeItem("全选", #selector(NSText.selectAll(_:)), "a"))
        editItem.submenu = editMenu
        main.addItem(editItem)

        let windowItem = NSMenuItem()
        let windowMenu = NSMenu(title: "窗口")
        windowMenu.addItem(makeItem("关闭窗口", #selector(NSWindow.performClose(_:)), "w"))
        windowMenu.addItem(makeItem("最小化", #selector(NSWindow.performMiniaturize(_:)), "m"))
        windowItem.submenu = windowMenu
        main.addItem(windowItem)

        NSApp.mainMenu = main
        NSApp.windowsMenu = windowMenu
    }

    @objc private func menuOpenMainWindow() {
        openMainWindow()
    }

    @objc private func menuNewTask() {
        openNewTaskWindow()
    }

    @objc private func menuFocusSearch() {
        if mainWindowController?.isVisible() != true {
            openMainWindow()
        } else {
            mainWindowController?.bringToFront()
        }
        mainWindowController?.focusSearch()
    }

    @objc private func menuMainDrawer() {
        let opening = mainWindowController?.isVisible() != true
        if opening { openMainWindow() } else { mainWindowController?.bringToFront() }
        mainWindowController?.toggleMainDrawer(forceShow: opening)
    }

    @objc private func menuShowArchiveBrowser() {
        openMainWindow()
        mainWindowController?.showArchiveBrowser()
    }

    @objc private func menuRefresh() {
        store.refresh(source: "menu")
    }

    @objc private func menuCopyMCPConfig() {
        copyMCPConfig()
    }

    /// 通用 MCP 配置：严禁暴露带 -tags appapi 的内置 Helper 路径！只输出公共无 tag CLI 路径（含软链反查）。
    private func copyMCPConfig() {
        let fm = FileManager.default
        let userBin = fm.homeDirectoryForCurrentUser.appendingPathComponent(".local/bin/agentboard").path
        guard fm.isExecutableFile(atPath: userBin) else {
            store.showError(AppError(
                code: "CLI_NOT_INSTALLED",
                message: "未找到公共 MCP 可执行文件 ~/.local/bin/agentboard",
                hint: "请先运行 bash macos/build.sh --install-cli 安装无 app-api 的公共 CLI"
            ))
            return
        }
        let resolvedBin = URL(fileURLWithPath: userBin).resolvingSymlinksInPath().path
        let resolvedBundle = Bundle.main.bundleURL.resolvingSymlinksInPath().path
        let bundlePrefix = resolvedBundle.hasSuffix("/") ? resolvedBundle : resolvedBundle + "/"
        if resolvedBin == resolvedBundle || resolvedBin.hasPrefix(bundlePrefix) {
            store.showError(AppError(
                code: "CLI_IS_HELPER",
                message: "~/.local/bin/agentboard 指向了 App 内置 Helper，出于安全隔离拒绝复制",
                hint: "请运行 bash macos/build.sh --install-cli 重新安装独立的公共 CLI"
            ))
            return
        }
        let payload: [String: Any] = [
            "mcpServers": [
                "agentboard": [
                    "command": userBin,
                    "args": ["mcp", "--auto-zone"],
                ],
            ],
        ]
        guard let data = try? JSONSerialization.data(withJSONObject: payload, options: [.prettyPrinted, .sortedKeys]),
              let text = String(data: data, encoding: .utf8) else {
            store.showError(AppError(code: "INTERNAL", message: "生成 MCP 配置失败", hint: nil))
            return
        }
        store.copyToPasteboard(text)
        store.showNotice("已复制通用 MCP 配置（使用 ~/.local/bin/agentboard）")
    }
}
