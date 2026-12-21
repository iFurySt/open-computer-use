import Foundation
@testable import OpenComputerUse
import OpenComputerUseKit
import XCTest
import os

/// Offline unit and coordinator-replay tests for acknowledging normal macOS
/// screen unlocks without waiting for a client tool call while unlocked.
final class LockedUseManualUnlockObserverTests: XCTestCase {
    private static let locked = LockedUseSession(state: .locked, userID: 501, auditSessionID: 42)
    private static let unlocked = LockedUseSession(state: .unlocked, userID: 501, auditSessionID: 42)
    private static let unavailable = LockedUseSession(state: .unavailable, userID: nil, auditSessionID: nil)
    private static let healthyGuards = LockedUseStateMachine.Guards(
        allDisplaysCovered: true,
        inputTapHealthy: true,
        watchdogHealthy: true,
        displayGeneration: 1
    )

    private final class StateBox<T>: @unchecked Sendable {
        var value: T
        init(_ value: T) { self.value = value }
    }

    private func context(
        _ role: LockedUseBrokerCoordinator.Role,
        userID: UInt32 = 501,
        auditSessionID: UInt32 = 42
    ) -> LockedUseBrokerCoordinator.Context {
        .init(id: UUID(), role: role, userID: userID, auditSessionID: auditSessionID)
    }

    /// Drives a production `LockedUseBrokerCoordinator` into `awaitingManualUnlock`
    /// via a real `physicalInput` stop, action drain, relock, and guard release —
    /// reproducing the latched state described in issue #250.
    private func makeLatchedBroker(now: inout TimeInterval) throws -> LockedUseBrokerCoordinator {
        var broker = LockedUseBrokerCoordinator(enabled: true, backendValidated: true)
        let agent = context(.agent)
        let guardian = context(.guardian)
        let plugin = context(.plugin, userID: 88)

        let begin = try broker.handle(.init(operation: .begin, session: Self.locked), context: agent, now: now)
        let lease = try XCTUnwrap(begin.leaseID)
        now += 0.1
        _ = try broker.handle(.init(operation: .guardianHello, leaseID: lease, token: begin.token), context: guardian, now: now)
        now += 0.1
        _ = try broker.handle(.init(operation: .guardianReport, leaseID: lease, session: Self.locked, guards: Self.healthyGuards), context: guardian, now: now)
        now += 0.1
        let claim = try broker.handle(.init(operation: .pluginClaim), context: plugin, now: now)
        now += 0.1
        _ = try broker.handle(.init(operation: .pluginConsume, leaseID: lease, token: claim.token), context: plugin, now: now)
        now += 0.1
        _ = try broker.handle(.init(operation: .guardianReport, leaseID: lease, session: Self.unlocked, guards: Self.healthyGuards, unlockWorkPending: false), context: guardian, now: now)
        XCTAssertEqual(broker.phase, .active)

        // Local physical input stops the lease and latches awaitingManualUnlock.
        now += 0.1
        _ = try broker.handle(.init(operation: .guardianReport, leaseID: lease, session: Self.unlocked, guards: Self.healthyGuards, stopReason: .physicalInput, unlockWorkPending: false), context: guardian, now: now)
        now += 0.1
        _ = try broker.handle(.init(operation: .quiesced, leaseID: lease), context: agent, now: now)
        now += 0.1
        _ = try broker.handle(.init(operation: .guardianReport, leaseID: lease, session: Self.locked, guards: Self.healthyGuards, unlockWorkPending: false), context: guardian, now: now)
        now += 0.1
        _ = try broker.handle(.init(operation: .guardianReleased, leaseID: lease), context: guardian, now: now)
        XCTAssertEqual(broker.phase, .awaitingManualUnlock)
        XCTAssertTrue(broker.isFullyReleased)
        return broker
    }

    func testScreenIsUnlockedNotificationClearsLatchedBrokerWithoutToolCall() throws {
        var initialClock: TimeInterval = 1.0
        let broker = StateBox(try makeLatchedBroker(now: &initialClock))
        let clock = StateBox(initialClock)
        let session = StateBox(Self.locked)
        let brokerCalls = StateBox(0)
        let observerContext = context(.observer)
        let center = NotificationCenter()

        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { true },
            currentSession: { session.value },
            reportUnlocked: { current in
                brokerCalls.value += 1
                clock.value += 0.5
                let reply = try broker.value.handle(.init(operation: .status, session: current), context: observerContext, now: clock.value)
                return reply.phase
            },
            sleep: { clock.value += $0 },
            now: { clock.value },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start()
        defer { observer.stop() }

        // While locked at startup, the observer must not contact the Broker.
        XCTAssertEqual(brokerCalls.value, 0)
        XCTAssertEqual(broker.value.phase, .awaitingManualUnlock)

        // Normal password unlock flips the session and posts com.apple.screenIsUnlocked.
        session.value = Self.unlocked
        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)

