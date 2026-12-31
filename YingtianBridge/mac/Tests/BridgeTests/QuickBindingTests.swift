import Foundation
import XCTest

@testable import YingtianBridge

final class QuickBindingTests: XCTestCase {
    let pin = String(repeating: "a", count: 64)
    func memory(_ project: String, _ role: String, _ name: String) throws -> Service {
        let option = QuickOption(id: role, name: name, pin: pin)
        let data = Data(
            """
            {"id":"memory-quick-\(role)","kind":"memory","profile":"memory","sourceDigest":"\(pin)",
             "timeoutSeconds":15,"rules":[{"mode":"read","tool":"memory_search","params":["query","limit"],
              "fixed":{"role":"\(role)"},"digest":"\(pin)"}]}
            """.utf8)
        let preset = try JSONDecoder().decode(QuickPreset.self, from: data)
        XCTAssertThrowsError(
            try preset.service(
                for: .memory, project: project, choice: QuickOption(id: "other", name: "", pin: pin)))
        return try preset.service(for: .memory, project: project, choice: option)
    }
    func testOnlyExplicitProjectAndScope() throws {
        let a = Project(name: "A")
        let b = Project(name: "B")
        var s = Settings(projects: [a, b])
        let first = try memory(a.id, "first", "首岗")
        try s.stageQuick(first, project: a)
        XCTAssertFalse(s.projects[0].enabled || s.projects[0].allowAgent || s.projects[0].allowWrite)
        XCTAssertEqual(s.projects[0].services, [first.id])
        XCTAssertEqual(s.projects[1], b)
        XCTAssertTrue(s.projects[0].toolsOnly(in: s.services))
        XCTAssertFalse(b.toolsOnly(in: s.services))
        var invalid = s.projects[0]
        invalid.allowWrite = true
        XCTAssertFalse(invalid.toolsOnly(in: s.services))
        XCTAssertThrowsError(try s.stageQuick(first, project: b))
        let available = s.services
        XCTAssertEqual(s.projects[1].bind([first.id], from: available), 0)
        let second = try memory(a.id, "second", "次岗")
        XCTAssertThrowsError(try s.stageQuick(second, project: a))
        let target = s.projects[0]
        XCTAssertThrowsError(try s.stageQuick(memory(a.id, "third", "首岗"), project: target))
        try s.stageQuick(second, project: target, replacing: first.id)
        XCTAssertEqual(s.projects[0].services, [second.id])
        XCTAssertEqual(s.services, [second])
        XCTAssertEqual(
            try JSONDecoder().decode(Settings.self, from: JSONEncoder().encode(s.persistent)), s)
    }
    func testLegacyPolicyAndDiscovery() throws {
        let old = Data(
            #"{"id":"lab","kind":"stdio","profile":"generic","url":"","command":"/example","token":"","rules":[],"args":[],"caPem":"","timeoutSeconds":30}"#
                .utf8)
        let manual = try JSONDecoder().decode(Service.self, from: old)
        XCTAssertNil(manual.quickKind)
        XCTAssertNil(manual.sourceDigest)
        let disabled = Discovered(
            id: "enterprise-agent-memory", kind: "stdio", source: "codex", enabled: "false")
        XCTAssertNil(disabled.quickKind)
        let enabled = Discovered(id: disabled.id, kind: "stdio", source: "codex", enabled: "true")
        XCTAssertEqual(enabled.quickKind, .memory)
        XCTAssertTrue(enabled.blocked)  // Never offer the original executable for manual binding.
        let other = Discovered(id: disabled.id, kind: "stdio", source: "project", enabled: "true")
        XCTAssertNil(other.quickKind)
        XCTAssertTrue(other.blocked)
    }
    func testChatPinAndScopeAreRequired() throws {
        let c = QuickOption(id: "wxid_fake", name: "演示", pin: pin)
        let rule = QuickRule(
            digest: pin, tool: "wechat_search_messages", mode: "read", params: ["keyword"],
            fixed: ["talker": c.id])
        let preset = QuickPreset(
            id: "wechat-quick-0123456789abcdef", kind: "stdio", profile: "wechat", timeoutSeconds: 45,
            sourceDigest: pin, url: nil, command: "/demo", rules: [rule])
        XCTAssertEqual(
            try preset.service(for: .wechat, project: "fixture", choice: c).scopeName, c.name)
        for bad in [
            QuickOption(id: c.id, name: c.name, pin: nil),
            QuickOption(id: "other", name: c.name, pin: pin),
        ] {
            XCTAssertThrowsError(try preset.service(for: .wechat, project: "fixture", choice: bad))
        }
        XCTAssertThrowsError(
            try QuickRule(digest: pin, tool: "any", mode: "write", params: [], fixed: nil).checked())
        XCTAssertThrowsError(
            try QuickRule(digest: "", tool: "any", mode: "read", params: [], fixed: nil).checked())
    }
    func testSharedSCMRefreshCannotExpandRulesOrPersistCredentials() throws {
        let a = Project(name: "a")
        let b = Project(name: "b")
        let preset = QuickPreset(
            id: "scm-quick-local", kind: "http", profile: "scm", timeoutSeconds: 30,
            sourceDigest: nil, url: "https://fixture.invalid/mcp", command: nil, rules: [])
        var service = try preset.service(for: .scm, project: a.id, choice: nil)
        service.rules = [Rule(digest: pin, tool: "scm_search_materials", params: ["q"])]
        service.token = "fixture-only"
        var draft = Settings(projects: [a, b])
        try draft.stageQuick(service, project: a)
        let manifest = ProjectCatalog(names: [service.id], issues: [])
        XCTAssertTrue(manifest.automatic(in: draft.services, applied: draft.services).isEmpty)
        service.token = "fixture-rotated"
        try draft.stageQuick(service, project: b)
        XCTAssertEqual(draft.services.count, 1)
        XCTAssertEqual(draft.persistent.services.first?.token, "")
        let original = draft
        service.rules[0].digest = String(repeating: "c", count: 64)
        let current = draft.projects[1]
        XCTAssertThrowsError(try draft.stageQuick(service, project: current))
        XCTAssertEqual(draft, original)
    }
}
