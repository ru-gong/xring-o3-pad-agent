import SwiftUI

struct NetworkPage: View {
    @EnvironmentObject var m: Dashboard
    var address: String {
        let host = m.settings.network.address.components(separatedBy: "/")[0]
        return host.contains(":") ? "[\(host)]" : host
    }
    var body: some View {
        Form {
            Section("Mac 内嵌 WireGuard") {
                LabeledContent("运行状态", value: m.stateLabel)
                TextField("中转端点", text: $m.settings.network.endpoint, prompt: Text("主机:UDP 端口"))
                TextField("中转公钥", text: $m.settings.network.peerPublicKey, prompt: Text("服务器的 WireGuard 公钥"))
                SecureField("预共享密钥（可选）", text: $m.settings.network.presharedKey)
                TextField("Mac 隧道地址", text: $m.settings.network.address, prompt: Text("单个 IP"))
                TextField("平板隧道地址", text: $m.settings.network.clientIP, prompt: Text("已有系统 WG 的 IP"))
                SecureField(
                    "Mac 私钥",
                    text: Binding(
                        get: { m.settings.network.privateKey },
                        set: {
                            m.pendingKey = ""
                            m.settings.network.privateKey = $0
                        }), prompt: Text("导入专用 Peer 私钥或生成新密钥"))
                LabeledContent("Mac 公钥") {
                    Text(m.pendingKey.isEmpty ? (m.dirty ? "应用后显示" : m.runtime.publicKey) : m.pendingKey)
                        .font(.system(.body, design: .monospaced)).textSelection(.enabled)
                    Button("生成新密钥", action: m.generate)
                }
                DisclosureGroup("连接参数") {
                    TextField("MCP 端口", value: $m.settings.network.port, format: .number.grouping(.never))
                    TextField("MTU", value: $m.settings.network.mtu, format: .number.grouping(.never))
                    TextField("保活间隔（秒）", value: $m.settings.network.keepalive, format: .number.grouping(.never))
                    ForEach(["lastHandshake", "txBytes", "rxBytes"], id: \.self) { name in
                        if let text = m.runtime.stats[name] { LabeledContent(name, value: text) }
                    }
                }
                Text("使用独立 Mac Peer。中转需登记对应公钥，平板须已允许路由至 Mac 的隧道地址。不会改动 macOS 系统 VPN、平板或云端设置。").font(.callout)
                    .foregroundStyle(.secondary)
            }
            Section("平板配对与身份认证") {
                TextField("设备名称", text: $m.settings.deviceName)
                if !address.isEmpty {
                    LabeledContent("Hermes 远程地址") {
                        Text(verbatim: m.settings.network.endpointURL).monospaced().textSelection(.enabled)
                    }
                }
                HStack {
                    Text(m.settings.identity.installed ? "已签发设备证书" : "未配对")
                    Spacer()
                    Button(m.settings.identity.installed ? "重新签发并导出…" : "签发并导出…", action: m.pair)
                    if m.settings.identity.installed {
                        Button("撤销配对", role: .destructive) {
                            m.settings.identity = Identity()
                            m.settings.padApprovalKey = ""
                        }
                    }
                }
                Text(
                    "Termux / Hermes 使用目录内全部四个文件。Pad Chat 单独导入 pad.json。请单独保管导出文件，不要存放在项目或云同步目录。重新配对或撤销后需应用策略。"
                ).font(.callout).foregroundStyle(.secondary)
                TextField("平板审批公钥（可选）", text: $m.settings.padApprovalKey, prompt: Text("P-256 SPKI Base64"))
                Text("留空时仅允许 Mac 本人审批。登记前务必在平板本机核对独立审批密钥，不能使用 Hermes 发来的未验证公钥。").font(.callout).foregroundStyle(
                    .secondary)
            }
        }.formStyle(.grouped)
    }
}
struct AgentPage: View {
    @EnvironmentObject var m: Dashboard
    var body: some View {
        Form {
            Section("独立分析与评审") {
                Toggle("启用本机 Agent 引擎", isOn: $m.settings.agent.enabled)
                Picker("引擎类型", selection: Binding(
                    get: { m.settings.agent.command.isEmpty },
                    set: { useAPI in
                        m.settings.agent.command = useAPI ? "" : "/opt/homebrew/bin/codex"
                    })) {
                    Text("OpenAI Responses API").tag(true)
                    Text("本机程序").tag(false)
                }.pickerStyle(.segmented)
                if !m.settings.agent.command.isEmpty {
                    TextField("可执行文件", text: $m.settings.agent.command, prompt: Text("本机 Codex 或可信评审适配器的绝对路径"))
                    Text("清空路径会切换至 OpenAI Responses API。自定义程序不会收到这里的密钥。")
                        .font(.callout).foregroundStyle(.secondary)
                }
                TextField("模型", text: $m.settings.agent.model, prompt: Text(m.settings.agent.command.isEmpty ? "API 模型名称，必填" : "留空沿用程序默认设置"))
                SecureField("独立 API Key", text: $m.settings.agent.apiKey, prompt: Text("不借用项目会话或桌面授权"))
                if m.settings.agent.command.isEmpty {
                    LabeledContent("凭据", value: m.settings.agent.apiKey.trimmed.isEmpty ? "未填写" : (m.dirty ? "已填写，请核对草稿" : "已加密保存"))
                    Button("测试已保存的引擎", action: m.testAgent).disabled(!m.canCheckAgent)
                    Text("自检只发送一条固定的合成问题，使用本机保存的独立密钥，可能产生少量 API 费用。项目分析与提案评审会发送所选内容和规则。")
                        .font(.callout).foregroundStyle(.secondary)
                }
            }
            Section("工作边界") {
                Label("项目文件 · 读取和搜索授权目录。", systemImage: "doc.text.magnifyingglass")
                Label("MCP 工具 · 使用项目绑定的服务和规则。", systemImage: "switch.2")
                Label("独立分析 · 按项目单独授权。", systemImage: "cpu")
                Label("所有变更都要独立评审并由本人确认。", systemImage: "lock.shield")
                Text("可信程序的执行权独立于项目授权。请勿选择来自项目的脚本、不明来源的可执行文件或通用终端。").font(.callout).foregroundStyle(.secondary)
            }
        }.formStyle(.grouped)
    }
}

