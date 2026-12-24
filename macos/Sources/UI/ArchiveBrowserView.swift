import SwiftUI
import AppKit

// 历史归档浏览器状态（纯 ObservableObject，不使用会被 SwiftUIMacros 展开的宏属性）。
// 搜索 200ms 防抖；分段筛选即时刷新；选中项在结果变化时自动回退到第一条。
@MainActor
final class ArchiveBrowserState: ObservableObject {
    /// 0=全部 1=仅验收通过 2=仅已作废。
    @Published var segment: Int = 0
    @Published var query: String = ""
    @Published var selectedID: String?
    private var debounceTask: Task<Void, Never>?

    var voidedFilter: Bool? {
        switch segment {
        case 1: return false
        case 2: return true
        default: return nil
        }
    }

    func reload(store: BoardStore) {
        store.loadArchived(query: query.trimmingCharacters(in: .whitespacesAndNewlines), voided: voidedFilter)
    }

    /// 搜索防抖 200ms；分段切换立即生效，取消尚未触发的旧防抖。
    func scheduleSearch(store: BoardStore) {
        debounceTask?.cancel()
        debounceTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 200_000_000)
            guard !Task.isCancelled, let self else { return }
            self.reload(store: store)
        }
    }

    func cancelPending() {
        debounceTask?.cancel()
        debounceTask = nil
    }

    func reset() {
        cancelPending()
        segment = 0
        query = ""
        selectedID = nil
    }
}

// 历史归档只读浏览器（主窗口 .sheet 呈现，860×560）：顶条筛选与搜索 + 左列表 + 右只读详情。
// archive/done/ 只读不可变：这里没有任何编辑入口，产物支持打开 / 访达 / QuickLook 预览。
struct ArchiveBrowserView: View {
    @ObservedObject var store: BoardStore
    var onClose: () -> Void
    @SwiftUI.StateObject private var browser = ArchiveBrowserState()
    @FocusState private var searchFocused: Bool
    /// 列表焦点：持有后键盘上下键才走 onMoveCommand 移动选中行。
    @FocusState private var listFocused: Bool

    private var selectedTask: TaskItem? {
        guard let id = browser.selectedID else { return nil }
        return store.archivedTasks.first(where: { $0.id == id })
    }

