import ApplicationServices
import CoreGraphics
import Foundation

/// Configuration for event-driven UI settle detection after an action.
public struct UISettleConfig: Equatable, Sendable {
    public let pollInterval: TimeInterval
    public let stableDuration: TimeInterval
    public let noChangeTimeout: TimeInterval
    public let maxTimeout: TimeInterval

    public static let defaults = UISettleConfig(
        pollInterval: 0.03,
        stableDuration: 0.15,
        noChangeTimeout: 0.25,
        maxTimeout: 2.50
    )

    public init(
        pollInterval: TimeInterval = 0.03,
        stableDuration: TimeInterval = 0.15,
        noChangeTimeout: TimeInterval = 0.25,
        maxTimeout: TimeInterval = 2.50
    ) {
        self.pollInterval = max(0.005, pollInterval)
        self.stableDuration = max(0.01, stableDuration)
        self.noChangeTimeout = max(0.05, noChangeTimeout)
        self.maxTimeout = max(self.stableDuration, maxTimeout)
    }
}

public enum UISettleReason: String, Equatable, Sendable {
    case changedAndStable = "changed_and_stable"
    case noChangeTimeout = "no_change_timeout"
    case maxTimeout = "max_timeout"
}

public struct UISettleOutcome: Equatable, Sendable {
    public let changed: Bool
    public let reason: UISettleReason
    public let elapsedMs: Double
    public let polls: Int
}

public struct UISettleElementSummary: Equatable, Sendable {
    public let role: String
    public let label: String
    public let origin: CGPoint

    public init(role: String, label: String, origin: CGPoint = .zero) {
        self.role = role
        self.label = label
        self.origin = origin
    }
}

/// Event-driven (`AXObserver`) and structural-signature UI settle detector.
///
/// Replaces blind `Thread.sleep` waits with structural stability detection:
/// - Subscribes to macOS `AXObserver` structural notifications (`AXLayoutChanged`, `AXCreated`,
///   `AXUIElementDestroyed`, `AXFocusedWindowChanged`, `AXWindowCreated`, `AXTitleChanged`)
///   so real UI mutations wake the wait immediately.
/// - Normalizes clock/timer timestamps (`12:45:03` -> `##:##:##`) and rotating search placeholders
///   (`Search 'pizza'` -> `Search`), while preserving meaningful numeric UI changes (`Page 1` -> `Page 2`,
///   calculator outputs, item counts).
/// - Uses bounded BFS (depth ≤ 5, max 120 visited nodes) in `liveProbe` so mutations and
///   `AXProgressIndicator`/`AXBusyIndicator` nested inside WebViews/Electron/scroll views are seen.
public enum UISettleDetector {
    public static func isEnabled(environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let raw = environment["OPEN_COMPUTER_USE_EVENT_SETTLE"]?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() else {
            return false
        }
        return ["1", "true", "yes", "on"].contains(raw)
    }

    /// Normalizes only clock/timer patterns and rotating search hints, preserving genuine numeric
    /// transitions such as pagination (`Page 1` vs `Page 2`), item counts, and calculator results.
    public static func steadyLabel(_ raw: String) -> String {
        var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if s.range(of: "^search\\s+['\"“].*['\"”]$", options: [.regularExpression, .caseInsensitive]) != nil {
            return "Search"
        }
        // Normalize HH:MM:SS and HH:MM timestamps (clocks, stopwatches, uptime)
        s = s.replacingOccurrences(of: "\\b\\d{1,2}:\\d{2}(?::\\d{2})?\\b", with: "##:##", options: .regularExpression)
        return s
    }

    /// Computes a structural signature for a screen's elements.
    public static func signature(windowTitle: String?, elements: [UISettleElementSummary]) -> String {
        let title = steadyLabel(windowTitle ?? "")
        let body = elements.map { item in
            "\(item.role):\(steadyLabel(item.label))@\(Int(item.origin.x.rounded())),\(Int(item.origin.y.rounded()))"
        }.joined(separator: "|")
        return "\(title)||\(body)"
    }

    /// Returns true if the screen still appears to be loading (busy/progress indicator or loading overlay).
    public static func looksLoading(elements: [UISettleElementSummary]) -> Bool {
        if elements.contains(where: { $0.role == "AXProgressIndicator" || $0.role == "AXBusyIndicator" }) {
            return true
        }
        if elements.count <= 3,
           elements.contains(where: { item in
               let lower = item.label.lowercased()
               return lower == "loading" || lower == "loading..." || lower == "please wait" || lower == "please wait..."
           }) {
            return true
        }
        return false
    }

    /// Waits until the UI changes from `initialSignature` and remains structurally stable for `config.stableDuration`,
    /// or exits at `noChangeTimeout` / `maxTimeout`.
    public static func waitUntilSettled(
        initialSignature: String,
        config: UISettleConfig = .defaults,
        now: () -> TimeInterval = { Double(DispatchTime.now().uptimeNanoseconds) / 1_000_000_000.0 },
        sleep: (TimeInterval) -> Void = { Thread.sleep(forTimeInterval: $0) },
        probe: () -> (signature: String, isLoading: Bool)
    ) -> UISettleOutcome {
        let start = now()
        var lastSignature = initialSignature
        var changed = false
        var stableSince = start
        var polls = 0

        while true {
            let elapsed = now() - start
            if elapsed >= config.maxTimeout {
                return UISettleOutcome(
                    changed: changed,
                    reason: .maxTimeout,
                    elapsedMs: (elapsed * 10000).rounded() / 10,
                    polls: polls
                )
            }

            sleep(config.pollInterval)
            polls += 1
            let sample = probe()
            let t = now()

            if sample.signature != lastSignature {
                lastSignature = sample.signature
                if sample.signature != initialSignature {
                    changed = true
                }
                stableSince = t
                continue
            }

            if sample.isLoading {
                stableSince = t
                continue
            }

            if changed, (t - stableSince) >= config.stableDuration {
                return UISettleOutcome(
                    changed: true,
                    reason: .changedAndStable,
                    elapsedMs: ((t - start) * 10000).rounded() / 10,
                    polls: polls
                )
            }

            if !changed, (t - start) >= config.noChangeTimeout {
                return UISettleOutcome(
                    changed: false,
                    reason: .noChangeTimeout,
                    elapsedMs: ((t - start) * 10000).rounded() / 10,
                    polls: polls
                )
            }
        }
    }

