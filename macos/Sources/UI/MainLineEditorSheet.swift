import SwiftUI

struct MainLineEditorSheet: View {
    @ObservedObject var store: BoardStore
    @ObservedObject var state: KanbanFilterState
    let mode: MainEditorMode
    @SwiftUI.StateObject private var draft = NewTaskDraft()

    private var editing: MainLineInfo? {
        if case .edit(let main) = mode { return main }
        return nil
    }

    private var valid: Bool {
        let title = draft.title.trimmingCharacters(in: .whitespacesAndNewlines)
        return !title.isEmpty && title.unicodeScalars.count <= 200 && draft.goal.unicodeScalars.count <= 2000 &&
            (editing != nil || draft.zoneStatus.canCreate)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(editing == nil ? "新建长期主线" : "编辑长期主线").font(.title3.weight(.semibold))
            VStack(alignment: .leading, spacing: 5) {
                Text("主线标题").font(.caption)
                TextField("输入标题（必填，最多 200 字）", text: $draft.title)
            }
            if let main = editing {
                Text("默认目录 · \(main.zone)（不可修改）").font(.caption).foregroundColor(Theme.textSecondary)
                Text(main.projectDir).font(.callout.monospaced()).textSelection(.enabled).lineLimit(2).truncationMode(.middle)
            } else {
                ProjectDirectoryFields(store: store, draft: draft)
            }
            VStack(alignment: .leading, spacing: 5) {
                Text("目标与说明（选填）").font(.caption)
                TextField("希望通过这几个阶段完成什么？", text: $draft.goal, axis: .vertical).lineLimit(2...5)
                Text("\(draft.goal.unicodeScalars.count) / 2000").font(.caption)
                    .foregroundColor(draft.goal.unicodeScalars.count > 2000 ? Theme.accentDanger : Theme.textSecondary)
            }
            if let error = store.actionError {
                Text(error.displayText).font(.caption).foregroundColor(Theme.accentDanger).lineLimit(3)
            }
            Divider()
            HStack {
                Spacer()
                Button("取消") { state.mainEditorMode = nil }.keyboardShortcut(.cancelAction)
                Button(editing == nil ? "创建主线" : "保存", action: submit)
                    .keyboardShortcut(.defaultAction).disabled(!valid)
            }
        }
        .textFieldStyle(.roundedBorder)
        .padding(20).frame(width: 440)
        .disabled(store.isBusy)
        .interactiveDismissDisabled(store.isBusy)
        .onAppear {
            store.clearFeedback()
            if let main = editing {
                draft.title = main.title
                draft.goal = main.goal
            }
        }
    }

    private func submit() {
        guard valid else { return }
        if let main = editing {
            store.editMain(main, title: draft.title, goal: draft.goal) { _ in state.mainEditorMode = nil }
        } else {
            store.createMain(title: draft.title, goal: draft.goal, dir: draft.projectDir.trimmingCharacters(in: .whitespacesAndNewlines),
                             zone: draft.zoneStatus.zone) { main in
                state.mainEditorMode = nil
                state.mainDrawerVisible = true
                if state.zone != main.zone { state.zone = "" }
                state.inspectMain(main.id, store: store, filter: true)
            }
        }
    }
}
