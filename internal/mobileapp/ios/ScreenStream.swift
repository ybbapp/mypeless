import Foundation
import VideoToolbox
import AVFoundation
import UIKit
import CoreVideo

final class MypelessZeroCopyScreenView: UIView {
    static var views: [Int: MypelessZeroCopyScreenView] = [:]
    let display = AVSampleBufferDisplayLayer()
    let id: Int

    init(id: Int) {
        self.id = id
        super.init(frame: .zero)
        isUserInteractionEnabled = false
        display.videoGravity = .resizeAspect
        display.needsDisplayOnBoundsChange = true
        layer.addSublayer(display)
        MypelessZeroCopyScreenView.views[id] = self
    }

    required init?(coder: NSCoder) { return nil }
    override func layoutSubviews() { super.layoutSubviews(); display.frame = bounds }
    deinit { MypelessZeroCopyScreenView.views[id] = nil }

    func flush() { display.flush(); display.stopRequestingMediaData() }

    func enqueue(_ annexB: Data, hevc: Bool) -> Bool {
        var sets = [Data](), payload = Data()
        let bytes = [UInt8](annexB)
        var starts: [Int] = []
        var i = 0
        while i + 3 < bytes.count {
            if bytes[i] == 0 && bytes[i+1] == 0 && bytes[i+2] == 0 && bytes[i+3] == 1 { starts.append(i); i += 4 } else { i += 1 }
        }
        guard !starts.isEmpty else { return false }
        for (n, start) in starts.enumerated() {
            let end = n + 1 < starts.count ? starts[n + 1] : bytes.count
            let nal = Data(bytes[start + 4..<end])
            guard !nal.isEmpty else { continue }
            let type = hevc ? Int((nal[nal.startIndex] >> 1) & 63) : Int(nal[nal.startIndex] & 31)
            if hevc ? (32...34).contains(type) : (7...8).contains(type) { sets.append(nal) }
            else { var size = UInt32(nal.count).bigEndian; withUnsafeBytes(of: &size) { payload.append(contentsOf: $0) }; payload.append(nal) }
        }
        guard !sets.isEmpty, !payload.isEmpty else { return false }
        let ns = sets.map { $0 as NSData }
        let ptrs = ns.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
        let sizes = ns.map(\.length)
        var desc: CMFormatDescription?
        let status = hevc ? CMVideoFormatDescriptionCreateFromHEVCParameterSets(allocator: nil, parameterSetCount: sizes.count, parameterSetPointers: ptrs, parameterSetSizes: sizes, nalUnitHeaderLength: 4, extensions: nil, formatDescriptionOut: &desc) : CMVideoFormatDescriptionCreateFromH264ParameterSets(allocator: nil, parameterSetCount: sizes.count, parameterSetPointers: ptrs, parameterSetSizes: sizes, nalUnitHeaderLength: 4, formatDescriptionOut: &desc)
        guard status == noErr, let desc else { return false }
        var block: CMBlockBuffer?
        guard CMBlockBufferCreateWithMemoryBlock(allocator: nil, memoryBlock: nil, blockLength: payload.count, blockAllocator: nil, customBlockSource: nil, offsetToData: 0, dataLength: payload.count, flags: 0, blockBufferOut: &block) == noErr, let block else { return false }
        let copied = payload.withUnsafeBytes { CMBlockBufferReplaceDataBytes(with: $0.baseAddress!, blockBuffer: block, offsetIntoDestination: 0, dataLength: payload.count) }
        guard copied == noErr else { return false }
        var sample: CMSampleBuffer?
        var len = payload.count
        guard CMSampleBufferCreateReady(allocator: nil, dataBuffer: block, formatDescription: desc, sampleCount: 1, sampleTimingEntryCount: 0, sampleTimingArray: nil, sampleSizeEntryCount: 1, sampleSizeArray: &len, sampleBufferOut: &sample) == noErr, let sample else { return false }
        display.enqueue(sample)
        return display.status != .failed
    }
}