struct ProjectPage: View {
    @EnvironmentObject var m: Dashboard
    private var selected: String? { m.selectedProject }
    var body: some View {
        HStack(spacing: 0) {
            VStack(alignment: .leading, spacing: 0) {
                List(selection: $m.selectedProject) {
                    ForEach(m.settings.projects) { p in
                        VStack(alignment: .leading, spacing: 5) {
                            Text(verbatim: p.name).font(.headline)
                            Label(
                                p.enabled ? "已启用" : "关闭", systemImage: p.enabled ? "checkmark.circle.fill" : "circle"
                            ).foregroundStyle(p.enabled ? Color.teal : .secondary).font(.caption)
                        }.tag(p.id).padding(.vertical, 5)
                    }
                }
                Divider()
                Button("导入项目…", systemImage: "folder.badge.plus") {
                    m.importProject()
                }.padding()
            }.frame(width: 206)
            Divider()
            if let selected, let index = m.settings.projects.firstIndex(where: { $0.id == selected }) {
                ProjectEditor(p: $m.settings.projects[index]) {
                    m.selectedProject = nil
                    m.projectCatalogs.removeValue(forKey: selected)
                    m.settings.projects.removeAll { $0.id == selected }
                }.id(selected)
            } else {
                ContentUnavailableView(
                    "选择项目", systemImage: "folder.badge.plus", description: Text("只显示通过 Finder 手动导入的项目。"))
            }
        }.onAppear { if selected == nil { m.selectedProject = m.settings.projects.first?.id } }
    }
}
struct ProjectEditor: View {
    @EnvironmentObject var m: Dashboard
    @Binding var p: Project
    let remove: () -> Void
    var body: some View {
        Form {
            Section("项目授权") {
                Toggle("允许已配对平板访问", isOn: $p.enabled)
                TextField("项目名", text: $p.name)
                LabeledContent("标识") { Text(verbatim: p.id).monospaced().textSelection(.enabled) }
                LabeledContent("本机目录") { Text(verbatim: p.root).textSelection(.enabled) }
                Picker("默认工作模式", selection: $p.defaultMode) {
                    ForEach(BridgeMode.allCases, id: \.rawValue) { mode in
                        Text(mode.title).tag(mode.rawValue)
                    }
                }
                if let mode = BridgeMode(rawValue: p.defaultMode) {
                    Text(mode.detail).font(.callout).foregroundStyle(.secondary)
                }
            }
            Section("文件范围") {
                DirectoryScopePicker(root: p.root, dirs: $p.dirs)
                if p.toolsOnly(in: m.settings.services) {
                    Label("仅使用快捷查询，项目文件和 Git 均不开放。", systemImage: "lock.shield")
                        .font(.callout).foregroundStyle(.teal)
                }
            }
            ProjectServiceSection(project: $p)
            Section("独立分析与变更") {
                TextField("评审规则文件", text: $p.rulesFile, prompt: Text("相对路径，可留空"))
                Toggle("允许独立分析", isOn: $p.allowAgent)
                Toggle("允许提交变更提案", isOn: $p.allowWrite)
            }
            Button("移除项目授权", role: .destructive, action: remove)
        }.formStyle(.grouped)
    }
}
