import Foundation
import XCTest
@testable import YingtianBridge

final class SessionScopeTests: XCTestCase {
    func testScopeChangesCannotReplaceCredentialsOrClient() {
        let baseline = Settings()
        var draft = baseline
        draft.projects = [Project()]
        draft.services = [Service()]
        XCTAssertTrue(draft.isScopeChange(from: baseline))
        for field in [\Settings.agent.apiKey, \.identity.clientCert, \.network.address, \.network.privateKey,
                      \.stateKey, \.padApprovalKey, \.deviceName] {
            var bad = draft
            bad[keyPath: field] = "changed"
            XCTAssertFalse(bad.isScopeChange(from: baseline))
        }
        draft.services[0].profile = "scm"
        XCTAssertFalse(draft.isScopeChange(from: baseline))
        XCTAssertFalse(baseline.isScopeChange(from: draft))
    }

    func testAPIReadiness() {
        var agent = AgentConfig(command: "", model: "example", apiKey: "test", enabled: true)
        XCTAssertTrue(agent.responsesReady)
        agent.command = "/local/program"
        XCTAssertFalse(agent.responsesReady)
        agent.command = ""
        agent.model = "  "
        XCTAssertFalse(agent.responsesReady)
    }

    func testRoleImportLimitsAndRules() throws {
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: tmp) }
        let file = tmp.appendingPathComponent("role.json")
        func open(_ role: String) throws -> Service {
            let bytes = try JSONEncoder().encode(["schema":"yingtian.role-snapshot/v1", "role":role])
            try bytes.write(to: file)
            try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: file.path)
            return try SnapshotImport.service(file: file, helper: tmp.appendingPathComponent("role-search"))
        }
        let service = try open("lab_quality")
        XCTAssertEqual(service.args.last, "lab_quality")
        XCTAssertEqual(service.rules, [Rule(tool: "snapshot_search", params: ["query", "limit"])])
        for bad in ["", "../escape", "one\ntwo", "-flag", "role\n", String(repeating: "a", count: 97)] {
            XCTAssertThrowsError(try open(bad))
        }
        try FileManager.default.linkItem(at: file, to: tmp.appendingPathComponent("linked.json"))
        XCTAssertThrowsError(try open("lab_quality"))
    }
}
