import AppKit
import XCTest
@testable import OpenComputerUseKit

final class SDKFeatureTests: XCTestCase {
    func testWindowNumberReuseCannotRebindAnExistingSession() throws {
        // Distinct AX identities stand in for two generations of one WindowServer number.
        let first = AXUIElementCreateApplication(getpid())
        let same = AXUIElementCreateApplication(getpid())
        let replacement = AXUIElementCreateSystemWide()
        var bindings = SDKWindowBindings()
        try bindings.bind(42, to: first)
        try bindings.bind(42, to: same)
        try bindings.bind(43, to: replacement)
        for element in [replacement, replacement, first] {
            XCTAssertThrowsError(try bindings.bind(42, to: element)) { error in
                XCTAssertEqual((error as? SDKDomainError)?.code, "TARGET_UNAVAILABLE")
                XCTAssertEqual((error as? SDKDomainError)?.effect, "none")
            }
        }
        var fresh = SDKWindowBindings()
        try fresh.bind(42, to: replacement)
    }

    func testObservationOptionsRejectEmptyChannelsAndMalformedCaptureBeforeExecution() throws {
        for params: [String: Any] in [
            ["appSessionId": "a", "includeAX": false, "includeScreenshot": false],
            ["appSessionId": "a", "includeAX": 0],
            ["appSessionId": "a", "includeScreenshot": false, "screenshot": ["format": "jpeg"]],
            ["appSessionId": "a", "screenshot": ["jpegQuality": 1.1]],
            ["appSessionId": "a", "screenshot": ["maxDimension": 0]],
            ["appSessionId": "a", "windowId": "-1"]
        ] {
            XCTAssertThrowsError(try SDKObservationOptions(params))
        }
        let defaults = try SDKObservationOptions(["appSessionId": "a"])
        XCTAssertEqual(defaults.image, .defaults)
        let options = try SDKObservationOptions(["appSessionId": "a", "includeAX": false,
            "screenshot": ["format": "jpeg", "jpegQuality": 0.6, "maxDimension": 640], "windowId": "42"])
        XCTAssertFalse(options.observation.includeAX)
        XCTAssertEqual(options.image.format, "jpg")
        XCTAssertEqual(options.image.maxDimension, 640)
        XCTAssertEqual(options.windowID, 42)
    }

    @MainActor
    func testQueryBudgetsAndOwnershipAreEnforcedThroughSDK() async throws {
        NSApplication.shared.setActivationPolicy(.accessory)
        NSApplication.shared.finishLaunching()
        let oldNamespace = getenv("OPEN_COMPUTER_USE_FIXTURE_NAMESPACE").map { String(cString: $0) }
        setenv("OPEN_COMPUTER_USE_FIXTURE_NAMESPACE", UUID().uuidString, 1)
        defer {
            try? FileManager.default.removeItem(at: FixtureBridge.stateFileURL.deletingLastPathComponent())
            if let oldNamespace { setenv("OPEN_COMPUTER_USE_FIXTURE_NAMESPACE", oldNamespace, 1) }
            else { unsetenv("OPEN_COMPUTER_USE_FIXTURE_NAMESPACE") }
        }
        let rect = FixtureRect(rect: CGRect(x: 0, y: 0, width: 100, height: 100))
        try FixtureBridge.writeState(FixtureAppState(windowTitle: "query", windowBounds: rect, focusedIdentifier: nil, elements: [
            .init(identifier: "window", index: 0, role: "window", title: "query", value: nil, actions: ["Raise"], frame: rect),
            .init(identifier: "a", index: 1, role: "button", title: "Send", value: nil, actions: [], frame: rect),
            .init(identifier: "b", index: 2, role: "button", title: "Send later", value: nil, actions: [], frame: rect)
        ]))
        let desktop = MacOSSDKDesktop()
        defer { try? desktop.close() }
        let app = RunningAppDescriptor(name: FixtureBridge.appName, bundleIdentifier: nil, pid: getpid(), runningApplication: .current)
        let control = try desktop.openAppSession(appID: "fixture", app: app)
        let id = try XCTUnwrap(control["id"] as? String)
        func query(_ params: [String: Any]) throws -> [String: Any] {
            let result = try desktop.call("query", params: params.merging(["appSessionId": id]) { _, rhs in rhs }, cancellation: SDKCancellation())
            return try XCTUnwrap(result as? [String: Any])
        }
        let bounded = try query(["role": "button", "maxNodes": 1])
        XCTAssertEqual(bounded["stopReason"] as? String, "max_nodes")
        XCTAssertEqual(bounded["truncated"] as? Bool, true)
        let exact = try query(["text": "Send", "exact": true])
        let snapshot = try XCTUnwrap(exact["snapshot"] as? [String: Any])
        XCTAssertEqual(exact["stopReason"] as? String, "complete")
        let tree = try XCTUnwrap(snapshot["tree"] as? [String: Any])
        let matches = try XCTUnwrap(tree["elements"] as? [[String: Any]])
        XCTAssertEqual(matches.count, 1)
        XCTAssertEqual(matches.first?["name"] as? String, "Send")
        XCTAssertEqual((snapshot["screenshot"] as? [String: Any])?["status"] as? String, "unavailable")
        _ = try query(["role": "window"])
        XCTAssertThrowsError(try desktop.call("perform", params: ["type": "click", "appSessionId": id,
            "snapshotId": try XCTUnwrap(snapshot["id"]), "elementId": "0"], cancellation: SDKCancellation())) {
            XCTAssertEqual(($0 as? SDKDomainError)?.code, "STALE_SNAPSHOT")
        }
        _ = try desktop.prepareAppStop(["appSessionId": id])()
        XCTAssertThrowsError(try query(["text": "Send"])) {
            XCTAssertEqual(($0 as? SDKDomainError)?.code, "APP_SESSION_STOPPED")
        }
    }

