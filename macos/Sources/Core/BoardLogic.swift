import CoreGraphics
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

enum PopoverLayoutMode: String, Equatable {
    case auto, grouped, flat
}

struct ReviewCluster: Equatable, Identifiable {
    let id: String
    let title: String
    let isMainLine: Bool
    let tasks: [TaskItem]
    let latestTask: TaskItem

    var batchUnavailableReason: String? {
        if tasks.count > 50 { return "单次最多验收 50 项，请先逐项处理" }
        if tasks.contains(where: { $0.zone != latestTask.zone }) { return "不同分区的任务请逐项验收" }
        return nil
    }

    var idPreview: String {
        let prefix = tasks.prefix(4).map(\.id).joined(separator: "、")
        return tasks.count > 4 ? "\(prefix) 等 \(tasks.count) 项" : prefix
    }

    /// 两次分组都已按编号排序。只认用户展开确认条时看见的那批编号和版本。
    func matches(_ current: ReviewCluster) -> Bool {
        id == current.id && tasks.elementsEqual(current.tasks) {
            $0.id == $1.id && $0.sha256 == $1.sha256
        }
    }
}

struct KanbanColumn: Equatable {
    let title: String
    let status: String
    let tasks: [TaskItem]
}

enum MainFilter: Equatable {
    case all, unassigned, main(String)
}

