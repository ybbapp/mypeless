import Foundation
import CryptoKit
import Darwin

// Zero-copy mmap reader for MLM1 3-gram Katz/Kneser-Ney language model packs (`lm-zh.pack`).
// Matches Go `internal/imepack/lm.go` bit-for-bit:
//   - Fixed 96-byte little-endian header with 32-byte SHA-256 at bytes 64..<96
//   - 4-byte-aligned Struct-of-Arrays (SoA) sections for cache-optimal binary search
//   - O(1) header + bounds + sentinel validation on open (`verifyFull: false` in .appex)
//   - `mmap(PROT_READ, MAP_PRIVATE)` + `madvise(MADV_RANDOM)` -> 0 B dirty RAM on iOS .appex
final class LanguageModelPack {
    static let headerSize = 96
    static let version: UInt16 = 1
    static let probScale: Int16 = 3000
    static let missingScore: Int16 = -32768
    static let maxSize = 68 * 1024 * 1024
    static let maxUnigrams: UInt32 = 1_000_000
    static let maxBigrams: UInt32 = 8_000_000
    static let maxTrigrams: UInt32 = 8_000_000

    private static let unigramRowBytes = 16

    private let basePtr: UnsafeRawPointer
    private let mappedLength: Int
    private let ownsMmap: Bool

    let byteSize: Int
    var isMemoryMapped: Bool { ownsMmap }

    private(set) var unigramCount: UInt32 = 0
    private(set) var bigramCount: UInt32 = 0
    private(set) var tgParentCount: UInt32 = 0
    private(set) var trigramCount: UInt32 = 0
    private(set) var poolBytes: UInt32 = 0
    private(set) var probScale: Int16 = LanguageModelPack.probScale
    private(set) var unkProbQ: Int16 = 0
    private(set) var sha: String = ""

    private var offUni: Int = 0
    private var offPool: Int = 0
    private var offBgW2: Int = 0
    private var offBgProb: Int = 0
    private var offTpBgIdx: Int = 0
    private var offTpTgStart: Int = 0
    private var offTpBo: Int = 0
    private var offTgW3: Int = 0
    private var offTgProb: Int = 0

    // Cached 4-byte-aligned section base pointers populated once in `validate`.
    private var uniPtr: UnsafeRawPointer
    private var poolPtr: UnsafePointer<UInt8>
    private var bgW2Ptr: UnsafePointer<UInt32>
    private var bgProbPtr: UnsafePointer<Int16>
    private var tpBgIdxPtr: UnsafePointer<UInt32>
    private var tpTgStartPtr: UnsafePointer<UInt32>
    private var tpBoPtr: UnsafePointer<Int16>
    private var tgW3Ptr: UnsafePointer<UInt32>
    private var tgProbPtr: UnsafePointer<Int16>

    struct BigramRange {
        let lo: UInt32
        let hi: UInt32
        let boQ: Int32
        let valid: Bool
    }

    struct TrigramParent {
        let tLo: UInt32
        let tHi: UInt32
        let boQ: Int32
        let valid: Bool
    }

    init(url: URL, verifyFull: Bool = false) throws {
        let fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC)
        guard fd >= 0 else {
            if errno == ELOOP { throw MPYError.invalid }
            throw MPYError.unavailable
        }
        var st = stat()
        guard fstat(fd, &st) == 0 else {
            close(fd)
            throw MPYError.unavailable
        }
        guard (st.st_mode & S_IFMT) == S_IFREG else {
            close(fd)
            throw MPYError.invalid
        }
        let fileSize = Int(st.st_size)
        guard (Self.headerSize...Self.maxSize).contains(fileSize), fileSize % 4 == 0 else {
            close(fd)
            throw MPYError.invalid
        }
        guard let ptr = Darwin.mmap(nil, fileSize, PROT_READ, MAP_PRIVATE, fd, 0), ptr != MAP_FAILED else {
            close(fd)
            throw MPYError.unavailable
        }
        // The mapping retains its own vnode reference until munmap; release the FD immediately.
        close(fd)
        _ = Darwin.madvise(ptr, fileSize, MADV_RANDOM)

