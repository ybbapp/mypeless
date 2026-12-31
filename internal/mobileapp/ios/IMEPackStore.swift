import Foundation
import CryptoKit
import Security
import Darwin

protocol IMEEnvelopeStorage {
    func read() throws -> Data?
    func write(_ data: Data) throws
    func remove() throws
}

// Matches Go imepack.Recommendation JSON wire contract:
// { "id": "tech-ai-dev", "rev": "1", "bytes": 3447, "sha": "<whole-file-sha256>", "url": "https://..." }
struct RecommendedPack: Codable, Equatable {
    let id: String
    let rev: String
    let bytes: Int
    let sha: String
    let url: String
}

// Matches cross-platform ime-base-manifest.json (schema = 1):
// { "schema": 1, "version": "v2-...", "tier": "full", "packs": [ ... ], "optional_packs": [ ... ] }
struct BasePackEntry: Codable, Equatable {
    let id: String
    let file: String
    let format: String
    let bytes: Int
    let sha256: String
    let path: String?

    init(id: String, file: String, format: String, bytes: Int, sha256: String, path: String? = nil) {
        self.id = id
        self.file = file
        self.format = format
        self.bytes = bytes
        self.sha256 = sha256
        self.path = path
    }

    private func matchesSpec(_ spec: (file: String, format: String, minBytes: Int, maxBytes: Int)) -> Bool {
        guard file == spec.file,
              format == spec.format,
              (spec.minBytes...spec.maxBytes).contains(bytes),
              IMEPackStore.validSHA256(sha256) else {
            return false
        }
        if let path {
            guard path == "/api/compute/ime/packs/\(spec.file)" else {
                return false
            }
        }
        return true
    }

    var isValid: Bool {
        guard let spec = IMEPackStore.basePackSpecs[id] else { return false }
        return matchesSpec(spec)
    }

    var isValidOptional: Bool {
        guard let spec = IMEPackStore.optionalPackSpecs[id] else { return false }
        return matchesSpec(spec)
    }

    var isValidAny: Bool {
        isValid || isValidOptional
    }
}

struct BasePackManifest: Codable, Equatable {
    let schema: Int
    let version: String
    let tier: String
    let packs: [BasePackEntry]
    let optionalPacks: [BasePackEntry]?

    enum CodingKeys: String, CodingKey {
        case schema
        case version
        case tier
        case packs
        case optionalPacks = "optional_packs"
    }

    init(
        schema: Int,
        version: String,
        tier: String,
        packs: [BasePackEntry],
        optionalPacks: [BasePackEntry]? = nil
    ) {
        self.schema = schema
        self.version = version
        self.tier = tier
        self.packs = packs
        self.optionalPacks = optionalPacks
    }

    var isValid: Bool {
        guard schema == IMEPackStore.baseManifestSchema,
              tier == "full",
              IMEPackStore.validManifestVersion(version),
              packs.count == IMEPackStore.requiredBasePackIDs.count else {
            return false
        }
        var seen = Set<String>()
        for entry in packs {
            guard entry.isValid, seen.insert(entry.id).inserted else {
                return false
            }
        }
        guard seen == Set(IMEPackStore.requiredBasePackIDs) else {
            return false
        }
        if let optionalPacks {
            var seenOptional = Set<String>()
            for entry in optionalPacks {
                guard entry.isValidOptional, seenOptional.insert(entry.id).inserted else {
                    return false
                }
            }
        }
        return true
    }

    func entry(id: String) -> BasePackEntry? {
        if let core = packs.first(where: { $0.id == id }) {
            return core
        }
        return optionalPacks?.first(where: { $0.id == id })
    }

    func optionalEntry(id: String) -> BasePackEntry? {
        optionalPacks?.first(where: { $0.id == id })
    }

    var allEntries: [BasePackEntry] {
        packs + (optionalPacks ?? [])
    }
}

// Matches Desktop LAN HTTP `/api/compute/ime/domains/manifest`:
// { "schema": 1, "revision": "u-...", "packs": [ { "id": "user-...", "file": "user-....pack", "bytes": ..., "sha256": "...", "path": "/api/compute/ime/domains/user-....pack" } ] }
struct UserDomainPackEntry: Codable, Equatable {
    let id: String
    let file: String
    let bytes: Int
    let sha256: String
    let path: String?

    init(id: String, file: String, bytes: Int, sha256: String, path: String? = nil) {
        self.id = id
        self.file = file
        self.bytes = bytes
        self.sha256 = sha256
        self.path = path
    }

    var isValid: Bool {
        guard IMEPackStore.validUserDomainID(id),
              file == "\(id).pack",
              (96...MPYFile.maxDomainSize).contains(bytes),
              IMEPackStore.validSHA256(sha256) else {
            return false
        }
        if let path {
            guard path == "/api/compute/ime/domains/\(file)" else {
                return false
            }
        }
        return true
    }
}

struct UserDomainsManifest: Codable, Equatable {
    let schema: Int
    let revision: String
    let packs: [UserDomainPackEntry]

    var isValid: Bool {
        guard schema == 1,
              IMEPackStore.validManifestVersion(revision),
              packs.count <= IMEPackStore.maxDomainPacks else {
            return false
        }
        var seen = Set<String>()
        for entry in packs {
            guard entry.isValid, seen.insert(entry.id).inserted else {
                return false
            }
        }
        return true
    }
}

struct BaseSyncMeta: Codable, Equatable {
    var lastSyncAt: Int64
    var lastSyncSource: String
    var lastError: String

    static let empty = BaseSyncMeta(lastSyncAt: 0, lastSyncSource: "seed", lastError: "")
}

#if os(iOS)
private struct IMEKeychain: IMEEnvelopeStorage {
    let account: String

