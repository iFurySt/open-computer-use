import AppKit
import ApplicationServices
import CoreGraphics
import Foundation
import XCTest
@testable import OpenComputerUseKit

/// Opt-in live regression: a snapshot taken while an isolated Chrome window is
/// visible pins its visible state, so after another window fully covers it the
/// next snapshot still contains the web content and the page stays visible.
///
/// Assumes an idle desktop during execution: moving the pointer, clicking, or
/// switching Spaces while the test runs can change frontmost focus or uncover
/// Chrome and cause false failures.
@MainActor
final class OcclusionKeepAliveLiveTests: XCTestCase {
    func testCoveringFrameContainsTargetAcrossDisplayHeights() {
        for target in [
            CGRect(x: 200, y: 200, width: 600, height: 420),
            CGRect(x: 200, y: 200, width: 600, height: 420).offsetBy(dx: 0, dy: 500),
            CGRect(x: 10, y: 30, width: 800, height: 500),
        ] {
            let cover = Self.coveringFrame(for: target)
            XCTAssertTrue(cover.contains(target), "cover \(cover) must fully contain target \(target)")
            XCTAssertGreaterThanOrEqual(cover.minX, 0)
            XCTAssertGreaterThanOrEqual(cover.minY, 25)
        }
    }

    func testCoveredChromeKeepsWebContentAfterVisibleSnapshot() throws {
        guard ProcessInfo.processInfo.environment["OPEN_COMPUTER_USE_RUN_OCCLUSION_LIVE_TEST"] == "1" else {
            throw XCTSkip("Set OPEN_COMPUTER_USE_RUN_OCCLUSION_LIVE_TEST=1 to run the isolated Chrome live test")
        }
        let spi = SkyLightSPI.shared
        guard spi.occlusionCapability.isAvailable else {
            throw XCTSkip("SkyLight occlusion SPI unavailable: \(spi.occlusionCapability.unavailableReason)")
        }
        let chromeURL = URL(fileURLWithPath: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
        guard FileManager.default.isExecutableFile(atPath: chromeURL.path) else {
            throw XCTSkip("Google Chrome is not installed at the standard path")
        }
        let coverExecutable = Self.packageRoot.appendingPathComponent(".build/debug/OpenComputerUseFixture")
        guard FileManager.default.isExecutableFile(atPath: coverExecutable.path) else {
            throw XCTSkip("Build OpenComputerUseFixture before running the live test")
        }
        let originalFrontApp = NSWorkspace.shared.frontmostApplication
        defer {
            if let originalFrontApp {
                _ = originalFrontApp.activate(options: [.activateAllWindows])
            }
        }

        let testRoot = Self.packageRoot.appendingPathComponent(".build/ocu-occlusion-live-\(UUID().uuidString)", isDirectory: true)
        let profileURL = testRoot.appendingPathComponent("chrome-profile", isDirectory: true)
        let pageURL = testRoot.appendingPathComponent("index.html")
        try FileManager.default.createDirectory(at: profileURL, withIntermediateDirectories: true)
        try Self.liveTestHTML.write(to: pageURL, atomically: false, encoding: .utf8)
        defer {
            try? FileManager.default.removeItem(at: testRoot)
        }

        let chrome = Process()
        chrome.executableURL = chromeURL
        chrome.arguments = [
            "--user-data-dir=\(profileURL.path)", "--no-first-run", "--no-default-browser-check",
            "--disable-background-networking", "--disable-component-update",
            "--window-position=200,200", "--window-size=600,420", "--app=\(pageURL.absoluteString)",
        ]
        chrome.standardOutput = FileHandle.nullDevice
        chrome.standardError = FileHandle.nullDevice
        try chrome.run()
        defer {
            stop(chrome)
        }
        let window = try waitForWindow(pid: chrome.processIdentifier, nameContaining: "ocu-occlusion-", onScreenOnly: true)
        guard let runningChrome = NSRunningApplication(processIdentifier: window.pid) else {
            return XCTFail("Chrome is not a running application")
        }
        let descriptor = RunningAppDescriptor(
            name: runningChrome.localizedName ?? "Google Chrome",
            bundleIdentifier: runningChrome.bundleIdentifier,
            pid: window.pid,
            runningApplication: runningChrome
        )

        // Chrome is visible: this snapshot must see web content and pin the window.
        _ = runningChrome.activate(options: [.activateAllWindows])
        RunLoop.current.run(until: Date().addingTimeInterval(1.5))
        let visibleSnapshot = try SnapshotBuilder.build(for: descriptor, recoveryPolicy: .readOnly)

        XCTAssertTrue(visibleSnapshot.treeLines.contains { $0.contains("sky probe") }, "visible snapshot must include the web content")
        XCTAssertTrue(WindowOcclusionKeepAlive.shared.isPinned(windowID: window.id), "the visible window must be pinned")
        XCTAssertEqual(visibleSnapshot.targetWindowID, window.id)

        let cover = try launch(executable: coverExecutable)
        defer {
            stop(cover)
        }
        _ = try waitForWindow(pid: cover.processIdentifier, nameContaining: "OpenComputerUseFixture", onScreenOnly: true)
        // OpenComputerUseFixture positions itself with an AppKit bottom-up
        // contentRect, which leaves Chrome's top edge uncovered on displays
        // taller than ~1030 pt. Align the covering window over Chrome's exact
        // Quartz bounds via Accessibility so the test is display-height independent.
        let desiredCover = Self.coveringFrame(for: window.bounds)
        try positionWindowViaAccessibility(pid: cover.processIdentifier, frame: desiredCover)
        let coverBounds = try waitForCoveringBounds(
            pid: cover.processIdentifier,
            nameContaining: "OpenComputerUseFixture",
            covering: window.bounds
        )
        RunLoop.current.run(until: Date().addingTimeInterval(2.5))
        XCTAssertTrue(coverBounds.contains(window.bounds), "the fixture must fully cover Chrome")
        XCTAssertNotEqual(NSWorkspace.shared.frontmostApplication?.processIdentifier, window.pid)

        let pageTitle = try waitForWindow(pid: window.pid, nameContaining: "ocu-occlusion-", onScreenOnly: false).name
        XCTAssertTrue(pageTitle.hasSuffix("vis=visible"), "Chrome must still consider the covered page visible, got \(pageTitle)")

        let coveredSnapshot = try SnapshotBuilder.build(for: descriptor, recoveryPolicy: .readOnly)

        XCTAssertTrue(coveredSnapshot.treeLines.contains { $0.contains("sky probe") }, "covered snapshot must still include the web content")
        XCTAssertFalse(coveredSnapshot.treeLines.contains { $0.hasPrefix("Note: this window is covered") })
        XCTAssertNotNil(coveredSnapshot.screenshotData)
        XCTAssertNotEqual(NSWorkspace.shared.frontmostApplication?.processIdentifier, window.pid, "snapshots must not activate Chrome")

        WindowOcclusionKeepAlive.shared.releaseAll()
        XCTAssertFalse(WindowOcclusionKeepAlive.shared.isPinned(windowID: window.id))
    }

    private struct WindowRecord {
        let id: CGWindowID
        let pid: pid_t
        let bounds: CGRect
        let name: String
    }

    static func coveringFrame(for target: CGRect, padding: CGFloat = 24) -> CGRect {
        let x = max(0, floor(target.minX - padding))
        let y = max(25, floor(target.minY - padding))
        let right = ceil(target.maxX + padding)
        let bottom = ceil(target.maxY + padding)
        return CGRect(
            x: x,
            y: y,
            width: max(target.width + padding * 2, right - x),
            height: max(target.height + padding * 2, bottom - y)
        )
    }

    private func positionWindowViaAccessibility(pid: pid_t, frame: CGRect) throws {
        let appElement = AXUIElementCreateApplication(pid)
        var windowsRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(appElement, kAXWindowsAttribute as CFString, &windowsRef) == .success,
              let windows = windowsRef as? [AXUIElement],
              let windowElement = windows.first
        else {
            throw ComputerUseError.message("Could not resolve fixture AX window to position cover")
        }
        var origin = frame.origin
        var size = frame.size
        guard let positionValue = AXValueCreate(.cgPoint, &origin),
              let sizeValue = AXValueCreate(.cgSize, &size)
        else {
            throw ComputerUseError.message("Could not encode cover window AX geometry")
        }
        // Apply size, then position, then size again so AppKit window constraints
        // don't clamp the move before expansion (or vice versa).
        _ = AXUIElementSetAttributeValue(windowElement, kAXSizeAttribute as CFString, sizeValue)
        let posResult = AXUIElementSetAttributeValue(windowElement, kAXPositionAttribute as CFString, positionValue)
        let sizeResult = AXUIElementSetAttributeValue(windowElement, kAXSizeAttribute as CFString, sizeValue)
        guard posResult == .success, sizeResult == .success else {
            throw ComputerUseError.message("Failed to position cover fixture via AX (pos=\(posResult.rawValue), size=\(sizeResult.rawValue))")
        }
    }

    private func waitForCoveringBounds(pid: pid_t, nameContaining marker: String, covering target: CGRect) throws -> CGRect {
        let deadline = Date().addingTimeInterval(5)
        var lastBounds = CGRect.zero
        while Date() < deadline {
            lastBounds = try waitForWindow(pid: pid, nameContaining: marker, onScreenOnly: true).bounds
            if lastBounds.contains(target) {
                return lastBounds
            }
            RunLoop.current.run(until: Date().addingTimeInterval(0.1))
        }
        return lastBounds
    }

    private func waitForWindow(pid: pid_t, nameContaining marker: String, onScreenOnly: Bool) throws -> WindowRecord {
        let deadline = Date().addingTimeInterval(10)
        while Date() < deadline {
            let options: CGWindowListOption = onScreenOnly ? [.optionOnScreenOnly, .excludeDesktopElements] : [.optionAll]
            let raw = CGWindowListCopyWindowInfo(options, kCGNullWindowID) as? [[String: Any]] ?? []
            for info in raw {
                guard
                    let number = info[kCGWindowNumber as String] as? NSNumber,
                    let owner = info[kCGWindowOwnerPID as String] as? NSNumber, owner.int32Value == pid,
                    let name = info[kCGWindowName as String] as? String, name.contains(marker),
                    let bounds = CGRect(dictionaryRepresentation: (info[kCGWindowBounds as String] as? NSDictionary) ?? [:]),
                    bounds.width > 0
                else {
                    continue
                }
                return WindowRecord(id: number.uint32Value, pid: pid, bounds: bounds, name: name)
            }
            RunLoop.current.run(until: Date().addingTimeInterval(0.1))
        }
        throw ComputerUseError.message("Timed out waiting for window title containing \(marker)")
    }

    private func launch(executable: URL) throws -> Process {
        let process = Process()
        process.executableURL = executable
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        try process.run()
        return process
    }

    private func stop(_ process: Process) {
        if process.isRunning {
            process.terminate()
            let deadline = Date().addingTimeInterval(5)
            while process.isRunning, Date() < deadline {
                RunLoop.current.run(until: Date().addingTimeInterval(0.05))
            }
        }
        RunLoop.current.run(until: Date().addingTimeInterval(0.25))
    }

    private static let liveTestHTML = #"""
    <!doctype html>
    <meta charset="utf-8">
    <title>ocu-occlusion-ready</title>
    <p>sky probe paragraph</p>
    <input id="target" autofocus placeholder="sky probe">
    <script>
      const update = () => { document.title = `ocu-occlusion-${document.visibilityState === 'visible' ? 'vis=visible' : 'vis=hidden'}`; };
      document.addEventListener('visibilitychange', update);
      update();
    </script>
    """#

    private static let packageRoot: URL = {
        var url = URL(fileURLWithPath: #filePath)
        for _ in 0..<5 {
            url.deleteLastPathComponent()
        }
        return url
    }()
}
