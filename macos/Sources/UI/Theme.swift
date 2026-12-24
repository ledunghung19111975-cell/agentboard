import SwiftUI
import AppKit

// 统一浅色/深色动态视觉 Token 与复用小组件。
// 全部颜色用 NSColor(name: nil) 动态提供，系统切换深浅色即时生效；View 侧只消费 SwiftUI Color。

enum Theme {
    /// 动态双色：按当前 appearance 的最佳匹配选择浅色或深色值。
    private static func dynamic(_ light: NSColor, _ dark: NSColor) -> NSColor {
        NSColor(name: nil) { appearance in
            let isDark = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
            return isDark ? dark : light
        }
    }

    private static func srgb(_ hex: UInt32, _ alpha: CGFloat = 1) -> NSColor {
        NSColor(srgbRed: CGFloat((hex >> 16) & 0xFF) / 255.0,
                green: CGFloat((hex >> 8) & 0xFF) / 255.0,
                blue: CGFloat(hex & 0xFF) / 255.0,
                alpha: alpha)
    }

    private static func color(_ lightHex: UInt32, _ lightAlpha: CGFloat,
                              _ darkHex: UInt32, _ darkAlpha: CGFloat) -> Color {
        Color(nsColor: dynamic(srgb(lightHex, lightAlpha), srgb(darkHex, darkAlpha)))
    }

    // 1:1 对齐原型 CSS 变量的色彩 Token。
    static let windowBg = color(0xF5F5F7, 1, 0x1C1C1E, 1)
    static let columnBg = color(0xEBECEF, 0.68, 0x242426, 1)
    static let reviewColumnBg = color(0xD97706, 0.045, 0xF59E0B, 0.06)
    static let cardBg = color(0xFFFFFF, 1, 0x2C2C2E, 1)
    static let subtleBg = color(0x000000, 0.045, 0xFFFFFF, 0.06)
    static let hairline = color(0x000000, 0.08, 0xFFFFFF, 0.10)
    static let strongBorder = color(0x000000, 0.14, 0xFFFFFF, 0.18)
    static let reviewBorder = color(0xD97706, 0.22, 0xF59E0B, 0.28)

    static let textPrimary = color(0x1D1D1F, 1, 0xF5F5F7, 1)
    static let textSecondary = color(0x6E6E73, 1, 0x98989D, 1)
    static let textTertiary = color(0x8E8E93, 1, 0x636366, 1)

    /// 唯一暖色，专留给「待验收」。
    static let accentReview = color(0xD97706, 1, 0xF59E0B, 1)
    static let accentReviewSoft = color(0xD97706, 0.10, 0xF59E0B, 0.14)
    static let accentPrimary = color(0x007AFF, 1, 0x0A84FF, 1)
    static let accentPrimarySoft = color(0x007AFF, 0.10, 0x0A84FF, 0.16)
    static let accentSuccess = color(0x16A34A, 1, 0x22C55E, 1)
    static let accentSuccessSoft = color(0x16A34A, 0.11, 0x22C55E, 0.14)
    static let accentDanger = color(0xDC2626, 1, 0xEF4444, 1)
    static let accentDangerSoft = color(0xDC2626, 0.10, 0xEF4444, 0.14)

    // NSColor 版本：供 AppKit 侧（顶栏角标、一体化窗口底色等）使用。
    static let nsWindowBg = dynamic(srgb(0xF5F5F7, 1), srgb(0x1C1C1E, 1))
    static let nsAccentReview = dynamic(srgb(0xD97706, 1), srgb(0xF59E0B, 1))
    static let nsAccentDanger = dynamic(srgb(0xDC2626, 1), srgb(0xEF4444, 1))
}

/// 轻量悬停状态模型（纯 ObservableObject，遵循本机纯 CLT 规范）。
@MainActor
final class HoverModel: ObservableObject {
    @Published var isHovered: Bool = false
}

/// 工具栏统一规格图标按钮（28x28，圆角 7pt，带悬停底色反馈）。
struct ToolbarIconButton: View {
    let systemImage: String
    let helpText: String
    var isActive: Bool = false
    var isDisabled: Bool = false
    let action: () -> Void
    @SwiftUI.StateObject private var hover = HoverModel()

    var body: some View {
        Button(action: action) {
            Image(systemName: systemImage)
                .font(.system(size: 12.5, weight: .medium))
                .foregroundColor(iconColor)
                .frame(width: 28, height: 28)
                .background(
                    RoundedRectangle(cornerRadius: 7)
                        .fill(backgroundColor)
                )
                .contentShape(RoundedRectangle(cornerRadius: 7))
        }
        .buttonStyle(.plain)
        .disabled(isDisabled)
        .opacity(isDisabled ? 0.45 : 1)
        .onHover { hover.isHovered = $0 }
        .help(helpText)
    }

    private var iconColor: Color {
        if isActive { return Theme.accentPrimary }
        return hover.isHovered ? Theme.textPrimary : Theme.textSecondary
    }

    private var backgroundColor: Color {
        if isActive { return Theme.accentPrimarySoft }
        return hover.isHovered ? Theme.subtleBg : Color.clear
    }
}

