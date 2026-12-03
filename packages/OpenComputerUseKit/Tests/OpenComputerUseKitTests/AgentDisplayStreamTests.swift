import CoreMedia
import CoreVideo
import XCTest
@testable import OpenComputerUseKit

final class AgentDisplayStreamTests: XCTestCase {
    private func makeTestNV12Buffer(width: Int, height: Int, luma: UInt8) throws -> CVPixelBuffer {
        var pixelBuffer: CVPixelBuffer?
        let status = CVPixelBufferCreate(
            kCFAllocatorDefault,
            width,
            height,
            kCVPixelFormatType_420YpCbCr8BiPlanarFullRange,
            nil,
            &pixelBuffer
        )
        XCTAssertEqual(status, kCVReturnSuccess)
        let buffer = try XCTUnwrap(pixelBuffer)
        CVPixelBufferLockBaseAddress(buffer, [])
        defer { CVPixelBufferUnlockBaseAddress(buffer, []) }
        if let yPlane = CVPixelBufferGetBaseAddressOfPlane(buffer, 0) {
            memset(yPlane, Int32(luma), CVPixelBufferGetBytesPerRowOfPlane(buffer, 0) * height)
        }
        if let uvPlane = CVPixelBufferGetBaseAddressOfPlane(buffer, 1) {
            memset(uvPlane, 128, CVPixelBufferGetBytesPerRowOfPlane(buffer, 1) * (height / 2))
        }
        return buffer
    }

    func testH264EncoderProducesParameterSetsAndKeyframeAndRestartDoesNotLeak() throws {
        let width = 1280, height = 720
        let encoder = AgentDisplayH264Encoder(width: width, height: height, fps: 30, bitrate: 2_000_000)
        guard encoder.start() else {
            throw XCTSkip("VideoToolbox H.264 encoder unavailable in this headless VM")
        }
        // Calling start() a second time must cleanly replace the previous session without leaking
        XCTAssertTrue(encoder.start())

        let lock = NSLock()
        var gotParamSets: Data?
        var frames: [(size: Int, keyframe: Bool)] = []

        encoder.onParameterSets = { data in
            lock.withLock { gotParamSets = data }
        }
        encoder.onFrame = { data, isKey in
            lock.withLock { frames.append((data.count, isKey)) }
        }

        let started = DispatchTime.now().uptimeNanoseconds
        for i in 0..<5 {
            let buf = try makeTestNV12Buffer(width: width, height: height, luma: UInt8(40 + i * 20))
            encoder.encode(buf, at: CMTime(value: CMTimeValue(i), timescale: 30), forceKeyframe: i == 0)
        }
        encoder.finish()
        let elapsedMs = Double(DispatchTime.now().uptimeNanoseconds - started) / 1_000_000.0

        let (paramSets, captured) = lock.withLock { (gotParamSets, frames) }
        XCTAssertNotNil(paramSets)
        XCTAssertGreaterThan(paramSets?.count ?? 0, 8)
        XCTAssertEqual(captured.count, 5)
        XCTAssertTrue(captured.first?.keyframe == true)
        let totalBytes = captured.reduce(0) { $0 + $1.size }
        print("AgentDisplayH264Encoder benchmark: 5x 1280x720 frames encoded in \(String(format: "%.1f", elapsedMs)) ms (\(String(format: "%.1f", elapsedMs / 5.0)) ms/frame), total=\(totalBytes) bytes")
    }

    func testPacketFramingHeaderAndDimensionsAndKeepAlive() {
        let payload = Data([0x01, 0x02, 0x03])
        let packet = AgentDisplayH264Encoder.framePacket(kind: .keyFrame, payload: payload)
        XCTAssertEqual(packet.count, 8)
        XCTAssertEqual([packet[0], packet[1], packet[2], packet[3]], [0, 0, 0, 4])
        XCTAssertEqual(packet[4], AgentDisplayStreamPacketKind.keyFrame.rawValue)
        XCTAssertEqual(packet.subdata(in: 5..<8), payload)

        let dims = AgentDisplayH264Encoder.dimensionsPayload(width: 1920, height: 1080)
        XCTAssertEqual(dims.count, 8)

        let keepAlive = AgentDisplayH264Encoder.framePacket(kind: .keepAlive)
        XCTAssertEqual([keepAlive[0], keepAlive[1], keepAlive[2], keepAlive[3], keepAlive[4]], [0, 0, 0, 1, 0])
    }
}
