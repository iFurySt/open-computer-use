import XCTest
@testable import OpenComputerUse
import OpenComputerUseKit

final class SleepPreventionTests: XCTestCase {
    func testKeepAwakeStaysInCLI() throws {
        let command = try parseOpenComputerUseCLI(arguments: ["keep-awake"])
        XCTAssertEqual(command, .keepAwake(seconds: nil))
        XCTAssertFalse(shouldUseMacOSAppAgentProxy(
            command: command, proxyDisabled: false, appBundleAvailable: true,
            runningFromLaunchServicesAppInstance: false
        ))
        XCTAssertEqual(try parseOpenComputerUseCLI(arguments: ["keep-awake", "--seconds", "60"]), .keepAwake(seconds: 60))
        XCTAssertEqual(try parseOpenComputerUseCLI(arguments: ["keep-awake", "-h"]), .help(command: "keep-awake"))
        for args in [["--seconds"], ["--seconds", "0"], ["--seconds", "-1"], ["--seconds", "1.5"],
                     ["--seconds", "4294967296"], ["--seconds", "1", "extra"], ["--other"]] {
            XCTAssertThrowsError(try parseOpenComputerUseCLI(arguments: ["keep-awake"] + args))
        }
    }

    func testMCPConfigAndEnvironmentPrecedence() throws {
        let file = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: file) }
        var env = ["OPEN_COMPUTER_USE_CONFIG_FILE": file.path]
        XCTAssertFalse(SleepPrevention.mcpSettings(env).idle)
        for text in ["broken", "{}", #"{"power":{"keepAwake":1}}"#, #"{"power":{"keepAwake":"true"}}"#] {
            try Data(text.utf8).write(to: file)
            XCTAssertFalse(SleepPrevention.mcpSettings(env).idle)
        }
        try Data(#"{"power":{"keepAwake":true},"image":{"format":"jpg"}}"#.utf8).write(to: file)
        XCTAssertTrue(SleepPrevention.mcpSettings(env).idle)
        for (raw, expected) in [("0", false), ("false", false), ("invalid", true)] {
            env["OPEN_COMPUTER_USE_KEEP_AWAKE"] = raw
            XCTAssertEqual(SleepPrevention.mcpSettings(env).idle, expected)
        }
        try Data(#"{"power":{"keepAwake":false}}"#.utf8).write(to: file)
        env["OPEN_COMPUTER_USE_KEEP_AWAKE"] = "true"
        XCTAssertTrue(SleepPrevention.mcpSettings(env).idle)
    }

    func testOptInAndFailure() throws {
        let enabled = ["OPEN_COMPUTER_USE_KEEP_AWAKE": "1", "OPEN_COMPUTER_USE_CONFIG_FILE": "relative"]
        let acquire = { () throws -> SleepPrevention in
            throw ComputerUseError.stateUnavailable("denied")
        }
        XCTAssertNil(try SleepPrevention.acquireIfRequested(.mcp, environment: ["OPEN_COMPUTER_USE_CONFIG_FILE": "relative"], acquire: acquire))
        XCTAssertNil(try SleepPrevention.acquireIfRequested(.doctor(), environment: enabled, acquire: acquire))
        XCTAssertThrowsError(try SleepPrevention.acquireIfRequested(.mcp, environment: enabled, acquire: acquire))
        XCTAssertThrowsError(try SleepPrevention.acquireIfRequested(.keepAwake(seconds: nil), environment: [:], acquire: acquire))
    }
}

extension SleepPreventionTests {
    func testLidFlagsAreExplicitAndComposeWithTimeout() throws {
        for args in [["--prevent-lid-sleep", "--seconds", "2"], ["--seconds", "2", "--prevent-lid-sleep"]] {
            XCTAssertEqual(try parseOpenComputerUseCLI(arguments: ["keep-awake"] + args),
                           .keepAwake(seconds: 2, preventLidSleep: true))
        }
        for args in [["--prevent-lid-sleep", "--prevent-lid-sleep"], ["--seconds", "1", "--seconds", "2"]] {
            XCTAssertThrowsError(try parseOpenComputerUseCLI(arguments: ["keep-awake"] + args))
        }
    }

    func testLidSettingsAndPartialFailure() throws {
        let file = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: file) }
        var env = ["OPEN_COMPUTER_USE_CONFIG_FILE": file.path]
        XCTAssertFalse(SleepPrevention.mcpSettings(env).lid)
        try Data(#"{"power":{"keepAwake":true,"preventLidSleep":1}}"#.utf8).write(to: file)
        XCTAssertFalse(SleepPrevention.mcpSettings(env).lid)
        XCTAssertTrue(SleepPrevention.mcpSettings(env).idle)
        try Data(#"{"power":{"keepAwake":"bad","preventLidSleep":true}}"#.utf8).write(to: file)
        var events = [String]()
        let idle = { events.append("idle"); return SleepPrevention { events.append("idle end") } }
        let lid = { events.append("lid"); return SleepPrevention { events.append("lid end") } }
        try SleepPrevention.acquireIfRequested(.mcp, environment: env, acquire: idle, acquireLid: lid)?.release()
        XCTAssertEqual(events, ["lid", "lid end"])
        env["OPEN_COMPUTER_USE_PREVENT_LID_SLEEP"] = "0"
        XCTAssertNil(try SleepPrevention.acquireIfRequested(.mcp, environment: env, acquire: idle, acquireLid: lid))
        env["OPEN_COMPUTER_USE_PREVENT_LID_SLEEP"] = "1"
        env["OPEN_COMPUTER_USE_KEEP_AWAKE"] = "1"
        events.removeAll()
        XCTAssertThrowsError(try SleepPrevention.acquireIfRequested(.mcp, environment: env, acquire: idle,
            acquireLid: { throw MacLidSwitch.failure("denied") }))
        XCTAssertEqual(events, ["idle", "idle end"])
        events.removeAll()
        try SleepPrevention.acquireIfRequested(.mcp, environment: env, acquire: idle, acquireLid: lid)?.release()
        XCTAssertEqual(events, ["idle", "lid", "lid end", "idle end"])
    }

    func testOnlyFirstAndLastHolderToggleSharedState() throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        var changes = [Bool]()
        let first = try LidSleepLease(directory: directory) { changes.append($0) }
        let second = try LidSleepLease(directory: directory) { changes.append($0) }
        let rejected = try LidSleepLease(directory: directory) { _ in throw MacLidSwitch.failure("conflict") }
        XCTAssertThrowsError(try rejected.hold { XCTFail("admitted a conflicting session") })
        try first.hold {
            do { try second.hold { XCTAssertEqual(changes, [true]) } }
            catch { XCTFail("failed to join: \(error)") }
            XCTAssertEqual(changes, [true])
        }
        XCTAssertEqual(changes, [true, false])
        try second.hold {}
        XCTAssertEqual(changes, [true, false, true, false])
    }
}
