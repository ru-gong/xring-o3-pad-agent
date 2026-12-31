import CryptoKit
import Foundation
import XCTest

@testable import YingtianBridge

final class ProtocolTests: XCTestCase {
    func testModelCanRoundTripWithoutTransientSecrets() throws {
        var policy = Settings()
        var srv = Service()
        srv.id = "docs"
        srv.token = "never-persist-bearer"
        srv.url = "https://test.invalid/mcp"
        policy.services = [srv]
        policy.identity.clientKey = "never-persist-pad-key"
        policy.identity.serverKey = "mac-identity"
        policy.network.privateKey = "wireguard-private"
        policy.stateKey = "job-storage"
        let bytes = try JSONEncoder().encode(policy.persistent)
        XCTAssertFalse(String(decoding: bytes, as: UTF8.self).contains("never-persist"))
        let wrapper = SymmetricKey(size: .bits256)
        let crypt = try Persistence.seal(policy, key: wrapper)
        XCTAssertNil(crypt.range(of: Data("wireguard-private".utf8)))
        XCTAssertEqual(try Persistence.unseal(crypt, key: wrapper), policy.persistent)
        XCTAssertThrowsError(try Persistence.unseal(crypt, key: SymmetricKey(size: .bits256)))
        var modified = crypt
        modified[modified.count - 1] ^= 1
        XCTAssertThrowsError(try Persistence.unseal(modified, key: wrapper))
    }
    func testExportExclusiveAndPrivate() throws {
        let fm = FileManager.default
        let out = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? fm.removeItem(at: out) }
        let id = Identity(
            ca: "sampleCA", serverCert: "serverCert", serverKey: "privateServer", clientCert: "phoneCert",
            clientKey: "phonePrivate")
        let n = Network(address: "10.41.2.1/24", privateKey: "macOnly")
        try Persistence.exportPad(id, network: n, at: out)
        let names = try fm.contentsOfDirectory(atPath: out.path)
        XCTAssertEqual(Set(names), Set(["ca.pem", "client.pem", "client.key", "pad.json"]))
        for name in names {
            let file = out.appendingPathComponent(name)
            let mode = try fm.attributesOfItem(atPath: file.path)[.posixPermissions] as? NSNumber
            XCTAssertEqual(mode?.intValue, 0o600)
            let text = try String(contentsOf: file, encoding: .utf8)
            XCTAssertFalse(text.contains("privateServer"))
            XCTAssertFalse(text.contains("macOnly"))
        }
        let bundle = try JSONDecoder().decode(
            [String: String].self, from: Data(contentsOf: out.appendingPathComponent("pad.json")))
        XCTAssertEqual(
            bundle,
            [
                "ca": "sampleCA", "clientCert": "phoneCert", "clientKey": "phonePrivate",
                "url": "https://10.41.2.1:8443/mcp",
            ])
        XCTAssertThrowsError(try Persistence.exportPad(id, network: n, at: out))
        XCTAssertEqual(Network(address: "fd00::1").endpointURL, "https://[fd00::1]:8443/mcp")
    }
    func testApprovalPinnedToDisplayedState() throws {
        let row: Fields = [
            "id": "t", "version": 2, "status": "approved", "kind": "file", "nonce": "v1", "project": "p",
            "diff": "+x", "deadline": Date().timeIntervalSince1970 + 600,
        ]
        let shown = try XCTUnwrap(Work(row))
        XCTAssertTrue(shown.canApprove)
        XCTAssertTrue(shown.matchesApproval(try XCTUnwrap(Work(row))))
        for (k, v) in [
            "version": 3, "status": "revise", "deadline": 0, "kind": "analysis", "id": "t2", "project": "p2",
            "nonce": "v2", "diff": "+y", "path": "target", "review": "other",
        ] as Fields {
            var changed = row
            changed[k] = v
            XCTAssertFalse(shown.matchesApproval(try XCTUnwrap(Work(changed))), k)
        }
        var running = row
        running["status"] = "running"
        XCTAssertFalse(try XCTUnwrap(Work(running)).canCancel)
    }
    func testNoImplicitAccessAndCascade() {
        var settings = Settings()
        XCTAssertTrue(settings.projects.isEmpty)
        XCTAssertTrue(settings.services.isEmpty)
        XCTAssertFalse(settings.agent.enabled)
        var project = Project()
        XCTAssertFalse(project.enabled)
        XCTAssertFalse(project.allowWrite)
        XCTAssertFalse(project.allowAgent)
        project.services = ["a", "b"]
        settings.projects = [project]
        var endpoint = Service()
        endpoint.id = "a"
        settings.services = [endpoint]
        settings.removeService("a")
        XCTAssertEqual(settings.projects.first?.services, ["b"])
        XCTAssertTrue(settings.services.isEmpty)
    }
    func testImportRejectsOverlap() {
        let root = URL(fileURLWithPath: "/tmp/yt-demo/project", isDirectory: true).resolvingSymlinksInPath()
        var p = Project()
        p.root = root.path
        for path in [
            root, root.appendingPathComponent("nested"), root.deletingLastPathComponent(), URL(fileURLWithPath: "/"),
        ] {
            XCTAssertNotNil(Dashboard.invalidRoot(path, existing: [p]))
        }
        XCTAssertNil(Dashboard.invalidRoot(root.appendingPathExtension("other"), existing: [p]))
    }
    func testProtocolFraming() throws {
        var frame = LineBuffer()
        frame.maximum = 8
        XCTAssertEqual(try frame.append(Data("1\n2".utf8)), [Data("1".utf8)])
        XCTAssertEqual(try frame.append(Data("3\n\n45\n".utf8)), [Data("23".utf8), Data("45".utf8)])
        XCTAssertThrowsError(try frame.append(Data("123456789".utf8)))
    }
    func testDiscoveryDoesNotActivateTools() throws {
        let disabled = Discovered(id: "other", kind: "http", source: "codex", enabled: "false")
        XCTAssertTrue(disabled.blocked)
        for id in ["node_repl", "computer-use", "agent-memory", "enterprise-agent-memory", "agy-powertools_external"] {
            XCTAssertTrue(Discovered(id: id, kind: "stdio", source: "codex", enabled: "true").blocked)
        }
        let scm = Discovered(id: "scm-local", kind: "http", source: "codex", enabled: "true").suggested
        XCTAssertEqual(scm.profile, "scm")
        XCTAssertEqual(scm.url, "")
        XCTAssertTrue(scm.rules.isEmpty)
        let t = ToolInfo(["name": "get", "digest": "abc", "inputSchema": ["properties": ["query": [:]]]])
        XCTAssertEqual(t?.params, ["query"])
        XCTAssertEqual(t?.digest, "abc")
    }
    func testOAuthReceptionIsScoped() {
        let packet = Data("GET /callback?code=fixture&state=test HTTP/1.1\r\nHost: test\r\n".utf8)
        XCTAssertEqual(
            Loopback.requestURL(packet, port: 9922), "http://127.0.0.1:9922/callback?code=fixture&state=test")
        for line in [
            "POST /callback?code=a&state=b HTTP/1.0", "GET /callback?code=a HTTP/1.0",
            "GET https://test.invalid/callback?code=a&state=b HTTP/1.1",
        ] {
            XCTAssertNil(Loopback.requestURL(Data(line.utf8), port: 9922))
        }
        var service = Service()
        service.url = "https://test.invalid/mcp"
        let old = Secrets.oauthAccount(service, "", "", "read")
        service.caPem = "different CA"
        XCTAssertNotEqual(old, Secrets.oauthAccount(service, "", "", "read"))
    }
}

