import SwiftUI
import AppKit

// 内联验收 / 打回草稿：全部状态收在 ObservableObject，View 不持有任何宏展开的本地状态。
@MainActor
final class InlineActionDraft: ObservableObject {
    @Published var acceptingTaskID: String?
    @Published var rejectingTaskID: String?
    @Published var rejectReason: String = ""
    @Published var copyAfterReject: Bool = true

    @Published var followUp = FollowUpDraft()
    var isEditing: Bool { acceptingTaskID != nil || rejectingTaskID != nil }

    func beginAccept(_ task: TaskItem) {
        followUp = FollowUpDraft(owner: task.owner.isEmpty ? "用户" : task.owner)
        rejectingTaskID = nil
        acceptingTaskID = task.id
    }

    func beginReject(_ id: String) {
        acceptingTaskID = nil
        rejectingTaskID = id
        rejectReason = ""
        copyAfterReject = true
    }

    func cancel() {
        followUp = FollowUpDraft()
        acceptingTaskID = nil
        rejectingTaskID = nil
        rejectReason = ""
    }
}

// 顶栏 Popover 主视图：宽 380pt、高度内容自适应；待验收卡带 3pt 暖琥珀橙左缘条，
// 全部动作走原生语义按钮（彻底淘汰 [开]/[复]/[收]/[退] 方括号），低频操作收进 ··· 原生 Menu。
struct PopoverView: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var draft: InlineActionDraft
    @ObservedObject var loginItem: LoginItemManager
    var onNewTask: () -> Void
    var onOpenMainWindow: () -> Void
    var onSelectTask: (String) -> Void
    var onCopyMCPConfig: () -> Void
    var onQuit: () -> Void

    private var activeTasks: [TaskItem] {
        (store.snapshot?.tasks ?? []).filter { $0.status != BoardStatus.paused }
    }

    private var reviewCount: Int {
        activeTasks.filter { $0.status == BoardStatus.review }.count
    }

    private var hasTasks: Bool {
        !activeTasks.isEmpty
    }

    var body: some View {
        VStack(spacing: 0) {
            header
                .frame(height: 40)
            Divider().overlay(Theme.hairline)
            if let err = store.loadError {
                errorBanner(err)
            }
            if let notice = store.actionNotice, !notice.isEmpty {
                feedbackBanner(text: notice, icon: "checkmark.circle.fill", tint: Theme.accentSuccess)
            }
            if let err = store.actionError {
                feedbackBanner(text: err.displayText, icon: "exclamationmark.triangle.fill", tint: Theme.accentDanger)
            }
            if store.snapshot == nil && store.loadError == nil {
                loadingState
            } else if hasTasks {
                taskList
            } else {
                emptyState
            }
            Divider().overlay(Theme.hairline)
            footer
                .frame(height: 36)
        }
        .frame(width: StatusBarController.popoverWidth)
        .frame(maxHeight: 520)
        .background(.ultraThinMaterial)
        .onChange(of: activeTasks) { previous, current in
            guard let id = draft.acceptingTaskID ?? draft.rejectingTaskID else { return }
            let before = previous.first { $0.id == id }
            let after = current.first { $0.id == id }
            if after?.status != BoardStatus.review || before?.sha256 != after?.sha256 { draft.cancel() }
        }
    }

    // MARK: - 顶部 40pt 轻标题栏

    private var header: some View {
        HStack(spacing: 8) {
            headerStatus
            Spacer()
            iconButton("arrow.clockwise", help: "刷新", disabled: store.isBusy) {
                store.refresh(source: "popover-button")
            }
            iconButton("rectangle.grid.2x2", help: "打开四列看板 ⌘0", disabled: false) {
                onOpenMainWindow()
            }
        }
        .padding(.horizontal, 14)
    }

    @ViewBuilder
    private var headerStatus: some View {
        if store.loadError != nil {
            HStack(spacing: 6) {
                Circle().fill(Theme.accentDanger).frame(width: 7, height: 7)
                Text("看板异常").font(.system(size: 13, weight: .semibold)).foregroundColor(Theme.accentDanger)
            }
        } else if !hasTasks {
            HStack(spacing: 6) {
                Circle().fill(Theme.accentSuccess).frame(width: 7, height: 7)
                Text("全部清零").font(.system(size: 13, weight: .semibold)).foregroundColor(Theme.textPrimary)
            }
        } else {
            headerCapsule
        }
    }

    @ViewBuilder
    private var headerCapsule: some View {
        let hasReview = reviewCount > 0
        let text = BoardLogic.badge(snapshot: store.snapshot, error: store.loadError, showTodoInBadge: true).text
        let tint: Color = hasReview ? Theme.accentReview : Theme.accentPrimary
        HStack(spacing: 6) {
            Circle().fill(tint).frame(width: 6, height: 6)
            Text(text)
                .font(.system(size: 11, weight: .medium))
                .foregroundColor(hasReview ? Theme.accentReview : Theme.textSecondary)
        }
        .padding(.horizontal, 9)
        .padding(.vertical, 4)
        .background(Capsule().fill(hasReview ? Theme.accentReviewSoft : Theme.subtleBg))
    }

    private func iconButton(_ symbol: String, help: String, disabled: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 12, weight: .medium))
                .foregroundColor(Theme.textSecondary)
                .frame(width: 24, height: 24)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .help(help)
    }

    // MARK: - 顶部固定反馈区（不放进滚动区）

    private func feedbackBanner(text: String, icon: String, tint: Color) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: icon).font(.caption).foregroundColor(tint)
            Text(text).font(.caption).foregroundColor(tint).textSelection(.enabled)
                .lineLimit(2)
            Spacer(minLength: 4)
            Button {
                store.clearFeedback()
            } label: {
                Image(systemName: "xmark").font(.system(size: 8, weight: .semibold)).foregroundColor(tint.opacity(0.8))
                    .padding(3)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 7)
        .background(RoundedRectangle(cornerRadius: 6).fill(tint.opacity(0.10)))
        .padding(.horizontal, 12)
        .padding(.top, 8)
    }

    private func errorBanner(_ err: AppError) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .top, spacing: 6) {
                Image(systemName: "exclamationmark.triangle.fill").font(.caption).foregroundColor(Theme.accentDanger)
                VStack(alignment: .leading, spacing: 2) {
                    Text("看板异常：\(err.message)\(store.snapshot != nil ? "（下方为缓存，可能过期）" : "")")
                        .font(.caption).foregroundColor(Theme.textPrimary).lineLimit(2)
                    Text("错误码：\(err.code)").font(.system(size: 9, design: .monospaced)).foregroundColor(Theme.textTertiary)
                }
                Spacer(minLength: 0)
            }
            HStack(spacing: 6) {
                chipButton("重试") { store.refresh(source: "retry") }
                chipButton("打开配置") { store.openConfigFile() }
                chipButton("打开目录") { store.openDataDir() }
            }
        }
        .padding(10)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.accentDangerSoft))
        .padding(.horizontal, 12)
        .padding(.top, 8)
    }

    /// 错误卡里的小按钮：卡片白底 + 发丝描边。
    private func chipButton(_ title: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 10, weight: .medium))
                .foregroundColor(Theme.textPrimary)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(RoundedRectangle(cornerRadius: 6).fill(Theme.cardBg))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.hairline, lineWidth: 1))
        }
        .buttonStyle(.plain)
    }

    // MARK: - 正文区

    private var taskList: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                if let snap = store.snapshot {
                    let groups = BoardLogic.popoverGroups(snap.tasks)
                    ForEach(groups, id: \.title) { group in
                        VStack(alignment: .leading, spacing: 8) {
                            groupHeader(title: group.title, count: group.tasks.count)
                            ForEach(group.tasks) { task in
                                taskCard(task)
                            }
                        }
                    }
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 12)
        }
        .frame(maxHeight: 396)
    }

    /// 分节标题：待验收组带 6pt 暖橙圆点 + 橙字，其余组保持次级灰。
    private func groupHeader(title: String, count: Int) -> some View {
        let statusName = title.prefix(while: { $0 != "（" })
        let isReview = statusName == BoardStatus.review
        return HStack(spacing: 6) {
            if isReview {
                Circle().fill(Theme.accentReview).frame(width: 6, height: 6)
            }
            Text("\(statusName) · \(count)")
                .font(.system(size: 11, weight: .semibold))
                .foregroundColor(isReview ? Theme.accentReview : Theme.textSecondary)
        }
    }

    /// 加载态：快照尚未返回时的紧凑占位，绝不误显「已清零」空态。
    private var loadingState: some View {
        VStack(spacing: 8) {
            ProgressView()
            Text("正在加载看板…")
                .font(.system(size: 12))
                .foregroundColor(Theme.textSecondary)
        }
        .frame(maxWidth: .infinity, alignment: .center)
        .padding(.vertical, 60)
    }

    /// 空态：柔和图标 + 邀请行动主按钮，彻底告别空洞白板。
    private var emptyState: some View {
        VStack(spacing: 8) {
            ZStack {
                Circle().fill(Theme.accentSuccessSoft).frame(width: 56, height: 56)
                Image(systemName: "checkmark.circle")
                    .font(.system(size: 32, weight: .medium))
                    .foregroundColor(Theme.accentSuccess)
            }
            .padding(.bottom, 2)
            Text("所有任务都已清零")
                .font(.system(size: 14, weight: .semibold))
                .foregroundColor(Theme.textPrimary)
            Text("新建一张卡，或在对话里让 Agent 顺手建卡")
                .font(.system(size: 11))
                .foregroundColor(Theme.textSecondary)
            Button(action: onNewTask) {
                Label("新建任务", systemImage: "plus")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundColor(.white)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 7)
                    .background(RoundedRectangle(cornerRadius: 6).fill(Theme.accentPrimary))
            }
            .buttonStyle(.plain)
            pausedHint
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .center)
        .padding(.horizontal, 20)
        .padding(.vertical, 14)
    }

    @ViewBuilder
    private var pausedHint: some View {
        if let snap = store.snapshot {
            let paused = snap.tasks.filter { $0.status == BoardStatus.paused }.count
            if paused > 0 {
                Button {
                    onOpenMainWindow()
                } label: {
                    Text("另有 \(paused) 个已暂停任务")
                        .font(.system(size: 11))
                        .foregroundColor(Theme.textSecondary)
                        .underline()
                }
                .buttonStyle(.plain)
            }
        }
    }

    // MARK: - 任务卡片

    private func ownerLabel(_ task: TaskItem) -> String {
        if !task.platform.isEmpty { return task.platform }
        return task.owner
    }

    @ViewBuilder
    private func taskCard(_ task: TaskItem) -> some View {
        let isReview = task.status == BoardStatus.review
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 6) {
                Text(task.id)
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundColor(Theme.textTertiary)
                Text(ownerLabel(task))
                    .font(.system(size: 10))
                    .foregroundColor(Theme.textSecondary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(Capsule().fill(Theme.subtleBg))
                Spacer()
                Text("\(task.progressDone)/\(task.progressTotal)")
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundColor(progressTint(task))
            }
            Text(task.title)
                .font(.system(size: 13, weight: .medium))
                .foregroundColor(Theme.textPrimary)
                .lineLimit(2)
                .multilineTextAlignment(.leading)
            TaskProgressBar(done: task.progressDone, total: task.progressTotal)
            if isReview {
                if !task.next.isEmpty {
                    Text(task.next)
                        .font(.system(size: 11))
                        .foregroundColor(Theme.textSecondary)
                        .lineLimit(1)
                        .truncationMode(.tail)
                        .help(task.next)
                }
                reviewActions(task)
            } else {
                plainFooter(task)
            }
            inlineForms(task, isReview: isReview)
        }
        .padding(10)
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
            RoundedRectangle(cornerRadius: 8).stroke(Theme.hairline, lineWidth: 1)
        )
        .shadow(color: Color.black.opacity(0.06), radius: 1.5, x: 0, y: 1)
        .contentShape(RoundedRectangle(cornerRadius: 8))
        .onTapGesture {
            guard draft.acceptingTaskID != task.id, draft.rejectingTaskID != task.id else { return }
            onSelectTask(task.id)
        }
    }

    private func progressTint(_ task: TaskItem) -> Color {
        if task.progressTotal > 0 && task.progressDone >= task.progressTotal { return Theme.accentSuccess }
        return Theme.textSecondary
    }

    /// 待验收动作行：原生语义按钮，彻底去掉方括号。
    private func reviewActions(_ task: TaskItem) -> some View {
        HStack(spacing: 6) {
            if !task.artifacts.isEmpty {
                Button {
                    store.openArtifact(task: task)
                } label: {
                    Label("打开产物", systemImage: "doc.text")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundColor(Theme.textSecondary)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(Capsule().fill(Theme.subtleBg))
                }
                .buttonStyle(.plain)
                .disabled(store.isBusy)
                .help("打开第一个产物")
            }
            Spacer()
            Button {
                draft.beginAccept(task)
            } label: {
                Label("通过", systemImage: "checkmark")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundColor(Theme.accentSuccess)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 4)
                    .background(Capsule().fill(Theme.accentSuccessSoft))
            }
            .buttonStyle(.plain)
            .disabled(store.isBusy)
            .help("验收通过并归档")

            Button {
                draft.beginReject(task.id)
            } label: {
                Label("打回", systemImage: "arrow.uturn.backward")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundColor(Theme.textSecondary)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 4)
                    .background(Capsule().fill(Theme.cardBg))
                    .overlay(Capsule().stroke(Theme.strongBorder, lineWidth: 1))
            }
            .buttonStyle(.plain)
            .disabled(store.isBusy)
            .help("填写原因打回重做")

            Button {
                store.copyBrief(task)
            } label: {
                Image(systemName: "doc.on.doc")
                    .font(.system(size: 11))
                    .foregroundColor(Theme.textSecondary)
                    .padding(4)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(store.isBusy)
            .help("复制任务书")
        }
    }

    /// 非待验收底行：下一步摘要 + 轻图标。
    private func plainFooter(_ task: TaskItem) -> some View {
        HStack(spacing: 6) {
            Text(task.next.isEmpty ? task.updated : "下一步：\(task.next)")
                .font(.system(size: 11))
                .foregroundColor(Theme.textSecondary)
                .lineLimit(1)
                .truncationMode(.tail)
            Spacer(minLength: 4)
            if !task.artifacts.isEmpty {
                Button {
                    store.openArtifact(task: task)
                } label: {
                    Image(systemName: "doc.text")
                        .font(.system(size: 11))
                        .foregroundColor(Theme.textTertiary)
                        .padding(3)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(store.isBusy)
                .help("打开第一个产物")
            }
            Button {
                store.copyBrief(task)
            } label: {
                Image(systemName: "doc.on.doc")
                    .font(.system(size: 11))
                    .foregroundColor(Theme.textTertiary)
                    .padding(3)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(store.isBusy)
            .help("复制任务书")
        }
    }

    /// 原地内联展开区（仅待验收卡）：验收确认条 / 打回原因表单，绝不另弹系统窗。
    @ViewBuilder
    private func inlineForms(_ task: TaskItem, isReview: Bool) -> some View {
        if isReview && draft.acceptingTaskID == task.id {
            VStack(alignment: .leading, spacing: 7) {
                FollowUpFields(draft: $draft.followUp, task: task, mains: [], compact: true)
                HStack(spacing: 8) {
                    Text("\(task.id) 将归档").font(.caption).foregroundColor(Theme.accentReview)
                    Spacer()
                    Button("取消") { draft.cancel() }
                    Button(draft.followUp.enabled ? "通过并建下一步" : "确认归档") {
                        store.acceptTask(id: task.id, sha: task.sha256, followUp: draft.followUp) { _ in
                            if draft.acceptingTaskID == task.id { draft.cancel() }
                        }
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(!draft.followUp.valid)
                }
                .controlSize(.small)
            }
            .disabled(store.isBusy)
            .padding(8)
            .background(RoundedRectangle(cornerRadius: 6).fill(Theme.accentReviewSoft))
        }
        if isReview && draft.rejectingTaskID == task.id {
            VStack(alignment: .leading, spacing: 7) {
                TextField("打回原因（必填）", text: $draft.rejectReason)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(size: 12))
                Toggle("打回后自动复制返工任务书", isOn: $draft.copyAfterReject)
                    .font(.system(size: 11))
                    .toggleStyle(.checkbox)
                HStack(spacing: 8) {
                    Spacer()
                    Button("取消") { draft.cancel() }
                        .font(.system(size: 11))
                        .buttonStyle(.plain)
                        .foregroundColor(Theme.textSecondary)
                        .disabled(store.isBusy)
                    Button {
                        let reason = draft.rejectReason.trimmingCharacters(in: .whitespacesAndNewlines)
                        let shouldCopy = draft.copyAfterReject
                        store.reject(task: task, reason: reason, copyBrief: shouldCopy) { ok in
                            if ok { draft.cancel() }
                        }
                    } label: {
                        Text("确认打回")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundColor(.white)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(RoundedRectangle(cornerRadius: 6).fill(Theme.accentDanger))
                    }
                    .buttonStyle(.plain)
                    .disabled(store.isBusy || draft.rejectReason.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
            .padding(8)
            .background(RoundedRectangle(cornerRadius: 6).fill(Theme.windowBg))
            .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.hairline, lineWidth: 1))
        }
    }

    // MARK: - 底部 36pt 极简底条

    private var footer: some View {
        HStack(spacing: 10) {
            if hasTasks {
                Button(action: onNewTask) {
                    Label("新建任务", systemImage: "plus")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundColor(Theme.accentPrimary)
                }
                .buttonStyle(.plain)
                Spacer()
                Button(action: onOpenMainWindow) {
                    Text("打开看板 ⌘0")
                        .font(.system(size: 11))
                        .foregroundColor(Theme.textSecondary)
                }
                .buttonStyle(.plain)
            } else {
                Button(action: onOpenMainWindow) {
                    Text("打开四列看板 ⌘0")
                        .font(.system(size: 11))
                        .foregroundColor(Theme.textSecondary)
                }
                .buttonStyle(.plain)
                Spacer()
            }
            moreMenu
        }
        .padding(.horizontal, 14)
    }

    /// ··· 原生 Menu：系统自动定位，绝不裁剪。
    private var moreMenu: some View {
        Menu {
            Toggle("顶栏显示「待开始」计数", isOn: $store.showTodoInBadge)
            Button("复制 MCP 配置") { onCopyMCPConfig() }
            Divider()
            Button {
                loginItem.toggle(store: store)
            } label: {
                if loginItem.isEnabled {
                    Label("开机自动启动", systemImage: "checkmark")
                } else {
                    Text("开机自动启动")
                }
            }
            Divider()
            Button("退出 AgentBoard") { onQuit() }
        } label: {
            Image(systemName: "ellipsis")
                .font(.system(size: 11, weight: .medium))
                .foregroundColor(Theme.textSecondary)
                .frame(width: 22, height: 22)
                .background(Circle().fill(Theme.subtleBg))
                .contentShape(Circle())
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .fixedSize()
    }
}
