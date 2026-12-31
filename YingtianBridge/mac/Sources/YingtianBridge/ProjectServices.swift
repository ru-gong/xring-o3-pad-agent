import SwiftUI

/// Only names come from the project. Endpoints, rules, tokens and bindings
/// live in the owner's policy. No project metadata is persisted or sent to Pad.
struct ProjectCatalog: Decodable, Equatable {
    let names: [String]
    let issues: [String]

    func automatic(in draft: [Service], applied: [Service]) -> [String] {
        guard issues.isEmpty else { return [] }
        return names.filter { name in
            guard let service = draft.first(where: { $0.id == name }), applied.contains(service), service.quickKind == nil,
                !service.rules.isEmpty else { return false }
            return service.rules.allSatisfy {
                $0.mode == "read" && $0.fixed.isEmpty && $0.digest.range(of: #"^[a-f0-9]{64}\z"#, options: .regularExpression) != nil
            }
        }
    }
}

extension Project {
    /// Add only existing services with actual rules. Never enable a project,
    /// change file scope, opt into proposals, or remove a manual selection.
    @discardableResult
    mutating func bind(_ names: [String], from available: [Service]) -> Int {
        var added = 0
        for name in names where !services.contains(name) {
            guard available.contains(where: { $0.id == name && !$0.rules.isEmpty && $0.available(to: id) }) else { continue }
            services.append(name)
            added += 1
        }
        return added
    }
}

struct ProjectServiceSetup {
    let projectID: String
    let serviceID: String
    let placeholder: Service?
}

extension Dashboard {
    func readCatalog(for project: Project, onImport: Bool = false) {
        perform { [self] in
            let catalog = try await channel.typed(ProjectCatalog.self, "project_services", ["root": project.root])
            guard let index = settings.projects.firstIndex(where: { $0.id == project.id && $0.root == project.root })
            else { return }
            projectCatalogs[project.id] = catalog
            // Refresh is informational. Never re-check something the owner unticked.
            if onImport && settings.projects[index] == project && !project.enabled && project.services.isEmpty {
                let available = settings.services
                let names = catalog.automatic(in: available, applied: appliedSettings?.services ?? [])
                let count = settings.projects[index].bind(names, from: available)
                if count > 0 {
                    notice = "项目草稿已选中 \(count) 个只读服务。请核对项目内的 MCP 清单和文件范围后再应用。"
                }
            }
        }
    }

    func configureService(_ name: String, for project: Project, kind: String = "unknown") {
        var placeholder: Service?
        if !settings.services.contains(where: { $0.id == name }) {
            // The only prefilled field from the project itself is its ID.
            let item = Discovered(id: name, kind: kind, source: "project", enabled: "true")
            guard !item.blocked else { return }
            placeholder = item.suggested
            settings.services.append(item.suggested)
        }
        selectedProject = project.id
        serviceSetup = ProjectServiceSetup(projectID: project.id, serviceID: name, placeholder: placeholder)
        page = .services
    }

    func returnToProject(_ setup: ProjectServiceSetup, bind: Bool) {
        defer { serviceSetup = nil }
        guard let index = settings.projects.firstIndex(where: { $0.id == setup.projectID }) else { return }
        if bind {
            let available = settings.services
            settings.projects[index].bind([setup.serviceID], from: available)
        } else if let blank = setup.placeholder, settings.services.contains(blank) {
            settings.removeService(blank.id)
        }
        selectedProject = setup.projectID
        page = .projects
    }
}

struct ProjectServiceSection: View {
    @EnvironmentObject private var m: Dashboard
    @Binding var project: Project
    @State private var pending: [Service] = []
    @State private var review = false
    @State private var quick: QuickKind?
    @State private var replacing: String?
    @State private var showOthers = false
    @State private var localServices: [Discovered]?
    private var additions: [Discovered] {
        (localServices ?? []).filter { item in
            QuickKind(source: item.id) == nil && !item.blocked && !services.contains { $0.id == item.id }
        }
    }

