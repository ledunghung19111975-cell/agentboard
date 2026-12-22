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

    enum CodingKeys: String, CodingKey {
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

    enum CodingKeys: String, CodingKey {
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
