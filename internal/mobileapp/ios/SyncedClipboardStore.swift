import CryptoKit
import Darwin
import Foundation

final class SyncedClipboardStore {
    static let maxTextBytes = 64 * 1024
    static let ttlMs: Int64 = 300_000
    static let fileName = "synced_clipboard.json"

    private static let isBeta = (Bundle.main.bundleIdentifier ?? "").split(separator: ".").contains("beta")
    static let updatedNotificationName = "mypeless.ime.clipboard.updated" + (isBeta ? ".beta" : "")
    static let updatedNotification = updatedNotificationName as CFString

    struct Item: Codable, Equatable, Sendable {
        let id: String
        let sha256: String
        let text: String
        let preview: String
        let originName: String
        let createdAtMs: Int64
        var consumedSha256: String?

        init(
            id: String,
            sha256: String,
            text: String,
            preview: String = "",
            originName: String = "",
            createdAtMs: Int64 = SyncedClipboardStore.currentTimeMs(),
            consumedSha256: String? = nil
        ) {
            self.id = id
            self.sha256 = sha256
            self.text = text
            self.preview = preview
            self.originName = originName
            self.createdAtMs = createdAtMs
            self.consumedSha256 = consumedSha256
        }

        func isExpired(nowMs: Int64 = SyncedClipboardStore.currentTimeMs()) -> Bool {
            createdAtMs <= 0 || (nowMs - createdAtMs) >= SyncedClipboardStore.ttlMs
        }

        func remainingMs(nowMs: Int64 = SyncedClipboardStore.currentTimeMs()) -> Int64 {
            let elapsed = max(0, nowMs - createdAtMs)
            return max(0, SyncedClipboardStore.ttlMs - elapsed)
        }
    }

    private struct PersistedRecord: Codable {
        var id: String
        var sha256: String
        var text: String
        var preview: String
        var originName: String
        var createdAtMs: Int64
        var consumedSha256: String?

        enum CodingKeys: String, CodingKey {
            case id, sha256, text, preview, originName, createdAtMs, consumedSha256
        }

        func encode(to encoder: Encoder) throws {
            var container = encoder.container(keyedBy: CodingKeys.self)
            try container.encode(id, forKey: .id)
            try container.encode(sha256, forKey: .sha256)
            try container.encode(text, forKey: .text)
            try container.encode(preview, forKey: .preview)
            try container.encode(originName, forKey: .originName)
            try container.encode(createdAtMs, forKey: .createdAtMs)
            try container.encode(consumedSha256 ?? "", forKey: .consumedSha256)
        }
    }

    private struct FileStamp: Equatable {
        let inode: UInt64
        let size: UInt64
        let mtimeSec: TimeInterval
    }

    let fileURL: URL
    private let folderURL: URL
    private let lockFileURL: URL
    private let lock = NSLock()
    private var cachedRecord: PersistedRecord?
    private var cachedStamp: FileStamp?

    init(root: URL? = nil) {
        let files = FileManager.default
        var directory = root
        #if os(iOS)
        if directory == nil,
           let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let container = files.containerURL(forSecurityApplicationGroupIdentifier: group) {
            directory = container.appendingPathComponent("Library/Application Support/SyncedClipboard")
        }
        #endif
        var folder = directory ?? files.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("SyncedClipboard")
        try? files.createDirectory(at: folder, withIntermediateDirectories: true)
        if root == nil {
            var flags = URLResourceValues()
            flags.isExcludedFromBackup = true
            try? folder.setResourceValues(flags)
        }
        self.folderURL = folder
        self.fileURL = folder.appendingPathComponent(Self.fileName)
        self.lockFileURL = folder.appendingPathComponent(Self.fileName + ".lock")
    }

    static func currentTimeMs() -> Int64 {
        Int64(Date().timeIntervalSince1970 * 1000.0)
    }