/// 工具栏主按钮（高度 28pt，圆角 7pt，带悬停亮度反馈）。
struct ToolbarPrimaryButton: View {
    let title: String
    let systemImage: String
    let helpText: String
    let action: () -> Void
    @SwiftUI.StateObject private var hover = HoverModel()

    var body: some View {
        Button(action: action) {
            Label(title, systemImage: systemImage)
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundColor(.white)
                .lineLimit(1)
                .fixedSize()
                .padding(.horizontal, 10)
                .frame(height: 28)
                .background(
                    RoundedRectangle(cornerRadius: 7)
                        .fill(Theme.accentPrimary.opacity(hover.isHovered ? 0.88 : 1))
                )
                .contentShape(RoundedRectangle(cornerRadius: 7))
        }
        .buttonStyle(.plain)
        .onHover { hover.isHovered = $0 }
        .help(helpText)
    }
}

/// 工具栏统一样式下拉筛选菜单（高度 28pt，圆角 7pt，激活态浅蓝高亮）。
struct ToolbarFilterMenu: View {
    let title: String
    let isFiltered: Bool
    let options: [(label: String, value: String)]
    @Binding var selection: String
    @SwiftUI.StateObject private var hover = HoverModel()

    var body: some View {
        Menu {
            ForEach(options, id: \.value) { opt in
                Button {
                    selection = opt.value
                } label: {
                    if selection == opt.value {
                        Label(opt.label, systemImage: "checkmark")
                    } else {
                        Text(opt.label)
                    }
                }
            }
        } label: {
            HStack(spacing: 5) {
                Text(title)
                    .font(.system(size: 11.5, weight: isFiltered ? .semibold : .medium))
                    .foregroundColor(isFiltered ? Theme.accentPrimary : Theme.textPrimary)
                    .lineLimit(1)
                    .frame(maxWidth: 82)
                    .truncationMode(.tail)
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 9, weight: .semibold))
                    .foregroundColor(isFiltered ? Theme.accentPrimary.opacity(0.85) : Theme.textTertiary)
            }
            .padding(.horizontal, 9)
            .frame(height: 28)
            .background(
                RoundedRectangle(cornerRadius: 7)
                    .fill(isFiltered ? Theme.accentPrimarySoft : (hover.isHovered ? Theme.subtleBg : Theme.cardBg))
            )
            .overlay(
                RoundedRectangle(cornerRadius: 7)
                    .stroke(isFiltered ? Theme.accentPrimary.opacity(0.32) : (hover.isHovered ? Theme.strongBorder : Theme.hairline), lineWidth: 1)
            )
            .contentShape(RoundedRectangle(cornerRadius: 7))
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .fixedSize()
        .onHover { hover.isHovered = $0 }
    }
}

/// 3pt 高全圆角胶囊进度条：满格绿 / 进行中蓝 / 零进度浅灰。
struct TaskProgressBar: View {
    let done: Int
    let total: Int

    private var fill: Color {
        if total > 0 && done >= total { return Theme.accentSuccess }
        if done > 0 { return Theme.accentPrimary }
        return Theme.strongBorder
    }

    private var fraction: CGFloat {
        guard total > 0 else { return 0 }
        return CGFloat(min(done, total)) / CGFloat(total)
    }

    var body: some View {
        GeometryReader { proxy in
            ZStack(alignment: .leading) {
                Capsule().fill(Theme.subtleBg)
                Capsule()
                    .fill(fill)
                    .frame(width: max(0, min(proxy.size.width, proxy.size.width * fraction)))
            }
        }
        .frame(height: 3)
    }
}

/// 胶囊状态徽章：待验收琥珀 / 进行中蓝 / 待开始与已暂停灰。
struct StatusPill: View {
    let status: String

    private var tint: Color {
        switch status {
        case BoardStatus.review: return Theme.accentReview
        case BoardStatus.doing: return Theme.accentPrimary
        default: return Theme.textSecondary
        }
    }

    private var softBackground: Color {
        switch status {
        case BoardStatus.review: return Theme.accentReviewSoft
        case BoardStatus.doing: return Theme.accentPrimarySoft
        default: return Theme.subtleBg
        }
    }

    var body: some View {
        Text(status)
            .font(.caption2.weight(.semibold))
            .foregroundColor(tint)
            .padding(.horizontal, 7)
            .padding(.vertical, 2)
            .background(Capsule().fill(softBackground))
    }
}

/// 主窗口工具栏左侧的深灰渐变小圆角图标（呼应应用图标：看板 + 对勾意象）。
struct AppIconBadge: View {
    var size: CGFloat = 20

    var body: some View {
        RoundedRectangle(cornerRadius: size * 0.28)
            .fill(LinearGradient(
                colors: [Color(red: 0x2C / 255.0, green: 0x2C / 255.0, blue: 0x2E / 255.0),
                         Color(red: 0x1D / 255.0, green: 0x1D / 255.0, blue: 0x1F / 255.0)],
                startPoint: .top, endPoint: .bottom
            ))
            .frame(width: size, height: size)
            .overlay(
                Image(systemName: "checklist")
                    .font(.system(size: size * 0.52, weight: .medium))
                    .foregroundColor(.white)
            )
    }
}
