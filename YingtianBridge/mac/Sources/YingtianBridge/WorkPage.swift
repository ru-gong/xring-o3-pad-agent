import SwiftUI

struct WorkPage: View {
    @EnvironmentObject var m: Dashboard
    let reviewsOnly: Bool
    @State private var creating = false
    var items: [Work] { reviewsOnly ? m.reviews : m.tasks }
    var body: some View {
        HStack(spacing: 0) {
            VStack(spacing: 0) {
                List(selection: $m.selectedTask) {
                    ForEach(items) { item in
                        VStack(alignment: .leading, spacing: 5) {
                            Text(verbatim: item.title).font(.headline).lineLimit(2)
                            HStack {
                                Text(item.category)
                                Spacer()
                                Text(item.label)
                            }.font(.caption).foregroundStyle(.secondary)
                        }.padding(.vertical, 5).tag(item.id)
                    }
                }
                Divider()
                Button("新建任务", systemImage: "plus") { creating = true }.padding()
            }.frame(width: 221)
            Divider()
            if let item = m.taskDetail, item.id == m.selectedTask, items.contains(where: { $0.id == item.id }) {
                WorkDetail(item: item).id(item.id + ":" + String(item.version))
            } else if items.contains(where: { $0.id == m.selectedTask }) {
                ProgressView("加载独立任务")
            } else {
                ContentUnavailableView(
                    reviewsOnly ? "没有选中的提案" : "选择任务", systemImage: "checkmark.shield",
                    description: Text("可在平板提交请求，或从本机新建分析与变更草案。"))
            }
        }.sheet(isPresented: $creating) { NewTask(startAsFile: reviewsOnly) }
            .onAppear { if !items.contains(where: { $0.id == m.selectedTask }) { m.selectedTask = items.first?.id } }
    }
}
struct NewTask: View {
    @EnvironmentObject var m: Dashboard
    @Environment(\.dismiss) var dismiss
    let startAsFile: Bool
    @State private var mode = "propose"
    @State private var project = ""
    @State private var path = ""
    @State private var prompt = ""
    @State private var title = ""
    var choices: [Project] {
        m.settings.projects.filter {
            $0.enabled && (mode == "propose" ? $0.allowWrite : $0.allowAgent && m.settings.agent.enabled)
        }
    }
    var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            Text("本机任务").font(.title2.bold())
            Picker("操作", selection: $mode) {
                Text("文件变更提案").tag("propose")
                Text(BridgeMode.analysis.title).tag("analyze")
            }.pickerStyle(.segmented)
            if choices.isEmpty { Text("需先在项目设置中启用项目，并允许相应模式。").foregroundStyle(.secondary) }
            Picker("项目", selection: $project) {
                Text("选择项目").tag("")
                ForEach(choices) { option in Text(verbatim: option.name).tag(option.id) }
            }
            if mode == "propose" { TextField("提案标题", text: $title) }
            TextField(mode == "propose" ? "相对文件路径" : "分析资料相对路径（可选）", text: $path)
            Text(mode == "propose" ? "完整目标内容（覆盖该文件）" : "分析要求")
            Editor(value: $prompt).frame(height: 200)
            HStack {
                Spacer()
                Button("取消") { dismiss() }.keyboardShortcut(.cancelAction)
                Button("提交") { submit() }.buttonStyle(.borderedProminent)
                    .disabled(
                        m.dirty || m.busy || !choices.contains(where: { $0.id == project }) || prompt.isEmpty
                            || (mode == "propose" && path.isEmpty))
            }
        }.padding(22).frame(width: 540).onAppear { mode = startAsFile ? "propose" : "analyze" }
            .onChange(of: mode) { _, _ in
                project = ""
                prompt = ""
                path = ""
            }
    }
    func submit() {
        var args: Fields = ["project": project, "path": path]
        if mode == "propose" {
            args["title"] = title
            args["content"] = prompt
        } else {
            args["text"] = prompt
        }
        dismiss()
        m.perform {
            guard let task = try await m.channel.call(mode, args) as? Fields else { throw Problem("任务结果待核实") }
            m.selectedTask = task.string("id")
            m.page = mode == "propose" ? .reviews : .work
            try await m.refresh()
        }
    }
}

struct Editor: View {
    @Binding var value: String
    var body: some View {
        TextEditor(text: $value).font(.system(.body, design: .monospaced)).scrollContentBackground(.hidden)
            .padding(5).background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 6))
            .overlay(RoundedRectangle(cornerRadius: 6).stroke(.quaternary))
    }
}

