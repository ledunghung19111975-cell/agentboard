import SwiftUI

struct MainDrawerView: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var state: KanbanFilterState

    var body: some View {
        let tasks = store.snapshot?.tasks ?? []
        let active = store.mainLines.filter { $0.info.isActive }
        let done = store.mainLines.filter { !$0.info.isActive }
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Label("长期主线", systemImage: "pin").font(.headline)
                Spacer()
                Button("+ 主线") { state.mainEditorMode = .create }.controlSize(.small)
            }
            .padding(12)
            Divider()
            Text("仅收纳长期脉络，不占菜单栏提醒")
                .font(.caption).foregroundColor(Theme.textSecondary).padding(.horizontal, 12).padding(.vertical, 7)
            Divider()
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 5) {
                    navigation("全部执行任务卡", count: tasks.count, filter: .all)
                    navigation("未归属零散卡", count: tasks.filter { $0.mainId.isEmpty }.count, filter: .unassigned)
                    section("推进中的长期主线", count: active.count)
                    ForEach(active) { line in row(line) }
                    if active.isEmpty {
                        Text("点击「+ 主线」开始记录第一个阶段。")
                            .font(.caption).foregroundColor(Theme.textSecondary).padding(8)
                    }
                    if !done.isEmpty {
                        Button { state.showFinishedMains.toggle() } label: {
                            HStack(spacing: 4) {
                                Image(systemName: state.showFinishedMains ? "chevron.down" : "chevron.right")
                                    .font(.caption2).foregroundColor(Theme.textSecondary)
                                section("已完结主线", count: done.count)
                            }.contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        if state.showFinishedMains {
                            ForEach(done) { line in row(line) }
                        }
                    }
                }
                .padding(8)
            }
        }
        .background(Theme.columnBg)
    }

    private func section(_ title: String, count: Int) -> some View {
        HStack {
            Text(title)
            Spacer()
            Text("\(count)").monospacedDigit()
        }
        .font(.system(size: 11, weight: .semibold)).foregroundColor(Theme.textSecondary)
        .padding(.horizontal, 7).padding(.vertical, 6)
    }

    private func navigation(_ title: String, count: Int, filter: MainFilter) -> some View {
        Button {
            state.mainFilter = filter
            if state.inspectorMode != .task { state.inspectorVisible = false; state.inspectorMode = .task }
        } label: {
            HStack {
                Text(title).font(.system(size: 12, weight: .medium))
                Spacer()
                Text("\(count)").font(.caption.monospacedDigit()).foregroundColor(Theme.textSecondary)
            }
            .padding(8).background(selection(filter)).contentShape(Rectangle())
        }.buttonStyle(.plain)
    }

    private func selection(_ filter: MainFilter) -> some View {
        let selected = state.mainFilter == filter
        return RoundedRectangle(cornerRadius: 7)
            .fill(selected ? Theme.cardBg : Color.clear)
            .overlay(RoundedRectangle(cornerRadius: 7).stroke(selected ? Theme.accentPrimary : .clear))
    }

    private func row(_ line: MainLineSummary) -> some View {
        Button {
            if !state.zone.isEmpty && state.zone != line.info.zone { state.zone = "" }
            state.inspectMain(line.id, store: store, filter: true)
        } label: {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 6) {
                    Circle().fill(dot(line)).frame(width: 7, height: 7)
                    Text(line.info.title).font(.system(size: 12.5, weight: .semibold)).lineLimit(1)
                    Spacer(minLength: 0)
                }
                TaskProgressBar(done: line.doneCount, total: line.doneCount + line.liveCount)
                HStack {
                    Text("已完成 \(line.doneCount) · \(activity(line))").lineLimit(1)
                    Spacer(minLength: 2)
                    Image(systemName: "chevron.right").font(.caption2)
                }
                .font(.caption.monospacedDigit()).foregroundColor(Theme.textSecondary)
            }
            .padding(8).background(selection(.main(line.id))).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .help("\(line.id) · \(line.info.zone) · \(line.info.title)")
    }

    private func dot(_ m: MainLineSummary) -> Color {
        if !m.info.isActive { return Theme.accentSuccess }
        if m.reviewCount > 0 { return Theme.accentReview }
        return m.doingCount > 0 ? Theme.accentPrimary : Theme.textTertiary
    }

    private func activity(_ m: MainLineSummary) -> String {
        if m.reviewCount > 0 { return "待验 \(m.reviewCount)" }
        if m.doingCount > 0 { return "进行中 \(m.doingCount)" }
        if m.todoCount > 0 { return "待开始 \(m.todoCount)" }
        if m.pausedCount > 0 { return "暂缓 \(m.pausedCount)" }
        return "暂无活跃卡"
    }
}

struct MainContextStrip: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var state: KanbanFilterState
    let main: MainLineSummary?
    let onNew: (MainLineInfo) -> Void

    var body: some View {
        HStack(spacing: 8) {
            if let main {
                Button { state.inspectMain(main.id, store: store) } label: {
                    Label(main.info.title, systemImage: "pin.fill").lineLimit(1).fontWeight(.semibold)
                }
                .buttonStyle(.plain).help("查看完整阶段链")
                Spacer(minLength: 0)
                Text("已完成 \(main.doneCount) · 活跃 \(main.liveCount)").foregroundColor(Theme.textSecondary).fixedSize()
                if main.info.isActive {
                    Button("+ 下一步") { onNew(main.info) }.fixedSize()
                }
            } else {
                Text(state.mainFilter == .unassigned ? "未归属零散卡" : "主线不可用").lineLimit(1)
                Spacer()
            }
            Button("退出筛选") { state.mainFilter = .all }.fixedSize()
        }
        .font(.caption).controlSize(.small)
        .padding(.horizontal, 12).frame(height: 34).background(Theme.accentPrimarySoft)
    }
}
