import Foundation
import CryptoKit
import Darwin

enum MPYError: Error { case invalid, stale, tooLarge, unavailable }

// Shared by the host installer and the extension.
// Read-only mmap path is lock-free and safe for concurrent reads; pread fallback is locked.
final class MPYFile {
    static let maxBaseSize = 40 * 1024 * 1024
    static let maxEnglishSize = 16 * 1024 * 1024
    static let maxDomainSize = 8 * 1024 * 1024
    static let maxPersonalSize = 512 * 1024

    private let fd: Int32
    private let mappedPtr: UnsafeRawPointer?
    private let mappedLength: Int
    private let memory: Data?
    private let size: Int
    var byteSize: Int { size }
    var isMemoryMapped: Bool { mappedPtr != nil }
    private let pageSize = 16384
    private let fallbackLock = NSLock()
    private var pages = [(number: Int, data: Data)]()
    private(set) var words = 0, readings = 0, edges = 0
    private(set) var revision: UInt64 = 0
    private(set) var sha = ""
    private var readingStart: Int { 96 + words * 24 }
    private var indexStart: Int { readingStart + readings * 16 }
    private var edgeStart: Int { indexStart + readings * 16 }
    private var pool: Int { edgeStart + edges * 8 }

    init(url: URL, personal: Bool, bundled: Bool = false) throws {
        memory = nil
        let fileDesc = open(url.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC)
        guard fileDesc >= 0 else {
            fd = -1
            mappedPtr = nil
            mappedLength = 0
            size = 0
            throw MPYError.unavailable
        }
        let end = lseek(fileDesc, 0, SEEK_END)
        guard end >= 0 else {
            close(fileDesc)
            fd = -1
            mappedPtr = nil
            mappedLength = 0
            size = 0
            throw MPYError.unavailable
        }
        let fileSize = Int(end)
        size = fileSize
        let fullValidate = personal || !bundled
        if fileSize >= 96,
           let ptr = Darwin.mmap(nil, fileSize, PROT_READ, MAP_PRIVATE, fileDesc, 0),
           ptr != MAP_FAILED {
            mappedPtr = UnsafeRawPointer(ptr)
            mappedLength = fileSize
            // The mapping retains its own vnode reference until munmap; release the FD immediately.
            close(fileDesc)
            fd = -1
            if !fullValidate {
                _ = Darwin.madvise(ptr, fileSize, MADV_RANDOM)
            }
        } else {
            mappedPtr = nil
            mappedLength = 0
            fd = fileDesc
        }
        try validate(personal, full: fullValidate)
        if fullValidate, let mappedPtr {
            _ = Darwin.madvise(UnsafeMutableRawPointer(mutating: mappedPtr), mappedLength, MADV_RANDOM)
        }
    }

    init(data: Data, personal: Bool = true) throws {
        fd = -1
        mappedPtr = nil
        mappedLength = 0
        memory = Data(data)
        size = data.count
        try validate(personal, full: true)
    }

    deinit {
        if let mappedPtr, mappedLength > 0 {
            Darwin.munmap(UnsafeMutableRawPointer(mutating: mappedPtr), mappedLength)
        }
        if fd >= 0 {
            close(fd)
        }
    }

