// Raw values belong to the existing policy and MCP protocol, never to a UI label.
enum BridgeMode: String, CaseIterable {
    case automatic = "auto"
    case files = "A"
    case tools = "B"
    case analysis = "C"

    var title: String {
        switch self {
        case .automatic: "自动选择"
        case .files: "项目文件"
        case .tools: "MCP 工具"
        case .analysis: "独立分析"
        }
    }

    var detail: String {
        switch self {
        case .automatic: "Hermes 根据问题选用已授权的能力。"
        case .files: "查看或搜索已授权的文件，核对 Git 差异。"
        case .tools: "调用此项目已授权的 MCP 工具。"
        case .analysis: "请 Mac 上的独立 Agent 分析问题和选定的资料。"
        }
    }
}
