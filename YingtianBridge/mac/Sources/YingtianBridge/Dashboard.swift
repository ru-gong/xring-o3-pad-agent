import CryptoKit
import SwiftUI

enum Page: String, CaseIterable, Identifiable {
    case home = "工作台"
    case projects = "项目"
    case services = "MCP 工具"
    case agent = "Agent"
    case reviews = "评审中心"
    case work = "任务"
    case network = "设备与网络"
    var id: String { rawValue }
    var icon: String {
        switch self {
        case .home: return "rectangle.grid.2x2"
        case .projects: return "folder"
        case .services: return "switch.2"
        case .agent: return "cpu"
        case .reviews: return "checkmark.shield"
        case .work: return "list.bullet.rectangle"
        case .network: return "network"
        }
    }
}

@MainActor final class Dashboard: ObservableObject {
    @Published var page: Page = .home
    @Published var settings = Settings()
    @Published var selectedProject: String?
    @Published var projectCatalogs = [String: ProjectCatalog]()
    @Published var serviceSetup: ProjectServiceSetup?
    @Published var runtime = Runtime()
    @Published var tasks: [Work] = []
    @Published var error: String?
    @Published var notice = ""
    @Published var busy = false
    @Published var trusted = false
    @Published var connected = false
    @Published var launchIssue = ""
    @Published var taskDetail: Work?
    @Published var selectedTask: String? {
        didSet {
            if selectedTask == oldValue { return }
            taskDetail = nil
            guard let id = selectedTask else { return }
            Task { [weak self] in
                guard let self else { return }
                do { try await self.loadDetail(id) } catch {
                    if self.selectedTask == id { self.error = error.localizedDescription }
                }
            }
        }
    }
    @Published var pendingKey = ""
    private var accessEpoch = UUID()
    private var previous = Settings()
    @Published private(set) var temporary = false
    var appliedSettings: Settings? { trusted ? previous : nil }
    var canApplyTemporary: Bool {
        connected && trusted && settings != previous && settings.isScopeChange(from: previous)
    }
    var canCheckAgent: Bool {
        connected && !dirty && !busy && settings.agent.responsesReady
    }
    func testAgent() {
        guard canCheckAgent else { return }
        perform { [self] in
            guard let result = try await channel.call("test_agent") as? Fields, result.jsonFlag("ok") else {
                throw Problem("引擎自检没有收到有效回执。")
            }
            notice = "独立评审引擎自检通过。已核对合成答复，未读取项目或创建任务。"
        }
    }
    private var key: SymmetricKey?
    private(set) var booted = false
    let channel = Channel()
    var dirty: Bool { previous != settings || !trusted }
    var reviews: [Work] { tasks.filter { $0.kind != "analysis" } }
    var waiting: [Work] { reviews.filter { $0.canEdit } }
    var handshake: Bool { connected && runtime.handshakeFresh }
    var stateLabel: String {
        !connected ? "核心离线" : !runtime.running ? "远程访问已关闭" : handshake ? "中转握手正常" : "等待中转握手"
    }
    var canStart: Bool { connected && !dirty && settings.identity.installed && !busy && !runtime.running }
    func perform(_ block: @escaping @MainActor () async throws -> Void) {
        guard !busy else { return }
        busy = true
        error = nil
        notice = ""
        Task {
            defer { busy = false }
            do { try await block() } catch { self.error = error.localizedDescription }
        }
    }
    func boot() {
        guard !booted else { return }
        booted = true
        signal(SIGPIPE, SIG_IGN)
        channel.closed = { [weak self] msg in
            self?.trusted = false
            self?.connected = false
            self?.runtime = Runtime()
            self?.launchIssue = msg
        }
        perform { [self] in
            do {
                let (saved, localKey) = try Persistence.load()
                key = localKey
                settings = saved
                previous = saved
                try channel.launch()
                connected = true
                try await configure(saved)
                try await refresh()
            } catch {
                launchIssue = error.localizedDescription
                throw error
            }
        }
        Task { [weak self] in
            while let self {
                try? await Task.sleep(nanoseconds: 3_000_000_000)
                if self.connected && self.trusted && !self.busy {
                    do { try await self.refresh() } catch {
                        self.launchIssue = "状态更新失败 · " + error.localizedDescription
                    }
                }
                if !self.connected && !self.busy { return }
            }
        }
    }
    func refresh() async throws {
        let state = try await channel.call("status")
        guard let state = state as? Fields else { throw Problem("无法获取核心状态") }
        runtime = Runtime(state)
        let value = try await channel.call("task_heads")
        let list = (value as? [Fields] ?? []).compactMap(Work.init)
        tasks = list.sorted { $0.created > $1.created }
        if let id = selectedTask {
            if let summary = list.first(where: { $0.id == id }) {
                if summary.version != taskDetail?.version || summary.status != taskDetail?.status
                    || summary.deadline != taskDetail?.deadline
                {
                    taskDetail = nil
                    try await loadDetail(id)
                }
            } else {
                selectedTask = nil
            }
        }
        launchIssue = ""
    }
    private func loadDetail(_ id: String) async throws {
        guard let row = try await channel.call("get", ["id": id]) as? Fields,
            let record = Work(row), record.id == id, selectedTask == id
        else { return }
        if let shown = taskDetail, shown.id == id && record.version < shown.version { return }
        taskDetail = record
    }
    private func configure(_ draft: Settings) async throws {
        trusted = false
        let obj = try JSONSerialization.jsonObject(with: JSONEncoder().encode(draft))
        guard let args = obj as? Fields else { throw Problem("配置格式错误") }
        do { try await channel.call("configure", args) } catch {
            if let state = try? await channel.call("status") as? Fields { runtime = Runtime(state) }
            throw error
        }
        runtime = Runtime()
        trusted = true
    }
    func apply(_ draft: Settings, transient: Bool = false) async throws {
        guard let key, connected else { throw Problem("请重新启动应用") }
        if let empty = draft.projects.first(where: { $0.enabled && $0.dirs.isEmpty && !$0.toolsOnly(in: draft.services) }) {
            throw Problem("请为「\(empty.name)」选择文件范围。仅使用只读快捷工具时，保留自动选择或 MCP 工具模式，清空评审规则并关闭独立分析和提案。")
        }
        if transient && !canApplyTemporary { throw Problem("仅项目和工具变更可临时应用。") }
        try await Secrets.authenticate(transient
            ? "仅本次运行应用项目与工具授权，断开远程并使旧评审失效。退出应用后恢复已保存的策略"
            : "保存本机授权策略，关闭当前远程访问并使旧评审失效")
        guard draft == settings else { throw Problem("认证期间草稿已变化，请重新核对。") }
        var effective = draft
        effective.identity = draft.identity.serverOnly
        let retired = previous.services.filter { source in
            source.profile == "scm"
                && !effective.services.contains(where: {
                    $0.id == source.id && $0.url == source.url && $0.caPem == source.caPem
                        && $0.profile == source.profile
                })
        }
        try await configure(effective)
        if transient {
            settings = effective
            previous = effective
            temporary = true
            notice = "已临时应用。请核对范围后单独开启远程访问。"
            try await refresh()
            return
        }
        do { try Persistence.save(effective, key: key) } catch {
            trusted = false
            channel.halt("策略未能持久化，已断开。请先解决存储问题。")
            throw error
        }
        settings = effective
        previous = effective
        pendingKey = ""
        temporary = false
        for endpoint in retired {
            do { try Secrets.remove(Secrets.oauthAccount(endpoint, "", "", "read")) } catch {
                self.error = "旧服务的独立刷新凭据未能从钥匙串删除，请在服务端撤销原授权。"
            }
        }
        notice = "策略已应用。远程访问已关闭，开启前请核对项目和设备。"
        try await refresh()
    }
    func applyTemporary() {
        guard canApplyTemporary else { return }
        let snapshot = settings
        perform { [self] in try await apply(snapshot, transient: true) }
    }
    func save() {
        let snapshot = settings
        perform { [self] in try await apply(snapshot) }
    }
    func discard() {
        settings = previous
        if !previous.projects.contains(where: { $0.id == selectedProject }) {
            selectedProject = previous.projects.first?.id
        }
        serviceSetup = nil
        pendingKey = ""
        notice = ""
    }
    func start() {
        guard canStart else { return }
        let ticket = accessEpoch
        perform { [self] in
            try await Secrets.authenticate("为已配对设备开启远程访问")
            guard ticket == accessEpoch && canStartWhenBusy else { return }
            try await channel.call("start")
            try await refresh()
        }
    }
    private var canStartWhenBusy: Bool { connected && !dirty && settings.identity.installed }
    func stop() {
        accessEpoch = UUID()
        // Never queue emergency stop behind model calls or other UI operations.
        Task {
            do {
                try await channel.call("stop")
                runtime = Runtime()
                notice = "远程访问已关闭。"
            } catch { channel.halt("暂停未收到回执，已关闭连接器核心。请检查任务状态。") }
        }
    }
    func generate() {
        perform { [self] in
            guard let pair = try await channel.call("generate") as? Fields, !pair.string("privateKey").isEmpty else {
                throw Problem("生成密钥失败")
            }
            settings.network.privateKey = pair.string("privateKey")
            pendingKey = pair.string("publicKey")
        }
    }
    func chooseDirectory(_ prompt: String) -> URL? {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        panel.prompt = prompt
        return panel.runModal() == .OK ? panel.url?.resolvingSymlinksInPath().standardizedFileURL : nil
    }
    func pair() {
        let draft = settings
        guard !draft.network.address.isEmpty else {
            error = "请先填写 Mac 隧道 IP。"
            return
        }
        guard let parent = chooseDirectory("选择平板凭据导出位置") else { return }
        guard (1...65535).contains(draft.network.port) else {
            error = "请核对端口"
            return
        }
        if (draft.projects + previous.projects).contains(where: {
            $0.root == parent.path || parent.path.hasPrefix($0.root + "/")
        }) {
            error = "凭据不得导出到已导入项目中。"
            return
        }
        let output = parent.appendingPathComponent("YingtianPad-" + UUID().uuidString.prefix(8))
        perform { [self] in
            try await Secrets.authenticate("签发新的平板身份并导出一次性分发的客户端密钥")
            let id = try await channel.typed(Identity.self, "pair", ["address": draft.network.address])
            try Persistence.exportPad(id, network: draft.network, at: output)
            settings.identity = id.serverOnly
            settings.padApprovalKey = ""
            notice = "已导出至 \(output.path)。应用更改后新配对生效，原设备审批公钥已清空。"
        }
    }
    func importProject() {
        guard let folder = chooseDirectory("导入项目") else { return }
        if let reason = Self.invalidRoot(folder, existing: settings.projects) {
            error = reason
            return
        }
        var p = Project()
        p.name = folder.lastPathComponent
        p.root = folder.path
        settings.projects.append(p)
        selectedProject = p.id
        readCatalog(for: p, onImport: true)
    }
    nonisolated static func invalidRoot(_ folder: URL, existing: [Project]) -> String? {
        let path = folder.resolvingSymlinksInPath().standardizedFileURL.path
        let home = FileManager.default.homeDirectoryForCurrentUser.resolvingSymlinksInPath().path
        if folder.pathComponents.contains(where: { $0.hasPrefix(".") || $0.lowercased().hasPrefix("yingtianpad-") }) {
            return "不允许将隐藏目录或平板配对凭据目录作为项目。"
        }
        if path.hasPrefix(home + "/Library/")
            || ["/", home, home + "/Documents", home + "/Desktop", home + "/Library", "/Users"].contains(path)
        {
            return "请选择项目文件夹，不能开放整个主目录、桌面或文稿目录。"
        }
        guard
            !existing.contains(where: {
                $0.root == path || $0.root.hasPrefix(path + "/") || path.hasPrefix($0.root + "/")
            })
        else { return "请勿导入重复或互相包含的项目。" }
        return nil
    }
    func operate(_ op: String, task: Work, text: String = "") {
        guard !dirty else {
            error = "请应用或撤销待保存的策略更改。"
            return
        }
        let ticket = accessEpoch
        perform { [self] in
            if op == "approve" {
                guard task.canApprove else { throw Problem("当前提案不可批准") }
                try await Secrets.authenticate("应用 \(task.id.prefix(12)) 的 v\(task.version) 版变更", approval: true)
                guard !dirty, let fresh = try await channel.call("get", task.args()) as? Fields,
                    let current = Work(fresh), task.matchesApproval(current), ticket == accessEpoch
                else { throw Problem("评审内容已发生变化，请重新核实。") }
            }
            try await channel.call(op, task.args(text))
            try await refresh()
        }
    }
}