    private func withBytes<R>(_ offset: Int, _ length: Int, _ body: (UnsafeRawBufferPointer) throws -> R) throws -> R {
        guard offset >= 0, length >= 0, offset <= size - length else { throw MPYError.invalid }
        if let mappedPtr {
            return try body(UnsafeRawBufferPointer(start: mappedPtr.advanced(by: offset), count: length))
        }
        if let memory {
            return try memory.withUnsafeBytes { raw in
                try body(UnsafeRawBufferPointer(rebasing: raw[offset..<(offset + length)]))
            }
        }
        fallbackLock.lock()
        defer { fallbackLock.unlock() }
        let number = offset / pageSize
        let start = number * pageSize
        let local = offset - start
        if local + length > pageSize {
            var buffer = Data(count: length)
            let count = buffer.withUnsafeMutableBytes { pread(fd, $0.baseAddress, $0.count, off_t(offset)) }
            guard count == length else { throw MPYError.unavailable }
            return try buffer.withUnsafeBytes(body)
        }
        if pages.first?.number != number {
            if let hit = pages.firstIndex(where: { $0.number == number }) {
                let page = pages.remove(at: hit)
                pages.insert(page, at: 0)
            } else {
                if pages.count == 16 { pages.removeLast() }
                var data = Data(count: min(pageSize, size - start))
                let count = data.withUnsafeMutableBytes { pread(fd, $0.baseAddress, $0.count, off_t(start)) }
                guard count == data.count else { throw MPYError.unavailable }
                pages.insert((number, data), at: 0)
            }
        }
        return try pages[0].data.withUnsafeBytes { raw in
            try body(UnsafeRawBufferPointer(rebasing: raw[local..<(local + length)]))
        }
    }

    private func bytes(_ offset: Int, _ length: Int) throws -> Data {
        try withBytes(offset, length) { Data($0) }
    }

    private func read(_ offset: Int, _ width: Int = 4) throws -> Int {
        try withBytes(offset, width) { raw in
            switch width {
            case 1: return Int(raw[0])
            case 2: return Int(UInt16(littleEndian: raw.loadUnaligned(as: UInt16.self)))
            default: return Int(UInt32(littleEndian: raw.loadUnaligned(as: UInt32.self)))
            }
        }
    }

    private func validate(_ personal: Bool, full: Bool) throws {
        let magicOK = try withBytes(0, 4) { raw in
            raw[0] == 0x4D && raw[1] == 0x50 && raw[2] == 0x59 && raw[3] == 0x31 // "MPY1"
        }
        let reservedOK = try withBytes(40, 24) { raw in raw.allSatisfy { $0 == 0 } }
        guard (96...(personal ? Self.maxPersonalSize : Self.maxBaseSize)).contains(size),
              magicOK, try read(4, 2) == 1,
              try read(6, 1) == (personal ? 1 : 0), try read(7, 1) == 96,
              try read(8) == 1, try read(12) == size,
              reservedOK else { throw MPYError.invalid }
        revision = try withBytes(16, 8) { UInt64(littleEndian: $0.loadUnaligned(as: UInt64.self)) }
        words = try read(24)
        readings = try read(28)
        edges = try read(32)
        // u32 counts are widened to 64-bit Int before arithmetic.
        guard try pool + read(36) == size, readings >= words, revision > 0,
              personal ? edges == 0 : revision == 1 else { throw MPYError.invalid }
        let digest = try bytes(64, 32)
        sha = digest.map { String(format: "%02x", $0) }.joined()
        guard full else { return }
        var hash = SHA256()
        try withBytes(0, 64) { hash.update(bufferPointer: $0) }
        hash.update(data: Data(count: 32))
        for start in stride(from: 96, to: size, by: pageSize) {
            try withBytes(start, min(pageSize, size - start)) { hash.update(bufferPointer: $0) }
        }
        guard Data(hash.finalize()) == digest else { throw MPYError.invalid }
        var cursor = 0, edge = 0
        var previous = ""
        for id in 0..<words {
            let row = 96 + id * 24
            let word = try self.word(id)
            guard personal || !word.pinned, try read(row) == cursor, try read(row + 20) == 0,
                  previous.utf8.lexicographicallyPrecedes(word.text.utf8),
                  word.text.utf8.elementsEqual(word.text.precomposedStringWithCanonicalMapping.utf8),
                  try read(row + 12) == edge, word.bonus == (personal ? (word.pinned ? 768 : 256) : 0)
            else { throw MPYError.invalid }
            previous = word.text
            cursor += word.text.utf8.count
            edge += try successors(id).count
        }
        var last = -1, fullKey = "", shortKey = ""
        for id in 0..<readings {
            let row = readingStart + id * 16
            let owner = try wordID(id)
            let f = try key(id, false), s = try key(id, true)
            guard s.utf8.count <= f.utf8.count, s.first == f.first,
                  try read(row + 14, 2) == 0, try read(row + 4) == cursor,
                  try read(row + 8) == cursor + f.utf8.count,
                  owner == last + 1 || (owner == last && (fullKey, shortKey) < (f, s))
            else { throw MPYError.invalid }
            cursor += f.utf8.count + s.utf8.count
            last = owner
            fullKey = f
            shortKey = s
        }
        guard last == words - 1, edge == edges, pool + cursor == size else { throw MPYError.invalid }
        for short in [false, true] {
            var prior = ("", -1)
            for block in stride(from: 0, to: readings, by: 256) {
                let best = try indexed(block, short, best: true)
                var found = false
                for i in block..<min(block + 256, readings) {
                    let id = try indexed(i, short)
                    let current = (try key(id, short), id)
                    // Strict key + ID order of R in-range entries proves permutation.
                    guard prior < current, try indexed(i, short, best: true) == best,
                          try rank(id) <= rank(best) else { throw MPYError.invalid }
                    found = found || best == id
                    prior = current
                }
                guard found else { throw MPYError.invalid }
            }
        }
    }

