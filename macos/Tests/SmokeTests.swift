import Foundation
import Darwin

// 零 XCTest 依赖的纯 CLT 冒烟测试：swiftc 把 Sources/Core/*.swift 与本文件编译成一个可执行文件直接运行。
// 覆盖：脱敏 app-api 夹具解码（含 ExtraSection/ResolveArtifactResult/SimpleResult）、顶栏 5 态、
// 三组/四列/筛选计数守恒（含空组隐藏与 goal/next 匹配）、FSEvent 白名单、快照版本门、
// EngineClient 正常/错误/非 0/非 JSON/超时强杀（SIGKILL 升级）/stderr>64KiB/孙进程占管/缺失 Helper。

var failures = 0

func expect(_ cond: Bool, _ label: String, _ detail: String = "") {
    if cond {
        print("  [通过] \(label)")
    } else {
        failures += 1
        print("  [失败] \(label)\(detail.isEmpty ? "" : "：" + detail)")
    }
}

struct FixtureEnvelope<T: Decodable>: Decodable {
    let ok: Bool
    let data: T
}

func fixturesDir() -> URL {
    URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("Fixtures")
}

func loadEnvelope<T: Decodable>(_ name: String, as type: T.Type) throws -> T {
    let data = try Data(contentsOf: fixturesDir().appendingPathComponent(name))
    let env = try JSONDecoder().decode(FixtureEnvelope<T>.self, from: data)
    return env.data
}

func mkTask(_ id: String, _ title: String, _ status: String, owner: String = "用户", zone: String = "personal",
            platform: String = "", goal: String? = nil, next: String = "", progress: Int = 0, artifacts: [String] = [],
            dir: String = "/opt/example/Projects/demo", main: String = "", mainTitle: String = "", sha: String? = nil) -> TaskItem {
    TaskItem(id: id, title: title, zone: zone, projectDir: dir, status: status,
             owner: owner, platform: platform, next: next, created: "2026-12-21", updated: "2026-12-21",
             artifacts: artifacts, voided: false, pausedReason: "", resumeWhen: "", goal: goal ?? "目标 \(title)",
             checklist: [], checklistExtra: [], reviewLog: [], extraSections: [], preamble: "",
             sha256: sha ?? "sha-\(id)", brief: "【任务书】\(id)", progressDone: progress, progressTotal: 2,
             latestReviewNote: "", mainId: main, mainTitle: mainTitle)
}

func mkSnapshot(_ tasks: [TaskItem]) -> Snapshot {
    Snapshot(version: "1.6.0", dataDir: "/opt/example/data", configPath: "/opt/example/config.toml",
             configExists: true, zones: [], tasks: tasks, warnings: [])
}

