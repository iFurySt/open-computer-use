import ApplicationServices
import Foundation

// The event callback never queries AX or retains CGEvents. Only previously observed windows have entries.
final class SDKPointerActivity: @unchecked Sendable {
    private struct Window {
        var revision = UUID().uuidString
        var changed: UInt64 = 0
        var from: Int64?
        var to: Int64 = 0
        var source = "externalInput"
        var input: SDKCancellation?
    }
    private let pid: pid_t
    private let lock = NSLock()
    private var windows: [CGWindowID: Window] = [:]
    private var sequence: UInt64 = 0
    private var disabled = false
    private static let unavailable = SDKDomainError("INPUT_ACTIVITY_UNKNOWN", "Pointer observation is unavailable. Reopen the application session.")

    init(pid: pid_t) { self.pid = pid }

    var isDisabled: Bool { lock.withLock { disabled } }
    var checkpoint: UInt64 { lock.withLock { sequence } }

    func record(source: Int64, target: Int64, window: Int64, at ms: Int64) {
        guard source != Int64(getpid()), target == 0 || target == Int64(pid),
              let id = CGWindowID(exactly: window), id > 0 else { return }
        lock.withLock {
            guard !disabled, var entry = windows[id] else { return }
            sequence &+= 1
            entry.changed = sequence
            entry.from = min(entry.from ?? ms, ms)
            entry.to = max(entry.to, ms)
            if source <= 0 { entry.source = "unknown" }
            entry.input?.cancel()
            windows[id] = entry
        }
    }

    func disable() {
        lock.withLock {
            disabled = true
            for entry in windows.values { entry.input?.cancel() }
            windows.removeAll()
        }
    }

    func observe(_ id: CGWindowID, since start: UInt64) throws -> String {
        try lock.withLock {
            guard !disabled else { throw Self.unavailable }
            if let previous = windows[id] {
                guard previous.changed <= start else {
                    throw SDKDomainError("STALE_SNAPSHOT", "Pointer activity during observation")
                }
                if previous.from == nil { return previous.revision }
            }
            let entry = Window()
            windows[id] = entry
            return entry.revision
        }
    }

    func notice(_ id: CGWindowID) throws -> [String: Any]? {
        try lock.withLock {
            guard !disabled else { throw Self.unavailable }
            guard let entry = windows[id], let from = entry.from else { return nil }
            return ["source": entry.source, "fromMs": from, "toMs": entry.to]
        }
    }

    func validate(_ id: CGWindowID, input: SDKCancellation? = nil) throws {
        try lock.withLock {
            guard !disabled else { throw Self.unavailable }
            guard let entry = windows[id], entry.from == nil else {
                throw SDKDomainError("STALE_SNAPSHOT", "Pointer activity requires a fresh observation")
            }
            windows[id]?.input = input
        }
    }

    func endInput(_ id: CGWindowID) {
        lock.withLock { windows[id]?.input = nil }
    }
}

// Each private app control owns one passive, process-scoped tap. Never fall back to a desktop-wide tap.
final class SDKPointerTap {
    let activity: SDKPointerActivity
    private let port: CFMachPort
    private let source: CFRunLoopSource

    static var permitted: Bool { AXIsProcessTrusted() && CGPreflightListenEventAccess() }

    init(pid: pid_t) throws {
        guard Self.permitted else { throw SDKDomainError("PERMISSION_REQUIRED", "Pointer observation requires input monitoring and accessibility") }
        let activity = SDKPointerActivity(pid: pid)
        let types: [CGEventType] = [.leftMouseDown, .rightMouseDown, .otherMouseDown, .scrollWheel]
        let mask = types.reduce(CGEventMask(0)) { $0 | (CGEventMask(1) << $1.rawValue) }
        guard let port = CGEvent.tapCreateForPid(pid: pid, place: .tailAppendEventTap, options: .listenOnly,
            eventsOfInterest: mask, callback: { _, type, event, context in
                guard let context else { return nil }
                let activity = Unmanaged<SDKPointerActivity>.fromOpaque(context).takeUnretainedValue()
                if type == .tapDisabledByUserInput || type == .tapDisabledByTimeout || !SDKPointerTap.permitted {
                    activity.disable()
                } else {
                    activity.record(source: event.getIntegerValueField(.eventSourceUnixProcessID),
                                    target: event.getIntegerValueField(.eventTargetUnixProcessID),
                                    window: event.getIntegerValueField(.mouseEventWindowUnderMousePointerThatCanHandleThisEvent),
                                    at: Int64(Date().timeIntervalSince1970 * 1000))
                }
                return Unmanaged.passUnretained(event)
            }, userInfo: Unmanaged.passUnretained(activity).toOpaque()),
              let source = CFMachPortCreateRunLoopSource(nil, port, 0) else {
            throw SDKDomainError("INPUT_ACTIVITY_UNKNOWN", "Cannot observe pointer activity in this process")
        }
        self.activity = activity
        self.port = port
        self.source = source
        CFRunLoopAddSource(CFRunLoopGetMain(), source, .commonModes)
    }

    func check() throws {
        guard !activity.isDisabled, Self.permitted, CGEvent.tapIsEnabled(tap: port) else {
            CGEvent.tapEnable(tap: port, enable: false)
            activity.disable()
            throw SDKDomainError("INPUT_ACTIVITY_UNKNOWN", "Pointer observation was interrupted")
        }
    }

    deinit {
        // Serialize teardown with the last callback before releasing the unretained context.
        CFRunLoopRemoveSource(CFRunLoopGetMain(), source, .commonModes)
        CFMachPortInvalidate(port)
        withExtendedLifetime(activity) {
            if !Thread.isMainThread { DispatchQueue.main.sync {} }
        }
    }
}
