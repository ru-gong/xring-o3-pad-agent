import SwiftUI

struct ServicesPage: View {
    @EnvironmentObject var m: Dashboard
    @State private var options = [Discovered]()
    @State private var searched = false
    @State private var customID = ""
    @State private var active: String?
    @State private var quick: QuickKind?
    var body: some View {
        HStack(spacing: 0) {
            VStack(alignment: .leading, spacing: 0) {
                List(selection: $active) {
                    Section("连接器独立配置") {
                        ForEach(m.settings.services) { endpoint in
                            VStack(alignment: .leading) {
                                Text(verbatim: endpoint.displayTitle).font(.headline)
                                Text("\(endpoint.kind.uppercased()) · \(endpoint.rules.count) 条规则").font(.caption)
                                    .foregroundStyle(.secondary)
                            }.tag(endpoint.id).padding(.vertical, 5)
                        }
                    }
                    Section("本机发现") {
                        Button("读取本机登记名称", systemImage: "magnifyingglass") {
                            m.perform {
                                let rows = try await m.channel.typed([Discovered].self, "discover")
                                let direct = Set(rows.filter { $0.quickKind != nil }.map(\.id))
                                options = rows.filter { !direct.contains($0.id) || $0.source == "codex" }
                                searched = true
                            }
                        }
                        if searched && options.isEmpty { Text("未发现服务").foregroundStyle(.secondary) }
                        ForEach(options, id: \.unique) { candidate in
                            VStack(alignment: .leading) {
                                Text(verbatim: candidate.id)
                                Text(candidate.source + " · " + candidate.kind).font(.caption).foregroundStyle(
                                    .secondary)
                                if let kind = candidate.quickKind {
                                    Button(m.settings.projects.isEmpty ? "先导入项目" : "只读绑定…") {
                                        if m.settings.projects.isEmpty { m.page = .projects }
                                        else { quick = kind }
                                    }.buttonStyle(.link)
                                } else if candidate.blocked {
                                    Text(candidate.reason).font(.caption).foregroundStyle(.orange)
                                } else {
                                    Button("单独配置") { add(candidate.suggested) }.buttonStyle(.link)
                                }
                            }.padding(.vertical, 3)
                        }
                    }
                }
                Divider()
                VStack(alignment: .leading, spacing: 9) {
                    HStack {
                        TextField("新服务 ID", text: $customID).textFieldStyle(.roundedBorder)
                        Button("添加") {
                            var s = Service()
                            s.id = customID.trimmed
                            add(s)
                            customID = ""
                        }
                        .disabled(customID.trimmed.isEmpty)
                    }
                    Button("添加岗位快照适配器…") { if let id = m.addSnapshot() { active = id } }
                }.padding()
            }.frame(width: 236)
            Divider()
            if let active, let i = m.settings.services.firstIndex(where: { $0.id == active }) {
                VStack(spacing: 0) {
                    if let setup = m.serviceSetup, setup.serviceID == active,
                       let project = m.settings.projects.first(where: { $0.id == setup.projectID }) {
                        HStack {
                            Button("返回项目") { m.returnToProject(setup, bind: false) }
                            Text(verbatim: project.name).lineLimit(1)
                            Spacer()
                            if !project.services.contains(active) {
                                Button("绑定并返回项目") { m.returnToProject(setup, bind: true) }
                                    .disabled(m.settings.services[i].rules.isEmpty)
                            }
                        }.padding()
                        Divider()
                    }
                    if let kind = m.settings.services[i].quickKind {
                        QuickDetails(service: m.settings.services[i], kind: kind) {
                            self.active = nil
                            m.settings.removeService(active)
                        }
                    } else {
                        ServiceEditor(endpoint: $m.settings.services[i]) {
                            self.active = nil
                            m.settings.removeService(active)
                            if let setup = m.serviceSetup, setup.serviceID == active {
                                m.returnToProject(setup, bind: false)
                            }
                        }.id(active)
                    }
                }
            } else {
                ContentUnavailableView(
                    "配置独立的 MCP 工具", systemImage: "switch.2",
                    description: Text("从项目页快捷绑定岗位记忆、微信或 SCM。读取登记名称不会启动服务或复制登录凭据。"))
            }
        }.sheet(item: $quick) { QuickSheet(kind: $0, projectID: nil) }
        .onAppear { active = m.serviceSetup?.serviceID ?? m.settings.services.first?.id }
    }
    func add(_ service: Service) {
        guard service.quickKind == nil else { m.error = "此标识仅用于项目快捷绑定。"; return }
        if !m.settings.services.contains(where: { $0.id == service.id }) { m.settings.services.append(service) }
        active = service.id
    }
}

