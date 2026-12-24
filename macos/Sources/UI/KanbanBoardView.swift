import SwiftUI
import AppKit

enum InspectorMode: Equatable {
    case task, main, archivedStage(TaskItem, returnMainID: String)
}

enum MainEditorMode: Identifiable {
    case create, edit(MainLineInfo)
    var id: String {
        if case .edit(let main) = self { return main.id }
        return "create"
    }
}

// 看板筛选与选中状态（纯 ObservableObject，不使用会被 SwiftUIMacros 展开的宏属性）。
@MainActor
final class KanbanFilterState: ObservableObject {
    @Published var zone: String = ""
    @Published var owner: String = ""
    @Published var query: String = ""
    @Published var selectedTaskID: String?
    /// 右侧 Inspector 显隐：默认收起避免无选中任务时留大片空白；点击卡片自动展开，归档/作废后自动收起。
    @Published var inspectorVisible: Bool = false
    /// 详情面板是否有内联表单展开：有表单时按 Esc 优先关表单，不收起 Inspector。
    @Published var inlineFormActive: Bool = false
    /// ⌘F 快捷键触发搜索框聚焦。
    @Published var focusSearchTrigger: Int = 0
    /// 同步搜索框真实聚焦状态，防止失焦复位误伤主动输入。
    @Published var isSearchFocused: Bool = false
    /// 历史归档浏览器（主窗口 .sheet）显隐；⌘⇧A 与顶栏按钮都置 true。
    @Published var archiveVisible: Bool = false
    /// 卡片右键菜单触发的详情动作：TaskDetailView 读取后自动展开对应内联表单并清空。
    @Published var pendingDetailAction: DetailActionDraft.ActiveForm?
    /// 上一次快照已知的任务 ID 集合，用于识别当前选中卡被归档/作废。
    var knownTaskIDs: Set<String> = []
    @Published var mainDrawerVisible = false
    @Published var showFinishedMains = false
    @Published var mainFilter: MainFilter = .all
    @Published var inspectorMode: InspectorMode = .task
    @Published var inspectedMainID: String?
    @Published var mainEditorMode: MainEditorMode?
    @Published var narrowToolbar = false

    func selectTask(_ id: String) {
        inspectorMode = .task
        selectedTaskID = id
        pendingDetailAction = nil
        inspectorVisible = true
    }

    func inspectMain(_ id: String, store: BoardStore, filter: Bool = false) {
        if filter { mainFilter = .main(id) }
        inspectorMode = .main
        selectedTaskID = nil
        pendingDetailAction = nil
        inspectedMainID = id
        inspectorVisible = true
        store.loadMainTimeline(id: id)
    }

    func exitInspector(store: BoardStore) {
        guard !inlineFormActive else { return }
        if case .archivedStage(_, let id) = inspectorMode {
            inspectMain(id, store: store)
        } else {
            inspectorVisible = false
        }
    }
}

// MARK: - 原生一体化顶栏子视图（托管于 MainWindowController 的 NSToolbar）

