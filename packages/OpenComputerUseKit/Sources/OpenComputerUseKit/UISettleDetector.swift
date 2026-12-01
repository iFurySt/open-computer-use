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
        noChangeTimeout: 0.50,
        maxTimeout: 2.50
    )

    public init(
        pollInterval: TimeInterval = 0.03,
        stableDuration: TimeInterval = 0.15,
        noChangeTimeout: TimeInterval = 0.50,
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

/// Event-driven and signature-based UI settle detector.
///
/// Replaces blind `Thread.sleep` waits with structural stability detection:
/// - Digit-only changes (clocks, timers, counters) and rotating search placeholders are normalized
///   out of the signature so live-updating screens settle cleanly.
/// - Loading indicators (`AXProgressIndicator`, `AXBusyIndicator`, "Loading...") keep waiting until
///   they clear or `maxTimeout` is reached.
/// - Returns immediately once the UI changes and holds structurally stable for `stableDuration`.
public enum UISettleDetector {
    public static func isEnabled(environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let raw = environment["OPEN_COMPUTER_USE_EVENT_SETTLE"]?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() else {
            return false
        }
        return ["1", "true", "yes", "on"].contains(raw)
    }

    /// Normalizes a label so volatile counters/clocks ("12:45:03" -> "##:##:##") and rotating
    /// search hints ("Search 'pizza'" -> "Search") do not masquerade as structural UI changes.
    public static func steadyLabel(_ raw: String) -> String {
        var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if s.range(of: "^search\\s+['\"“].*['\"”]$", options: [.regularExpression, .caseInsensitive]) != nil {
            return "Search"
        }
        s = s.replacingOccurrences(of: "\\d", with: "#", options: .regularExpression)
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
            let t = now()
            let sample = probe()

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

    /// Lightweight live macOS AX probe for a process's focused window title and top-level child count/roles.
    static func liveProbe(pid: pid_t) -> (signature: String, isLoading: Bool) {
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

        var childrenRef: CFTypeRef?
        _ = AXUIElementCopyAttributeValue(window, kAXChildrenAttribute as CFString, &childrenRef)
        let children = (childrenRef as? [AXUIElement]) ?? []
        var summaries: [UISettleElementSummary] = []
        let attrs = [kAXRoleAttribute, kAXTitleAttribute, kAXPositionAttribute] as CFArray
        for child in children.prefix(40) {
            var vals: CFArray?
            guard AXUIElementCopyMultipleAttributeValues(child, attrs, AXCopyMultipleAttributeOptions(rawValue: 0), &vals) == .success,
                  let got = vals as? [Any], got.count == 3 else { continue }
            let role = got[0] as? String ?? ""
            let label = got[1] as? String ?? ""
            var origin = CGPoint.zero
            if CFGetTypeID(got[2] as CFTypeRef) == AXValueGetTypeID() {
                _ = AXValueGetValue(got[2] as! AXValue, .cgPoint, &origin)
            }
            summaries.append(UISettleElementSummary(role: role, label: label, origin: origin))
        }
        return (signature(windowTitle: title, elements: summaries), looksLoading(elements: summaries))
    }
}