struct ServiceEditor: View {
    @EnvironmentObject var m: Dashboard
    @Binding var endpoint: Service
    let remove: () -> Void
    @State private var items = [ToolInfo]()
    @State private var argsText = ""
    @State private var draft = ""
    @State private var reveal = false
    private var appliedService: Bool {
        m.appliedSettings?.services.contains(endpoint) == true
    }
    var body: some View {
        Form {
            Section(endpoint.id) {
                Picker(
                    "协议",
                    selection: Binding(
                        get: { endpoint.kind },
                        set: { kind in
                            if kind != endpoint.kind {
                                endpoint.kind = kind
                                endpoint.token = ""
                                endpoint.caPem = ""
                                endpoint.command = ""
                                endpoint.url = ""
                                endpoint.args = []
                                items = []
                                endpoint.rules = []
                            }
                        })
                ) {
                    Text("HTTPS").tag("http")
                    Text("stdio").tag("stdio")
                }.pickerStyle(.segmented)
                Picker("安全策略", selection: $endpoint.profile) {
                    Text("普通").tag("generic")
                    Text("SCM 只读").tag("scm")
                    Text("微信只读").tag("wechat")
                }
                if endpoint.kind == "http" {
                    TextField(
                        "服务地址",
                        text: Binding(
                            get: { endpoint.url },
                            set: {
                                endpoint.token = ""
                                endpoint.url = $0
                                items = []
                            }), prompt: Text("https://host/mcp"))
                    SecureField("独立 Token", text: $endpoint.token, prompt: Text("仅本次运行有效"))
                    DisclosureGroup("指定受信 CA（可选）") {
                        Editor(
                            value: Binding(
                                get: { endpoint.caPem },
                                set: {
                                    endpoint.token = ""
                                    endpoint.caPem = $0
                                    items = []
                                })
                        ).frame(height: 96)
                    }
                } else {
                    TextField("可执行文件", text: $endpoint.command, prompt: Text("绝对路径"))
                    TextField("参数，每行一个", text: $argsText, axis: .vertical).lineLimit(1...10)
                        .onChange(of: argsText) { _, v in endpoint.args = v.lines }
                    Text("仅限您审核过的可信程序。参数不得包含密钥。").font(.callout).foregroundStyle(.secondary)
                }
                Stepper("超时 \(endpoint.timeoutSeconds) 秒", value: $endpoint.timeoutSeconds, in: 1...120)
            }
            if endpoint.kind == "http" && endpoint.profile == "scm" {
                Section("SCM 独立 OAuth") {
                    OAuthPanel(service: $endpoint).id(endpoint.url)
                }
            }
            Section("工具范围") {
                Text(appliedService ? "请从工具目录添加规则。只对确认无业务写入的工具开放直接查询。" : "先在底部应用草稿中的服务配置，再读取工具目录。项目可以先保持关闭。").font(.callout).foregroundStyle(.secondary)
                Button("连接并检查工具目录…", systemImage: "checkmark.shield") { listTools() }.disabled(!appliedService)
                if !items.isEmpty {
                    DisclosureGroup("工具目录（\(items.count)）", isExpanded: $reveal) {
                        ForEach(items) { item in
                            VStack(alignment: .leading, spacing: 5) {
                                HStack {
                                    Text(verbatim: item.name).monospaced()
                                    Spacer()
                                    if endpoint.rules.contains(where: { $0.tool == item.name }) {
                                        Text("已添加").font(.caption)
                                    } else {
                                        Button("添加规则") {
                                            endpoint.rules.append(Rule(digest: item.digest, tool: item.name))
                                        }
                                    }
                                }
                                if !item.detail.isEmpty {
                                    Text(verbatim: String(item.detail.prefix(240))).font(.caption).foregroundStyle(
                                        .secondary)
                                }
                                if !item.params.isEmpty {
                                    Text(verbatim: item.params.joined(separator: ", ")).monospaced().textSelection(
                                        .enabled)
                                }
                            }
                        }
                    }
                }
                HStack {
                    TextField("手动指定工具名", text: $draft)
                    Button("添加规则") {
                        let hash = items.first(where: { $0.name == draft.trimmed })?.digest ?? ""
                        endpoint.rules.append(Rule(digest: hash, tool: draft.trimmed))
                        draft = ""
                    }.disabled(draft.trimmed.isEmpty || endpoint.rules.contains(where: { $0.tool == draft.trimmed }))
                }
            }
            ForEach($endpoint.rules) { $rule in
                Section(rule.tool) {
                    RuleEditor(rule: $rule)
                    Button("移除规则", role: .destructive) {
                        let tool = rule.tool
                        endpoint.rules.removeAll { $0.tool == tool }
                    }
                }
            }
            Button("移除服务和项目绑定", role: .destructive, action: remove)
        }.formStyle(.grouped)
            .onAppear { argsText = endpoint.args.joined(separator: "\n") }
            .onChange(of: endpoint.args) { _, v in if argsText.lines != v { argsText = v.joined(separator: "\n") } }

    }
    func listTools() {
        let selected = endpoint
        m.perform {
            try await Secrets.authenticate("连接已配置的 MCP，或启动这个服务的独立进程，读取工具定义")
            guard endpoint == selected, appliedService else { throw Problem("服务已变化，请重新核对。") }
            let tools = try await m.channel.call("tools", ["service": selected.id])
            items = (tools as? [Fields] ?? []).compactMap(ToolInfo.init)
            reveal = true
            m.notice = "发现 \(items.count) 个工具。仅完成目录查询，仍需核对工具副作用。"
        }
    }
}