    private final class ObserverState {
        var eventCount: Int = 0
    }

    /// Event-driven macOS settle using `AXObserver` structural notifications pumped on the current
    /// `CFRunLoop`, combined with bounded BFS `liveProbe` for loading-overlay & structural stability checks.
    public static func waitForAppSettle(
        pid: pid_t,
        initialSignature: String? = nil,
        config: UISettleConfig = .defaults
    ) -> UISettleOutcome {
        let app = AXUIElementCreateApplication(pid)
        let state = ObserverState()
        var observer: AXObserver?
        let refcon = Unmanaged.passUnretained(state).toOpaque()
        let callback: AXObserverCallback = { _, _, _, userData in
            guard let userData else { return }
            Unmanaged<ObserverState>.fromOpaque(userData).takeUnretainedValue().eventCount += 1
        }
        var addedToRunLoop = false
        if AXObserverCreate(pid, callback, &observer) == .success, let obs = observer {
            let notifications: [CFString] = [
                kAXLayoutChangedNotification as CFString,
                kAXCreatedNotification as CFString,
                kAXUIElementDestroyedNotification as CFString,
                kAXFocusedWindowChangedNotification as CFString,
                kAXWindowCreatedNotification as CFString,
                kAXTitleChangedNotification as CFString,
            ]
            for name in notifications {
                _ = AXObserverAddNotification(obs, app, name, refcon)
            }
            CFRunLoopAddSource(CFRunLoopGetCurrent(), AXObserverGetRunLoopSource(obs), .defaultMode)
            addedToRunLoop = true
        }
        defer {
            if addedToRunLoop, let obs = observer {
                CFRunLoopRemoveSource(CFRunLoopGetCurrent(), AXObserverGetRunLoopSource(obs), .defaultMode)
            }
        }

        let baseline = initialSignature ?? liveProbe(pid: pid).signature
        var lastEventCount = state.eventCount

        return waitUntilSettled(
            initialSignature: baseline,
            config: config,
            sleep: { interval in
                _ = CFRunLoopRunInMode(.defaultMode, interval, true)
            },
            probe: {
                let sample = liveProbe(pid: pid)
                if state.eventCount != lastEventCount {
                    lastEventCount = state.eventCount
                    // Include observer event token when structural AX notifications fired
                    return ("\(sample.signature)#ev\(lastEventCount)", sample.isLoading)
                }
                return sample
            }
        )
    }

    /// Bounded BFS (depth ≤ 5, max 120 visited nodes) macOS AX probe so nested mutations and
    /// `AXProgressIndicator`/`AXBusyIndicator` inside WebViews, Electron, and scroll views are detected.
    static func liveProbe(pid: pid_t, maxDepth: Int = 5, maxVisited: Int = 120) -> (signature: String, isLoading: Bool) {
        let app = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(app, 0.2)
        var winRef: CFTypeRef?
        let gotWindow = AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute as CFString, &winRef) == .success
            || AXUIElementCopyAttributeValue(app, kAXMainWindowAttribute as CFString, &winRef) == .success
        guard gotWindow, let winRef else {
            return ("", false)
        }
        let window = winRef as! AXUIElement
        var titleRef: CFTypeRef?
        _ = AXUIElementCopyAttributeValue(window, kAXTitleAttribute as CFString, &titleRef)
        let title = titleRef as? String

        var summaries: [UISettleElementSummary] = []
        let attrs = [kAXRoleAttribute, kAXTitleAttribute, kAXPositionAttribute, kAXChildrenAttribute] as CFArray
        var queue: [(element: AXUIElement, depth: Int)] = [(window, 0)]
        var head = 0
        var visited = 0

        while head < queue.count, visited < maxVisited {
            let (node, depth) = queue[head]
            head += 1
            visited += 1

            var vals: CFArray?
            guard AXUIElementCopyMultipleAttributeValues(node, attrs, AXCopyMultipleAttributeOptions(rawValue: 0), &vals) == .success,
                  let got = vals as? [Any], got.count == 4 else { continue }

            let role = got[0] as? String ?? ""
            let label = got[1] as? String ?? ""
            var origin = CGPoint.zero
            if CFGetTypeID(got[2] as CFTypeRef) == AXValueGetTypeID() {
                _ = AXValueGetValue(got[2] as! AXValue, .cgPoint, &origin)
            }
            if depth > 0 {
                summaries.append(UISettleElementSummary(role: role, label: label, origin: origin))
            }
            if depth < maxDepth, let children = got[3] as? [AXUIElement] {
                for child in children.prefix(24) {
                    queue.append((child, depth + 1))
                }
            }
        }
        return (signature(windowTitle: title, elements: summaries), looksLoading(elements: summaries))
    }
}
