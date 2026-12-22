import Foundation

// 纯逻辑：顶栏 5 态、Popover 三组、主窗口四列、筛选搜索、FSEvent 白名单与快照版本门。
// 不引入 AppKit / SwiftUI，可直接编进纯 CLT 单测。

enum BadgeColor: String, Equatable {
    case orange
    case gray
    case red
    case normal
}

struct BadgeState: Equatable {
    let text: String
    let color: BadgeColor
    let isError: Bool
}

enum BoardStatus {
    static let todo = "待开始"
    static let doing = "进行中"
    static let review = "待验收"
    static let paused = "已暂停"
    static let done = "已完成"
}

struct TaskGroup: Equatable {
    let title: String
    let tasks: [TaskItem]
}

struct KanbanColumn: Equatable {
    let title: String
    let status: String
    let tasks: [TaskItem]
}

enum BoardLogic {
    /// 顶栏 5 态：有待验收（橙）→ 进行中 → 待开始 → 空看板（灰）→ 看板异常（红）。
    static func badge(snapshot: Snapshot?, error: AppError?) -> BadgeState {
        if error != nil {
            return BadgeState(text: "看板异常", color: .red, isError: true)
        }
        guard let snap = snapshot else {
            return BadgeState(text: "看板 0", color: .gray, isError: false)
        }
        let active = snap.tasks.filter { $0.status != BoardStatus.paused }
        let review = active.filter { $0.status == BoardStatus.review }.count
        let doing = active.filter { $0.status == BoardStatus.doing }.count
        let todo = active.filter { $0.status == BoardStatus.todo }.count
        if review > 0 {
            return BadgeState(text: "待验 \(review) · 进行中 \(doing)", color: .orange, isError: false)
        }
        if doing > 0 {
            return BadgeState(text: "进行中 \(doing)", color: .normal, isError: false)
        }
        if todo > 0 {
            return BadgeState(text: "待开始 \(todo)", color: .normal, isError: false)
        }
        return BadgeState(text: "看板 0", color: .gray, isError: false)
    }

    /// Popover 三组：待验收 / 进行中 / 待开始（与状态机 1:1，空组隐藏；已暂停不在速览组内）。
    static func popoverGroups(_ tasks: [TaskItem]) -> [TaskGroup] {
        let review = tasks.filter { $0.status == BoardStatus.review }.sorted(by: idLess)
        let doing = tasks.filter { $0.status == BoardStatus.doing }.sorted(by: idLess)
        let todo = tasks.filter { $0.status == BoardStatus.todo }.sorted(by: idLess)
        var out: [TaskGroup] = []
        if !review.isEmpty { out.append(TaskGroup(title: "待验收（\(review.count)）", tasks: review)) }
        if !doing.isEmpty { out.append(TaskGroup(title: "进行中（\(doing.count)）", tasks: doing)) }
        if !todo.isEmpty { out.append(TaskGroup(title: "待开始（\(todo.count)）", tasks: todo)) }
        return out
    }

    /// 主窗口四列：待开始 / 进行中 / 待验收 / 已暂停。
    static func kanbanColumns(_ tasks: [TaskItem]) -> [KanbanColumn] {
        [BoardStatus.todo, BoardStatus.doing, BoardStatus.review, BoardStatus.paused].map { status in
            let items = tasks.filter { $0.status == status }.sorted(by: idLess)
            return KanbanColumn(title: status, status: status, tasks: items)
        }
    }

    /// 按分区、责任方、关键词筛选；关键词匹配编号、标题、目标、平台、下一步（不区分大小写）。
    static func filter(_ tasks: [TaskItem], zone: String = "", owner: String = "", query: String = "") -> [TaskItem] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return tasks.filter { t in
            if !zone.isEmpty && t.zone != zone { return false }
            if !owner.isEmpty && t.owner != owner { return false }
            if !q.isEmpty {
                let haystack = [t.id, t.title, t.goal, t.platform, t.next].joined(separator: "\n").lowercased()
                if !haystack.contains(q) { return false }
            }
            return true
        }.sorted(by: idLess)
    }

    static func idLess(_ a: TaskItem, _ b: TaskItem) -> Bool {
        let na = Int(a.id.dropFirst(2)) ?? Int.max
        let nb = Int(b.id.dropFirst(2)) ?? Int.max
        if na != nb { return na < nb }
        return a.id < b.id
    }
}

/// FSEvent 白名单：只放行 dataDir 下的 tasks/T-*.md 与 archive/{done,paused}/T-*.md，以及 config 文件本身。
/// .lock、.tmp、counter.txt 一律忽略，避免写盘触发自身死循环。
enum WatchFilter {
    static func isRelevant(path: String, dataDir: String, configPath: String) -> Bool {
        if !configPath.isEmpty && path == configPath { return true }
        let base = dataDir.hasSuffix("/") ? dataDir : dataDir + "/"
        guard !dataDir.isEmpty, path.hasPrefix(base) else { return false }
        let rel = String(path.dropFirst(base.count))
        let parts = rel.split(separator: "/", omittingEmptySubsequences: false)
        func isTaskFile(_ s: Substring) -> Bool {
            let str = String(s)
            return str.hasPrefix("T-") && str.hasSuffix(".md") && str.count > 5
        }
        if parts.count == 2, parts[0] == "tasks" {
            return isTaskFile(parts[1])
        }
        if parts.count == 3, parts[0] == "archive", (parts[1] == "done" || parts[1] == "paused") {
            return isTaskFile(parts[2])
        }
        return false
    }
}

/// 快照版本门：单飞 + stateVersion，丢弃在写操作或更新快照之后才返回的旧快照。
struct SnapshotGate {
    private(set) var stateVersion: UInt64 = 0
    private(set) var isLoading = false
    private(set) var pendingReload = false

    /// 开始一次快照；若已有快照在飞，合并为一次 pendingReload 并返回 nil。
    mutating func beginSnapshot() -> UInt64? {
        if isLoading {
            pendingReload = true
            return nil
        }
        isLoading = true
        return stateVersion
    }

    /// 写操作开始时调用，让在飞的旧快照作废。
    mutating func noteMutation() {
        stateVersion &+= 1
    }

    /// 快照返回：只有开始以来的版本没变才允许应用；顺带消费合并的刷新请求。
    mutating func finishSnapshot(startVersion: UInt64) -> (apply: Bool, reloadAgain: Bool) {
        isLoading = false
        let apply = startVersion == stateVersion
        let again = pendingReload
        pendingReload = false
        return (apply, again)
    }
}

/// 可选的本地调试日志：只有设置 AGENTBOARD_DEBUG_LOG 环境变量时才写入文件。
enum DebugLog {
    static func append(path: String, line: String) {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let text = "\(formatter.string(from: Date())) \(line)\n"
        guard let data = text.data(using: .utf8) else { return }
        let url = URL(fileURLWithPath: path)
        if !FileManager.default.fileExists(atPath: path) {
            FileManager.default.createFile(atPath: path, contents: nil)
        }
        if let handle = try? FileHandle(forWritingTo: url) {
            _ = try? handle.seekToEnd()
            _ = try? handle.write(contentsOf: data)
            try? handle.close()
        }
    }
}
