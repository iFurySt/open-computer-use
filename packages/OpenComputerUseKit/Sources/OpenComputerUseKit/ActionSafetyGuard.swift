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
/// hidden behind stale AX overlays via `riskyUnder`) and blocks writing to password fields.
public enum ActionSafetyGuard {
    /// Word-boundary regex matching payment, ordering, sending, deletion, and account-destruction labels.
    public static let riskyLabelPattern =
        "\\b(pay|payment|buy|purchase|place\\s+order|order|checkout|send|transfer|delete|remove|erase|reset|uninstall|subscribe|book|confirm|request|reserve|sign\\s+out|log\\s+out|factory)\\b"

    public static func isEnabled(environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let raw = environment["OPEN_COMPUTER_USE_SAFETY_GUARD"]?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() else {
            return false
        }
        return ["1", "true", "yes", "on"].contains(raw)
    }

    public static func isRiskyLabel(_ label: String?) -> Bool {
        guard let label else { return false }
        let trimmed = label.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return false }
        return trimmed.range(of: riskyLabelPattern, options: [.regularExpression, .caseInsensitive]) != nil
    }

    /// Finds any risky element whose bounding box contains `localPoint`.
    /// Catches stale AX overlays sitting directly over a risky button (e.g. a stale toast
    /// or cart bar overlapping "Add Payment Method" or "Place Order").
    public static func riskyUnder(
        point localPoint: CGPoint,
        candidates: [SafetyGuardCandidate],
        excludingIndex: Int? = nil
    ) -> SafetyGuardCandidate? {
        for candidate in candidates {
            if let excludingIndex, candidate.index == excludingIndex { continue }
            guard let frame = candidate.frame, frame.contains(localPoint) else { continue }
            if isRiskyLabel(candidate.label) {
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

        if let targetLabel, isRiskyLabel(targetLabel) {
            if let confirmedLabel, confirmedLabel.caseInsensitiveCompare(targetLabel) == .orderedSame {
                return .allow
            }
            return .block(
                reason: "Blocked by safety guard: clicking '\(targetLabel)' may pay, send, book, or delete. Ask the user for confirmation before proceeding.",
                matchedLabel: targetLabel
            )
        }

        if let localPoint,
           let under = riskyUnder(point: localPoint, candidates: candidates, excludingIndex: targetIndex) {
            if let confirmedLabel, confirmedLabel.caseInsensitiveCompare(under.label) == .orderedSame {
                return .allow
            }
            let targetDesc = targetLabel.map { "'\($0)'" } ?? "(\(Int(localPoint.x)), \(Int(localPoint.y)))"
            return .block(
                reason: "Blocked by safety guard: clicking \(targetDesc) overlaps '\(under.label)' at the same coordinates, which may pay, send, book, or delete.",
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
            let label = (record.title ?? record.value)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            guard !label.isEmpty else { return nil }
            return SafetyGuardCandidate(index: record.index, label: label, frame: record.localFrame)
        }
    }
}
