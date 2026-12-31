import AppKit
import SwiftUI
import XCTest

@testable import YingtianBridge

final class DashboardTests: XCTestCase {
    @MainActor func testHandshakeUsesJSONBooleansAndLiveCore() throws {
        func status(_ flag: String, running: String = "true") throws -> Runtime {
            let json = """
                {"running":\(running),"stats":{"handshakeFresh":\(flag),"lastHandshake":1710000000,"txBytes":42,"rxBytes":0}}
                """
            return Runtime(try XCTUnwrap(JSONSerialization.jsonObject(with: Data(json.utf8)) as? Fields))
        }
        let dashboard = Dashboard()
        dashboard.runtime = try status("true")
        XCTAssertFalse(dashboard.handshake)
        XCTAssertEqual(dashboard.stateLabel, "核心离线")
        dashboard.connected = true
        XCTAssertTrue(dashboard.handshake)
        XCTAssertEqual(dashboard.stateLabel, "中转握手正常")
        XCTAssertEqual(dashboard.runtime.stats, ["lastHandshake": "1710000000", "txBytes": "42", "rxBytes": "0"])
        for flag in ["false", "1", #""true""#, "null"] {
            dashboard.runtime = try status(flag)
            XCTAssertFalse(dashboard.handshake, flag)
            XCTAssertEqual(dashboard.stateLabel, "等待中转握手", flag)
        }
        dashboard.runtime = Runtime(["running": true])
        XCTAssertEqual(dashboard.stateLabel, "等待中转握手")
        for running in ["false", "1"] {
            dashboard.runtime = try status("true", running: running)
            XCTAssertFalse(dashboard.handshake)
            XCTAssertEqual(dashboard.stateLabel, "远程访问已关闭")
        }
    }

    @MainActor func testSidebarButtonsSelectEveryPage() {
        // Exercise the actual SwiftUI Button actions in a detached view, without launching the app.
        struct Capture: PrimitiveButtonStyle {
            let capture: (@escaping () -> Void) -> Void
            func makeBody(configuration: Configuration) -> some View {
                capture(configuration.trigger)
                // Returning the bare label lets SwiftUI skip this style's makeBody entirely.
                return configuration.label.padding(0)
            }
        }

        let dashboard = Dashboard()
        var actions: [() -> Void] = []
        defer { actions.removeAll() }
        var visited: [Page] = []
        let binding = Binding(get: { dashboard.page }, set: { page in
            dashboard.page = page
            visited.append(page)
        })
        let sidebar = PageSidebar(selection: binding, waitingCount: 3)
            .buttonStyle(Capture { actions.append($0) })
        let view = NSHostingView(rootView: sidebar)
        view.frame = NSRect(x: 0, y: 0, width: 200, height: 600)
        view.layoutSubtreeIfNeeded()
        XCTAssertGreaterThan(view.fittingSize.height, 0)
        withExtendedLifetime(view) { actions.forEach { $0() } }
        XCTAssertEqual(Set(visited), Set(Page.allCases))
        XCTAssertFalse(dashboard.booted)
    }
}
