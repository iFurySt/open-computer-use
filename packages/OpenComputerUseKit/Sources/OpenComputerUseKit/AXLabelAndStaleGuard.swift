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

    /// Resolves the recorded human-readable label for both `get_app_state` snapshots
    /// (stored in `record.identity?.name` / `record.identity?.value`) and `query` snapshots (`record.title`).
    static func recordedLabel(of record: ElementRecord) -> String? {
        for candidate in [record.title, record.identity?.name, record.value, record.identity?.value] {
            if let normalized = normalizeLabel(candidate) {
                return normalized
            }
        }
        return nil
    }

    /// Synthesizes a readable label for an unnamed pressable element by walking
    /// up to `maxDepth` levels of descendants with a strict total `maxVisited` node cap
    /// and remaining fragment budget.
    static func synthesizeLabel(
        role: String?,
        existingTitle: String?,
        existingLabel: String?,
        children: [AXUIElement],
        maxFragments: Int = 4,
        maxDepth: Int = 3,
        maxVisited: Int = 24,
        maxCharacterCount: Int = 160
    ) -> String? {
        guard let role, pressableRoles.contains(role) else { return nil }
        if normalizeLabel(existingTitle) != nil || normalizeLabel(existingLabel) != nil { return nil }
        guard !children.isEmpty else { return nil }

        var visited = 0
        let words = collectDescendantWords(
            from: children,
            depth: 0,
            maxDepth: maxDepth,
            remainingFragments: maxFragments,
            visited: &visited,
            maxVisited: maxVisited
        )
        guard !words.isEmpty else { return nil }
        let joined = words.prefix(maxFragments).joined(separator: " ").trimmingCharacters(in: .whitespacesAndNewlines)
        guard !joined.isEmpty else { return nil }
        return String(joined.prefix(maxCharacterCount))
    }

    /// Pure text-tree version used by unit tests.
    static func synthesizeLabelFromTextTree(
        role: String?,
        existingTitle: String?,
        existingLabel: String?,
        descendantTexts: [[String]],
        maxFragments: Int = 4,
        maxCharacterCount: Int = 160
    ) -> String? {
        guard let role, pressableRoles.contains(role) else { return nil }
        if normalizeLabel(existingTitle) != nil || normalizeLabel(existingLabel) != nil { return nil }

        var collected: [String] = []
        for branch in descendantTexts.prefix(12) where collected.count < maxFragments {
            for candidate in branch where collected.count < maxFragments {
                if let cleaned = normalizeLabel(candidate) {
                    collected.append(cleaned)
                    break
                }
            }
        }
        guard !collected.isEmpty else { return nil }
        return String(collected.joined(separator: " ").prefix(maxCharacterCount))
    }

    /// Checks whether any of the live element's label attributes (`AXTitle`, `AXDescription`, `AXValue`)
    /// still match `expectedLabel`, avoiding false mismatches when `title` and `description` differ.
    static func staleLabelMismatch(expectedLabel: String?, liveLabels: [String]) -> String? {
        guard let expected = normalizeLabel(expectedLabel) else { return nil }
        let normalizedLive = liveLabels.compactMap(normalizeLabel)
        guard !normalizedLive.isEmpty else { return nil }
        if normalizedLive.contains(where: { $0.caseInsensitiveCompare(expected) == .orderedSame }) {
            return nil
        }
        return "Element label changed from '\(expected)' to '\(normalizedLive[0])' since the last snapshot; refresh with get_app_state before clicking."
    }

    /// Reads the live element's label attributes in one batched AX IPC call (bypassing snapshot cache).
    static func readLiveLabels(of element: AXUIElement) -> [String] {
        let wanted = [kAXTitleAttribute, kAXDescriptionAttribute, kAXValueAttribute] as CFArray
        var values: CFArray?
        guard AXUIElementCopyMultipleAttributeValues(element, wanted, AXCopyMultipleAttributeOptions(rawValue: 0), &values) == .success,
              let got = values as? [Any] else {
            return []
        }
        return got.compactMap { $0 as? String }.compactMap(normalizeLabel)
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
        remainingFragments: Int,
        visited: inout Int,
        maxVisited: Int
    ) -> [String] {
        guard remainingFragments > 0, visited < maxVisited else { return [] }
        var found: [String] = []
        let wanted = [kAXValueAttribute, kAXTitleAttribute, kAXDescriptionAttribute, kAXChildrenAttribute] as CFArray
        for child in children.prefix(12) {
            let budgetLeft = remainingFragments - found.count
            guard budgetLeft > 0, visited < maxVisited else { break }
            visited += 1
            var values: CFArray?
            guard AXUIElementCopyMultipleAttributeValues(child, wanted, AXCopyMultipleAttributeOptions(rawValue: 0), &values) == .success,
                  let got = values as? [Any], got.count == 4 else { continue }
            let text = [got[0] as? String, got[1] as? String, got[2] as? String]
                .compactMap(normalizeLabel)
                .first
            if let text {
                found.append(text)
            } else if depth < maxDepth, let deeper = got[3] as? [AXUIElement] {
                found += collectDescendantWords(
                    from: deeper,
                    depth: depth + 1,
                    maxDepth: maxDepth,
                    remainingFragments: budgetLeft,
                    visited: &visited,
                    maxVisited: maxVisited
                )
            }
        }
        return found
    }
}
