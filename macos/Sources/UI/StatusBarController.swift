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
    /// 保留会话内的布局偏好，所有关闭路径统一清理单卡输入与批量确认。
    private let popoverDraft = InlineActionDraft()
    private var globalMonitor: Any?
    private var localMonitor: Any?
    private var dismissPolicy = PopoverDismissPolicy()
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
        popover.behavior = .applicationDefined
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
            guard let self else { return }
            // 在下一帧之前撤销失效的确认，包括连续刷新时被界面合并的中间快照。
            if self.popoverDraft.pendingBatch != nil {
                if self.store.loadError != nil {
                    self.popoverDraft.cancelBatchAccept()
                } else {
                    self.popoverDraft.validateBatch(self.store.snapshot?.tasks ?? [])
                }
            }
            self.updateBadge()
            self.updatePopoverSize()
        }
        updateBadge()
        updatePopoverSize()
    }

    isolated deinit {
        stopDismissMonitors()
    }

    static let compactHeight: CGFloat = 250

    func updateBadge() {
        guard let button = statusItem.button else { return }
        let state = BoardLogic.badge(snapshot: store.snapshot, error: store.loadError, showTodoInBadge: store.showTodoInBadge)
        let font = NSFont.menuBarFont(ofSize: 0)
        button.attributedTitle = NSAttributedString(string: " " + state.text,
                                                    attributes: [.foregroundColor: color(for: state.color), .font: font])
        button.toolTip = state.isError ? "AgentBoard 看板异常" : "AgentBoard"
    }

    /// 空态给出紧凑基准高度，其余按内容自适应，SwiftUI 限制正文 396pt、总高 520pt。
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
        guard popover.isShown else { return }
        NSApp.activate(ignoringOtherApps: true)
        popover.contentViewController?.view.window?.makeKey()
        startDismissMonitors()
    }

    func closePopover() {
        // performClose 在有附着子窗口时可能拒绝关闭。
        popover.close()
    }

    func popoverDidClose(_ notification: Notification) {
        stopDismissMonitors()
        popoverDraft.cancel()
    }

    private func startDismissMonitors() {
        stopDismissMonitors()
        globalMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown]) { [weak self] _ in
            self?.dismissIfOutside(NSEvent.mouseLocation)
        }
        localMonitor = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .keyDown]) { [weak self] event in
            guard let self, self.popover.isShown else { return event }
            if event.type == .keyDown {
                if event.keyCode == 53 && !self.dismissPolicy.isMenuTracking {
                    if self.popoverDraft.isEditing {
                        self.popoverDraft.cancel()
                    } else {
                        self.closePopover()
                    }
                    return nil
                }
            } else {
                let point = event.window?.convertPoint(toScreen: event.locationInWindow) ?? event.locationInWindow
                self.dismissIfOutside(point)
            }
            return event  // 主窗口仍应收到本次点击。
        }

        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(appDidResignActive(_:)),
                           name: NSApplication.didResignActiveNotification, object: NSApp)
        center.addObserver(self, selector: #selector(menuDidBeginTracking(_:)),
                           name: NSMenu.didBeginTrackingNotification, object: nil)
        center.addObserver(self, selector: #selector(menuDidEndTracking(_:)),
                           name: NSMenu.didEndTrackingNotification, object: nil)
    }

    private func stopDismissMonitors() {
        if let globalMonitor { NSEvent.removeMonitor(globalMonitor) }
        if let localMonitor { NSEvent.removeMonitor(localMonitor) }
        globalMonitor = nil
        localMonitor = nil
        let center = NotificationCenter.default
        center.removeObserver(self, name: NSApplication.didResignActiveNotification, object: NSApp)
        center.removeObserver(self, name: NSMenu.didBeginTrackingNotification, object: nil)
        center.removeObserver(self, name: NSMenu.didEndTrackingNotification, object: nil)
        dismissPolicy = PopoverDismissPolicy()
    }

    private func dismissIfOutside(_ point: NSPoint) {
        guard popover.isShown else { return }
        var frames: [NSRect] = []
        func collectFrames(_ window: NSWindow) {
            frames.append(window.frame)
            for child in window.childWindows ?? [] where child.isVisible {
                collectFrames(child)
            }
        }
        if let window = popover.contentViewController?.view.window {
            collectFrames(window)
        }
        let buttonFrame = statusItem.button.flatMap { button in
            button.window?.convertToScreen(button.convert(button.bounds, to: nil))
        }
        if PopoverDismissPolicy.shouldDismissOnClick(clickPoint: point, popoverFrames: frames,
                                                    statusButtonFrame: buttonFrame, isMenuTracking: dismissPolicy.isMenuTracking) {
            closePopover()
        }
    }

    @objc private func appDidResignActive(_ notification: Notification) {
        if dismissPolicy.didResignActive(isShown: popover.isShown) {
            closePopover()
        }
    }

    @objc private func menuDidBeginTracking(_ notification: Notification) {
        dismissPolicy.beginMenuTracking()
    }

    @objc private func menuDidEndTracking(_ notification: Notification) {
        if dismissPolicy.endMenuTracking(isShown: popover.isShown, isAppActive: NSApp.isActive) {
            closePopover()
        }
    }
}
