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

/// Real-time H.264 encoder (`VideoToolbox`) tuned for live `agent_display` observability:
/// no B-frame reordering, keyframe at least every 2 seconds, inline SPS/PPS before every
/// keyframe so late-joining viewers decode immediately, and automatic software fallback
/// on headless macOS VMs without hardware encoders.
public final class AgentDisplayH264Encoder: @unchecked Sendable {
    private var session: VTCompressionSession?
    public let width: Int
    public let height: Int
    public let fps: Int
    public let bitrate: Int
    private let queue = DispatchQueue(label: "open-computer-use.agent-display.encode")
    private let callbackLock = NSLock()
    private var _onParameterSets: ((Data) -> Void)?
    private var _onFrame: ((Data, Bool) -> Void)?

    /// `[u16 spsLength][sps][u16 ppsLength][pps]...` emitted before every keyframe.
    public var onParameterSets: ((Data) -> Void)? {
        get { callbackLock.withLock { _onParameterSets } }
        set { callbackLock.withLock { _onParameterSets = newValue } }
    }

    /// One AVCC access unit (4-byte NAL length prefixes) and whether it is a keyframe.
    public var onFrame: ((Data, Bool) -> Void)? {
        get { callbackLock.withLock { _onFrame } }
        set { callbackLock.withLock { _onFrame = newValue } }
    }

    public init(width: Int, height: Int, fps: Int = 30, bitrate: Int = 2_500_000) {
        self.width = max(2, width)
        self.height = max(2, height)
        self.fps = max(1, fps)
        self.bitrate = max(200_000, bitrate)
    }

    deinit {
        if let session {
            VTCompressionSessionInvalidate(session)
        }
    }

    @discardableResult
    public func start(preferHardware: Bool = true) -> Bool {
        queue.sync {
            if let existing = self.session {
                VTCompressionSessionInvalidate(existing)
                self.session = nil
            }
            var created: VTCompressionSession?
            let spec: CFDictionary? = preferHardware
                ? [kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: kCFBooleanTrue] as CFDictionary
                : nil
            var status = VTCompressionSessionCreate(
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
            // Fallback to software encoder on headless CI VMs lacking hardware H.264
            if (status != noErr || created == nil), preferHardware {
                status = VTCompressionSessionCreate(
                    allocator: nil,
                    width: Int32(width),
                    height: Int32(height),
                    codecType: kCMVideoCodecType_H264,
                    encoderSpecification: nil,
                    imageBufferAttributes: nil,
                    compressedDataAllocator: nil,
                    outputCallback: nil,
                    refcon: nil,
                    compressionSessionOut: &created
                )
            }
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
        let length = CMBlockBufferGetDataLength(block)
        guard length > 0 else { return }

        let notSync = (CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[CFString: Any]])?
            .first?[kCMSampleAttachmentKey_NotSync] as? Bool ?? false
        let keyframe = !notSync

        let (paramHandler, frameHandler) = callbackLock.withLock { (_onParameterSets, _onFrame) }
        if keyframe, let format = CMSampleBufferGetFormatDescription(sample), let sets = Self.parameterSets(of: format) {
            paramHandler?(sets)
        }
        var data = Data(count: length)
        let copied: OSStatus = data.withUnsafeMutableBytes { ptr in
            guard let baseAddress = ptr.baseAddress else { return kCMBlockBufferBadLengthParameterErr }
            return CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: length, destination: baseAddress)
        }
        guard copied == noErr else { return }
        frameHandler?(data, keyframe)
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
        for index in 0..<count {
            var pointer: UnsafePointer<UInt8>?
            var size = 0
            guard CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
                format,
                parameterSetIndex: index,
                parameterSetPointerOut: &pointer,
                parameterSetSizeOut: &size,
                parameterSetCountOut: nil,
                nalUnitHeaderLengthOut: nil
            ) == noErr, let pointer, size > 0, size <= Int(UInt16.max) else {
                return nil
            }
            out.append(UInt8((size >> 8) & 0xFF))
            out.append(UInt8(size & 0xFF))
            out.append(pointer, count: size)
        }
        return out
    }

    /// Encodes `[u32 width][u32 height]` big-endian for `.dimensions` packets.
    public static func dimensionsPayload(width: Int, height: Int) -> Data {
        var out = Data(capacity: 8)
        var w = UInt32(max(0, width)).bigEndian
        var h = UInt32(max(0, height)).bigEndian
        withUnsafeBytes(of: &w) { out.append(contentsOf: $0) }
        withUnsafeBytes(of: &h) { out.append(contentsOf: $0) }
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
    private let stateLock = NSLock()
    private var stream: SCStream?
    private let queue = DispatchQueue(label: "open-computer-use.agent-display.capture")
    private var _onFrame: ((CVPixelBuffer, CMTime) -> Void)?
    private var _onStopped: ((Error) -> Void)?

    public var onFrame: ((CVPixelBuffer, CMTime) -> Void)? {
        get { stateLock.withLock { _onFrame } }
        set { stateLock.withLock { _onFrame = newValue } }
    }

    public var onStopped: ((Error) -> Void)? {
        get { stateLock.withLock { _onStopped } }
        set { stateLock.withLock { _onStopped = newValue } }
    }

    public func start(displayID: CGDirectDisplayID, width: Int, height: Int, fps: Int = 30) async throws {
        await stop()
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

        let newStream = SCStream(filter: SCContentFilter(display: display, excludingWindows: []), configuration: config, delegate: self)
        try newStream.addStreamOutput(self, type: .screen, sampleHandlerQueue: queue)
        try await newStream.startCapture()
        stateLock.withLock { self.stream = newStream }
    }

    public func stop() async {
        let active = stateLock.withLock { () -> SCStream? in
            let current = self.stream
            self.stream = nil
            return current
        }
        try? await active?.stopCapture()
    }

    public func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        guard type == .screen, sampleBuffer.isValid,
              let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[SCStreamFrameInfo: Any]],
              let status = attachments.first?[.status] as? Int, status == SCFrameStatus.complete.rawValue,
              let pixels = CMSampleBufferGetImageBuffer(sampleBuffer) else {
            return
        }
        let handler = stateLock.withLock { _onFrame }
        handler?(pixels, CMSampleBufferGetPresentationTimeStamp(sampleBuffer))
    }

    public func stream(_ stream: SCStream, didStopWithError error: Error) {
        let handler = stateLock.withLock { () -> ((Error) -> Void)? in
            self.stream = nil
            return _onStopped
        }
        handler?(error)
    }
}

