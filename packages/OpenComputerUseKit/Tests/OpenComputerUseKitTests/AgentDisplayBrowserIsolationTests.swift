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
        // Safari targets the window owning the newly created document, not blindly `front window`
        let safariScript = try XCTUnwrap(AgentDisplayBrowserIsolation.newWindowAppleScript(bundleID: "com.apple.Safari", url: url, bounds: bounds))
        XCTAssertTrue(safariScript.contains("first window whose document is newDoc"))
        XCTAssertNil(AgentDisplayBrowserIsolation.newWindowAppleScript(bundleID: "com.apple.TextEdit", url: url, bounds: bounds))
    }

    func testEscapesQuotesAndNewlinesInAppleScriptStrings() {
        let escaped = AgentDisplayBrowserIsolation.escapeAppleScriptString("https://example.com/\"foo\"\\bar\nbaz")
        XCTAssertEqual(escaped, "https://example.com/\\\"foo\\\"\\\\barbaz")
    }

    func testWindowIDDiffFiltersByPIDLayerAndMinimumSize() {
        let before: Set<CGWindowID> = [101]
        let candidates = [
            BrowserWindowCandidate(id: 101, pid: 500, layer: 0, bounds: CGRect(x: 0, y: 0, width: 1200, height: 800)), // pre-existing
            BrowserWindowCandidate(id: 201, pid: 999, layer: 0, bounds: CGRect(x: 0, y: 0, width: 1200, height: 800)), // wrong PID
            BrowserWindowCandidate(id: 202, pid: 500, layer: 25, bounds: CGRect(x: 0, y: 0, width: 400, height: 300)), // popover/sheet layer
            BrowserWindowCandidate(id: 203, pid: 500, layer: 0, bounds: CGRect(x: 0, y: 0, width: 20, height: 20)),   // tiny helper
            BrowserWindowCandidate(id: 204, pid: 500, layer: 0, bounds: CGRect(x: 1920, y: 0, width: 1920, height: 1080)), // real new window
        ]
        XCTAssertEqual(AgentDisplayBrowserIsolation.newlyCreatedWindowID(forPID: 500, before: before, after: candidates), 204)
    }

    func testPlaceAndResizeWindowVerifiesBothPositionAndSizeBeforeSucceeding() {
        let display = CGRect(x: 1920, y: 0, width: 1920, height: 1080)
        var attempts = 0
        let ok = AgentDisplayBrowserIsolation.placeAndResizeWindow(
            in: display,
            maxAttempts: 3,
            retryDelay: 0,
            sleep: { _ in },
            applyFrame: { _, _ in attempts += 1 },
            readFrame: {
                // First attempt moves origin onto display but keeps laptop 1512x949 size;
                // second attempt takes the full 1920x1080 size.
                return attempts == 1
                    ? CGRect(x: 1920, y: 0, width: 1512, height: 949)
                    : CGRect(x: 1920, y: 0, width: 1920, height: 1080)
            }
        )
        XCTAssertTrue(ok)
        XCTAssertEqual(attempts, 2, "Must retry when origin landed but size was still undersized")
    }
}
