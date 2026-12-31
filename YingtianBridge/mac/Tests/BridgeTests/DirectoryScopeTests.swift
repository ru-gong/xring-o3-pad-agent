import Foundation
import XCTest
@testable import YingtianBridge

final class DirectoryScopeTests: XCTestCase {
    private var root: URL!
    private var scope: DirectoryScope { DirectoryScope(root: root.path) }

    override func setUpWithError() throws {
        let fm = FileManager.default
        // Foundation may keep /var even after resolvingSymlinksInPath.
        let actual = try XCTUnwrap(realpath(fm.temporaryDirectory.path, nil))
        defer { free(actual) }
        root = URL(fileURLWithPath: String(cString: actual)).appendingPathComponent(UUID().uuidString)
        for path in ["说明/供应商 2", "说明/供应商 10", "public", ".git", "Secrets", "pad.json", "vendor", "a.pem"] {
            try fm.createDirectory(at: root.appendingPathComponent(path), withIntermediateDirectories: true)
        }
        try Data().write(to: root.appendingPathComponent("document.txt"))
        try fm.createSymbolicLink(at: root.appendingPathComponent("redirect"),
                                  withDestinationURL: root.appendingPathComponent("说明"))
    }

    override func tearDownWithError() throws {
        try FileManager.default.removeItem(at: root)
    }

    func testMenuListsOnlyEligibleChildrenOfSelectedLevel() async throws {
        let top = try await scope.list("")
        XCTAssertFalse(top.truncated)
        XCTAssertEqual(Set(top.names), ["说明", "public"])
        let nested = try await scope.list("说明")
        XCTAssertEqual(nested.names, ["供应商 2", "供应商 10"])
        let leaf = try await scope.list("说明/供应商 2")
        XCTAssertEqual(leaf.names, [])
    }

    func testManualPathsAndSelectionsOnlyNarrowWholeProject() throws {
        let dirs = try scope.adding(["说明/供应商 2", "public", "public"], to: ["."])
        XCTAssertEqual(dirs, ["说明/供应商 2", "public"])
        XCTAssertEqual(try scope.adding(["public"], to: dirs), dirs)
        XCTAssertEqual(try scope.adding(["public"], to: []), ["public"])
        XCTAssertEqual(try scope.adding([], to: ["."]), ["."])
        XCTAssertThrowsError(try scope.adding(["说明", "missing"], to: dirs))
        XCTAssertThrowsError(try scope.adding(["."], to: dirs))
    }

    func testManualInputChecksEveryComponentAndRefusesLinks() throws {
        let unsafe = [
            "", "./", "..", "../foo", "说明/../public", "说明//public", "/public", "public/", "public ",
            ".git", "Secrets", "SECRETS/test", "vendor", "pad.json", "a.pem", "docs/yingtianpad-export",
            "说明/.cache", "credentials", "tool\\args", "目录:外部", "abc\u{202e}def", "~", "CONFIG.TOML",
            "/\u{300}a", "docs/../\u{300}b", ".\u{300}folder", "dir:\u{300}name", "foo\u{2028}bar",
            String(repeating: "名", count: 342),
        ]
        for path in unsafe {
            XCTAssertFalse(DirectoryScope.allowed(path), path)
            XCTAssertThrowsError(try scope.adding([path], to: []), path)
        }
        for path in ["document.txt", "redirect", "redirect/供应商 2"] {
            XCTAssertThrowsError(try scope.adding([path], to: []))
        }
        let relinked = DirectoryScope(root: root.appendingPathComponent("redirect").path)
        XCTAssertThrowsError(try relinked.adding(["供应商 2"], to: []))
        let indirect = DirectoryScope(root: root.appendingPathComponent("redirect/供应商 2").path)
        try FileManager.default.createDirectory(at: root.appendingPathComponent("说明/供应商 2/sub"),
                                                withIntermediateDirectories: false)
        XCTAssertThrowsError(try indirect.adding(["sub"], to: []))
    }

    func testFolderReplacedAfterMenuOpensIsNotFollowed() async throws {
        let hadDirectory = try await scope.list("").names.contains("public")
        XCTAssertTrue(hadDirectory)
        let url = root.appendingPathComponent("public")
        try FileManager.default.removeItem(at: url)
        try FileManager.default.createSymbolicLink(at: url, withDestinationURL: root.appendingPathComponent("说明"))
        XCTAssertThrowsError(try scope.adding(["public"], to: []))
        do {
            _ = try await scope.list("public")
            XCTFail("linked folder was enumerated")
        } catch {}
    }
}
