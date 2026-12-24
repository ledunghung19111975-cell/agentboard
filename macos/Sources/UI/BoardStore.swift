import Foundation
import Combine
import AppKit
import UniformTypeIdentifiers

// @MainActor ObservableObject 持有全部界面状态；SwiftUI View 不使用会被 SwiftUIMacros 展开的宏属性。
@MainActor
final class BoardStore: ObservableObject {
    @Published private(set) var snapshot: Snapshot?
    @Published private(set) var loadError: AppError?
    @Published private(set) var actionNotice: String?
    @Published private(set) var actionError: AppError?
    @Published private(set) var isBusy = false

    // 历史归档浏览器状态：独立请求序号防旧搜索结果覆盖新结果，不占用 isBusy、不干扰主看板快照门禁。
    @Published private(set) var archivedTasks: [TaskItem] = []
    @Published private(set) var archivedTotal: Int = 0
    @Published private(set) var isLoadingArchived = false
    @Published private(set) var archivedError: AppError?
    private var archivedRequestSerial = 0

    @Published var showTodoInBadge = UserDefaults.standard.bool(forKey: "menubarShowsTodoCount") {
        didSet {
            UserDefaults.standard.set(showTodoInBadge, forKey: "menubarShowsTodoCount")
            onStateChange?()
        }
    }
    @Published private(set) var inspectedTimeline: MainLineTimeline?
    @Published private(set) var isLoadingTimeline = false
    @Published private(set) var timelineError: AppError?
    private var timelineRequestSerial = 0

    var mainLines: [MainLineSummary] { snapshot?.mainLines ?? [] }
    func availableMains(in zone: String) -> [MainLineInfo] {
        mainLines.map(\.info).filter { $0.isActive && $0.zone == zone }
    }

    private let engine: EngineClient
    private var gate = SnapshotGate()
    private var noticeDismissTask: Task<Void, Never>?
    var onStateChange: (() -> Void)?
    var onSnapshot: ((Snapshot) -> Void)?

    init(engine: EngineClient = EngineClient()) {
        self.engine = engine
    }

    var configPath: String {
        if let p = snapshot?.configPath { return p }
        if let xdg = ProcessInfo.processInfo.environment["XDG_CONFIG_HOME"], !xdg.isEmpty {
            return xdg + "/agentboard/config.toml"
        }
        return FileManager.default.homeDirectoryForCurrentUser.path + "/.config/agentboard/config.toml"
    }

    var dataDir: String {
        if let d = snapshot?.dataDir { return d }
        if let xdg = ProcessInfo.processInfo.environment["XDG_DATA_HOME"], !xdg.isEmpty {
            return xdg + "/agentboard"
        }
        return FileManager.default.homeDirectoryForCurrentUser.path + "/.local/share/agentboard"
    }

    func log(_ line: String) {
        guard let path = ProcessInfo.processInfo.environment["AGENTBOARD_DEBUG_LOG"], !path.isEmpty else { return }
        DebugLog.append(path: path, line: line)
    }

    func clearFeedback() {
        noticeDismissTask?.cancel()
        noticeDismissTask = nil
        actionNotice = nil
        actionError = nil
        onStateChange?()
    }

