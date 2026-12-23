import SwiftUI
import AppKit

struct ZoneStatus: Equatable {
    enum Kind: Equatable {
        case idle
        case checking
        case ok
        case denied
        case error
    }

    var kind: Kind = .idle
    var zone: String = ""
    var resolvedDir: String = ""
    var message: String = ""
    var code: String = ""

    var canCreate: Bool { kind == .ok }
}

// 新建任务表单草稿：全部状态在 ObservableObject 里，不使用会被 SwiftUIMacros 展开的宏属性。
@MainActor
final class NewTaskDraft: ObservableObject {
    @Published var title: String = ""
    @Published var projectDir: String = ""
    @Published var zoneStatus = ZoneStatus()
    @Published var mainId = ""
    @Published var checklist: [String] = ["", ""]
    @Published var autoCopyBrief: Bool = true
    @Published var goal: String = ""
    @Published var owner: String = "用户"
    @Published var platform: String = ""
    @Published var next: String = ""
    @Published var showAdvanced: Bool = false
    @Published var submitting: Bool = false
    @Published var errorText: String?
    private var resolveSeq = 0
    private var resolveTask: Task<Void, Never>?
    private var lastImmediateDir: String?

    func reset() {
        resolveTask?.cancel()
        resolveTask = nil
        resolveSeq += 1
        title = ""
        mainId = ""
        projectDir = ""
        zoneStatus = ZoneStatus()
        checklist = ["", ""]
        autoCopyBrief = true
        goal = ""
        owner = "用户"
        platform = ""
        next = ""
        showAdvanced = false
        submitting = false
        errorText = nil
        lastImmediateDir = nil
    }

    func addChecklistItem() {
        if checklist.count < 5 { checklist.append("") }
    }

    func removeChecklistItem(at index: Int) {
        if checklist.count > 2 && checklist.indices.contains(index) {
            checklist.remove(at: index)
        }
    }

    func trimmedChecklist() -> [String] {
        checklist.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty }
    }

    func canSubmit() -> Bool {
        let items = trimmedChecklist()
        return !title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty &&
            !projectDir.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty &&
            zoneStatus.canCreate &&
            items.count >= 2 && items.count <= 5 && !submitting
    }

    func handleProjectDirChange(store: BoardStore) {
        let dir = projectDir.trimmingCharacters(in: .whitespacesAndNewlines)
        let immediate = lastImmediateDir
        lastImmediateDir = nil
        if immediate == dir { return }
        resolveZone(store: store, immediate: false)
    }

    /// 带 200ms 防抖的实时分区预检；immediate 用于目录选择器直选场景。
    func resolveZone(store: BoardStore, immediate: Bool = false) {
        resolveTask?.cancel()
        let dir = projectDir.trimmingCharacters(in: .whitespacesAndNewlines)
        if immediate { lastImmediateDir = dir }
        if dir.isEmpty {
            resolveSeq += 1
            zoneStatus = ZoneStatus()
            return
        }
        resolveSeq += 1
        let seq = resolveSeq
        zoneStatus = ZoneStatus(kind: .checking, message: "正在检查分区归属…")
        resolveTask = Task { @MainActor [weak self] in
            if !immediate {
                try? await Task.sleep(nanoseconds: 200_000_000)
                guard !Task.isCancelled else { return }
            }
            let result = await store.resolveZone(dir: dir)
            guard let self, !Task.isCancelled, seq == self.resolveSeq else { return }
            switch result {
            case .success(let r):
                self.zoneStatus = ZoneStatus(kind: .ok, zone: r.zone, resolvedDir: r.resolvedDir,
                                             message: "分区：\(r.zone) · \(r.resolvedDir)", code: "OK")
            case .failure(let e):
                let kind: ZoneStatus.Kind = (e.code == "ZONE_DENIED" || e.code == "ZONE_AMBIGUOUS" || e.code == "ZONE_NOT_FOUND")
                    ? .denied : .error
                self.zoneStatus = ZoneStatus(kind: kind, message: "\(e.code)：\(e.message)", code: e.code)
            }
        }
    }
}

