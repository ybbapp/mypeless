import Foundation
import CryptoKit
import Darwin

// Compact read-only association sidecar (MPA1).
// Uses pread with a bounded 128 KiB page cache (8 x 16 KiB) and never loads the full file into RAM.
//
// Binary layout (little-endian, matching Go internal/imepack/assoc.go):
//   Header (64 bytes):
//     0..<4   : "MPA1"
//     4..<6   : format (UInt16 == 1)
//     6..<8   : flags (UInt16 == 0)
//     8..<12  : fileSize (UInt32, 64...16 MiB)
//     12..<16 : sourceCount (UInt32)
//     16..<20 : edgeCount (UInt32)
//     20..<24 : poolSize (UInt32)
//     24..<32 : reserved zeros (8 bytes)
//     32..<64 : sha256 (32 bytes, computed over file with bytes 32..<64 zeroed)
//   Source table (sourceCount * 12 bytes, strictly ascending by source UTF-8):
//     0..<4   : textOff (UInt32, relative to string pool)
//     4..<6   : textLen (UInt16, 1...65535)
//     6..<10  : edgeStart (UInt32, edge table index)
//     10..<12 : edgeCount (UInt16, 1...16)
//   Edge table (edgeCount * 8 bytes, per source sorted by (-weight, targetUTF8)):
//     0..<4   : targetOff (UInt32, relative to string pool)
//     4..<6   : targetLen (UInt16, 1...65535)
//     6..<8   : weight (UInt16, 1...65535)
//   String pool (poolSize bytes, valid UTF-8)
final class AssocPack {
    static let headerSize = 64
    static let maxSize = 16 * 1024 * 1024

    private let fd: Int32
    private let memory: Data?
    private let size: Int
    var byteSize: Int { size }
    private let pageSize = 16384
    private let maxPages = 8
    private var pages = [(number: Int, data: Data)]()

    private(set) var sources = 0
    private(set) var edges = 0
    private(set) var sha = ""

    private var edgeTableStart: Int { Self.headerSize + sources * 12 }
    private var poolStart: Int { edgeTableStart + edges * 8 }

