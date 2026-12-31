import SwiftUI

@main struct BridgeApp: App {
    @StateObject private var model = Dashboard()
    var body: some Scene {
        Window("玄戒连接器", id: "main") {
            Console().environmentObject(model)
                .onAppear { model.boot() }
                .onReceive(NotificationCenter.default.publisher(for: NSApplication.willTerminateNotification)) { _ in
                    model.channel.halt("正在退出")
                }
        }
        .defaultSize(width: 1060, height: 755)
        MenuBarExtra("玄戒连接器", systemImage: model.runtime.running ? "link.circle.fill" : "link.circle") {
            QuickMenu().environmentObject(model)
        }
    }
}

struct QuickMenu: View {
    @EnvironmentObject var m: Dashboard
    @Environment(\.openWindow) var open
    func show(_ page: Page) {
        m.page = page
        open(id: "main")
        NSApp.activate(ignoringOtherApps: true)
    }
    var body: some View {
        Text(m.stateLabel)
        if m.runtime.running {
            Button("立即断开远程访问", role: .destructive, action: m.stop)
        } else {
            Button("开启远程访问") {
                show(.network)
                m.start()
            }.disabled(!m.canStart)
        }
        Divider()
        Button("打开工作台") { show(.home) }
        Button("项目授权") { show(.projects) }
        Button("MCP 工具") { show(.services) }
        Button("评审中心　\(m.waiting.count)") { show(.reviews) }
        Button("设备与网络") { show(.network) }
        Divider()
        Button("退出连接器") { NSApp.terminate(nil) }
    }
}

struct PageSidebar: View {
    @Binding var selection: Page
    let waitingCount: Int
    @FocusState private var focused: Page?

    var body: some View {
        ScrollView {
            VStack(spacing: 3) {
                ForEach(Page.allCases) { page in
                    let selected = page == selection
                    let count = page == .reviews ? waitingCount : 0
                    Button {
                        selection = page
                        focused = page
                    } label: {
                        HStack {
                            Label(page.rawValue, systemImage: page.icon)
                            if count > 0 {
                                Spacer()
                                Text("\(count)").font(.caption.bold()).monospacedDigit()
                                    .padding(.horizontal, 6).padding(.vertical, 2)
                                    .background(.quaternary, in: Capsule())
                            }
                        }
                        .padding(8).frame(maxWidth: .infinity, alignment: .leading)
                        .background(
                            selected ? Color.accentColor.opacity(0.18) : .clear, in: RoundedRectangle(cornerRadius: 6))
                        .contentShape(Rectangle())
                    }
                    .focusable(true, interactions: .edit)
                    .focused($focused, equals: page)
                    .accessibilityIdentifier("sidebar.\(page.id)")
                    .accessibilityLabel(page.rawValue)
                    .accessibilityValue(count > 0 ? "\(count) 项待处理" : "")
                    .accessibilityAddTraits(selected ? .isSelected : [])
                }
            }
            .padding(8)
            .onMoveCommand { direction in
                let pages = Page.allCases
                guard let focused, let index = pages.firstIndex(of: focused),
                    direction == .up || direction == .down
                else { return }
                let next = index + (direction == .up ? -1 : 1)
                guard pages.indices.contains(next) else { return }
                selection = pages[next]
                self.focused = pages[next]
            }
        }
    }
}