        XCTAssertEqual(brokerCalls.value, 1)
        XCTAssertEqual(broker.value.phase, .idle)
        XCTAssertNil(broker.value.stopReason)

        // Subsequent locked-use acquisition succeeds without needing an unlocked tool call.
        clock.value += 1.0
        let nextBegin = try broker.value.handle(.init(operation: .begin, session: Self.locked), context: context(.agent), now: clock.value)
        XCTAssertEqual(nextBegin.phase, .preparing)
    }

    func testLaggingWindowServerSessionPollsBoundedlyBeforeReportingUnlock() throws {
        var initialClock: TimeInterval = 10.0
        let broker = StateBox(try makeLatchedBroker(now: &initialClock))
        let clock = StateBox(initialClock)
        let samples = StateBox([Self.locked, Self.locked, Self.locked, Self.unlocked])
        let sleeps = StateBox(0)
        let reports = StateBox(0)
        let observerContext = context(.observer)
        let center = NotificationCenter()

        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { true },
            currentSession: {
                samples.value.count > 1 ? samples.value.removeFirst() : samples.value[0]
            },
            reportUnlocked: { current in
                reports.value += 1
                clock.value += 0.1
                return try broker.value.handle(.init(operation: .status, session: current), context: observerContext, now: clock.value).phase
            },
            settleTimeout: 2.0,
            pollInterval: 0.2,
            sleep: { interval in
                sleeps.value += 1
                clock.value += interval
            },
            now: { clock.value },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start() // consumes first locked sample without polling
        defer { observer.stop() }

        XCTAssertEqual(sleeps.value, 0)
        XCTAssertEqual(reports.value, 0)

        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
        XCTAssertEqual(sleeps.value, 2)
        XCTAssertEqual(reports.value, 1)
        XCTAssertEqual(broker.value.phase, .idle)
    }

    func testFalseUnlockNotificationWhileStillLockedNeverContactsBroker() throws {
        var initialClock: TimeInterval = 1.0
        let broker = try makeLatchedBroker(now: &initialClock)
        let clock = StateBox(initialClock)
        let sleeps = StateBox(0)
        let center = NotificationCenter()

        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { true },
            currentSession: { Self.locked },
            reportUnlocked: { _ in
                XCTFail("Locked session must never be reported as unlocked")
                return nil
            },
            settleTimeout: 0.6,
            pollInterval: 0.2,
            sleep: { interval in
                sleeps.value += 1
                clock.value += interval
            },
            now: { clock.value },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start()
        defer { observer.stop() }

        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
        XCTAssertEqual(sleeps.value, 3)
        XCTAssertEqual(broker.phase, .awaitingManualUnlock)
    }

    func testUnavailableSessionStopsImmediatelyWithoutPollingOrIPC() {
        let clock = StateBox(TimeInterval(1.0))
        let center = NotificationCenter()

        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { true },
            currentSession: { Self.unavailable },
            reportUnlocked: { _ in
                XCTFail("Unavailable session must not contact Broker")
                return nil
            },
            sleep: { _ in XCTFail("Unavailable session must not poll") },
            now: { clock.value },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start()
        defer { observer.stop() }

        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
    }

    func testMissingObserverSocketSkipsSessionReadAndBrokerIPC() {
        let center = NotificationCenter()
        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { false },
            currentSession: {
                XCTFail("Missing observer socket should short-circuit before reading session")
                return Self.unlocked
            },
            reportUnlocked: { _ in
                XCTFail("Missing observer socket must not contact Broker")
                return nil
            },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start()
        defer { observer.stop() }

        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
    }

    func testUnlockNotificationDuringActiveOrUnlockingLeaseDoesNotDisruptBroker() throws {
        let broker = StateBox(LockedUseBrokerCoordinator(enabled: true, backendValidated: true))
        let agent = context(.agent)
        let guardian = context(.guardian)
        let plugin = context(.plugin, userID: 88)
        let observerContext = context(.observer)

        let begin = try broker.value.handle(.init(operation: .begin, session: Self.locked), context: agent, now: 1)
        let lease = try XCTUnwrap(begin.leaseID)
        _ = try broker.value.handle(.init(operation: .guardianHello, leaseID: lease, token: begin.token), context: guardian, now: 1.1)
        _ = try broker.value.handle(.init(operation: .guardianReport, leaseID: lease, session: Self.locked, guards: Self.healthyGuards), context: guardian, now: 1.2)
        let claim = try broker.value.handle(.init(operation: .pluginClaim), context: plugin, now: 1.3)
        _ = try broker.value.handle(.init(operation: .pluginConsume, leaseID: lease, token: claim.token), context: plugin, now: 1.4)
        XCTAssertEqual(broker.value.phase, .unlocking)

        let center = NotificationCenter()
        let clock = StateBox(TimeInterval(1.5))
        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { true },
            currentSession: { Self.unlocked },
            reportUnlocked: { current in
                clock.value += 0.05
                return try broker.value.handle(.init(operation: .status, session: current), context: observerContext, now: clock.value).phase
            },
            now: { clock.value },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start()
        defer { observer.stop() }

        // Even if screenIsUnlocked fires during an OCU-initiated unlock, Broker stays unlocking.
        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
        XCTAssertEqual(broker.value.phase, .unlocking)

        // Transitioning to active and firing again also leaves the active lease untouched.
        clock.value += 0.1
        _ = try broker.value.handle(.init(operation: .guardianReport, leaseID: lease, session: Self.unlocked, guards: Self.healthyGuards, unlockWorkPending: false), context: guardian, now: clock.value)
        XCTAssertEqual(broker.value.phase, .active)
        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
        XCTAssertEqual(broker.value.phase, .active)
    }

    func testDifferentAuditSessionCannotClearLatchedBroker() throws {
        var initialClock: TimeInterval = 1.0
        let broker = StateBox(try makeLatchedBroker(now: &initialClock))
        let clock = StateBox(initialClock)
        let foreignObserver = context(.observer, userID: 501, auditSessionID: 99)
        let foreignUnlocked = LockedUseSession(state: .unlocked, userID: 501, auditSessionID: 99)
        let center = NotificationCenter()

        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { true },
            currentSession: { foreignUnlocked },
            reportUnlocked: { current in
                clock.value += 0.1
                return try broker.value.handle(.init(operation: .status, session: current), context: foreignObserver, now: clock.value).phase
            },
            now: { clock.value },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start()
        defer { observer.stop() }

        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
        XCTAssertEqual(broker.value.phase, .awaitingManualUnlock)
    }

    func testSiblingUnlockNotificationsDeduplicateWithinWindowAndRetryAfterError() {
        let clock = StateBox(TimeInterval(100.0))
        let center = NotificationCenter()
        let calls = StateBox(0)
        let shouldFail = StateBox(true)

        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { true },
            currentSession: { Self.unlocked },
            reportUnlocked: { _ in
                calls.value += 1
                if shouldFail.value { throw POSIXError(.ECONNREFUSED) }
                return .idle
            },
            deduplicationWindow: 1.0,
            now: { clock.value },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start() // initial check fails; must NOT be cached as idle ack
        defer { observer.stop() }
        XCTAssertEqual(calls.value, 1)

        // First real unlock succeeds and returns .idle.
        shouldFail.value = false
        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
        XCTAssertEqual(calls.value, 2)

        // Sibling notification 50ms later deduplicates to avoid redundant Broker auth.
        clock.value += 0.05
        center.post(name: Notification.Name("com.apple.sessionagent.screenIsUnlocked"), object: nil)
        XCTAssertEqual(calls.value, 2)

        // After the deduplication window passes, a subsequent unlock reports again.
        clock.value += 1.5
        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
        XCTAssertEqual(calls.value, 3)

        // After stop(), notifications are completely ignored.
        observer.stop()
        clock.value += 5.0
        center.post(name: Notification.Name("com.apple.screenIsUnlocked"), object: nil)
        XCTAssertEqual(calls.value, 3)
    }

    func testStartupCheckClearsLatchWhenAlreadyUnlocked() throws {
        var initialClock: TimeInterval = 1.0
        let broker = StateBox(try makeLatchedBroker(now: &initialClock))
        let clock = StateBox(initialClock)
        let observerContext = context(.observer)
        let center = NotificationCenter()

        let observer = LockedUseManualUnlockObserver(
            notificationCenter: center,
            observerSocketPresent: { true },
            currentSession: { Self.unlocked },
            reportUnlocked: { current in
                clock.value += 0.1
                return try broker.value.handle(.init(operation: .status, session: current), context: observerContext, now: clock.value).phase
            },
            now: { clock.value },
            dispatch: { $0() },
            logger: Logger(subsystem: "test", category: "manual-unlock")
        )
        observer.start()
        defer { observer.stop() }

        XCTAssertEqual(broker.value.phase, .idle)
    }
}