struct NewTaskView: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var draft: NewTaskDraft
    var onClose: () -> Void
    var onCreated: (String?) -> Void

    var body: some View {
        VStack(spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    Text("新建任务")
                        .font(.system(size: 18, weight: .semibold))
                        .foregroundColor(Theme.textPrimary)
                        .padding(.bottom, 2)

                    // 任务标题：14pt 略大号输入框，清晰第一焦点。
                    VStack(alignment: .leading, spacing: 5) {
                        Text("任务标题")
                            .font(.system(size: 11, weight: .medium))
                            .foregroundColor(Theme.textSecondary)
                        TextField("例如：补齐离线回归评测报告", text: $draft.title)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(size: 14))
                    }

                    ProjectDirectoryFields(store: store, draft: draft)
                    Picker("挂载长期主线", selection: $draft.mainId) {
                        Text("独立卡").tag("")
                        ForEach(store.availableMains(in: draft.zoneStatus.zone)) { main in
                            Text("\(main.id) · \(main.title)").tag(main.id)
                        }
                        if !draft.mainId.isEmpty && !store.availableMains(in: draft.zoneStatus.zone).contains(where: { $0.id == draft.mainId }) {
                            Text("\(draft.mainId) · 等待分区匹配").tag(draft.mainId)
                        }
                    }
                    .font(.callout)
                    .onChange(of: draft.zoneStatus) { _, status in
                        guard status.canCreate, !draft.mainId.isEmpty else { return }
                        if !store.availableMains(in: status.zone).contains(where: { $0.id == draft.mainId }) {
                            draft.mainId = ""
                            draft.errorText = "原主线不属于该分区或已完结，请重新选择。"
                        }
                    }

                    // 验收清单：单张卡片包住 2~5 行。
                    VStack(alignment: .leading, spacing: 5) {
                        HStack {
                            Text("验收清单（2~5 条）")
                                .font(.system(size: 11, weight: .medium))
                                .foregroundColor(Theme.textSecondary)
                            Spacer()
                            if draft.checklist.count < 5 {
                                Button {
                                    draft.addChecklistItem()
                                } label: {
                                    Label("添加", systemImage: "plus")
                                        .font(.system(size: 11, weight: .medium))
                                        .foregroundColor(Theme.accentPrimary)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        checklistCard
                    }

                    Toggle("创建后自动复制任务书（可直接粘贴给 Agent）", isOn: $draft.autoCopyBrief)
                        .font(.system(size: 12))
                        .toggleStyle(.checkbox)

                    DisclosureGroup("更多选项（目标与范围、责任方、平台、下一步）", isExpanded: $draft.showAdvanced) {
                        VStack(alignment: .leading, spacing: 8) {
                            TextField("目标与范围", text: $draft.goal)
                                .textFieldStyle(.roundedBorder)
                            Picker("责任方", selection: $draft.owner) {
                                Text("用户").tag("用户")
                                Text("Agent").tag("Agent")
                                Text("外部").tag("外部")
                            }
                            .pickerStyle(.segmented)
                            TextField("平台（可选，如 Codex）", text: $draft.platform)
                                .textFieldStyle(.roundedBorder)
                            TextField("下一步（可选）", text: $draft.next)
                                .textFieldStyle(.roundedBorder)
                        }
                        .padding(.top, 4)
                    }
                    .font(.system(size: 12))

                    if let err = draft.errorText {
                        Text(err).font(.system(size: 12)).foregroundColor(Theme.accentDanger)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
                .padding(18)
            }
            Divider().overlay(Theme.hairline)
            footerBar
        }
        .frame(minWidth: 520, minHeight: 460)
        .background(Theme.windowBg)
    }

    /// 验收清单卡片：内部行带等宽序号 + 分隔线 + 超过 2 条时的 × 删除。
    private var checklistCard: some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(Array(draft.checklist.enumerated()), id: \.offset) { idx, _ in
                if idx > 0 {
                    Divider().overlay(Theme.hairline)
                }
                HStack(spacing: 8) {
                    Text("\(idx + 1)")
                        .font(.system(size: 11, weight: .medium, design: .monospaced))
                        .foregroundColor(Theme.textTertiary)
                        .frame(width: 14)
                    TextField("第 \(idx + 1) 条验收标准", text: Binding(
                        get: { idx < draft.checklist.count ? draft.checklist[idx] : "" },
                        set: { if idx < draft.checklist.count { draft.checklist[idx] = $0 } }
                    ))
                    .textFieldStyle(.plain)
                    .font(.system(size: 12))
                    if draft.checklist.count > 2 {
                        Button {
                            draft.removeChecklistItem(at: idx)
                        } label: {
                            Image(systemName: "xmark")
                                .font(.system(size: 9, weight: .semibold))
                                .foregroundColor(Theme.textTertiary)
                                .padding(5)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .help("移除本条")
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 7)
            }
        }
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.cardBg))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.hairline, lineWidth: 1))
    }

    /// 底部独立脚条：左侧不可创建原因提示，右侧取消 + 创建任务 ⌘↩。
    private var footerBar: some View {
        HStack(spacing: 10) {
            creationHint
            Spacer(minLength: 8)
            Button("取消") { onClose() }
                .font(.system(size: 12, weight: .medium))
                .foregroundColor(Theme.textSecondary)
                .disabled(draft.submitting)
            Button {
                submit()
            } label: {
                Label("创建任务 ⌘↩", systemImage: "plus")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundColor(.white)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 6)
                    .background(RoundedRectangle(cornerRadius: 6).fill(draft.canSubmit() ? Theme.accentPrimary : Theme.textTertiary))
            }
            .buttonStyle(.plain)
            .disabled(!draft.canSubmit())
            .keyboardShortcut(.return, modifiers: [.command])
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
    }

    @ViewBuilder
    private var creationHint: some View {
        if draft.submitting {
            Text("正在创建…").font(.system(size: 11)).foregroundColor(Theme.textSecondary)
        } else if draft.zoneStatus.kind == .denied || draft.zoneStatus.kind == .error {
            Text(draft.zoneStatus.message)
                .font(.system(size: 11))
                .foregroundColor(Theme.accentDanger)
                .lineLimit(1)
                .truncationMode(.middle)
        } else if draft.title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            Text("填写标题后即可创建").font(.system(size: 11)).foregroundColor(Theme.textTertiary)
        } else if draft.projectDir.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            Text("选择项目目录后即可创建").font(.system(size: 11)).foregroundColor(Theme.textTertiary)
        } else if draft.trimmedChecklist().count < 2 {
            Text("验收清单至少 2 条").font(.system(size: 11)).foregroundColor(Theme.textTertiary)
        }
    }

    private func submit() {
        draft.errorText = nil
        let items = draft.trimmedChecklist()
        guard items.count >= 2 else {
            draft.errorText = "验收清单至少 2 条"
            return
        }
        draft.submitting = true
        store.createTask(title: draft.title.trimmingCharacters(in: .whitespacesAndNewlines),
                         projectDir: draft.projectDir.trimmingCharacters(in: .whitespacesAndNewlines),
                         zone: draft.zoneStatus.zone,
                         goal: draft.goal,
                         owner: draft.owner,
                         platform: draft.platform,
                         next: draft.next,
                         checklist: items,
                         mainId: draft.mainId,
                         autoCopyBrief: draft.autoCopyBrief) { ok, createdID in
            draft.submitting = false
            if ok {
                onCreated(createdID)
            } else {
                draft.errorText = store.actionError?.displayText ?? "创建失败"
            }
        }
    }
}

