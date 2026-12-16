import CoreGraphics
import Foundation

protocol SDKInputGapProviding: Sendable {
    var inputGap: SDKInputGap? { get }
    func inputTargetStatus(_ id: String) -> String?
}

struct SDKInputGap: Sendable {
    private let quiet: TimeInterval
    private let maxWait: TimeInterval
    private let sample: @Sendable () -> TimeInterval

    init(_ raw: Any, sample: @escaping @Sendable () -> TimeInterval = SDKInputGap.desktopAge) throws {
        let invalid = SDKDomainError("INVALID_ARGUMENT", "Expected quietMs (1-5000) and maxWaitMs (0-10000)")
        guard let options = raw as? [String: Any], Set(options.keys) == ["quietMs", "maxWaitMs"] else { throw invalid }
        func seconds(_ key: String, _ bounds: ClosedRange<Int>) throws -> TimeInterval {
            guard let number = options[key] as? NSNumber, CFGetTypeID(number) != CFBooleanGetTypeID(),
                  bounds.contains(number.intValue), number.doubleValue == Double(number.intValue) else { throw invalid }
            return number.doubleValue / 1000
        }
        quiet = try seconds("quietMs", 1...5000)
        maxWait = try seconds("maxWaitMs", 0...10000)
        self.sample = sample
    }

    private static func desktopAge() -> TimeInterval {
        // Quartz reports desktop activity, including some synthetic input. It cannot identify a window or actor.
        guard LockedUseSession.current().state == .unlocked,
              let anyEvent = CGEventType(rawValue: UInt32.max) else { return .nan }
        return CGEventSource.secondsSinceLastEventType(.hidSystemState, eventType: anyEvent)
    }

    static func protects(_ method: String, _ params: [String: Any]) -> Bool {
        switch method {
        case "act", "actWithDelivery", "perform", "performWithDelivery", "requestPermissions": return true
        case "resolveApp": return params["launch"] as? Bool != false
        case "getAppState":
            return params["activation"] as? String == "allow" || (params["windowPlacement"] as? String ?? "keep") != "keep"
        default: return false
        }
    }

    func delay(elapsed: TimeInterval) throws(SDKDomainError) -> TimeInterval? {
        let age = sample()
        guard age.isFinite, age >= 0 else {
            throw SDKDomainError("INPUT_ACTIVITY_UNKNOWN", "Cannot establish a desktop input gap")
        }
        // A late timer may only admit a gap that was already present at the deadline.
        if age >= quiet + max(0, elapsed - maxWait) { return nil }
        guard elapsed < maxWait else {
            throw SDKDomainError("USER_ACTIVE", "Recent desktop activity prevented dispatch")
        }
        return min(0.03, maxWait - elapsed, quiet - age)
    }

    func requireQuiet() throws {
        _ = try delay(elapsed: maxWait)
    }
}