struct KanbanToolbarLeftView: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var filterState: KanbanFilterState

    private var zoneOptions: [String] {
        (store.snapshot?.zones ?? []).map(\.name)
    }

    private var hasMultipleZones: Bool {
        zoneOptions.count > 1
    }

    private var ownerMenuTitle: String {
        filterState.owner.isEmpty ? "全部责任方" : "责任方 · \(filterState.owner)"
    }

    private var zoneMenuTitle: String {
        filterState.zone.isEmpty ? "全部分区" : "分区 · \(filterState.zone)"
    }

    var body: some View {
        let badge = BoardLogic.badge(snapshot: store.snapshot, error: store.loadError, showTodoInBadge: true)
        HStack(spacing: 8) {
            Button {
                filterState.mainDrawerVisible.toggle()
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "sidebar.left")
                    Text("\(store.mainLines.filter { $0.info.isActive }.count)").monospacedDigit()
                }
                .frame(width: 48, height: 28)
                .foregroundColor(filterState.mainDrawerVisible ? Theme.accentPrimary : Theme.textSecondary)
                .background(RoundedRectangle(cornerRadius: 7).fill(filterState.mainDrawerVisible ? Theme.accentPrimarySoft : Theme.subtleBg))
            }
            .buttonStyle(.plain)
            .help("展开/收起长期主线抽屉 ⌘⇧L")
            .accessibilityLabel("切换长期主线抽屉")
            HStack(spacing: 7) {
                if !filterState.narrowToolbar {
                    AppIconBadge(size: 20)
                    Text("AgentBoard")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundColor(Theme.textPrimary)
                        .lineLimit(1)
                        .fixedSize()
                }
                toolbarSummary(badge)
            }

            Rectangle()
                .fill(Theme.hairline)
                .frame(width: 1, height: 16)
                .padding(.horizontal, 2)

            if hasMultipleZones {
                ToolbarFilterMenu(
                    title: zoneMenuTitle,
                    isFiltered: !filterState.zone.isEmpty,
                    options: [("全部分区", "")] + zoneOptions.map { ($0, $0) },
                    selection: $filterState.zone
                )
            }

            ToolbarFilterMenu(
                title: ownerMenuTitle,
                isFiltered: !filterState.owner.isEmpty,
                options: [
                    ("全部责任方", ""),
                    ("用户", "用户"),
                    ("Agent", "Agent"),
                    ("外部", "外部"),
                ],
                selection: $filterState.owner
            )
        }
        .frame(height: 30)
        .fixedSize()
    }

    /// 紧凑摘要胶囊：复用顶栏 5 态文案契约。
    @ViewBuilder
    private func toolbarSummary(_ badge: BadgeState) -> some View {
        let dotColor: Color? = {
            switch badge.color {
            case .orange: return Theme.accentReview
            case .red: return Theme.accentDanger
            case .normal: return Theme.accentPrimary
            case .gray: return nil
            }
        }()
        let tint: Color = {
            switch badge.color {
            case .orange: return Theme.accentReview
            case .red: return Theme.accentDanger
            case .gray: return Theme.textTertiary
            case .normal: return Theme.textSecondary
            }
        }()
        HStack(spacing: 5) {
            if let dotColor {
                Circle().fill(dotColor).frame(width: 6, height: 6)
            }
            Text(badge.text)
                .font(.system(size: 11, weight: .medium))
                .foregroundColor(tint)
                .lineLimit(1)
                .fixedSize()
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 3)
        .background(Capsule().fill(
            badge.color == .orange ? Theme.accentReviewSoft :
                (badge.color == .red ? Theme.accentDangerSoft : Theme.subtleBg)
        ))
        .fixedSize()
    }
}

struct KanbanToolbarSearchView: View {
    @ObservedObject var filterState: KanbanFilterState
    @FocusState private var searchFocused: Bool
    @SwiftUI.StateObject private var hover = HoverModel()

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 11.5, weight: .medium))
                .foregroundColor(searchFocused ? Theme.accentPrimary : Theme.textTertiary)
            TextField("搜索任务…", text: $filterState.query)
                .textFieldStyle(.plain)
                .font(.system(size: 12))
                .foregroundColor(Theme.textPrimary)
                .focused($searchFocused)
            if !filterState.query.isEmpty {
                Button {
                    filterState.query = ""
                    searchFocused = false
                    NSApp.keyWindow?.makeFirstResponder(nil)
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 11.5))
                        .foregroundColor(Theme.textTertiary)
                }
                .buttonStyle(.plain)
                .help("清除搜索（Esc）")
            } else if !searchFocused {
                Text("⌘F")
                    .font(.system(size: 9.5, weight: .medium, design: .monospaced))
                    .foregroundColor(Theme.textTertiary)
                    .padding(.horizontal, 4)
                    .padding(.vertical, 1.5)
                    .background(RoundedRectangle(cornerRadius: 4).fill(Theme.subtleBg))
                    .fixedSize()
            }
        }
        .padding(.horizontal, 9)
        .frame(width: filterState.narrowToolbar ? 165 : 210, height: 28)
        .background(RoundedRectangle(cornerRadius: 7).fill(Theme.cardBg))
        .overlay(
            RoundedRectangle(cornerRadius: 7).stroke(
                searchFocused ? Theme.accentPrimary.opacity(0.65) : (hover.isHovered ? Theme.strongBorder : Theme.hairline),
                lineWidth: searchFocused ? 1.5 : 1
            )
        )
        .onHover { hover.isHovered = $0 }
        .onChange(of: searchFocused) { _, focused in
            filterState.isSearchFocused = focused
        }
        .onChange(of: filterState.focusSearchTrigger) { _, _ in
            searchFocused = true
        }
        .onExitCommand {
            filterState.query = ""
            searchFocused = false
            NSApp.keyWindow?.makeFirstResponder(nil)
        }
        .help("按编号、主线、标题、平台、目标或下一步搜索（⌘F）")
    }
}

