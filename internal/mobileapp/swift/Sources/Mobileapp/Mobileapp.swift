import Foundation
import VideoToolbox
import CoreMedia

final class NativeScreenTexture: ScreenTexture {
    private var session: VTDecompressionSession?
    private var format: CMVideoFormatDescription?
    private var parameters = [Data]()
    deinit { if let session { VTDecompressionSessionInvalidate(session) } }

    private func configure(_ sets: [Data], hevc: Bool, attrs: [String: Any]) -> Bool {
        if session != nil && parameters == sets { return true }
        let ns = sets.map { $0 as NSData }
        let ptrs = ns.map { $0.bytes.assumingMemoryBound(to: UInt8.self) }
        let sizes = ns.map(\.length)
        var desc: CMVideoFormatDescription?
        let status = hevc ? CMVideoFormatDescriptionCreateFromHEVCParameterSets(allocator: nil, parameterSetCount: sizes.count, parameterSetPointers: ptrs, parameterSetSizes: sizes, nalUnitHeaderLength: 4, extensions: nil, formatDescriptionOut: &desc) : CMVideoFormatDescriptionCreateFromH264ParameterSets(allocator: nil, parameterSetCount: sizes.count, parameterSetPointers: ptrs, parameterSetSizes: sizes, nalUnitHeaderLength: 4, formatDescriptionOut: &desc)
        guard status == noErr, let desc else { return false }
        var next: VTDecompressionSession?
        guard VTDecompressionSessionCreate(allocator: nil, formatDescription: desc, decoderSpecification: nil, imageBufferAttributes: attrs as CFDictionary, outputCallback: nil, decompressionSessionOut: &next) == noErr, let next else { return false }
        VTSessionSetProperty(next, key: kVTDecompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        if let session { VTDecompressionSessionInvalidate(session) }
        session = next; format = desc; parameters = sets
        return true
    }

    func decode(tex: NativeTexture, input: NativeBuffer, length: Int, hevc: Bool, width: Int, height: Int) -> Int64 {
        guard length > 0, length <= input.count else { return 0 }
        let bytes = input.bytes.bindMemory(to: UInt8.self)
        guard let base = bytes.baseAddress else { return 0 }
        var starts = [(offset: Int, prefix: Int)](), i = 0
        while i + 2 < length {
            if i + 3 < length && bytes[i] == 0 && bytes[i+1] == 0 && bytes[i+2] == 0 && bytes[i+3] == 1 { starts.append((i, 4)); i += 4 }
            else if bytes[i] == 0 && bytes[i+1] == 0 && bytes[i+2] == 1 { starts.append((i, 3)); i += 3 }
            else { i += 1 }
        }
        guard !starts.isEmpty else { return 0 }
        var sets = [Data](), payload = Data()
        for n in starts.indices {
            let start = starts[n].offset + starts[n].prefix
            let end = n + 1 < starts.count ? starts[n + 1].offset : length
            guard end > start else { continue }
            let nal = Data(bytes: base + start, count: end - start)
            let type = hevc ? Int((nal[nal.startIndex] >> 1) & 63) : Int(nal[nal.startIndex] & 31)
            if hevc ? (32...34).contains(type) : (7...8).contains(type) { sets.append(nal) }
            else { var size = UInt32(nal.count).bigEndian; withUnsafeBytes(of: &size) { payload.append(contentsOf: $0) }; payload.append(nal) }
        }
        if !sets.isEmpty && !configure(sets, hevc: hevc, attrs: tex.pixelBufferAttributes) { return 0 }
        guard !payload.isEmpty, let session, let format else { return 0 }
        var block: CMBlockBuffer?, sample: CMSampleBuffer?
        guard CMBlockBufferCreateWithMemoryBlock(allocator: nil, memoryBlock: nil, blockLength: payload.count, blockAllocator: nil, customBlockSource: nil, offsetToData: 0, dataLength: payload.count, flags: 0, blockBufferOut: &block) == noErr, let block else { return 0 }
        guard payload.withUnsafeBytes({ CMBlockBufferReplaceDataBytes(with: $0.baseAddress!, blockBuffer: block, offsetIntoDestination: 0, dataLength: payload.count) }) == noErr else { return 0 }
        var sampleSize = payload.count
        guard CMSampleBufferCreateReady(allocator: nil, dataBuffer: block, formatDescription: format, sampleCount: 1, sampleTimingEntryCount: 0, sampleTimingArray: nil, sampleSizeEntryCount: 1, sampleSizeArray: &sampleSize, sampleBufferOut: &sample) == noErr, let sample else { return 0 }
        var image: CVPixelBuffer?
        let status = VTDecompressionSessionDecodeFrame(session, sampleBuffer: sample, flags: [], infoFlagsOut: nil) { code, _, buffer, _, _ in if code == noErr { image = buffer } }
        guard status == noErr, let image else { return 0 }
        tex.present(image)
        return Int64(CVPixelBufferGetWidth(image)) << 32 | Int64(CVPixelBufferGetHeight(image))
    }
}

func makeScreenTexture() throws -> any ScreenTexture { NativeScreenTexture() }
