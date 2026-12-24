import Foundation

// 与 Go app-api 的 JSON 协议一一对应。Core 层不依赖 AppKit / SwiftUI。

struct ZoneInfo: Codable, Equatable, Identifiable {
    let name: String
    let allowRoots: [String]
    let denyRoots: [String]
    var id: String { name }

    enum CodingKeys: String, CodingKey {
        case name
        case allowRoots = "allow_roots"
        case denyRoots = "deny_roots"
    }
}

struct ChecklistItem: Codable, Equatable {
    let checked: Bool
    let text: String
}

struct ExtraSection: Codable, Equatable {
    let title: String
    let body: [String]
}

struct TaskItem: Codable, Equatable, Identifiable {
    let id: String
    let title: String
    let zone: String
    let projectDir: String
    let status: String
    let owner: String
    let platform: String
    let next: String
    let created: String
    let updated: String
    let artifacts: [String]
    let voided: Bool
    let pausedReason: String
    let resumeWhen: String
    let goal: String
    let checklist: [ChecklistItem]
    let checklistExtra: [String]
    let reviewLog: [String]
    let extraSections: [ExtraSection]
    let preamble: String
    let sha256: String
    let brief: String
    let progressDone: Int
    let progressTotal: Int
    let latestReviewNote: String

    var mainId: String = ""
    var mainTitle: String = ""
    var fromTaskId: String = ""

    enum CodingKeys: String, CodingKey {
        case mainId = "main_id"
        case mainTitle = "main_title"
        case fromTaskId = "from_task_id"
        case id, title, zone, status, owner, platform, next, created, updated, artifacts, voided, goal, checklist, sha256, brief, preamble
        case projectDir = "project_dir"
        case pausedReason = "paused_reason"
        case resumeWhen = "resume_when"
        case checklistExtra = "checklist_extra"
        case reviewLog = "review_log"
        case extraSections = "extra_sections"
        case progressDone = "progress_done"
        case progressTotal = "progress_total"
        case latestReviewNote = "latest_review_note"
    }
}

struct Snapshot: Codable, Equatable {
    let version: String
    let dataDir: String
    let configPath: String
    let configExists: Bool
    let zones: [ZoneInfo]
    let tasks: [TaskItem]
    let warnings: [String]

    var mainLines: [MainLineSummary] = []

    enum CodingKeys: String, CodingKey {
        case mainLines = "main_lines"
        case version, zones, tasks, warnings
        case dataDir = "data_dir"
        case configPath = "config_path"
        case configExists = "config_exists"
    }
}

struct ResolveZoneResult: Codable, Equatable {
    let zone: String
    let resolvedDir: String

    enum CodingKeys: String, CodingKey {
        case zone
        case resolvedDir = "resolved_dir"
    }
}

struct ResolveArtifactResult: Codable, Equatable {
    let path: String
}

// list_archived 的响应：历史归档任务、筛选后总数与读取告警。
struct ArchivedListResult: Codable, Equatable {
    let tasks: [TaskItem]
    let total: Int
    let warnings: [String]
}

struct BatchAcceptResult: Decodable, Sendable {
    let acceptedIds: [String]
    let count: Int

    enum CodingKeys: String, CodingKey {
        case acceptedIds = "accepted_ids"
        case count
    }
}

struct SimpleResult: Codable, Equatable {
    let id: String
    let status: String
    let voided: Bool?
}

// AppError 是跨进程协议与本地逻辑统一的错误表示，code 与 Go 的稳定错误码对齐。
struct AppError: Error, Equatable {
    let code: String
    let message: String
    let hint: String?

    var displayText: String {
        if let hint, !hint.isEmpty { return "\(message)（\(hint)）" }
        return message
    }
}

extension TaskItem {
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        id = try values.decode(String.self, forKey: .id)
        title = try values.decode(String.self, forKey: .title)
        zone = try values.decode(String.self, forKey: .zone)
        projectDir = try values.decode(String.self, forKey: .projectDir)
        status = try values.decode(String.self, forKey: .status)
        owner = try values.decode(String.self, forKey: .owner)
        platform = try values.decode(String.self, forKey: .platform)
        next = try values.decode(String.self, forKey: .next)
        created = try values.decode(String.self, forKey: .created)
        updated = try values.decode(String.self, forKey: .updated)
        artifacts = try values.decode([String].self, forKey: .artifacts)
        voided = try values.decode(Bool.self, forKey: .voided)
        pausedReason = try values.decode(String.self, forKey: .pausedReason)
        resumeWhen = try values.decode(String.self, forKey: .resumeWhen)
        goal = try values.decode(String.self, forKey: .goal)
        checklist = try values.decode([ChecklistItem].self, forKey: .checklist)
        checklistExtra = try values.decode([String].self, forKey: .checklistExtra)
        reviewLog = try values.decode([String].self, forKey: .reviewLog)
        extraSections = try values.decode([ExtraSection].self, forKey: .extraSections)
        preamble = try values.decode(String.self, forKey: .preamble)
        sha256 = try values.decode(String.self, forKey: .sha256)
        brief = try values.decode(String.self, forKey: .brief)
        progressDone = try values.decode(Int.self, forKey: .progressDone)
        progressTotal = try values.decode(Int.self, forKey: .progressTotal)
        latestReviewNote = try values.decode(String.self, forKey: .latestReviewNote)
        mainId = try values.decodeIfPresent(String.self, forKey: .mainId) ?? ""
        mainTitle = try values.decodeIfPresent(String.self, forKey: .mainTitle) ?? ""
        fromTaskId = try values.decodeIfPresent(String.self, forKey: .fromTaskId) ?? ""
    }
}

