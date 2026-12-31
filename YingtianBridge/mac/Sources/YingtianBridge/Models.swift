import CoreFoundation
import Foundation

struct Problem: LocalizedError {
    let message: String
    init(_ message: String) { self.message = message }
    var errorDescription: String? { message }
}
struct Network: Codable, Equatable {
    var address = "", privateKey = "", presharedKey = "", peerPublicKey = "", endpoint = "", clientIP = ""
    var mtu = 1280, keepalive = 25, port = 8443
    var endpointURL: String {
        let host = address.components(separatedBy: "/")[0]
        let authority = host.contains(":") ? "[\(host)]" : host
        return "https://\(authority):\(port)/mcp"
    }
}
struct Identity: Codable, Equatable {
    var ca = "", serverCert = "", serverKey = "", clientCert = "", clientKey = ""
    var installed: Bool { !ca.isEmpty && !serverCert.isEmpty && !serverKey.isEmpty }
    var serverOnly: Identity {
        var copy = self
        copy.clientKey = ""
        return copy
    }
}
struct Project: Codable, Equatable, Identifiable {
    var id = "p-" + UUID().uuidString.lowercased().prefix(10)
    var name = "", root = ""
    var enabled = false, dirs = [String](), allowWrite = false, allowAgent = false
    var services = [String](), rulesFile = "", defaultMode = "auto"
}
struct Rule: Codable, Equatable, Identifiable {
    var digest = "", tool = "", mode = "read", params = [String](), fixed = [String: String]()
    var id: String { tool }
}
struct Service: Codable, Equatable, Identifiable {
    var id = "", kind = "http", url = "", command = "", args = [String](), rules = [Rule]()
    var profile = "generic", token = "", timeoutSeconds = 30, caPem = ""
    // Absent in policies created before the project shortcuts were introduced.
    var sourceDigest: String?, scopeProject: String?, scopeName: String?
    var accessUntil: Date?
}
struct AgentConfig: Codable, Equatable {
    var command = "/opt/homebrew/bin/codex", model = "", apiKey = "", enabled = false
}
extension AgentConfig {
    var responsesReady: Bool {
        enabled && command.isEmpty && !model.trimmed.isEmpty && !apiKey.trimmed.isEmpty
    }
}
struct Settings: Codable, Equatable {
    // A session-only scope never rotates credentials, retires OAuth grants or replaces a paired device.
    func isScopeChange(from baseline: Self) -> Bool {
        var candidate = self
        candidate.projects = baseline.projects
        candidate.services = baseline.services
        return candidate == baseline &&
            services.filter { $0.profile == "scm" } == baseline.services.filter { $0.profile == "scm" }
    }
    var network = Network(), identity = Identity(), projects = [Project](), services = [Service]()
    var agent = AgentConfig(), deviceName = "小米平板", stateKey = "", padApprovalKey = ""
    var persistent: Settings {
        var clean = self
        clean.identity = identity.serverOnly
        for i in clean.services.indices {
            clean.services[i].token = ""
            clean.services[i].accessUntil = nil
        }
        return clean
    }
    mutating func removeService(_ id: String) {
        services.removeAll { $0.id == id }
        for i in projects.indices { projects[i].services.removeAll { $0 == id } }
    }
}
struct Discovered: Decodable, Identifiable {
    let id, kind, source, enabled: String
    var unique: String { source + "/" + id }
    var blocked: Bool {
        let normalized = id.lowercased().replacingOccurrences(of: "_", with: "-")
        return enabled == "false" || normalized.contains("agent-memory")
            || ["node-repl", "computer-use", "agy-powertools-external"].contains(normalized)
    }
    var suggested: Service {
        var service = Service()
        service.id = id
        service.kind = kind == "stdio" ? "stdio" : "http"
        let normalized = id.lowercased().replacingOccurrences(of: "_", with: "-")
        if normalized.contains("wechat") {
            service.profile = "wechat"
            service.kind = "stdio"
        } else if normalized == "scm" || normalized.hasPrefix("scm-") {
            service.profile = "scm"
            service.kind = "http"
        }
        return service
    }
}
struct ToolInfo: Identifiable {
    let name, detail, digest: String
    let params: [String]
    var id: String { name }
    init?(_ data: [String: Any]) {
        guard let name = data["name"] as? String, !name.isEmpty else { return nil }
        self.name = name
        digest = data.string("digest")
        detail = data["description"] as? String ?? ""
        let schema = data["inputSchema"] as? [String: Any]
        params = ((schema?["properties"] as? [String: Any]) ?? [:]).keys.sorted()
    }
}

