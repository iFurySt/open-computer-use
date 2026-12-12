import Foundation
import IOKit.pwr_mgt
import OpenComputerUseKit

struct SleepPrevention {
    let release: () -> Void

    static func acquireIfRequested(
        _ command: OpenComputerUseCLICommand,
        environment: [String: String],
        acquire: () throws -> Self = acquireSystemAssertion,
        acquireLid: () throws -> Self = LidSleepGuard.start
    ) throws -> Self? {
        let idle: Bool, lid: Bool
        switch command {
        case let .keepAwake(_, requested):
            idle = true
            lid = requested
        case .mcp:
            (idle, lid) = mcpSettings(environment)
        default: return nil
        }
        let assertion = try idle ? acquire() : nil
        guard lid else { return assertion }
        do {
            let guardProcess = try acquireLid()
            return Self {
                guardProcess.release()
                assertion?.release()
            }
        } catch {
            assertion?.release()
            throw error
        }
    }

    static func mcpSettings(_ environment: [String: String]) -> (idle: Bool, lid: Bool) {
        var power: [String: Any] = [:]
        if let url = try? OCUConfiguration.fileURL(environment: environment),
           let data = try? Data(contentsOf: url),
           let root = try? JSONSerialization.jsonObject(with: data) as? [String: Any] {
            power = root["power"] as? [String: Any] ?? [:]
        }
        func enabled(_ field: String, _ key: String) -> Bool {
            switch environment[key] {
            case "1", "true": return true
            case "0", "false": return false
            default:
                guard let value = power[field] as? NSNumber, CFGetTypeID(value) == CFBooleanGetTypeID() else { return false }
                return value.boolValue
            }
        }
        return (enabled("keepAwake", "OPEN_COMPUTER_USE_KEEP_AWAKE"),
                enabled("preventLidSleep", "OPEN_COMPUTER_USE_PREVENT_LID_SLEEP"))
    }

    private static func acquireSystemAssertion() throws -> Self {
        var id = IOPMAssertionID(0)
        let result = IOPMAssertionCreateWithName(
            kIOPMAssertionTypePreventUserIdleSystemSleep as CFString,
            IOPMAssertionLevel(kIOPMAssertionLevelOn),
            "Open Computer Use keep-awake" as CFString, &id
        )
        guard result == kIOReturnSuccess else {
            throw ComputerUseError.stateUnavailable("Cannot prevent idle system sleep (IOKit error \(result))")
        }
        return Self { _ = IOPMAssertionRelease(id) }
    }
}
