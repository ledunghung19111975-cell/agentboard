import AppKit
import QuickLookUI

// 原生 QuickLook 预览控制器：单例持有预览 URL，直接接管 QLPreviewPanel 的数据源与委托。
// QLPreviewPanel 的数据源/委托回调全部发生在主线程；@preconcurrency 声明此已知契约。
// 调用方必须先过 Go resolve_artifact 7 步安全校验 + isRiskyArtifact 检查才会走到这里。
@MainActor
final class QuickLookCoordinator: NSObject, @preconcurrency QLPreviewPanelDataSource, QLPreviewPanelDelegate {
    static let shared = QuickLookCoordinator()

    private var previewURL: URL?
    private override init() {
        super.init()
    }

    /// 是否有待预览内容：窗口据此决定是否接管空格键，绝不让 QL 面板带着 0 条数据置前。
    var hasPreview: Bool { previewURL != nil }

    /// 置前并刷新原生 QuickLook 面板；面板关闭路径由 windowWillClose 解除委托防悬挂。
    func preview(url: URL) {
        previewURL = url
        let panel = QLPreviewPanel.shared()!
        if panel.dataSource !== self {
            panel.dataSource = self
            panel.delegate = self
        }
        panel.reloadData()
        panel.makeKeyAndOrderFront(nil)
    }

    // MARK: - QLPreviewPanelDataSource

    func numberOfPreviewItems(in panel: QLPreviewPanel!) -> Int {
        previewURL == nil ? 0 : 1
    }

    func previewPanel(_ panel: QLPreviewPanel!, previewItemAt index: Int) -> QLPreviewItem! {
        guard let previewURL else { return nil }
        return previewURL as NSURL
    }

    // MARK: - QLPreviewPanelDelegate（继承自 NSWindowDelegate）

    func windowWillClose(_ notification: Notification) {
        guard let panel = notification.object as? QLPreviewPanel else { return }
        if panel.dataSource === self {
            panel.dataSource = nil
            panel.delegate = nil
        }
        previewURL = nil
    }
}

// 主窗口子类：接管 QLPreviewPanel 的响应链，让原生空格键预览与程序化预览共用同一份数据源。
// 没有待预览内容（hasPreview == false）时不接管，空格键不会弹出空面板。
@MainActor
final class QuickLookWindow: NSWindow {
    // 未聚焦输入框时 SwiftUI 子树可能收不到 onExitCommand。
    var handleInspectorEscape: (() -> Bool)?

    override func sendEvent(_ event: NSEvent) {
        if event.type == .keyDown, event.keyCode == 53, attachedSheet == nil,
           event.modifierFlags.intersection([.command, .control, .option, .shift]).isEmpty,
           handleInspectorEscape?() == true { return }
        super.sendEvent(event)
    }

    override func acceptsPreviewPanelControl(_ panel: QLPreviewPanel!) -> Bool {
        QuickLookCoordinator.shared.hasPreview
    }

    override func beginPreviewPanelControl(_ panel: QLPreviewPanel!) {
        panel.dataSource = QuickLookCoordinator.shared
        panel.delegate = QuickLookCoordinator.shared
        panel.reloadData()
    }

    override func endPreviewPanelControl(_ panel: QLPreviewPanel!) {
        if panel.dataSource === QuickLookCoordinator.shared {
            panel.dataSource = nil
            panel.delegate = nil
        }
    }
}