    private func setNotice(_ text: String, autoDismiss: Bool = true) {
        noticeDismissTask?.cancel()
        noticeDismissTask = nil
        actionNotice = text
        guard autoDismiss else { return }
        noticeDismissTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 3_000_000_000)
            guard !Task.isCancelled, let self else { return }
            if self.actionNotice == text {
                self.actionNotice = nil
                self.onStateChange?()
            }
        }
    }

    /// 单飞刷新：在飞的旧快照若在写操作或更新快照之后才返回，会被版本门丢弃。
    func refresh(source: String = "manual") {
        log("refresh:\(source)")
        guard let startVersion = gate.beginSnapshot(isMutating: isBusy) else { return }
        Task { [weak self] in
            guard let self else { return }
            do {
                let snap = try await self.engine.request(op: "snapshot", params: ["include_paused": true], as: Snapshot.self)
                let verdict = self.gate.finishSnapshot(startVersion: startVersion)
                if verdict.apply {
                    self.snapshot = snap
                    self.loadError = nil
                    let badge = BoardLogic.badge(snapshot: snap, error: nil, showTodoInBadge: self.showTodoInBadge)
                    self.log("state:\(badge.text)")
                    self.onSnapshot?(snap)
                    self.onStateChange?()
                }
                if verdict.reloadAgain { self.refresh(source: "pending") }
            } catch {
                let appError = (error as? AppError) ?? AppError(code: "INTERNAL", message: error.localizedDescription, hint: nil)
                let verdict = self.gate.finishSnapshot(startVersion: startVersion)
                if verdict.apply {
                    self.loadError = appError
                    self.log("state:看板异常 code=\(appError.code)")
                    self.onStateChange?()
                }
                if verdict.reloadAgain { self.refresh(source: "pending") }
            }
        }
    }

    private func performMutation<T: Decodable & Sendable>(_ op: String, params: [String: Any], as type: T.Type,
                                               onSuccess: @escaping (T) -> Void,
                                               onFailure: ((AppError) -> Void)? = nil) {
        if isBusy {
            let err = AppError(code: "BUSY", message: "上一项操作仍在处理中，请稍候", hint: nil)
            actionError = err
            onFailure?(err)
            return
        }
        gate.noteMutation()
        noticeDismissTask?.cancel()
        noticeDismissTask = nil
        actionNotice = nil
        actionError = nil
        isBusy = true
        log("mutate:\(op)")
        Task { [weak self] in
            guard let self else { return }
            do {
                let value = try await self.engine.request(op: op, params: params, as: T.self)
                // 标记写入完成，先交付结果（含接力选中），然后刷新。
                self.gate.noteMutation()
                self.isBusy = false
                onSuccess(value)
                self.refresh(source: "after-\(op)")
            } catch {
                let appError = (error as? AppError) ?? AppError(code: "INTERNAL", message: error.localizedDescription, hint: nil)
                if appError.code == "TIMEOUT" {
                    // 超时情况下写盘可能已经完成，同样推进版本号作废在飞旧快照。
                    self.gate.noteMutation()
                }
                self.isBusy = false
                self.actionError = appError
                self.log("action-error:\(op) \(appError.code)")
                onFailure?(appError)
                self.refresh(source: "after-error")
            }
        }
    }

    func resolveZone(dir: String) async -> Result<ResolveZoneResult, AppError> {
        do {
            let r = try await engine.request(op: "resolve_zone", params: ["dir": dir], as: ResolveZoneResult.self)
            return .success(r)
        } catch let e as AppError {
            return .failure(e)
        } catch {
            return .failure(AppError(code: "INTERNAL", message: error.localizedDescription, hint: nil))
        }
    }

    // MARK: - 历史归档（list_archived）

    /// 加载 archive/done/ 的历史任务；独立请求序号保证只有最新一次筛选的结果会落地。
    func loadArchived(zone: String = "", query: String = "", voided: Bool? = nil, limit: Int = 100) {
        archivedRequestSerial += 1
        let requestID = archivedRequestSerial
        isLoadingArchived = true
        var params: [String: Any] = ["zone": zone, "query": query, "limit": limit]
        if let voided {
            params["voided"] = voided
        } else {
            params["voided"] = NSNull()
        }
        log("list_archived:\(requestID)")
        Task { [weak self] in
            guard let self else { return }
            do {
                let res = try await self.engine.request(op: "list_archived", params: params, as: ArchivedListResult.self)
                guard requestID == self.archivedRequestSerial else { return }
                self.archivedTasks = res.tasks
                self.archivedTotal = res.total
                self.archivedError = nil
                self.isLoadingArchived = false
            } catch {
                guard requestID == self.archivedRequestSerial else { return }
                self.archivedError = (error as? AppError) ?? AppError(code: "INTERNAL", message: error.localizedDescription, hint: nil)
                self.isLoadingArchived = false
            }
        }
    }

    func createTask(title: String, projectDir: String, zone: String, goal: String, owner: String, platform: String,
                    next: String, checklist: [String], mainId: String, autoCopyBrief: Bool, completion: @escaping (Bool, String?) -> Void) {
        let params: [String: Any] = [
            "title": title, "project_dir": projectDir, "zone": zone, "goal": goal,
            "owner": owner, "platform": platform, "next": next, "checklist": checklist, "main_id": mainId,
        ]
        performMutation("create", params: params, as: TaskItem.self, onSuccess: { [weak self] task in
            guard let self else { return }
            if autoCopyBrief { self.copyToPasteboard(task.brief) }
            self.setNotice(autoCopyBrief ? "已建卡 \(task.id)，任务书已复制到剪贴板" : "已建卡 \(task.id)")
            self.onStateChange?()
            completion(true, task.id)
        }, onFailure: { _ in completion(false, nil) })
    }

    func startTask(task: TaskItem, platform: String, next: String, completion: ((Bool) -> Void)? = nil) {
        let params: [String: Any] = [
            "id": task.id, "expected_sha256": task.sha256,
            "platform": platform, "next": next,
        ]
        performMutation("start", params: params, as: TaskItem.self, onSuccess: { [weak self] updated in
            self?.setNotice(updated.platform.isEmpty ? "已开工 \(updated.id)" : "已开工 \(updated.id)（\(updated.platform)）")
            self?.onStateChange?()
            completion?(true)
        }, onFailure: { _ in completion?(false) })
    }

    func submitTask(task: TaskItem, platform: String, summary: String, verification: String, artifacts: [String],
                    completion: ((Bool) -> Void)? = nil) {
        let params: [String: Any] = [
            "id": task.id, "expected_sha256": task.sha256,
            "platform": platform, "summary": summary, "verification": verification,
            "artifacts": artifacts,
        ]
        performMutation("submit", params: params, as: TaskItem.self, onSuccess: { [weak self] updated in
            self?.setNotice("已提交待验收 \(updated.id)")
            self?.onStateChange?()
            completion?(true)
        }, onFailure: { _ in completion?(false) })
    }

    func acceptTask(id: String, sha: String, followUp: FollowUpDraft,
                    onOutcome: @escaping (AcceptOutcome) -> Void) {
        guard followUp.valid else { return }
        var params: [String: Any] = ["id": id, "expected_sha256": sha, "confirm_id": id]
        if let follow = followUp.parameters { params["follow_up"] = follow }
        performMutation("accept", params: params, as: AcceptOutcome.self, onSuccess: { [weak self] result in
            guard let self else { return }
            var text = "已验收归档 \(result.id)"
            if let next = result.spawned {
                text += " → 已创建 \(next.id)（\(next.status)）"
                if result.inheritedMainDropped { text += "，原主线已完结或缺失，已转独立卡" }
                if next.status == BoardStatus.todo && followUp.copyBrief {
                    self.copyToPasteboard(next.brief)
                    text += "，任务书已复制"
                }
            }
            self.setNotice(text)
            self.onStateChange?()
            onOutcome(result)
        })
    }

    func batchAcceptTasks(_ tasks: [TaskItem], completion: ((Bool) -> Void)? = nil) {
        let items = tasks.map { ["id": $0.id, "expected_sha256": $0.sha256] }
        performMutation("batch_accept", params: ["items": items], as: BatchAcceptResult.self, onSuccess: { [weak self] result in
            self?.setNotice("已批量验收通过 \(result.count) 项")
            self?.onStateChange?()
            completion?(true)
        }, onFailure: { _ in completion?(false) })
    }

    func setTaskMain(id: String, sha: String, mainId: String) {
        let params = ["id": id, "expected_sha256": sha, "main_id": mainId]
        performMutation("set_main", params: params, as: TaskItem.self, onSuccess: { [weak self] item in
            self?.setNotice(item.mainId.isEmpty ? "已解除主线绑定" : "已挂载到 \(item.mainId)")
        })
    }

    func loadMainTimeline(id: String) {
        timelineRequestSerial += 1
        let serial = timelineRequestSerial
        if inspectedTimeline?.main.id != id { inspectedTimeline = nil }
        isLoadingTimeline = true
        timelineError = nil
        Task { [weak self] in
            guard let self else { return }
            defer { if serial == self.timelineRequestSerial { self.isLoadingTimeline = false } }
            do {
                let value = try await self.engine.request(op: "main_timeline", params: ["id": id], as: MainLineTimeline.self)
                guard serial == self.timelineRequestSerial else { return }
                self.inspectedTimeline = value
            } catch {
                guard serial == self.timelineRequestSerial else { return }
                self.inspectedTimeline = nil
                self.timelineError = (error as? AppError) ?? AppError(code: "INTERNAL", message: error.localizedDescription, hint: nil)
            }
        }
    }

    func createMain(title: String, goal: String, dir: String, zone: String, completion: @escaping (MainLineInfo) -> Void) {
        performMutation("main_create", params: ["title": title, "goal": goal, "project_dir": dir, "zone": zone],
                        as: MainLineInfo.self, onSuccess: completion)
    }

    func editMain(_ main: MainLineInfo, title: String, goal: String, completion: @escaping (MainLineInfo) -> Void) {
        performMutation("main_edit", params: ["id": main.id, "expected_sha256": main.sha256, "title": title, "goal": goal],
                        as: MainLineInfo.self, onSuccess: completion)
    }

    func finishMain(_ main: MainLineInfo) {
        performMutation("main_finish", params: ["id": main.id, "expected_sha256": main.sha256],
                        as: MainLineInfo.self, onSuccess: { [weak self] in self?.setNotice("已完结 \($0.id)，子卡保留原状态") })
    }

    func reopenMain(_ main: MainLineInfo) {
        performMutation("main_reopen", params: ["id": main.id, "expected_sha256": main.sha256],
                        as: MainLineInfo.self, onSuccess: { [weak self] in self?.setNotice("已重新激活 \($0.id)") })
    }

    func reject(task: TaskItem, reason: String, copyBrief: Bool, completion: ((Bool) -> Void)? = nil) {
        let params: [String: Any] = ["id": task.id, "expected_sha256": task.sha256, "reason": reason]
        performMutation("reject", params: params, as: TaskItem.self, onSuccess: { [weak self] updated in
            guard let self else { return }
            if copyBrief { self.copyToPasteboard(updated.brief) }
            self.setNotice(copyBrief ? "已打回 \(updated.id)，返工任务书已复制" : "已打回 \(updated.id)")
            self.onStateChange?()
            completion?(true)
        }, onFailure: { _ in completion?(false) })
    }

    func pauseTask(task: TaskItem, reason: String, resumeWhen: String, completion: ((Bool) -> Void)? = nil) {
        let params: [String: Any] = [
            "id": task.id, "expected_sha256": task.sha256,
            "reason": reason, "resume_when": resumeWhen,
        ]
        performMutation("pause", params: params, as: SimpleResult.self, onSuccess: { [weak self] result in
            self?.setNotice("已暂停 \(result.id)")
            self?.onStateChange?()
            completion?(true)
        }, onFailure: { _ in completion?(false) })
    }

    func resumeTask(task: TaskItem, completion: ((Bool) -> Void)? = nil) {
        let params: [String: Any] = ["id": task.id, "expected_sha256": task.sha256]
        performMutation("resume", params: params, as: TaskItem.self, onSuccess: { [weak self] updated in
            self?.setNotice("已恢复 \(updated.id) 到进行中")
            self?.onStateChange?()
            completion?(true)
        }, onFailure: { _ in completion?(false) })
    }

    func voidTask(task: TaskItem, reason: String, completion: ((Bool) -> Void)? = nil) {
        let params: [String: Any] = ["id": task.id, "expected_sha256": task.sha256, "reason": reason]
        performMutation("void", params: params, as: SimpleResult.self, onSuccess: { [weak self] result in
            self?.setNotice("已作废 \(result.id)（编号不回收）")
            self?.onStateChange?()
            completion?(true)
        }, onFailure: { _ in completion?(false) })
    }

    /// 人工轻量编辑：标题、目标、下一步与验收清单文本；勾选状态只能经 sourceIndex 从原条款继承。
    /// CAS 由引擎强制校验 expected_sha256；失败时调用方保留草稿。
    func editTask(task: TaskItem, title: String, goal: String, next: String,
                  checklist: [(sourceIndex: Int?, text: String)],
                  completion: ((Bool) -> Void)? = nil) {
        let items: [[String: Any]] = checklist.map { item in
            var dict: [String: Any] = ["text": item.text]
            if let source = item.sourceIndex { dict["source_index"] = source }
            return dict
        }
        let params: [String: Any] = [
            "id": task.id, "expected_sha256": task.sha256,
            "title": title, "goal": goal, "next": next, "checklist": items,
        ]
        performMutation("edit", params: params, as: TaskItem.self, onSuccess: { [weak self] updated in
            self?.setNotice("已更新 \(updated.id)")
            self?.onStateChange?()
            completion?(true)
        }, onFailure: { _ in completion?(false) })
    }

    /// 判断产物是否可能被系统直接执行/安装/触发脚本（防无扩展名 +x 与 .terminal/.scptd 等绕过）。
    private static func isRiskyArtifact(_ url: URL) -> Bool {
        let ext = url.pathExtension.lowercased()
        let riskyExts: Set<String> = [
            "app", "command", "tool", "sh", "zsh", "bash", "scpt", "scptd", "applescript",
            "osa", "action", "workflow", "terminal", "pkg", "mpkg", "dmg", "xip", "jar",
            "plugin", "bundle", "prefpane", "webloc", "inetloc", "fileloc", "py", "rb", "pl",
        ]
        if riskyExts.contains(ext) { return true }
        if let values = try? url.resourceValues(forKeys: [.isDirectoryKey, .isExecutableKey, .isApplicationKey, .contentTypeKey]) {
            if values.isApplication == true { return true }
            if values.isDirectory == false && values.isExecutable == true { return true }
            if let ut = values.contentType {
                let riskyTypes: [UTType] = [.executable, .shellScript, .script, .diskImage]
                if riskyTypes.contains(where: { ut.conforms(to: $0) }) { return true }
            }
        }
        return false
    }

    /// 打开产物（1-based 序号）：走 Go 7 步安全校验；对可执行/脚本/安装包改为访达定位，绝不静默运行。
    func openArtifact(task: TaskItem, index: Int = 1) {
        actionError = nil
        actionNotice = nil
        Task { [weak self] in
            guard let self else { return }
            do {
                let res = try await self.engine.request(op: "resolve_artifact", params: ["id": task.id, "index": index], as: ResolveArtifactResult.self)
                let url = URL(fileURLWithPath: res.path)
                if BoardStore.isRiskyArtifact(url) {
                    NSWorkspace.shared.activateFileViewerSelecting([url])
                    self.setNotice("为安全起见，已在访达定位 \(url.lastPathComponent)")
                    return
                }
                if NSWorkspace.shared.open(url) {
                    self.setNotice("已打开 \(url.lastPathComponent)")
                } else {
                    self.actionError = AppError(code: "OPEN_FAILED", message: "系统无法打开：\(res.path)", hint: "可尝试点「访达」定位查看")
                }
            } catch {
                self.actionError = (error as? AppError) ?? AppError(code: "INTERNAL", message: error.localizedDescription, hint: nil)
            }
        }
    }

    func revealArtifact(task: TaskItem, index: Int = 1) {
        actionError = nil
        actionNotice = nil
        Task { [weak self] in
            guard let self else { return }
            do {
                let res = try await self.engine.request(op: "resolve_artifact", params: ["id": task.id, "index": index], as: ResolveArtifactResult.self)
                let url = URL(fileURLWithPath: res.path)
                NSWorkspace.shared.activateFileViewerSelecting([url])
                self.setNotice("已在访达定位 \(url.lastPathComponent)")
            } catch {
                self.actionError = (error as? AppError) ?? AppError(code: "INTERNAL", message: error.localizedDescription, hint: nil)
            }
        }
    }

    /// QuickLook 快速预览（1-based 序号）：必须先过 Go 7 步安全校验，可执行/脚本/安装包绝不预览，降级为访达定位。
    func previewArtifact(task: TaskItem, index: Int = 1) {
        actionError = nil
        actionNotice = nil
        Task { [weak self] in
            guard let self else { return }
            do {
                let res = try await self.engine.request(op: "resolve_artifact", params: ["id": task.id, "index": index], as: ResolveArtifactResult.self)
                let url = URL(fileURLWithPath: res.path)
                if BoardStore.isRiskyArtifact(url) {
                    NSWorkspace.shared.activateFileViewerSelecting([url])
                    self.setNotice("为安全起见，不支持直接预览可执行文件，已在访达定位 \(url.lastPathComponent)")
                    return
                }
                QuickLookCoordinator.shared.preview(url: url)
            } catch {
                self.actionError = (error as? AppError) ?? AppError(code: "INTERNAL", message: error.localizedDescription, hint: nil)
            }
        }
    }

    func openConfigFile() {
        let url = URL(fileURLWithPath: configPath)
        let fm = FileManager.default
        if fm.fileExists(atPath: url.path) {
            if !NSWorkspace.shared.open(url) {
                NSWorkspace.shared.activateFileViewerSelecting([url])
            }
        } else {
            let parent = url.deletingLastPathComponent()
            if fm.fileExists(atPath: parent.path) {
                if !NSWorkspace.shared.open(parent) {
                    actionError = AppError(code: "OPEN_FAILED", message: "配置文件尚不存在，且无法打开目录：\(parent.path)", hint: nil)
                }
            } else {
                actionError = AppError(code: "OPEN_FAILED", message: "配置文件尚不存在：\(url.path)", hint: nil)
            }
        }
    }

    func openDataDir() {
        let url = URL(fileURLWithPath: dataDir)
        if FileManager.default.fileExists(atPath: url.path) {
            if !NSWorkspace.shared.open(url) {
                actionError = AppError(code: "OPEN_FAILED", message: "无法打开数据目录：\(url.path)", hint: nil)
            }
        } else {
            actionError = AppError(code: "OPEN_FAILED", message: "数据目录尚不存在：\(url.path)", hint: nil)
        }
    }

    func revealDirectory(_ path: String) {
        var isDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: path, isDirectory: &isDir), isDir.boolValue else {
            actionError = AppError(code: "OPEN_FAILED", message: "目录不存在：\(path)", hint: nil)
            return
        }
        // 项目路径也可能是应用包。定位时只让访达选中它。
        NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
    }

    func openDirectory(_ path: String) {
        let url = URL(fileURLWithPath: path)
        if FileManager.default.fileExists(atPath: url.path) {
            if !NSWorkspace.shared.open(url) {
                actionError = AppError(code: "OPEN_FAILED", message: "无法打开目录：\(path)", hint: nil)
            }
        } else {
            actionError = AppError(code: "OPEN_FAILED", message: "目录不存在：\(path)", hint: nil)
        }
    }

    func copyBrief(_ task: TaskItem) {
        copyToPasteboard(task.brief)
        setNotice("已复制 \(task.id) 的任务书")
        onStateChange?()
    }

    func copyToPasteboard(_ text: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }

    func showNotice(_ text: String) {
        actionError = nil
        setNotice(text)
        onStateChange?()
    }

    func showError(_ err: AppError) {
        noticeDismissTask?.cancel()
        noticeDismissTask = nil
        actionNotice = nil
        actionError = err
        onStateChange?()
    }
}
