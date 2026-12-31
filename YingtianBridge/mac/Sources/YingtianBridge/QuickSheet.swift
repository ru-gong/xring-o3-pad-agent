import SwiftUI

struct QuickSheet: View {
    @EnvironmentObject private var m: Dashboard
    @Environment(\.dismiss) private var dismiss
    let kind: QuickKind
    let projectID: String?
    var replacing: String? = nil
    @State private var alias = ""
    @State private var destination = ""
    @State private var options = [QuickOption]()
    @State private var selected = ""
    @State private var search = ""
    @State private var source: Service?
    @State private var failed = ""
    @State private var progress = ""
    @State private var pending: Task<Void, Never>?
    @State private var freshLogin = false
    @StateObject private var loop = Loopback()
    @State private var waitingForLogin = false
    @State private var verifiedSearch: ContinuousClock.Instant?

    private var project: Project? {
        m.settings.projects.first { $0.id == (projectID ?? destination) }
    }
    private var choice: QuickOption? { options.first { $0.id == selected } }
    private var busy: Bool { pending != nil || m.busy }
    private var ready: Bool { project != nil && (kind == .scm ? source != nil : choice != nil) }

    var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            Label("绑定" + kind.rawValue, systemImage: kind.symbol).font(.title2.bold())
            if let projectID, let p = m.settings.projects.first(where: { $0.id == projectID }) {
                Text(verbatim: "当前项目 · " + p.name).font(.headline)
            } else {
                Picker("绑定到项目", selection: $destination) {
                    Text("请选择项目").tag("")
                    ForEach(m.settings.projects) { p in Text(verbatim: p.name + " · " + p.id).tag(p.id) }
                }.disabled(busy)
            }
            Divider()
            Group {
                switch kind {
                case .memory:
                    Text("从本机已生效的岗位记忆和文档片段中搜索。只开放所选岗位，不读取原始对话，不回填、不写入。")
                    Picker("岗位", selection: $selected) {
                        Text("选择一个岗位").tag("")
                        ForEach(options) { option in
                            Text(verbatim: option.name + " · " + option.id).tag(option.id)
                        }
                    }
                    Text("工具范围 · 关键词查询，每次最多 10 条。绑定后可继续添加其他岗位。")
                        .font(.callout).foregroundStyle(.secondary)
                case .wechat:
                    Text("先在 Mac 查询会话名称，再选择唯一的联系人或群聊。平板只能在这个会话中按关键词查询消息和上下文。")
                    HStack {
                        TextField("群名、联系人或准确的微信会话 ID", text: $search)
                            .textFieldStyle(.roundedBorder)
                            .onSubmit { lookup() }
                            .onChange(of: search) { _, _ in
                                selected = ""
                                options = []
                                failed = ""
                            }
                        Button("查找会话", action: lookup).disabled(search.trimmed.isEmpty)
                    }
                    if !options.isEmpty {
                        Picker("仅此会话", selection: $selected) {
                            Text("请选择会话").tag("")
                            ForEach(options) { option in
                                Text(verbatim: option.name + " · " + option.id).tag(option.id)
                            }
                        }
                    }
                    Text("会话列表仅在本机显示。微信查询保留网关的独立审计，最多返回 10 条命中。")
                        .font(.callout).foregroundStyle(.secondary)
                case .scm:
                    Text("自动配置物料搜索、物料详情、BOM、业务对象列表和操作说明。实际范围由工具目录和本人只读授权共同决定。")
                    if let source {
                        LabeledContent("本机登记的服务") { Text(verbatim: URL(string: source.url)?.host ?? "") }
                        Text("数据范围取决于 SCM 账号权限，项目目录不会限制它。首次绑定会打开浏览器，本次授权有时效，重启或到期后请点「刷新授权」。")
                            .font(.callout).foregroundStyle(.secondary)
                        if !failed.isEmpty {
                            Toggle("重新在浏览器授权", isOn: $freshLogin)
                        }
                    }
                }
                if let choice, kind != .scm {
                    TextField("平板显示名", text: $alias, prompt: Text(choice.label(kind)))
                        .textFieldStyle(.roundedBorder)
                    Text("该名称会显示在 Hermes 的工具清单里，可改成别名。")
                        .font(.caption).foregroundStyle(.secondary)
                }
                if let replacing, let old = m.settings.services.first(where: { $0.id == replacing }) {
                    Text("应用后将替换「" + old.displayTitle + "」的原授权。").foregroundStyle(.orange)
                }
            }.disabled(busy)
            if !progress.isEmpty {
                HStack {
                    ProgressView().controlSize(.small)
                    Text(verbatim: progress).font(.callout)
                }
            }
            if !failed.isEmpty { Text(verbatim: failed).foregroundStyle(.red).textSelection(.enabled) }
            Divider()
            HStack {
                Text("先加入草稿，认证应用后才开放。").font(.caption).foregroundStyle(.secondary)
                Spacer()
                Button("取消") {
                    pending?.cancel()
                    loop.close()
                    dismiss()
                }.keyboardShortcut(.cancelAction).disabled(busy && !waitingForLogin)
                Button(kind == .scm ? "授权并绑定" : "绑定到项目", action: bind)
                    .buttonStyle(.borderedProminent).disabled(busy || !ready)
            }
        }
        .padding(24).frame(width: 550).fixedSize(horizontal: false, vertical: true)
        .interactiveDismissDisabled(busy)
        .onChange(of: selected) { _, _ in alias = choice?.label(kind) ?? "" }
        .onAppear {
            destination = projectID ?? m.selectedProject ?? ""
            if kind == .memory {
                run("正在读取本机岗位登记…") {
                    options = try await m.channel.typed([QuickOption].self, "memory_roles")
                }
            } else if kind == .scm {
                run("正在核对本机 SCM 地址…") {
                    let preset = try await m.channel.typed(QuickPreset.self, "scm_preset")
                    source = try preset.service(for: .scm, project: "", choice: nil)
                }
            }
        }.onDisappear {
            pending?.cancel()
            loop.close()
        }
    }

    private func run(_ message: String, _ work: @escaping @MainActor () async throws -> Void) {
        guard !busy else { return }
        failed = ""
        progress = message
        pending = Task { @MainActor in
            defer {
                progress = ""
                pending = nil
            }
            do { try await work() } catch { failed = error.localizedDescription }
        }
    }

    private func lookup() {
        let query = search.trimmed
        guard !busy, !query.isEmpty else { return }
        selected = ""
        options = []
        run("正在查找本机会话…") {
            verifiedSearch = nil
            try await Secrets.authenticate("本次查找微信会话并核验所选会话的只读工具目录，不读取消息正文")
            let verified = ContinuousClock.now
            options = try await m.channel.typed([QuickOption].self, "wechat_choices", ["query": query])
            verifiedSearch = verified
            if options.count == 1 { selected = options[0].id }
            if options.isEmpty { failed = "未找到可固定的会话，请换一个名称或使用准确的会话 ID。" }
        }
    }

    private func bind() {
        guard let project, ready else { return }
        let before = m.settings
        run("正在核对只读范围…") {
            var service: Service
            if kind == .scm, let source {
                service = try await authorizeSCM(source)
            } else if let choice {
                if kind == .wechat {
                    let verified = verifiedSearch
                    verifiedSearch = nil
                    if verified.map({ $0.duration(to: .now) < .seconds(90) }) != true {
                        try await Secrets.authenticate("核对本机微信只读网关，并锁定所选会话的搜索工具")
                    }
                }
                let op = kind == .wechat ? "wechat_preset" : "memory_preset"
                let preset = try await m.channel.typed(
                    QuickPreset.self, op,
                    ["project": project.id, "selection": choice.id, "pin": choice.pin ?? ""])
                service = try preset.service(for: kind, project: project.id, choice: choice)
                if !alias.trimmed.isEmpty { service.scopeName = alias.trimmed }
            } else {
                throw Problem("请重新选择绑定范围。")
            }
            try Task.checkCancellation()
            guard m.settings == before, m.connected else { throw Problem("设置已发生变化，请重新核对。") }
            try m.settings.stageQuick(service, project: project, replacing: replacing)
            m.selectedProject = project.id
            m.notice =
                "「\(project.name)」已选择\(service.displayTitle)，共 \(service.rules.count) 项只读查询。"
                + (m.dirty ? "请核对后认证并应用。" : "已在当前策略中。")
            dismiss()
        }
    }

    @MainActor private func authorizeSCM(_ source: Service) async throws -> Service {
        guard !m.runtime.running else { throw Problem("请先断开远程访问，再登录 SCM。") }
        let account = Secrets.oauthAccount(source, "", "", "read")
        try await Secrets.authenticate("绑定 SCM 只读查询，使用连接器独立登录或刷新授权")
        if !freshLogin,
            let current = m.settings.services.first(where: {
                $0.id == source.id && $0.url == source.url && $0.caPem.isEmpty && !$0.token.isEmpty
                    && ($0.accessUntil ?? .distantPast).timeIntervalSinceNow > 60
            }), project?.services.contains(current.id) == false
        {
            return try await loadRules(current)
        }
        let result: Any
        let client: String
        let redirect: String
        if !freshLogin, let data = try Secrets.read(account) {
            let saved = try JSONDecoder().decode(RefreshState.self, from: data)
            client = saved.client
            redirect = saved.redirect
            try Secrets.remove(account)
            result = try await m.channel.call(
                "scm_refresh",
                [
                    "url": source.url, "clientId": client, "redirectUri": redirect,
                    "scope": "read", "refreshToken": saved.token,
                ])
        } else {
            redirect = try await loop.begin()
            defer {
                loop.close()
                waitingForLogin = false
                loop.callback = ""
            }
            guard
                let reply = try await m.channel.call(
                    "scm_begin",
                    [
                        "url": source.url, "clientId": "", "redirectUri": redirect, "scope": "read",
                    ]) as? Fields,
                let url = URL(string: reply.string("url")), url.scheme == "https",
                url.host == URL(string: source.url)?.host, url.path == "/oauth/authorize",
                !reply.string("clientId").isEmpty, NSWorkspace.shared.open(url)
            else { throw Problem("未能打开 SCM 授权页。") }
            client = reply.string("clientId")
            progress = "请在浏览器确认 SCM 只读授权，完成后将自动返回。"
            waitingForLogin = true
            let until = Date().addingTimeInterval(590)
            while loop.callback.isEmpty && Date() < until {
                try await Task.sleep(nanoseconds: 200_000_000)
            }
            try Task.checkCancellation()
            waitingForLogin = false
            guard loop.callback.hasPrefix(redirect + "?") else { throw Problem("授权等待已过期，请重试。") }
            result = try await m.channel.call(
                "scm_complete", ["url": source.url, "callbackUrl": loop.callback])
        }
        guard let reply = result as? Fields, !reply.string("refreshToken").isEmpty,
            !reply.string("accessToken").isEmpty
        else { throw Problem("授权状态不明确，请重新登录。") }
        let state = RefreshState(
            token: reply.string("refreshToken"), client: client, redirect: redirect)
        try Secrets.store(account, JSONEncoder().encode(state))
        var service = source
        service.token = reply.string("accessToken")
        if let ttl = reply["expiresIn"] as? Int, ttl > 0 {
            service.accessUntil = Date().addingTimeInterval(TimeInterval(ttl))
        }
        return try await loadRules(service)
    }

    @MainActor private func loadRules(_ current: Service) async throws -> Service {
        var service = current
        progress = "正在核对白名单和工具目录…"
        let rules = try await m.channel.typed(
            [QuickRule].self, "scm_rules",
            ["url": service.url, "accessToken": service.token])
        service.rules = try rules.map { try $0.checked() }
        return service
    }
}

