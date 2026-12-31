import XCTest

@testable import YingtianBridge

final class ScopeSummaryTests: XCTestCase {
    func testPolicyCodesDisplayAsModeNamesWithoutChangingSavedValues() {
        XCTAssertEqual(BridgeMode.allCases.map(\.rawValue), ["auto", "A", "B", "C"])
        XCTAssertEqual(BridgeMode.allCases.map(\.title), ["自动选择", "项目文件", "MCP 工具", "独立分析"])
        for (code, title) in [("auto", "自动选择"), ("A", "项目文件"), ("B", "MCP 工具"), ("C", "独立分析"),
                              ("", "自动选择"), ("unknown", "请重新选择")] {
            let project = Project(name: "Demo", enabled: true, dirs: ["docs"], defaultMode: code)
            let row = ScopeSummary.Entry(project: project, services: [], engine: false)
            XCTAssertEqual(row.mode, title)
            XCTAssertEqual(project.defaultMode, code)
        }
    }

    func testAppliedPolicyIsDefaultAndDraftCannotMasqueradeAsApplied() {
        let saved = Settings(projects: [Project(name: "Old", enabled: true, dirs: ["public"])])
        var edited = saved
        edited.projects[0].name = "Draft"
        edited.projects[0].dirs = ["."]
        for temporary in [false, true] {
            let shown = ScopeSummary(draft: edited, applied: saved, temporary: temporary, previewDraft: false)
            XCTAssertEqual(shown.source, temporary ? .temporary : .applied)
            XCTAssertEqual(shown.projects.first?.name, "Old")
            XCTAssertEqual(shown.projects.first?.directories, "public")
            let preview = ScopeSummary(draft: edited, applied: saved, temporary: temporary, previewDraft: true)
            XCTAssertEqual(preview.source, .draft)
            XCTAssertEqual(preview.projects.first?.name, "Draft")
            XCTAssertEqual(preview.projects.first?.wholeProject, true)
            let untrusted = ScopeSummary(draft: edited, applied: nil, temporary: temporary, previewDraft: false)
            XCTAssertEqual(untrusted.source, .draft)
        }
    }

    func testOnlyBoundRulesAndEnabledProjectsCount() throws {
        let read = Rule(tool: "lookup")
        let propose = Rule(tool: "update", mode: "write")
        let services = [
            Service(id: "shared", rules: [read, propose]), Service(id: "unused", rules: [read]),
            Service(id: "writeOnly", rules: [propose]), Service(id: "empty"),
        ]
        var first = Project(name: "One", enabled: true, dirs: ["public", "docs/notes"], services: ["shared"])
        let second = Project(name: "Two", enabled: true, dirs: ["docs"], allowWrite: true, services: ["shared"])
        let hidden = Project(name: "Hidden", services: ["unused"])
        let policy = Settings(projects: [first, second, hidden], services: services)
        let summary = ScopeSummary(draft: policy, applied: policy, temporary: false, previewDraft: false)
        XCTAssertEqual(summary.projects.map(\.name), ["One", "Two"])
        XCTAssertEqual(summary.projects.first?.directories, "public、docs/notes")
        XCTAssertEqual(summary.projects.first?.tools.map(\.name), ["lookup"])
        XCTAssertEqual(summary.projects.last?.tools.map(\.proposal), [false, true])
        XCTAssertEqual(summary.toolCount, 2, "A shared read rule counts only once across projects")
        for (id, expected) in [("missing", "未绑定"), ("empty", "尚未开放工具"), ("writeOnly", "未开放提案")] {
            first.services = [id]
            let row = ScopeSummary.Entry(project: first, services: services, engine: true)
            XCTAssertTrue(row.tools.isEmpty)
            XCTAssertTrue(row.toolStatus.contains(expected))
        }
    }

    func testReviewAndAnalysisAreIndependentAndNeedAnEngine() throws {
        let project = Project(name: "Example", enabled: true, dirs: ["public"], allowWrite: true)
        var policy = Settings(projects: [project], agent: AgentConfig(command: "", model: "demo", enabled: true))
        func entry() throws -> ScopeSummary.Entry {
            try XCTUnwrap(ScopeSummary(draft: policy, applied: policy, temporary: false, previewDraft: false).projects.first)
        }
        XCTAssertTrue(try entry().proposals.contains("需配置"))
        policy.agent.apiKey = "test"
        XCTAssertTrue(try entry().proposals.contains("本人确认"))
        XCTAssertEqual(try entry().analysis, "未开放")
        policy.projects[0].allowAgent = true
        policy.projects[0].allowWrite = false
        XCTAssertEqual(try entry().proposals, "未开放")
        XCTAssertTrue(try entry().analysis.contains("已开放"))
        policy.agent.enabled = false
        XCTAssertTrue(try entry().analysis.contains("需启用"))
    }

    func testSummaryOmitsLocalAndSensitiveFieldsEvenInDraft() {
        let project = Project(
            name: "/private/never-display", root: "/private/never-display", enabled: true,
            dirs: ["/private/never-display"], services: ["docs"])
        let service = Service(
            id: "docs", url: "https://never-display.invalid", command: "/private/never-display",
            args: ["never-display"], rules: [Rule(tool: "lookup", fixed: ["scope": "never-display"])],
            token: "never-display")
        let draft = Settings(
            projects: [project], services: [service], agent: AgentConfig(apiKey: "never-display"),
            deviceName: "/private/never-display")
        let scope = ScopeSummary(draft: draft, applied: nil, temporary: false, previewDraft: true)
        XCTAssertFalse(String(reflecting: scope).contains("never-display"))
        XCTAssertEqual(scope.toolCount, 1)
    }
}