    init(account: String = "personal-ime.v1") {
        self.account = account
    }

    private func query() throws -> [String: Any] {
        var item = try IMEStore.query(account)
        item[kSecAttrSynchronizable as String] = false
        return item
    }

    func read() throws -> Data? {
        var item = try query()
        item[kSecReturnData as String] = true
        var value: CFTypeRef?
        let status = SecItemCopyMatching(item as CFDictionary, &value)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let bytes = value as? Data else { throw MPYError.unavailable }
        return bytes
    }

    func remove() throws {
        let status = SecItemDelete(try query() as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw MPYError.unavailable }
    }

    func write(_ data: Data) throws {
        var item = try query()
        let fields: [String: Any] = [kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleWhenUnlockedThisDeviceOnly]
        var status = SecItemUpdate(item as CFDictionary, fields as CFDictionary)
        if status == errSecItemNotFound {
            item.merge(fields) { _, new in new }
            status = SecItemAdd(item as CFDictionary, nil)
        }
        guard status == errSecSuccess else { throw MPYError.unavailable }
    }
}
#endif

struct IMEPackStore {
    static let writer = DispatchQueue(label: "mypeless.ime.pack.writer", qos: .utility)
    static let maxDomainPacks = 4
    static let baseManifestSchema = 1
    static let maxBaseManifestBytes = 32 * 1024
    static let maxBaseZhBytes = 48 * 1024 * 1024
    static let maxBaseSidecarBytes = 16 * 1024 * 1024
    static let maxLMBytes = 68 * 1024 * 1024
    static let requiredBasePackIDs = ["base-zh", "base-en", "assoc-zh"]
    static let cloudPrimaryBaseURL = "https://github.com/ybbapp/mypeless/releases/download/ime-packs-latest/"
    static let cloudFallbackBaseURL = "https://github.com/ybbapp/mypeless/releases/latest/download/"
    static let cloudBaseURL = cloudPrimaryBaseURL
    static let cloudBaseURLs = [cloudPrimaryBaseURL, cloudFallbackBaseURL]
    static let basePacksUpdatedNotificationName = MypelessBundleIdentity.notificationName("mypeless.ime.basepacks.updated")
    static let basePacksUpdatedNotification = basePacksUpdatedNotificationName as CFString
    static let basePackSpecs: [String: (file: String, format: String, minBytes: Int, maxBytes: Int)] = [
        "base-zh": (file: "base-zh.pack", format: "mpy1", minBytes: 96, maxBytes: maxBaseZhBytes),
        "base-en": (file: "base-en.pack", format: "mpy1", minBytes: 96, maxBytes: maxBaseSidecarBytes),
        "assoc-zh": (file: "assoc-zh.pack", format: "mpa1", minBytes: 64, maxBytes: maxBaseSidecarBytes)
    ]
    static let optionalPackSpecs: [String: (file: String, format: String, minBytes: Int, maxBytes: Int)] = [
        "lm-zh": (file: "lm-zh.pack", format: "mlm1", minBytes: LanguageModelPack.headerSize, maxBytes: maxLMBytes)
    ]

    static func postBasePacksUpdatedNotification() {
        CFNotificationCenterPostNotification(
            CFNotificationCenterGetDarwinNotifyCenter(),
            CFNotificationName(basePacksUpdatedNotification),
            nil,
            nil,
            true
        )
    }

    private let root: URL?
    private let domainsRootOverride: URL?
    private let baseRootOverride: URL?
    private let keychain: IMEEnvelopeStorage
    private let manifestKeychain: IMEEnvelopeStorage?
    private let userDomainsKeychain: IMEEnvelopeStorage?
    private let files = FileManager.default
    private let limit = 48 * 1024
    private let manifestLimit = 8 * 1024

    init(
        root: URL?,
        keychain: IMEEnvelopeStorage,
        manifestKeychain: IMEEnvelopeStorage? = nil,
        domainsRoot: URL? = nil,
        baseRoot: URL? = nil,
        userDomainsKeychain: IMEEnvelopeStorage? = nil
    ) {
        self.root = root
        self.keychain = keychain
        self.manifestKeychain = manifestKeychain
        self.domainsRootOverride = domainsRoot
        self.baseRootOverride = baseRoot
        self.userDomainsKeychain = userDomainsKeychain
    }

    #if os(iOS)
    // Both targets get the same value after checking both embedded profiles.
    // A temporarily inaccessible group must never resurrect a Keychain snapshot.
    init() throws {
        keychain = IMEKeychain(account: "personal-ime.v1")
        manifestKeychain = IMEKeychain(account: "recommended-packs.v1")
        userDomainsKeychain = IMEKeychain(account: "user-domains.v1")
        domainsRootOverride = nil
        baseRootOverride = nil
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String {
            guard let container = files.containerURL(forSecurityApplicationGroupIdentifier: group) else {
                throw MPYError.unavailable
            }
            root = container.appendingPathComponent("Library/Application Support/IME", isDirectory: true)
        } else { root = nil }
    }
    #endif

    var domainsDirectory: URL? {
        if let domainsRootOverride { return domainsRootOverride }
        if let root { return root.appendingPathComponent("domains", isDirectory: true) }
        guard let support = files.urls(for: .applicationSupportDirectory, in: .userDomainMask).first else { return nil }
        return support.appendingPathComponent("IME/domains", isDirectory: true)
    }

    private var baseDirectoryURL: URL? {
        if let baseRootOverride { return baseRootOverride }
        if let root { return root.appendingPathComponent("base", isDirectory: true) }
        guard let support = files.urls(for: .applicationSupportDirectory, in: .userDomainMask).first else { return nil }
        return support.appendingPathComponent("IME/base", isDirectory: true)
    }