struct KanbanToolbarRightView: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var filterState: KanbanFilterState
    @ObservedObject var loginItem: LoginItemManager
    var onNewTask: () -> Void
    var onCopyMCPConfig: () -> Void
    @SwiftUI.StateObject private var moreHover = HoverModel()

    var body: some View {
        HStack(spacing: 6) {
            ToolbarIconButton(
                systemImage: "clock.arrow.circlepath",
                helpText: "历史归档（⌘⇧A）"
            ) {
                filterState.archiveVisible = true
            }

            ToolbarIconButton(
                systemImage: "arrow.clockwise",
                helpText: "刷新（⌘R）",
                isDisabled: store.isBusy
            ) {
                store.refresh(source: "window-button")
            }

            Menu {
                Button("新建执行任务卡…") { onNewTask() }
                Button("新建长期主线…") { filterState.mainEditorMode = .create }
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "plus")
                    Text("新建")
                    Image(systemName: "chevron.down").font(.system(size: 9))
                }
                .font(.system(size: 12, weight: .semibold))
                .foregroundColor(.white).padding(.horizontal, 9).frame(height: 28)
                .background(RoundedRectangle(cornerRadius: 7).fill(Theme.accentPrimary))
            }
            .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
            .help("新建任务（⌘N）或长期主线")

            Menu {
                Toggle("顶栏显示「待开始」计数", isOn: $store.showTodoInBadge)
                Button("复制通用 MCP 配置") { onCopyMCPConfig() }
                Divider()
                Button("打开配置文件") { store.openConfigFile() }
                Button("打开数据目录") { store.openDataDir() }
                Divider()
                loginItemToggle
            } label: {
                Image(systemName: "ellipsis")
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundColor(moreHover.isHovered ? Theme.textPrimary : Theme.textSecondary)
                    .frame(width: 28, height: 28)
                    .background(
                        RoundedRectangle(cornerRadius: 7)
                            .fill(moreHover.isHovered ? Theme.subtleBg : Color.clear)
                    )
                    .contentShape(RoundedRectangle(cornerRadius: 7))
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .fixedSize()
            .onHover { moreHover.isHovered = $0 }
            .help("更多操作（MCP 配置 / 配置文件 / 数据目录 / 开机自启）")

            ToolbarIconButton(
                systemImage: "sidebar.right",
                helpText: filterState.inspectorVisible ? "收起详情侧栏" : "展开详情侧栏",
                isActive: filterState.inspectorVisible
            ) {
                filterState.inspectorVisible.toggle()
                if filterState.inspectorVisible, filterState.inspectorMode == .main, let id = filterState.inspectedMainID {
                    store.loadMainTimeline(id: id)
                }
            }
        }
        .frame(height: 30)
        .fixedSize()
    }

    /// 开机自启开关项：已开启时带勾选图标，点击切换并给出提示。
    private var loginItemToggle: some View {
        Button {
            loginItem.toggle(store: store)
        } label: {
            if loginItem.isEnabled {
                Label("开机自动启动", systemImage: "checkmark")
            } else {
                Text("开机自动启动")
            }
        }
    }
}

/// 工作区响应式布局度量：与原型断点对齐（<1120 -> 274pt，<1320 -> 304pt，>=1320 -> 340pt），
/// 确保 960pt 最小宽下四列看板与右侧详情同屏完整展示、无裁切。
struct WorkspaceLayoutMetrics {
    static let drawerWidth: CGFloat = 224
    let totalWidth: CGFloat
    let totalHeight: CGFloat
    let inspectorWidth: CGFloat
    let inspectorCompact: Bool
    let boardWidth: CGFloat
    let boardCompact: Bool
    let canvasPadding: CGFloat
    let columnSpacing: CGFloat
    let columnInnerPadding: CGFloat
    let columnWidth: CGFloat
    let columnHeight: CGFloat
    let needsHorizontalScroll: Bool

    init(totalWidth: CGFloat, totalHeight: CGFloat, drawerVisible: Bool, inspectorVisible: Bool, columnCount: Int) {
        let safeW = max(0, totalWidth)
        let safeH = max(0, totalHeight)
        self.totalWidth = safeW
        self.totalHeight = safeH

        let inspW: CGFloat
        if safeW < 1120 {
            inspW = 274
        } else if safeW < 1320 {
            inspW = 304
        } else {
            inspW = 340
        }
        self.inspectorWidth = inspW
        self.inspectorCompact = inspW <= 280

        let bW = max(0, safeW - (drawerVisible ? Self.drawerWidth + 1 : 0) - (inspectorVisible ? inspW + 1 : 0))
        self.boardWidth = bW

        let compact = bW < 840
        self.boardCompact = compact

        let pad: CGFloat = compact ? 10 : 14
        let gap: CGFloat = compact ? 8 : 12
        let innerPad: CGFloat = compact ? 8 : 10
        self.canvasPadding = pad
        self.columnSpacing = gap
        self.columnInnerPadding = innerPad

        let count = max(1, columnCount)
        let usable = bW - pad * 2 - gap * CGFloat(count - 1)
        let idealW = floor(usable / CGFloat(count))
        let minColW: CGFloat = 136
        self.columnWidth = max(minColW, idealW)
        self.needsHorizontalScroll = idealW < minColW
        self.columnHeight = max(120, safeH - pad * 2)
    }
}

