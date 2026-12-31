import Foundation

enum QuickKind: String, Identifiable, CaseIterable {
    case memory = "岗位记忆"
    case wechat = "微信"
    case scm = "SCM"
    var id: String { rawValue }
    var symbol: String {
        switch self {
        case .memory: return "brain"
        case .wechat: return "bubble.left.and.bubble.right"
        case .scm: return "shippingbox"
        }
    }
    static func isRoleMemoryID(_ raw: String) -> Bool {
        guard raw.range(of: #"^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}\z"#, options: .regularExpression) != nil
        else { return false }
        let normalized = raw.lowercased().replacingOccurrences(of: "_", with: "-")
        if let custom = ProcessInfo.processInfo.environment["YTB_ROLE_MEMORY_MCP"]?
            .trimmingCharacters(in: .whitespacesAndNewlines), !custom.isEmpty
        {
            let customNorm = custom.lowercased().replacingOccurrences(of: "_", with: "-")
            return customNorm.contains("agent-memory") && raw == custom
        }
        return normalized == "agent-memory" || normalized.hasSuffix("-agent-memory")
    }
    init?(source: String) {
        if Self.isRoleMemoryID(source) {
            self = .memory
            return
        }
        switch source {
        case "local-wechat-readonly": self = .wechat
        case "scm-local": self = .scm
        default: return nil
        }
    }
}

extension Discovered {
    var quickKind: QuickKind? { source == "codex" && enabled == "true" ? QuickKind(source: id) : nil }
    var reason: String {
        if enabled == "false" { return "来源已停用，请在原应用核对" }
        if QuickKind.isRoleMemoryID(id) { return "请在项目页绑定「岗位记忆」" }
        return "受保护，不开放执行或控制权限"
    }
}

extension Service {
    var quickKind: QuickKind? {
        if id.hasPrefix("memory-quick-") { return .memory }
        if id.hasPrefix("wechat-quick-") { return .wechat }
        if id == "scm-quick-local" { return .scm }
        return nil
    }
    var displayTitle: String {
        guard let quickKind else { return id }
        return [quickKind.rawValue, scopeName ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
    }
    func available(to project: String) -> Bool {
        guard let quickKind, quickKind != .scm else { return true }
        return scopeProject == project
    }
}

// The private Go protocol omits empty fields. Do not accept tokens, arbitrary
// args or CA overrides from a registration or relax decoding of saved policy.
struct QuickOption: Decodable, Identifiable, Hashable {
    let id, name: String
    let pin: String?
    func label(_ kind: QuickKind) -> String {
        if name.isEmpty || name.contains(id) || name.hasPrefix("手动指定") {
            return kind == .memory ? "已选岗位" : "已选会话"
        }
        return String(
            name.replacingOccurrences(of: "/", with: "／").replacingOccurrences(of: "\\", with: "＼")
                .prefix(64)
        ).trimmed
    }
}
struct QuickRule: Decodable {
    let digest, tool, mode: String
    let params: [String]
    let fixed: [String: String]?
    func checked() throws -> Rule {
        guard mode == "read", digest.range(of: #"^[a-f0-9]{64}\z"#, options: .regularExpression) != nil
        else {
            throw Problem("工具定义未锁定或不属于只读范围。")
        }
        return Rule(digest: digest, tool: tool, mode: mode, params: params, fixed: fixed ?? [:])
    }
}
struct QuickPreset: Decodable {
    let id, kind, profile: String
    let timeoutSeconds: Int
    let sourceDigest, url, command: String?
    let rules: [QuickRule]

