import AppKit
import ApplicationServices
import CoreGraphics
import Foundation
import XCTest
@testable import OpenComputerUseKit

/// Opt-in live regressions for windows on another Space: a never-focused Qt
/// Quick window (no `AXWindows`, no `AXFocusedWindow`) resolves read-only and
/// takes `sky_click`; a window parked from another Space is restored to it; strict
/// background mode never activates.
@MainActor
final class CrossSpaceAnyToolkitLiveTests: XCTestCase {
    private typealias MainCID = @convention(c) () -> UInt32
    private typealias CopySpaces = @convention(c) (UInt32) -> Unmanaged<CFArray>?
    private typealias ActiveSpace = @convention(c) (UInt32) -> UInt64
    private typealias CopySpacesForWindows = @convention(c) (UInt32, Int32, CFArray) -> Unmanaged<CFArray>?
    private typealias SetCurrentSpace = @convention(c) (UInt32, CFString, UInt64) -> Void

    private struct Spaces {
        let home: UInt64
        let other: UInt64
        let homeFront: NSRunningApplication?
        let active: () -> UInt64
        let setCurrent: (UInt64) -> Void
        let ofWindow: (CGWindowID) -> [UInt64]
    }

    private struct WindowRecord { let id: CGWindowID; let pid: pid_t; let bounds: CGRect }

