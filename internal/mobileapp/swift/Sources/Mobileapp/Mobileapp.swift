import Foundation
import VideoToolbox
import CoreMedia
import os

private let screenTexLog = Logger(subsystem: "app.mypeless.mobile", category: "ScreenTexture")

final class NativeScreenTexture: ScreenTexture {
    private var session: VTDecompressionSession?
    private var format: CMVideoFormatDescription?
    private var parameters = [Data]()
    private var lastAttrs = [String: Any]()
    deinit { if let session { VTDecompressionSessionInvalidate(session) } }

    private static func normalizeParameterSets(_ raw: [Data], hevc: Bool) -> [Data]? {
        var byType = [Int: Data]()
        for nal in raw where !nal.isEmpty {
            let type = hevc ? Int((nal[nal.startIndex] >> 1) & 63) : Int(nal[nal.startIndex] & 31)
            byType[type] = nal
        }
        let order = hevc ? [32, 33, 34] : [7, 8]
        var ordered = [Data]()
        ordered.reserveCapacity(order.count)
        for type in order {
            guard let nal = byType[type] else { return nil }
            ordered.append(nal)
        }
        return ordered
    }

    private func configure(_ sets: [Data], hevc: Bool, attrs: [String: Any]) -> Bool {
        if session != nil && parameters == sets { return true }
        let ns = sets.map { $0 as NSData }
        let ptrs = ns.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
        let sizes = ns.map(\.length)
        var desc: CMVideoFormatDescription?
        let status = withExtendedLifetime(ns) {
            hevc
                ? CMVideoFormatDescriptionCreateFromHEVCParameterSets(allocator: nil, parameterSetCount: sizes.count, parameterSetPointers: ptrs, parameterSetSizes: sizes, nalUnitHeaderLength: 4, extensions: nil, formatDescriptionOut: &desc)
                : CMVideoFormatDescriptionCreateFromH264ParameterSets(allocator: nil, parameterSetCount: sizes.count, parameterSetPointers: ptrs, parameterSetSizes: sizes, nalUnitHeaderLength: 4, formatDescriptionOut: &desc)
        }
        guard status == noErr, let desc else {
            screenTexLog.error("format description failed hevc=\(hevc, privacy: .public) sets=\(sets.count, privacy: .public) status=\(status, privacy: .public)")
            return false
        }
        var next: VTDecompressionSession?
        let createStatus = VTDecompressionSessionCreate(allocator: nil, formatDescription: desc, decoderSpecification: nil, imageBufferAttributes: attrs as CFDictionary, outputCallback: nil, decompressionSessionOut: &next)
        guard createStatus == noErr, let next else {
            screenTexLog.error("session create failed hevc=\(hevc, privacy: .public) status=\(createStatus, privacy: .public)")
            return false
        }
        VTSessionSetProperty(next, key: kVTDecompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        if let session { VTDecompressionSessionInvalidate(session) }
        session = next; format = desc; parameters = sets; lastAttrs = attrs
        return true
    }

    func decode(tex: NativeTexture, input: NativeBuffer, length: Int, hevc: Bool, width: Int, height: Int) -> Int64 {
        guard length > 0, length <= input.count else { return -1 }
        let bytes = input.bytes.bindMemory(to: UInt8.self)
        guard let base = bytes.baseAddress else { return -1 }
        var starts = [(offset: Int, prefix: Int)](), i = 0
        while i + 2 < length {
            if i + 3 < length && bytes[i] == 0 && bytes[i+1] == 0 && bytes[i+2] == 0 && bytes[i+3] == 1 { starts.append((i, 4)); i += 4 }
            else if bytes[i] == 0 && bytes[i+1] == 0 && bytes[i+2] == 1 { starts.append((i, 3)); i += 3 }
            else { i += 1 }
        }
        guard !starts.isEmpty else { return 0 }
        var sets = [Data](), payload = Data()
        payload.reserveCapacity(length)
        for n in starts.indices {
            let start = starts[n].offset + starts[n].prefix
            let end = n + 1 < starts.count ? starts[n + 1].offset : length
            guard end > start else { continue }
            let nal = Data(bytes: base + start, count: end - start)
            let type = hevc ? Int((nal[nal.startIndex] >> 1) & 63) : Int(nal[nal.startIndex] & 31)
            if hevc ? (32...34).contains(type) : (7...8).contains(type) { sets.append(nal) }
            else { var size = UInt32(nal.count).bigEndian; withUnsafeBytes(of: &size) { payload.append(contentsOf: $0) }; payload.append(nal) }
        }
        if !sets.isEmpty {
            guard let normalized = Self.normalizeParameterSets(sets, hevc: hevc) else {
                screenTexLog.error("incomplete parameter sets hevc=\(hevc, privacy: .public) count=\(sets.count, privacy: .public)")
                return 0
            }
            if !configure(normalized, hevc: hevc, attrs: tex.pixelBufferAttributes) { return -1 }
        }
        guard !payload.isEmpty, let session, let format else { return 0 }
        var block: CMBlockBuffer?, sample: CMSampleBuffer?
        guard CMBlockBufferCreateWithMemoryBlock(allocator: nil, memoryBlock: nil, blockLength: payload.count, blockAllocator: nil, customBlockSource: nil, offsetToData: 0, dataLength: payload.count, flags: 0, blockBufferOut: &block) == noErr, let block else { return -1 }
        guard payload.withUnsafeBytes({ CMBlockBufferReplaceDataBytes(with: $0.baseAddress!, blockBuffer: block, offsetIntoDestination: 0, dataLength: payload.count) }) == noErr else { return -1 }
        var sampleSize = payload.count
        guard CMSampleBufferCreateReady(allocator: nil, dataBuffer: block, formatDescription: format, sampleCount: 1, sampleTimingEntryCount: 0, sampleTimingArray: nil, sampleSizeEntryCount: 1, sampleSizeArray: &sampleSize, sampleBufferOut: &sample) == noErr, let sample else { return -1 }
        var image: CVPixelBuffer?
        var callbackStatus: OSStatus = noErr
        var status = VTDecompressionSessionDecodeFrame(session, sampleBuffer: sample, flags: [], infoFlagsOut: nil) { code, _, buffer, _, _ in
            callbackStatus = code
            if code == noErr { image = buffer }
        }
        if status == kVTInvalidSessionErr && !parameters.isEmpty {
            VTDecompressionSessionInvalidate(session)
            self.session = nil
            let cached = parameters
            parameters = []
            if configure(cached, hevc: hevc, attrs: lastAttrs.isEmpty ? tex.pixelBufferAttributes : lastAttrs), let rebuilt = self.session {
                callbackStatus = noErr
                image = nil
                status = VTDecompressionSessionDecodeFrame(rebuilt, sampleBuffer: sample, flags: [], infoFlagsOut: nil) { code, _, buffer, _, _ in
                    callbackStatus = code
                    if code == noErr { image = buffer }
                }
            }
        }
        guard status == noErr, callbackStatus == noErr, let image else {
            screenTexLog.error("decode failed hevc=\(hevc, privacy: .public) size=\(width, privacy: .public)x\(height, privacy: .public) status=\(status, privacy: .public) cbStatus=\(callbackStatus, privacy: .public)")
            return -1
        }
        guard CVPixelBufferGetIOSurface(image) != nil else {
            screenTexLog.error("decoded pixel buffer has no IOSurface hevc=\(hevc, privacy: .public)")
            return -1
        }
        tex.present(image)
        return Int64(CVPixelBufferGetWidth(image)) << 32 | Int64(CVPixelBufferGetHeight(image))
    }
}

func makeScreenTexture() throws -> any ScreenTexture { NativeScreenTexture() }