    struct Word {
        let id: Int, text: String, freq: Int, bonus: Int, pinned: Bool
    }

    func word(_ id: Int) throws -> Word {
        guard (0..<words).contains(id) else { throw MPYError.invalid }
        let row = 96 + id * 24
        let length = try read(row + 4, 2), flags = try read(row + 6, 2), freq = try read(row + 8)
        guard (1...144).contains(length), flags <= 1, (1...Int(Int32.max)).contains(freq),
              let text = try withBytes(pool + read(row), length, { String(bytes: $0, encoding: .utf8) }) else { throw MPYError.invalid }
        return try Word(id: id, text: text, freq: freq, bonus: read(row + 18, 2), pinned: flags == 1)
    }

    func successors(_ id: Int) throws -> [(Int, Int)] {
        guard (0..<words).contains(id) else { throw MPYError.invalid }
        let row = 96 + id * 24
        let start = try read(row + 12), count = try read(row + 16, 2)
        guard count <= 16, start + count <= edges else { throw MPYError.invalid }
        var result = [(Int, Int)]()
        for i in start..<(start + count) {
            let offset = edgeStart + i * 8
            let next = try read(offset), weight = try read(offset + 4, 2)
            guard next < words, (1...1024).contains(weight), try read(offset + 6, 2) == 0,
                  !result.contains(where: { $0.0 == next }) else { throw MPYError.invalid }
            if let last = result.last, (-weight, next) <= (-last.1, last.0) { throw MPYError.invalid }
            result.append((next, weight))
        }
        return result
    }

    func indexed(_ i: Int, _ short: Bool, best: Bool = false) throws -> Int {
        guard (0..<readings).contains(i) else { throw MPYError.invalid }
        let id = try read(indexStart + ((short ? readings : 0) + i) * 8 + (best ? 4 : 0))
        guard id < readings else { throw MPYError.invalid }
        return id
    }

    func wordID(_ id: Int) throws -> Int {
        guard (0..<readings).contains(id) else { throw MPYError.invalid }
        let owner = try read(readingStart + id * 16)
        guard owner < words else { throw MPYError.invalid }
        return owner
    }

    func key(_ id: Int, _ short: Bool) throws -> String {
        guard (0..<readings).contains(id) else { throw MPYError.invalid }
        let row = readingStart + id * 16
        let length = try read(row + (short ? 13 : 12), 1)
        guard (1...64).contains(length) else { throw MPYError.invalid }
        return try withBytes(pool + read(row + (short ? 8 : 4)), length) { raw in
            guard raw.allSatisfy({ (97...122).contains($0) }) else { throw MPYError.invalid }
            return String(decoding: raw, as: UTF8.self)
        }
    }

    typealias Rank = (Int, Int, Int, Int)
    func rank(_ id: Int) throws -> Rank {
        let owner = try wordID(id)
        let row = 96 + owner * 24
        return try (read(row + 18, 2), read(row + 8), -owner, -id)
    }
}
