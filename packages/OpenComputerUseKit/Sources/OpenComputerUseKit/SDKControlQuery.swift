import Foundation

private struct ControlMatch {
    let role: String?
    let name: String?
    let value: String?
    let action: String?

    init(_ fields: [String: Any]) throws {
        let allowed: Set<String> = ["role", "name", "value", "action"]
        guard Set(fields.keys).isSubset(of: allowed), let strings = fields as? [String: String] else {
            throw SDKControlQuery.invalid
        }
        role = strings["role"]
        name = strings["name"]
        value = strings["value"]
        action = strings["action"]
        if let action, !["click", "performSecondaryAction", "scroll", "drag", "typeText", "pressKey", "setValue", "selectText"].contains(action) {
            throw SDKControlQuery.invalid
        }
    }

    func matches(_ record: ElementRecord) -> Bool {
        // Match JS exact equality, including composed vs decomposed Unicode.
        if let role, !role.utf8.elementsEqual(record.sdkRole.utf8) { return false }
        if let name, !name.utf8.elementsEqual((record.name ?? "").utf8) { return false }
        if let value, record.value?.utf8.elementsEqual(value.utf8) != true { return false }
        if let action, !record.sdkActions.contains(action) { return false }
        return true
    }
}

struct SDKControlQuery {
    static let invalid = SDKDomainError("INVALID_ARGUMENT", "Invalid bounded control query")
    let appSessionID: String
    let windowID: String
    let observation: [String: Any]
    let limit: Int
    let cursor: [String: String]?
    let signature: Data
    private let target: ControlMatch
    private let ancestor: ControlMatch?
    private let descendant: ControlMatch?

    init(_ params: [String: Any]) throws {
        var options = params
        guard var fields = options.removeValue(forKey: "selector") as? [String: Any], !fields.isEmpty,
              let session = params["appSessionId"] as? String, !session.isEmpty,
              let window = params["windowId"] as? String else { throw Self.invalid }
        appSessionID = session
        windowID = window
        func relation(_ key: String) throws -> ControlMatch? {
            guard let value = fields.removeValue(forKey: key) else { return nil }
            guard let filter = value as? [String: Any], !filter.isEmpty else { throw Self.invalid }
            return try ControlMatch(filter)
        }
        ancestor = try relation("hasAncestor")
        descendant = try relation("hasDescendant")
        target = try ControlMatch(fields)
        if let raw = options.removeValue(forKey: "cursor") {
            guard let pair = raw as? [String: String], Set(pair.keys) == ["snapshotId", "token"],
                  pair.values.allSatisfy({ !$0.isEmpty }) else { throw Self.invalid }
            cursor = pair
        } else { cursor = nil }
        limit = try sdkPositiveInteger(options.removeValue(forKey: "limit"), fallback: 20)
        guard limit <= 100, Set(options.keys).isSubset(of: ["appSessionId", "windowId", "maxTreeNodes", "maxTreeDepth", "textLimit"]),
              try sdkPositiveInteger(options["maxTreeNodes"], fallback: 1) <= 5000,
              try sdkPositiveInteger(options["maxTreeDepth"], fallback: 1) <= 256 else { throw Self.invalid }
        options["activation"] = "never"
        options["includeScreenshot"] = false
        _ = try SDKObservationOptions(options)
        observation = options
        signature = try JSONSerialization.data(withJSONObject: params.filter { $0.key != "cursor" }, options: .sortedKeys)
    }

    // TreeRenderer assigns each parent its index before visiting children.
    func select(_ records: [Int: ElementRecord], cancellation: SDKCancellation) throws -> [ElementRecord] {
        let order = records.keys.sorted()
        var above = Set<Int>()
        var below = Set<Int>()
        for id in order {
            if cancellation.isCancelled { throw SDKDomainError("CANCELLED", "Control lookup cancelled") }
            guard let parent = records[id]?.parentIndex else { continue }
            guard parent < id, let owner = records[parent] else {
                throw SDKDomainError("TARGET_UNAVAILABLE", "Incomplete control hierarchy")
            }
            if let ancestor, above.contains(parent) || ancestor.matches(owner) { above.insert(id) }
        }
        if let descendant {
            for id in order.reversed() {
                if cancellation.isCancelled { throw SDKDomainError("CANCELLED", "Control lookup cancelled") }
                guard let record = records[id], let parent = record.parentIndex else { continue }
                if below.contains(id) || descendant.matches(record) { below.insert(parent) }
            }
        }
        return try order.compactMap { id in
            if cancellation.isCancelled { throw SDKDomainError("CANCELLED", "Control lookup cancelled") }
            guard ancestor == nil || above.contains(id), descendant == nil || below.contains(id),
                  let record = records[id], target.matches(record) else { return nil }
            return record
        }
    }
}

/// Retain only one bounded result per current snapshot. Continuations never read new control values.
final class SDKControlPages {
    private let signature: Data
    private let rows: [(element: [String: Any], bytes: Int)]
    private let inspected: Int
    private let count: Int
    private let incomplete: [String]
    private var offset = 0
    private var token: String?
    private static let pageBytes = 64 * 1024

    init(query: SDKControlQuery, records: [Int: ElementRecord], truncation: Set<String>, cancellation: SDKCancellation) throws {
        signature = query.signature
        inspected = records.count
        let matches = try query.select(records, cancellation: cancellation)
        count = matches.count
        var retained: [([String: Any], Int)] = []
        var bytes = 0
        var reasons = truncation
        for match in matches {
            if cancellation.isCancelled { throw SDKDomainError("CANCELLED", "Control lookup cancelled") }
            let element = match.sdkElement(scale: CGSize(width: 1, height: 1))
            let size = try JSONSerialization.data(withJSONObject: element).count + 1
            guard size < Self.pageBytes, bytes + size <= 1024 * 1024 else {
                reasons.insert("bytes")
                break
            }
            bytes += size
            retained.append((element, size))
        }
        rows = retained
        incomplete = reasons.sorted()
    }

    var uniqueID: String? {
        guard incomplete.isEmpty, count == 1 else { return nil }
        return rows.first?.element["id"] as? String
    }

    func page(_ query: SDKControlQuery, snapshotID: String) throws -> [String: Any] {
        if let cursor = query.cursor {
            guard cursor["snapshotId"] == snapshotID, cursor["token"] == token, signature == query.signature else {
                throw SDKDomainError("STALE_SNAPSHOT", "Cursor expired or query changed")
            }
        } else if offset != 0 {
            throw SDKDomainError("STALE_SNAPSHOT", "Expected a continuation cursor")
        }
        var matches: [[String: Any]] = []
        var bytes = 1
        while offset < rows.count, matches.count < query.limit, bytes + rows[offset].bytes <= Self.pageBytes {
            bytes += rows[offset].bytes
            matches.append(rows[offset].element)
            offset += 1
        }
        var result: [String: Any] = [
            "appSessionId": query.appSessionID, "windowId": query.windowID, "snapshotId": snapshotID,
            "inspected": inspected, "matchCount": count, "matches": matches, "incomplete": incomplete
        ]
        token = offset < rows.count ? UUID().uuidString : nil
        if let token { result["nextCursor"] = ["snapshotId": snapshotID, "token": token] }
        return result
    }
}