    static func isValidText(_ text: String) -> Bool {
        guard !text.isEmpty, text.utf8.count <= maxTextBytes else { return false }
        return !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    static func sha256Hex(of text: String) -> String {
        let digest = SHA256.hash(data: Data(text.utf8))
        return digest.map { String(format: "%02x", $0) }.joined()
    }

    static func capUTF8(_ text: String, maxBytes: Int = maxTextBytes) -> String {
        guard maxBytes > 0 else { return "" }
        guard text.utf8.count > maxBytes else { return text }
        var bytes = 0
        var end = text.startIndex
        for idx in text.indices {
            let charBytes = text[idx].utf8.count
            if bytes + charBytes > maxBytes { break }
            bytes += charBytes
            end = text.index(after: idx)
        }
        return String(text[..<end])
    }

    static func makePreview(_ text: String, maxChars: Int = 120) -> String {
        let limit = maxChars > 0 ? maxChars : 120
        var out = ""
        out.reserveCapacity(min(text.count, limit + 1))
        var pendingSpace = false
        var count = 0
        for ch in text {
            if ch.isWhitespace || ch.isNewline {
                if count > 0 { pendingSpace = true }
                continue
            }
            if pendingSpace {
                if count + 1 >= limit {
                    out.append("…")
                    return out
                }
                out.append(" ")
                count += 1
                pendingSpace = false
            }
            if count >= limit {
                out.append("…")
                return out
            }
            out.append(ch)
            count += 1
        }
        return out
    }

    static func postUpdatedNotification() {
        CFNotificationCenterPostNotification(
            CFNotificationCenterGetDarwinNotifyCenter(),
            CFNotificationName(updatedNotification),
            nil,
            nil,
            true
        )
    }

    @discardableResult
    func save(_ item: Item, notify: Bool = true) -> Bool {
        guard Self.isValidText(item.text) else { return false }
        let normalizedSha = item.sha256.trimmingCharacters(in: .whitespacesAndNewlines)
        let resolvedSha = normalizedSha.isEmpty ? Self.sha256Hex(of: item.text) : normalizedSha
        let rawPreview = item.preview.trimmingCharacters(in: .whitespacesAndNewlines)
        let resolvedPreview = Self.makePreview(rawPreview.isEmpty ? item.text : rawPreview, maxChars: 120)
        let resolvedOrigin = item.originName.trimmingCharacters(in: .whitespacesAndNewlines)
        let resolvedCreatedAt = item.createdAtMs > 0 ? item.createdAtMs : Self.currentTimeMs()
        let explicitConsumed = item.consumedSha256?.trimmingCharacters(in: .whitespacesAndNewlines)

        let wrote = withExclusiveFileLock {
            reloadLocked()
            let preservedConsumed: String?
            if let explicit = explicitConsumed, !explicit.isEmpty {
                preservedConsumed = explicit
            } else {
                preservedConsumed = cachedRecord?.consumedSha256
            }
            let record = PersistedRecord(
                id: item.id,
                sha256: resolvedSha,
                text: item.text,
                preview: resolvedPreview,
                originName: resolvedOrigin,
                createdAtMs: resolvedCreatedAt,
                consumedSha256: preservedConsumed
            )
            return writeAtomicLocked(record)
        }
        if wrote && notify {
            Self.postUpdatedNotification()
        }
        return wrote
    }

    func activeOffer(nowMs: Int64 = SyncedClipboardStore.currentTimeMs()) -> Item? {
        withSharedFileLock {
            reloadLocked()
            guard let rec = cachedRecord else { return nil }
            guard Self.isValidText(rec.text), !rec.sha256.isEmpty, rec.createdAtMs > 0 else {
                return nil
            }
            if (nowMs - rec.createdAtMs) >= Self.ttlMs {
                return nil
            }
            let consumed = (rec.consumedSha256 ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            if !consumed.isEmpty && consumed == rec.sha256 {
                return nil
            }
            return Item(
                id: rec.id,
                sha256: rec.sha256,
                text: rec.text,
                preview: rec.preview.isEmpty ? Self.makePreview(rec.text, maxChars: 120) : rec.preview,
                originName: rec.originName,
                createdAtMs: rec.createdAtMs,
                consumedSha256: consumed.isEmpty ? nil : consumed
            )
        }
    }

    func markConsumed(_ sha256: String, notify: Bool = false) {
        let normalized = sha256.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !normalized.isEmpty else { return }
        let wrote = withExclusiveFileLock {
            reloadLocked()
            let updated: PersistedRecord
            if var existing = cachedRecord {
                existing.consumedSha256 = normalized
                updated = existing
            } else {
                updated = PersistedRecord(
                    id: "",
                    sha256: "",
                    text: "",
                    preview: "",
                    originName: "",
                    createdAtMs: 0,
                    consumedSha256: normalized
                )
            }
            return writeAtomicLocked(updated)
        }
        if wrote && notify {
            Self.postUpdatedNotification()
        }
    }

    // MARK: - Private Locking & Atomic Persistence

    private func currentStamp() -> FileStamp? {
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: fileURL.path),
              let inode = attrs[.systemFileNumber] as? UInt64 else {
            return nil
        }
        let size = (attrs[.size] as? UInt64) ?? 0
        let mtime = (attrs[.modificationDate] as? Date)?.timeIntervalSince1970 ?? 0
        return FileStamp(inode: inode, size: size, mtimeSec: mtime)
    }

    private func reloadLocked() {
        let stamp = currentStamp()
        if stamp == cachedStamp { return }
        guard let stamp else {
            cachedRecord = nil
            cachedStamp = nil
            return
        }
        do {
            let data = try Data(contentsOf: fileURL)
            cachedRecord = try JSONDecoder().decode(PersistedRecord.self, from: data)
            cachedStamp = stamp
        } catch {
            cachedRecord = nil
            cachedStamp = nil
        }
    }

    private func writeAtomicLocked(_ record: PersistedRecord) -> Bool {
        do {
            try FileManager.default.createDirectory(at: folderURL, withIntermediateDirectories: true)
            let data = try JSONEncoder().encode(record)
            let tmpURL = folderURL.appendingPathComponent(".synced_clipboard.\(UUID().uuidString).tmp")
            let fd = open(tmpURL.path, O_WRONLY | O_CREAT | O_TRUNC, 0o600)
            guard fd >= 0 else { return false }
            var writeOK = true
            data.withUnsafeBytes { raw in
                guard let base = raw.baseAddress else { return }
                var written = 0
                while written < raw.count {
                    let n = Darwin.write(fd, base.advanced(by: written), raw.count - written)
                    if n <= 0 {
                        writeOK = false
                        break
                    }
                    written += n
                }
            }
            if writeOK {
                _ = fsync(fd)
            }
            close(fd)
            guard writeOK else {
                _ = unlink(tmpURL.path)
                return false
            }
            if Darwin.rename(tmpURL.path, fileURL.path) != 0 {
                _ = unlink(tmpURL.path)
                return false
            }
            cachedRecord = record
            cachedStamp = currentStamp()
            return true
        } catch {
            cachedStamp = nil
            return false
        }
    }

    private func withExclusiveFileLock<T>(_ body: () -> T) -> T {
        lock.lock()
        defer { lock.unlock() }
        try? FileManager.default.createDirectory(at: folderURL, withIntermediateDirectories: true)
        let fd = open(lockFileURL.path, O_CREAT | O_RDWR, 0o600)
        if fd >= 0 {
            defer { close(fd) }
            _ = flock(fd, LOCK_EX)
            defer { _ = flock(fd, LOCK_UN) }
            return body()
        }
        return body()
    }

    private func withSharedFileLock<T>(_ body: () -> T) -> T {
        lock.lock()
        defer { lock.unlock() }
        let fd = open(lockFileURL.path, O_CREAT | O_RDWR, 0o600)
        if fd >= 0 {
            defer { close(fd) }
            _ = flock(fd, LOCK_SH)
            defer { _ = flock(fd, LOCK_UN) }
            return body()
        }
        return body()
    }
}
