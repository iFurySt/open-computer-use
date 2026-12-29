import Foundation
import IOKit.hid

struct MonitoredInputKinds: OptionSet, Sendable {
    let rawValue: Int
    static let keyboard = Self(rawValue: 1)
    static let pointer = Self(rawValue: 2)
    static let consumer = Self(rawValue: 4)
}

struct MonitoredInputDevice: Equatable, Sendable {
    let id: UInt64
    let kinds: MonitoredInputKinds
}

enum PhysicalInputTopologyEvent: Equatable, Sendable {
    case added(MonitoredInputDevice)
    case removed(UInt64)
    case failed
}

/// Backend callbacks run on the main run loop. No key values or device identity
/// are exposed to the monitor; IDs are only process-local resource handles.
@MainActor
protocol PhysicalInputBackend: AnyObject {
    var inputMonitoringAllowed: Bool { get }
    func start(input: @escaping @MainActor (IOReturn) -> Void,
               topologyChanged: @escaping @MainActor (PhysicalInputTopologyEvent) -> Void) throws -> [MonitoredInputDevice]
    func open(_ id: UInt64) -> IOReturn
    func observe(_ id: UInt64)
    func close(_ id: UInt64)
    func stop()
}

/// Supplement the filtering CG tap with HID activity detection. A forwarding
/// virtual device can supply an input category, but opening it alone does not
/// prove that the seizing tool forwards every physical device / Secure Input.
@MainActor
final class PhysicalInputMonitor {
    nonisolated static let defaultReEnumerationGrace: TimeInterval = 0.5
    private enum State { case stopped, starting, healthy, failed }
    private var state = State.stopped
    private var generation: UUID?
    private let backend: any PhysicalInputBackend
    private let reEnumerationGrace: TimeInterval
    private let scheduleGrace: @MainActor (TimeInterval, @escaping @MainActor () -> Void) -> (@MainActor () -> Void)
    private var cancelGrace: (@MainActor () -> Void)?
    private var trackedDevices: [UInt64: MonitoredInputKinds] = [:]
    private var openedDevices: [UInt64: MonitoredInputKinds] = [:]
    private let activity: @MainActor () -> Void
    private let failure: @MainActor () -> Void
    var healthy: Bool { state == .healthy }

    init(backend: any PhysicalInputBackend = NativePhysicalInputBackend(),
         reEnumerationGrace: TimeInterval = PhysicalInputMonitor.defaultReEnumerationGrace,
         scheduleGrace: (@MainActor (TimeInterval, @escaping @MainActor () -> Void) -> (@MainActor () -> Void))? = nil,
         activity: @escaping @MainActor () -> Void, failure: @escaping @MainActor () -> Void) {
        self.backend = backend
        self.reEnumerationGrace = reEnumerationGrace
        self.scheduleGrace = scheduleGrace ?? PhysicalInputMonitor.defaultScheduleGrace
        self.activity = activity
        self.failure = failure
    }

    private static func defaultScheduleGrace(_ delay: TimeInterval,
                                             _ action: @escaping @MainActor () -> Void) -> (@MainActor () -> Void) {
        let timer = Timer(timeInterval: delay, repeats: false) { _ in
            MainActor.assumeIsolated { action() }
        }
        RunLoop.main.add(timer, forMode: .common)
        return { timer.invalidate() }
    }

    private var hasFullCoverage: Bool {
        var required: MonitoredInputKinds = []
        for kinds in trackedDevices.values { required.formUnion(kinds) }
        var observed: MonitoredInputKinds = []
        for kinds in openedDevices.values { observed.formUnion(kinds) }
        // A consumer-control interface alone cannot stand in for a keyboard
        // or pointer. Never accept partial category coverage after a seize.
        return !observed.intersection([.keyboard, .pointer]).isEmpty && observed.isSuperset(of: required)
    }

    func start() throws {
        guard state == .stopped else { throw GuardianError.message("Hardware input monitor already started") }
        guard backend.inputMonitoringAllowed else { throw GuardianError.message("Input Monitoring missing") }
        state = .starting
        trackedDevices.removeAll()
        openedDevices.removeAll()
        cancelGrace?()
        cancelGrace = nil
        let generation = UUID()
        self.generation = generation
        do {
            let devices = try backend.start(input: { [weak self] result in
                guard let self, self.generation == generation else { return }
                if result != kIOReturnSuccess { self.invalidate() }
                else if self.healthy { self.activity() }
            }, topologyChanged: { [weak self] event in
                guard let self, self.generation == generation else { return }
                self.handleTopology(event, generation: generation)
            })
            var openedOrder: [UInt64] = []
            for device in devices {
                guard !device.kinds.isEmpty else { throw GuardianError.message("Unknown hardware input category") }
                trackedDevices[device.id] = device.kinds
                let result = backend.open(device.id)
                if result == kIOReturnSuccess {
                    openedDevices[device.id] = device.kinds
                    openedOrder.append(device.id)
                } else if result != kIOReturnExclusiveAccess {
                    throw GuardianError.message("Hardware input device could not be opened")
                }
            }
            guard hasFullCoverage else {
                throw GuardianError.message("Hardware input categories are not fully observable")
            }
            for id in openedOrder where openedDevices[id] != nil {
                backend.observe(id)
            }
            guard state == .starting, hasFullCoverage else {
                throw GuardianError.message("Hardware input changed during startup")
            }
            state = .healthy
        } catch {
            stop()
            throw error
        }
    }

    private func handleTopology(_ event: PhysicalInputTopologyEvent, generation: UUID) {
        guard state == .starting || state == .healthy else { return }
        switch event {
        case .failed:
            invalidate()
        case let .removed(id):
            trackedDevices.removeValue(forKey: id)
            openedDevices.removeValue(forKey: id)
            backend.close(id)
            evaluateCoverage(generation: generation)
        case let .added(device):
            guard !device.kinds.isEmpty else { invalidate(); return }
            trackedDevices[device.id] = device.kinds
            let result = backend.open(device.id)
            if result == kIOReturnSuccess {
                openedDevices[device.id] = device.kinds
                backend.observe(device.id)
            } else if result == kIOReturnNotAttached || result == kIOReturnNoDevice {
                // Device bounced mid-enumeration before open completed.
                trackedDevices.removeValue(forKey: device.id)
            } else if result != kIOReturnExclusiveAccess {
                invalidate()
                return
            }
            evaluateCoverage(generation: generation)
        }
    }

    private func evaluateCoverage(generation: UUID) {
        guard state == .healthy else { return }
        if hasFullCoverage {
            cancelGrace?()
            cancelGrace = nil
            return
        }
        guard cancelGrace == nil else { return }
        cancelGrace = scheduleGrace(reEnumerationGrace) { [weak self] in
            guard let self, self.generation == generation, self.state == .healthy else { return }
            self.cancelGrace = nil
            if !self.hasFullCoverage { self.invalidate() }
        }
    }

    private func invalidate() {
        guard state == .starting || state == .healthy else { return }
        cancelGrace?()
        cancelGrace = nil
        let notify = state == .healthy
        state = .failed
        // Latch failure before notifying the owner, which may stop the monitor
        // reentrantly. No later activity callback can restore health.
        if notify { failure() }
    }

    func stop() {
        guard state != .stopped else { return }
        cancelGrace?()
        cancelGrace = nil
        state = .stopped
        generation = nil
        trackedDevices.removeAll()
        openedDevices.removeAll()
        backend.stop()
    }
}
