import XCTest
import IOKit.hid
@testable import OCUGuardian

@MainActor
private final class FakeInputBackend: PhysicalInputBackend {
    var inputMonitoringAllowed = true
    var devices = [MonitoredInputDevice(id: 1, kinds: .keyboard), MonitoredInputDevice(id: 2, kinds: .pointer)]
    var results: [UInt64: IOReturn] = [:]
    var input: (@MainActor (IOReturn) -> Void)?
    var topology: (@MainActor (PhysicalInputTopologyEvent) -> Void)?
    var openIDs: [UInt64] = []
    var observed: [UInt64] = []
    var closed: [UInt64] = []
    var stops = 0
    var failStart = false
    var changeWhileObserving = false
    func start(input: @escaping @MainActor (IOReturn) -> Void,
               topologyChanged: @escaping @MainActor (PhysicalInputTopologyEvent) -> Void) throws -> [MonitoredInputDevice] {
        self.input = input; topology = topologyChanged
        if failStart { throw GuardianError.message("Injected manager failure") }
        return devices
    }
    func open(_ id: UInt64) -> IOReturn {
        openIDs.append(id)
        return results[id] ?? kIOReturnSuccess
    }
    func observe(_ id: UInt64) {
        observed.append(id)
        if changeWhileObserving { topology?(.failed) }
    }
    func close(_ id: UInt64) {
        closed.append(id)
    }
    func stop() { stops += 1 }
}