    init(url: URL, bundled: Bool = false) throws {
        memory = nil
        fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC)
        guard fd >= 0 else {
            size = 0
            throw MPYError.unavailable
        }
        let end = lseek(fd, 0, SEEK_END)
        guard end >= 0 else {
            size = 0
            throw MPYError.unavailable
        }
        size = Int(end)
        try validate(full: !bundled)
    }

    init(data: Data) throws {
        fd = -1
        memory = Data(data)
        size = data.count
        try validate(full: true)
    }

    deinit {
        if fd >= 0 { close(fd) }
    }

    private func bytes(_ offset: Int, _ length: Int) throws -> Data {
        guard offset >= 0, length >= 0, offset <= size - length else { throw MPYError.invalid }
        if let memory { return memory[offset..<(offset + length)] }
        let number = offset / pageSize
        let start = number * pageSize
        let local = offset - start
        if local + length > pageSize {
            let split = pageSize - local
            return try bytes(offset, split) + bytes(offset + split, length - split)
        }
        if pages.first?.number != number {
            if let hit = pages.firstIndex(where: { $0.number == number }) {
                let page = pages.remove(at: hit)
                pages.insert(page, at: 0)
            } else {
                if pages.count == maxPages { pages.removeLast() }
                var data = Data(count: min(pageSize, size - start))
                let count = data.withUnsafeMutableBytes { pread(fd, $0.baseAddress, $0.count, off_t(start)) }
                guard count == data.count else { throw MPYError.unavailable }
                pages.insert((number, data), at: 0)
            }
        }
        return pages[0].data[local..<(local + length)]
    }

    private func read(_ offset: Int, _ width: Int = 4) throws -> Int {
        try bytes(offset, width).withUnsafeBytes { raw in
            switch width {
            case 1: return Int(raw[0])
            case 2: return Int(UInt16(littleEndian: raw.loadUnaligned(as: UInt16.self)))
            default: return Int(UInt32(littleEndian: raw.loadUnaligned(as: UInt32.self)))
            }
        }
    }

    private func validate(full: Bool) throws {
        guard (Self.headerSize...Self.maxSize).contains(size),
              try bytes(0, 4) == Data("MPA1".utf8),
              try read(4, 2) == 1,
              try read(6, 2) == 0,
              try read(8, 4) == size,
              try bytes(24, 8).allSatisfy({ $0 == 0 }) else {
            throw MPYError.invalid
        }
        sources = try read(12, 4)
        edges = try read(16, 4)
        let poolLen = try read(20, 4)
        guard poolStart + poolLen == size else { throw MPYError.invalid }

        let digest = try bytes(32, 32)
        sha = digest.map { String(format: "%02x", $0) }.joined()
        guard full else { return }

        var hash = SHA256()
        hash.update(data: try bytes(0, 32))
        hash.update(data: Data(count: 32))
        for start in stride(from: Self.headerSize, to: size, by: pageSize) {
            hash.update(data: try bytes(start, min(pageSize, size - start)))
        }
        guard Data(hash.finalize()) == digest else { throw MPYError.invalid }
        guard try String(data: bytes(poolStart, poolLen), encoding: .utf8) != nil else {
            throw MPYError.invalid
        }

        var prevSource = ""
        var edgeCursor = 0
        for id in 0..<sources {
            let row = Self.headerSize + id * 12
            let textOff = try read(row, 4)
            let textLen = try read(row + 4, 2)
            let edgeStart = try read(row + 6, 4)
            let edgeCount = try read(row + 10, 2)
            guard (1...65535).contains(textLen), (1...16).contains(edgeCount),
                  textOff + textLen <= poolLen,
                  edgeStart == edgeCursor, edgeStart + edgeCount <= edges,
                  let text = try String(data: bytes(poolStart + textOff, textLen), encoding: .utf8),
                  prevSource.isEmpty || prevSource.utf8.lexicographicallyPrecedes(text.utf8) else {
                throw MPYError.invalid
            }
            prevSource = text
            var prevTarget: (Int, String)?
            var seen = Set<String>()
            for e in edgeStart..<(edgeStart + edgeCount) {
                let erow = edgeTableStart + e * 8
                let tOff = try read(erow, 4)
                let tLen = try read(erow + 4, 2)
                let weight = try read(erow + 6, 2)
                guard (1...65535).contains(tLen), (1...65535).contains(weight),
                      tOff + tLen <= poolLen,
                      let target = try String(data: bytes(poolStart + tOff, tLen), encoding: .utf8),
                      seen.insert(target).inserted else {
                    throw MPYError.invalid
                }
                if let prev = prevTarget {
                    if weight > prev.0 || (weight == prev.0 && !prev.1.utf8.lexicographicallyPrecedes(target.utf8)) {
                        throw MPYError.invalid
                    }
                }
                prevTarget = (weight, target)
            }
            edgeCursor += edgeCount
        }
        guard edgeCursor == edges else { throw MPYError.invalid }
    }

    private func sourceText(_ id: Int) throws -> String {
        let row = Self.headerSize + id * 12
        let off = try read(row, 4)
        let len = try read(row + 4, 2)
        guard (1...65535).contains(len),
              let text = try String(data: bytes(poolStart + off, len), encoding: .utf8) else {
            throw MPYError.invalid
        }
        return text
    }

    func next(_ source: String, limit: Int = 16) throws -> [(text: String, weight: Int)] {
        guard limit > 0, !source.isEmpty, sources > 0 else { return [] }
        var low = 0
        var high = sources
        var found: Int?
        while low < high {
            let mid = (low + high) / 2
            let candidate = try sourceText(mid)
            if candidate.utf8.elementsEqual(source.utf8) {
                found = mid
                break
            }
            if candidate.utf8.lexicographicallyPrecedes(source.utf8) {
                low = mid + 1
            } else {
                high = mid
            }
        }
        guard let id = found else { return [] }
        let row = Self.headerSize + id * 12
        let start = try read(row + 6, 4)
        let count = try read(row + 10, 2)
        guard (1...16).contains(count), start + count <= edges else { throw MPYError.invalid }
        let take = min(count, min(limit, 16))
        var result = [(text: String, weight: Int)]()
        result.reserveCapacity(take)
        for i in start..<(start + take) {
            let erow = edgeTableStart + i * 8
            let off = try read(erow, 4)
            let len = try read(erow + 4, 2)
            let weight = try read(erow + 6, 2)
            guard (1...65535).contains(len), (1...65535).contains(weight),
                  let text = try String(data: bytes(poolStart + off, len), encoding: .utf8) else {
                throw MPYError.invalid
            }
            result.append((text, weight))
        }
        return result
    }

    static func encode(entries: [(source: String, targets: [(String, Int)])]) throws -> Data {
        var grouped = [String: [(String, Int)]]()
        for entry in entries {
            guard (1...65535).contains(entry.source.utf8.count) else { throw MPYError.invalid }
            var best = [String: Int]()
            for (target, weight) in entry.targets {
                guard (1...65535).contains(target.utf8.count), (1...65535).contains(weight) else {
                    throw MPYError.invalid
                }
                best[target] = max(best[target] ?? 0, weight)
            }
            let sorted = best.map { ($0.key, $0.value) }.sorted { a, b in
                if a.1 != b.1 { return a.1 > b.1 }
                return a.0.utf8.lexicographicallyPrecedes(b.0.utf8)
            }.prefix(16)
            if !sorted.isEmpty {
                grouped[entry.source] = Array(sorted)
            }
        }
        let orderedSources = grouped.keys.sorted { $0.utf8.lexicographicallyPrecedes($1.utf8) }
        var pool = Data()
        var poolIndex = [String: (off: UInt32, len: UInt16)]()
        func intern(_ s: String) -> (off: UInt32, len: UInt16) {
            if let hit = poolIndex[s] { return hit }
            let off = UInt32(pool.count)
            let utf8 = Data(s.utf8)
            pool.append(utf8)
            let entry = (off, UInt16(utf8.count))
            poolIndex[s] = entry
            return entry
        }

        var sourceTable = Data()
        var edgeTable = Data()
        var edgeCursor: UInt32 = 0

        func appendLE<T: FixedWidthInteger>(_ val: T, to data: inout Data) {
            var le = val.littleEndian
            withUnsafeBytes(of: &le) { data.append(contentsOf: $0) }
        }

        for src in orderedSources {
            let targets = grouped[src] ?? []
            let sRef = intern(src)
            appendLE(sRef.off, to: &sourceTable)
            appendLE(sRef.len, to: &sourceTable)
            appendLE(edgeCursor, to: &sourceTable)
            appendLE(UInt16(targets.count), to: &sourceTable)
            for (target, weight) in targets {
                let tRef = intern(target)
                appendLE(tRef.off, to: &edgeTable)
                appendLE(tRef.len, to: &edgeTable)
                appendLE(UInt16(weight), to: &edgeTable)
            }
            edgeCursor += UInt32(targets.count)
        }

        let totalSize = Self.headerSize + sourceTable.count + edgeTable.count + pool.count
        guard totalSize <= Self.maxSize else { throw MPYError.tooLarge }

        var data = Data()
        data.reserveCapacity(totalSize)
        data.append(contentsOf: "MPA1".utf8)
        appendLE(UInt16(1), to: &data)
        appendLE(UInt16(0), to: &data)
        appendLE(UInt32(totalSize), to: &data)
        appendLE(UInt32(orderedSources.count), to: &data)
        appendLE(edgeCursor, to: &data)
        appendLE(UInt32(pool.count), to: &data)
        data.append(Data(count: 8))  // reserved zeros
        data.append(Data(count: 32)) // SHA-256 placeholder
        data.append(sourceTable)
        data.append(edgeTable)
        data.append(pool)

        let digest = Data(SHA256.hash(data: data))
        data.replaceSubrange(32..<64, with: digest)
        return data
    }
}