    var body: some View {
        VStack(spacing: 0) {
            headerBar
            Divider().overlay(Theme.hairline)
            if let err = store.archivedError {
                archivedErrorBanner(err)
            }
            if let err = store.actionError {
                actionErrorBanner(err)
            }
            HStack(spacing: 0) {
                listOfArchived
                    .frame(width: 300)
                Divider().overlay(Theme.hairline)
                detailPane
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .frame(width: 860, height: 580)
        .background(Theme.windowBg)
        .onAppear {
            browser.reset()
            store.loadArchived(limit: 500)
            listFocused = true
        }
        .onDisappear {
            browser.cancelPending()
        }
        .onChange(of: browser.segment) { _, _ in
            browser.cancelPending()
            browser.reload(store: store)
        }
        .onChange(of: browser.query) { _, _ in
            browser.scheduleSearch(store: store)
        }
        .onChange(of: store.archivedTasks) { _, tasks in
            // 结果变化后保持有效选中，否则回退到第一条。
            if let id = browser.selectedID, tasks.contains(where: { $0.id == id }) { return }
            browser.selectedID = tasks.first?.id
        }
        .onExitCommand {
            if searchFocused {
                browser.query = ""
                searchFocused = false
                return
            }
            onClose()
        }
    }

    // MARK: - 顶条：标题 + 分段筛选 + 搜索 + 关闭

    private var headerBar: some View {
        HStack(spacing: 10) {
            Image(systemName: "clock.arrow.circlepath")
                .font(.system(size: 13, weight: .medium))
                .foregroundColor(Theme.textSecondary)
            Text(headerTitle)
                .font(.system(size: 13, weight: .semibold))
                .foregroundColor(Theme.textPrimary)
                .fixedSize()
            Picker("", selection: $browser.segment) {
                Text("全部").tag(0)
                Text("已通过").tag(1)
                Text("已作废").tag(2)
            }
            .pickerStyle(.segmented)
            .fixedSize()
            .labelsHidden()
            Spacer(minLength: 8)
            searchField
            Button {
                onClose()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 11))
                    .foregroundColor(Theme.textSecondary)
                    .frame(width: 24, height: 24)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .help("关闭历史归档（Esc）")
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
    }

    /// 顶条标题：加载中 / 出错 / 正常三种口径；出错时旧 total 不再冒充有效计数。
    private var headerTitle: String {
        if store.archivedError != nil { return "历史归档（—）" }
        if store.isLoadingArchived && store.archivedTasks.isEmpty { return "历史归档（…）" }
        return "历史归档（\(store.archivedTotal)）"
    }

    private var searchField: some View {
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 11.5, weight: .medium))
                .foregroundColor(searchFocused ? Theme.accentPrimary : Theme.textTertiary)
            TextField("搜索编号、标题、平台、目标或下一步", text: $browser.query)
                .textFieldStyle(.plain)
                .font(.system(size: 12))
                .foregroundColor(Theme.textPrimary)
                .focused($searchFocused)
            if !browser.query.isEmpty {
                Button {
                    browser.query = ""
                    searchFocused = false
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 11.5))
                        .foregroundColor(Theme.textTertiary)
                }
                .buttonStyle(.plain)
                .help("清除搜索")
            }
        }
        .padding(.horizontal, 9)
        .frame(width: 260, height: 28)
        .background(RoundedRectangle(cornerRadius: 7).fill(Theme.cardBg))
        .overlay(
            RoundedRectangle(cornerRadius: 7).stroke(
                searchFocused ? Theme.accentPrimary.opacity(0.65) : Theme.hairline,
                lineWidth: searchFocused ? 1.5 : 1
            )
        )
    }

    // MARK: - 左列表：编号 + 结果徽章 + 标题 + 平台与归档日期

    private var listOfArchived: some View {
        Group {
            if store.isLoadingArchived && store.archivedTasks.isEmpty {
                VStack(spacing: 8) {
                    ProgressView()
                    Text("正在加载历史归档…")
                        .font(.system(size: 12))
                        .foregroundColor(Theme.textSecondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if store.archivedTasks.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "archivebox")
                        .font(.largeTitle)
                        .foregroundColor(Theme.textTertiary.opacity(0.6))
                    Text(store.archivedTotal == 0 ? "还没有已归档的任务" : "没有匹配的历史任务")
                        .font(.system(size: 12))
                        .foregroundColor(Theme.textSecondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollViewReader { proxy in
                    ScrollView(.vertical, showsIndicators: true) {
                        LazyVStack(alignment: .leading, spacing: 4) {
                            ForEach(store.archivedTasks) { task in
                                archivedRow(task)
                                    .id(task.id)
                            }
                            if store.archivedTotal > store.archivedTasks.count {
                                Text("仅显示最新 \(store.archivedTasks.count) 条，共 \(store.archivedTotal) 条；请用搜索或筛选缩小范围")
                                    .font(.system(size: 10.5))
                                    .foregroundColor(Theme.textTertiary)
                                    .frame(maxWidth: .infinity, alignment: .center)
                                    .padding(.vertical, 8)
                            }
                        }
                        .padding(8)
                    }
                    .focusable()
                    .focused($listFocused)
                    .onChange(of: browser.selectedID) { _, id in
                        if let id {
                            proxy.scrollTo(id, anchor: .center)
                        }
                    }
                }
                .onMoveCommand { direction in
                    moveSelection(direction)
                }
            }
        }
    }

    private func archivedRow(_ task: TaskItem) -> some View {
        let isSelected = browser.selectedID == task.id
        return VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Text(task.id)
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundColor(Theme.textTertiary)
                    .fixedSize()
                Text(task.voided ? "已作废" : "已通过")
                    .font(.system(size: 9.5, weight: .medium))
                    .foregroundColor(task.voided ? Theme.accentDanger : Theme.accentSuccess)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 1.5)
                    .background(Capsule().fill(task.voided ? Theme.accentDangerSoft : Theme.accentSuccessSoft))
                Spacer(minLength: 2)
            }
            Text(task.title)
                .font(.system(size: 12.5, weight: .medium))
                .foregroundColor(isSelected ? Theme.accentPrimary : Theme.textPrimary)
                .lineLimit(2)
                .multilineTextAlignment(.leading)
            HStack(spacing: 4) {
                Text(task.platform.isEmpty ? task.owner : task.platform)
                    .font(.system(size: 10))
                    .foregroundColor(Theme.textSecondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Spacer(minLength: 4)
                Text("归档 \(task.updated)")
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundColor(Theme.textTertiary)
                    .fixedSize()
            }
        }
        .padding(.horizontal, 9)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: 7)
                .fill(isSelected ? Theme.accentPrimarySoft : Color.clear)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 7)
                .stroke(isSelected ? Theme.accentPrimary.opacity(0.5) : Color.clear, lineWidth: 1)
        )
        .contentShape(RoundedRectangle(cornerRadius: 7))
        .onTapGesture {
            browser.selectedID = task.id
            listFocused = true
        }
    }

    private func moveSelection(_ direction: MoveCommandDirection) {
        let tasks = store.archivedTasks
        guard !tasks.isEmpty else { return }
        let current = tasks.firstIndex(where: { $0.id == browser.selectedID }) ?? -1
        let next: Int
        switch direction {
        case .up: next = max(0, current - 1)
        case .down: next = min(tasks.count - 1, current + 1)
        default: return
        }
        browser.selectedID = tasks[next].id
    }

    // MARK: - 右侧只读详情

    @ViewBuilder
    private var detailPane: some View {
        if let task = selectedTask {
            TaskDetailView(
                store: store,
                task: task,
                isReadOnlyArchive: true,
                // 只读归档没有表单：详情子树按到 Esc 直达关闭整个 Sheet，不留死区。
                onCloseInspector: onClose
            )
        } else {
            VStack(spacing: 10) {
                Image(systemName: "doc.text.magnifyingglass")
                    .font(.largeTitle)
                    .foregroundColor(Theme.textTertiary.opacity(0.5))
                Text("选择左侧一条历史任务查看完整记录")
                    .font(.callout)
                    .foregroundColor(Theme.textSecondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    /// 产物打开/访达/预览失败的即时反馈：这些错误写在 store.actionError 上，
    /// 主窗口的横幅被本 Sheet 遮挡，必须在面板内自渲染一次。
    private func actionErrorBanner(_ err: AppError) -> some View {
        VStack(spacing: 0) {
            HStack {
                Image(systemName: "exclamationmark.triangle.fill").font(.caption).foregroundColor(Theme.accentDanger)
                Text(err.displayText)
                    .font(.caption)
                    .foregroundColor(Theme.textPrimary)
                    .lineLimit(2)
                    .textSelection(.enabled)
                Spacer(minLength: 4)
                Button {
                    store.clearFeedback()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 8, weight: .semibold))
                        .foregroundColor(Theme.accentDanger.opacity(0.8))
                        .padding(4)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
            Divider().overlay(Theme.hairline)
        }
        .background(Theme.accentDangerSoft)
    }

    private func archivedErrorBanner(_ err: AppError) -> some View {
        VStack(spacing: 0) {
            HStack {
                Image(systemName: "exclamationmark.triangle.fill").font(.caption).foregroundColor(Theme.accentDanger)
                Text("读取历史归档失败：\(err.displayText)")
                    .font(.caption)
                    .foregroundColor(Theme.textPrimary)
                    .lineLimit(2)
                Spacer(minLength: 4)
                Button("重试") {
                    browser.reload(store: store)
                }
                .font(.caption)
                .buttonStyle(.borderless)
                .fixedSize()
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
            Divider().overlay(Theme.hairline)
        }
        .background(Theme.accentDangerSoft)
    }
}