struct Console: View {
    @EnvironmentObject var m: Dashboard
    var body: some View {
        NavigationSplitView {
            PageSidebar(selection: $m.page, waitingCount: m.waiting.count)
                .buttonStyle(.plain)
                .navigationSplitViewColumnWidth(min: 160, ideal: 186, max: 235)
                .safeAreaInset(edge: .bottom) {
                    VStack(alignment: .leading, spacing: 9) {
                        HStack {
                            Circle()
                                .fill(!m.connected || !m.runtime.running ? Color.secondary : m.handshake ? .green : .orange)
                                .frame(width: 8, height: 8)
                            Text(m.stateLabel).font(.callout)
                        }
                        Text("Mac · 内嵌 WireGuard").font(.caption).foregroundStyle(.secondary)
                    }.frame(maxWidth: .infinity, alignment: .leading).padding(16)
                }
        } detail: {
            VStack(spacing: 0) {
                if m.temporary {
                    Banner(message: "临时授权仅本次运行有效。断开连接会保留临时策略，退出应用后恢复常用策略。", color: .orange)
                }
                if !m.launchIssue.isEmpty { Banner(message: m.launchIssue, color: .red) }
                if !m.notice.isEmpty { Banner(message: m.notice, color: .accentColor) }
                if let error = m.error {
                    HStack {
                        Banner(message: error, color: .red)
                        Button("关闭") { m.error = nil }.padding(.trailing)
                    }
                }
                Group {
                    switch m.page {
                    case .home: Overview()
                    case .network: NetworkPage()
                    case .projects: ProjectPage()
                    case .services: ServicesPage()
                    case .agent: AgentPage()
                    case .reviews: WorkPage(reviewsOnly: true)
                    case .work: WorkPage(reviewsOnly: false)
                    }
                }.disabled(!m.connected || m.busy).frame(maxWidth: .infinity, maxHeight: .infinity)
                if m.dirty && m.connected {
                    Divider()
                    HStack {
                        Label("应用后将断开远程连接，旧评审需重审。", systemImage: "lock.shield").font(.callout).foregroundStyle(
                            .secondary)
                        Spacer()
                        Button("撤销", action: m.discard)
                        if m.canApplyTemporary {
                            Button("仅本次应用", action: m.applyTemporary)
                                .help("需本人认证。退出应用后恢复常用策略，已完成的写入和回执保留。")
                        }
                        Button(m.temporary ? "保存为常用策略" : "认证并应用", action: m.save).buttonStyle(.borderedProminent)
                    }.padding(14).disabled(m.busy)
                }
            }.navigationTitle(m.page.rawValue)
                .toolbar {
                    if m.busy { ProgressView().controlSize(.small) }
                    if m.runtime.running || (m.connected && m.busy) {
                        Button(role: .destructive, action: m.stop) { Label("立即断开", systemImage: "stop.circle") }.tint(
                            .red)
                    } else {
                        Button(action: m.start) { Label("开启远程访问", systemImage: "antenna.radiowaves.left.and.right") }
                            .disabled(!m.canStart)
                    }
                }
        }
        .frame(minWidth: 880, minHeight: 615)
    }
}

struct Banner: View {
    let message: String, color: Color
    var body: some View {
        Text(verbatim: message).textSelection(.enabled).font(.callout).frame(maxWidth: .infinity, alignment: .leading)
            .padding(12).background(color.opacity(0.09)).foregroundStyle(color)
    }
}
struct Panel<Content: View>: View {
    let title: String, symbol: String
    @ViewBuilder let content: Content
    init(_ title: String, _ symbol: String, @ViewBuilder content: () -> Content) {
        self.title = title
        self.symbol = symbol
        self.content = content()
    }
    var body: some View {
        VStack(alignment: .leading, spacing: 13) {
            Label(title, systemImage: symbol).font(.headline).foregroundStyle(.primary)
            content
        }.frame(maxWidth: .infinity, alignment: .leading).padding(17)
            .background(.background, in: RoundedRectangle(cornerRadius: 13))
            .overlay(RoundedRectangle(cornerRadius: 13).stroke(.quaternary))
    }
}
struct Overview: View {
    @EnvironmentObject var m: Dashboard
    @State private var previewDraft = false
    var body: some View {
        let scope = ScopeSummary(
            draft: m.settings, applied: m.appliedSettings, temporary: m.temporary, previewDraft: m.dirty && previewDraft)
        ScrollView {
            VStack(alignment: .leading, spacing: 19) {
                HStack(spacing: 18) {
                    Image(systemName: "point.3.connected.trianglepath.dotted").font(
                        .system(size: 36, weight: .medium)
                    )
                    .foregroundStyle(.teal).padding(15).background(
                        .teal.opacity(0.1), in: RoundedRectangle(cornerRadius: 16))
                    VStack(alignment: .leading, spacing: 4) {
                        Text("玄戒连接器").font(.title.bold())
                        Text(scope.device + "   /   yingtian-bridge").foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button(m.stateLabel) { m.page = .network }
                }
                if m.dirty {
                    HStack {
                        Label(
                            m.appliedSettings == nil ? "当前策略尚未确认，以下仅为草稿。" : "草稿尚未生效，任务仍显示实际状态。",
                            systemImage: "pencil.tip"
                        ).foregroundStyle(.orange)
                        Spacer()
                        if m.appliedSettings != nil {
                            Picker("查看策略", selection: $previewDraft) {
                                Text("已应用").tag(false)
                                Text("草稿").tag(true)
                            }.pickerStyle(.segmented).labelsHidden().frame(width: 156)
                        }
                    }
                }
                HStack(spacing: 12) {
                    metric(.projects, "已启用项目", scope.projects.count)
                    metric(.services, "已绑定工具", scope.toolCount)
                    metric(.reviews, "待处理", m.waiting.count)
                    metric(.work, "运行中", m.runtime.active)
                }
                ScopePanel(scope: scope)
                Panel("待处理提案", "checkmark.shield") {
                    if m.waiting.isEmpty { Text("暂时没有待处理的变更。").foregroundStyle(.secondary) }
                    ForEach(Array(m.waiting.prefix(5))) { item in
                        Button {
                            m.selectedTask = item.id
                            m.page = .reviews
                        } label: {
                            HStack {
                                Text(verbatim: item.title).lineLimit(1)
                                Spacer()
                                Text(item.label)
                                Image(systemName: "chevron.right")
                            }
                        }.buttonStyle(.link)
                    }
                }
                Text("默认离线启动。关闭窗口后应用仍驻留菜单栏，退出连接器会终止后台核心。").font(.callout).foregroundStyle(.secondary)
            }.padding(24)
        }
        .onChange(of: m.dirty) { _, _ in previewDraft = false }
    }
    func metric(_ page: Page, _ label: String, _ n: Int) -> some View {
        Button {
            m.page = page
        } label: {
            VStack(alignment: .leading, spacing: 6) {
                Label(label, systemImage: page.icon).foregroundStyle(.secondary).lineLimit(1)
                Text("\(n)").font(.system(size: 27, weight: .semibold, design: .rounded))
            }.frame(maxWidth: .infinity, alignment: .leading).padding(15).background(
                .quaternary.opacity(0.46), in: RoundedRectangle(cornerRadius: 12))
        }.buttonStyle(.plain)
    }
}

struct ScopePanel: View {
    @EnvironmentObject var m: Dashboard
    let scope: ScopeSummary