typealias Fields = [String: Any]
extension Dictionary where Key == String, Value == Any {
    func string(_ key: String) -> String { self[key] as? String ?? "" }
    // A plain "as? Bool" also accepts the numbers 0 and 1 from JSONSerialization.
    func jsonFlag(_ key: String) -> Bool {
        guard let number = self[key] as? NSNumber, CFGetTypeID(number) == CFBooleanGetTypeID() else { return false }
        return number.boolValue
    }
}
struct Runtime {
    let running: Bool, handshakeFresh: Bool, active: Int, publicKey: String
    let stats: [String: String]
    init(_ value: Fields = [:]) {
        running = value.jsonFlag("running")
        publicKey = value.string("publicKey")
        active = value["active"] as? Int ?? 0
        let raw = value["stats"] as? Fields ?? [:]
        handshakeFresh = running && raw.jsonFlag("handshakeFresh")
        stats = raw.filter { ["lastHandshake", "txBytes", "rxBytes"].contains($0.key) }
            .compactMapValues { ($0 as? NSNumber)?.stringValue }
    }
}

struct Work: Identifiable {
    let id, kind, project, title, status, created, content, diff, review, receipt, error: String
    let version: Int
    let path, service, tool, nonce, base: String
    let deadline: Int64
    let messages: [[String: String]]
    init?(_ row: Fields) {
        guard let id = row["id"] as? String, let version = row["version"] as? Int else { return nil }
        self.id = id
        self.version = version
        path = row.string("path")
        service = row.string("service")
        tool = row.string("tool")
        base = row.string("base")
        nonce = row.string("nonce")
        deadline = (row["deadline"] as? NSNumber)?.int64Value ?? 0
        kind = row.string("kind")
        project = row.string("project")
        title = row.string("title")
        status = row.string("status")
        created = row.string("created")
        content = row.string("content")
        diff = row.string("diff")
        review = row.string("review")
        receipt = row.string("receipt")
        error = row.string("error")
        messages = row["messages"] as? [[String: String]] ?? []
    }
    var canApprove: Bool {
        status == "approved" && !nonce.isEmpty && deadline > Int64(Date().timeIntervalSince1970)
            && ["file", "tool"].contains(kind)
    }
    var canEdit: Bool { ["pending", "approved", "revise"].contains(status) && ["file", "tool"].contains(kind) }
    var canCancel: Bool { status == "reviewing" || (status == "running" && kind == "analysis") }
    var label: String {
        [
            "pending": "待评审", "reviewing": "评审中", "revise": "待修订", "approved": "待本人确认", "rejected": "已拒绝",
            "running": "执行中", "completed": "已完成", "cancelled": "已取消", "conflict": "需重提", "uncertain": "待核实",
            "failed": "失败",
        ][status] ?? status
    }
    var category: String { ["file": "文件变更", "tool": "工具变更", "analysis": BridgeMode.analysis.title][kind] ?? kind }
    func matchesApproval(_ latest: Work) -> Bool {
        canApprove && latest.canApprove && id == latest.id && version == latest.version && nonce == latest.nonce
            && deadline == latest.deadline && base == latest.base && path == latest.path && project == latest.project
            && service == latest.service && tool == latest.tool && kind == latest.kind && diff == latest.diff
            && content == latest.content && review == latest.review
    }
    func args(_ text: String = "") -> Fields { ["id": id, "version": version, "text": text] }
}
extension String {
    var lines: [String] { components(separatedBy: .newlines).filter { !$0.isEmpty } }
    var trimmed: String { trimmingCharacters(in: .whitespacesAndNewlines) }
    var words: [String] {
        components(separatedBy: CharacterSet(charactersIn: ",， ").union(.newlines)).map(\.trimmed).filter {
            !$0.isEmpty
        }
    }
}