    var baseDirectory: URL? {
        try? ensureBaseDirectory()
    }

    @discardableResult
    func ensureBaseDirectory() throws -> URL {
        guard var dir = baseDirectoryURL else { throw MPYError.unavailable }
        try files.createDirectory(at: dir, withIntermediateDirectories: true)
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try dir.setResourceValues(values)
        return dir
    }

    private struct Active: Codable, Equatable {
        var source = ""
        var epoch: UInt64 = 0
        var data: Data?
        var blockedRevision: UInt64?
    }

    private func valid(_ source: String) -> Bool {
        source.utf8.count == 32 && source.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }

    static func validPackID(_ id: String) -> Bool {
        (1...64).contains(id.utf8.count) && id.utf8.allSatisfy { b in
            (97...122).contains(b) || (48...57).contains(b) || b == 45
        }
    }

    // Matches ^user-[a-z0-9-]{1,48}$
    static func validUserDomainID(_ id: String) -> Bool {
        guard id.hasPrefix("user-") else { return false }
        let suffix = id.dropFirst(5)
        let len = suffix.utf8.count
        guard (1...48).contains(len) else { return false }
        return suffix.utf8.allSatisfy { b in
            (97...122).contains(b) || (48...57).contains(b) || b == 45
        }
    }

    static func parseUserDomainsManifest(from data: Data) throws -> UserDomainsManifest {
        guard !data.isEmpty, data.count <= maxBaseManifestBytes else {
            throw MPYError.invalid
        }
        let manifest: UserDomainsManifest
        do {
            manifest = try JSONDecoder().decode(UserDomainsManifest.self, from: data)
        } catch {
            throw MPYError.invalid
        }
        guard manifest.isValid else {
            throw MPYError.invalid
        }
        return manifest
    }