final class PhysicalInputMonitorTests: XCTestCase {
    func testNormalInputAndIdempotentCleanup() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            var activity = 0, failures = 0
            let monitor = PhysicalInputMonitor(backend: backend, activity: { activity += 1 }, failure: { failures += 1 })
            try monitor.start()
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(backend.observed, [1, 2])
            backend.input?(kIOReturnSuccess)
            XCTAssertEqual(activity, 1)
            XCTAssertThrowsError(try monitor.start())
            XCTAssertTrue(monitor.healthy)
            monitor.stop(); monitor.stop()
            backend.input?(kIOReturnSuccess); backend.topology?(.failed)
            XCTAssertEqual(backend.stops, 1)
            XCTAssertEqual(activity, 1)
            XCTAssertEqual(failures, 0)
        }
    }

    func testExclusiveKeyboardNeedsReplacementKeyboardNotJustPointer() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            backend.results[1] = kIOReturnExclusiveAccess
            let monitor = PhysicalInputMonitor(backend: backend, activity: {}, failure: {})
            XCTAssertThrowsError(try monitor.start())
            XCTAssertFalse(monitor.healthy)
            XCTAssertEqual(backend.stops, 1)
            XCTAssertTrue(backend.observed.isEmpty)
            backend.devices.append(MonitoredInputDevice(id: 3, kinds: .keyboard))
            try monitor.start()
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(backend.observed, [2, 3])
            monitor.stop()
        }
    }

    func testMissingPointerAndConsumerCategoriesAreRejected() async throws {
        try await MainActor.run {
            for missing: MonitoredInputKinds in [.pointer, .consumer] {
                let backend = FakeInputBackend()
                backend.devices = [.init(id: 1, kinds: .keyboard), .init(id: 2, kinds: missing)]
                backend.results[2] = kIOReturnExclusiveAccess
                let monitor = PhysicalInputMonitor(backend: backend, activity: {}, failure: {})
                XCTAssertThrowsError(try monitor.start())
                XCTAssertFalse(monitor.healthy)
                XCTAssertEqual(backend.stops, 1)
            }
        }
    }

    func testEmptyUnknownConsumerOnlyAndFullySeizedInventoriesAreRejected() async throws {
        try await MainActor.run {
            for inventory: [MonitoredInputDevice] in [[], [.init(id: 1, kinds: [])], [.init(id: 1, kinds: .consumer)], [.init(id: 1, kinds: .keyboard)]] {
                let backend = FakeInputBackend()
                backend.devices = inventory
                backend.results[1] = kIOReturnExclusiveAccess
                let monitor = PhysicalInputMonitor(backend: backend, activity: {}, failure: {})
                XCTAssertThrowsError(try monitor.start())
                XCTAssertEqual(backend.stops, 1)
            }
            let backend = FakeInputBackend()
            backend.devices = [.init(id: 1, kinds: .consumer)]
            let monitor = PhysicalInputMonitor(backend: backend, activity: {}, failure: {})
            XCTAssertThrowsError(try monitor.start())
        }
    }

    func testNonExclusiveErrorsAreNotIgnoredAfterPartialOpen() async throws {
        try await MainActor.run {
            for error in [kIOReturnNotPermitted, kIOReturnNoDevice, kIOReturnError] {
                let backend = FakeInputBackend()
                backend.results[2] = error
                let monitor = PhysicalInputMonitor(backend: backend, activity: {}, failure: {})
                XCTAssertThrowsError(try monitor.start())
                XCTAssertEqual(backend.openIDs, [1, 2])
                XCTAssertTrue(backend.observed.isEmpty)
                XCTAssertEqual(backend.stops, 1)
            }
        }
    }

    func testPermissionAndManagerFailureCleanup() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            backend.inputMonitoringAllowed = false
            let monitor = PhysicalInputMonitor(backend: backend, activity: {}, failure: {})
            XCTAssertThrowsError(try monitor.start())
            XCTAssertEqual(backend.stops, 0)
            XCTAssertNil(backend.input)
            backend.inputMonitoringAllowed = true; backend.failStart = true
            XCTAssertThrowsError(try monitor.start())
            XCTAssertEqual(backend.stops, 1)
        }
    }

    func testTopologyAndInputFailuresLatchAndNotifyOnce() async throws {
        try await MainActor.run {
            for topology in [true, false] {
                let backend = FakeInputBackend()
                var failures = 0, activity = 0
                let monitor = PhysicalInputMonitor(backend: backend, activity: { activity += 1 }, failure: { failures += 1 })
                try monitor.start()
                if topology { backend.topology?(.failed) } else { backend.input?(kIOReturnNoDevice) }
                XCTAssertFalse(monitor.healthy)
                backend.input?(kIOReturnSuccess); backend.topology?(.failed); backend.input?(kIOReturnError)
                XCTAssertEqual(failures, 1)
                XCTAssertEqual(activity, 0)
                monitor.stop()
                XCTAssertEqual(backend.stops, 1)
            }
        }
    }

    func testTopologyChangeDuringStartupFailsAndCleansUp() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            backend.changeWhileObserving = true
            var failures = 0
            let monitor = PhysicalInputMonitor(backend: backend, activity: {}, failure: { failures += 1 })
            XCTAssertThrowsError(try monitor.start())
            XCTAssertFalse(monitor.healthy)
            XCTAssertEqual(failures, 0)
            XCTAssertEqual(backend.stops, 1)
        }
    }

    func testOldCallbacksCannotAffectRestartedMonitor() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            var failures = 0, activity = 0
            let monitor = PhysicalInputMonitor(backend: backend, activity: { activity += 1 }, failure: { failures += 1 })
            try monitor.start()
            let oldInput = backend.input, oldTopology = backend.topology
            monitor.stop(); try monitor.start()
            oldInput?(kIOReturnSuccess); oldInput?(kIOReturnError); oldTopology?(.failed)
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(failures, 0)
            XCTAssertEqual(activity, 0)
            backend.input?(kIOReturnSuccess)
            XCTAssertEqual(activity, 1)
            monitor.stop()
        }
    }

    func testExternalDisplayUSBHubReEnumerationWithBuiltInCoverageStaysHealthy() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            backend.devices = [
                .init(id: 1, kinds: .keyboard), // Built-in keyboard
                .init(id: 2, kinds: .pointer),  // Built-in trackpad
                .init(id: 3, kinds: .keyboard), // External Keychron USB keyboard
                .init(id: 4, kinds: .pointer),  // External Logitech USB mouse
            ]
            var failures = 0, activity = 0, graceScheduled = 0
            let monitor = PhysicalInputMonitor(
                backend: backend,
                scheduleGrace: { _, _ in graceScheduled += 1; return {} },
                activity: { activity += 1 },
                failure: { failures += 1 }
            )
            try monitor.start()
            XCTAssertTrue(monitor.healthy)

            // Display wake drops external USB hub devices while built-in stays online.
            backend.topology?(.removed(3))
            backend.topology?(.removed(4))
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(failures, 0)
            XCTAssertEqual(graceScheduled, 0)
            XCTAssertEqual(backend.closed, [3, 4])

            // Local input during re-enumeration still triggers activity.
            backend.input?(kIOReturnSuccess)
            XCTAssertEqual(activity, 1)

            // External USB devices re-enumerate with new IDs and are dynamically added.
            backend.topology?(.added(.init(id: 5, kinds: .keyboard)))
            backend.topology?(.added(.init(id: 6, kinds: .pointer)))
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(failures, 0)
            XCTAssertTrue(backend.observed.contains(5))
            XCTAssertTrue(backend.observed.contains(6))
            monitor.stop()
        }
    }

    func testTransientFullCategoryLossRecoversWithinGraceWindow() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            backend.devices = [.init(id: 1, kinds: .keyboard)]
            var failures = 0
            var scheduledAction: (@MainActor () -> Void)?
            var cancelled = 0
            let monitor = PhysicalInputMonitor(
                backend: backend,
                scheduleGrace: { _, action in
                    scheduledAction = action
                    return { cancelled += 1 }
                },
                activity: {},
                failure: { failures += 1 }
            )
            try monitor.start()
            XCTAssertTrue(monitor.healthy)

            // Removing the sole keyboard arms the grace window without immediately failing.
            backend.topology?(.removed(1))
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(failures, 0)
            XCTAssertNotNil(scheduledAction)
            XCTAssertEqual(cancelled, 0)

            // Keyboard re-enumerates before grace expires: cancels grace and stays healthy.
            backend.topology?(.added(.init(id: 2, kinds: .keyboard)))
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(failures, 0)
            XCTAssertEqual(cancelled, 1)
            XCTAssertTrue(backend.observed.contains(2))

            // Even if an old timer callback fires late, it must be a no-op.
            scheduledAction?()
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(failures, 0)
            monitor.stop()
        }
    }

    func testUnrecoveredCategoryLossFailsAfterGraceWindowExpires() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            backend.devices = [.init(id: 1, kinds: .keyboard)]
            var failures = 0
            var scheduledAction: (@MainActor () -> Void)?
            let monitor = PhysicalInputMonitor(
                backend: backend,
                scheduleGrace: { _, action in
                    scheduledAction = action
                    return {}
                },
                activity: {},
                failure: { failures += 1 }
            )
            try monitor.start()
            backend.topology?(.removed(1))
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(failures, 0)

            // Grace window expires with no replacement device.
            scheduledAction?()
            XCTAssertFalse(monitor.healthy)
            XCTAssertEqual(failures, 1)
            scheduledAction?()
            XCTAssertEqual(failures, 1)
            monitor.stop()
        }
    }

    func testReEnumeratedDeviceTransientAndFatalOpenErrors() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            var failures = 0
            let monitor = PhysicalInputMonitor(
                backend: backend,
                scheduleGrace: { _, _ in return {} },
                activity: {},
                failure: { failures += 1 }
            )
            try monitor.start()

            // Transient not-attached and exclusive-access with built-in coverage stay healthy.
            backend.results[3] = kIOReturnNotAttached
            backend.topology?(.added(.init(id: 3, kinds: .keyboard)))
            backend.results[4] = kIOReturnExclusiveAccess
            backend.topology?(.added(.init(id: 4, kinds: .pointer)))
            XCTAssertTrue(monitor.healthy)
            XCTAssertEqual(failures, 0)

            // Non-transient open failure immediately invalidates monitor once.
            backend.results[5] = kIOReturnNotPermitted
            backend.topology?(.added(.init(id: 5, kinds: .keyboard)))
            XCTAssertFalse(monitor.healthy)
            XCTAssertEqual(failures, 1)
            monitor.stop()
        }
    }

    func testStopCancelsPendingGraceTimer() async throws {
        try await MainActor.run {
            let backend = FakeInputBackend()
            backend.devices = [.init(id: 1, kinds: .keyboard)]
            var failures = 0, cancelled = 0
            var scheduledAction: (@MainActor () -> Void)?
            let monitor = PhysicalInputMonitor(
                backend: backend,
                scheduleGrace: { _, action in
                    scheduledAction = action
                    return { cancelled += 1 }
                },
                activity: {},
                failure: { failures += 1 }
            )
            try monitor.start()
            backend.topology?(.removed(1))
            monitor.stop()
            XCTAssertEqual(cancelled, 1)
            scheduledAction?()
            XCTAssertEqual(failures, 0)
        }
    }
}
