import SwiftUI

/// 两处共用同一份草稿语义。Popover 只展示开关、标题和去向。
struct FollowUpFields: View {
    @Binding var draft: FollowUpDraft
    let task: TaskItem
    let mains: [MainLineInfo]
    var compact = false

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            Toggle(compact ? "+ 顺手建下一步子卡" : "+ 顺手建下一步任务", isOn: $draft.enabled)
                .toggleStyle(.checkbox).font(.system(size: 12, weight: .medium))
            if draft.enabled {
                TextField("下一步标题（必填，最多 200 字）", text: $draft.title)
                    .textFieldStyle(.roundedBorder).font(.system(size: 12))
                Picker("去向", selection: $draft.status) {
                    Text("待开始").tag(BoardStatus.todo)
                    Text("先暂缓").tag(BoardStatus.paused)
                }
                .labelsHidden().pickerStyle(.segmented)
                if !compact {
                    Picker("责任方", selection: $draft.owner) {
                        ForEach(["用户", "Agent", "外部"], id: \.self) { Text($0) }
                    }
                    Picker("主线", selection: $draft.mainId) {
                        Text(inheritance).tag(String?.none)
                        Text("独立卡").tag(Optional(""))
                        ForEach(mains) { m in
                            Text("\(m.id) · \(m.title)").tag(Optional(m.id))
                        }
                    }
                    .lineLimit(1)
                    Text("继承目录：\(task.projectDir)")
                        .lineLimit(1).truncationMode(.middle).help(task.projectDir)
                        .foregroundColor(Theme.textSecondary)
                    if draft.status == BoardStatus.todo {
                        Toggle("同时复制新卡任务书", isOn: $draft.copyBrief).toggleStyle(.checkbox)
                    }
                }
            }
        }
        .controlSize(.small)
        .font(.caption)
    }

    private var inheritance: String {
        guard !task.mainId.isEmpty else { return "沿用原卡（独立）" }
        guard let main = mains.first(where: { $0.id == task.mainId }) else { return "原主线不可用，转独立卡" }
        return "继承 \(main.id) · \(main.title)"
    }
}