// 独立新建任务窗口：标准 NSWindow 里弹 NSOpenPanel 不会因 Popover 失焦而销毁。
@MainActor
final class NewTaskWindowController: NSObject, NSWindowDelegate {
    private let store: BoardStore
    private var window: NSWindow?
    private var draft = NewTaskDraft()
    private var contextID = ""
    private var savedDrafts: [String: NewTaskDraft] = [:]
    var onWindowClosed: ((NSWindow) -> Void)?
    var onCreated: ((String?) -> Void)?

    init(store: BoardStore) {
        self.store = store
    }

    func show(main: MainLineInfo? = nil) {
        guard !draft.submitting else { bringToFront(); return }
        let key = main?.id ?? ""
        if key != contextID {
            // 按入口保留未提交草稿，避免把别的主线甚至别的分区的内容带到当前项目。
            savedDrafts[contextID] = draft
            draft = savedDrafts.removeValue(forKey: key) ?? NewTaskDraft()
            contextID = key
        }
        if let main, draft.projectDir.isEmpty {
            draft.mainId = main.id
            draft.projectDir = main.projectDir
        }
        draft.errorText = nil
        draft.resolveZone(store: store, immediate: true)
        let view = NewTaskView(
            store: store, draft: draft,
            onClose: { [weak self] in self?.close() },
            onCreated: { [weak self] createdID in
                self?.draft.reset()
                self?.close()
                self?.onCreated?(createdID)
            }
        )
        if let hosting = window?.contentViewController as? NSHostingController<NewTaskView> {
            hosting.rootView = view
        } else {
            let hosting = NSHostingController(rootView: view)
            let w = NSWindow(contentViewController: hosting)
            w.title = "新建任务"
            w.styleMask = [.titled, .closable, .miniaturizable, .resizable]
            w.setContentSize(NSSize(width: 520, height: 500))
            w.isReleasedWhenClosed = false
            w.delegate = self
            w.center()
            window = w
        }
        NSApp.setActivationPolicy(.regular)
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func close() {
        window?.close()
    }

    func windowWillClose(_ notification: Notification) {
        if let w = notification.object as? NSWindow {
            onWindowClosed?(w)
        }
    }

    func isVisible(excluding: NSWindow? = nil) -> Bool {
        guard let w = window else { return false }
        if let excluding, w === excluding { return false }
        return w.isVisible || w.isMiniaturized
    }

    func bringToFront() {
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }
}

// 两种新建表单共用实时分区检查与目录选择器。
struct ProjectDirectoryFields: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var draft: NewTaskDraft

