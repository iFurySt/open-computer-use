import CoreGraphics
import CoreMedia
import CoreVideo
import Foundation
import ScreenCaptureKit
import VideoToolbox

/// Wire packet kinds for streaming live H.264 frames from `agent_display`.
public enum AgentDisplayStreamPacketKind: UInt8, Sendable {
    case keepAlive = 0
    case parameterSets = 1
    case keyFrame = 2
    case deltaFrame = 3
    case dimensions = 4
}

/// Real-time hardware-accelerated H.264 encoder (`VideoToolbox`) tuned for live `agent_display`
/// observability: no B-frame reordering, keyframe at least every 2 seconds, inline SPS/PPS
/// before every keyframe so late-joining viewers decode immediately.
public final class AgentDisplayH264Encoder: @unchecked Sendable {
    private var session: VTCompressionSession?
    public let width: Int
    public let height: Int
    public let fps: Int
    public let bitrate: Int
    private let queue = DispatchQueue(label: "open-computer-use.agent-display.encode")

    /// `[u16 spsLength][sps][u16 ppsLength][pps]` emitted before every keyframe.
    public var onParameterSets: ((Data) -> Void)?
    /// One AVCC access unit (4-byte NAL length prefixes) and whether it is a keyframe.
    public var onFrame: ((Data, Bool) -> Void)?

    public init(width: Int, height: Int, fps: Int = 30, bitrate: Int = 2_500_000) {
        self.width = width
        self.height = height
        self.fps = max(1, fps)
        self.bitrate = max(200_000, bitrate)
    }

    @discardableResult
    public func start() -> Bool {
        var created: VTCompressionSession?
        let spec = [kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: kCFBooleanTrue] as CFDictionary
        let status = VTCompressionSessionCreate(
            allocator: nil,
            width: Int32(width),
            height: Int32(height),
            codecType: kCMVideoCodecType_H264,
            encoderSpecification: spec,
            imageBufferAttributes: nil,
            compressedDataAllocator: nil,
            outputCallback: nil,
            refcon: nil,
            compressionSessionOut: &created
        )
        guard status == noErr, let session = created else {
            return false
        }
        let properties: [CFString: Any] = [
            kVTCompressionPropertyKey_RealTime: true,
            kVTCompressionPropertyKey_ProfileLevel: kVTProfileLevel_H264_Main_AutoLevel,
            kVTCompressionPropertyKey_AllowFrameReordering: false,
            kVTCompressionPropertyKey_MaxKeyFrameInterval: fps * 2,
            kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration: 2,
            kVTCompressionPropertyKey_AverageBitRate: bitrate,
            kVTCompressionPropertyKey_DataRateLimits: [bitrate / 8, 1],
            kVTCompressionPropertyKey_ExpectedFrameRate: fps,
            kVTCompressionPropertyKey_H264EntropyMode: kVTH264EntropyMode_CABAC,
            kVTCompressionPropertyKey_PrioritizeEncodingSpeedOverQuality: true,
        ]
        for (key, value) in properties {
            _ = VTSessionSetProperty(session, key: key, value: value as CFTypeRef)
        }
        VTCompressionSessionPrepareToEncodeFrames(session)
        self.session = session
        return true
    }

    public func encode(_ pixels: CVPixelBuffer, at time: CMTime, forceKeyframe: Bool = false) {
        queue.async { [weak self] in
            guard let self, let session = self.session else { return }
            let options: CFDictionary? = forceKeyframe ? [kVTEncodeFrameOptionKey_ForceKeyFrame: kCFBooleanTrue] as CFDictionary : nil
            VTCompressionSessionEncodeFrame(
                session,
                imageBuffer: pixels,
                presentationTimeStamp: time,
                duration: .invalid,
                frameProperties: options,
                infoFlagsOut: nil
            ) { [weak self] status, _, sample in
                guard status == noErr, let sample, CMSampleBufferDataIsReady(sample) else { return }
                self?.deliver(sample)
            }
        }
    }

    public func finish() {
        queue.sync {
            guard let session else { return }
            VTCompressionSessionCompleteFrames(session, untilPresentationTimeStamp: .invalid)
            VTCompressionSessionInvalidate(session)
            self.session = nil
        }
    }