extension Snapshot {
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        version = try values.decode(String.self, forKey: .version)
        dataDir = try values.decode(String.self, forKey: .dataDir)
        configPath = try values.decode(String.self, forKey: .configPath)
        configExists = try values.decode(Bool.self, forKey: .configExists)
        zones = try values.decode([ZoneInfo].self, forKey: .zones)
        tasks = try values.decode([TaskItem].self, forKey: .tasks)
        warnings = try values.decode([String].self, forKey: .warnings)
        mainLines = try values.decodeIfPresent([MainLineSummary].self, forKey: .mainLines) ?? []
    }
}

struct MainLineInfo: Codable, Equatable, Identifiable {
    let id, title, zone, projectDir, status, created, updated, goal, sha256: String
    var isActive: Bool { status == BoardStatus.doing }

    enum CodingKeys: String, CodingKey {
        case id, title, zone, status, created, updated, goal, sha256
        case projectDir = "project_dir"
    }
}

// 摘要和纯主线共用一个扁平 JSON 对象。只有快照和阶段链提供计数。
struct MainLineSummary: Codable, Equatable, Identifiable {
    let info: MainLineInfo
    let doneCount, voidedCount, reviewCount, doingCount, todoCount, pausedCount: Int
    var id: String { info.id }
    var liveCount: Int { reviewCount + doingCount + todoCount + pausedCount }

    enum CodingKeys: String, CodingKey {
        case doneCount = "done_count", voidedCount = "voided_count"
        case reviewCount = "review_count", doingCount = "doing_count"
        case todoCount = "todo_count", pausedCount = "paused_count"
    }

    init(from decoder: Decoder) throws {
        info = try MainLineInfo(from: decoder)
        let values = try decoder.container(keyedBy: CodingKeys.self)
        doneCount = try values.decode(Int.self, forKey: .doneCount)
        voidedCount = try values.decode(Int.self, forKey: .voidedCount)
        reviewCount = try values.decode(Int.self, forKey: .reviewCount)
        doingCount = try values.decode(Int.self, forKey: .doingCount)
        todoCount = try values.decode(Int.self, forKey: .todoCount)
        pausedCount = try values.decode(Int.self, forKey: .pausedCount)
    }

    func encode(to encoder: Encoder) throws {
        try info.encode(to: encoder)
        var values = encoder.container(keyedBy: CodingKeys.self)
        try values.encode(doneCount, forKey: .doneCount)
        try values.encode(voidedCount, forKey: .voidedCount)
        try values.encode(reviewCount, forKey: .reviewCount)
        try values.encode(doingCount, forKey: .doingCount)
        try values.encode(todoCount, forKey: .todoCount)
        try values.encode(pausedCount, forKey: .pausedCount)
    }
}

struct MainLineTimeline: Decodable {
    let main: MainLineSummary
    let activeTasks, historyTasks: [TaskItem]
    let warnings: [String]
    enum CodingKeys: String, CodingKey {
        case main, warnings
        case activeTasks = "active_tasks", historyTasks = "history_tasks"
    }
}

struct AcceptOutcome: Decodable {
    let id, status: String
    let spawned: TaskItem?
    let inheritedMainDropped: Bool
    enum CodingKeys: String, CodingKey {
        case id, status, spawned
        case inheritedMainDropped = "inherited_main_dropped"
    }
}

struct FollowUpDraft {
    var enabled = false
    var title = ""
    var status = BoardStatus.todo
    var owner = "用户"
    var mainId: String? // nil 继承、空串解绑、具体编号显式改绑
    var copyBrief = true

    var valid: Bool {
        let text = title.trimmingCharacters(in: .whitespacesAndNewlines)
        return !enabled || (!text.isEmpty && text.unicodeScalars.count <= 200)
    }
    var parameters: [String: Any]? {
        guard enabled else { return nil }
        var result: [String: Any] = ["title": title, "initial_status": status, "owner": owner]
        if let mainId { result["main_id"] = mainId }
        return result
    }
}
