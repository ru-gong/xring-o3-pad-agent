import SwiftUI
import XCTest

@testable import YingtianBridge

final class ProjectServiceTests: XCTestCase {
    private func query(_ id: String, mode: String = "read", fixed: [String: String] = [:]) -> Service {
        Service(id: id, url: "https://fixture.invalid/mcp", rules: [
            Rule(digest: String(repeating: "a", count: 64), tool: "lookup", mode: mode, params: ["query"], fixed: fixed)
        ])
    }

    func testAutomaticOnlyMatchesIdenticalAppliedReadRulesWithoutFixedScope() throws {
        var manual = query("manual")
        manual.rules[0].digest = ""
        var mixed = query("mixed")
        mixed.rules += query("editing", mode: "write").rules
        let scoped = query("scoped", fixed: ["project": "other"])
        let known = query("inventory")
        let current = [known, mixed, scoped, manual, Service(id: "empty"), query("unrelated")]
        let catalog = ProjectCatalog(names: ["mixed", "scoped", "empty", "manual", "unregistered", "inventory"], issues: [])
        XCTAssertEqual(catalog.automatic(in: current, applied: current), ["inventory"])
        XCTAssertEqual(catalog.automatic(in: current, applied: []), [])
        var edited = current
        edited[0].url = "https://other.invalid/mcp"
        XCTAssertEqual(catalog.automatic(in: edited, applied: current), [])
        XCTAssertEqual(ProjectCatalog(names: ["Inventory"], issues: []).automatic(in: current, applied: current), [])
        XCTAssertEqual(ProjectCatalog(names: ["inventory"], issues: ["skip"]).automatic(in: current, applied: current), [])
    }

    func testBatchIsAdditiveAndDoesNotOpenOtherPermissions() throws {
        let available = [query("read"), query("notes", mode: "write"), Service(id: "empty")]
        var project = Project(name: "synthetic", services: ["manual"])
        XCTAssertEqual(project.bind(["read", "read", "notes", "empty", "absent"], from: available), 2)
        XCTAssertEqual(project.bind(["read"], from: available), 0)
        XCTAssertEqual(project.services, ["manual", "read", "notes"])
        XCTAssertFalse(project.enabled || project.allowAgent || project.allowWrite)
        XCTAssertEqual(project.dirs, [])
        project.enabled = true
        project.dirs = ["public"]
        let draft = Settings(projects: [project], services: available)
        let summary = ScopeSummary(draft: draft, applied: nil, temporary: false, previewDraft: true)
        XCTAssertEqual(summary.toolCount, 1)
        XCTAssertEqual(summary.projects.first?.tools.first?.service, "read")
        let saved = try JSONDecoder().decode(Settings.self, from: JSONEncoder().encode(draft.persistent))
        XCTAssertEqual(saved.projects, draft.projects)
    }

    @MainActor func testNewRegistrationHasNoCommandOrCredentialsAndReturnsToSameProject() throws {
        let model = Dashboard()
        let project = Project(name: "fixture")
        model.settings.projects = [project, Project(name: "other")]
        model.configureService("inventory", for: project)
        XCTAssertEqual(model.page, .services)
        XCTAssertEqual(model.settings.services, [Service(id: "inventory")])
        let destination = try XCTUnwrap(model.serviceSetup)
        model.returnToProject(destination, bind: true)
        XCTAssertEqual(model.settings.projects[0].services, [])
        model.settings.services = [query("inventory")]
        model.configureService("inventory", for: project)
        XCTAssertEqual(model.settings.services.count, 1)
        model.returnToProject(destination, bind: true)
        XCTAssertEqual(model.selectedProject, project.id)
        XCTAssertEqual(model.page, .projects)
        XCTAssertEqual(model.settings.projects[0].services, ["inventory"])
        XCTAssertEqual(model.settings.projects[1].services, [])
        XCTAssertNil(model.serviceSetup)
        XCTAssertFalse(model.booted)
    }

    @MainActor func testCancelDoesNotLeaveBrokenConfigurationOrCreateProtectedEntries() throws {
        let model = Dashboard()
        let project = Project(name: "fixture")
        model.settings.projects = [project]
        for name in ["node-repl", "computer-use", "agent_memory", "AGY_POWERTOOLS_EXTERNAL"] {
            model.configureService(name, for: project)
            XCTAssertNil(model.serviceSetup)
        }
        model.configureService("local-wechat-readonly", for: project)
        XCTAssertEqual(model.settings.services.first?.kind, "stdio")
        model.returnToProject(try XCTUnwrap(model.serviceSetup), bind: false)
        XCTAssertTrue(model.settings.services.isEmpty)
        XCTAssertEqual(model.settings.projects, [project])
    }

    @MainActor func testReloadNeverRebindsOrActivatesService() async throws {
        let model = Dashboard()
        let project = Project(name: "fixture", root: "/fixture")
        model.settings.projects = [project]
        model.settings.services = [query("inventory")]
        let script = """
            import json, sys
            for line in sys.stdin:
                q = json.loads(line)
                assert q['args'] == {'root': '/fixture'} and q['op'] == 'project_services'
                print(json.dumps({'id': q['id'], 'result': {'names': ['inventory'], 'issues': []}}), flush=True)
            """
        try model.channel.launchFixture(script, in: FileManager.default.temporaryDirectory)
        defer { model.channel.halt("done") }
        model.readCatalog(for: project)
        for _ in 0..<200 where model.busy { try await Task.sleep(nanoseconds: 10_000_000) }
        XCTAssertEqual(model.projectCatalogs[project.id]?.names, ["inventory"])
        XCTAssertEqual(model.settings.projects, [project])
        XCTAssertNil(model.error)
    }
}
