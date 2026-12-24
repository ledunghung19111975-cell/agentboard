import SwiftUI
import AppKit

// 详情面板操作草稿（纯 ObservableObject，不使用会被 SwiftUIMacros 展开的宏属性）。
@MainActor
final class DetailActionDraft: ObservableObject {
    enum ActiveForm: Equatable {
        case none
        case start
        case submit
        case accept
        case reject
        case pause
        case void
        case edit
    }

    /// 编辑表单里的一行验收清单：sourceIndex 非 nil 表示改写原条款（继承勾选态），nil 表示新增未勾条款。
    struct EditItemDraft: Identifiable, Equatable {
        let id: UUID
        var sourceIndex: Int?
        var text: String
        var checked: Bool
    }

    @Published var boundTaskID: String = ""
    @Published var activeForm: ActiveForm = .none

    @Published var startPlatform: String = ""
    @Published var startNext: String = ""

    @Published var submitPlatform: String = ""
    @Published var submitSummary: String = ""
    @Published var submitVerification: String = ""
    @Published var submitArtifacts: [String] = []

    @Published var followUp = FollowUpDraft()
    @Published var rejectReason: String = ""
    @Published var copyAfterReject: Bool = true

    @Published var pauseReason: String = ""
    @Published var pauseResumeWhen: String = ""

    @Published var voidReason: String = ""

    @Published var editTitle: String = ""
    @Published var editGoal: String = ""
    @Published var editNext: String = ""
    @Published var editItems: [EditItemDraft] = []

    func bind(to taskID: String) {
        if boundTaskID != taskID {
            boundTaskID = taskID
            cancel()
        }
    }

    func open(_ form: ActiveForm) {
        if activeForm == form {
            cancel()
            return
        }
        followUp = FollowUpDraft()
        activeForm = form
    }

    /// 打开编辑表单并从当前任务灌入草稿；已勾选条款经 sourceIndex 继承绿勾，新增条款一律未勾。
    func requestEdit(for task: TaskItem) {
        if activeForm == .edit {
            cancel()
            return
        }
        cancel()
        editTitle = task.title
        editGoal = task.goal
        editNext = task.next
        editItems = task.checklist.enumerated().map { idx, item in
            EditItemDraft(id: UUID(), sourceIndex: idx + 1, text: item.text, checked: item.checked)
        }
        activeForm = .edit
    }

    func addEditItem() {
        guard editItems.count < 5 else { return }
        editItems.append(EditItemDraft(id: UUID(), sourceIndex: nil, text: "", checked: false))
    }

    func removeEditItem(_ id: UUID) {
        guard editItems.count > 2 else { return }
        editItems.removeAll { $0.id == id }
    }

    /// 保存按钮的可用条件：标题非空且不超 200 字、清单 2~5 条、每条非空且不超 300 字（与 Go 侧 MaxTitleRunes/MaxItemRunes/MaxNextRunes 同口径）。
    var canSaveEdit: Bool {
        let title = editTitle.trimmingCharacters(in: .whitespacesAndNewlines)
        if title.isEmpty || title.count > 200 { return false }
        let next = editNext.trimmingCharacters(in: .whitespacesAndNewlines)
        if next.count > 300 { return false }
        guard (2...5).contains(editItems.count) else { return false }
        return editItems.allSatisfy {
            let text = $0.text.trimmingCharacters(in: .whitespacesAndNewlines)
            return !text.isEmpty && text.count <= 300
        }
    }

    func cancel() {
        activeForm = .none
        followUp = FollowUpDraft()
        startPlatform = ""
        startNext = ""
        submitPlatform = ""
        submitSummary = ""
        submitVerification = ""
        submitArtifacts = []
        rejectReason = ""
        copyAfterReject = true
        pauseReason = ""
        pauseResumeWhen = ""
        voidReason = ""
        editTitle = ""
        editGoal = ""
        editNext = ""
        editItems = []
    }

    func addArtifactPath(_ path: String) {
        let trimmed = path.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty && !submitArtifacts.contains(trimmed) {
            submitArtifacts.append(trimmed)
        }
    }

    func removeArtifact(at index: Int) {
        if submitArtifacts.indices.contains(index) {
            submitArtifacts.remove(at: index)
        }
    }
}

/// 验收与打回记录的一行：`- 2026-12-20 09:30 [用户 打回] 原因：再查` 拆成时间 / 操作方 / 详情。
struct ReviewLogEntry: Equatable {
    let timestamp: String
    let actor: String
    let detail: String
    let raw: String
}