enum BoardLogic {
    /// 顶栏 5 态：有待验收（橙）→ 进行中 → 待开始 → 空看板（灰）→ 看板异常（红）。
    static func badge(snapshot: Snapshot?, error: AppError?, showTodoInBadge: Bool = false) -> BadgeState {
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
        if showTodoInBadge && todo > 0 {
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

    static func popoverReviewClusters(_ tasks: [TaskItem]) -> [ReviewCluster] {
        let reviews = tasks.filter { $0.status == BoardStatus.review }.sorted(by: idLess)
        let buckets = Dictionary(grouping: reviews) { task in
            task.mainId.isEmpty ? "dir:\(task.projectDir)" : "main:\(task.mainId)"
        }
        let dirs = Set(reviews.filter { $0.mainId.isEmpty }.map(\.projectDir))
        let byName = Dictionary(grouping: dirs) { ($0 as NSString).lastPathComponent }
        return buckets.compactMap { key, members -> ReviewCluster? in
            guard let latest = members.last else { return nil }
            let main = !latest.mainId.isEmpty
            let title: String
            if main {
                title = members.last(where: { !$0.mainTitle.isEmpty })?.mainTitle ?? latest.mainId
            } else {
                let path = latest.projectDir as NSString
                let leaf = path.lastPathComponent
                let parent = (path.deletingLastPathComponent as NSString).lastPathComponent
                if leaf.isEmpty {
                    title = "未归类目录"
                } else if (byName[leaf]?.count ?? 0) > 1, !parent.isEmpty, parent != "/" {
                    title = "\(parent)/\(leaf)"
                } else {
                    title = leaf
                }
            }
            return ReviewCluster(id: key, title: title, isMainLine: main, tasks: members, latestTask: latest)
        }.sorted {
            if $0.latestTask.id == $1.latestTask.id { return $0.id < $1.id }
            return idLess($1.latestTask, $0.latestTask)
        }
    }

    static func effectiveGrouped(mode: PopoverLayoutMode, reviewTasks: [TaskItem], clusters: [ReviewCluster]) -> Bool {
        switch mode {
        case .grouped: return true
        case .flat: return false
        case .auto: return reviewTasks.count > 4 && clusters.contains { $0.tasks.count >= 2 }
        }
    }

    /// 主窗口四列：待开始 / 进行中 / 待验收 / 已暂停。
    static func kanbanColumns(_ tasks: [TaskItem]) -> [KanbanColumn] {
        [BoardStatus.todo, BoardStatus.doing, BoardStatus.review, BoardStatus.paused].map { status in
            let items = tasks.filter { $0.status == status }.sorted(by: idLess)
            return KanbanColumn(title: status, status: status, tasks: items)
        }
    }

    /// 按分区、责任方、关键词筛选；关键词匹配编号、标题、目标、平台、下一步（不区分大小写）。
    static func filter(_ tasks: [TaskItem], zone: String = "", owner: String = "", mainFilter: MainFilter = .all, query: String = "") -> [TaskItem] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return tasks.filter { t in
            if !zone.isEmpty && t.zone != zone { return false }
            if !owner.isEmpty && t.owner != owner { return false }
            switch mainFilter {
            case .all: break
            case .unassigned: if !t.mainId.isEmpty { return false }
            case .main(let id): if t.mainId != id { return false }
            }
            if !q.isEmpty {
                let haystack = [t.id, t.title, t.goal, t.platform, t.next, t.mainId, t.mainTitle].joined(separator: "\n").lowercased()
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

/// 点击点和窗口矩形均使用屏幕坐标。状态栏按钮自己处理开关，避免一次点击先关后开。
struct PopoverDismissPolicy {
    private var menuDepth = 0
    private var resignedDuringMenu = false
    var isMenuTracking: Bool { menuDepth > 0 }

    static func shouldDismissOnClick(clickPoint: CGPoint, popoverFrames: [CGRect],
                                     statusButtonFrame: CGRect?, isMenuTracking: Bool) -> Bool {
        guard !isMenuTracking, statusButtonFrame?.contains(clickPoint) != true else { return false }
        return !popoverFrames.contains { $0.contains(clickPoint) }
    }

    static func shouldDismissOnResignActive(isShown: Bool, isMenuTracking: Bool) -> Bool {
        isShown && !isMenuTracking
    }

    mutating func beginMenuTracking() {
        menuDepth += 1
    }

    mutating func didResignActive(isShown: Bool) -> Bool {
        resignedDuringMenu = isShown && isMenuTracking
        return Self.shouldDismissOnResignActive(isShown: isShown, isMenuTracking: isMenuTracking)
    }

    /// 切走应用时，失活通知可能早于菜单结束。等最后一层菜单结束再确认应用仍未激活。
    mutating func endMenuTracking(isShown: Bool, isAppActive: Bool) -> Bool {
        guard isMenuTracking else { return false }
        menuDepth -= 1
        guard !isMenuTracking else { return false }
        defer { resignedDuringMenu = false }
        return resignedDuringMenu && isShown && !isAppActive
    }
}

/// 与 Go 的 ValidID / ValidMainID 一致。只归一化重复斜杠，不折叠额外目录。
enum WatchFilter {
    static func isRelevant(path: String, dataDir: String, configPath: String) -> Bool {
        guard path.hasPrefix("/") else { return false }
        let full = path.split(separator: "/")
        if configPath.hasPrefix("/"), full == configPath.split(separator: "/") { return true }
        let base = dataDir.split(separator: "/")
        guard dataDir.hasPrefix("/"), full.starts(with: base), let name = full.last else { return false }
        let dirs = full.dropFirst(base.count).dropLast()
        let prefix: String
        switch dirs.joined(separator: "/") {
        case "tasks", "archive/paused", "archive/done": prefix = "T-"
        case "mains", "archive/mains": prefix = "M-"
        default: return false
        }
        guard name.hasPrefix(prefix), name.hasSuffix(".md") else { return false }
        let digits = name.dropFirst(2).dropLast(3)
        return digits.count >= 3 && (digits.count == 3 || digits.first != "0") &&
            digits.utf8.allSatisfy { (48...57).contains($0) } && (Int(digits) ?? 0) > 0
    }
}

/// 快照版本门：单飞 + stateVersion，丢弃在写操作或更新快照之后才返回的旧快照。
struct SnapshotGate {
    private(set) var stateVersion: UInt64 = 0
    private(set) var isLoading = false
    private(set) var pendingReload = false

    /// 开始一次快照；若已有快照在飞，合并为一次 pendingReload 并返回 nil。
    mutating func beginSnapshot(isMutating: Bool = false) -> UInt64? {
        // 防止写盘后、响应返回前的快照抢先清除选中卡。写操作成功和失败都会主动刷新。
        guard !isMutating else { return nil }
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