    func testQueryRejectsUnboundedOrEmptyCriteria() {
        for params: [String: Any] in [[:], ["text": " "], ["role": "button", "limit": 101], ["text": "Send", "maxNodes": 5001], ["text": "Send", "exact": 1]] {
            XCTAssertThrowsError(try SDKQueryOptions(params.merging(["appSessionId": "a"]) { _, rhs in rhs }))
        }
    }

    func testGlobalPointerRequiresTheActionAndProcessToOptIn() throws {
        let enabled = ["OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS": "1"]
        for params: [String: Any] in [
            ["type": "click", "elementId": "0"],
            ["type": "scroll", "direction": "down", "pages": 1],
            ["type": "drag", "from": ["x": 0, "y": 0], "to": ["x": 1, "y": 1]]
        ] {
            var input = params.merging(["appSessionId": "one", "snapshotId": "s"]) { old, _ in old }
            XCTAssertEqual(try SDKAction(input).pointerPath(environment: enabled), .appPost)
            input["allowGlobalInput"] = false
            XCTAssertEqual(try SDKAction(input).pointerPath(environment: enabled), .appPost)
            input["allowGlobalInput"] = true
            XCTAssertEqual(try SDKAction(input).pointerPath(environment: [:]), .appPost)
            XCTAssertEqual(try SDKAction(input).pointerPath(environment: enabled), .global)
            input["allowGlobalInput"] = 1
            XCTAssertThrowsError(try SDKAction(input))
        }
    }

    func testGUIRequestsRequireTaskProtectionButInventoryDoesNotAcquireIt() throws {
        let protection = TestTaskProtection()
        let desktop = MacOSSDKDesktop(protection: protection)
        defer { try? desktop.close() }
        _ = try desktop.call("listApps", params: [:], cancellation: SDKCancellation())
        XCTAssertEqual(protection.entries, 0)
        let app = RunningAppDescriptor(name: "Fixture", bundleIdentifier: nil, pid: getpid(), runningApplication: .current)
        let session = try desktop.openAppSession(appID: "one", app: app)
        let id = try XCTUnwrap(session["id"] as? String)
        for method in ["resolveApp", "getAppState", "query", "queryControls", "act", "perform", "actWithDelivery", "performWithDelivery"] {
            let params: [String: Any]
            switch method {
            case "resolveApp": params = ["query": "TextEdit"]
            case "getAppState": params = ["appSessionId": id]
            case "queryControls": params = ["appSessionId": id, "windowId": "1", "selector": ["role": "AXButton"]]
            case "query": params = ["appSessionId": id, "text": "input"]
            default: params = ["appSessionId": id, "snapshotId": "s", "type": "typeText", "text": "test"]
            }
            XCTAssertThrowsError(try desktop.call(method, params: params, cancellation: SDKCancellation())) {
                XCTAssertEqual(($0 as? SDKDomainError)?.code, "PERMISSION_REQUIRED")
            }
        }
        XCTAssertEqual(protection.entries, 8)
    }