struct WorkDetail: View {
    @EnvironmentObject var m: Dashboard
    let item: Work
    @State private var text = ""
    @State private var revision = ""
    @State private var isEditing = false
    @State private var confirm = false
    var location: String {
        let name = m.settings.projects.first(where: { $0.id == item.project })?.name ?? item.project
        return name + " / " + (item.kind == "tool" ? item.service + " / " + item.tool : item.path)
    }
    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Text(item.label).fontWeight(.semibold).foregroundStyle(.tint)
                        Text("v\(item.version)").monospaced()
                        Spacer()
                        Text(item.category)
                    }.font(.callout)
                    Text(verbatim: item.title).font(.title2.bold()).textSelection(.enabled)
                    Text(verbatim: location).fontWeight(.medium).textSelection(.enabled)
                    Text(verbatim: item.id + "   ·   " + item.created).font(.caption.monospaced()).foregroundStyle(
                        .secondary
                    ).textSelection(.enabled)
                }
                if !item.error.isEmpty { Banner(message: item.error, color: .red) }
                if item.status == "uncertain" { Banner(message: "执行结果待核实，请先回查实际业务状态，不要重复提交。", color: .orange) }
                if !item.diff.isEmpty {
                    Panel("原文与提案", "arrow.left.arrow.right") {
                        DiffBlock(diff: item.diff)
                        DisclosureGroup("完整目标内容") {
                            Text(verbatim: item.content).monospaced().textSelection(.enabled).frame(
                                maxWidth: .infinity, alignment: .leading)
                        }
                    }
                } else if item.kind == "analysis" {
                    Panel("分析要求", "text.quote") { Text(verbatim: item.content).textSelection(.enabled) }
                }
                Panel(item.kind == "analysis" ? "临时专业 Agent" : "独立评审 Agent", "bubble.left.and.bubble.right") {
                    if item.messages.isEmpty && item.review.isEmpty {
                        Text("等待独立 Agent 返回结果").foregroundStyle(.secondary)
                    }
                    ForEach(item.messages.indices, id: \.self) { i in
                        let msg = item.messages[i]
                        let user = msg["role"] == "user"
                        VStack(alignment: .leading, spacing: 5) {
                            Text(user ? "补充意见" : "Mac Agent").font(.caption.weight(.medium)).foregroundStyle(
                                .secondary)
                            Text(verbatim: msg["text"] ?? "").textSelection(.enabled)
                        }.padding(10).frame(maxWidth: .infinity, alignment: .leading)
                            .background(
                                user ? Color.accentColor.opacity(0.08) : Color.secondary.opacity(0.07),
                                in: RoundedRectangle(cornerRadius: 8))
                    }
                    if !item.review.isEmpty && item.messages.last?["text"] != item.review {
                        Text(verbatim: item.review).textSelection(.enabled)
                    }
                    if item.canEdit || (item.kind == "analysis" && item.status == "completed") {
                        HStack {
                            TextField("追问或补充意见", text: $text, axis: .vertical).lineLimit(1...6).textFieldStyle(
                                .roundedBorder)
                            Button(item.kind == "analysis" ? "继续分析" : "讨论并重审") {
                                m.operate(item.kind == "analysis" ? "continue" : "discuss", task: item, text: text)
                            }.disabled(text.trimmed.isEmpty || m.dirty)
                        }
                    }
                }
                if !item.receipt.isEmpty && item.receipt != item.review {
                    Panel("执行回执", "checkmark.seal") {
                        Text(verbatim: item.receipt).monospaced().textSelection(.enabled)
                    }
                }
                if item.canEdit {
                    DisclosureGroup("编辑完整提案并重新评审", isExpanded: $isEditing) {
                        Editor(value: $revision).frame(minHeight: 170)
                        Button("以此版本重新评审") { m.operate("revise", task: item, text: revision) }.disabled(
                            revision.isEmpty || m.dirty)
                    }.onAppear { revision = item.content }
                }
            }.padding(20)
        }.safeAreaInset(edge: .bottom, spacing: 0) { actions }
            .alert("确认本次变更？", isPresented: $confirm) {
                Button("取消", role: .cancel) {}
                Button("本机认证并应用") { m.operate("approve", task: item) }
            } message: {
                Text(verbatim: location + " · v" + String(item.version) + "。批准仅对本次已评审内容有效。")
            }
    }
    @ViewBuilder var actions: some View {
        if item.canEdit || item.canCancel {
            HStack {
                if item.canCancel { Button("停止任务", role: .destructive) { m.operate("cancel", task: item) } }
                if item.canEdit {
                    Button("拒绝", role: .destructive) { m.operate("reject", task: item) }
                    Button("重新评审") { m.operate("review", task: item) }
                    Spacer()
                    if item.status == "approved" && !item.canApprove { Text("批准已过期").foregroundStyle(.orange) }
                    Button("确认执行…") { confirm = true }.buttonStyle(.borderedProminent)
                        .disabled(!item.canApprove || isEditing || !text.trimmed.isEmpty)
                }
            }.frame(maxWidth: .infinity).padding(15).background(.bar).disabled(m.dirty)
        }
    }
}
struct DiffBlock: View {
    let diff: String
    var body: some View {
        Text(styled).font(.system(.callout, design: .monospaced)).textSelection(.enabled)
            .fixedSize(horizontal: false, vertical: true).frame(maxWidth: .infinity, alignment: .leading)
    }
    var styled: AttributedString {
        if diff.utf8.count > 48_000 { return AttributedString(diff) }
        var out = AttributedString()
        for s in diff.split(separator: "\n", omittingEmptySubsequences: false) {
            var line = AttributedString(String(s) + "\n")
            if s.first == "+" { line.foregroundColor = .green }
            if s.first == "-" { line.foregroundColor = .red }
            out += line
        }
        return out
    }
}
