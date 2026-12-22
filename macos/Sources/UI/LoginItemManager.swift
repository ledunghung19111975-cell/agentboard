import AppKit
import Foundation
import ServiceManagement

// 开机自启（Login Item）管理：基于 SMAppService.mainApp，非 .app 环境优雅降级，异常转错误提示不崩溃。
// 注意：ad-hoc 签名每次重编译 CDHash 都会变，已注册的登录项可能失效；长期使用建议配置本地自签证书
// AGENTBOARD_SIGN_IDENTITY（见 macos/README.md）。
@MainActor
final class LoginItemManager: ObservableObject {
    @Published private(set) var isEnabled: Bool = false
    @Published private(set) var statusDescription: String = ""

    var isSupportedBundle: Bool {
        Bundle.main.bundleURL.pathExtension == "app"
    }

    func refresh() {
        guard isSupportedBundle else {
            isEnabled = false
            statusDescription = ""
            return
        }
        let status = SMAppService.mainApp.status
        isEnabled = status == .enabled
        statusDescription = Self.text(for: status)
    }

    func toggle(store: BoardStore) {
        guard isSupportedBundle else {
            store.showError(AppError(
                code: "LOGIN_ITEM_UNSUPPORTED",
                message: "仅通过 AgentBoard.app 运行时支持开机自启",
                hint: "请从 ~/Applications/AgentBoard.app 启动后再试"
            ))
            return
        }
        do {
            if isEnabled {
                try SMAppService.mainApp.unregister()
                refresh()
                store.showNotice("已关闭开机自动启动")
            } else {
                try SMAppService.mainApp.register()
                refresh()
                switch SMAppService.mainApp.status {
                case .requiresApproval:
                    store.showNotice("请在「系统设置 → 通用 → 登录项」中允许 AgentBoard")
                    SMAppService.openSystemSettingsLoginItems()
                case .enabled:
                    store.showNotice("已开启开机自动启动")
                default:
                    store.showNotice("开机自动启动状态：\(Self.text(for: SMAppService.mainApp.status))")
                }
            }
        } catch {
            refresh()
            store.showError(AppError(
                code: "LOGIN_ITEM_FAILED",
                message: "开机自启设置失败：\(error.localizedDescription)",
                hint: "可在「系统设置 → 通用 → 登录项」手动管理 AgentBoard"
            ))
        }
    }

    private static func text(for status: SMAppService.Status) -> String {
        switch status {
        case .enabled: return "已启用"
        case .requiresApproval: return "待在系统设置中批准"
        case .notRegistered: return "未启用"
        case .notFound: return "未找到应用"
        default: return "未知"
        }
    }
}
