import AppKit
import ApplicationServices
import XCTest
@testable import OpenComputerUseKit

/// A press is always followed by its release, even when the session check fails partway (a Locked Use lease ending,
/// the Mac locking). The events go to this test process only and are read back from its own event queue.
@MainActor
final class DragReleaseTests: XCTestCase {
    private final class Countdown: @unchecked Sendable {
        var calls = 0
        let failingCall: Int
        init(failingCall: Int) { self.failingCall = failingCall }
        func check() throws {
            calls += 1
            if calls == failingCall { throw ComputerUseError.stateUnavailable("lease ended") }
        }
    }

    func testCancelledGlobalPointerPreparationCannotActivateAnApp() {
        let app = RunningAppDescriptor(name: "Fixture", bundleIdentifier: nil, pid: getpid(), runningApplication: .current)
        let token = SDKCancellation()
        token.cancel()
        XCTAssertThrowsError(try SDKInputGuard.$current.withValue(SDKInputGuard(cancellation: token)) {
            try InputSimulation.prepareAppForGlobalPointerInput(app)
        }) {
            XCTAssertEqual(($0 as? SDKDomainError)?.code, "CANCELLED")
        }
    }

    func testSDKCancellationDuringDragReleasesToOriginalProcess() throws {
        try startReading()
        let token = SDKCancellation()
        let countdown = Countdown(failingCall: 3)
        let guardValue = SDKInputGuard(cancellation: token, trusted: { true })
        XCTAssertThrowsError(try SDKInputGuard.$current.withValue(guardValue) {
            try LockedUseActionScope.withValidator({
                do { try countdown.check() } catch { token.cancel() }
            }) {
                try InputSimulation.dragTargeted(from: CGPoint(x: 300, y: 300), to: CGPoint(x: 400, y: 300), pid: getpid())
            }
        }) {
            XCTAssertEqual(($0 as? SDKDomainError)?.code, "CANCELLED")
            XCTAssertEqual(($0 as? SDKDomainError)?.effect, "possible")
        }
        XCTAssertEqual(postedEvents(), [.mouseMoved, .leftMouseDown, .leftMouseUp])
    }

    func testInterruptedChordReleasesOnlyPressedModifiersInReverseOrder() throws {
        let chord = try KeyPressParser.parse("shift+cmd+k")
        let modifiers = chord.modifiers.map { Int64($0.keyCode) }
        for reason in ["CANCELLED", "PERMISSION_REQUIRED"] {
            let token = SDKCancellation()
            let permission = SDKCancellation()
            let guardValue = SDKInputGuard(cancellation: token, trusted: { !permission.isCancelled })
            var events: [CGEvent] = []
            XCTAssertThrowsError(try InputSimulation.postKey(chord, validate: guardValue.check) { event in
                events.append(event)
                if events.count == modifiers.count {
                    (reason == "CANCELLED" ? token : permission).cancel()
                }
            }) {
                XCTAssertEqual(($0 as? SDKDomainError)?.code, reason)
                XCTAssertEqual(($0 as? SDKDomainError)?.effect, "possible")
            }
            XCTAssertEqual(events.map { $0.getIntegerValueField(.keyboardEventKeycode) }, modifiers + modifiers.reversed())
            XCTAssertEqual(events.map(\.type), [.flagsChanged, .flagsChanged, .flagsChanged, .flagsChanged])
            let first = chord.modifiers[0].flag
            XCTAssertEqual(events.map(\.flags), [first, [.maskCommand, .maskShift], first, []])
        }
    }

    func testCancellationAfterFinalDownStillCompletesMainKeyAndModifierPairs() throws {
        let chord = try KeyPressParser.parse("cmd+k")
        let token = SDKCancellation()
        let guardValue = SDKInputGuard(cancellation: token, trusted: { true })
        var events: [CGEvent] = []
        try InputSimulation.postKey(chord, validate: guardValue.check) { event in
            events.append(event)
            if events.count == 2 { token.cancel() }
        }
        XCTAssertEqual(events.map(\.type), [.flagsChanged, .keyDown, .keyUp, .flagsChanged])
        XCTAssertEqual(events.map(\.flags), [.maskCommand, .maskCommand, .maskCommand, []])
        let keys = events.map { $0.getIntegerValueField(.keyboardEventKeycode) }
        XCTAssertEqual(keys, [Int64(chord.modifiers[0].keyCode), Int64(chord.keyCode), Int64(chord.keyCode), Int64(chord.modifiers[0].keyCode)])
    }

    func testADragThatFailsPartwayReleasesTheButton() throws {
        try startReading()
        // Checks: move 1, press 2, first dragged step 3.
        let countdown = Countdown(failingCall: 3)
        XCTAssertThrowsError(try LockedUseActionScope.withValidator({ try countdown.check() }) {
            try InputSimulation.dragTargeted(from: CGPoint(x: 300, y: 300), to: CGPoint(x: 400, y: 300), pid: getpid())
        })
        XCTAssertEqual(postedEvents(), [.mouseMoved, .leftMouseDown, .leftMouseUp])
    }

    func testAClickWhoseCheckFailsAfterThePressStillReleases() throws {
        try startReading()
        // Checks: move 1, press 2; the release is never refused.
        let countdown = Countdown(failingCall: 3)
        XCTAssertNoThrow(try LockedUseActionScope.withValidator({ try countdown.check() }) {
            try InputSimulation.clickTargeted(at: CGPoint(x: 300, y: 300), button: .left, clickCount: 1, pid: getpid())
        })
        XCTAssertEqual(postedEvents(), [.mouseMoved, .leftMouseDown, .leftMouseUp])
    }

    func testOnlyOurSuccessfulPressOwnsARelease() throws {
        var events: [String] = []
        XCTAssertThrowsError(try InputSimulation.withPressedMouseButton(press: {
            throw ComputerUseError.stateUnavailable("before press")
        }, release: { events.append("up") }) { events.append("body") })
        XCTAssertTrue(events.isEmpty)
        XCTAssertThrowsError(try InputSimulation.withPressedMouseButton(press: {
            events.append("down")
        }, release: { events.append("up") }) {
            events.append("drag")
            throw ComputerUseError.stateUnavailable("lease ended")
        })
        XCTAssertEqual(events, ["down", "drag", "up"])
    }

    func testRefusedPressPostsNoRelease() throws {
        try startReading()
        let countdown = Countdown(failingCall: 2)
        XCTAssertThrowsError(try LockedUseActionScope.withValidator({ try countdown.check() }) {
            try InputSimulation.clickTargeted(at: CGPoint(x: 300, y: 300), button: .left, clickCount: 1, pid: getpid())
        })
        XCTAssertEqual(postedEvents(), [.mouseMoved])
    }

    private func startReading() throws {
        guard AXIsProcessTrusted() else { throw XCTSkip("Posting events needs the Accessibility permission") }
        NSApplication.shared.setActivationPolicy(.accessory)
        NSApplication.shared.finishLaunching()
        _ = postedEvents()
    }

    private func postedEvents() -> [NSEvent.EventType] {
        var types: [NSEvent.EventType] = []
        let until = Date().addingTimeInterval(0.3)
        while let event = NSApp.nextEvent(matching: [.mouseMoved, .leftMouseDown, .leftMouseDragged, .leftMouseUp], until: until, inMode: .default, dequeue: true) {
            types.append(event.type)
        }
        return types
    }
}