    private var catalog: ProjectCatalog? { m.projectCatalogs[project.id] }
    private var related: [String] {
        (catalog?.names ?? []).filter { Service(id: $0).quickKind == nil }
    }
    private var services: [Service] { m.settings.services.filter { $0.available(to: project.id) } }
    private var missing: [String] {
        related.filter { name in
            !services.contains { existing in
                existing.id == name || (existing.quickKind != nil && existing.quickKind == QuickKind(source: name)
                    && project.services.contains(existing.id))
            }
        }
    }
    private var visible: [Service] {
        services.filter { related.contains($0.id) || project.services.contains($0.id) }
    }
    private var others: [Service] {
        services.filter { !related.contains($0.id) && !project.services.contains($0.id) }
    }
    private var templates: [Project] {
        m.settings.projects.filter { $0.id != project.id && !available($0.services).isEmpty }
    }
    private func available(_ names: [String]) -> [Service] {
        services.filter { $0.quickKind == nil && names.contains($0.id) && !project.services.contains($0.id) && !$0.rules.isEmpty }
    }
    private func prepare(_ names: [String]) {
        pending = available(names)
        review = !pending.isEmpty
    }
    var body: some View {
        Section("只读快捷绑定") {
            HStack(spacing: 12) {
                ForEach(QuickKind.allCases) { kind in
                    Button(kind.rawValue + "…", systemImage: kind.symbol) { replacing = nil; quick = kind }
                }
            }.buttonStyle(.bordered)
            Text("选择岗位、微信会话或登录 SCM。自动设置工具和参数，独立于文件范围。")
                .font(.callout).foregroundStyle(.secondary)
        }.sheet(item: $quick) { QuickSheet(kind: $0, projectID: project.id, replacing: replacing) }
        Section("项目关联的 MCP") {
            HStack {
                Text("已绑定 \(project.services.count) 个服务").fontWeight(.medium)
                Spacer()
                Button(catalog == nil ? "识别关联 MCP" : "重新识别") { m.readCatalog(for: project) }
                    .help("仅读取此项目的 .mcp.json、.vscode/mcp.json 和 .codex/config.toml 中的服务名和启用状态。")
                if !related.isEmpty {
                    Button("绑定全部关联…") { prepare(related) }
                        .disabled(available(related).isEmpty)
                }
            }
            if let catalog {
                ForEach(catalog.issues, id: \.self) { Text(verbatim: $0).foregroundStyle(.orange) }
                Text(related.isEmpty
                    ? "未发现可用的项目声明。可沿用其他项目的服务，或手动添加。"
                    : "发现 \(related.count) 个服务声明。首次导入只预选同名且已应用、锁定定义、无固定参数的只读服务。")
                    .font(.callout).foregroundStyle(.secondary)
            }
            ForEach(visible) { service in row(service) }
            ForEach(missing, id: \.self) { name in
                HStack {
                    Text(verbatim: name).textSelection(.enabled)
                    Spacer()
                    Text("未登记").foregroundStyle(.secondary)
                    if let kind = QuickKind(source: name) {
                        Button("只读绑定…") { replacing = nil; quick = kind }
                    } else {
                        Button("单独配置…") { m.configureService(name, for: project) }
                    }
                }
            }
            if !others.isEmpty {
                DisclosureGroup("其他已登记服务（\(others.count)）", isExpanded: $showOthers) {
                    ForEach(others) { service in row(service) }
                }
            }
            if localServices != nil {
                if additions.isEmpty {
                    Text("没有其他可添加的本机服务。").font(.callout).foregroundStyle(.secondary)
                } else {
                    ForEach(additions, id: \.unique) { item in
                        HStack {
                            Text(verbatim: item.id)
                            Text(verbatim: item.source).foregroundStyle(.secondary)
                            Spacer()
                            Button("单独配置…") { m.configureService(item.id, for: project, kind: item.kind) }
                        }
                    }
                }
            }
            HStack {
                Button(localServices == nil ? "从本机添加…" : "收起本机列表") {
                    if localServices != nil { localServices = nil }
                    else {
                        m.perform { localServices = try await m.channel.typed([Discovered].self, "discover") }
                    }
                }.help("列出可独立配置的本机服务名称和来源。不会启动程序或复制凭据。")
                if !templates.isEmpty {
                    Menu("沿用其他项目…") {
                        ForEach(templates) { other in
                            Button { prepare(other.services) } label: {
                                Text(verbatim: "\(other.name) · \(other.id)")
                            }
                        }
                    }.fixedSize()
                }
                Button("为此项目添加只读快照…") { m.addSnapshot(to: project.id) }
                Button("管理 MCP 工具") { m.serviceSetup = nil; m.page = .services }
            }
        }.sheet(isPresented: $review) {
            VStack(alignment: .leading, spacing: 14) {
                Text("绑定到「\(project.name)」").font(.title2.bold())
                Text("以下服务沿用 Mac 已设置的工具和参数范围。请核对固定范围是否适用于本项目。")
                List(pending) { service in
                    VStack(alignment: .leading, spacing: 4) {
                        Text(verbatim: service.displayTitle).font(.headline)
                        ForEach(service.rules) { rule in
                            Text(verbatim: rule.summary).font(.callout).textSelection(.enabled)
                        }
                    }.padding(.vertical, 4)
                }
                Text("只更改当前项目草稿，保留原有选择。提案仍须单独开放和审批。").foregroundStyle(.secondary)
                HStack {
                    Spacer()
                    Button("取消") { review = false }.keyboardShortcut(.cancelAction)
                    Button("绑定 \(pending.count) 个服务") {
                        let current = services
                        if pending.allSatisfy(current.contains) {
                            project.bind(pending.map(\.id), from: current)
                        } else {
                            m.error = "服务配置已变化，请重新核对。"
                        }
                        review = false
                    }.buttonStyle(.borderedProminent)
                }
            }.padding(22).frame(width: 520, height: 410)
        }
    }

    private func row(_ service: Service) -> some View {
        let bound = project.services.contains(service.id)
        return HStack {
            Toggle(isOn: Binding(
                get: { project.services.contains(service.id) },
                set: { enabled in
                    if enabled { let current = services; project.bind([service.id], from: current) }
                    else { project.services.removeAll { $0 == service.id } }
                })
            ) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: service.displayTitle)
                    Text(verbatim: service.rules.isEmpty ? "未设置工具规则" : service.rules.map(\.summary).joined(separator: "\n"))
                        .font(.caption).foregroundStyle(.secondary)
                }
            }.disabled(!bound && service.rules.isEmpty)
            Spacer()
            if let kind = service.quickKind {
                Button(kind == .scm ? "刷新授权…" : "重新绑定…") { replacing = kind == .scm ? nil : service.id; quick = kind }
            } else {
                Button("配置…") { m.configureService(service.id, for: project) }
            }
        }
    }
}

private extension Rule {
    var summary: String {
        let scope = fixed.keys.sorted().map { "\($0)=\(fixed[$0] ?? "")" }.joined(separator: "，")
        let operation = mode == "write" ? "仅提案" : "只读"
        return [operation, tool, scope, digest.isEmpty ? "未锁定定义" : ""]
            .filter { !$0.isEmpty }.joined(separator: " · ")
    }
}
