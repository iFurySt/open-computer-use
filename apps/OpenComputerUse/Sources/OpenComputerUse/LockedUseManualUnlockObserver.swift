import Darwin
import Foundation
import OpenComputerUseKit
import os

/// Observes normal macOS screen-unlock notifications inside the long-running
/// app agent so a Broker latched in `awaitingManualUnlock` resets to `idle`
/// without waiting for a client tool call during an unlocked window.
///
/// Notifications are treated purely as timing hints, never as session evidence:
/// this observer still reads `LockedUseSession.current()` and only reports an
/// `.unlocked` session over the authenticated `.observer` endpoint, where the
/// Broker independently verifies peer identity, audit session, and current
/// phase before clearing the latch.
final class LockedUseManualUnlockObserver: @unchecked Sendable {
    static let unlockNotificationNames: [Notification.Name] = [
        Notification.Name("com.apple.screenIsUnlocked"),
        Notification.Name("com.apple.sessionagent.screenIsUnlocked"),
    ]
    static let defaultSettleTimeout: TimeInterval = 2.0
    static let defaultPollInterval: TimeInterval = 0.2
    static let defaultDeduplicationWindow: TimeInterval = 1.0

    private let mutex = NSLock()
    private let notificationCenter: NotificationCenter
    private let observerSocketPresent: @Sendable () -> Bool
    private let currentSession: @Sendable () -> LockedUseSession
    private let reportUnlocked: @Sendable (LockedUseSession) throws -> LockedUseStateMachine.Phase?
    private let settleTimeout: TimeInterval
    private let pollInterval: TimeInterval
    private let deduplicationWindow: TimeInterval
    private let sleep: @Sendable (TimeInterval) -> Void
    private let now: @Sendable () -> TimeInterval
    private let dispatch: (@escaping @Sendable () -> Void) -> Void
    private let logger: Logger

    private var tokens: [NSObjectProtocol] = []
    private var stopped = false
    private var inFlight = false
    private var pendingRetry = false
    private var lastIdleAck: (session: LockedUseSession, at: TimeInterval)?

    init(
        notificationCenter: NotificationCenter = DistributedNotificationCenter.default(),
        observerSocketPresent: @escaping @Sendable () -> Bool = {
            Darwin.access(LockedUseIPCEndpoint.observer.path, F_OK) == 0
        },
        currentSession: @escaping @Sendable () -> LockedUseSession = {
            LockedUseSession.current()
        },
        reportUnlocked: @escaping @Sendable (LockedUseSession) throws -> LockedUseStateMachine.Phase? = { session in
            let observer = try LockedUseIPCClient(
                endpoint: .observer,
                brokerRequirement: LockedUseSigningIdentity.brokerRequirement()
            )
            defer { observer.close() }
            let reply = try observer.request(.init(operation: .status, session: session))
            return reply.phase
        },
        settleTimeout: TimeInterval = LockedUseManualUnlockObserver.defaultSettleTimeout,
        pollInterval: TimeInterval = LockedUseManualUnlockObserver.defaultPollInterval,
        deduplicationWindow: TimeInterval = LockedUseManualUnlockObserver.defaultDeduplicationWindow,
        sleep: @escaping @Sendable (TimeInterval) -> Void = { Thread.sleep(forTimeInterval: $0) },
        now: @escaping @Sendable () -> TimeInterval = { ProcessInfo.processInfo.systemUptime },
        dispatch: ((@escaping @Sendable () -> Void) -> Void)? = nil,
        logger: Logger = Logger(subsystem: "dev.opencomputeruse.locked-use", category: "ManualUnlockObserver")
    ) {
        self.notificationCenter = notificationCenter
        self.observerSocketPresent = observerSocketPresent
        self.currentSession = currentSession
        self.reportUnlocked = reportUnlocked
        self.settleTimeout = settleTimeout
        self.pollInterval = pollInterval
        self.deduplicationWindow = deduplicationWindow
        self.sleep = sleep
        self.now = now
        let queue = DispatchQueue(label: "ocu.locked-use.manual-unlock-observer", qos: .utility)
        self.dispatch = dispatch ?? { work in queue.async(execute: work) }
        self.logger = logger
    }