struct TaskDetailView: View {
    @ObservedObject var store: BoardStore
    let task: TaskItem
    var isCompact: Bool = false
    /// 历史归档只读模式：隐藏操作区与编辑按钮，保留复制任务书、元信息、清单、产物（打开/访达/预览）与记录。
    var isReadOnlyArchive: Bool = false
    /// 主窗口筛选状态（可选）：卡片右键菜单经由 pendingDetailAction 触发这里展开对应内联表单。
    var filterState: KanbanFilterState? = nil
    var onCloseInspector: () -> Void = {}
    var onTaskArchived: () -> Void = {}
    var onInlineFormActiveChange: ((Bool) -> Void) = { _ in }
    @SwiftUI.StateObject private var draft = DetailActionDraft()

    /// 活跃态（待开始/进行中/待验收）且非只读归档时才允许人工编辑。
    private var isEditableTask: Bool {
        !isReadOnlyArchive &&
            (task.status == BoardStatus.todo || task.status == BoardStatus.doing || task.status == BoardStatus.review)
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                headerSection
                Divider().overlay(Theme.hairline)
                if !isReadOnlyArchive {
                    actionsSection
                    Divider().overlay(Theme.hairline)
                }
                metaSection
                goalSection
                checklistSection
                artifactsSection
                reviewLogSection
                extraSectionsView
            }
            .padding(isCompact ? 12 : 16)
        }
        .background(Theme.windowBg)
        .onAppear {
            draft.bind(to: task.id)
            consumePendingDetailAction()
            onInlineFormActiveChange(draft.activeForm != .none)
        }
        .onDisappear { onInlineFormActiveChange(false) }
        .onChange(of: task.id) { _, newID in draft.bind(to: newID) }
        .onChange(of: task.status) { _, _ in draft.cancel() }
        .onChange(of: task.sha256) { _, _ in
            if draft.activeForm == .accept { draft.cancel() }
        }
        .onChange(of: draft.activeForm) { _, form in
            onInlineFormActiveChange(form != .none)
        }
        .onChange(of: filterState?.pendingDetailAction) { _, _ in
            consumePendingDetailAction()
        }
        .onExitCommand {
            // 详情可见、无内联表单时按 Esc 收起右侧 Inspector；表单开着时优先关表单。
            guard draft.activeForm == .none else { draft.cancel(); return }
            onCloseInspector()
        }
    }

    /// 消费卡片右键菜单触发的动作：展开对应内联表单并清空触发器，避免重复展开。
    private func consumePendingDetailAction() {
        guard !isReadOnlyArchive, let action = filterState?.pendingDetailAction else { return }
        filterState?.pendingDetailAction = nil
        if action == .edit {
            draft.requestEdit(for: task)
        } else {
            draft.open(action)
        }
    }

    // MARK: - 顶部：编号 + 状态胶囊 + 编辑 / 复制任务书 + 收起侧栏

    private var headerSection: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 6) {
                Text(task.id)
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundColor(Theme.textTertiary)
                    .fixedSize()
                StatusPill(status: task.status)
                    .fixedSize()
                if task.voided {
                    Text("已作废")
                        .font(.system(size: 10, weight: .medium))
                        .foregroundColor(Theme.accentDanger)
                        .fixedSize()
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Capsule().fill(Theme.accentDangerSoft))
                }
                Spacer(minLength: 4)
                if isEditableTask {
                    Button {
                        draft.requestEdit(for: task)
                    } label: {
                        Image(systemName: "pencil")
                            .font(.system(size: 12))
                            .foregroundColor(Theme.textSecondary)
                            .frame(width: 24, height: 24)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .disabled(store.isBusy)
                    .help("编辑任务")
                }
                Button {
                    store.copyBrief(task)
                } label: {
                    Image(systemName: "doc.on.doc")
                        .font(.system(size: 12))
                        .foregroundColor(Theme.textSecondary)
                        .frame(width: 24, height: 24)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help("复制任务书")
                if !isReadOnlyArchive {
                    Button {
                        onCloseInspector()
                    } label: {
                        Image(systemName: "xmark")
                            .font(.system(size: 11))
                            .foregroundColor(Theme.textSecondary)
                            .frame(width: 24, height: 24)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .help("收起详情侧栏（Esc）")
                }
            }
            Text(task.title)
                .font(.system(size: 16, weight: .semibold))
                .foregroundColor(Theme.textPrimary)
                .textSelection(.enabled)
        }
    }

    // MARK: - 主次操作区（按原型减噪；严守 Go 状态机：已暂停只露恢复）

    private var actionsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("操作").font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.textSecondary)
            switch task.status {
            case BoardStatus.review:
                HStack(spacing: isCompact ? 6 : 8) {
                    mainActionButton("验收通过", systemImage: "checkmark", filled: true) {
                        draft.open(.accept)
                    }
                    mainActionButton("打回重做", systemImage: "arrow.uturn.backward", filled: false) {
                        draft.open(.reject)
                    }
                    moreActionsMenu
                }
            case BoardStatus.doing:
                HStack(spacing: isCompact ? 6 : 8) {
                    mainActionButton("提交待验收", systemImage: "tray.and.arrow.up", filled: true) {
                        draft.open(.submit)
                    }
                    moreActionsMenu
                }
            case BoardStatus.todo:
                HStack(spacing: isCompact ? 6 : 8) {
                    mainActionButton("开工 / 分派", systemImage: "play.fill", filled: true) {
                        draft.open(.start)
                    }
                    moreActionsMenu
                }
            case BoardStatus.paused:
                // model.go 状态机禁止已暂停直接作废：只露「恢复到进行中」，不放 ··· 菜单。
                HStack(spacing: isCompact ? 6 : 8) {
                    mainActionButton("恢复到进行中", systemImage: "arrow.clockwise", filled: true) {
                        let reqID = task.id
                        store.resumeTask(task: task) { ok in
                            if ok && draft.boundTaskID == reqID { draft.cancel() }
                        }
                    }
                }
            default:
                Text("无可用操作").font(.system(size: 12)).foregroundColor(Theme.textSecondary)
            }

            activeFormView
        }
    }

    private var moreActionsMenu: some View {
        Menu {
            Button("暂停任务") { draft.open(.pause) }
                .disabled(store.isBusy)
            Button("作废任务") { draft.open(.void) }
                .disabled(store.isBusy)
        } label: {
            Image(systemName: "ellipsis")
                .font(.system(size: 12, weight: .medium))
                .foregroundColor(Theme.textSecondary)
                .frame(width: 30, height: 28)
                .background(RoundedRectangle(cornerRadius: 6).fill(Theme.cardBg))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.hairline, lineWidth: 1))
                .contentShape(Rectangle())
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .fixedSize()
        .help("暂停 / 作废")
    }

    private func mainActionButton(_ title: String, systemImage: String, filled: Bool,
                                  action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Label(title, systemImage: systemImage)
                .font(.system(size: isCompact ? 11.5 : 12, weight: .semibold))
                .lineLimit(1)
                .foregroundColor(filled ? .white : Theme.textSecondary)
                .padding(.horizontal, isCompact ? 6 : 8)
                .frame(maxWidth: .infinity, minHeight: 28)
                .background(RoundedRectangle(cornerRadius: 6).fill(filled ? Theme.accentPrimary : Theme.cardBg))
                .overlay(
                    RoundedRectangle(cornerRadius: 6)
                        .stroke(filled ? Color.clear : Theme.strongBorder, lineWidth: 1)
                )
        }
        .buttonStyle(.plain)
        .disabled(store.isBusy)
    }

    // MARK: - 内联展开表单（留在操作区正下方，不遮挡清单与产物）

    @ViewBuilder
    private var activeFormView: some View {
        switch draft.activeForm {
        case .none:
            EmptyView()
        case .start:
            VStack(alignment: .leading, spacing: 6) {
                TextField("派给平台（可选，如 Codex / Antigravity）", text: $draft.startPlatform)
                    .textFieldStyle(.roundedBorder)
                TextField("下一步（可选）", text: $draft.startNext)
                    .textFieldStyle(.roundedBorder)
                HStack {
                    Spacer()
                    Button("取消") { draft.cancel() }.disabled(store.isBusy)
                    mainSubmitButton("确认开工", tint: Theme.accentPrimary) {
                        let reqID = task.id
                        store.startTask(
                            task: task,
                            platform: draft.startPlatform.trimmingCharacters(in: .whitespacesAndNewlines),
                            next: draft.startNext.trimmingCharacters(in: .whitespacesAndNewlines)
                        ) { ok in
                            if ok && draft.boundTaskID == reqID { draft.cancel() }
                        }
                    }
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.accentPrimarySoft))
            .onExitCommand { draft.cancel() }

        case .submit:
            VStack(alignment: .leading, spacing: 6) {
                TextField("完成了什么（必填）", text: $draft.submitSummary)
                    .textFieldStyle(.roundedBorder)
                TextField("已跑的检查与未覆盖项（必填）", text: $draft.submitVerification)
                    .textFieldStyle(.roundedBorder)
                TextField("执行平台（可选，默认沿用开工平台）", text: $draft.submitPlatform)
                    .textFieldStyle(.roundedBorder)
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Text("产物（须位于项目目录内，可选）").font(.system(size: 11)).foregroundColor(Theme.textSecondary)
                        Spacer()
                        Button("选择文件…") { chooseArtifactFile() }
                            .font(.system(size: 11))
                            .disabled(store.isBusy)
                    }
                    ForEach(Array(draft.submitArtifacts.enumerated()), id: \.offset) { idx, path in
                        HStack {
                            Text(path).font(.system(size: 10, design: .monospaced)).lineLimit(1).truncationMode(.middle)
                            Spacer()
                            Button("移除") { draft.removeArtifact(at: idx) }
                                .buttonStyle(.borderless)
                                .font(.system(size: 10))
                        }
                    }
                }
                HStack {
                    Spacer()
                    Button("取消") { draft.cancel() }.disabled(store.isBusy)
                    mainSubmitButton("提交待验收", tint: Theme.accentPrimary) {
                        let reqID = task.id
                        store.submitTask(
                            task: task,
                            platform: draft.submitPlatform.trimmingCharacters(in: .whitespacesAndNewlines),
                            summary: draft.submitSummary.trimmingCharacters(in: .whitespacesAndNewlines),
                            verification: draft.submitVerification.trimmingCharacters(in: .whitespacesAndNewlines),
                            artifacts: draft.submitArtifacts
                        ) { ok in
                            if ok && draft.boundTaskID == reqID { draft.cancel() }
                        }
                    }
                    .disabled(store.isBusy ||
                        draft.submitSummary.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ||
                        draft.submitVerification.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.accentReviewSoft))
            .onExitCommand { draft.cancel() }

        case .accept:
            VStack(alignment: .leading, spacing: 8) {
                Text("验收通过后，\(task.id) 将归档，编号不回收。")
                    .font(.system(size: 11))
                    .fixedSize(horizontal: false, vertical: true)
                FollowUpFields(draft: $draft.followUp, task: task, mains: store.availableMains(in: task.zone))
                HStack {
                    Spacer()
                    Button("取消") { draft.cancel() }
                    mainSubmitButton(draft.followUp.enabled ? "通过并创建下一步" : "确认通过并归档", tint: Theme.accentSuccess) {
                        let reqID = task.id
                        store.acceptTask(id: reqID, sha: task.sha256, followUp: draft.followUp) { result in
                            guard draft.boundTaskID == reqID, filterState?.selectedTaskID == reqID,
                                  filterState?.inspectorMode == .task else { return }
                            draft.cancel()
                            if let next = result.spawned {
                                filterState?.selectTask(next.id)
                            } else {
                                onTaskArchived()
                            }
                        }
                    }
                    .disabled(!draft.followUp.valid)
                }
            }
            .disabled(store.isBusy)
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.accentReviewSoft))
            .onExitCommand { draft.cancel() }

        case .reject:
            VStack(alignment: .leading, spacing: 6) {
                TextField("打回原因（必填）", text: $draft.rejectReason)
                    .textFieldStyle(.roundedBorder)
                Toggle("打回后自动复制返工任务书", isOn: $draft.copyAfterReject)
                    .font(.system(size: 11))
                    .toggleStyle(.checkbox)
                HStack {
                    Spacer()
                    Button("取消") { draft.cancel() }.disabled(store.isBusy)
                    mainSubmitButton("确认打回", tint: Theme.accentDanger) {
                        let reqID = task.id
                        let reason = draft.rejectReason.trimmingCharacters(in: .whitespacesAndNewlines)
                        let shouldCopy = draft.copyAfterReject
                        store.reject(task: task, reason: reason, copyBrief: shouldCopy) { ok in
                            if ok && draft.boundTaskID == reqID { draft.cancel() }
                        }
                    }
                    .disabled(store.isBusy || draft.rejectReason.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.accentDangerSoft))
            .onExitCommand { draft.cancel() }

        case .pause:
            VStack(alignment: .leading, spacing: 6) {
                TextField("暂停原因（必填）", text: $draft.pauseReason)
                    .textFieldStyle(.roundedBorder)
                TextField("恢复条件（必填）", text: $draft.pauseResumeWhen)
                    .textFieldStyle(.roundedBorder)
                HStack {
                    Spacer()
                    Button("取消") { draft.cancel() }.disabled(store.isBusy)
                    mainSubmitButton("确认暂停", tint: Theme.textSecondary) {
                        let reqID = task.id
                        store.pauseTask(
                            task: task,
                            reason: draft.pauseReason.trimmingCharacters(in: .whitespacesAndNewlines),
                            resumeWhen: draft.pauseResumeWhen.trimmingCharacters(in: .whitespacesAndNewlines)
                        ) { ok in
                            if ok && draft.boundTaskID == reqID { draft.cancel() }
                        }
                    }
                    .disabled(store.isBusy ||
                        draft.pauseReason.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ||
                        draft.pauseResumeWhen.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.subtleBg))
            .onExitCommand { draft.cancel() }

        case .void:
            VStack(alignment: .leading, spacing: 6) {
                Text("作废后将移入 archive/done 并标记为已作废，编号不回收。")
                    .font(.system(size: 11))
                    .foregroundColor(Theme.textSecondary)
                    .fixedSize(horizontal: false, vertical: true)
                TextField("作废原因（可选）", text: $draft.voidReason)
                    .textFieldStyle(.roundedBorder)
                HStack {
                    Spacer()
                    Button("取消") { draft.cancel() }.disabled(store.isBusy)
                    mainSubmitButton("确认作废", tint: Theme.accentDanger) {
                        let reqID = task.id
                        store.voidTask(task: task, reason: draft.voidReason.trimmingCharacters(in: .whitespacesAndNewlines)) { ok in
                            if ok && draft.boundTaskID == reqID {
                                draft.cancel()
                                onTaskArchived()
                            }
                        }
                    }
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.accentDangerSoft))
            .onExitCommand { draft.cancel() }

        case .edit:
            VStack(alignment: .leading, spacing: 6) {
                Text("标题").font(.system(size: 11)).foregroundColor(Theme.textSecondary)
                TextField("任务标题（必填）", text: $draft.editTitle)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(size: 12))
                Text("目标与范围").font(.system(size: 11)).foregroundColor(Theme.textSecondary)
                TextEditor(text: $draft.editGoal)
                    .font(.system(size: 12))
                    .frame(minHeight: 64, maxHeight: 110)
                    .scrollContentBackground(.hidden)
                    .padding(4)
                    .background(RoundedRectangle(cornerRadius: 4).fill(Theme.cardBg))
                    .overlay(RoundedRectangle(cornerRadius: 4).stroke(Theme.hairline, lineWidth: 1))
                TextField("下一步（可选）", text: $draft.editNext)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(size: 12))
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Text("验收清单（2~5 条）").font(.system(size: 11)).foregroundColor(Theme.textSecondary)
                        Spacer()
                        Button {
                            draft.addEditItem()
                        } label: {
                            Label("添加", systemImage: "plus")
                                .font(.system(size: 11))
                                .foregroundColor(Theme.accentPrimary)
                        }
                        .buttonStyle(.plain)
                        .disabled(draft.editItems.count >= 5 || store.isBusy)
                    }
                    ForEach($draft.editItems) { $item in
                        HStack(spacing: 6) {
                            checklistEditMarker(item)
                            TextField("条款文本", text: $item.text)
                                .textFieldStyle(.roundedBorder)
                                .font(.system(size: 11))
                            Button {
                                draft.removeEditItem(item.id)
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 9, weight: .semibold))
                                    .foregroundColor(Theme.textTertiary)
                                    .padding(4)
                                    .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .disabled(draft.editItems.count <= 2 || store.isBusy)
                            .help("删除该条款（最少保留 2 条）")
                        }
                    }
                }
                HStack {
                    Text("已勾选条款保持原状；新增条款一律未勾。")
                        .font(.system(size: 10))
                        .foregroundColor(Theme.textTertiary)
                    Spacer()
                    Button("取消") { draft.cancel() }.disabled(store.isBusy)
                    mainSubmitButton("保存修改", tint: Theme.accentPrimary) {
                        saveEdit()
                    }
                    .disabled(!draft.canSaveEdit || store.isBusy)
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.accentPrimarySoft))
            .onExitCommand { draft.cancel() }
        }
    }

    /// 编辑表单里的条款状态标记：继承的已勾条款带绿勾，继承的未勾条款空方框，新增条款虚线方框。
    private func checklistEditMarker(_ item: DetailActionDraft.EditItemDraft) -> some View {
        ZStack {
            RoundedRectangle(cornerRadius: 4)
                .fill(item.checked ? Theme.accentSuccess : Theme.cardBg)
            if item.checked {
                Image(systemName: "checkmark")
                    .font(.system(size: 9, weight: .bold))
                    .foregroundColor(.white)
            }
        }
        .frame(width: 16, height: 16)
        .overlay(
            RoundedRectangle(cornerRadius: 4)
                .stroke(item.sourceIndex == nil ? Theme.strongBorder : (item.checked ? Color.clear : Theme.hairline),
                        style: StrokeStyle(lineWidth: 1, dash: item.sourceIndex == nil ? [3, 2] : []))
        )
        .help(item.checked ? "已勾选条款（继承，不可人工改勾）"
            : (item.sourceIndex != nil ? "原未勾条款（继承，不可人工改勾）" : "新增条款（未勾选）"))
    }

    private func saveEdit() {
        let reqID = task.id
        let title = draft.editTitle.trimmingCharacters(in: .whitespacesAndNewlines)
        let goal = draft.editGoal.trimmingCharacters(in: .whitespacesAndNewlines)
        let next = draft.editNext.trimmingCharacters(in: .whitespacesAndNewlines)
        let items = draft.editItems.map { item in
            (sourceIndex: item.sourceIndex, text: item.text.trimmingCharacters(in: .whitespacesAndNewlines))
        }
        store.editTask(task: task, title: title, goal: goal, next: next, checklist: items) { ok in
            if ok && draft.boundTaskID == reqID { draft.cancel() }
        }
    }

    private func mainSubmitButton(_ title: String, tint: Color, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 11, weight: .semibold))
                .foregroundColor(.white)
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .background(RoundedRectangle(cornerRadius: 6).fill(tint))
        }
        .buttonStyle(.plain)
        .disabled(store.isBusy)
    }

    private func chooseArtifactFile() {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = false
        panel.canChooseFiles = true
        panel.allowsMultipleSelection = false
        panel.directoryURL = URL(fileURLWithPath: task.projectDir)
        panel.prompt = "添加"
        if panel.runModal() == .OK, let url = panel.url {
            draft.addArtifactPath(url.path)
        }
    }

    // MARK: - 基础元信息（紧凑双列对齐）

    private func setMain(_ id: String) {
        guard id != task.mainId else { return }
        store.setTaskMain(id: task.id, sha: task.sha256, mainId: id)
    }

    private var metaSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            if isEditableTask {
                HStack {
                    metaLabel("主线")
                    Menu {
                        Button("独立卡（解除绑定）") { setMain("") }
                        ForEach(store.availableMains(in: task.zone)) { main in
                            Button("\(main.id) · \(main.title)") { setMain(main.id) }
                        }
                    } label: {
                        Text(task.mainId.isEmpty ? "未归属" : "\(task.mainId) · \(task.mainTitle)")
                            .lineLimit(1)
                    }
                    .disabled(store.isBusy || draft.activeForm != .none)
                    if !task.mainTitle.isEmpty {
                        Button("阶段链") { filterState?.inspectMain(task.mainId, store: store) }
                            .buttonStyle(.link).fixedSize()
                    }
                }
                .font(.caption)
            } else if !task.mainId.isEmpty {
                Text("所属主线：\(task.mainId) · \(task.mainTitle)").font(.caption).foregroundColor(Theme.textSecondary)
            }
            if !task.fromTaskId.isEmpty {
                Text("接力来源：\(task.fromTaskId)").font(.caption).foregroundColor(Theme.textSecondary)
            }
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                metaLabel("分区")
                Text(task.zone)
                    .font(.system(size: 11))
                    .foregroundColor(Theme.textPrimary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .textSelection(.enabled)
                Text("·").font(.system(size: 11)).foregroundColor(Theme.textTertiary)
                metaLabel("责任方")
                Text(task.owner)
                    .font(.system(size: 11))
                    .foregroundColor(Theme.textPrimary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                if !isCompact && !task.platform.isEmpty {
                    Text("·").font(.system(size: 11)).foregroundColor(Theme.textTertiary)
                    metaLabel("平台")
                    Text(task.platform)
                        .font(.system(size: 11))
                        .foregroundColor(Theme.textPrimary)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
                Spacer(minLength: 0)
            }
            if isCompact && !task.platform.isEmpty {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    metaLabel("平台")
                    Text(task.platform)
                        .font(.system(size: 11))
                        .foregroundColor(Theme.textPrimary)
                        .lineLimit(1)
                        .truncationMode(.tail)
                    Spacer(minLength: 0)
                }
            }
            HStack(alignment: .center, spacing: 8) {
                metaLabel("目录")
                Text(task.projectDir)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundColor(Theme.textSecondary)
                    .textSelection(.enabled)
                    .lineLimit(1)
                    .truncationMode(.middle)
                Spacer(minLength: 4)
                Button {
                    store.openDirectory(task.projectDir)
                } label: {
                    Text("打开")
                        .font(.system(size: 10, weight: .medium))
                        .foregroundColor(Theme.textSecondary)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(RoundedRectangle(cornerRadius: 5).fill(Theme.cardBg))
                        .overlay(RoundedRectangle(cornerRadius: 5).stroke(Theme.hairline, lineWidth: 1))
                }
                .buttonStyle(.plain)
                .fixedSize()
            }
            if !task.next.isEmpty {
                HStack(alignment: .top, spacing: 8) {
                    metaLabel("下一步")
                    Text(task.next)
                        .font(.system(size: 11))
                        .foregroundColor(Theme.textPrimary)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                    Spacer(minLength: 0)
                }
            }
            Text("更新 \(task.updated)（建于 \(task.created)）")
                .font(.system(size: 10))
                .foregroundColor(Theme.textTertiary)
            if task.status == BoardStatus.paused {
                VStack(alignment: .leading, spacing: 4) {
                    if !task.pausedReason.isEmpty {
                        HStack(alignment: .top, spacing: 8) {
                            metaLabel("暂停原因")
                            Text(task.pausedReason)
                                .font(.system(size: 11))
                                .foregroundColor(Theme.textPrimary)
                                .textSelection(.enabled)
                                .fixedSize(horizontal: false, vertical: true)
                            Spacer(minLength: 0)
                        }
                    }
                    if !task.resumeWhen.isEmpty {
                        HStack(alignment: .top, spacing: 8) {
                            metaLabel("恢复条件")
                            Text(task.resumeWhen)
                                .font(.system(size: 11))
                                .foregroundColor(Theme.textPrimary)
                                .textSelection(.enabled)
                                .fixedSize(horizontal: false, vertical: true)
                            Spacer(minLength: 0)
                        }
                    }
                }
                .padding(8)
                .background(RoundedRectangle(cornerRadius: 6).fill(Theme.subtleBg))
            }
        }
    }

    private func metaLabel(_ label: String) -> some View {
        Text(label)
            .font(.system(size: 11))
            .foregroundColor(Theme.textSecondary)
            .fixedSize()
    }

    // MARK: - 目标与范围

    private var goalSection: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text("目标与范围").font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.textSecondary)
            Text(task.goal.isEmpty ? "（未填写）" : task.goal)
                .font(.system(size: 12))
                .foregroundColor(task.goal.isEmpty ? Theme.textTertiary : Theme.textPrimary)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    // MARK: - 验收清单（只读精排，Go 无人工勾选接口）

    private var checklistSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .firstTextBaseline) {
                Text("验收清单").font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.textSecondary)
                Spacer()
                Text("\(task.progressDone)/\(task.progressTotal)")
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundColor(Theme.textSecondary)
            }
            ForEach(Array(task.checklist.enumerated()), id: \.offset) { idx, item in
                HStack(alignment: .top, spacing: 8) {
                    ZStack {
                        RoundedRectangle(cornerRadius: 4)
                            .fill(item.checked ? Theme.accentSuccess : Theme.cardBg)
                        if item.checked {
                            Image(systemName: "checkmark")
                                .font(.system(size: 9, weight: .bold))
                                .foregroundColor(.white)
                        }
                    }
                    .frame(width: 16, height: 16)
                    .overlay(
                        RoundedRectangle(cornerRadius: 4)
                            .stroke(item.checked ? Color.clear : Theme.strongBorder, lineWidth: 1)
                    )
                    .padding(.top, 1)
                    Text("\(idx + 1). \(item.text)")
                        .font(.system(size: 12))
                        .foregroundColor(item.checked ? Theme.textSecondary : Theme.textPrimary)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            ForEach(Array(task.checklistExtra.enumerated()), id: \.offset) { _, line in
                Text(line).font(.system(size: 11)).foregroundColor(Theme.textTertiary).textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    // MARK: - 产物列表（独立浅卡）

    private var artifactsSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("产物（\(task.artifacts.count)）")
                .font(.system(size: 12, weight: .semibold))
                .foregroundColor(Theme.textSecondary)
            if task.artifacts.isEmpty {
                Text("（无）").font(.system(size: 11)).foregroundColor(Theme.textTertiary)
            } else {
                ForEach(Array(task.artifacts.enumerated()), id: \.offset) { idx, art in
                    HStack(spacing: 7) {
                        Image(systemName: "doc.text").font(.system(size: 11)).foregroundColor(Theme.textTertiary)
                        Text(art)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundColor(Theme.textPrimary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                            .textSelection(.enabled)
                        Spacer(minLength: 4)
                        Button {
                            store.previewArtifact(task: task, index: idx + 1)
                        } label: {
                            Image(systemName: "eye")
                                .font(.system(size: 11))
                                .foregroundColor(Theme.textSecondary)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 3)
                                .background(RoundedRectangle(cornerRadius: 5).fill(Theme.cardBg))
                                .overlay(RoundedRectangle(cornerRadius: 5).stroke(Theme.hairline, lineWidth: 1))
                        }
                        .buttonStyle(.plain)
                        .fixedSize()
                        .help("快速预览")
                        Button {
                            store.openArtifact(task: task, index: idx + 1)
                        } label: {
                            Text("打开")
                                .font(.system(size: 10, weight: .medium))
                                .foregroundColor(Theme.textPrimary)
                                .padding(.horizontal, 7)
                                .padding(.vertical, 3)
                                .background(RoundedRectangle(cornerRadius: 5).fill(Theme.cardBg))
                                .overlay(RoundedRectangle(cornerRadius: 5).stroke(Theme.hairline, lineWidth: 1))
                        }
                        .buttonStyle(.plain)
                        .fixedSize()
                        Button {
                            store.revealArtifact(task: task, index: idx + 1)
                        } label: {
                            Text("访达")
                                .font(.system(size: 10))
                                .foregroundColor(Theme.textSecondary)
                        }
                        .buttonStyle(.plain)
                        .fixedSize()
                    }
                    .padding(8)
                    .background(RoundedRectangle(cornerRadius: 8).fill(Theme.windowBg))
                    .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.hairline, lineWidth: 1))
                }
            }
        }
    }

    // MARK: - 验收与打回记录（左竖线时间线）

    @ViewBuilder
    private var reviewLogSection: some View {
        if !task.reviewLog.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                Text("验收与打回记录")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundColor(Theme.textSecondary)
                ForEach(Array(task.reviewLog.enumerated()), id: \.offset) { _, line in
                    let entry = parseReviewLogLine(line)
                    HStack(alignment: .top, spacing: 8) {
                        Rectangle()
                            .fill(Theme.hairline)
                            .frame(width: 2)
                            .padding(.vertical, 3)
                        VStack(alignment: .leading, spacing: 2) {
                            if !entry.timestamp.isEmpty || !entry.actor.isEmpty {
                                reviewLogHeaderText(entry)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                            if !entry.detail.isEmpty {
                                Text(entry.detail)
                                    .font(.system(size: 11))
                                    .foregroundColor(Theme.textSecondary)
                                    .textSelection(.enabled)
                                    .fixedSize(horizontal: false, vertical: true)
                            } else if entry.timestamp.isEmpty && entry.actor.isEmpty {
                                Text(entry.raw)
                                    .font(.system(size: 11, design: .monospaced))
                                    .foregroundColor(Theme.textSecondary)
                                    .textSelection(.enabled)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                            }
                        }
                    }
                }
            }
        }
    }

    /// 时间戳与操作方拼接成单段富文本，窄侧栏下自然换行而不挤成窄列。
    private func reviewLogHeaderText(_ entry: ReviewLogEntry) -> Text {
        let tsText = Text(entry.timestamp)
            .font(.system(size: 10, design: .monospaced))
            .foregroundColor(Theme.textTertiary)
        let actorText = Text("[\(entry.actor)]")
            .font(.system(size: 11, weight: .semibold))
            .foregroundColor(Theme.textPrimary)
        if !entry.timestamp.isEmpty && !entry.actor.isEmpty {
            return tsText + Text(" ") + actorText
        }
        return entry.timestamp.isEmpty ? actorText : tsText
    }

    /// 解析 `- 2026-12-20 09:30 [用户 打回] 原因：再查`；不匹配时回退原文展示。
    private func parseReviewLogLine(_ line: String) -> ReviewLogEntry {
        var s = line
        if s.hasPrefix("- ") { s.removeFirst(2) }
        let trimmed = s.trimmingCharacters(in: .whitespaces)
        let tokens = trimmed.split(separator: " ", maxSplits: 2, omittingEmptySubsequences: true)
        var timestamp = ""
        var rest = trimmed
        if tokens.count >= 3,
           tokens[0].contains("-") || tokens[0].contains(":") || tokens[0].allSatisfy(\.isNumber),
           tokens[1].contains(":") || tokens[1].allSatisfy(\.isNumber) {
            timestamp = "\(tokens[0]) \(tokens[1])"
            rest = tokens[2].trimmingCharacters(in: .whitespaces)
        }
        var actor = ""
        var detail = ""
        if rest.hasPrefix("["), let end = rest.firstIndex(of: "]") {
            actor = String(rest[rest.index(after: rest.startIndex)..<end])
            detail = rest[rest.index(after: end)...].trimmingCharacters(in: .whitespaces)
        } else {
            detail = rest
        }
        return ReviewLogEntry(timestamp: timestamp, actor: actor, detail: detail, raw: line)
    }

    @ViewBuilder
    private var extraSectionsView: some View {
        ForEach(Array(task.extraSections.enumerated()), id: \.offset) { _, sec in
            VStack(alignment: .leading, spacing: 4) {
                Text(sec.title).font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.textSecondary)
                ForEach(Array(sec.body.enumerated()), id: \.offset) { _, line in
                    Text(line).font(.system(size: 11)).foregroundColor(Theme.textPrimary).textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
    }
}