    // O(1) 32-byte MPY1 header reader for wordCountEstimate (offset 24..<28, UInt32 LE).
    static func readMPY1WordCount(at url: URL) -> Int? {
        let fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC)
        guard fd >= 0 else { return nil }
        defer { close(fd) }
        var st = stat()
        guard fstat(fd, &st) == 0,
              (st.st_mode & S_IFMT) == S_IFREG,
              st.st_size >= 96 else {
            return nil
        }
        var buf = [UInt8](repeating: 0, count: 32)
        let n = pread(fd, &buf, 32, 0)
        guard n == 32 else { return nil }
        return parseMPY1WordCount(buf)
    }

    static func readMPY1WordCount(data: Data) -> Int? {
        guard data.count >= 96 else { return nil }
        return parseMPY1WordCount(Array(data.prefix(32)))
    }

    private static func parseMPY1WordCount(_ buf: [UInt8]) -> Int? {
        guard buf.count >= 32,
              buf[0] == 0x4D, buf[1] == 0x50, buf[2] == 0x59, buf[3] == 0x31, // "MPY1"
              (UInt16(buf[4]) | (UInt16(buf[5]) << 8)) == 1,
              buf[7] == 96 else {
            return nil
        }
        let words = UInt32(buf[24])
            | (UInt32(buf[25]) << 8)
            | (UInt32(buf[26]) << 16)
            | (UInt32(buf[27]) << 24)
        return Int(words)
    }

    static func validRev(_ rev: String) -> Bool {
        guard let value = UInt64(rev), value > 0 else { return false }
        return String(value) == rev
    }

    static func validSHA256(_ sha: String) -> Bool {
        sha.utf8.count == 64 && sha.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }

    static func validManifestVersion(_ version: String) -> Bool {
        guard (1...128).contains(version.utf8.count),
              !version.contains(".."),
              !version.contains("/"),
              !version.contains("\\") else {
            return false
        }
        return version.utf8.allSatisfy { b in
            (b >= 0x21 && b <= 0x7E)
        }
    }

    static func parseBaseManifest(from data: Data) throws -> BasePackManifest {
        guard !data.isEmpty, data.count <= maxBaseManifestBytes else {
            throw MPYError.invalid
        }
        let manifest: BasePackManifest
        do {
            manifest = try JSONDecoder().decode(BasePackManifest.self, from: data)
        } catch {
            throw MPYError.invalid
        }
        guard manifest.isValid else {
            throw MPYError.invalid
        }
        return manifest
    }

    // Zero-OOM streaming verification using 64 KiB chunks.
    // Validates regular file status (rejecting symlinks), exact byte count,
    // 4-byte format magic ("MPY1" / "MPA1" / "MLM1"), and whole-file lowercase SHA-256.
    static func verifyPackFile(at url: URL, expectedBytes: Int, expectedSHA256: String, format: String) throws {
        guard expectedBytes > 0, validSHA256(expectedSHA256) else {
            throw MPYError.invalid
        }
        let expectedMagic: [UInt8]
        switch format {
        case "mpy1": expectedMagic = [0x4D, 0x50, 0x59, 0x31] // "MPY1"
        case "mpa1": expectedMagic = [0x4D, 0x50, 0x41, 0x31] // "MPA1"
        case "mlm1": expectedMagic = [0x4D, 0x4C, 0x4D, 0x31] // "MLM1"
        default: throw MPYError.invalid
        }
        guard expectedBytes >= expectedMagic.count else {
            throw MPYError.invalid
        }
        let fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC)
        guard fd >= 0 else {
            if errno == ELOOP { throw MPYError.invalid }
            throw MPYError.unavailable
        }
        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        defer { try? handle.close() }
        var st = stat()
        guard fstat(fd, &st) == 0 else {
            throw MPYError.unavailable
        }
        guard (st.st_mode & S_IFMT) == S_IFREG, st.st_size == off_t(expectedBytes) else {
            throw MPYError.invalid
        }
        let chunkSize = 64 * 1024
        var hasher = SHA256()
        var totalRead = 0
        var headerBytes = [UInt8]()
        headerBytes.reserveCapacity(expectedMagic.count)
        while true {
            let chunk: Data?
            do {
                chunk = try autoreleasepool {
                    try handle.read(upToCount: chunkSize)
                }
            } catch {
                throw MPYError.unavailable
            }
            guard let data = chunk, !data.isEmpty else { break }
            if headerBytes.count < expectedMagic.count {
                let need = expectedMagic.count - headerBytes.count
                headerBytes.append(contentsOf: data.prefix(need))
            }
            totalRead += data.count
            guard totalRead <= expectedBytes else {
                throw MPYError.invalid
            }
            hasher.update(data: data)
        }
        guard totalRead == expectedBytes, headerBytes == expectedMagic else {
            throw MPYError.invalid
        }
        let digest = Data(hasher.finalize()).map { String(format: "%02x", $0) }.joined()
        guard digest == expectedSHA256 else {
            throw MPYError.invalid
        }
    }

    // MARK: - Synced Base Packs (App Group or container Application Support)

    func baseManifestStamp() -> String {
        guard let dir = baseDirectoryURL else { return "" }
        var st = stat()
        let path = dir.appendingPathComponent("manifest.json").path
        let manifestPart: String
        if stat(path, &st) == 0 {
            manifestPart = "\(st.st_ino):\(st.st_mtimespec.tv_sec):\(st.st_mtimespec.tv_nsec):\(st.st_size)"
        } else {
            manifestPart = ""
        }
        var lmSt = stat()
        let lmPath = dir.appendingPathComponent("lm-zh.pack").path
        let lmPart: String
        if stat(lmPath, &lmSt) == 0 {
            lmPart = "|lm:\(lmSt.st_ino):\(lmSt.st_mtimespec.tv_sec):\(lmSt.st_mtimespec.tv_nsec):\(lmSt.st_size)"
        } else {
            lmPart = ""
        }
        if manifestPart.isEmpty && lmPart.isEmpty { return "" }
        return manifestPart + lmPart
    }

    func installedOptionalPackURL(id: String) -> URL? {
        guard let spec = Self.optionalPackSpecs[id], let dir = baseDirectoryURL else {
            return nil
        }
        let url = dir.appendingPathComponent(spec.file)
        var st = stat()
        guard lstat(url.path, &st) == 0,
              (st.st_mode & S_IFMT) == S_IFREG else {
            return nil
        }
        if let entry = installedBaseManifest()?.optionalEntry(id: id) {
            return st.st_size == off_t(entry.bytes) ? url : nil
        }
        guard (off_t(spec.minBytes)...off_t(spec.maxBytes)).contains(st.st_size) else {
            return nil
        }
        if spec.format == "mlm1" {
            return LanguageModelPack.readHeaderSHA(at: url) != nil ? url : nil
        }
        return url
    }

    func readSyncMeta() -> BaseSyncMeta {
        guard let dir = baseDirectoryURL else { return .empty }
        let url = dir.appendingPathComponent("sync-meta.json")
        var st = stat()
        guard lstat(url.path, &st) == 0,
              (st.st_mode & S_IFMT) == S_IFREG,
              st.st_size > 0, st.st_size <= 4096,
              let data = try? Data(contentsOf: url),
              let meta = try? JSONDecoder().decode(BaseSyncMeta.self, from: data) else {
            return .empty
        }
        return meta
    }

    func writeSyncMeta(_ meta: BaseSyncMeta) {
        guard let dir = try? ensureBaseDirectory(),
              let data = try? JSONEncoder().encode(meta),
              data.count <= 4096 else {
            return
        }
        let dest = dir.appendingPathComponent("sync-meta.json")
        let temp = dir.appendingPathComponent(".sync-meta.\(UUID().uuidString).tmp")
        defer { try? files.removeItem(at: temp) }
        var options: Data.WritingOptions = [.withoutOverwriting]
        #if os(iOS)
        options.insert(.completeFileProtectionUntilFirstUserAuthentication)
        #endif
        guard (try? data.write(to: temp, options: options)) != nil else { return }
        _ = rename(temp.path, dest.path)
    }

    func personalWordCount() -> Int {
        guard let active = try? read(), !active.source.isEmpty, active.blockedRevision == nil else {
            return 0
        }
        if let root {
            return Self.readMPY1WordCount(at: path(root, active.source)) ?? 0
        }
        guard let data = active.data else { return 0 }
        return Self.readMPY1WordCount(data: data) ?? 0
    }

    /// Builds the exact O(1) `imeDictStatus` JSON dictionary matching r83 Section 2.1.
    func dictStatusSnapshot(
        bundledBaseZhURL: URL?,
        lexiconStore: UserLexiconStore? = nil,
        unsyncedLocalCount: Int? = nil,
        syncing: Bool
    ) -> [String: Any] {
        let manifest = installedBaseManifest()
        let isFull = manifest.map { hasCompleteBasePacks(for: $0) } ?? false
        let tier = isFull ? "full" : "seed"
        let version = isFull ? (manifest?.version ?? "seed") : "seed"

        let wordCountEstimate: Int
        if isFull, let fullURL = installedBasePackURL(id: "base-zh"),
           let count = Self.readMPY1WordCount(at: fullURL) {
            wordCountEstimate = count
        } else if !isFull, let bundledBaseZhURL,
                  let count = Self.readMPY1WordCount(at: bundledBaseZhURL) {
            wordCountEstimate = count
        } else {
            wordCountEstimate = isFull ? 260_000 : 20_000
        }

        let lmURL = installedOptionalPackURL(id: "lm-zh")
        let lmInstalled = lmURL != nil
        let lmVersion: String
        if let opt = manifest?.optionalEntry(id: "lm-zh"), lmInstalled {
            lmVersion = String(opt.sha256.prefix(12))
        } else if let lmURL, let headerSHA = LanguageModelPack.readHeaderSHA(at: lmURL) {
            lmVersion = String(headerSHA.prefix(12))
        } else {
            lmVersion = ""
        }

        let syncedPersonal = personalWordCount()
        let unsyncedLocal = unsyncedLocalCount ?? (lexiconStore?.unsyncedWordCount() ?? 0)
        let personalCount = syncedPersonal + unsyncedLocal

        let domainNames = installedDomainURLs().map { $0.deletingPathExtension().lastPathComponent }
        let meta = readSyncMeta()
        let lastSyncSource: String
        if !isFull && meta.lastSyncAt == 0 {
            lastSyncSource = "seed"
        } else if meta.lastSyncSource.isEmpty {
            lastSyncSource = isFull ? "lan" : "seed"
        } else {
            lastSyncSource = meta.lastSyncSource
        }

        return [
            "tier": tier,
            "version": version,
            "wordCountEstimate": wordCountEstimate,
            "lmInstalled": lmInstalled,
            "lmVersion": lmVersion,
            "personalCount": personalCount,
            "domainCount": domainNames.count,
            "domainNames": domainNames,
            "syncing": syncing,
            "lastSyncAt": meta.lastSyncAt,
            "lastSyncSource": lastSyncSource,
            "lastError": meta.lastError
        ]
    }

    func installedBaseManifest() -> BasePackManifest? {
        guard let dir = baseDirectoryURL else { return nil }
        let url = dir.appendingPathComponent("manifest.json")
        var st = stat()
        guard lstat(url.path, &st) == 0,
              (st.st_mode & S_IFMT) == S_IFREG,
              st.st_size > 0,
              st.st_size <= off_t(Self.maxBaseManifestBytes),
              let data = try? Data(contentsOf: url) else {
            return nil
        }
        return try? Self.parseBaseManifest(from: data)
    }

    func hasCompleteBasePacks(for manifest: BasePackManifest) -> Bool {
        guard manifest.isValid, let dir = baseDirectoryURL else { return false }
        for entry in manifest.packs {
            let fileURL = dir.appendingPathComponent(entry.file)
            var st = stat()
            guard lstat(fileURL.path, &st) == 0,
                  (st.st_mode & S_IFMT) == S_IFREG,
                  st.st_size == off_t(entry.bytes) else {
                return false
            }
        }
        return true
    }

    func installedBasePackURL(id: String) -> URL? {
        guard let manifest = installedBaseManifest(),
              let entry = manifest.entry(id: id),
              let dir = baseDirectoryURL else {
            return nil
        }
        let url = dir.appendingPathComponent(entry.file)
        var st = stat()
        guard lstat(url.path, &st) == 0,
              (st.st_mode & S_IFMT) == S_IFREG,
              st.st_size == off_t(entry.bytes) else {
            return nil
        }
        return url
    }

    func basePackPartURL(for entry: BasePackEntry) -> URL? {
        guard entry.isValidAny, let dir = baseDirectory else { return nil }
        return dir.appendingPathComponent(entry.file + ".part")
    }

    func cleanupBasePackPartFiles() {
        guard let dir = baseDirectoryURL,
              let entries = try? files.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil) else {
            return
        }
        for url in entries where url.pathExtension == "part" || url.lastPathComponent.hasPrefix(".") {
            try? files.removeItem(at: url)
        }
    }

    func commitBasePackFile(id: String, tempFileURL: URL, entry: BasePackEntry) throws {
        guard id == entry.id, entry.isValidAny else {
            throw MPYError.invalid
        }
        let dir = try ensureBaseDirectory()
        let dest = dir.appendingPathComponent(entry.file)
        try Self.verifyPackFile(at: tempFileURL, expectedBytes: entry.bytes, expectedSHA256: entry.sha256, format: entry.format)

        let sameDirectory = tempFileURL.deletingLastPathComponent().standardizedFileURL == dir.standardizedFileURL
        if sameDirectory {
            let fd = open(tempFileURL.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC)
            guard fd >= 0 else { throw MPYError.unavailable }
            let syncResult = fsync(fd)
            close(fd)
            guard syncResult == 0 else { throw MPYError.unavailable }
            guard rename(tempFileURL.path, dest.path) == 0 else { throw MPYError.unavailable }
            #if os(iOS)
            try? files.setAttributes([.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication], ofItemAtPath: dest.path)
            #endif
            return
        }

        let staged = dir.appendingPathComponent(".\(entry.file).\(UUID().uuidString).tmp")
        defer { try? files.removeItem(at: staged) }
        guard files.createFile(atPath: staged.path, contents: nil, attributes: nil) else {
            throw MPYError.unavailable
        }
        #if os(iOS)
        try? files.setAttributes([.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication], ofItemAtPath: staged.path)
        #endif
        let srcFD = open(tempFileURL.path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC)
        guard srcFD >= 0 else { throw MPYError.unavailable }
        let srcHandle = FileHandle(fileDescriptor: srcFD, closeOnDealloc: true)
        defer { try? srcHandle.close() }
        let dstHandle = try FileHandle(forWritingTo: staged)
        do {
            let chunkSize = 64 * 1024
            while true {
                let data = try autoreleasepool {
                    try srcHandle.read(upToCount: chunkSize)
                }
                guard let data, !data.isEmpty else { break }
                try autoreleasepool {
                    try dstHandle.write(contentsOf: data)
                }
            }
            try dstHandle.synchronize()
            try dstHandle.close()
        } catch {
            try? dstHandle.close()
            throw MPYError.unavailable
        }
        try Self.verifyPackFile(at: staged, expectedBytes: entry.bytes, expectedSHA256: entry.sha256, format: entry.format)
        guard rename(staged.path, dest.path) == 0 else {
            throw MPYError.unavailable
        }
    }

    func commitBaseManifest(_ manifest: BasePackManifest) throws {
        guard manifest.isValid else {
            throw MPYError.invalid
        }
        let dir = try ensureBaseDirectory()
        guard hasCompleteBasePacks(for: manifest) else {
            throw MPYError.invalid
        }
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys]
        let data = try encoder.encode(manifest)
        guard data.count <= Self.maxBaseManifestBytes else {
            throw MPYError.tooLarge
        }
        let dest = dir.appendingPathComponent("manifest.json")
        let temp = dir.appendingPathComponent(".manifest.\(UUID().uuidString).tmp")
        defer { try? files.removeItem(at: temp) }
        var options: Data.WritingOptions = [.withoutOverwriting]
        #if os(iOS)
        options.insert(.completeFileProtectionUntilFirstUserAuthentication)
        #endif
        try data.write(to: temp, options: options)
        let handle = try FileHandle(forWritingTo: temp)
        try handle.synchronize()
        try handle.close()
        guard rename(temp.path, dest.path) == 0 else {
            throw MPYError.unavailable
        }
    }

    static func validDomainURL(_ raw: String) -> Bool {
        guard !raw.isEmpty, raw.utf8.count <= 512,
              let components = URLComponents(string: raw),
              components.scheme == "https",
              let host = components.host, !host.isEmpty,
              components.user == nil, components.password == nil else {
            return false
        }
        return true
    }

    private func read() throws -> Active {
        let data: Data
        if let root {
            do { data = try Data(contentsOf: root.appendingPathComponent("active")) }
            catch CocoaError.fileReadNoSuchFile { return Active() }
        } else {
            guard let envelope = try keychain.read() else { return Active() }
            data = envelope
        }
        let active = try PropertyListDecoder().decode(Active.self, from: data)
        guard active.source.isEmpty || valid(active.source), (active.data?.count ?? 0) <= limit,
              root == nil || active.data == nil else { throw MPYError.invalid }
        return active
    }

    private func path(_ root: URL, _ source: String) -> URL {
        root.appendingPathComponent(source).appendingPathComponent("personal-ime.pack")
    }

    private func load(_ active: Active) throws -> MPYFile? {
        guard !active.source.isEmpty else { return nil }
        if let root {
            let url = path(root, active.source)
            if access(url.path, F_OK) != 0 && errno == ENOENT { return nil }
            return try MPYFile(url: url, personal: true)
        }
        guard let data = active.data else { return nil }
        return try MPYFile(data: data)
    }

    // Lightweight change token used by the keyboard worker to avoid re-hashing
    // personal-ime.pack on every keystroke or composing session.
    func fastStamp() -> String {
        if let root {
            var stActive = stat()
            let activePath = root.appendingPathComponent("active").path
            guard stat(activePath, &stActive) == 0 else { return "none" }
            let base = "\(stActive.st_ino):\(stActive.st_mtimespec.tv_sec):\(stActive.st_mtimespec.tv_nsec):\(stActive.st_size)"
            guard let active = try? read(), !active.source.isEmpty, active.blockedRevision == nil else {
                return "empty:\(base)"
            }
            var stPack = stat()
            let packPath = path(root, active.source).path
            guard stat(packPath, &stPack) == 0 else { return "missing:\(base)" }
            return "\(base)|\(active.source):\(stPack.st_ino):\(stPack.st_mtimespec.tv_sec):\(stPack.st_mtimespec.tv_nsec):\(stPack.st_size)"
        }
        guard let active = try? read(), !active.source.isEmpty, active.blockedRevision == nil, let data = active.data else {
            return "kc-none"
        }
        let rev: UInt64 = data.count >= 24 ? data[16..<24].withUnsafeBytes {
            UInt64(littleEndian: $0.loadUnaligned(as: UInt64.self))
        } : 0
        let prefixHex = data.count >= 72 ? data[64..<72].map { String(format: "%02x", $0) }.joined() : ""
        return "kc:\(active.source):\(active.epoch):\(rev):\(data.count):\(prefixHex)"
    }

    // Read-only extension entry point. Recheck selection around the open so a
    // concurrent switch cannot attach a previous source's handle to a new edit.
    func snapshot() throws -> MPYFile? {
        let active = try read()
        guard active.blockedRevision == nil else { return nil }
        let pack = try load(active)
        if root != nil, try read() != active { return nil }
        return pack
    }

    private func publish(_ data: Data, at url: URL, pack: Bool = false, personal: Bool = true) throws {
        var directory = url.deletingLastPathComponent()
        var options: Data.WritingOptions = [.withoutOverwriting]
        #if os(iOS)
        options.insert(.completeFileProtection)
        #endif
        try files.createDirectory(at: directory, withIntermediateDirectories: true)
        var attributes = URLResourceValues()
        attributes.isExcludedFromBackup = true
        try directory.setResourceValues(attributes)
        let temp = directory.appendingPathComponent(UUID().uuidString)
        defer { try? files.removeItem(at: temp) }
        try data.write(to: temp, options: options)
        let handle = try FileHandle(forWritingTo: temp)
        try handle.synchronize()
        try handle.close()
        if pack { _ = try MPYFile(url: temp, personal: personal) }
        guard rename(temp.path, url.path) == 0 else { throw MPYError.unavailable }
    }

    private func save(_ active: Active) throws {
        let data = try PropertyListEncoder().encode(active)
        if let root {
            try publish(data, at: root.appendingPathComponent("active"))
            return
        }
        try keychain.write(data)
    }

    private func removeFile(_ source: String) throws {
        guard let root, !source.isEmpty else { return }
        if unlink(path(root, source).path) != 0 && errno != ENOENT { throw MPYError.unavailable }
    }

    // MARK: - Recommended & LAN User Domain Packs (App Group or Free-Account Shared Keychain)

    private var userDomainsManifestFileURL: URL? {
        if let root {
            return root.appendingPathComponent("user-domains.json")
        }
        if let domainsRootOverride {
            return domainsRootOverride.appendingPathComponent("user-domains.json")
        }
        return nil
    }

    private func hasUserDomainsManifest() -> Bool {
        if let url = userDomainsManifestFileURL {
            return files.fileExists(atPath: url.path)
        }
        return (try? userDomainsKeychain?.read()) != nil
    }

    func installedUserDomainsManifest() -> UserDomainsManifest? {
        let data: Data?
        if let url = userDomainsManifestFileURL {
            data = try? Data(contentsOf: url)
        } else {
            data = try? userDomainsKeychain?.read()
        }
        guard let data, data.count <= Self.maxBaseManifestBytes else { return nil }
        return try? Self.parseUserDomainsManifest(from: data)
    }

    func userDomainPacks() -> [UserDomainPackEntry] {
        installedUserDomainsManifest()?.packs ?? []
    }

    func saveUserDomainsManifest(_ manifest: UserDomainsManifest) throws {
        guard manifest.isValid else { throw MPYError.invalid }
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys]
        let data = try encoder.encode(manifest)
        guard data.count <= manifestLimit else { throw MPYError.tooLarge }
        if let url = userDomainsManifestFileURL {
            try publish(data, at: url)
        } else {
            guard let userDomainsKeychain else { throw MPYError.unavailable }
            try userDomainsKeychain.write(data)
        }
        let keep = Set(manifest.packs.map(\.id)).union(recommendedPacks().map(\.id))
        pruneObsoleteDomains(keep: keep)
    }

    private func saveRecommended(_ packs: [RecommendedPack]) throws {
        let data = try JSONEncoder().encode(packs)
        guard data.count <= manifestLimit else { throw MPYError.tooLarge }
        if let root {
            try publish(data, at: root.appendingPathComponent("recommended-packs.json"))
        } else {
            guard let manifestKeychain else { throw MPYError.unavailable }
            try manifestKeychain.write(data)
        }
        let keep = Set(packs.map { $0.id }).union(userDomainPacks().map(\.id))
        pruneObsoleteDomains(keep: keep)
    }

    private func pruneObsoleteDomains(keep: Set<String>) {
        guard let dir = domainsDirectory,
              let entries = try? files.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil) else {
            return
        }
        for entry in entries {
            let ext = entry.pathExtension
            guard ext == "pack" || ext == "sha" else { continue }
            let base = entry.deletingPathExtension().lastPathComponent
            if !keep.contains(base) {
                try? files.removeItem(at: entry)
            }
        }
    }

    private func hasRecommendedManifest() -> Bool {
        if let root {
            return files.fileExists(atPath: root.appendingPathComponent("recommended-packs.json").path)
        }
        return (try? manifestKeychain?.read()) != nil
    }

    func recommendedPacks() -> [RecommendedPack] {
        let data: Data?
        if let root {
            data = try? Data(contentsOf: root.appendingPathComponent("recommended-packs.json"))
        } else {
            data = try? manifestKeychain?.read()
        }
        guard let data, data.count <= manifestLimit,
              let decoded = try? JSONDecoder().decode([RecommendedPack].self, from: data) else {
            return []
        }
        var seen = Set<String>()
        var validList = [RecommendedPack]()
        for item in decoded {
            guard Self.validPackID(item.id), Self.validRev(item.rev),
                  Self.validSHA256(item.sha),
                  (96...MPYFile.maxDomainSize).contains(item.bytes),
                  Self.validDomainURL(item.url),
                  seen.insert(item.id).inserted else { continue }
            validList.append(item)
            if validList.count == Self.maxDomainPacks { break }
        }
        return validList
    }

    func domainPackURL(for id: String) -> URL? {
        guard Self.validPackID(id), let dir = domainsDirectory else { return nil }
        return dir.appendingPathComponent(id + ".pack")
    }

    private func domainMetaURL(for id: String) -> URL? {
        guard Self.validPackID(id), let dir = domainsDirectory else { return nil }
        return dir.appendingPathComponent(id + ".sha")
    }

    func installedDomainSHA(for id: String) -> String? {
        guard let metaURL = domainMetaURL(for: id),
              let packURL = domainPackURL(for: id),
              files.fileExists(atPath: packURL.path),
              let raw = try? String(contentsOf: metaURL, encoding: .utf8) else { return nil }
        let sha = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return Self.validSHA256(sha) ? sha : nil
    }

    @discardableResult
    func installDomainPack(id: String, expectedSHA: String, expectedBytes: Int? = nil, data: Data) throws -> URL {
        guard Self.validPackID(id), Self.validSHA256(expectedSHA),
              (96...MPYFile.maxDomainSize).contains(data.count),
              expectedBytes == nil || data.count == expectedBytes,
              let dest = domainPackURL(for: id),
              let metaDest = domainMetaURL(for: id) else {
            throw MPYError.invalid
        }
        // Per Go wire contract, recommendation sha is the whole-file SHA-256.
        let rawSHA = Data(SHA256.hash(data: data)).map { String(format: "%02x", $0) }.joined()
        guard rawSHA == expectedSHA else { throw MPYError.invalid }
        _ = try MPYFile(data: data, personal: false)
        try publish(data, at: dest, pack: true, personal: false)
        try publish(Data(expectedSHA.utf8), at: metaDest, pack: false)
        return dest
    }

    func installedDomainURLs() -> [URL] {
        guard let dir = domainsDirectory else { return [] }
        let hasUser = hasUserDomainsManifest()
        let hasRec = hasRecommendedManifest()
        if hasUser || hasRec {
            let userPacks = hasUser ? userDomainPacks() : []
            let recommended = hasRec ? recommendedPacks() : []
            let keep = Set(userPacks.map(\.id)).union(recommended.map(\.id))
            pruneObsoleteDomains(keep: keep)
            var urls = [URL]()
            var seen = Set<String>()
            // Priority 1: LAN user-imported packs (`user-*.pack`) always take priority.
            for item in userPacks {
                if seen.insert(item.id).inserted,
                   let url = domainPackURL(for: item.id),
                   files.fileExists(atPath: url.path) {
                    urls.append(url)
                    if urls.count == Self.maxDomainPacks { return urls }
                }
            }
            // Priority 2: Fill remaining slots up to maxDomainPacks (4) with recommended packs.
            for item in recommended {
                if seen.insert(item.id).inserted,
                   let url = domainPackURL(for: item.id),
                   files.fileExists(atPath: url.path) {
                    urls.append(url)
                    if urls.count == Self.maxDomainPacks { return urls }
                }
            }
            return urls
        }
        // If no manifest was pushed yet, pick up any pre-installed domain packs (user-* first, then sorted).
        guard let entries = try? files.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil) else {
            return []
        }
        let packs = entries
            .filter { $0.pathExtension == "pack" && Self.validPackID($0.deletingPathExtension().lastPathComponent) }
            .sorted { lhs, rhs in
                let lName = lhs.deletingPathExtension().lastPathComponent
                let rName = rhs.deletingPathExtension().lastPathComponent
                let lUser = Self.validUserDomainID(lName)
                let rUser = Self.validUserDomainID(rName)
                if lUser != rUser { return lUser }
                return lName < rName
            }
        return Array(packs.prefix(Self.maxDomainPacks))
    }

    private func parseRecommended(_ args: [String: Any]) throws -> [RecommendedPack] {
        guard let rawList = args["packs"] as? [[String: Any]] else {
            throw MPYError.invalid
        }
        guard rawList.count <= Self.maxDomainPacks else { throw MPYError.invalid }
        var seen = Set<String>()
        var result = [RecommendedPack]()
        for item in rawList {
            guard let id = item["id"] as? String, Self.validPackID(id),
                  seen.insert(id).inserted,
                  let rev = item["rev"] as? String, Self.validRev(rev),
                  let sha = item["sha"] as? String, Self.validSHA256(sha),
                  let bytes = item["bytes"] as? Int, (96...MPYFile.maxDomainSize).contains(bytes),
                  let url = item["url"] as? String, Self.validDomainURL(url) else {
                throw MPYError.invalid
            }
            result.append(RecommendedPack(id: id, rev: rev, bytes: bytes, sha: sha, url: url))
        }
        return result
    }

    // Host only. All operations, including startup reconciliation, share writer.
    func call(_ args: [String: Any]?) throws -> [String: Any] {
        if root != nil { try? keychain.remove() }
        var active = try read()
        if let args {
            guard let source = args["source"] as? String, valid(source),
                  let decimal = args["epoch"] as? String, let epoch = UInt64(decimal),
                  String(epoch) == decimal, epoch > 0 else { throw MPYError.invalid }
            switch args["op"] as? String {
            case "select", "remove":
                let remove = args["op"] as? String == "remove"
                let target = remove ? "" : source
                guard epoch >= active.epoch else { throw MPYError.stale }
                if epoch == active.epoch {
                    guard active.source == target else { throw MPYError.stale }
                    if remove { try removeFile(source) }
                } else {
                    if remove && source != active.source { throw MPYError.stale }
                    let old = active.source
                    if !remove && old != target { try removeFile(target) }
                    if target == old { active.epoch = epoch }
                    else { active = Active(source: target, epoch: epoch) }
                    try save(active)
                    if old != target { try removeFile(old) }
                }
            case "recommend":
                guard source == active.source, epoch == active.epoch else { throw MPYError.stale }
                let list = try parseRecommended(args)
                try saveRecommended(list)
            case "install":
                guard source == active.source, epoch == active.epoch else { throw MPYError.stale }
                guard args["base"] as? Int == 1, let encoded = args["data"] as? String,
                      encoded.utf8.count <= ((MPYFile.maxPersonalSize + 2) / 3) * 4, let data = Data(base64Encoded: encoded),
                      data.count <= MPYFile.maxPersonalSize else { throw MPYError.invalid }
                let incoming = try MPYFile(data: data)
                guard args["rev"] as? String == String(incoming.revision),
                      args["sha"] as? String == incoming.sha else { throw MPYError.invalid }
                if let blocked = active.blockedRevision, incoming.revision <= blocked {
                    if incoming.revision == blocked && data.count > limit { throw MPYError.tooLarge }
                    throw MPYError.stale
                }
                if let old = try load(active) {
                    guard incoming.revision > old.revision ||
                        (incoming.revision == old.revision && incoming.sha == old.sha) else { throw MPYError.stale }
                }
                if let root {
                    try publish(data, at: path(root, source), pack: true, personal: true)
                } else {
                    if data.count > limit {
                        active.blockedRevision = incoming.revision
                        try save(active)
                        throw MPYError.tooLarge
                    }
                    active.blockedRevision = nil
                    active.data = data
                    try save(active)
                }
            default: throw MPYError.invalid
            }
        }
        let pack = try load(active)
        return ["source": active.source, "epoch": String(active.epoch), "base": 1,
                "rev": String(pack?.revision ?? 0), "sha": pack?.sha ?? ""]
    }
}