    func testApplicationStopCancelsLeasePreparationBeforeAnyGUIAction() throws {
        let protection = PreparingTaskProtection()
        let desktop = MacOSSDKDesktop(protection: protection)
        let app = RunningAppDescriptor(name: "Fixture", bundleIdentifier: nil, pid: getpid(), runningApplication: .current)
        let session = try desktop.openAppSession(appID: "one", app: app)
        let id = try XCTUnwrap(session["id"] as? String)
        let finished = expectation(description: "Acquisition cancelled")
        DispatchQueue.global().async {
            defer { finished.fulfill() }
            do {
                _ = try desktop.call("getAppState", params: ["appSessionId": id], cancellation: SDKCancellation())
                XCTFail("Stopped acquisition must not reach GUI execution")
            } catch { XCTAssertEqual((error as? SDKDomainError)?.code, "CANCELLED") }
        }
        XCTAssertEqual(protection.entered.wait(timeout: .now() + 2), .success)
        let finishStop = try desktop.prepareAppStop(["appSessionId": id])
        protection.resume.signal()
        XCTAssertEqual(try finishStop().value["cleanup"] as? String, "complete")
        wait(for: [finished], timeout: 2)
        try desktop.close()
    }

    func testFailedFocusReleaseCannotBeAcknowledgedByConcurrentStopOrClose() throws {
        for cancelled in [false, true] {
            let desktop = MacOSSDKDesktop()
            let app = RunningAppDescriptor(name: "Fixture", bundleIdentifier: nil, pid: getpid(), runningApplication: .current)
            let session = try desktop.openAppSession(appID: "one", app: app)
            let id = try XCTUnwrap(session["id"] as? String)
            let token = SDKCancellation()
            let control = try desktop.beginAppRequest(id, cancellation: token)
            let stop = try desktop.prepareAppStop(["appSessionId": id])
            var releases = 0
            XCTAssertThrowsError(try desktop.dispatchInput(control, cancellation: token) {
                try SkyKeyboardDispatcher.withFocusCleanup {
                    if cancelled { try SDKInputGuard.current?.check() }
                } release: {
                    releases += 1
                    throw ComputerUseError.message("release failed")
                }
                return .skyKey
            }) {
                XCTAssertEqual(($0 as? SDKDomainError)?.code, "CLEANUP_FAILED")
                XCTAssertEqual(($0 as? SDKDomainError)?.effect, "possible")
            }
            XCTAssertEqual(releases, 1)
            desktop.endAppRequest(control)
            XCTAssertThrowsError(try stop()) { XCTAssertEqual(($0 as? SDKDomainError)?.code, "CLEANUP_FAILED") }
            XCTAssertEqual(desktop.listAppSessions().first?["status"] as? String, "stopping")
            XCTAssertThrowsError(try desktop.call("listApps", params: [:], cancellation: SDKCancellation())) {
                XCTAssertEqual(($0 as? SDKDomainError)?.code, "CLOSED")
            }
            XCTAssertThrowsError(try desktop.close()) { XCTAssertEqual(($0 as? SDKDomainError)?.code, "CLEANUP_FAILED") }
        }
    }

    func testStoppingAnAppKeepsTaskProtectionAndOtherAppsUntilTaskClose() throws {
        let protection = TestTaskProtection()
        let desktop = MacOSSDKDesktop(protection: protection)
        _ = try desktop.call("configureTask", params: ["lockedUse": true], cancellation: SDKCancellation())
        XCTAssertTrue(protection.enabled)
        let app = RunningAppDescriptor(name: "Fixture", bundleIdentifier: nil, pid: getpid(), runningApplication: .current)
        let first = try desktop.openAppSession(appID: "one", app: app)
        let second = try desktop.openAppSession(appID: "two", app: app)
        _ = try desktop.prepareAppStop(["appSessionId": try XCTUnwrap(first["id"])])()
        XCTAssertEqual(protection.closes, 0)
        let secondID = try XCTUnwrap(second["id"] as? String)
        XCTAssertEqual(desktop.listAppSessions().first { $0["id"] as? String == secondID }?["status"] as? String, "active")
        protection.closeFails = true
        XCTAssertThrowsError(try desktop.close()) {
            XCTAssertEqual(($0 as? SDKDomainError)?.code, "CLEANUP_FAILED")
            XCTAssertEqual(($0 as? SDKDomainError)?.effect, "possible")
        }
        XCTAssertFalse(desktop.listAppSessions().isEmpty, "Unconfirmed cleanup must retain resource ownership for retry")
        protection.closeFails = false
        try desktop.close()
        XCTAssertTrue(desktop.listAppSessions().isEmpty)
        XCTAssertEqual(protection.closes, 2)
    }

    func testSelectTextRejectsMalformedSelectionBeforeExecution() {
        let desktop = MacOSSDKDesktop()
        defer { try? desktop.close() }
        for selection: Any in [false, 1, "unknown"] {
            XCTAssertThrowsError(try desktop.call("perform", params: ["type": "selectText", "appSessionId": "a", "snapshotId": "s", "elementId": "1", "text": "target", "selection": selection], cancellation: SDKCancellation())) {
                XCTAssertEqual(($0 as? SDKDomainError)?.code, "INVALID_ARGUMENT")
            }
        }
    }
}

