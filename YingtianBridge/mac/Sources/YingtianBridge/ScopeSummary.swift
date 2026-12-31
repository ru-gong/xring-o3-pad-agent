import Foundation

// A read-only projection of the policy. Do not retain local roots, arguments,
// credentials or the Settings object in the overview.
struct ScopeSummary {
    enum Source: String {
        case draft = "草稿预览 · 未应用"
        case applied = "已应用策略"
        case temporary = "临时策略 · 已应用"
    }

    struct Tool: Hashable {
        let service, name: String
        let proposal: Bool
    }

    struct Entry: Identifiable {
        let id, name, mode, directories: String
        let wholeProject: Bool
        let tools: [Tool]
        let toolStatus, analysis, proposals: String

        init(project: Project, services: [Service], engine: Bool) {
            id = project.id
            name = ScopeSummary.label(project.name, fallback: "请检查项目名")
            mode = BridgeMode(rawValue: project.defaultMode.isEmpty ? "auto" : project.defaultMode)?.title ?? "请重新选择"
            wholeProject = project.dirs.contains(".")
            if wholeProject {
                directories = "整个项目（含所有子目录，仍过滤受限文件）"
            } else if project.toolsOnly(in: services) {
                directories = "不开放项目文件或 Git，仅限只读工具"
            } else if project.dirs.isEmpty || !project.dirs.allSatisfy(Self.relativeDirectory) {
                directories = "请检查相对子目录"
            } else {
                directories = project.dirs.joined(separator: "、")
            }

            // Mirror capability_list. A service alone grants nothing and a
            // project's proposal toggle gates all its write rules.
            let bound = services.filter { project.services.contains($0.id) }
            tools = bound.flatMap { service in
                service.rules.compactMap { rule -> Tool? in
                    guard rule.mode == "read" || (rule.mode == "write" && project.allowWrite) else { return nil }
                    return Tool(
                        service: ScopeSummary.label(service.displayTitle, fallback: "请检查服务名"),
                        name: ScopeSummary.label(rule.tool, fallback: "请检查工具名"), proposal: rule.mode == "write")
                }
            }
            if bound.isEmpty {
                toolStatus = services.isEmpty ? "未绑定服务，可按需添加 MCP 工具" : "未绑定服务，请在项目授权中勾选"
            } else if tools.isEmpty {
                toolStatus = !project.allowWrite && bound.contains(where: { $0.rules.contains { $0.mode == "write" } })
                    ? "仅绑定了提案工具，项目未开放提案" : "已绑定服务，尚未开放工具"
            } else {
                let writes = tools.filter(\.proposal).count
                toolStatus = "只读 \(tools.count - writes) 项 · 提案 \(writes) 项"
            }
            analysis = !project.allowAgent ? "未开放" : engine ? "已开放" : "需启用并配置独立引擎"
            proposals = !project.allowWrite ? "未开放" : engine ? "可提交，须经独立评审和本人确认" : "可提交，需配置独立引擎才能评审"
        }

        private static func relativeDirectory(_ path: String) -> Bool {
            !path.contains(":") && !path.contains("\\") && !path.contains(where: \.isNewline)
                && path.split(separator: "/", omittingEmptySubsequences: false).allSatisfy {
                    !$0.isEmpty && !$0.hasPrefix(".") && !$0.hasPrefix("~")
                }
        }
    }

    let source: Source
    let projects: [Entry]
    let toolCount: Int
    let paired: Bool
    let device: String

    init(draft: Settings, applied: Settings?, temporary: Bool, previewDraft: Bool) {
        let policy: Settings
        if let applied, !previewDraft {
            policy = applied
            source = temporary ? .temporary : .applied
        } else {
            policy = draft
            source = .draft
        }
        device = Self.label(policy.deviceName, fallback: "平板")
        paired = policy.identity.installed && !policy.network.privateKey.isEmpty
        let agent = policy.agent
        let engine = agent.enabled && (agent.command.isEmpty
            ? !agent.model.trimmed.isEmpty && !agent.apiKey.trimmed.isEmpty
            : agent.command.hasPrefix("/") && (!agent.command.hasSuffix("/codex") || !agent.apiKey.trimmed.isEmpty))
        projects = policy.projects.filter(\.enabled).map {
            Entry(project: $0, services: policy.services, engine: engine)
        }
        toolCount = Set(projects.flatMap(\.tools)).count
    }

    private static func label(_ value: String, fallback: String) -> String {
        guard !value.trimmed.isEmpty, !value.contains("/"), !value.contains("\\"),
            !value.contains(where: \.isNewline)
        else { return fallback }
        return value
    }
}