    func testNeverFocusedQtWindowOnAnotherSpaceResolvesAndTakesSkyClick() throws {
        try requireOptIn()
        guard let python = ProcessInfo.processInfo.environment["OPEN_COMPUTER_USE_QT_PROBE_PYTHON"],
              FileManager.default.isExecutableFile(atPath: python) else {
            throw XCTSkip("Set OPEN_COMPUTER_USE_QT_PROBE_PYTHON to a Python with PySide6")
        }
        let spaces = try spaceControl()
        let marker = "ocu-qt-\(UUID().uuidString.prefix(8))"
        let script = FileManager.default.temporaryDirectory.appendingPathComponent("\(marker).py")
        try Self.qtProbeScript.replacingOccurrences(of: "MARKER", with: marker).write(to: script, atomically: true, encoding: .utf8)
        defer { try? FileManager.default.removeItem(at: script) }

        spaces.setCurrent(spaces.other)
        defer { spaces.setCurrent(spaces.home) }
        RunLoop.current.run(until: Date().addingTimeInterval(1.5))
        let probe = Process()
        probe.executableURL = URL(fileURLWithPath: python)
        probe.arguments = [script.path]
        probe.environment = ProcessInfo.processInfo.environment.merging(["QT_MAC_DISABLE_FOREGROUND_APPLICATION_TRANSFORM": "1"]) { $1 }
        try probe.run()
        defer { probe.terminate() }
        let window = try waitForWindow(nameContaining: "\(marker) 0", pid: probe.processIdentifier)
        returnHome(spaces, awayFrom: window.pid)

        let app = AXUIElementCreateApplication(window.pid)
        var value: CFTypeRef?
        XCTAssertNotEqual(AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute as CFString, &value), .success, "precondition: no focused window")
        AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &value)
        XCTAssertFalse(((value as? [AXUIElement]) ?? []).contains { SkyLightSPI.shared.windowID(for: $0) == window.id }, "precondition: not in AXWindows")

        let frontBefore = NSWorkspace.shared.frontmostApplication?.processIdentifier
        let snapshot = try SnapshotBuilder.build(for: try descriptor(window.pid), recoveryPolicy: .readOnly)
        XCTAssertEqual(snapshot.targetWindowID, window.id)
        XCTAssertTrue(snapshot.treeLines.contains { $0.contains("Bump") })
        XCTAssertFalse(WindowOcclusionKeepAlive.shared.isPinned(windowID: window.id), "an other-Space window must not be pinned visible")

        let button = CGPoint(x: window.bounds.width / 2, y: window.bounds.height - 40)
        try SkyClickDispatcher.click(
            target: SkyClickTarget(
                screenPoint: CGPoint(x: window.bounds.minX + button.x, y: window.bounds.minY + button.y),
                windowPoint: button, windowBounds: window.bounds, windowID: window.id, pid: window.pid),
            clickCount: 1, spi: SkyLightSPI.shared)
        _ = try waitForWindow(nameContaining: "\(marker) 1", pid: window.pid)
        XCTAssertEqual(spaces.active(), spaces.home)
        XCTAssertEqual(NSWorkspace.shared.frontmostApplication?.processIdentifier, frontBefore)
        XCTAssertEqual(spaces.ofWindow(window.id), [spaces.other])
        WindowOcclusionKeepAlive.shared.releaseAll()
    }

    func testWindowParkedFromAnotherSpaceIsRestoredToThatSpace() throws {
        try requireOptIn()
        let spaces = try spaceControl()
        let (window, close) = try openTextEditDocument(on: spaces)
        defer { close() }
        setenv(VirtualDisplayConfig.environmentKey, "true", 1)
        defer { unsetenv(VirtualDisplayConfig.environmentKey); AgentDisplay.shared.restoreAll() }
        let frontBefore = NSWorkspace.shared.frontmostApplication?.processIdentifier

        let service = ComputerUseService()
        _ = try service.getAppState(app: "com.apple.TextEdit", windowPlacement: .agentDisplay)
        XCTAssertNotEqual(spaces.ofWindow(window.id), [spaces.other], "the window must be parked on the agent display")
        _ = try service.getAppState(app: "com.apple.TextEdit", windowPlacement: .restore)
        XCTAssertEqual(spaces.ofWindow(window.id), [spaces.other], "restore must return the window to its own Space")
        XCTAssertEqual(spaces.active(), spaces.home)
        XCTAssertEqual(NSWorkspace.shared.frontmostApplication?.processIdentifier, frontBefore)
    }

    func testStrictBackgroundNeverActivates() throws {
        try requireOptIn()
        let spaces = try spaceControl()
        let (window, close) = try openTextEditDocument(on: spaces)
        defer { close() }
        setenv(BackgroundPolicy.environmentKey, "1", 1)
        defer { unsetenv(BackgroundPolicy.environmentKey) }
        let frontBefore = NSWorkspace.shared.frontmostApplication?.processIdentifier

        run("/usr/bin/osascript", ["-e", "tell application \"TextEdit\" to close every document saving no"])
        RunLoop.current.run(until: Date().addingTimeInterval(1.0))
        XCTAssertThrowsError(try SnapshotBuilder.build(for: try descriptor(window.pid), recoveryPolicy: .allowActivation))
        RunLoop.current.run(until: Date().addingTimeInterval(1.0))
        XCTAssertEqual(NSWorkspace.shared.frontmostApplication?.processIdentifier, frontBefore, "strict mode must not activate")
        XCTAssertEqual(spaces.active(), spaces.home, "strict mode must not switch Spaces")
    }

    /// Opens a TextEdit document on the other Space without activating TextEdit,
    /// then returns to the user's Desktop. The closure closes it and quits
    /// TextEdit if the test launched it.
    private func openTextEditDocument(on spaces: Spaces) throws -> (WindowRecord, () -> Void) {
        let marker = "ocu-te-\(UUID().uuidString.prefix(8))"
        let file = FileManager.default.temporaryDirectory.appendingPathComponent("\(marker).txt")
        try marker.write(to: file, atomically: true, encoding: .utf8)
        let wasRunning = !NSRunningApplication.runningApplications(withBundleIdentifier: "com.apple.TextEdit").isEmpty
        spaces.setCurrent(spaces.other)
        RunLoop.current.run(until: Date().addingTimeInterval(1.5))
        run("/usr/bin/open", ["-g", "-a", "TextEdit", file.path])
        let window = try waitForWindow(nameContaining: marker)
        returnHome(spaces, awayFrom: window.pid)
        return (window, { [self] in
            run("/usr/bin/osascript", ["-e", "tell application \"TextEdit\" to close (every document whose name contains \"\(marker)\") saving no"])
            if !wasRunning { run("/usr/bin/osascript", ["-e", "tell application \"TextEdit\" to quit"]) }
            try? FileManager.default.removeItem(at: file)
            spaces.setCurrent(spaces.home)
        })
    }

    private func requireOptIn() throws {
        guard ProcessInfo.processInfo.environment["OPEN_COMPUTER_USE_RUN_CROSS_SPACE_LIVE_TEST"] == "1" else {
            throw XCTSkip("Set OPEN_COMPUTER_USE_RUN_CROSS_SPACE_LIVE_TEST=1 to run the cross-Space live tests")
        }
        guard SkyLightSPI.shared.capability.isAvailable else { throw XCTSkip("SkyLight SPI unavailable") }
    }

    /// Back to the user's Desktop and app, so the target app is inactive.
    private func returnHome(_ spaces: Spaces, awayFrom pid: pid_t) {
        spaces.setCurrent(spaces.home)
        RunLoop.current.run(until: Date().addingTimeInterval(1.0))
        if let front = spaces.homeFront, front.processIdentifier != pid { _ = front.activate(options: []) }
        RunLoop.current.run(until: Date().addingTimeInterval(1.0))
        XCTAssertEqual(spaces.active(), spaces.home)
        XCTAssertNotEqual(NSWorkspace.shared.frontmostApplication?.processIdentifier, pid)
    }

    private func spaceControl() throws -> Spaces {
        guard let sky = dlopen("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight", RTLD_LAZY),
              let cidPtr = dlsym(sky, "SLSMainConnectionID"), let copyPtr = dlsym(sky, "SLSCopyManagedDisplaySpaces"),
              let activePtr = dlsym(sky, "SLSGetActiveSpace"), let setCurrentPtr = dlsym(sky, "SLSManagedDisplaySetCurrentSpace"),
              let spacesForPtr = dlsym(sky, "SLSCopySpacesForWindows")
        else { throw XCTSkip("Space SPIs unavailable") }
        let cid = unsafeBitCast(cidPtr, to: MainCID.self)()
        let activeSpace = unsafeBitCast(activePtr, to: ActiveSpace.self)
        let setCurrentSpace = unsafeBitCast(setCurrentPtr, to: SetCurrentSpace.self)
        let copySpacesForWindows = unsafeBitCast(spacesForPtr, to: CopySpacesForWindows.self)
        let displays = unsafeBitCast(copyPtr, to: CopySpaces.self)(cid)?.takeRetainedValue() as? [[String: Any]] ?? []
        let display = displays.first?["Display Identifier"] as? String ?? ""
        let desktops = displays.flatMap({ ($0["Spaces"] as? [[String: Any]]) ?? [] })
            .filter({ ($0["type"] as? NSNumber)?.intValue == 0 })
            .compactMap({ ($0["id64"] as? NSNumber)?.uint64Value })
        // Both ends must be ordinary Desktops: a window cannot land on a
        // fullscreen Space, so a fullscreen home would hide a wrong restore.
        let start = activeSpace(cid)
        let home = desktops.contains(start) ? start : desktops.last ?? start
        guard let other = desktops.first(where: { $0 != home }) else {
            throw XCTSkip("Create a second Desktop in Mission Control to run the cross-Space live tests")
        }
        if home != start {
            setCurrentSpace(cid, display as CFString, home)
            addTeardownBlock { setCurrentSpace(cid, display as CFString, start) }
            RunLoop.current.run(until: Date().addingTimeInterval(1.5))
        }
        return Spaces(
            home: home, other: other, homeFront: NSWorkspace.shared.frontmostApplication,
            active: { activeSpace(cid) },
            setCurrent: { setCurrentSpace(cid, display as CFString, $0) },
            ofWindow: { id in
                ((copySpacesForWindows(cid, 0x7, [NSNumber(value: id)] as CFArray)?.takeRetainedValue() as? [NSNumber]) ?? []).map(\.uint64Value)
            }
        )
    }

    private func descriptor(_ pid: pid_t) throws -> RunningAppDescriptor {
        guard let app = NSRunningApplication(processIdentifier: pid) else { throw ComputerUseError.message("target app is not running") }
        return RunningAppDescriptor(name: app.localizedName ?? "probe", bundleIdentifier: app.bundleIdentifier, pid: pid, runningApplication: app)
    }

    private func waitForWindow(nameContaining marker: String, pid: pid_t? = nil) throws -> WindowRecord {
        let deadline = Date().addingTimeInterval(10)
        while Date() < deadline {
            for info in CGWindowListCopyWindowInfo([.optionAll], kCGNullWindowID) as? [[String: Any]] ?? [] {
                guard let number = info[kCGWindowNumber as String] as? NSNumber,
                      let owner = (info[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value, pid.map({ $0 == owner }) ?? true,
                      (info[kCGWindowName as String] as? String)?.contains(marker) == true,
                      let bounds = CGRect(dictionaryRepresentation: (info[kCGWindowBounds as String] as? NSDictionary) ?? [:]), bounds.width > 0
                else { continue }
                return WindowRecord(id: number.uint32Value, pid: owner, bounds: bounds)
            }
            RunLoop.current.run(until: Date().addingTimeInterval(0.1))
        }
        throw ComputerUseError.message("Timed out waiting for window title containing \(marker)")
    }

    private func run(_ executable: String, _ arguments: [String]) {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executable)
        process.arguments = arguments
        try? process.run()
        process.waitUntilExit()
    }

    private static let qtProbeScript = #"""
    import sys
    from PySide6.QtGui import QGuiApplication
    from PySide6.QtQml import QQmlApplicationEngine

    QML = """
    import QtQuick
    import QtQuick.Window
    Window {
        id: w
        x: 200; y: 200; width: 420; height: 240; visible: true
        flags: Qt.Window | Qt.WindowDoesNotAcceptFocus
        property int count: 0
        title: "MARKER " + count
        Rectangle {
            anchors.bottom: parent.bottom; anchors.horizontalCenter: parent.horizontalCenter
            width: 200; height: 48; color: "#4a7"
            Accessible.role: Accessible.Button; Accessible.name: "Bump"
            MouseArea { anchors.fill: parent; onClicked: w.count++ }
        }
    }
    """
    app = QGuiApplication(sys.argv)
    engine = QQmlApplicationEngine()
    engine.loadData(QML.encode())
    sys.exit(app.exec())
    """#
}