    var body: some View {
        // 项目目录 + 实时分区徽章。
        VStack(alignment: .leading, spacing: 5) {
            Text("项目目录")
                .font(.system(size: 11, weight: .medium))
                .foregroundColor(Theme.textSecondary)
            HStack(spacing: 8) {
                TextField("选择或粘贴项目目录（必填）", text: $draft.projectDir)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(size: 12))
                    .onChange(of: draft.projectDir) { _, _ in
                        draft.handleProjectDirChange(store: store)
                    }
                Button {
                    chooseDirectory()
                } label: {
                    Text("选择目录…")
                        .font(.system(size: 11, weight: .medium))
                        .padding(.horizontal, 10)
                        .padding(.vertical, 5)
                        .background(RoundedRectangle(cornerRadius: 6).fill(Theme.cardBg))
                        .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.strongBorder, lineWidth: 1))
                }
                .buttonStyle(.plain)
            }
            zoneBadge
        }
    }

    @ViewBuilder
    private var zoneBadge: some View {
        switch draft.zoneStatus.kind {
        case .idle:
            capsuleBadge(text: "未选择目录", systemImage: "folder.badge.questionmark", tint: Theme.textSecondary,
                         background: Theme.subtleBg)
        case .checking:
            capsuleBadge(text: draft.zoneStatus.message, systemImage: "hourglass", tint: Theme.textSecondary,
                         background: Theme.subtleBg)
        case .ok:
            capsuleBadge(text: draft.zoneStatus.message, systemImage: "checkmark.seal.fill", tint: Theme.accentSuccess,
                         background: Theme.accentSuccessSoft)
        case .denied:
            capsuleBadge(text: draft.zoneStatus.message, systemImage: "xmark.octagon.fill", tint: Theme.accentDanger,
                         background: Theme.accentDangerSoft)
        case .error:
            capsuleBadge(text: draft.zoneStatus.message, systemImage: "exclamationmark.triangle.fill", tint: Theme.accentDanger,
                         background: Theme.accentDangerSoft)
        }
    }

    private func capsuleBadge(text: String, systemImage: String, tint: Color, background: Color) -> some View {
        HStack(spacing: 5) {
            Image(systemName: systemImage).font(.system(size: 10))
            Text(text).font(.system(size: 11, weight: .medium)).lineLimit(1).truncationMode(.middle)
        }
        .foregroundColor(tint)
        .padding(.horizontal, 9)
        .padding(.vertical, 4)
        .background(Capsule().fill(background))
    }

    private func chooseDirectory() {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        panel.prompt = "选择"
        if panel.runModal() == .OK, let url = panel.url {
            draft.projectDir = url.path
            draft.resolveZone(store: store, immediate: true)
        }
    }
}