    var body: some View {
        Panel("平板访问范围 · " + scope.source.rawValue, "lock.shield") {
            if !scope.paired {
                HStack {
                    Text("请先配置中转并配对平板。")
                    Button("设备与网络") { m.page = .network }.buttonStyle(.link)
                }
            }
            if scope.projects.isEmpty {
                HStack {
                    Text("还没有启用项目。导入后，请指定允许访问的子目录。")
                    Button("管理项目") { m.page = .projects }.buttonStyle(.link)
                }
            }
            ForEach(scope.projects) { project in
                if project.id != scope.projects.first?.id { Divider() }
                HStack {
                    Label(project.name, systemImage: "folder").font(.headline)
                    Spacer()
                    Text("默认模式 · \(project.mode)").font(.callout).foregroundStyle(.secondary)
                }
                Grid(alignment: .leading, horizontalSpacing: 20, verticalSpacing: 10) {
                    GridRow {
                        Text(BridgeMode.files.title)
                        Text(verbatim: project.directories)
                            .foregroundStyle(project.wholeProject ? Color.orange : .primary)
                        Button("项目授权") { m.page = .projects }.buttonStyle(.link)
                    }
                    GridRow(alignment: .firstTextBaseline) {
                        Text(BridgeMode.tools.title)
                        if project.tools.isEmpty {
                            Text(project.toolStatus)
                        } else {
                            DisclosureGroup(project.toolStatus) {
                                ForEach(project.tools, id: \.self) { tool in
                                    Text(verbatim: (tool.proposal ? "提案" : "只读") + " · \(tool.service) / \(tool.name)")
                                        .font(.callout).textSelection(.enabled)
                                        .frame(maxWidth: .infinity, alignment: .leading)
                                }
                            }
                        }
                        Button("管理工具") { m.page = .services }.buttonStyle(.link)
                    }
                    GridRow {
                        Text(BridgeMode.analysis.title)
                        Text(project.analysis).frame(maxWidth: .infinity, alignment: .leading)
                        Button("独立引擎") { m.page = .agent }.buttonStyle(.link)
                    }
                    GridRow {
                        Text("变更提案")
                        Text(project.proposals)
                        Button("评审中心") { m.page = .reviews }.buttonStyle(.link)
                    }
                }
            }
            if !scope.projects.isEmpty {
                Text("默认模式仅用于未指定模式的请求。这里显示授权范围，实际连接状态请看上方。")
                    .font(.callout).foregroundStyle(.secondary)
            }
        }
    }
}
