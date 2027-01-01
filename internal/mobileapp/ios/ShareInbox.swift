import Foundation
import UniformTypeIdentifiers

final class ShareInbox {
    enum Failure: String, Error {
        case invalid, empty, unreadable, expired, too_large, too_many, no_space, no_group, mixed_content
    }
    static let notification = "com.ybbapp.mypeless.share.ready" as CFString
    static let fileLimit = 25 * 1024 * 1024
    static let batchLimit = 4 * fileLimit
    private static let fm = FileManager.default
    private let root: URL?
    private var sending: [String: FileHandle] = [:]
    var report: ((String, Failure) -> Void)?

    init(container: URL? = (Bundle.main.object(forInfoDictionaryKey: "ShareAppGroup") as? String)
        .flatMap { $0.isEmpty ? nil : FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: $0) }) {
        root = container?.appendingPathComponent("SharedIncoming", isDirectory: true)
    }

    static func valid(_ id: String) -> Bool {
        guard let uuid = UUID(uuidString: id) else { return false }
        return uuid.uuidString.lowercased() == id && uuid.uuid.6 >> 4 == 4 && uuid.uuid.8 >> 6 == 2
    }

    static func checkText(_ text: String) throws {
        guard text.utf8.count <= 65536 else { throw Failure.too_large }
        guard !text.utf8.contains(0) else { throw Failure.invalid }
        guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { throw Failure.empty }
    }

    static func safeName(_ raw: String, index: Int, suffix: String) -> String {
        let leaf = raw.split(separator: "/").last.map(String.init) ?? ""
        var name = String(leaf.unicodeScalars.filter { !CharacterSet.controlCharacters.contains($0) && !$0.properties.isBidiControl })
            .replacingOccurrences(of: "\\", with: "_").replacingOccurrences(of: ":", with: "_")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        if name == "." || name == ".." { name = "" }
        let ext = (name as NSString).pathExtension
        let selected = suffix.isEmpty ? ext : suffix
        let ending = selected.isEmpty ? "" : "." + selected
        var stem = ext.isEmpty ? name : (name as NSString).deletingPathExtension
        if ending.utf8.count > 32 { return safeName(name, index: index, suffix: "bin") }
        stem = String(decoding: stem.utf8.prefix(180 - ending.utf8.count), as: UTF8.self)
        if stem.utf8.count + ending.utf8.count > 180 { stem.removeLast() }
        if stem.isEmpty { stem = "attachment-0" + String(index) }
        return stem + ending
    }

    private static func attributes(_ url: URL, directory: Bool = false) throws -> Int {
        let attrs = try fm.attributesOfItem(atPath: url.path)
        guard attrs[.type] as? FileAttributeType == (directory ? .typeDirectory : .typeRegular),
              directory || attrs[.referenceCount] as? Int == 1,
              let size = attrs[.size] as? Int else { throw Failure.invalid }
        return size
    }

    private static func mkdir(_ url: URL) throws {
        try fm.createDirectory(at: url, withIntermediateDirectories: true)
        _ = try attributes(url, directory: true)
        #if os(iOS)
        try fm.setAttributes([.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication], ofItemAtPath: url.path)
        #endif
    }

    // The directory lock survives rename and is automatically released on process death.
    private static func lease(_ url: URL) throws -> FileHandle {
        _ = try attributes(url, directory: true)
        let fd = open(url.path, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
        guard fd >= 0 else { throw Failure.unreadable }
        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        guard flock(handle.fileDescriptor, LOCK_EX | LOCK_NB) == 0 else { throw Failure.unreadable }
        return handle
    }

    static func coordinate<T>(_ url: URL, writing: Bool, _ body: (URL) throws -> T) throws -> T {
        var error: NSError?
        var result: Result<T, Error>?
        let coordinator = NSFileCoordinator()
        if writing {
            coordinator.coordinate(writingItemAt: url, options: [], error: &error) { path in result = Result { try body(path) } }
        } else {
            coordinator.coordinate(readingItemAt: url, options: [], error: &error) { path in result = Result { try body(path) } }
        }
        if let error { throw error }
        guard let result else { throw Failure.unreadable }
        return try result.get()
    }

    private func locked<T>(_ body: (URL) throws -> T) throws -> T {
        guard var root else { throw Failure.no_group }
        try Self.mkdir(root)
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try root.setResourceValues(values)
        return try Self.coordinate(root, writing: true, body)
    }

    struct Attachment: Codable {
        let path, name, mime: String
        let size: Int
        let isImage: Bool
    }
    struct Batch: Codable {
        let version: Int
        let batchId: String
        let createdAtMs: Int64
        let text: String?
        let files: [Attachment]?
        var bytes: Int { text?.utf8.count ?? files?.reduce(0) { $0 + $1.size } ?? 0 }
        func payload() throws -> Any { try JSONSerialization.jsonObject(with: JSONEncoder().encode(self)) }
    }

    private static func read(_ dir: URL, expectedID: String? = nil) throws -> Batch {
        _ = try attributes(dir, directory: true)
        let manifest = dir.appendingPathComponent("manifest.json")
        guard try attributes(manifest) <= 524288 else { throw Failure.invalid }
        let handle = try FileHandle(forReadingFrom: manifest)
        defer { try? handle.close() }
        guard let data = try handle.read(upToCount: 524289), data.count <= 524288 else { throw Failure.invalid }
        let batch = try JSONDecoder().decode(Batch.self, from: data)
        guard batch.version == 1, batch.createdAtMs > 0, batch.batchId == (expectedID ?? dir.lastPathComponent),
              (batch.text == nil) != (batch.files == nil),
              try (JSONSerialization.jsonObject(with: data) as? NSDictionary)?.isEqual(batch.payload()) == true else { throw Failure.invalid }
        if let text = batch.text { try checkText(text) }
        if let files = batch.files {
            guard (1...9).contains(files.count) else { throw Failure.invalid }
            for (i, file) in files.enumerated() {
                guard file.path == "0" + String(i+1) + ".bin", (1...fileLimit).contains(file.size),
                      (3...127).contains(file.mime.utf8.count), !file.name.isEmpty,
                      safeName(file.name, index: i+1, suffix: "") == file.name,
                      try attributes(dir.appendingPathComponent(file.path)) == file.size else { throw Failure.invalid }
            }
            guard batch.bytes <= batchLimit else { throw Failure.too_large }
        }
        return batch
    }

    private func remove(_ dir: URL, id: String) throws {
        let trash = dir.deletingLastPathComponent().appendingPathComponent(".trash-" + id)
        try Self.fm.moveItem(at: dir, to: trash)
        try Self.fm.removeItem(at: trash)
    }

    private func scan(_ root: URL) throws -> [Batch] {
        var batches = [Batch]()
        for dir in try Self.fm.contentsOfDirectory(at: root, includingPropertiesForKeys: nil) {
            let name = dir.lastPathComponent
            if name.hasPrefix(".trash-"), Self.valid(String(name.dropFirst(7))) {
                try Self.fm.removeItem(at: dir)
            } else if name.hasPrefix(".partial-"), Self.valid(String(name.dropFirst(9))),
                      let date = try dir.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate,
                      date.timeIntervalSinceNow < -3600, let lock = try? Self.lease(dir) {
                try withExtendedLifetime(lock) { try remove(dir, id: String(name.dropFirst(9))) }
            } else if Self.valid(name) {
                do {
                    let batch = try Self.read(dir)
                    if Double(batch.createdAtMs)/1000 <= Date().timeIntervalSince1970 - 86400,
                       let lock = try? Self.lease(dir) {
                        try withExtendedLifetime(lock) { try remove(dir, id: name) }
                        report?(name, .expired)
                    } else {
                        batches.append(batch)
                    }
                } catch {
                    // Temporary protection or I/O errors must not destroy a pending share.
                    guard error is Failure || error is DecodingError || (error as NSError).code == NSFileReadNoSuchFileError else {
                        report?(name, .unreadable)
                        throw error
                    }
                    if let lock = try? Self.lease(dir) {
                        try withExtendedLifetime(lock) { try remove(dir, id: name) }
                    }
                    report?(name, error as? Failure ?? .invalid)
                }
            }
        }
        return batches.sorted { ($0.createdAtMs, $0.batchId) < ($1.createdAtMs, $1.batchId) }
    }

    func consume() throws -> [String: Any] {
        guard root != nil else { return ["root": "", "batches": [], "attemptedIds": []] }
        return try locked { root in
            let batches = try scan(root)
            let attempted = batches.map { $0.batchId }.filter { Self.fm.fileExists(atPath: root.appendingPathComponent($0 + "/attempted").path) }
            return ["root": root.path, "batches": try batches.map { try $0.payload() }, "attemptedIds": attempted]
        }
    }

    func mark(_ id: String) throws {
        guard Self.valid(id) else { throw Failure.invalid }
        try locked { root in
            let dir = root.appendingPathComponent(id)
            let batch = try Self.read(dir)
            guard sending[id] != nil || Double(batch.createdAtMs) / 1000 > Date().timeIntervalSince1970 - 86400 else {
                throw Failure.expired
            }
            let lock = try sending[id] ?? Self.lease(dir)
            try Data().write(to: dir.appendingPathComponent("attempted"), options: .atomic)
            sending[id] = lock
        }
    }

    func finish(_ id: String, outcome: String) throws {
        guard Self.valid(id), ["sent", "cancelled", "failed", "expired"].contains(outcome) else { throw Failure.invalid }
        guard root != nil else { return }
        try locked { root in
            let dir = root.appendingPathComponent(id)
            if Self.fm.fileExists(atPath: dir.path) {
                let lock = try sending[id] ?? Self.lease(dir)
                try withExtendedLifetime(lock) { try remove(dir, id: id) }
            }
            sending[id] = nil
            _ = try scan(root)
        }
    }

    final class Writer {
        let id = UUID().uuidString.lowercased()
        private let inbox: ShareInbox
        private let dir: URL
        private var lock: FileHandle?
        private var files = [Attachment]()
        private var total = 0

        init(_ inbox: ShareInbox) throws {
            self.inbox = inbox
            let partial = ".partial-" + id
            let reservation = try inbox.locked { root -> (URL, FileHandle) in
                let committed = try inbox.scan(root)
                let pending = try fm.contentsOfDirectory(atPath: root.path).filter {
                    $0.hasPrefix(".partial-") && valid(String($0.dropFirst(9)))
                }
                guard committed.count + pending.count < 3 else { throw Failure.too_many }
                let dir = root.appendingPathComponent(partial)
                try mkdir(dir)
                return (dir, try lease(dir))
            }
            (dir, lock) = reservation
        }

        func discard() {
            guard lock != nil else { return }
            try? inbox.locked { _ in try inbox.remove(dir, id: id) }
            lock = nil
        }

        // Reserve space under the root coordinator, then release it during provider I/O.
        private func reserve(_ bytes: Int, in root: URL) throws {
            let committed = try inbox.scan(root)
            guard committed.count < 3 else { throw Failure.too_many }
            var available = committed.reduce(2 * batchLimit) { $0 - $1.bytes }
            for name in try fm.contentsOfDirectory(atPath: root.path) where name != dir.lastPathComponent &&
                name.hasPrefix(".partial-") && valid(String(name.dropFirst(9))) {
                let partial = root.appendingPathComponent(name)
                _ = try attributes(partial, directory: true)
                let reservation = partial.appendingPathComponent("reserved")
                if fm.fileExists(atPath: reservation.path) {
                    guard try attributes(reservation) <= 10,
                          let count = Int(try String(contentsOf: reservation, encoding: .utf8)),
                          (0...batchLimit).contains(count) else { throw Failure.invalid }
                    available -= count
                }
            }
            guard bytes <= available else { throw Failure.no_space }
        }

        func append(_ source: URL, name: String?, type: UTType, cancelled: () -> Bool) throws {
            let index = files.count + 1
            guard index <= 9 else { throw Failure.too_many }
            let path = "0" + String(index) + ".bin"
            let target = dir.appendingPathComponent(path)
            let expected = try attributes(source)
            guard expected <= fileLimit, expected <= batchLimit - total else { throw Failure.too_large }
            try inbox.locked { root in
                try reserve(total + expected, in: root)
                try Data(String(total + expected).utf8).write(to: dir.appendingPathComponent("reserved"), options: .atomic)
            }
            try coordinate(source, writing: false) { url in
                _ = try attributes(url)
                let fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC)
                guard fd >= 0 else { throw Failure.unreadable }
                let input = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
                defer { try? input.close() }
                var metadata = stat()
                guard fstat(fd, &metadata) == 0, metadata.st_mode & S_IFMT == S_IFREG,
                      metadata.st_nlink == 1 else { throw Failure.invalid }
                guard fm.createFile(atPath: target.path, contents: nil) else { throw Failure.no_space }
                let output = try FileHandle(forWritingTo: target)
                defer { try? output.close() }
                var size = 0
                var header = Data()
                while true {
                    if cancelled() { throw CancellationError() }
                    let count = try autoreleasepool { () throws -> Int in
                        let remaining = min(fileLimit - size, batchLimit - total)
                        guard let chunk = try input.read(upToCount: min(65536, remaining + 1)), !chunk.isEmpty else { return 0 }
                        guard chunk.count <= remaining else { throw Failure.too_large }
                        guard chunk.count <= expected - size else { throw Failure.unreadable }
                        header.append(chunk.prefix(16 - header.count))
                        try output.write(contentsOf: chunk)
                        return chunk.count
                    }
                    if count == 0 { break }
                    total += count
                    size += count
                }
                try output.close()
                guard size > 0 else { throw Failure.empty }
                guard size == expected else { throw Failure.unreadable }
                let raw = name ?? url.lastPathComponent
                let extType = UTType(filenameExtension: (raw as NSString).pathExtension)
                let resolved = (type == .image || type == .data) ? (extType ?? type) : type
                let mime = resolved.preferredMIMEType ?? "application/octet-stream"
                guard (3...127).contains(mime.utf8.count) else { throw Failure.invalid }
                let matches: Bool
                switch mime {
                case "image/jpeg": matches = header.starts(with: [255, 216, 255])
                case "image/png": matches = header.starts(with: [137, 80, 78, 71, 13, 10, 26, 10])
                case "image/gif": matches = header.starts(with: "GIF87a".utf8) || header.starts(with: "GIF89a".utf8)
                case "image/heic", "image/heif":
                    matches = ["ftypheic", "ftypheix", "ftypmif1"].contains { header.dropFirst(4).starts(with: $0.utf8) }
                case "image/webp": matches = header.starts(with: "RIFF".utf8) && header.dropFirst(8).starts(with: "WEBP".utf8)
                default: matches = false
                }
                let image = matches && (extType == nil || extType == resolved)
                let conflict = !image && (type.conforms(to: .image) || extType?.conforms(to: .image) == true)
                let suffix = conflict ? "bin" : (extType == resolved ? "" : resolved.preferredFilenameExtension ?? "bin")
                let display = safeName(raw, index: index, suffix: suffix)
                files.append(Attachment(path: path, name: display, mime: conflict ? "application/octet-stream" : mime, size: size, isImage: image))
            }
        }

        func commit(text: String?) throws -> String {
            guard lock != nil, files.isEmpty == (text != nil) else { throw Failure.mixed_content }
            if let text { try checkText(text) }
            let batch = Batch(version: 1, batchId: id, createdAtMs: Int64(Date().timeIntervalSince1970 * 1000),
                              text: text, files: files.isEmpty ? nil : files)
            try inbox.locked { root in
                try reserve(batch.bytes, in: root)
                if !files.isEmpty { try fm.removeItem(at: dir.appendingPathComponent("reserved")) }
                try JSONEncoder().encode(batch).write(to: dir.appendingPathComponent("manifest.json"), options: .atomic)
                _ = try read(dir, expectedID: id)
                try fm.moveItem(at: dir, to: root.appendingPathComponent(id))
                lock = nil
            }
            return id
        }
    }
}