struct RuleEditor: View {
    @Binding var rule: Rule
    @State private var dynamic = ""
    @State private var field = ""
    @State private var value = ""
    var body: some View {
        Picker("允许操作", selection: $rule.mode) {
            Text("直接查询").tag("read")
            Text("仅变更提案").tag("write")
        }
        TextField("动态参数", text: $dynamic, prompt: Text("按名称，用逗号分隔"))
            .onChange(of: dynamic) { _, v in rule.params = v.words }
            .onAppear { dynamic = rule.params.joined(separator: ", ") }
            .onChange(of: rule.params) { _, v in if dynamic.words != v { dynamic = v.joined(separator: ", ") } }
        ForEach(rule.fixed.keys.sorted(), id: \.self) { key in
            HStack {
                Text(verbatim: key)
                Spacer()
                Text(verbatim: rule.fixed[key] ?? "")
                Button("移除") { rule.fixed.removeValue(forKey: key) }
            }
        }
        HStack {
            TextField("固定参数名", text: $field)
            TextField("固定字符串值", text: $value)
            Button("固定") {
                rule.fixed[field.trimmed] = value
                field = ""
                value = ""
            }.disabled(field.trimmed.isEmpty)
        }
        if rule.digest.isEmpty {
            Text("未锁定工具定义。建议通过目录添加规则。").font(.caption).foregroundStyle(.orange)
        } else {
            Text("已锁定定义 · " + rule.digest.prefix(16)).font(.caption.monospaced()).foregroundStyle(.secondary)
        }
    }
}