struct KanbanBoardView: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var filterState: KanbanFilterState

    let onNewSubtask: (MainLineInfo) -> Void

    private var filteredMain: MainLineSummary? {
        guard case .main(let id) = filterState.mainFilter else { return nil }
        return store.mainLines.first { $0.id == id }
    }

    private var allTasks: [TaskItem] {
        store.snapshot?.tasks ?? []
    }

    private var filteredTasks: [TaskItem] {
        BoardLogic.filter(allTasks, zone: filterState.zone, owner: filterState.owner, mainFilter: filterState.mainFilter, query: filterState.query)
    }

    private var columns: [KanbanColumn] {
        BoardLogic.kanbanColumns(filteredTasks)
    }

    private var isFiltering: Bool {
        !filterState.zone.isEmpty || !filterState.owner.isEmpty ||
            !filterState.query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var selectedTask: TaskItem? {
        guard let id = filterState.selectedTaskID else { return nil }
        return allTasks.first(where: { $0.id == id })
    }

    private var isSelectedHiddenByFilter: Bool {
        guard let id = filterState.selectedTaskID else { return false }
        return allTasks.contains(where: { $0.id == id }) && !filteredTasks.contains(where: { $0.id == id })
    }

    private func resetFilters() {
        filterState.zone = ""
        filterState.owner = ""
        filterState.mainFilter = .all
        filterState.query = ""
    }

    private var zoneOptions: [String] {
        (store.snapshot?.zones ?? []).map(\.name)
    }

    private var hasMultipleZones: Bool {
        zoneOptions.count > 1
    }

    private var taskIDList: [String] {
        allTasks.map(\.id)
    }

    var body: some View {
        ZStack(alignment: .bottom) {
            VStack(spacing: 0) {
                Divider().overlay(Theme.hairline)
                errorBanners
                GeometryReader { proxy in
                    let metrics = layout(proxy.size)
                    HStack(spacing: 0) {
                        if filterState.mainDrawerVisible {
                            MainDrawerView(store: store, state: filterState)
                                .frame(width: WorkspaceLayoutMetrics.drawerWidth)
                            Divider().overlay(Theme.hairline)
                        }
                        VStack(spacing: 0) {
                            if filterState.mainFilter != .all {
                                MainContextStrip(store: store, state: filterState, main: filteredMain, onNew: onNewSubtask)
                            }
                            GeometryReader { canvas in
                                boardColumns(metrics: layout(CGSize(width: metrics.totalWidth, height: canvas.size.height)))
                                    .frame(width: canvas.size.width, height: canvas.size.height, alignment: .topLeading)
                            }
                        }
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        if filterState.inspectorVisible {
                            Divider().overlay(Theme.hairline)
                            inspectorPane(compact: metrics.inspectorCompact)
                                .frame(width: metrics.inspectorWidth, height: metrics.totalHeight)
                        }
                    }
                    .frame(width: metrics.totalWidth, height: metrics.totalHeight, alignment: .topLeading)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }

            if let notice = store.actionNotice, !notice.isEmpty {
                floatingToast(text: notice)
                    .padding(.bottom, 18)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
            }
        }
        .animation(.easeOut(duration: 0.2), value: store.actionNotice)
        .frame(minWidth: 960, minHeight: 540)
        .sheet(item: $filterState.mainEditorMode) { mode in
            MainLineEditorSheet(store: store, state: filterState, mode: mode)
        }
        .sheet(isPresented: $filterState.archiveVisible) {
            ArchiveBrowserView(store: store) {
                filterState.archiveVisible = false
            }
        }
        .background(Theme.windowBg)
        .onAppear {
            filterState.knownTaskIDs = Set(taskIDList)
        }
        .onChange(of: zoneOptions) { _, options in
            if !filterState.zone.isEmpty && (options.count <= 1 || !options.contains(filterState.zone)) {
                filterState.zone = ""
            }
        }
        .onChange(of: taskIDList) { _, newIDs in
            let newSet = Set(newIDs)
            if filterState.inspectorMode == .task, let sel = filterState.selectedTaskID,
               filterState.knownTaskIDs.contains(sel),
               !newSet.contains(sel) {
                // 选中卡已在本地或外部归档/作废：清理选中与右键触发的待处理动作，
                // 并自动收起右侧空白栏，且不让搜索框抢焦。
                filterState.selectedTaskID = nil
                filterState.pendingDetailAction = nil
                filterState.inspectorVisible = false
                clearWindowFocusIfNotSearching()
            }
            filterState.knownTaskIDs = newSet
        }
    }

    private func layout(_ size: CGSize) -> WorkspaceLayoutMetrics {
        WorkspaceLayoutMetrics(totalWidth: size.width, totalHeight: size.height, drawerVisible: filterState.mainDrawerVisible,
                               inspectorVisible: filterState.inspectorVisible, columnCount: 4)
    }

    private func clearWindowFocusIfNotSearching() {
        DispatchQueue.main.async {
            guard !filterState.isSearchFocused else { return }
            NSApp.keyWindow?.makeFirstResponder(nil)
        }
    }

    // MARK: - 错误横幅（仅持续异常占位；普通成功提示走底部浮层 Toast，不挤压画布）

    @ViewBuilder
    private var errorBanners: some View {
        if let err = store.loadError {
            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Image(systemName: "exclamationmark.triangle.fill").font(.caption).foregroundColor(Theme.accentDanger)
                    Text("看板异常：\(err.message)（\(err.code)）\(store.snapshot != nil ? " · 当前显示缓存，可能过期" : "")")
                        .font(.callout).foregroundColor(Theme.textPrimary)
                    Spacer()
                    smallButton("重试") { store.refresh(source: "window-retry") }
                    smallButton("打开配置文件") { store.openConfigFile() }
                    smallButton("打开数据目录") { store.openDataDir() }
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
            .background(Theme.accentDangerSoft)
            Divider().overlay(Theme.hairline)
        }
        if let err = store.actionError {
            inlineErrorFeedback(text: err.displayText)
            Divider().overlay(Theme.hairline)
        }
    }

    private func smallButton(_ title: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 11, weight: .medium))
                .foregroundColor(Theme.textPrimary)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(RoundedRectangle(cornerRadius: 6).fill(Theme.cardBg))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.hairline, lineWidth: 1))
        }
        .buttonStyle(.plain)
    }

    private func inlineErrorFeedback(text: String) -> some View {
        HStack(spacing: 6) {
            Image(systemName: "exclamationmark.triangle.fill").font(.caption).foregroundColor(Theme.accentDanger)
            Text(text).font(.caption).foregroundColor(Theme.accentDanger).textSelection(.enabled)
            Spacer()
            Button {
                store.clearFeedback()
            } label: {
                Image(systemName: "xmark").font(.system(size: 8, weight: .semibold)).foregroundColor(Theme.accentDanger.opacity(0.8))
                    .padding(4)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 6)
        .background(Theme.accentDangerSoft)
    }

    /// 底部轻浮层 Toast：自动淡出，不推动主画布与侧栏高度。
    private func floatingToast(text: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "checkmark.circle.fill")
                .font(.system(size: 13))
                .foregroundColor(Theme.accentSuccess)
            Text(text)
                .font(.system(size: 12, weight: .medium))
                .foregroundColor(Theme.textPrimary)
                .lineLimit(2)
            Button {
                store.clearFeedback()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 9, weight: .semibold))
                    .foregroundColor(Theme.textTertiary)
                    .padding(4)
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
        }
        .padding(.leading, 12)
        .padding(.trailing, 8)
        .padding(.vertical, 7)
        .background(Capsule().fill(Theme.cardBg))
        .overlay(Capsule().stroke(Theme.strongBorder, lineWidth: 1))
        .shadow(color: Color.black.opacity(0.12), radius: 10, x: 0, y: 4)
    }

    // MARK: - 四列泳道画布

    @ViewBuilder
    private func boardColumns(metrics: WorkspaceLayoutMetrics) -> some View {
        if store.snapshot == nil && store.loadError == nil {
            VStack(spacing: 8) {
                ProgressView()
                Text("正在加载看板…").font(.callout).foregroundColor(Theme.textSecondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if store.snapshot == nil && store.loadError != nil {
            VStack(spacing: 8) {
                Image(systemName: "exclamationmark.triangle.fill").font(.largeTitle).foregroundColor(Theme.accentDanger)
                Text("无法加载任务数据，请检查上方错误提示").font(.callout).foregroundColor(Theme.textSecondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if let main = filteredMain, main.liveCount == 0 {
            VStack(spacing: 10) {
                Image(systemName: "checkmark.circle").font(.largeTitle).foregroundColor(Theme.accentSuccess)
                Text("暂无活跃子卡 · 已完成 \(main.doneCount) 个阶段").foregroundColor(Theme.textSecondary)
                if main.info.isActive {
                    Button("+ 新建下一步子卡") { onNewSubtask(main.info) }.buttonStyle(.borderedProminent)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if !allTasks.isEmpty && filteredTasks.isEmpty && isFiltering {
            VStack(spacing: 10) {
                Image(systemName: "line.3.horizontal.decrease.circle").font(.largeTitle).foregroundColor(Theme.textSecondary)
                Text("没有匹配当前筛选条件的任务").font(.callout).foregroundColor(Theme.textSecondary)
                Button("清除筛选") { resetFilters() }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            Group {
                if metrics.needsHorizontalScroll {
                    ScrollView(.horizontal, showsIndicators: true) {
                        columnsRow(metrics: metrics)
                    }
                } else {
                    columnsRow(metrics: metrics)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .onExitCommand {
                // 焦点不在任何输入框 / 内联表单时按 Esc：收起右侧 Inspector。
                filterState.exitInspector(store: store)
            }
        }
    }

    private func columnsRow(metrics: WorkspaceLayoutMetrics) -> some View {
        HStack(alignment: .top, spacing: metrics.columnSpacing) {
            ForEach(columns, id: \.status) { col in
                columnView(col, metrics: metrics)
            }
        }
        .padding(metrics.canvasPadding)
    }

    private func columnView(_ col: KanbanColumn, metrics: WorkspaceLayoutMetrics) -> some View {
        let isReview = col.status == BoardStatus.review
        // 仅在「待验收」确有任务时启用暖橙高亮；为 0 时退回中性灰，避免空列抢走视觉焦点。
        let highlightReview = isReview && !col.tasks.isEmpty
        return VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 5) {
                if highlightReview {
                    Circle().fill(Theme.accentReview).frame(width: 8, height: 8)
                }
                Text(col.title)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundColor(highlightReview ? Theme.accentReview : Theme.textSecondary)
                    .lineLimit(1)
                    .fixedSize()
                Spacer(minLength: 4)
                Text("\(col.tasks.count)")
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundColor(highlightReview ? Theme.accentReview : Theme.textSecondary)
                    .fixedSize()
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(Capsule().fill(highlightReview ? Theme.accentReviewSoft : Theme.subtleBg))
            }
            .padding(.horizontal, 2)

            ScrollView(.vertical, showsIndicators: true) {
                LazyVStack(alignment: .leading, spacing: metrics.boardCompact ? 7 : 8) {
                    if col.tasks.isEmpty {
                        Text("空")
                            .font(.system(size: 11))
                            .foregroundColor(Theme.textTertiary)
                            .frame(maxWidth: .infinity, alignment: .center)
                            .padding(.vertical, 20)
                    } else {
                        ForEach(col.tasks) { task in
                            KanbanCardView(
                                task: task,
                                store: store,
                                hasMultipleZones: hasMultipleZones,
                                isSelected: filterState.selectedTaskID == task.id,
                                compact: metrics.boardCompact,
                                onTap: { filterState.selectTask(task.id) },
                                onMain: { filterState.inspectMain(task.mainId, store: store) },
                                onFormAction: { action in
                                    filterState.selectTask(task.id)
                                    filterState.pendingDetailAction = action
                                }
                            )
                        }
                    }
                }
                .padding(.bottom, 8)
            }
        }
        .padding(metrics.columnInnerPadding)
        .frame(width: metrics.columnWidth, height: metrics.columnHeight, alignment: .top)
        .background(
            RoundedRectangle(cornerRadius: 10)
                .fill(highlightReview ? Theme.reviewColumnBg : Theme.columnBg)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 10)
                .stroke(highlightReview ? Theme.reviewBorder : Theme.hairline, lineWidth: 1)
        )
    }

    // MARK: - 右侧详情 Inspector（响应式 274/304/340pt，默认收起，点卡展开，归档自动收起）

    @ViewBuilder
    private func inspectorPane(compact: Bool) -> some View {
        switch filterState.inspectorMode {
        case .task:
            taskPane(compact: compact)
        case .main:
            MainDetailView(store: store, state: filterState, onNew: onNewSubtask)
        case .archivedStage(let task, let id):
            VStack(spacing: 0) {
                HStack {
                    Button("← 返回主线阶段链") { filterState.inspectMain(id, store: store) }
                    Spacer()
                    Button { filterState.inspectorVisible = false } label: { Image(systemName: "xmark") }
                }
                .buttonStyle(.plain).font(.caption).padding(.horizontal, 12).frame(height: 32)
                Divider()
                TaskDetailView(store: store, task: task, isCompact: compact, isReadOnlyArchive: true,
                               onCloseInspector: { filterState.inspectMain(id, store: store) })
            }
            .onExitCommand { filterState.inspectMain(id, store: store) }
        }
    }

    @ViewBuilder
    private func taskPane(compact: Bool) -> some View {
        if let task = selectedTask {
            VStack(spacing: 0) {
                if isSelectedHiddenByFilter {
                    HStack(spacing: 6) {
                        Image(systemName: "eye.slash").font(.caption).foregroundColor(Theme.accentReview)
                        Text("当前选中任务不在筛选结果中")
                            .font(.caption)
                            .foregroundColor(Theme.accentReview)
                            .lineLimit(2)
                        Spacer(minLength: 4)
                        Button("清除筛选") { resetFilters() }
                            .font(.caption)
                            .buttonStyle(.borderless)
                            .fixedSize()
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(Theme.accentReviewSoft)
                    Divider().overlay(Theme.hairline)
                }
                TaskDetailView(
                    store: store,
                    task: task,
                    isCompact: compact,
                    filterState: filterState,
                    onCloseInspector: { filterState.inspectorVisible = false },
                    onTaskArchived: {
                        filterState.selectedTaskID = nil
                        filterState.inspectorVisible = false
                        clearWindowFocusIfNotSearching()
                    },
                    onInlineFormActiveChange: { filterState.inlineFormActive = $0 }
                )
            }
        } else {
            VStack(spacing: 10) {
                Image(systemName: "sidebar.right")
                    .font(.largeTitle)
                    .foregroundColor(Theme.textTertiary.opacity(0.5))
                Text("选择一张任务卡查看详情")
                    .font(.callout)
                    .foregroundColor(Theme.textSecondary)
                Text("可查看验收清单、产物、记录，并执行开工、提交、验收、打回、暂停、恢复或作废。")
                    .font(.caption)
                    .foregroundColor(Theme.textSecondary)
                    .multilineTextAlignment(.center)
                    .padding(.horizontal, 24)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Theme.windowBg)
            .onExitCommand {
                filterState.exitInspector(store: store)
            }
        }
    }
}

/// 待验收卡始终显示一行摘要，待开始与进行中卡只在非紧凑布局显示下一步。
/// 带悬停边框与阴影抬升反馈，并按当前状态提供严格对齐 Go 状态机的右键菜单。
private struct KanbanCardView: View {
    let task: TaskItem
    @ObservedObject var store: BoardStore
    let hasMultipleZones: Bool
    let isSelected: Bool
    let compact: Bool
    let onTap: () -> Void
    let onMain: () -> Void
    /// 右键菜单动作：选中该卡并展开 Inspector，由 TaskDetailView 消费展开对应内联表单。
    let onFormAction: (DetailActionDraft.ActiveForm) -> Void
    @SwiftUI.StateObject private var hover = HoverModel()

    private var isActiveStatus: Bool {
        task.status == BoardStatus.todo || task.status == BoardStatus.doing || task.status == BoardStatus.review
    }

    var body: some View {
        let isReview = task.status == BoardStatus.review
        VStack(alignment: .leading, spacing: compact ? 6 : 7) {
            HStack(spacing: 4) {
                Text(task.id)
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundColor(Theme.textTertiary)
                    .fixedSize()
                if hasMultipleZones {
                    Text(task.zone)
                        .font(.system(size: 9))
                        .foregroundColor(Theme.textSecondary)
                        .lineLimit(1)
                        .truncationMode(.tail)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(Capsule().fill(Theme.subtleBg))
                        .frame(maxWidth: compact ? 48 : 64, alignment: .leading)
                }
                Spacer(minLength: 4)
                if !task.artifacts.isEmpty {
                    Image(systemName: "paperclip").font(.system(size: 10)).foregroundColor(Theme.textTertiary)
                }
                Text("\(task.progressDone)/\(task.progressTotal)")
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundColor(progressTint)
                    .fixedSize()
            }
            Text(task.title)
                .font(.system(size: compact ? 12.5 : 13, weight: .medium))
                .foregroundColor(Theme.textPrimary)
                .lineLimit(2)
                .multilineTextAlignment(.leading)
            TaskProgressBar(done: task.progressDone, total: task.progressTotal)
            if !task.mainTitle.isEmpty {
                Button(action: onMain) {
                    Text("↳ \(task.mainTitle)").font(.system(size: 10.5))
                        .foregroundColor(Theme.textSecondary).lineLimit(1)
                        .padding(.horizontal, 5).padding(.vertical, 2)
                        .background(RoundedRectangle(cornerRadius: 4).fill(Theme.subtleBg))
                }.buttonStyle(.plain).help("查看主线阶段链")
            }
            if !task.next.isEmpty && (isReview || (!compact && isActiveStatus)) {
                Text(task.next)
                    .font(.system(size: 10.5))
                    .foregroundColor(Theme.textSecondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .help(task.next)
            }
            HStack(spacing: 4) {
                Text(task.platform.isEmpty ? task.owner : task.platform)
                    .font(.system(size: 10))
                    .foregroundColor(Theme.textSecondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Spacer(minLength: 4)
                Text(cardDate(task.updated))
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundColor(Theme.textTertiary)
                    .fixedSize()
            }
        }
        .padding(.horizontal, compact ? 9 : 10)
        .padding(.vertical, compact ? 8 : 10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            ZStack(alignment: .leading) {
                RoundedRectangle(cornerRadius: 8).fill(Theme.cardBg)
                if isReview {
                    UnevenRoundedRectangle(topLeadingRadius: 8, bottomLeadingRadius: 8)
                        .fill(Theme.accentReview)
                        .frame(width: 3)
                }
            }
        )
        .overlay(
            RoundedRectangle(cornerRadius: 8).stroke(
                isSelected ? Theme.accentPrimary : (hover.isHovered ? Theme.strongBorder : Theme.hairline),
                lineWidth: isSelected ? 2 : 1
            )
        )
        .shadow(
            color: isSelected ? Theme.accentPrimary.opacity(0.16) : Color.black.opacity(hover.isHovered ? 0.09 : 0.05),
            radius: isSelected ? 3 : (hover.isHovered ? 3 : 1.5),
            x: 0,
            y: 1
        )
        .contentShape(RoundedRectangle(cornerRadius: 8))
        .animation(.easeOut(duration: 0.12), value: hover.isHovered)
        .onHover { hover.isHovered = $0 }
        .onTapGesture(perform: onTap)
        .contextMenu {
            contextMenuItems
        }
    }

    // MARK: - 右键菜单（严格对齐 Go 状态机；已暂停只露恢复，绝不露作废）

    @ViewBuilder
    private var contextMenuItems: some View {
        Button("查看详情") {
            onTap()
        }
        if isActiveStatus {
            Button("编辑任务…") {
                onFormAction(.edit)
            }
        }
        Button("复制任务书") {
            store.copyBrief(task)
        }
        if !task.artifacts.isEmpty {
            Button("打开第一个产物") {
                store.openArtifact(task: task)
            }
        }
        Divider()
        switch task.status {
        case BoardStatus.todo:
            Button("开工 / 分派…") { onFormAction(.start) }
            Button("暂停任务…") { onFormAction(.pause) }
            Button("作废任务…") { onFormAction(.void) }
        case BoardStatus.doing:
            Button("提交待验收…") { onFormAction(.submit) }
            Button("暂停任务…") { onFormAction(.pause) }
            Button("作废任务…") { onFormAction(.void) }
        case BoardStatus.review:
            Button("验收通过…") { onFormAction(.accept) }
            Button("打回重做…") { onFormAction(.reject) }
            Button("暂停任务…") { onFormAction(.pause) }
            Button("作废任务…") { onFormAction(.void) }
        case BoardStatus.paused:
            Button("恢复到进行中") {
                store.resumeTask(task: task)
            }
        default:
            EmptyView()
        }
    }

    private var progressTint: Color {
        if task.progressTotal > 0 && task.progressDone >= task.progressTotal { return Theme.accentSuccess }
        return Theme.textSecondary
    }

    /// 更新时间取 MM-dd 展示（与原型一致），异常时回退原文。
    private func cardDate(_ updated: String) -> String {
        guard updated.count >= 10 else { return updated }
        let dash = updated.index(updated.startIndex, offsetBy: 4)
        guard updated[dash] == "-" else { return updated }
        return String(updated.dropFirst(5).prefix(5))
    }
}