private let registerMypelessScreenView: Void = {
    PluginHost.registerView("mypeless.screen") { id, _ in MypelessZeroCopyScreenView(id: id) }
}()

func mypelessScreenAttach() -> Int {
    _ = registerMypelessScreenView
    let id = 1
    guard let window = PluginHost.window else { return 0 }
    if let existing = MypelessZeroCopyScreenView.views[id], existing.superview === window { return id }
    let view = MypelessZeroCopyScreenView(id: id)
    view.frame = window.bounds
    view.autoresizingMask = [.flexibleWidth, .flexibleHeight]
    view.isUserInteractionEnabled = false
    window.insertSubview(view, at: 0)
    return id
}

func mypelessScreenPush(id: Int, data: Data, hevc: Bool) -> Bool {
    guard let view = MypelessZeroCopyScreenView.views[id] else { return false }
    return view.enqueue(data, hevc: hevc)
}

func mypelessScreenCapabilities() -> [String: Any] {
    let maxHz = UIScreen.main.maximumFramesPerSecond
    let hevc = VTIsHardwareDecodeSupported(kCMVideoCodecType_HEVC)
    return ["zeroCopy": true, "maxRefreshHz": maxHz, "hevcMain10": hevc, "hevcMain444": false]
}

// One instance per viewing session, called serially by the Go decoder worker.
@objc(MypelessScreenStream)
final class ScreenStream: NSObject {
    private var format: CMVideoFormatDescription?
    private var session: VTDecompressionSession?
    private var parameters = [Data]()

    deinit {
        if let session { VTDecompressionSessionInvalidate(session) }
    }

