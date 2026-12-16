import AppKit
import Darwin
import Foundation

/// An inherited-pipe child of this executable. Closing stdin is the lifecycle
/// signal, including when the owner is killed without running cleanup code.
final class PrivateDesktopChild {
    let process = Process()
    let channel: SDKTransport
    private let input: FileHandle
    private let output: FileHandle
    private var disconnected = false

    init(command: String) throws {
        guard let current = Bundle.main.executableURL else { throw SDKProtocolError("Desktop executable unavailable") }
        // SwiftPM links this class into its test bundle beside OpenComputerUse.
        let executable = current.lastPathComponent == "OpenComputerUse" ? current
            : Bundle(for: PrivateDesktopChild.self).bundleURL.deletingLastPathComponent().appendingPathComponent("OpenComputerUse")
        guard FileManager.default.isExecutableFile(atPath: executable.path) else {
            throw SDKProtocolError("Build OpenComputerUse before using background desktop resources")
        }
        let requests = Pipe(), replies = Pipe()
        input = requests.fileHandleForWriting
        output = replies.fileHandleForReading
        for handle in [input, output] {
            let flags = fcntl(handle.fileDescriptor, F_GETFD)
            guard flags >= 0, fcntl(handle.fileDescriptor, F_SETFD, flags | FD_CLOEXEC) == 0 else {
                throw SDKProtocolError("Cannot isolate desktop resource pipes")
            }
        }
        channel = try SDKTransport(input: output, output: input)
        process.executableURL = executable
        process.arguments = [command]
        process.standardInput = requests
        process.standardOutput = replies
        process.standardError = FileHandle.standardError
        try process.run()
        try? requests.fileHandleForReading.close()
        try? replies.fileHandleForWriting.close()
    }

    func disconnect() {
        guard !disconnected else { return }
        disconnected = true
        channel.stop()
        try? input.close()
    }

    func finish(timeout: TimeInterval = 3) throws {
        disconnect()
        guard waitUntil(timeout: timeout, { !process.isRunning }) != nil, process.terminationStatus == 0 else {
            throw SDKProtocolError("Desktop resource process did not confirm exit")
        }
    }

    deinit {
        try? input.close()
        try? output.close()
    }
}