func testModelsFromRealFixtures() async {
    print("== 脱敏 app-api 输出夹具解码 ==")
    do {
        let snap = try loadEnvelope("snapshot.json", as: Snapshot.self)
        expect(snap.version == "1.6.0" && snap.configExists && snap.zones.count == 1, "snapshot 元信息")
        expect(snap.tasks.count == 2, "snapshot 应有 2 个任务", "实际 \(snap.tasks.count)")
        if let t1 = snap.tasks.first(where: { $0.id == "T-001" }) {
            expect(t1.status == "待验收" && t1.owner == "用户" && t1.platform == "Codex", "T-001 状态与平台")
            expect(t1.artifacts == ["报告 最终.md"], "T-001 产物（中文空格路径）", "\(t1.artifacts)")
            expect(t1.sha256.count == 64 && t1.brief.contains("【任务书】T-001"), "T-001 指纹与任务书")
            expect(t1.projectDir == "/opt/example/demo" && t1.brief.contains("/opt/example/demo"), "T-001 路径已脱敏")
            expect(t1.extraSections.count == 1 && t1.extraSections[0].title == "补充说明", "T-001 ExtraSection 解码")
            expect(t1.progressTotal == 2 && t1.progressDone == 0, "T-001 进度")
            expect(t1.latestReviewNote.contains("提交待验收"), "T-001 最近记录")
        } else {
            expect(false, "缺少 T-001")
        }
        if let t2 = snap.tasks.first(where: { $0.id == "T-002" }) {
            expect(t2.status == "已暂停" && t2.pausedReason == "等数据" && t2.resumeWhen == "下周", "T-002 暂停字段")
        } else {
            expect(false, "缺少 T-002")
        }
        expect(snap.mainLines.isEmpty && snap.tasks.allSatisfy { $0.mainId.isEmpty && $0.fromTaskId.isEmpty }, "旧版快照兼容")
        let latest = try loadEnvelope("snapshot_main.json", as: Snapshot.self)
        let chain = try loadEnvelope("main_timeline.json", as: MainLineTimeline.self)
        let outcome = try loadEnvelope("accept_follow_up.json", as: AcceptOutcome.self)
        expect(latest.mainLines == [chain.main] && chain.main.doneCount == 1 && chain.main.todoCount == 1, "阶段计数与快照一致")
        expect(outcome.spawned == latest.tasks.first && outcome.spawned?.fromTaskId == chain.historyTasks.first?.id &&
               chain.activeTasks == latest.tasks && !outcome.inheritedMainDropped, "接力来源与归档一致")
        expect(BoardLogic.filter(latest.tasks, mainFilter: .main("M-001"), query: "文档发布").count == 1 &&
               BoardLogic.filter(latest.tasks, query: "m-001").count == 1 &&
               BoardLogic.filter(latest.tasks, mainFilter: .unassigned).isEmpty, "主线筛选与搜索")
        expect(BoardLogic.badge(snapshot: latest, error: nil).text == "看板 0" &&
               BoardLogic.badge(snapshot: latest, error: nil, showTodoInBadge: true).text == "待开始 1", "主线不计入菜单栏")
        var relay = FollowUpDraft()
        expect(relay.parameters == nil && relay.valid, "默认直接通过")
        relay.enabled = true
        expect(!relay.valid && relay.parameters?["main_id"] == nil, "接力必填标题且默认继承")
        relay.title = "第二棒"
        relay.mainId = ""
        expect(relay.valid && relay.parameters?["main_id"] as? String == "", "显式独立卡")
        let rz = try loadEnvelope("resolve_zone.json", as: ResolveZoneResult.self)
        expect(rz.zone == "personal" && rz.resolvedDir == "/opt/example/demo", "resolve_zone 夹具")

        let rawTask = try JSONDecoder().decode(TaskItem.self, from: Data(contentsOf: fixturesDir().appendingPathComponent("task.json")))
        expect(rawTask.id == "T-001" && rawTask.projectDir == "/opt/example/demo" && !rawTask.brief.contains("/private/tmp"), "task.json 已脱敏")
        expect(rawTask == snap.tasks.first(where: { $0.id == "T-001" }), "task.json 与 snapshot T-001 完全一致")

        let artRes = try JSONDecoder().decode(ResolveArtifactResult.self, from: Data(#"{"path":"/opt/example/demo/报告 最终.md"}"#.utf8))
        expect(artRes.path == "/opt/example/demo/报告 最终.md", "ResolveArtifactResult 解码")
        let simpleRes = try JSONDecoder().decode(SimpleResult.self, from: Data(#"{"id":"T-001","status":"已完成","voided":true}"#.utf8))
        expect(simpleRes.id == "T-001" && simpleRes.status == "已完成" && simpleRes.voided == true, "SimpleResult 解码")
        let batch = try JSONDecoder().decode(BatchAcceptResult.self, from: Data(#"{"accepted_ids":["T-026","T-027"],"count":2}"#.utf8))
        expect(batch.acceptedIds == ["T-026", "T-027"] && batch.count == 2, "BatchAcceptResult 解码")

        // list_archived：真实输出夹具（已脱敏），含已验收与已作废两类归档。
        let archived = try loadEnvelope("archived_list.json", as: ArchivedListResult.self)
        expect(archived.total == 2 && archived.tasks.count == 2, "archived_list total 与条数一致", "\(archived.total)/\(archived.tasks.count)")
        expect(archived.warnings.isEmpty, "archived warnings 为空数组", "\(archived.warnings)")
        if let voided = archived.tasks.first(where: { $0.voided }) {
            expect(voided.status == BoardStatus.done && voided.latestReviewNote.contains("作废"), "已作废归档解码（\(voided.id)）", voided.status)
        } else {
            expect(false, "夹具应含一条已作废归档")
        }
        if let accepted = archived.tasks.first(where: { !$0.voided }) {
            expect(accepted.status == BoardStatus.done && accepted.latestReviewNote.contains("验收通过"), "已通过归档解码（\(accepted.id)）", accepted.status)
            expect(!accepted.artifacts.isEmpty && accepted.brief.contains("【任务书】"), "归档任务保留产物与任务书")
            expect(accepted.projectDir.hasPrefix("/opt/example"), "归档任务路径已脱敏", accepted.projectDir)
        } else {
            expect(false, "夹具应含一条已通过归档")
        }
    } catch {
        expect(false, "夹具解码抛错", "\(error)")
    }
}

func testBadgeFiveStates() {
    print("== 顶栏 5 态 ==")
    let err = BoardLogic.badge(snapshot: nil, error: AppError(code: "INTERNAL", message: "坏了", hint: nil))
    expect(err.text == "看板异常" && err.color == .red && err.isError, "异常态红字")
    let empty = BoardLogic.badge(snapshot: mkSnapshot([]), error: nil)
    expect(empty.text == "看板 0" && empty.color == .gray && !empty.isError, "空看板灰色")
    let todo = BoardLogic.badge(snapshot: mkSnapshot([mkTask("T-001", "甲", BoardStatus.todo)]), error: nil)
    expect(todo.text == "看板 0" && todo.color == .gray, "仅待开始时默认安静")
    for show in [false, true] {
        let paused = mkTask("T-004", "暂缓", BoardStatus.paused)
        let waiting = mkTask("T-001", "待办", BoardStatus.todo)
        let current = mkTask("T-002", "执行", BoardStatus.doing)
        let pending = mkTask("T-003", "验收", BoardStatus.review)
        let cases: [([TaskItem], String)] = [
            ([], "看板 0"), ([paused], "看板 0"), ([waiting, paused], show ? "待开始 1" : "看板 0"),
            ([current, waiting], "进行中 1"), ([pending, waiting, paused], "待验 1 · 进行中 0"),
            ([pending, current, waiting, paused], "待验 1 · 进行中 1")
        ]
        for (tasks, text) in cases {
            expect(BoardLogic.badge(snapshot: mkSnapshot(tasks), error: nil, showTodoInBadge: show).text == text,
                   "待开始计数开关 \(show) · \(text)")
        }
        expect(BoardLogic.badge(snapshot: nil, error: AppError(code: "IO", message: "", hint: nil),
                                showTodoInBadge: show).isError, "异常始终优先")
    }
    let doing = BoardLogic.badge(snapshot: mkSnapshot([
        mkTask("T-001", "甲", BoardStatus.doing), mkTask("T-002", "乙", BoardStatus.doing),
        mkTask("T-003", "丙", BoardStatus.todo),
    ]), error: nil)
    expect(doing.text == "进行中 2" && doing.color == .normal, "进行中优先于待开始")
    let review = BoardLogic.badge(snapshot: mkSnapshot([
        mkTask("T-001", "甲", BoardStatus.review), mkTask("T-002", "乙", BoardStatus.doing),
        mkTask("T-003", "丙", BoardStatus.todo), mkTask("T-004", "丁", BoardStatus.paused),
    ]), error: nil)
    expect(review.text == "待验 1 · 进行中 1" && review.color == .orange, "有待验收橙色，暂停不计入")
}

func testGroupsColumnsFilter() {
    print("== 三组 / 四列 / 筛选搜索 ==")
    let tasks = [
        mkTask("T-002", "做中的活", BoardStatus.doing, owner: "Agent", zone: "work", platform: "Codex", goal: "完成迁移", next: "等复测"),
        mkTask("T-001", "待验收回归", BoardStatus.review, next: "核对报表"),
        mkTask("T-003", "待开始的活", BoardStatus.todo, goal: "调研方案"),
        mkTask("T-004", "暂停的活", BoardStatus.paused),
        mkTask("T-005", "另一个待验收", BoardStatus.review, owner: "Agent"),
        mkTask("T-006", "外部协同", BoardStatus.doing, owner: "外部"),
    ]
    let groups = BoardLogic.popoverGroups(tasks)
    expect(groups.map(\.title) == ["待验收（2）", "进行中（2）", "待开始（1）"], "三组标题与计数（含外部进行中）", "\(groups.map(\.title))")
    expect(groups.reduce(0) { $0 + $1.tasks.count } == 5, "三组之和 == 非暂停任务数")
    expect(groups.first?.tasks.map(\.id) == ["T-001", "T-005"], "组内按编号升序")

    let onlyReview = BoardLogic.popoverGroups([mkTask("T-009", "唯一待验", BoardStatus.review)])
    expect(onlyReview.map(\.title) == ["待验收（1）"], "空组隐藏")
    expect(BoardLogic.popoverGroups([]).isEmpty, "空列表无组")

    let columns = BoardLogic.kanbanColumns(tasks)
    expect(columns.map(\.title) == ["待开始", "进行中", "待验收", "已暂停"], "四列顺序")
    expect(columns.map { $0.tasks.count } == [1, 2, 2, 1], "四列计数")
    expect(columns.reduce(0) { $0 + $1.tasks.count } == tasks.count, "四列之和 == 全部任务数")

    expect(BoardLogic.filter(tasks, zone: "work").map(\.id) == ["T-002"], "按分区筛选")
    expect(BoardLogic.filter(tasks, owner: "Agent").map(\.id) == ["T-002", "T-005"], "按责任方筛选")
    expect(BoardLogic.filter(tasks, query: "回归").map(\.id) == ["T-001"], "关键词匹配标题")
    expect(BoardLogic.filter(tasks, query: "codex").map(\.id) == ["T-002"], "关键词不区分大小写匹配平台")
    expect(BoardLogic.filter(tasks, query: "迁移").map(\.id) == ["T-002"], "关键词匹配 goal")
    expect(BoardLogic.filter(tasks, query: "核对报表").map(\.id) == ["T-001"], "关键词匹配 next")
    expect(BoardLogic.filter(tasks, zone: "personal", query: "待验收").map(\.id) == ["T-001", "T-005"], "组合筛选")
    let all = tasks.filter { $0.status != BoardStatus.paused }
    for t in all {
        let hit = BoardLogic.filter(tasks, zone: t.zone, owner: t.owner, query: t.id)
        expect(hit.contains(where: { $0.id == t.id }), "按完整字段筛选能找回 \(t.id)")
    }
}

func testReviewClusters() {
    print("== 待验收分组、手动布局与批量确认快照 ==")
    let a = mkTask("T-1000", "最新版", BoardStatus.review, dir: "/a", main: "M-001")
    let b = mkTask("T-099", "初版", BoardStatus.review, dir: "/b", main: "M-001", mainTitle: "迭代")
    let c = mkTask("T-012", "设计", BoardStatus.review, dir: "/设计/流程图")
    let d = mkTask("T-999", "实现", BoardStatus.review, dir: "/产品/流程图")
    let e = mkTask("T-002", "起点", BoardStatus.review, dir: "/设计/流程图")
    let f = mkTask("T-004", "其他", BoardStatus.review, dir: "")
    let g = mkTask("T-009", "独立主线", BoardStatus.review, main: "M-002")
    let reviews = [a, c, b, g, d, f, e]
    let clusters = BoardLogic.popoverReviewClusters(reviews + [mkTask("T-998", "进行中", BoardStatus.doing)])
    expect(clusters.map(\.id) == ["main:M-001", "dir:/产品/流程图", "dir:/设计/流程图", "main:M-002", "dir:"],
           "主线跨目录、目录独立分组，组间按最大编号数值降序")
    expect(clusters.map(\.title) == ["迭代", "产品/流程图", "设计/流程图", "M-002", "未归类目录"],
           "同名目录消歧、主线标题及空路径兜底")
    expect(clusters.first?.tasks == [b, a] && clusters.first?.latestTask == a && clusters.first?.isMainLine == true &&
           clusters.first(where: { $0.title == "设计/流程图" })?.tasks == [e, c], "组内升序、最新卡与主线标识")
    expect(clusters == BoardLogic.popoverReviewClusters(reviews.reversed()), "分组与输入顺序无关")
    let tie = BoardLogic.popoverReviewClusters([g, mkTask(g.id, "同号", BoardStatus.review, dir: "/demo")])
    expect(tie.map(\.id) == ["dir:/demo", "main:M-002"], "组间最新编号相同时按分组键升序")
    func grouped(_ mode: PopoverLayoutMode, _ tasks: [TaskItem]) -> Bool {
        BoardLogic.effectiveGrouped(mode: mode, reviewTasks: tasks, clusters: BoardLogic.popoverReviewClusters(tasks))
    }
    expect((0...4).allSatisfy { !grouped(.auto, Array(reviews.prefix($0))) }, "自动布局至多四张保持平铺")
    expect(!grouped(.auto, [a, c, d, f, g]), "自动布局超过四张但各组只有一张仍平铺")
    expect(grouped(.auto, [a, b, c, d, f]), "五张且存在同组时自动折叠")
    expect(!grouped(.flat, reviews) && grouped(.grouped, [a, b]), "手动平铺和分组覆盖自动判定")
    guard let frozen = clusters.first else { expect(false, "缺少分组"); return }
    func matches(_ tasks: [TaskItem]) -> Bool {
        BoardLogic.popoverReviewClusters(tasks).contains(where: frozen.matches)
    }
    let updated = mkTask(a.id, a.title, a.status, dir: a.projectDir, main: a.mainId, sha: "新指纹")
    let added = mkTask("T-007", "新增", BoardStatus.review, main: a.mainId)
    expect(matches([b, a, f]) && !matches([b, updated]), "无关变化保留确认，任一指纹变动撤销")
    expect(!matches([a]) && !matches([a, b, added]) && !matches([added, b]) && !matches([]),
           "成员减少、增加、同数替换和整组消失均撤销确认")
    let many = (1...51).map { mkTask(String(format: "T-%03d", $0), "任务", BoardStatus.review) }
    let large = BoardLogic.popoverReviewClusters(many).first
    expect(frozen.idPreview == "T-099、T-1000" && large?.idPreview == "T-001、T-002、T-003、T-004 等 51 项",
           "确认预览最多四个编号并展示总数")
    expect(large?.batchUnavailableReason != nil && BoardLogic.popoverReviewClusters(Array(many.prefix(50))).first?.batchUnavailableReason == nil,
           "单组超过五十项不提供全过")
    let otherZone = mkTask("T-009", "遗留分区", BoardStatus.review, zone: "work")
    expect(BoardLogic.popoverReviewClusters([many[0], otherZone]).first?.batchUnavailableReason != nil, "同路径跨区旧卡不能一起验收")
}

func testPopoverDismissPolicy() {
    print("== Popover 自动收起 ==")
    let popover = CGRect(x: -500, y: 300, width: 380, height: 250)
    let child = CGRect(x: -130, y: 350, width: 100, height: 80)
    let button = CGRect(x: -360, y: 550, width: 100, height: 24)
    func dismiss(_ x: CGFloat, _ y: CGFloat, tracking: Bool = false) -> Bool {
        PopoverDismissPolicy.shouldDismissOnClick(clickPoint: CGPoint(x: x, y: y),
                                                 popoverFrames: [popover, child],
                                                 statusButtonFrame: button, isMenuTracking: tracking)
    }
    expect(dismiss(20, 400), "点外部收起（跨屏）")
    expect(!dismiss(-300, 400), "点 Popover 内部不收起")
    expect(!dismiss(-50, 400), "点伸出 Popover 的子窗口不收起")
    expect(!dismiss(-300, 560), "点状态栏按钮交给 togglePopover")
    expect(!dismiss(20, 400, tracking: true), "菜单追踪中点外部不收起")
    expect(PopoverDismissPolicy.shouldDismissOnClick(clickPoint: .zero, popoverFrames: [popover],
                                                     statusButtonFrame: nil, isMenuTracking: false),
           "状态栏按钮暂不可用时仍能点外部收起")
    expect(PopoverDismissPolicy.shouldDismissOnResignActive(isShown: true, isMenuTracking: false),
           "App 失活时收起已显示的 Popover")
    expect(!PopoverDismissPolicy.shouldDismissOnResignActive(isShown: true, isMenuTracking: true),
           "菜单追踪中 App 失活不收起")
    expect(!PopoverDismissPolicy.shouldDismissOnResignActive(isShown: false, isMenuTracking: false),
           "App 失活时不重复关闭")

    var policy = PopoverDismissPolicy()
    policy.beginMenuTracking()
    policy.beginMenuTracking()
    expect(!policy.didResignActive(isShown: true), "切走应用时先保护菜单")
    expect(!policy.endMenuTracking(isShown: true, isAppActive: false) && policy.isMenuTracking,
           "子菜单结束继续保护父菜单")
    expect(policy.endMenuTracking(isShown: true, isAppActive: false) && !policy.isMenuTracking,
           "最后一层菜单结束后仍失活才收起")
    policy.beginMenuTracking()
    _ = policy.didResignActive(isShown: true)
    expect(!policy.endMenuTracking(isShown: true, isAppActive: true), "菜单结束前已回到应用不收起")
    policy.beginMenuTracking()
    expect(!policy.endMenuTracking(isShown: true, isAppActive: false), "前一次失活不影响下次菜单")
}

func testWatchFilter() {
    print("== FSEvent 白名单 ==")
    let dataDir = "/opt/example/data"
    let config = "/opt/example/config.toml"
    let relevant = [
        "\(dataDir)/tasks/T-001.md",
        "\(dataDir)/archive/done/T-002.md",
        "\(dataDir)/archive/paused/T-003.md",
        "\(dataDir)/mains/M-001.md", "\(dataDir)//archive/mains/M-1000.md",
        "\(dataDir)/archive/mains/M-001.md", config,
    ]
    let ignored = [
        "\(dataDir)/main_counter.txt", "\(dataDir)/mains/M-draft.md",
        "\(dataDir)/tasks/M-001.md", "\(dataDir)/archive/mains/T-001.md",
        "\(dataDir)/mains/.M-001.md.tmp", "\(dataDir)/mains/sub/M-001.md",
        "\(dataDir)/mains/M-000.md", "\(dataDir)/tasks/T-0001.md", "\(dataDir)/tasks/T-01.md",
        "\(dataDir)/tasks/T-９９９.md", "\(dataDir)/tasks/T-99999999999999999999.md",
        "\(dataDir)/.lock",
        "\(dataDir)/counter.txt",
        "\(dataDir)/tasks/T-001.md.tmp",
        "\(dataDir)/tasks/.hidden.md",
        "\(dataDir)/tasks/other.md",
        "\(dataDir)/tasks/sub/T-001.md",
        "\(dataDir)/archive/T-001.md",
        "\(dataDir)/archive/other/T-001.md",
        "\(dataDir)/notes/T-001.md",
        "/opt/other/tasks/T-001.md",
        "/opt/example/other-config.toml",
    ]
    for p in relevant { expect(WatchFilter.isRelevant(path: p, dataDir: dataDir, configPath: config), "放行 \(p.replacingOccurrences(of: dataDir, with: "data"))") }
    for p in ignored { expect(!WatchFilter.isRelevant(path: p, dataDir: dataDir, configPath: config), "忽略 \(p.replacingOccurrences(of: dataDir, with: "data"))") }
}

func testSnapshotGate() {
    print("== 快照版本门 ==")
    var gate = SnapshotGate()
    let v0 = gate.beginSnapshot()
    expect(v0 == 0 && gate.isLoading, "首次快照可开始")
    gate.noteMutation()
    let first = gate.finishSnapshot(startVersion: v0 ?? 0)
    expect(!first.apply && !first.reloadAgain, "写操作之后返回的旧快照必须丢弃")
    let duringAccept = gate.beginSnapshot(isMutating: true)
    expect(duringAccept == nil && !gate.isLoading, "验收写盘到回包之间的刷新不能抢先移除源卡")
    let v1 = gate.beginSnapshot()
    expect(v1 == 1, "版本号随写操作推进", "实际 \(String(describing: v1))")
    let second = gate.finishSnapshot(startVersion: v1 ?? 0)
    expect(second.apply, "当前版本快照应应用")

    var merged = SnapshotGate()
    let a = merged.beginSnapshot()
    let b = merged.beginSnapshot()
    expect(a == 0 && b == nil && merged.pendingReload, "在飞期间的刷新合并为 pendingReload")
    let r = merged.finishSnapshot(startVersion: a ?? 0)
    expect(r.apply && r.reloadAgain && merged.stateVersion == 0, "完成时返回可应用且不虚增版本号")
    let c = merged.beginSnapshot()
    expect(c != nil, "pendingReload 之后可以再开一次")
    _ = merged.finishSnapshot(startVersion: c ?? 0)
}

func tempDir(_ label: String) -> String {
    let url = FileManager.default.temporaryDirectory
        .appendingPathComponent("agentboard-swift-tests-\(label)-\(UUID().uuidString.prefix(8))")
    try? FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
    return url.path
}

func writeScript(_ path: String, _ body: String) throws {
    try body.write(toFile: path, atomically: true, encoding: .utf8)
    try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: path)
}

func testEngineClient() async {
    print("== EngineClient ==")
    let dir = tempDir("engine")
    defer { try? FileManager.default.removeItem(atPath: dir) }
    let fixture = fixturesDir().appendingPathComponent("snapshot.json").path

    // 正常：假 AGENTBOARD_BIN 脚本读取 stdin 后吐出夹具。
    let okScript = "\(dir)/ok.sh"
    try? writeScript(okScript, "#!/bin/sh\ncat >/dev/null\ncat '\(fixture)'\n")
    setenv("AGENTBOARD_BIN", okScript, 1)
    do {
        let snap = try await EngineClient(timeout: 3).request(op: "snapshot", as: Snapshot.self)
        expect(snap.tasks.count == 2 && snap.tasks[0].id == "T-001", "AGENTBOARD_BIN 正常解码快照")
    } catch {
        expect(false, "正常调用不应抛错", "\(error)")
    }

    // stderr > 64 KiB + 正常 stdout JSON：验证并发读管道无死锁。
    let noisyScript = "\(dir)/noisy.sh"
    try? writeScript(noisyScript, "#!/bin/sh\ncat >/dev/null\npython3 -c 'import sys; sys.stderr.write(\"e\"*131072); sys.stderr.flush()'\ncat '\(fixture)'\n")
    setenv("AGENTBOARD_BIN", noisyScript, 1)
    do {
        let snap = try await EngineClient(timeout: 3).request(op: "snapshot", as: Snapshot.self)
        expect(snap.tasks.count == 2, "stderr 128 KiB 并发排空无死锁")
    } catch {
        expect(false, "stderr 128 KiB 不应互锁或超时", "\(error)")
    }

    // ok:false → AppError 保留 code/message/hint。
    let failScript = "\(dir)/fail.sh"
    try? writeScript(failScript, "#!/bin/sh\ncat >/dev/null\nprintf '%s' '{\"ok\":false,\"code\":\"ZONE_DENIED\",\"message\":\"目录被禁止\",\"hint\":\"换一个目录\"}'\n")
    setenv("AGENTBOARD_BIN", failScript, 1)
    do {
        _ = try await EngineClient(timeout: 3).request(op: "resolve_zone", as: ResolveZoneResult.self)
        expect(false, "ok:false 应抛错")
    } catch let e as AppError {
        expect(e.code == "ZONE_DENIED" && e.message == "目录被禁止" && e.hint == "换一个目录", "ok:false 兜底为 AppError")
    } catch {
        expect(false, "应是 AppError", "\(error)")
    }

    // 非 JSON → BAD_RESPONSE。
    let badScript = "\(dir)/bad.sh"
    try? writeScript(badScript, "#!/bin/sh\ncat >/dev/null\necho 'not-json'\n")
    setenv("AGENTBOARD_BIN", badScript, 1)
    do {
        _ = try await EngineClient(timeout: 3).request(op: "snapshot", as: Snapshot.self)
        expect(false, "非 JSON 应抛错")
    } catch let e as AppError {
        expect(e.code == "BAD_RESPONSE", "非 JSON 返回 BAD_RESPONSE", "实际 \(e.code)")
    } catch {
        expect(false, "应是 AppError", "\(error)")
    }

    // 非 0 退出 → ENGINE_FAILED，不崩溃。
    let crashScript = "\(dir)/crash.sh"
    try? writeScript(crashScript, "#!/bin/sh\ncat >/dev/null\necho boom >&2\nexit 3\n")
    setenv("AGENTBOARD_BIN", crashScript, 1)
    do {
        _ = try await EngineClient(timeout: 3).request(op: "snapshot", as: Snapshot.self)
        expect(false, "非 0 退出应抛错")
    } catch let e as AppError {
        expect(e.code == "ENGINE_FAILED" && e.message.contains("boom"), "非 0 退出返回 ENGINE_FAILED", "\(e.code) \(e.message)")
    } catch {
        expect(false, "应是 AppError", "\(error)")
    }

    // 超时 SIGKILL 升级：脚本忽略 SIGTERM，必须 0.5s 后升级 SIGKILL 并完成回收。
    let pidFile = "\(dir)/sigkill.pid"
    let stubbornScript = "\(dir)/stubborn.sh"
    do {
        try writeScript(stubbornScript, "#!/bin/sh\ntrap '' TERM\necho $$ > '\(pidFile)'\nwhile true; do sleep 1; done\n")
    } catch {
        expect(false, "创建忽略 SIGTERM 的测试脚本", "\(error)")
        return
    }
    setenv("AGENTBOARD_BIN", stubbornScript, 1)
    let start = Date()
    do {
        // 给冷启动的 shell 留出安装信号处理和写入 PID 的时间，仍要求 3 秒内返回。
        _ = try await EngineClient(timeout: 1.5).request(op: "snapshot", as: Snapshot.self)
        expect(false, "忽略 SIGTERM 的子进程超时应抛错")
    } catch let e as AppError {
        let elapsed = Date().timeIntervalSince(start)
        expect(e.code == "TIMEOUT" && elapsed < 3, "超时返回 TIMEOUT 且不卡死", "code=\(e.code) elapsed=\(elapsed)")
        let pidText = (try? String(contentsOfFile: pidFile, encoding: .utf8))?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let pid = pid_t(pidText) ?? -1
        expect(pid > 0, "子进程已忽略 SIGTERM 并写入有效 PID", "pid=\(pid)")
        var alive = pid > 0 && kill(pid, 0) == 0
        for _ in 0..<40 where alive {
            usleep(50_000)
            alive = kill(pid, 0) == 0
        }
        expect(pid > 0 && !alive, "忽略 SIGTERM 的子进程已升级 SIGKILL 并回收", "pid=\(pid) alive=\(alive)")
    } catch {
        expect(false, "应是 AppError", "\(error)")
    }

    // 孙进程继承 stdout：超时必须立刻返回 TIMEOUT，不能卡在 EOF。
    let childPidFile = "\(dir)/grand.pid"
    let grandScript = "\(dir)/grand.sh"
    try? writeScript(grandScript, "#!/bin/sh\nsleep 15 &\necho $! > '\(childPidFile)'\nsleep 15\n")
    setenv("AGENTBOARD_BIN", grandScript, 1)
    let gStart = Date()
    do {
        _ = try await EngineClient(timeout: 0.4).request(op: "snapshot", as: Snapshot.self)
        expect(false, "孙进程占管超时应抛错")
    } catch let e as AppError {
        let elapsed = Date().timeIntervalSince(gStart)
        expect(e.code == "TIMEOUT" && elapsed < 3, "孙进程继承 stdout 时超时不挂起", "code=\(e.code) elapsed=\(elapsed)")
    } catch {
        expect(false, "应是 AppError", "\(error)")
    }
    if let gPidText = try? String(contentsOfFile: childPidFile, encoding: .utf8),
       let gPid = pid_t(gPidText.trimmingCharacters(in: .whitespacesAndNewlines)), gPid > 0 {
        kill(gPid, SIGKILL)
    }

    // 缺失 Helper：直接报 HELPER_MISSING，不回退 ~/.local/bin。
    unsetenv("AGENTBOARD_BIN")
    do {
        _ = try await EngineClient(binaryURL: nil, timeout: 1).request(op: "snapshot", as: Snapshot.self)
        expect(false, "缺 Helper 应抛错")
    } catch let e as AppError {
        expect(e.code == "HELPER_MISSING", "缺 Helper 返回 HELPER_MISSING", e.code)
    } catch {
        expect(false, "应是 AppError", "\(error)")
    }
}

@main
enum SmokeTestMain {
    static func main() async {
        await testModelsFromRealFixtures()
        testBadgeFiveStates()
        testGroupsColumnsFilter()
        testReviewClusters()
        testPopoverDismissPolicy()
        testWatchFilter()
        testSnapshotGate()
        await testEngineClient()
        print()
        if failures > 0 {
            print("失败 \(failures) 项")
            exit(1)
        }
        print("全部通过")
    }
}
