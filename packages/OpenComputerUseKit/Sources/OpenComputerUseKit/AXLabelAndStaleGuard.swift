import ApplicationServices
import Foundation

/// Helpers for synthesizing labels on unnamed pressable AX controls, guarding
/// against stale-index `AXPress` clicks when dynamic UI shifts, and optionally
/// filtering window chrome buttons (`AXCloseButton`, etc.).
enum AXLabelAndStaleGuard {
    static let pressableRoles: Set<String> = [
        "AXButton", "AXLink", "AXCheckBox", "AXRadioButton",
        "AXPopUpButton", "AXMenuButton", "AXTab", "AXDisclosureTriangle",
    ]

    static let windowChromeSubroles: Set<String> = [
        "AXCloseButton", "AXMinimizeButton", "AXZoomButton", "AXFullScreenButton",
    ]

    static func isWindowChromeButton(subrole: String?) -> Bool {
        guard let subrole else { return false }
        return windowChromeSubroles.contains(subrole)
    }

    static func shouldSkipWindowChromeButtons(environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let raw = environment["OPEN_COMPUTER_USE_SKIP_WINDOW_BUTTONS"]?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() else { return false }
        return ["1", "true", "yes", "on"].contains(raw)
    }

    static func staleLabelGuardEnabled(environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let raw = environment["OPEN_COMPUTER_USE_DISABLE_STALE_LABEL_GUARD"]?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() else { return true }
        return !["1", "true", "yes", "on"].contains(raw)
    }

    /// Synthesizes a readable label for an unnamed pressable element by walking
    /// up to 3 levels of descendants (max 12 children per level, max 4 text fragments).
    static func synthesizeLabel(
        role: String?,
        existingTitle: String?,
        existingLabel: String?,
        children: [AXUIElement],
        maxFragments: Int = 4,
        maxDepth: Int = 3,
        maxCharacterCount: Int = 160
    ) -> String? {
        guard let role, pressableRoles.contains(role) else { return nil }
        if let existingTitle, !existingTitle.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return nil }
        if let existingLabel, !existingLabel.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return nil }
        guard !children.isEmpty else { return nil }

        let words = collectDescendantWords(from: children, depth: 0, maxDepth: maxDepth, maxFragments: maxFragments)
        guard !words.isEmpty else { return nil }
        let joined = words.prefix(maxFragments).joined(separator: " ").trimmingCharacters(in: .whitespacesAndNewlines)
        guard !joined.isEmpty else { return nil }
        return String(joined.prefix(maxCharacterCount))
    }

    /// Pure text-tree version used by unit tests and custom providers.
    static func synthesizeLabelFromTextTree(
        role: String?,
        existingTitle: String?,
        existingLabel: String?,
        descendantTexts: [[String]],
        maxFragments: Int = 4,
        maxCharacterCount: Int = 160
    ) -> String? {
        guard let role, pressableRoles.contains(role) else { return nil }
        if let existingTitle, !existingTitle.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return nil }
        if let existingLabel, !existingLabel.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return nil }

        var collected: [String] = []
        for branch in descendantTexts.prefix(12) where collected.count < maxFragments {
            for candidate in branch where collected.count < maxFragments {
                let cleaned = candidate.trimmingCharacters(in: .whitespacesAndNewlines)
                if !cleaned.isEmpty {
                    collected.append(cleaned)
                    break
                }
            }
        }
        guard !collected.isEmpty else { return nil }
        return String(collected.joined(separator: " ").prefix(maxCharacterCount))
    }

    /// Evaluates whether a live element's label still matches the snapshot label
    /// before issuing an `AXPress` action.
    static func staleLabelMismatch(expectedLabel: String?, liveLabel: String?) -> String? {
        guard let expected = normalizeLabel(expectedLabel),
              let live = normalizeLabel(liveLabel),
              expected.caseInsensitiveCompare(live) != .orderedSame else {
            return nil
        }
        return "Element label changed from '\(expected)' to '\(live)' since the last snapshot; refresh with get_app_state before clicking."
    }

    /// Reads the live element's primary label directly from AX (bypassing snapshot cache).
    static func readLiveLabel(of element: AXUIElement) -> String? {
        for attribute in [kAXTitleAttribute, kAXDescriptionAttribute, kAXValueAttribute] {
            var value: CFTypeRef?
            if AXUIElementCopyAttributeValue(element, attribute as CFString, &value) == .success,
               let text = value as? String,
               let normalized = normalizeLabel(text) {
                return normalized
            }
        }
        return nil
    }

    private static func normalizeLabel(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }

    private static func collectDescendantWords(
        from children: [AXUIElement],
        depth: Int,
        maxDepth: Int,
        maxFragments: Int
    ) -> [String] {
        var found: [String] = []
        let wanted = [kAXValueAttribute, kAXTitleAttribute, kAXDescriptionAttribute, kAXChildrenAttribute] as CFArray
        for child in children.prefix(12) where found.count < maxFragments {
            var values: CFArray?
            guard AXUIElementCopyMultipleAttributeValues(child, wanted, AXCopyMultipleAttributeOptions(rawValue: 0), &values) == .success,
                  let got = values as? [Any], got.count == 4 else { continue }
            let text = [got[0] as? String, got[1] as? String, got[2] as? String]
                .compactMap { $0?.trimmingCharacters(in: .whitespacesAndNewlines) }
                .first { !$0.isEmpty }
            if let text {
                found.append(text)
            } else if depth < maxDepth, let deeper = got[3] as? [AXUIElement] {
                found += collectDescendantWords(from: deeper, depth: depth + 1, maxDepth: maxDepth, maxFragments: maxFragments)
            }
        }
        return found
    }
}