    private func configure(_ sets: [Data], hevc: Bool) -> Bool {
        if session != nil && parameters == sets { return true }
        let bytes = sets.map { $0 as NSData }
        let pointers = bytes.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
        let sizes = bytes.map { $0.length }
        var description: CMFormatDescription?
        let status = withExtendedLifetime(bytes) {
            if hevc {
                return CMVideoFormatDescriptionCreateFromHEVCParameterSets(allocator: nil,
                    parameterSetCount: sizes.count, parameterSetPointers: pointers,
                    parameterSetSizes: sizes, nalUnitHeaderLength: 4, extensions: nil,
                    formatDescriptionOut: &description)
            }
            return CMVideoFormatDescriptionCreateFromH264ParameterSets(allocator: nil,
                parameterSetCount: sizes.count, parameterSetPointers: pointers,
                parameterSetSizes: sizes, nalUnitHeaderLength: 4, formatDescriptionOut: &description)
        }
        guard status == noErr, let description else { return false }
        let attrs = [kCVPixelBufferPixelFormatTypeKey: kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange]
        var next: VTDecompressionSession?
        guard VTDecompressionSessionCreate(allocator: nil, formatDescription: description,
            decoderSpecification: nil, imageBufferAttributes: attrs as CFDictionary,
            outputCallback: nil, decompressionSessionOut: &next) == noErr else { return false }
        if let next {
            VTSessionSetProperty(next, key: kVTDecompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        }
        if let session { VTDecompressionSessionInvalidate(session) }
        session = next
        format = description
        parameters = sets
        return true
    }

    private static func findStartCode(_ buf: UnsafeBufferPointer<UInt8>, from offset: Int) -> Int? {
        let limit = buf.count - 3
        var i = offset
        while i < limit {
            if buf[i] == 0 && buf[i + 1] == 0 && buf[i + 2] == 0 && buf[i + 3] == 1 {
                return i
            }
            i += 1
        }
        return nil
    }

    @objc(decode:length:hevc:output:capacity:)
    func decode(_ input: UnsafePointer<UInt8>, length: Int, hevc: Bool,
                output: UnsafeMutablePointer<UInt8>, capacity: Int) -> Int64 {
        autoreleasepool {
            let buf = UnsafeBufferPointer(start: input, count: length)
            guard let first = Self.findStartCode(buf, from: 0) else { return 0 }
            var start = first + 4
            var sets = [Data]()
            var payload = Data()
            payload.reserveCapacity(length)
            while start < length {
                let next = Self.findStartCode(buf, from: start)
                let end = next ?? length
                if end <= start { return -1 }
                let type = hevc ? (buf[start] >> 1) & 63 : buf[start] & 31
                if hevc ? (32...34).contains(type) : (7...8).contains(type) {
                    sets.append(Data(bytes: input + start, count: end - start))
                } else {
                    var size = UInt32(end - start).bigEndian
                    withUnsafeBytes(of: &size) { payload.append(contentsOf: $0) }
                    payload.append(input + start, count: end - start)
                }
                guard let nextPos = next else { break }
                start = nextPos + 4
            }
            if !sets.isEmpty && !configure(sets, hevc: hevc) { return -1 }
            guard let session, let format, !payload.isEmpty else { return 0 }
            var block: CMBlockBuffer?
            var sample: CMSampleBuffer?
            var count = payload.count
            guard CMBlockBufferCreateWithMemoryBlock(allocator: nil, memoryBlock: nil,
                blockLength: count, blockAllocator: nil, customBlockSource: nil,
                offsetToData: 0, dataLength: count, flags: 0, blockBufferOut: &block) == noErr,
                let block, payload.withUnsafeBytes({ CMBlockBufferReplaceDataBytes(with: $0.baseAddress!,
                    blockBuffer: block, offsetIntoDestination: 0, dataLength: count) }) == noErr,
                CMSampleBufferCreateReady(allocator: nil, dataBuffer: block, formatDescription: format,
                    sampleCount: 1, sampleTimingEntryCount: 0, sampleTimingArray: nil,
                    sampleSizeEntryCount: 1, sampleSizeArray: &count, sampleBufferOut: &sample) == noErr,
                let sample else { return -1 }
            // No async or temporal processing flags: the callback finishes before return.
            var picture: CVPixelBuffer?
            var status = VTDecompressionSessionDecodeFrame(session, sampleBuffer: sample,
                flags: [], infoFlagsOut: nil) { code, _, image, _, _ in
                    if code == noErr { picture = image }
                }
            if status == kVTInvalidSessionErr && !parameters.isEmpty {
                // Rebuild VideoToolbox session cleanly after iOS background/foreground transitions.
                VTDecompressionSessionInvalidate(session)
                self.session = nil
                let cached = parameters
                parameters = []
                if configure(cached, hevc: hevc), let rebuilt = self.session {
                    status = VTDecompressionSessionDecodeFrame(rebuilt, sampleBuffer: sample,
                        flags: [], infoFlagsOut: nil) { code, _, image, _, _ in
                            if code == noErr { picture = image }
                        }
                }
            }
            guard status == noErr, let picture else { return -1 }
            let w = CVPixelBufferGetWidth(picture), h = CVPixelBufferGetHeight(picture)
            guard w * h * 3 / 2 <= capacity, CVPixelBufferGetPlaneCount(picture) == 2,
                CVPixelBufferLockBaseAddress(picture, .readOnly) == kCVReturnSuccess else { return -1 }
            defer { CVPixelBufferUnlockBaseAddress(picture, .readOnly) }
            for plane in 0...1 {
                guard let base = CVPixelBufferGetBaseAddressOfPlane(picture, plane) else { return -1 }
                let stride = CVPixelBufferGetBytesPerRowOfPlane(picture, plane)
                let rows = plane == 0 ? h : h / 2
                let dst = output + plane * w * h
                if stride == w {
                    memcpy(dst, base, w * rows)
                } else {
                    for row in 0..<rows {
                        memcpy(dst + row * w, base + row * stride, w)
                    }
                }
            }
            return Int64(w) << 32 | Int64(h)
        }
    }
}
