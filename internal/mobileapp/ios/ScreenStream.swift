import Foundation
import VideoToolbox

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
        if let session { VTDecompressionSessionInvalidate(session) }
        session = next
        format = description
        parameters = sets
        return true
    }

    @objc(decode:length:hevc:output:capacity:)
    func decode(_ input: UnsafePointer<UInt8>, length: Int, hevc: Bool,
                output: UnsafeMutablePointer<UInt8>, capacity: Int) -> Int64 {
        autoreleasepool {
            let data = Data(bytes: input, count: length)
            let prefix = Data([0, 0, 0, 1])
            var start = data.range(of: prefix)?.upperBound ?? length
            var sets = [Data]()
            var payload = Data()
            while start < length {
                let next = data.range(of: prefix, in: start ..< length)
                let end = next?.lowerBound ?? length
                if end <= start { return -1 }
                let type = hevc ? (data[start] >> 1) & 63 : data[start] & 31
                if hevc ? (32...34).contains(type) : (7...8).contains(type) {
                    sets.append(data.subdata(in: start ..< end))
                } else {
                    var size = UInt32(end - start).bigEndian
                    withUnsafeBytes(of: &size) { payload.append(contentsOf: $0) }
                    payload.append(data[start ..< end])
                }
                start = next?.upperBound ?? length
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
            let status = VTDecompressionSessionDecodeFrame(session, sampleBuffer: sample,
                flags: [], infoFlagsOut: nil) { code, _, image, _, _ in
                    if code == noErr { picture = image }
                }
            guard status == noErr, let picture else { return -1 }
            let w = CVPixelBufferGetWidth(picture), h = CVPixelBufferGetHeight(picture)
            guard w * h * 3 / 2 <= capacity, CVPixelBufferGetPlaneCount(picture) == 2,
                CVPixelBufferLockBaseAddress(picture, .readOnly) == kCVReturnSuccess else { return -1 }
            defer { CVPixelBufferUnlockBaseAddress(picture, .readOnly) }
            for plane in 0...1 {
                guard let base = CVPixelBufferGetBaseAddressOfPlane(picture, plane) else { return -1 }
                let stride = CVPixelBufferGetBytesPerRowOfPlane(picture, plane)
                for row in 0..<(plane == 0 ? h : h / 2) {
                    memcpy(output + plane * w * h + row * w, base + row * stride, w)
                }
            }
            return Int64(w) << 32 | Int64(h)
        }
    }
}