struct QuickDetails: View {
    @EnvironmentObject private var m: Dashboard
    let service: Service
    let kind: QuickKind
    let remove: () -> Void
    @State private var confirmRemove = false
    @State private var binding = false
    private var projects: [Project] {
        m.settings.projects.filter { $0.services.contains(service.id) }
    }
    var body: some View {
        Form {
            Section("快捷绑定 · 只读") {
                Label(service.displayTitle, systemImage: kind.symbol).font(.headline)
                LabeledContent("绑定项目") {
                    Text(verbatim: projects.isEmpty ? "未绑定" : projects.map(\.name).joined(separator: "、"))
                }
                if kind == .scm {
                    if let until = service.accessUntil, until > Date() {
                        Text("本次授权至 " + until.formatted(date: .omitted, time: .standard) + "，重启后需刷新。").font(
                            .callout)
                    } else {
                        Text("请先刷新独立授权，再认证并应用。").font(.callout).foregroundStyle(.orange)
                    }
                } else {
                    Text("范围已锁定。重新绑定会替换原授权，新增范围请从项目页操作。").font(.callout)
                }
                if !m.settings.projects.isEmpty
                    && (kind == .scm || m.settings.projects.contains { $0.id == service.scopeProject })
                {
                    Button(kind == .scm ? "绑定项目或刷新授权…" : "重新绑定…") { binding = true }
                }
            }
            Section("已锁定的查询工具") {
                ForEach(service.rules) { rule in
                    VStack(alignment: .leading, spacing: 5) {
                        Text(verbatim: rule.tool).monospaced()
                        Text(verbatim: rule.params.joined(separator: "、")).font(.caption).foregroundStyle(
                            .secondary)
                    }
                }
            }
            Button("移除服务和项目绑定", role: .destructive) { confirmRemove = true }
                .confirmationDialog("从所有已绑定项目中移除此项？", isPresented: $confirmRemove) {
                    Button("移除绑定", role: .destructive, action: remove)
                    Button("取消", role: .cancel) {}
                }
        }.formStyle(.grouped)
            .sheet(isPresented: $binding) {
                QuickSheet(
                    kind: kind, projectID: service.scopeProject, replacing: kind == .scm ? nil : service.id)
            }
    }
}
