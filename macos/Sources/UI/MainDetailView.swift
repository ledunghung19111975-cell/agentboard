import SwiftUI

struct MainDetailView: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var state: KanbanFilterState
    let onNew: (MainLineInfo) -> Void
    @SwiftUI.StateObject private var disclosure = StageDisclosure()

    @MainActor private final class StageDisclosure: ObservableObject {
        @Published var showVoided = false
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Label("长期主线 · 不占顶栏提醒", systemImage: "pin.fill")
                    .font(.caption.weight(.medium)).foregroundColor(Theme.textSecondary)
                    .padding(.horizontal, 8).padding(.vertical, 4).background(Capsule().fill(Theme.subtleBg))
                Spacer()
                if store.isLoadingTimeline { ProgressView().controlSize(.small) }
                Button { state.inspectorVisible = false } label: { Image(systemName: "xmark") }
                    .buttonStyle(.plain).help("关闭详情（Esc）")
            }.padding(12)
            Divider()
            if let timeline = store.inspectedTimeline, timeline.main.id == state.inspectedMainID {
                ScrollView {
                    VStack(alignment: .leading, spacing: 12) {
                        summary(timeline.main)
                        Divider()
                        Text("阶段接力链").font(.headline)
                        stages(timeline)
                        ForEach(timeline.warnings, id: \.self) { warning in
                            Text(warning).font(.caption).foregroundColor(Theme.accentReview)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading).padding(14)
                }.id(timeline.main.id)
            } else if let error = store.timelineError {
                Text(error.displayText).font(.callout).foregroundColor(Theme.accentDanger).padding()
                Button("重试") { if let id = state.inspectedMainID { store.loadMainTimeline(id: id) } }
                Spacer()
            } else {
                Spacer()
            }
        }
        .background(Theme.cardBg)
        .onChange(of: state.inspectedMainID) { _, _ in disclosure.showVoided = false }
        .onExitCommand { state.inspectorVisible = false }
    }

    private func summary(_ line: MainLineSummary) -> some View {
        let m = line.info
        return VStack(alignment: .leading, spacing: 9) {
            Text("\(m.id) · \(m.zone) · \(m.status)").font(.caption).foregroundColor(Theme.textSecondary)
            Text(m.title).font(.system(size: 16, weight: .semibold)).textSelection(.enabled)
            if !m.goal.isEmpty { Text(m.goal).font(.callout).textSelection(.enabled) }
            Button { store.revealDirectory(m.projectDir) } label: {
                Label(m.projectDir, systemImage: "folder").lineLimit(1).truncationMode(.middle)
            }
            .buttonStyle(.link).font(.caption).help("在访达中定位 \(m.projectDir)")
            HStack {
                if m.isActive {
                    Button("+ 新建下一步子卡") { onNew(m) }.buttonStyle(.borderedProminent)
                    Button("编辑") { state.mainEditorMode = .edit(m) }
                    Button("完结主线") { store.finishMain(m) }.help("保留所有子卡及历史，之后可重新激活")
                } else {
                    Button("重新激活") { store.reopenMain(m) }
                }
            }.controlSize(.small).disabled(store.isBusy || store.isLoadingTimeline)
            Text("已完成 \(line.doneCount) · 活跃 \(line.liveCount) · 已作废 \(line.voidedCount)")
                .font(.caption.monospacedDigit()).foregroundColor(Theme.textSecondary)
        }
    }

    @ViewBuilder private func stages(_ timeline: MainLineTimeline) -> some View {
        let voided = timeline.historyTasks.filter(\.voided)
        VStack(alignment: .leading, spacing: 0) {
            ForEach(timeline.historyTasks.filter { !$0.voided }) { task in stage(task, archived: true) }
            if !voided.isEmpty {
                DisclosureGroup("已作废（\(voided.count)）", isExpanded: $disclosure.showVoided) {
                    ForEach(voided) { task in stage(task, archived: true) }
                }.font(.caption).foregroundColor(Theme.textSecondary).padding(.vertical, 6)
            }
            ForEach(timeline.activeTasks) { task in stage(task, archived: false) }
            if timeline.activeTasks.isEmpty {
                Text(timeline.main.info.isActive ? "暂无活跃子卡，可随时新建下一步。" : "主线已完结")
                    .font(.caption).foregroundColor(Theme.textSecondary).padding(.vertical, 8)
            }
        }
    }

    private func stage(_ task: TaskItem, archived: Bool) -> some View {
        let color: Color = task.voided || task.status == BoardStatus.paused ? Theme.textTertiary :
            (archived ? Theme.accentSuccess : (task.status == BoardStatus.review ? Theme.accentReview : Theme.accentPrimary))
        return Button {
            if archived {
                state.inspectorMode = .archivedStage(task, returnMainID: task.mainId)
            } else {
                state.selectTask(task.id)
            }
        } label: {
            HStack(alignment: .top, spacing: 9) {
                Image(systemName: archived && !task.voided ? "checkmark.circle.fill" : "circle.fill")
                    .foregroundColor(color).background(Theme.cardBg).padding(.top, 10)
                    .frame(width: 14)
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Text("\(task.id) · \(task.voided ? "已作废" : task.status)").foregroundColor(color)
                        Spacer(minLength: 2)
                        Text(task.updated).monospacedDigit()
                    }.font(.caption)
                    Text(task.title).font(.system(size: 12, weight: .medium)).lineLimit(2).foregroundColor(Theme.textPrimary)
                    if let file = task.artifacts.first, archived {
                        Label(file, systemImage: "paperclip").lineLimit(1).truncationMode(.middle).font(.caption)
                    } else if !archived && !task.next.isEmpty {
                        Text(task.next).lineLimit(2).font(.caption)
                    }
                }
                .foregroundColor(Theme.textSecondary).padding(9)
                .background(RoundedRectangle(cornerRadius: 8).fill(Theme.columnBg))
                .padding(.bottom, 8)
            }
            .background(alignment: .leading) { Rectangle().fill(Theme.strongBorder).frame(width: 1).padding(.leading, 6.5) }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}