private final class PreparingTaskProtection: SDKTaskProtection, @unchecked Sendable {
    let entered = DispatchSemaphore(value: 0)
    let resume = DispatchSemaphore(value: 0)
    func availability() -> [String: Any] { ["status": "available"] }
    func configure(enabled: Bool) throws {}
    func perform(cancellation: SDKCancellation, _ body: () throws -> Any) throws -> Any {
        entered.signal()
        guard resume.wait(timeout: .now() + 2) == .success, cancellation.isCancelled else {
            throw SDKDomainError("PREPARATION_NOT_CANCELLED", "Stop did not reach pending acquisition")
        }
        throw SDKDomainError("CANCELLED", "Acquisition cancelled")
    }
    func close() throws {}
}

private final class TestTaskProtection: SDKTaskProtection, @unchecked Sendable {
    var enabled = false
    var entries = 0
    var closes = 0
    var closeFails = false
    func availability() -> [String: Any] { ["status": "available"] }
    func configure(enabled: Bool) throws { self.enabled = enabled }
    func perform(cancellation: SDKCancellation, _ body: () throws -> Any) throws -> Any {
        entries += 1
        throw SDKDomainError("PERMISSION_REQUIRED", "The task lease was not granted")
    }
    func close() throws {
        closes += 1
        if closeFails { throw SDKDomainError("CLEANUP_FAILED", "Guards have not confirmed release", effect: "possible") }
    }
}

extension SDKFeatureTests {
    func testPointerNoticeRequiresAnObservedWindowAndExcludesTheCurrentAgent() throws {
        let activity = SDKPointerActivity(pid: 90)
        let external = Int64(getpid()) + 1
        activity.record(source: external, target: 90, window: 10, at: 1)
        let revision = try activity.observe(10, since: 0)
        _ = try activity.observe(11, since: 0)
        activity.record(source: Int64(getpid()), target: 90, window: 10, at: 2)
        activity.record(source: external, target: 91, window: 10, at: 3)
        activity.record(source: external, target: 90, window: 0, at: 4)
        activity.record(source: external, target: 90, window: 12, at: 5)
        XCTAssertNil(try activity.notice(10))
        XCTAssertNil(try activity.notice(12))
        XCTAssertEqual(try activity.observe(10, since: activity.checkpoint), revision)
        let start = activity.checkpoint
        activity.record(source: external, target: 90, window: 10, at: 6)
        XCTAssertEqual(try activity.notice(10)?["source"] as? String, "externalInput")
        activity.record(source: 0, target: 90, window: 10, at: 8)
        XCTAssertNil(try activity.notice(11))
        try activity.validate(11)
        XCTAssertThrowsError(try activity.validate(10)) { XCTAssertEqual(($0 as? SDKDomainError)?.code, "STALE_SNAPSHOT") }
        XCTAssertThrowsError(try activity.observe(10, since: start))
        let notice = try XCTUnwrap(activity.notice(10))
        XCTAssertEqual(Set(notice.keys), ["source", "fromMs", "toMs"])
        XCTAssertEqual(notice["source"] as? String, "unknown")
        XCTAssertEqual(notice["fromMs"] as? Int64, 6)
        XCTAssertEqual(notice["toMs"] as? Int64, 8)
        XCTAssertNotEqual(try activity.observe(10, since: activity.checkpoint), revision)
        XCTAssertNil(try activity.notice(10))
        try activity.validate(10)
    }

    func testPointerActivityCancelsOnlyMatchingInputAndTapLossInvalidatesObservedState() throws {
        let activity = SDKPointerActivity(pid: 90)
        let first = SDKCancellation(), second = SDKCancellation()
        _ = try activity.observe(10, since: 0)
        _ = try activity.observe(11, since: 0)
        try activity.validate(10, input: first)
        try activity.validate(11, input: second)
        activity.record(source: Int64(getpid()) + 1, target: 90, window: 10, at: 42)
        XCTAssertTrue(first.isCancelled)
        XCTAssertFalse(second.isCancelled)
        activity.endInput(10)
        activity.disable()
        XCTAssertTrue(second.isCancelled)
        XCTAssertThrowsError(try activity.notice(10))
        XCTAssertThrowsError(try activity.observe(11, since: activity.checkpoint))
        XCTAssertThrowsError(try activity.validate(11)) { XCTAssertEqual(($0 as? SDKDomainError)?.code, "INPUT_ACTIVITY_UNKNOWN") }
    }
}
