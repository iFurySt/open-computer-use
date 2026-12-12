import Darwin
import Foundation
import IOKit.pwr_mgt
import OpenComputerUseKit

// Unlike an IOPM assertion, this selector changes a shared powerd bit. The
// kernel doesn't undo it when the IOService connection (or its process) exits.
enum MacLidSwitch {
    static func setPrevention(_ enabled: Bool) throws {
        let root = IOServiceGetMatchingService(kIOMainPortDefault, IOServiceMatching("IOPMrootDomain"))
        guard root != IO_OBJECT_NULL else { throw failure("IOPMrootDomain unavailable") }
        defer { IOObjectRelease(root) }

        if enabled {
            func flag(_ name: String) -> Bool? {
                IORegistryEntryCreateCFProperty(root, name as CFString, kCFAllocatorDefault, 0)?
                    .takeRetainedValue() as? Bool
            }
            guard flag("AppleClamshellState") == false else {
                throw failure("requires a Mac laptop with the lid open")
            }
            guard flag("AppleClamshellCausesSleep") == true, flag("SleepDisabled") != true else {
                throw failure("lid sleep is already disabled or controlled by another policy")
            }
            guard try !amphetamineActive() else {
                throw failure("end the active Amphetamine session before requesting lid protection")
            }
        }

        var connection: io_connect_t = 0
        let status = IOServiceOpen(root, mach_task_self_, 0, &connection)
        guard status == KERN_SUCCESS else { throw failure("IOServiceOpen returned \(status)") }
        defer { IOServiceClose(connection) }
        var input: UInt64 = enabled ? 1 : 0
        var count: UInt32 = 0
        let result = IOConnectCallScalarMethod(connection, UInt32(kPMSetClamshellSleepState), &input, 1, nil, &count)
        guard result == KERN_SUCCESS else { throw failure("kPMSetClamshellSleepState returned \(result)") }
    }

    private static func amphetamineActive() throws -> Bool {
        var raw: Unmanaged<CFDictionary>?
        guard IOPMCopyAssertionsByProcess(&raw) == kIOReturnSuccess, let raw else {
            throw failure("cannot check for competing power assertions")
        }
        let assertions = raw.takeRetainedValue() as NSDictionary
        return assertions.allValues.contains { value in
            guard let rows = value as? [[String: Any]] else { return false }
            return rows.contains { ($0[kIOPMAssertionNameKey] as? String)?.hasPrefix("Amphetamine") == true }
        }
    }

    static func failure(_ reason: String) -> ComputerUseError {
        .stateUnavailable("macOS lid sleep control: \(reason)")
    }
}

// Serialize first/last transitions. Each holder has its own shared file lock,
// so the kernel removes dead members without stale PIDs or reference counts.
final class LidSleepLease {
    private let gate: Int32
    private let members: Int32
    private let apply: (Bool) throws -> Void

    init(directory: URL, apply: @escaping (Bool) throws -> Void) throws {
        func openLock(_ name: String) throws -> Int32 {
            let fd = open(directory.appendingPathComponent(name).path, O_CREAT | O_RDWR | O_NOFOLLOW | O_CLOEXEC | O_NONBLOCK, 0o600)
            guard fd >= 0 else { throw MacLidSwitch.failure("cannot open coordination file") }
            var info = stat()
            guard fstat(fd, &info) == 0, info.st_uid == geteuid(), info.st_nlink == 1,
                  info.st_mode & S_IFMT == S_IFREG, info.st_mode & 0o077 == 0 else {
                close(fd)
                throw MacLidSwitch.failure("unsafe coordination file")
            }
            return fd
        }
        self.apply = apply
        gate = try openLock("lid.gate")
        do { members = try openLock("lid.members") }
        catch { close(gate); throw error }
    }

    deinit { close(members); close(gate) }

    private func serialized(_ body: () throws -> Void) throws {
        guard flock(gate, LOCK_EX) == 0 else { throw MacLidSwitch.failure("cannot serialize lid changes") }
        defer { flock(gate, LOCK_UN) }
        try body()
    }

