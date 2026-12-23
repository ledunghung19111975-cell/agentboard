import AppKit
import SwiftUI

// 独立四列看板主窗口控制器：单实例窗口、macOS 原生一体化工具栏、记住位置尺寸、关闭时通知 AppDelegate 切回 .accessory。
@MainActor
final class MainWindowController: NSObject, NSWindowDelegate, NSToolbarDelegate {
    private static let toolbarID = NSToolbar.Identifier("AgentBoardMainToolbar")
    private static let leftItemID = NSToolbarItem.Identifier("agentboard.toolbar.left")
    private static let searchItemID = NSToolbarItem.Identifier("agentboard.toolbar.search")
    private static let rightItemID = NSToolbarItem.Identifier("agentboard.toolbar.right")

    private let store: BoardStore
    private let loginItem: LoginItemManager
    private let filterState = KanbanFilterState()
    private var window: NSWindow?
    private let onNewTask: (MainLineInfo?) -> Void
    private let onCopyMCPConfig: () -> Void
    var onWindowClosed: ((NSWindow) -> Void)?

    init(store: BoardStore, loginItem: LoginItemManager,
         onNewTask: @escaping (MainLineInfo?) -> Void, onCopyMCPConfig: @escaping () -> Void) {
        self.store = store
        self.loginItem = loginItem
        self.onNewTask = onNewTask
        self.onCopyMCPConfig = onCopyMCPConfig
    }

    func show(selecting taskID: String? = nil) {
        if let taskID { selectTask(taskID) }
        if window == nil {
            let root = KanbanBoardView(
                store: store,
                filterState: filterState, onNewSubtask: onNewTask
            )
            let hosting = NSHostingController(rootView: root)
            // QuickLookWindow 接管 QLPreviewPanel 响应链：原生空格预览与程序化预览共用同一数据源。
            let w = QuickLookWindow(contentViewController: hosting)
            w.handleInspectorEscape = { [weak self] in
                guard let self, self.filterState.inspectorVisible, self.filterState.inspectorMode != .task,
                      !self.filterState.isSearchFocused, !self.filterState.inlineFormActive else { return false }
                self.filterState.exitInspector(store: self.store)
                return true
            }
            w.title = "AgentBoard"
            w.styleMask = [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
            w.titleVisibility = .hidden
            w.titlebarAppearsTransparent = true
            w.toolbarStyle = .unified
            w.backgroundColor = Theme.nsWindowBg
            w.setContentSize(NSSize(width: 1280, height: 760))
            // 最小高 620：保证 860×580 的历史归档 Sheet 在窗口压到最小时仍完整容纳。
            w.minSize = NSSize(width: 960, height: 620)
            w.isReleasedWhenClosed = false
            w.delegate = self

            let toolbar = NSToolbar(identifier: Self.toolbarID)
            toolbar.delegate = self
            toolbar.displayMode = .iconOnly
            toolbar.showsBaselineSeparator = false
            toolbar.allowsUserCustomization = false
            toolbar.autosavesConfiguration = false
            w.toolbar = toolbar

            w.center()
            w.setFrameAutosaveName("AgentBoardMainWindow")
            window = w
            filterState.narrowToolbar = w.frame.width < 1120
        }
        NSApp.setActivationPolicy(.regular)
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        clearAutoFocus()
    }

    func selectTask(_ taskID: String) {
        filterState.selectTask(taskID)
    }

    func windowDidResize(_ notification: Notification) {
        guard let window else { return }
        let narrow = window.frame.width < 1120
        if filterState.narrowToolbar != narrow { filterState.narrowToolbar = narrow }
    }

    func toggleMainDrawer(forceShow: Bool) {
        filterState.mainDrawerVisible = forceShow || !filterState.mainDrawerVisible
    }

    func didRefresh() {
        if filterState.inspectorVisible, filterState.inspectorMode == .main,
           let id = filterState.inspectedMainID {
            store.loadMainTimeline(id: id)
        }
    }

    /// 打开历史归档浏览器（⌘⇧A / 顶栏按钮）：确保主窗口可见后弹出 Sheet。
    func showArchiveBrowser() {
        show()
        filterState.inspectorVisible = false
        filterState.archiveVisible = true
    }

    func focusSearch() {
        filterState.focusSearchTrigger += 1
    }

    func clearAutoFocus() {
        DispatchQueue.main.async { [weak self] in
            guard let self, let w = self.window, !self.filterState.isSearchFocused else { return }
            w.makeFirstResponder(nil)
        }
    }

    func isVisible(excluding: NSWindow? = nil) -> Bool {
        guard let w = window else { return false }
        if let excluding, w === excluding { return false }
        return w.isVisible || w.isMiniaturized
    }

    func bringToFront() {
        guard let w = window else { return }
        if w.isMiniaturized { w.deminiaturize(nil) }
        w.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func windowWillClose(_ notification: Notification) {
        if let w = notification.object as? NSWindow {
            onWindowClosed?(w)
        }
    }

    // MARK: - NSToolbarDelegate（原生一体化顶栏：左品牌与筛选 / 搜索 / 可拖拽空白 / 右操作组）

    func toolbarDefaultItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] {
        [Self.leftItemID, Self.searchItemID, .flexibleSpace, Self.rightItemID]
    }

    func toolbarAllowedItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] {
        [Self.leftItemID, Self.searchItemID, .flexibleSpace, Self.rightItemID]
    }

    func toolbar(_ toolbar: NSToolbar, itemForItemIdentifier itemIdentifier: NSToolbarItem.Identifier,
                 willBeInsertedIntoToolbar flag: Bool) -> NSToolbarItem? {
        switch itemIdentifier {
        case Self.leftItemID:
            return makeHostingToolbarItem(
                id: itemIdentifier,
                view: KanbanToolbarLeftView(store: store, filterState: filterState)
            )
        case Self.searchItemID:
            return makeHostingToolbarItem(
                id: itemIdentifier,
                view: KanbanToolbarSearchView(filterState: filterState)
            )
        case Self.rightItemID:
            return makeHostingToolbarItem(
                id: itemIdentifier,
                view: KanbanToolbarRightView(
                    store: store,
                    filterState: filterState,
                    loginItem: loginItem,
                    onNewTask: { [weak self] in
                        guard let self else { return }
                        let selected = self.store.mainLines.first { self.filterState.mainFilter == .main($0.id) && $0.info.isActive }
                        self.onNewTask(selected?.info)
                    },
                    onCopyMCPConfig: onCopyMCPConfig
                )
            )
        default:
            return nil
        }
    }

    private func makeHostingToolbarItem<V: View>(id: NSToolbarItem.Identifier, view: V) -> NSToolbarItem {
        let item = NSToolbarItem(itemIdentifier: id)
        let hosting = NSHostingView(rootView: view)
        hosting.sizingOptions = [.intrinsicContentSize]
        item.view = hosting
        item.isBordered = false
        return item
    }
}
