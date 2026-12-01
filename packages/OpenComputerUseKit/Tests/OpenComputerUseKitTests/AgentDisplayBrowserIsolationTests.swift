import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class AgentDisplayBrowserIsolationTests: XCTestCase {
    func testScriptableBrowsersGenerateIsolatedWindowAppleScript() throws {
        let url = try XCTUnwrap(URL(string: "https://example.com/search?q=test"))
        let bounds = CGRect(x: 1920, y: 0, width: 1920, height: 1080)

        for bundleID in AgentDisplayBrowserIsolation.scriptableBrowserBundleIDs {
            let script = try XCTUnwrap(AgentDisplayBrowserIsolation.newWindowAppleScript(bundleID: bundleID, url: url, bounds: bounds))
            XCTAssertTrue(script.contains("make new"), "Expected isolated window creation for \(bundleID)")
            XCTAssertTrue(script.contains("https://example.com/search?q=test"))
            XCTAssertTrue(script.contains("{1920, 0, 3840, 1080}"))
        }
        XCTAssertNil(AgentDisplayBrowserIsolation.newWindowAppleScript(bundleID: "com.apple.TextEdit", url: url, bounds: bounds))
    }

    func testEscapesQuotesAndNewlinesInAppleScriptStrings() {
        let escaped = AgentDisplayBrowserIsolation.escapeAppleScriptString("https://example.com/\"foo\"\\bar\nbaz")
        XCTAssertEqual(escaped, "https://example.com/\\\"foo\\\"\\\\barbaz")
    }

    func testWindowIDDiffNeverSelectsPreExistingUserWindow() {
        let before: Set<CGWindowID> = [101, 102]
        XCTAssertNil(AgentDisplayBrowserIsolation.newlyCreatedWindowID(before: before, after: [101, 102]))
        XCTAssertEqual(AgentDisplayBrowserIsolation.newlyCreatedWindowID(before: before, after: [101, 105, 102]), 105)
    }

    func testDetectsStaleMonitorSizeNeedingDelayedResizeRetry() {
        let display = CGRect(x: 1920, y: 0, width: 1920, height: 1080)
        // Window created on 1512x949 MacBook screen keeps old size after move
        let undersized = CGRect(x: 1920, y: 0, width: 1512, height: 949)
        XCTAssertTrue(AgentDisplayBrowserIsolation.needsResizeRetry(windowFrame: undersized, displayBounds: display))

        let fitted = CGRect(x: 1920, y: 0, width: 1920, height: 1055)
        XCTAssertFalse(AgentDisplayBrowserIsolation.needsResizeRetry(windowFrame: fitted, displayBounds: display))
    }
}