    func service(for type: QuickKind, project: String, choice: QuickOption?) throws -> Service {
        var s = Service(
            id: id, kind: kind, url: url ?? "", command: command ?? "",
            rules: try rules.map { try $0.checked() }, profile: profile,
            timeoutSeconds: timeoutSeconds, sourceDigest: sourceDigest)
        let invalid = Problem("快捷配置与当前选择不一致，请重新核对来源。")
        guard type == s.quickKind else { throw invalid }
        if type == .scm {
            guard s.kind == "http", profile == "scm", s.command.isEmpty, rules.isEmpty,
                let parts = URLComponents(string: s.url), parts.scheme == "https",
                parts.host?.isEmpty == false, parts.user == nil, parts.password == nil,
                parts.path == "/mcp",
                parts.query == nil, parts.fragment == nil
            else { throw invalid }
            return s
        }
        guard let choice, !choice.id.isEmpty, !project.isEmpty, !rules.isEmpty, s.url.isEmpty,
            sourceDigest?.count == 64
        else { throw invalid }
        if type == .memory {
            guard kind == "memory", profile == "memory", s.command.isEmpty, choice.pin == sourceDigest,
                rules.count == 1, rules[0].tool == "memory_search",
                rules[0].fixed == ["role": choice.id]
            else { throw invalid }
        } else {
            guard choice.pin == sourceDigest, kind == "stdio", profile == "wechat",
                s.command.hasPrefix("/"),
                rules.allSatisfy({
                    $0.fixed == ["talker": choice.id]
                        && ["wechat_search_messages", "wechat_search_with_context"].contains($0.tool)
                })
            else { throw invalid }
        }
        s.scopeName = choice.label(type)
        s.scopeProject = project
        return s
    }
}

extension Settings {
    // Rebinding the same role/chat replaces only that project's pinned scope.
    // A shared SCM credential can rotate, but its rules cannot change silently.
    mutating func stageQuick(
        _ service: Service, project target: Project, replacing oldID: String? = nil
    ) throws {
        guard let kind = service.quickKind, !service.rules.isEmpty, service.available(to: target.id),
            service.rules.allSatisfy({ $0.mode == "read" && !$0.digest.isEmpty }),
            let index = projects.firstIndex(of: target)
        else { throw Problem("项目或服务已变化，请重新选择。") }
        if kind != .scm {
            let label = service.scopeName ?? ""
            guard !label.isEmpty, label.count <= 64, !label.contains("/"), !label.contains("\\"),
                label.rangeOfCharacter(from: .controlCharacters) == nil,
                !service.rules[0].fixed.values.contains(where: {
                    $0 == label || (kind == .wechat && label.contains($0))
                })
            else { throw Problem("请设置简短的平板显示名，不能填写路径或内部 ID。") }
            guard
                !services.contains(where: {
                    $0.id != service.id && $0.id != oldID && $0.scopeProject == target.id
                        && $0.quickKind == kind && $0.scopeName == service.scopeName
                })
            else { throw Problem("这个显示名已用于其他范围，请换一个方便区分的名称。") }
        }
        if let oldID {
            guard let old = services.first(where: { $0.id == oldID }),
                old.scopeProject == target.id, old.quickKind == kind, kind != .scm,
                !projects.contains(where: { $0.id != target.id && $0.services.contains(oldID) })
            else { throw Problem("原范围已变化，请重新选择。") }
        }
        if let i = services.firstIndex(where: { $0.id == service.id }) {
            let old = services[i]
            if kind == .scm {
                guard old.url == service.url, old.caPem == service.caPem,
                    old.rules.sorted(by: { $0.tool < $1.tool })
                        == service.rules.sorted(by: { $0.tool < $1.tool })
                else { throw Problem("SCM 地址或工具范围已变化。请在 MCP 工具中核对原授权，再移除并重新绑定。") }
            } else {
                guard old.scopeProject == target.id, old.rules.first?.fixed == service.rules.first?.fixed,
                    !projects.contains(where: { $0.id != target.id && $0.services.contains(service.id) })
                else { throw Problem("已有绑定属于另一范围，请先核对。") }
            }
            services[i] = service
        } else {
            services.append(service)
        }
        if let oldID, oldID != service.id { removeService(oldID) }
        if !projects[index].services.contains(service.id) {
            projects[index].services.append(service.id)
        }
    }
}

extension Project {
    func toolsOnly(in available: [Service]) -> Bool {
        dirs.isEmpty && !services.isEmpty && !allowAgent && !allowWrite && rulesFile.isEmpty
            && ["auto", "B", ""].contains(defaultMode)
            && services.allSatisfy { id in
                available.contains { s in
                    s.id == id && s.quickKind != nil && s.available(to: self.id) && !s.rules.isEmpty
                        && s.rules.allSatisfy { $0.mode == "read" && !$0.digest.isEmpty }
                }
            }
    }
}