/// End-to-end live streaming session binding `AgentDisplayLiveCapture` to `AgentDisplayH264Encoder`
/// and emitting length-prefixed wire packets (`.dimensions`, `.parameterSets`, `.keyFrame`, `.deltaFrame`, `.keepAlive`).
public final class AgentDisplayStreamSession: @unchecked Sendable {
    public let capture = AgentDisplayLiveCapture()
    public let encoder: AgentDisplayH264Encoder
    private let onPacket: @Sendable (Data) -> Void

    public init(width: Int, height: Int, fps: Int = 30, bitrate: Int = 2_500_000, onPacket: @escaping @Sendable (Data) -> Void) {
        self.encoder = AgentDisplayH264Encoder(width: width, height: height, fps: fps, bitrate: bitrate)
        self.onPacket = onPacket
        self.encoder.onParameterSets = { sets in
            onPacket(AgentDisplayH264Encoder.framePacket(kind: .parameterSets, payload: sets))
        }
        self.encoder.onFrame = { frame, isKey in
            onPacket(AgentDisplayH264Encoder.framePacket(kind: isKey ? .keyFrame : .deltaFrame, payload: frame))
        }
        self.capture.onFrame = { [weak encoder = self.encoder] pixels, pts in
            encoder?.encode(pixels, at: pts)
        }
    }

    public func start(displayID: CGDirectDisplayID) async throws {
        guard encoder.start() else {
            throw ComputerUseError.stateUnavailable("Failed to initialize VideoToolbox H.264 encoder")
        }
        onPacket(AgentDisplayH264Encoder.framePacket(
            kind: .dimensions,
            payload: AgentDisplayH264Encoder.dimensionsPayload(width: encoder.width, height: encoder.height)
        ))
        try await capture.start(displayID: displayID, width: encoder.width, height: encoder.height, fps: encoder.fps)
    }

    public func emitKeepAlive() {
        onPacket(AgentDisplayH264Encoder.framePacket(kind: .keepAlive))
    }

    public func stop() async {
        await capture.stop()
        encoder.finish()
    }
}

extension AgentDisplay {
    /// Starts a live H.264 observability stream for the active virtual `agent_display`.
    public func startLiveStream(fps: Int = 30, bitrate: Int = 2_500_000, onPacket: @escaping @Sendable (Data) -> Void) async throws -> AgentDisplayStreamSession {
        guard displayID != 0 else {
            throw ComputerUseError.stateUnavailable("agent_display is not active")
        }
        let session = AgentDisplayStreamSession(
            width: Int(Self.displaySize.width),
            height: Int(Self.displaySize.height),
            fps: fps,
            bitrate: bitrate,
            onPacket: onPacket
        )
        try await session.start(displayID: displayID)
        return session
    }
}