#if DEBUG
    extension ProtocolTests {
        @MainActor func testPrivateChannelLifecycle() async throws {
            // Synthetic peer only. Does not load application settings or execute a bridge binary.
            let fixture = """
                import json, sys
                for line in sys.stdin:
                    q = json.loads(line)
                    reply = {"id":q["id"]}
                    if q["op"] == "configure":
                        reply["result"] = {"ok":q["args"]["deviceName"] == "模拟平板"}
                    elif q["op"] == "status":
                        reply["result"] = {"running":False,"projects":0}
                    elif q["op"] == "task_heads":
                        reply["result"] = []
                    else:
                        reply["error"] = "示例拒绝"
                    print(json.dumps(reply),flush=True)
                """
            let channel = Channel()
            try channel.launchFixture(fixture, in: FileManager.default.temporaryDirectory)
            defer { channel.halt("测试结束") }
            let result = try await channel.call("configure", ["deviceName": "模拟平板"]) as? Fields
            XCTAssertEqual(result?["ok"] as? Bool, true)
            do {
                try await channel.call("invalid")
                XCTFail("Expected rejection")
            } catch { XCTAssertEqual(error.localizedDescription, "示例拒绝") }
            let status = try await channel.call("status") as? Fields
            XCTAssertEqual(status?["running"] as? Bool, false)
            let tasks = try await channel.call("task_heads") as? [Fields]
            XCTAssertEqual(tasks?.count, 0)
        }
    }
#endif