    deinit {
        stop()
    }

    func start() {
        mutex.lock()
        guard !stopped, tokens.isEmpty else {
            mutex.unlock()
            return
        }
        mutex.unlock()

        let registered = Self.unlockNotificationNames.map { name in
            notificationCenter.addObserver(forName: name, object: nil, queue: nil) { [weak self] _ in
                self?.scheduleProbe(allowRetry: true)
            }
        }

        mutex.lock()
        if stopped {
            mutex.unlock()
            for token in registered {
                notificationCenter.removeObserver(token)
            }
            return
        }
        tokens = registered
        mutex.unlock()

        // If the session was already unlocked normally before this app agent
        // started, acknowledge it once without polling when still locked.
        scheduleProbe(allowRetry: false)
    }

    func stop() {
        mutex.lock()
        stopped = true
        pendingRetry = false
        let registered = tokens
        tokens.removeAll()
        mutex.unlock()

        for token in registered {
            notificationCenter.removeObserver(token)
        }
    }

    private func scheduleProbe(allowRetry: Bool) {
        mutex.lock()
        guard !stopped else {
            mutex.unlock()
            return
        }
        if inFlight {
            if allowRetry { pendingRetry = true }
            mutex.unlock()
            return
        }
        inFlight = true
        mutex.unlock()

        dispatch { [weak self] in
            self?.runLoop(initialAllowRetry: allowRetry)
        }
    }

    private func runLoop(initialAllowRetry: Bool) {
        var allowRetry = initialAllowRetry
        while true {
            _ = observeUnlockedSession(allowRetry: allowRetry)
            mutex.lock()
            if stopped || !pendingRetry {
                inFlight = false
                pendingRetry = false
                mutex.unlock()
                return
            }
            pendingRetry = false
            mutex.unlock()
            allowRetry = true
        }
    }

    @discardableResult
    func observeUnlockedSession(allowRetry: Bool) -> String {
        guard !isStopped else { return "stopped" }
        guard observerSocketPresent() else { return "observerMissing" }

        guard let session = waitForUnlockedSession(allowRetry: allowRetry) else {
            return isStopped ? "stopped" : "notUnlocked"
        }

        let currentTime = now()
        mutex.lock()
        if let previous = lastIdleAck,
           previous.session == session,
           currentTime >= previous.at,
           currentTime - previous.at < deduplicationWindow {
            mutex.unlock()
            return "deduplicated"
        }
        mutex.unlock()

        do {
            let phase = try reportUnlocked(session)
            if phase == .idle {
                let ackTime = now()
                mutex.lock()
                lastIdleAck = (session, ackTime)
                mutex.unlock()
            }
            logger.notice("manualUnlockObserved phase=\(phase?.rawValue ?? "unknown", privacy: .public)")
            return phase?.rawValue ?? "unknown"
        } catch {
            logger.notice("manualUnlockObserveFailed")
            return "observerError"
        }
    }

    private var isStopped: Bool {
        mutex.lock()
        defer { mutex.unlock() }
        return stopped
    }

    private func waitForUnlockedSession(allowRetry: Bool) -> LockedUseSession? {
        let initial = currentSession()
        if initial.state == .unlocked { return initial }
        guard allowRetry, initial.state == .locked, settleTimeout > 0 else { return nil }

        let deadline = now() + settleTimeout
        while !isStopped, now() < deadline {
            let remaining = deadline - now()
            guard remaining > 0 else { break }
            sleep(min(pollInterval, remaining))
            guard !isStopped else { return nil }
            let next = currentSession()
            if next.state == .unlocked { return next }
            if next.state != .locked { return nil }
        }
        return nil
    }
}