        let raw = UnsafeRawPointer(ptr)
        basePtr = raw
        uniPtr = raw
        poolPtr = raw.assumingMemoryBound(to: UInt8.self)
        bgW2Ptr = raw.assumingMemoryBound(to: UInt32.self)
        bgProbPtr = raw.assumingMemoryBound(to: Int16.self)
        tpBgIdxPtr = raw.assumingMemoryBound(to: UInt32.self)
        tpTgStartPtr = raw.assumingMemoryBound(to: UInt32.self)
        tpBoPtr = raw.assumingMemoryBound(to: Int16.self)
        tgW3Ptr = raw.assumingMemoryBound(to: UInt32.self)
        tgProbPtr = raw.assumingMemoryBound(to: Int16.self)
        mappedLength = fileSize
        ownsMmap = true
        byteSize = fileSize

        // Swift guarantees `deinit` runs if `validate` throws after all stored properties are initialized.
        try validate(verifyFull: verifyFull)
    }

    init(data: Data, verifyFull: Bool = true) throws {
        let count = data.count
        guard (Self.headerSize...Self.maxSize).contains(count), count % 4 == 0 else {
            throw MPYError.invalid
        }
        let alloc = UnsafeMutableRawPointer.allocate(byteCount: count, alignment: 8)
        data.withUnsafeBytes { raw in
            if let src = raw.baseAddress {
                alloc.copyMemory(from: src, byteCount: count)
            }
        }
        let raw = UnsafeRawPointer(alloc)
        basePtr = raw
        uniPtr = raw
        poolPtr = raw.assumingMemoryBound(to: UInt8.self)
        bgW2Ptr = raw.assumingMemoryBound(to: UInt32.self)
        bgProbPtr = raw.assumingMemoryBound(to: Int16.self)
        tpBgIdxPtr = raw.assumingMemoryBound(to: UInt32.self)
        tpTgStartPtr = raw.assumingMemoryBound(to: UInt32.self)
        tpBoPtr = raw.assumingMemoryBound(to: Int16.self)
        tgW3Ptr = raw.assumingMemoryBound(to: UInt32.self)
        tgProbPtr = raw.assumingMemoryBound(to: Int16.self)
        mappedLength = count
        ownsMmap = false
        byteSize = count

        // Swift guarantees `deinit` runs if `validate` throws after all stored properties are initialized.
        try validate(verifyFull: verifyFull)
    }

    deinit {
        if mappedLength > 0 {
            if ownsMmap {
                Darwin.munmap(UnsafeMutableRawPointer(mutating: basePtr), mappedLength)
            } else {
                UnsafeMutableRawPointer(mutating: basePtr).deallocate()
            }
        }
    }

    private static func align4(_ n: UInt64) -> UInt64 {
        (n + 3) & ~UInt64(3)
    }

    @inline(__always)
    static func floorDiv(_ num: Int64, _ den: Int64) -> Int64 {
        var q = num / den
        if num < 0 && num % den != 0 {
            q -= 1
        }
        return q
    }

    @inline(__always)
    static func transitionBoostForScore2Q(_ s2: Int32) -> Int {
        let boost = floorDiv((Int64(s2) + 15000) * 560, 15000)
        if boost < 0 { return 0 }
        if boost > 560 { return 560 }
        return Int(boost)
    }

    @inline(__always)
    static func trigramDeltaForDiff(_ diff: Int32) -> Int {
        let delta = floorDiv(Int64(diff) * 212, Int64(Self.probScale))
        if delta < -256 { return -256 }
        if delta > 384 { return 384 }
        return Int(delta)
    }

    @inline(__always)
    private func readU16(_ offset: Int) -> UInt16 {
        UInt16(littleEndian: basePtr.loadUnaligned(fromByteOffset: offset, as: UInt16.self))
    }

    @inline(__always)
    private func readI16(_ offset: Int) -> Int16 {
        Int16(bitPattern: readU16(offset))
    }

    @inline(__always)
    private func readU32(_ offset: Int) -> UInt32 {
        UInt32(littleEndian: basePtr.loadUnaligned(fromByteOffset: offset, as: UInt32.self))
    }

    private func validate(verifyFull: Bool) throws {
        // Magic "MLM1" (0x4D 0x4C 0x4D 0x31)
        let b0 = basePtr.load(fromByteOffset: 0, as: UInt8.self)
        let b1 = basePtr.load(fromByteOffset: 1, as: UInt8.self)
        let b2 = basePtr.load(fromByteOffset: 2, as: UInt8.self)
        let b3 = basePtr.load(fromByteOffset: 3, as: UInt8.self)
        guard b0 == 0x4D && b1 == 0x4C && b2 == 0x4D && b3 == 0x31 else {
            throw MPYError.invalid
        }
        guard readU16(4) == Self.version, readU16(6) == 0 else {
            throw MPYError.invalid
        }
        let fileBytes = UInt64(readU32(8))
        guard fileBytes == UInt64(byteSize), fileBytes % 4 == 0 else {
            throw MPYError.invalid
        }

        let v = UInt64(readU32(12))
        let b = UInt64(readU32(16))
        let p = UInt64(readU32(20))
        let t = UInt64(readU32(24))
        let poolLen = UInt64(readU32(28))
        let scale = readI16(32)
        let unk = readI16(34)

        guard v >= 1, v <= UInt64(Self.maxUnigrams),
              b <= UInt64(Self.maxBigrams),
              p <= b,
              t <= UInt64(Self.maxTrigrams),
              poolLen % 4 == 0,
              scale == Self.probScale,
              unk <= 0, unk != Self.missingScore else {
            throw MPYError.invalid
        }

        // Reserved header bytes 36..<64 must be zero.
        for i in 36..<64 {
            if basePtr.load(fromByteOffset: i, as: UInt8.self) != 0 {
                throw MPYError.invalid
            }
        }

        let uOffUni = UInt64(Self.headerSize)
        let uOffPool = uOffUni + (v + 1) * UInt64(Self.unigramRowBytes)
        let uOffBgW2 = uOffPool + poolLen
        let uOffBgProb = uOffBgW2 + b * 4
        let uOffTpBgIdx = uOffBgProb + Self.align4(b * 2)
        let uOffTpTgStart = uOffTpBgIdx + p * 4
        let uOffTpBo = uOffTpTgStart + (p + 1) * 4
        let uOffTgW3 = uOffTpBo + Self.align4(p * 2)
        let uOffTgProb = uOffTgW3 + t * 4
        let total = uOffTgProb + Self.align4(t * 2)
        guard total == fileBytes else {
            throw MPYError.invalid
        }

        offUni = Int(uOffUni)
        offPool = Int(uOffPool)
        offBgW2 = Int(uOffBgW2)
        offBgProb = Int(uOffBgProb)
        offTpBgIdx = Int(uOffTpBgIdx)
        offTpTgStart = Int(uOffTpTgStart)
        offTpBo = Int(uOffTpBo)
        offTgW3 = Int(uOffTgW3)
        offTgProb = Int(uOffTgProb)

        uniPtr = basePtr.advanced(by: offUni)
        poolPtr = basePtr.advanced(by: offPool).bindMemory(to: UInt8.self, capacity: Int(poolLen))
        bgW2Ptr = basePtr.advanced(by: offBgW2).bindMemory(to: UInt32.self, capacity: Int(b))
        bgProbPtr = basePtr.advanced(by: offBgProb).bindMemory(to: Int16.self, capacity: Int(b))
        tpBgIdxPtr = basePtr.advanced(by: offTpBgIdx).bindMemory(to: UInt32.self, capacity: Int(p))
        tpTgStartPtr = basePtr.advanced(by: offTpTgStart).bindMemory(to: UInt32.self, capacity: Int(p + 1))
        tpBoPtr = basePtr.advanced(by: offTpBo).bindMemory(to: Int16.self, capacity: Int(p))
        tgW3Ptr = basePtr.advanced(by: offTgW3).bindMemory(to: UInt32.self, capacity: Int(t))
        tgProbPtr = basePtr.advanced(by: offTgProb).bindMemory(to: Int16.self, capacity: Int(t))

        // O(1) sentinel & alignment padding checks (matching Go OpenLM).
        let sentinelRow = offUni + Int(v) * Self.unigramRowBytes
        for i in 0..<12 {
            if basePtr.load(fromByteOffset: sentinelRow + i, as: UInt8.self) != 0 {
                throw MPYError.invalid
            }
        }
        guard UInt64(readU32(sentinelRow + 12)) == b else {
            throw MPYError.invalid
        }
        guard readU32(offUni + 12) == 0 else {
            throw MPYError.invalid
        }
        guard readU32(offTpTgStart) == 0,
              UInt64(readU32(offTpTgStart + Int(p) * 4)) == t else {
            throw MPYError.invalid
        }
        if (b & 1) == 1 && readU16(offBgProb + Int(b) * 2) != 0 {
            throw MPYError.invalid
        }
        if (p & 1) == 1 && readU16(offTpBo + Int(p) * 2) != 0 {
            throw MPYError.invalid
        }
        if (t & 1) == 1 && readU16(offTgProb + Int(t) * 2) != 0 {
            throw MPYError.invalid
        }

        let digestBuf = UnsafeRawBufferPointer(start: basePtr.advanced(by: 64), count: 32)
        sha = digestBuf.map { String(format: "%02x", $0) }.joined()

        unigramCount = UInt32(v)
        bigramCount = UInt32(b)
        tgParentCount = UInt32(p)
        trigramCount = UInt32(t)
        poolBytes = UInt32(poolLen)
        probScale = scale
        unkProbQ = unk

        guard verifyFull else { return }

        // Full 64 KiB chunked SHA-256 verification (with header bytes 64..<96 zeroed).
        var hasher = SHA256()
        hasher.update(bufferPointer: UnsafeRawBufferPointer(start: basePtr, count: 64))
        let zeros = Data(count: 32)
        hasher.update(data: zeros)
        let chunkSize = 64 * 1024
        var cursor = Self.headerSize
        while cursor < byteSize {
            let step = min(chunkSize, byteSize - cursor)
            hasher.update(bufferPointer: UnsafeRawBufferPointer(start: basePtr.advanced(by: cursor), count: step))
            cursor += step
        }
        let computed = Data(hasher.finalize())
        guard computed.elementsEqual(digestBuf) else {
            throw MPYError.invalid
        }
    }

    // MARK: - O(1) Header Inspection Helper (No mmap, for status UI)

    /// Reads the 96-byte header of an `lm-zh.pack` file in O(1) without mmap.
    /// Returns the embedded SHA-256 hex string if valid, or nil otherwise.
    static func readHeaderSHA(at url: URL) -> String? {
        let fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC)
        guard fd >= 0 else { return nil }
        defer { close(fd) }
        var st = stat()
        guard fstat(fd, &st) == 0,
              (st.st_mode & S_IFMT) == S_IFREG,
              st.st_size >= off_t(headerSize),
              st.st_size <= off_t(maxSize) else {
            return nil
        }
        var buf = [UInt8](repeating: 0, count: headerSize)
        let n = pread(fd, &buf, headerSize, 0)
        guard n == headerSize,
              buf[0] == 0x4D, buf[1] == 0x4C, buf[2] == 0x4D, buf[3] == 0x31 else {
            return nil
        }
        let ver = UInt16(buf[4]) | (UInt16(buf[5]) << 8)
        guard ver == Self.version else { return nil }
        return buf[64..<96].map { String(format: "%02x", $0) }.joined()
    }

    // MARK: - Zero-Copy Lookups

    func wordText(_ w: UInt32) -> String? {
        guard w < unigramCount else { return nil }
        let row = offUni + Int(w) * Self.unigramRowBytes
        let textOff = Int(readU32(row))
        let textLen = Int(readU16(row + 4))
        guard textLen > 0, textOff >= 0, textOff + textLen <= Int(poolBytes) else { return nil }
        let raw = UnsafeRawBufferPointer(start: basePtr.advanced(by: offPool + textOff), count: textLen)
        return String(bytes: raw, encoding: .utf8)
    }

    @inline(__always)
    func unigramProbQ(_ w: UInt32) -> Int16 {
        guard w < unigramCount else { return unkProbQ }
        return Int16(littleEndian: uniPtr.load(fromByteOffset: (Int(w) &<< 4) &+ 8, as: Int16.self))
    }

    @inline(__always)
    func unigramBOQ(_ w: UInt32) -> Int16 {
        guard w < unigramCount else { return 0 }
        return Int16(littleEndian: uniPtr.load(fromByteOffset: (Int(w) &<< 4) &+ 10, as: Int16.self))
    }

    @inline(__always)
    private func wordIDContiguous(_ targetBuf: UnsafeBufferPointer<UInt8>) -> UInt32? {
        let targetCount = targetBuf.count
        guard targetCount > 0, let tBase = targetBuf.baseAddress else { return nil }
        let firstByte = tBase[0]
        let pool = poolPtr
        let poolLimit = Int(poolBytes)
        let uni = uniPtr
        var lo: UInt32 = 0
        var hi: UInt32 = unigramCount
        while lo < hi {
            let mid = lo &+ ((hi &- lo) >> 1)
            let rowOff = Int(mid) &<< 4
            let textOff = Int(UInt32(littleEndian: uni.load(fromByteOffset: rowOff, as: UInt32.self)))
            let textLen = Int(UInt16(littleEndian: uni.load(fromByteOffset: rowOff &+ 4, as: UInt16.self)))
            guard textOff >= 0, textOff &+ textLen <= poolLimit else { return nil }
            let entryPtr = pool.advanced(by: textOff)
            if textLen > 0 {
                let e0 = entryPtr[0]
                if firstByte != e0 {
                    if firstByte < e0 {
                        hi = mid
                    } else {
                        lo = mid &+ 1
                    }
                    continue
                }
            }
            let cmpLen = targetCount < textLen ? targetCount : textLen
            var cmp = 0
            var i = 1
            while i < cmpLen {
                let a = tBase[i]
                let b = entryPtr[i]
                if a != b {
                    cmp = a < b ? -1 : 1
                    break
                }
                i &+= 1
            }
            if cmp == 0 {
                if targetCount == textLen {
                    return mid
                }
                cmp = targetCount < textLen ? -1 : 1
            }
            if cmp < 0 {
                hi = mid
            } else {
                lo = mid &+ 1
            }
        }
        return nil
    }

    /// Binary search over the canonically UTF-8-sorted unigram table (zero heap allocations).
    func wordID(_ text: String) -> UInt32? {
        guard !text.isEmpty, unigramCount > 0 else { return nil }
        if let found = text.utf8.withContiguousStorageIfAvailable({ wordIDContiguous($0) }) {
            return found
        }
        var target = text
        return target.withUTF8 { wordIDContiguous($0) }
    }

    @inline(__always)
    func bigramRange(_ w1: UInt32) -> BigramRange {
        guard w1 < unigramCount else {
            return BigramRange(lo: 0, hi: 0, boQ: 0, valid: false)
        }
        let rowOff = Int(w1) &<< 4
        let boQ = Int32(Int16(littleEndian: uniPtr.load(fromByteOffset: rowOff &+ 10, as: Int16.self)))
        let lo = UInt32(littleEndian: uniPtr.load(fromByteOffset: rowOff &+ 12, as: UInt32.self))
        let hi = UInt32(littleEndian: uniPtr.load(fromByteOffset: rowOff &+ 28, as: UInt32.self))
        let hasRange = lo < hi && hi <= bigramCount
        return BigramRange(lo: hasRange ? lo : 0, hi: hasRange ? hi : 0, boQ: boQ, valid: true)
    }

    /// Fast quantized `log10 P(w2 | w1)` using a pre-resolved `BigramRange` and `unigramProbQ(w2)`.
    @inline(__always)
    func score2Q(range: BigramRange, w2: UInt32, uniProb2: Int32) -> Int32 {
        var low = range.lo
        var high = range.hi
        if low < high {
            let w2Ptr = bgW2Ptr
            while low < high {
                let mid = low &+ ((high &- low) >> 1)
                let cur = UInt32(littleEndian: w2Ptr[Int(mid)])
                if cur == w2 {
                    return Int32(Int16(littleEndian: bgProbPtr[Int(mid)]))
                } else if cur < w2 {
                    low = mid &+ 1
                } else {
                    high = mid
                }
            }
        }
        return range.boQ &+ uniProb2
    }

    /// Returns the bigram row index for `(w1, w2)`, or `-1` if absent.
    @inline(__always)
    func bigramIndex(_ w1: UInt32, _ w2: UInt32) -> Int32 {
        guard w1 < unigramCount, w2 < unigramCount else { return -1 }
        let rowOff = Int(w1) &<< 4
        let lo = UInt32(littleEndian: uniPtr.load(fromByteOffset: rowOff &+ 12, as: UInt32.self))
        let hi = UInt32(littleEndian: uniPtr.load(fromByteOffset: rowOff &+ 28, as: UInt32.self))
        guard lo < hi, hi <= bigramCount else { return -1 }
        var low = lo
        var high = hi
        let w2Ptr = bgW2Ptr
        while low < high {
            let mid = low &+ ((high &- low) >> 1)
            let cur = UInt32(littleEndian: w2Ptr[Int(mid)])
            if cur == w2 {
                return Int32(mid)
            } else if cur < w2 {
                low = mid &+ 1
            } else {
                high = mid
            }
        }
        return -1
    }

    /// Quantized `log10 P(w2 | w1)` (scale 3000) with Katz/KN backoff.
    @inline(__always)
    func score2Q(_ w1: UInt32, _ w2: UInt32) -> Int32 {
        let bIdx = bigramIndex(w1, w2)
        if bIdx >= 0 {
            return Int32(Int16(littleEndian: bgProbPtr[Int(bIdx)]))
        }
        return Int32(unigramBOQ(w1)) &+ Int32(unigramProbQ(w2))
    }

    /// Resolves the trigram parent metadata for `(w1, w2)` once per beam path.
    @inline(__always)
    func trigramParent(_ w1: UInt32, _ w2: UInt32) -> TrigramParent {
        let bIdx = bigramIndex(w1, w2)
        guard bIdx >= 0 else {
            return TrigramParent(tLo: 0, tHi: 0, boQ: 0, valid: false)
        }
        let targetBg = UInt32(bIdx)
        var pLo: UInt32 = 0
        var pHi: UInt32 = tgParentCount
        let tpBg = tpBgIdxPtr
        while pLo < pHi {
            let pMid = pLo &+ ((pHi &- pLo) >> 1)
            let curBg = UInt32(littleEndian: tpBg[Int(pMid)])
            if curBg == targetBg {
                let tLo = UInt32(littleEndian: tpTgStartPtr[Int(pMid)])
                let tHi = UInt32(littleEndian: tpTgStartPtr[Int(pMid &+ 1)])
                let boQ = Int32(Int16(littleEndian: tpBoPtr[Int(pMid)]))
                let hasRange = tLo < tHi && tHi <= trigramCount
                return TrigramParent(
                    tLo: hasRange ? tLo : 0,
                    tHi: hasRange ? tHi : 0,
                    boQ: boQ,
                    valid: true
                )
            } else if curBg < targetBg {
                pLo = pMid &+ 1
            } else {
                pHi = pMid
            }
        }
        return TrigramParent(tLo: 0, tHi: 0, boQ: 0, valid: false)
    }

    /// Fast 3-gram delta over precomputed `s2 = score2Q(w2, w3)` using a pre-resolved `TrigramParent`.
    @inline(__always)
    func trigramDelta(parent: TrigramParent, w3: UInt32, s2: Int32) -> Int {
        guard parent.valid else { return 0 }
        var lo = parent.tLo
        var hi = parent.tHi
        if lo < hi {
            let w3Ptr = tgW3Ptr
            while lo < hi {
                let mid = lo &+ ((hi &- lo) >> 1)
                let curW3 = UInt32(littleEndian: w3Ptr[Int(mid)])
                if curW3 == w3 {
                    let s3 = Int32(Int16(littleEndian: tgProbPtr[Int(mid)]))
                    return Self.trigramDeltaForDiff(s3 &- s2)
                } else if curW3 < w3 {
                    lo = mid &+ 1
                } else {
                    hi = mid
                }
            }
        }
        return Self.trigramDeltaForDiff(parent.boQ)
    }

    /// Quantized `log10 P(w3 | w1, w2)` (scale 3000) using a precomputed `s2 = score2Q(w2, w3)`
    /// to avoid duplicate bigram binary searches on backoff.
    @inline(__always)
    func score3Q(_ w1: UInt32, _ w2: UInt32, _ w3: UInt32, s2: Int32) -> Int32 {
        if w1 < unigramCount && w2 < unigramCount && w3 < unigramCount {
            let parent = trigramParent(w1, w2)
            if parent.valid {
                var lo = parent.tLo
                var hi = parent.tHi
                if lo < hi {
                    let w3Ptr = tgW3Ptr
                    while lo < hi {
                        let mid = lo &+ ((hi &- lo) >> 1)
                        let curW3 = UInt32(littleEndian: w3Ptr[Int(mid)])
                        if curW3 == w3 {
                            return Int32(Int16(littleEndian: tgProbPtr[Int(mid)]))
                        } else if curW3 < w3 {
                            lo = mid &+ 1
                        } else {
                            hi = mid
                        }
                    }
                }
                return parent.boQ &+ s2
            }
        }
        return s2
    }

    /// Quantized `log10 P(w3 | w1, w2)` (scale 3000) with Katz/KN backoff.
    @inline(__always)
    func score3Q(_ w1: UInt32, _ w2: UInt32, _ w3: UInt32) -> Int32 {
        score3Q(w1, w2, w3, s2: score2Q(w2, w3))
    }

    /// Viterbi 2-gram transition boost in `[0, 560]`, matching Go `LM.TransitionBoost` bit-for-bit.
    @inline(__always)
    func transitionBoost(prev w1: UInt32, cur w2: UInt32) -> Int {
        guard w1 < unigramCount, w2 < unigramCount else { return 0 }
        return Self.transitionBoostForScore2Q(score2Q(w1, w2))
    }

    /// Viterbi 3-gram delta over 2-gram in `[-256, +384]`, matching Go `LM.TrigramDelta` bit-for-bit.
    @inline(__always)
    func trigramDelta(prev2 w1: UInt32, prev1 w2: UInt32, cur w3: UInt32) -> Int {
        guard w1 < unigramCount, w2 < unigramCount, w3 < unigramCount else { return 0 }
        let s2 = score2Q(w2, w3)
        let s3 = score3Q(w1, w2, w3, s2: s2)
        return Self.trigramDeltaForDiff(s3 &- s2)
    }
}
