import AppKit
import SwiftUI

// 顶栏 NSStatusItem（SF Symbol + 5 态文字/颜色）+ NSPopover 宿主。
// Popover 宽度固定 380pt；高度由内容自适应（sizingOptions），空态兜底基准高度。
@MainActor
final class StatusBarController: NSObject, NSPopoverDelegate {
    static let popoverWidth: CGFloat = 380

    private let statusItem: NSStatusItem
    private let popover = NSPopover()
    private let store: BoardStore
    private let loginItem: LoginItemManager
    /// 内联验收/打回草稿归控制器持有：Popover 关闭（含 transient 点外自关）时统一复位。
    private let popoverDraft = InlineActionDraft()
    var onNewTask: (() -> Void)?
    var onOpenMainWindow: (() -> Void)?
    /// 点击 Popover 任务卡空白处：收起 Popover → 打开主窗口并高亮选中该任务。
    var onSelectTask: ((String) -> Void)?
    var onCopyMCPConfig: (() -> Void)?
    var onQuit: (() -> Void)?

    init(store: BoardStore, loginItem: LoginItemManager) {
        self.store = store
        self.loginItem = loginItem
        self.statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        super.init()
        popover.behavior = .transient
        popover.animates = true
        popover.delegate = self
        // 初始给紧凑基准尺寸，避免首帧拉出旧版的 520pt 死白；有任务时由内容自适应接管。
        popover.contentSize = NSSize(width: Self.popoverWidth, height: Self.compactHeight)
        let root = PopoverView(
            store: store,
            draft: popoverDraft,
            loginItem: loginItem,
            onNewTask: { [weak self] in
                self?.closePopover()
                self?.onNewTask?()
            },
            onOpenMainWindow: { [weak self] in
                self?.closePopover()
                self?.onOpenMainWindow?()
            },
            onSelectTask: { [weak self] taskID in
                self?.closePopover()
                self?.onSelectTask?(taskID)
            },
            onCopyMCPConfig: { [weak self] in
                self?.closePopover()
                self?.onCopyMCPConfig?()
            },
            onQuit: { [weak self] in
                self?.closePopover()
                self?.onQuit?()
            }
        )
        let hosting = NSHostingController(rootView: root)
        hosting.sizingOptions = [.preferredContentSize]
        popover.contentViewController = hosting
        if let button = statusItem.button {
            button.image = NSImage(systemSymbolName: "checklist", accessibilityDescription: "AgentBoard")
            button.imagePosition = .imageLeading
            button.target = self
            button.action = #selector(togglePopover(_:))
        }
        store.onStateChange = { [weak self] in
            self?.updateBadge()
            self?.updatePopoverSize()
        }
        updateBadge()
        updatePopoverSize()
    }

    static let compactHeight: CGFloat = 250

    func updateBadge() {
        guard let button = statusItem.button else { return }
        let state = BoardLogic.badge(snapshot: store.snapshot, error: store.loadError)
        let font = NSFont.menuBarFont(ofSize: 0)
        button.attributedTitle = NSAttributedString(string: " " + state.text,
                                                    attributes: [.foregroundColor: color(for: state.color), .font: font])
        button.toolTip = state.isError ? "AgentBoard 看板异常" : "AgentBoard"
    }

    /// 空态兜底：活跃任务为 0 且无异常时给出紧凑基准高度，杜绝死白；其余交给内容自适应（SwiftUI 侧限幅 [260, 520]）。
    /// 注意 sizingOptions 会在布局时以内容理想尺寸回写 preferredContentSize，这里的赋值是首帧前的兜底。
    func updatePopoverSize() {
        let snap = store.snapshot
        let activeCount = snap?.tasks.filter { $0.status != BoardStatus.paused }.count ?? 0
        let isEmpty = store.loadError == nil && activeCount == 0
        guard let hosting = popover.contentViewController as? NSHostingController<PopoverView> else { return }
        if isEmpty {
            hosting.preferredContentSize = NSSize(width: Self.popoverWidth, height: Self.compactHeight)
            popover.contentSize = NSSize(width: Self.popoverWidth, height: Self.compactHeight)
        }
        // 有任务 / 异常 / 加载中：交给 hosting.sizingOptions 按内容自适应。
    }

    private func color(for c: BadgeColor) -> NSColor {
        switch c {
        case .orange: return Theme.nsAccentReview
        case .gray: return .secondaryLabelColor
        case .red: return Theme.nsAccentDanger
        case .normal: return .labelColor
        }
    }

    @objc private func togglePopover(_ sender: Any?) {
        if popover.isShown {
            closePopover()
        } else {
            showPopover()
        }
    }

    func showPopover() {
        guard let button = statusItem.button else { return }
        store.refresh(source: "popover")
        updateBadge()
        updatePopoverSize()
        popover.show(relativeTo: button.bounds, of: button, preferredEdge: .minY)
        NSApp.activate(ignoringOtherApps: true)
    }

    func closePopover() {
        popover.performClose(nil)
    }

    /// 覆盖全部关闭路径（含 transient 点击外部自关）：复位内联表单草稿。
    func popoverDidClose(_ notification: Notification) {
        popoverDraft.cancel()
    }
}
