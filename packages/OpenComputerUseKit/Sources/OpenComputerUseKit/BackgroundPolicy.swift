import Foundation

/// `OPEN_COMPUTER_USE_STRICT_BACKGROUND=1`: never activate or raise an app to
/// recover a window, and keep `agent_display` from taking a window off another
/// Space (restore could only return it to the user's current Space).
enum BackgroundPolicy {
    static let environmentKey = "OPEN_COMPUTER_USE_STRICT_BACKGROUND"

    static func isStrict(environment: [String: String] = OCUConfiguration.environment) -> Bool {
        environment[environmentKey] == "1"
    }
}
