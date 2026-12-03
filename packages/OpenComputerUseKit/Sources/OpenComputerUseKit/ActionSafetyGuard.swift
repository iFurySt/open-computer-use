import ApplicationServices
import CoreGraphics
import Foundation

public struct SafetyGuardCandidate: Equatable, Sendable {
    public let index: Int
    public let label: String
    public let frame: CGRect?

    public init(index: Int, label: String, frame: CGRect?) {
        self.index = index
        self.label = label
        self.frame = frame
    }
}

public enum SafetyGuardDecision: Equatable, Sendable {
    case allow
    case block(reason: String, matchedLabel: String)
}

/// Opt-in code-level safety guard (`OPEN_COMPUTER_USE_SAFETY_GUARD=1`) that prevents
/// unconfirmed clicks on destructive/financial actions (including overlapping elements
/// hidden behind stale AX overlays via `riskyUnder`) and blocks writing to password fields
/// across `set_value`, `type_text`, and `press_key`.
public enum ActionSafetyGuard {
    /// High-precision default pattern for financial, destructive, and account-action buttons.
    /// Can be overridden/extended for other locales via `OPEN_COMPUTER_USE_SAFETY_GUARD_PATTERN`.
    public static let defaultRiskyLabelPattern =
        "\\b(pay(\\s+now)?|add\\s+payment(\\s+method)?|buy(\\s+now)?|purchase|place\\s+order|checkout|transfer|delete|erase|uninstall|subscribe|sign\\s+out|log\\s+out|factory\\s+reset|send\\s+(email|message|money|payment|wire))\\b"

    /// Benign phrases that contain words adjacent to risky verbs and should not false-positive.
    private static let benignExclusions =
        "\\b(order\\s+history|sort\\s+order|address\\s+book|reset\\s+zoom|confirm\\s+email|send\\s+feedback)\\b"

    public static func isEnabled(environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let raw = environment["OPEN_COMPUTER_USE_SAFETY_GUARD"]?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() else {
            return false
        }
        return ["1", "true", "yes", "on"].contains(raw)
    }

    public static func effectivePattern(environment: [String: String] = ProcessInfo.processInfo.environment) -> String {
        if let custom = environment["OPEN_COMPUTER_USE_SAFETY_GUARD_PATTERN"]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !custom.isEmpty {
            return custom
        }
        return defaultRiskyLabelPattern
    }

    public static func isRiskyLabel(_ label: String?, environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let label else { return false }
        let trimmed = label.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return false }
        if environment["OPEN_COMPUTER_USE_SAFETY_GUARD_PATTERN"] == nil,
           trimmed.range(of: benignExclusions, options: [.regularExpression, .caseInsensitive]) != nil {
            return false
        }
        let pattern = effectivePattern(environment: environment)
        return trimmed.range(of: pattern, options: [.regularExpression, .caseInsensitive]) != nil
    }

    /// Resolves the best available label for an `ElementRecord` across both `get_app_state`
    /// (`record.identity?.name` / `record.identity?.value`) and `query` snapshots (`record.title`).
    static func label(of record: ElementRecord) -> String? {
        for candidate in [record.title, record.identity?.name, record.value, record.identity?.value] {
            if let trimmed = candidate?.trimmingCharacters(in: .whitespacesAndNewlines), !trimmed.isEmpty {
                return trimmed
            }
        }
        return nil
    }

    /// Finds any risky element whose bounding box contains `localPoint`.
    /// Catches stale AX overlays sitting directly over a risky button (e.g. a stale toast
    /// or cart bar overlapping "Add Payment Method" or "Place Order").
    public static func riskyUnder(
        point localPoint: CGPoint,
        candidates: [SafetyGuardCandidate],
        excludingIndex: Int? = nil,
        environment: [String: String] = ProcessInfo.processInfo.environment
    ) -> SafetyGuardCandidate? {
        for candidate in candidates {
            if let excludingIndex, candidate.index == excludingIndex { continue }
            guard let frame = candidate.frame, frame.contains(localPoint) else { continue }
            if isRiskyLabel(candidate.label, environment: environment) {
                return candidate
            }
        }
        return nil
    }

    /// Evaluates whether clicking a target element (and its click point) should be blocked.
    public static func evaluateClick(
        targetLabel: String?,
        targetIndex: Int?,
        localPoint: CGPoint?,
        candidates: [SafetyGuardCandidate],
        confirmedLabel: String? = nil,
        environment: [String: String] = ProcessInfo.processInfo.environment
    ) -> SafetyGuardDecision {
        guard isEnabled(environment: environment) else { return .allow }

        if let targetLabel, isRiskyLabel(targetLabel, environment: environment) {
            if let confirmedLabel, confirmedLabel.caseInsensitiveCompare(targetLabel) == .orderedSame {
                return .allow
            }
            return .block(
                reason: "Blocked by safety guard: clicking '\(targetLabel)' may pay, send, or delete. Ask the user for confirmation and retry with confirmed_label=\"\(targetLabel)\".",
                matchedLabel: targetLabel
            )
        }

        if let localPoint,
           let under = riskyUnder(point: localPoint, candidates: candidates, excludingIndex: targetIndex, environment: environment) {
            if let confirmedLabel, confirmedLabel.caseInsensitiveCompare(under.label) == .orderedSame {
                return .allow
            }
            let targetDesc = targetLabel.map { "'\($0)'" } ?? "(\(Int(localPoint.x)), \(Int(localPoint.y)))"
            return .block(
                reason: "Blocked by safety guard: clicking \(targetDesc) overlaps '\(under.label)' at the same coordinates. Ask the user for confirmation and retry with confirmed_label=\"\(under.label)\".",
                matchedLabel: under.label
            )
        }

        return .allow
    }

    /// Evaluates whether writing text to an AX element should be blocked because it is a password field.
    public static func evaluateTextWrite(
        subrole: String?,
        environment: [String: String] = ProcessInfo.processInfo.environment
    ) -> SafetyGuardDecision {
        guard isEnabled(environment: environment) else { return .allow }
        if subrole == "AXSecureTextField" {
            return .block(
                reason: "Blocked by safety guard: refusing to write into a password field (AXSecureTextField). Ask the user to enter credentials directly.",
                matchedLabel: "AXSecureTextField"
            )
        }
        return .allow
    }

    static func candidates(from snapshot: AppSnapshot) -> [SafetyGuardCandidate] {
        snapshot.elements.values.compactMap { record in
            guard let label = label(of: record) else { return nil }
            return SafetyGuardCandidate(index: record.index, label: label, frame: record.localFrame)
        }
    }

    static func subrole(of element: AXUIElement) -> String? {
        var subroleRef: CFTypeRef?
        _ = AXUIElementCopyAttributeValue(element, kAXSubroleAttribute as CFString, &subroleRef)
        return subroleRef as? String
    }
}