    private func deliver(_ sample: CMSampleBuffer) {
        guard let block = CMSampleBufferGetDataBuffer(sample) else { return }
        let notSync = (CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[CFString: Any]])?
            .first?[kCMSampleAttachmentKey_NotSync] as? Bool ?? false
        let keyframe = !notSync
        if keyframe, let format = CMSampleBufferGetFormatDescription(sample), let sets = Self.parameterSets(of: format) {
            onParameterSets?(sets)
        }
        let length = CMBlockBufferGetDataLength(block)
        var data = Data(count: length)
        let copied = data.withUnsafeMutableBytes { ptr in
            CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: length, destination: ptr.baseAddress!)
        }
        guard copied == noErr else { return }
        onFrame?(data, keyframe)
    }

    public static func parameterSets(of format: CMFormatDescription) -> Data? {
        var count = 0
        guard CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
            format,
            parameterSetIndex: 0,
            parameterSetPointerOut: nil,
            parameterSetSizeOut: nil,
            parameterSetCountOut: &count,
            nalUnitHeaderLengthOut: nil
        ) == noErr, count >= 2 else {
            return nil
        }
        var out = Data()
        for index in 0..<2 {
            var pointer: UnsafePointer<UInt8>?
            var size = 0
            guard CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
                format,
                parameterSetIndex: index,
                parameterSetPointerOut: &pointer,
                parameterSetSizeOut: &size,
                parameterSetCountOut: nil,
                nalUnitHeaderLengthOut: nil
            ) == noErr, let pointer else {
                return nil
            }
            out.append(UInt8((size >> 8) & 0xFF))
            out.append(UInt8(size & 0xFF))
            out.append(pointer, count: size)
        }
        return out
    }

    /// Frames a packet as `[u32 big-endian length][u8 kind][payload]`.
    public static func framePacket(kind: AgentDisplayStreamPacketKind, payload: Data = Data()) -> Data {
        var out = Data(capacity: 5 + payload.count)
        var len = UInt32(1 + payload.count).bigEndian
        withUnsafeBytes(of: &len) { out.append(contentsOf: $0) }
        out.append(kind.rawValue)
        out.append(payload)
        return out
    }
}

/// Zero-copy `SCStream` display capture feeding NV12 frames directly into `AgentDisplayH264Encoder`,
/// skipping idle frames so still screens consume near-zero CPU and bandwidth.
public final class AgentDisplayLiveCapture: NSObject, SCStreamOutput, SCStreamDelegate, @unchecked Sendable {
    private var stream: SCStream?
    private let queue = DispatchQueue(label: "open-computer-use.agent-display.capture")
    public var onFrame: ((CVPixelBuffer, CMTime) -> Void)?
    public var onStopped: ((Error) -> Void)?

    public func start(displayID: CGDirectDisplayID, width: Int, height: Int, fps: Int = 30) async throws {
        let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
        guard let display = content.displays.first(where: { $0.displayID == displayID }) else {
            throw ComputerUseError.stateUnavailable("Display \(displayID) is not capturable")
        }
        let config = SCStreamConfiguration()
        config.width = width
        config.height = height
        config.minimumFrameInterval = CMTime(value: 1, timescale: CMTimeScale(max(1, fps)))
        config.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarFullRange
        config.showsCursor = true
        config.queueDepth = 5

        let stream = SCStream(filter: SCContentFilter(display: display, excludingWindows: []), configuration: config, delegate: self)
        try stream.addStreamOutput(self, type: .screen, sampleHandlerQueue: queue)
        try await stream.startCapture()
        self.stream = stream
    }

    public func stop() async {
        try? await stream?.stopCapture()
        stream = nil
    }

    public func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        guard type == .screen, sampleBuffer.isValid,
              let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[SCStreamFrameInfo: Any]],
              let status = attachments.first?[.status] as? Int, status == SCFrameStatus.complete.rawValue,
              let pixels = CMSampleBufferGetImageBuffer(sampleBuffer) else {
            return
        }
        onFrame?(pixels, CMSampleBufferGetPresentationTimeStamp(sampleBuffer))
    }

    public func stream(_ stream: SCStream, didStopWithError error: Error) {
        self.stream = nil
        onStopped?(error)
    }
}