    private func exclusive() throws -> Bool {
        if flock(members, LOCK_EX | LOCK_NB) == 0 { return true }
        guard errno == EWOULDBLOCK else { throw MacLidSwitch.failure("cannot inspect other holders") }
        return false
    }

    func hold(_ body: () -> Void) throws {
        try serialized {
            let first = try exclusive()
            guard flock(members, LOCK_SH) == 0 else { throw MacLidSwitch.failure("cannot join holders") }
            if first {
                do { try apply(true) }
                catch { flock(members, LOCK_UN); throw error }
            }
        }
        body()
        try restoreIfLast()
    }

    func restoreIfLast() throws {
        try serialized {
            flock(members, LOCK_UN)
            if try exclusive() {
                defer { flock(members, LOCK_UN) }
                try apply(false)
            }
        }
    }
}

// One short-lived child per CLI connection. EOF also covers SIGKILL of the
// client. No launch agent, elevated helper, persistent power policy or socket.
enum LidSleepGuard {
    static let argument = "--internal-lid-sleep-guard"

    private static func systemLease() throws -> LidSleepLease {
        let directory = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                                    appropriateFor: nil, create: true)
            .appendingPathComponent("OpenComputerUse/Power", isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true,
                                                attributes: [.posixPermissions: 0o700])
        return try LidSleepLease(directory: directory, apply: MacLidSwitch.setPrevention)
    }

    static func start() throws -> SleepPrevention {
        let child = Process()
        child.executableURL = Bundle.main.executableURL
        child.arguments = [argument, String(getpid())]
        let lifetime = Pipe(), ready = Pipe()
        child.standardInput = lifetime
        child.standardOutput = ready
        // If the guard itself crashes after confirming the request, the live
        // client can still restore the bit without disturbing another holder.
        let confirmed = DispatchSemaphore(value: 0)
        let finished = DispatchSemaphore(value: 0)
        child.terminationHandler = { process in
            defer { finished.signal() }
            guard process.terminationStatus != 0, confirmed.wait(timeout: .now() + 1) == .success else { return }
            do {
                try systemLease().restoreIfLast()
                FileHandle.standardError.write(Data("Lid guard stopped unexpectedly. Restart the client for lid protection.\n".utf8))
            } catch {
                FileHandle.standardError.write(Data("Lid guard recovery failed: \(error)\n".utf8))
            }
        }
        try child.run()
        let writer = lifetime.fileHandleForWriting
        let reader = ready.fileHandleForReading
        defer { try? reader.close() }
        var event = pollfd(fd: reader.fileDescriptor, events: Int16(POLLIN), revents: 0)
        guard poll(&event, 1, 5000) > 0, reader.readData(ofLength: 1) == Data([1]) else {
            try? writer.close()
            throw MacLidSwitch.failure("guard did not confirm lid protection")
        }
        confirmed.signal()
        return SleepPrevention {
            try? writer.close()
            if finished.wait(timeout: .now() + 5) != .success {
                FileHandle.standardError.write(Data("Lid guard cleanup is still pending.\n".utf8))
            }
        }
    }

    static func run(parent: pid_t) throws {
        guard parent > 1, parent == getppid(), isatty(STDIN_FILENO) == 0 else {
            throw MacLidSwitch.failure("invalid guard parent")
        }
        // Terminal signals should end the client. Keep the guard alive to restore.
        for sig in [SIGINT, SIGTERM, SIGHUP, SIGPIPE] { signal(sig, SIG_IGN) }
        let lease = try systemLease()
        try lease.hold {
            var byte: UInt8 = 1
            guard write(STDOUT_FILENO, &byte, 1) == 1 else { return }
            var event = pollfd(fd: STDIN_FILENO, events: Int16(POLLIN), revents: 0)
            while getppid() == parent {
                let result = poll(&event, 1, 5000)
                if result > 0 || (result < 0 && errno != EINTR) { break }
            }
        }
    }
}
