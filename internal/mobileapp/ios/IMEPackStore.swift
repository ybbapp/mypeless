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

    private let root: URL?
    private let domainsRootOverride: URL?
    private let keychain: IMEEnvelopeStorage
    private let manifestKeychain: IMEEnvelopeStorage?
    private let files = FileManager.default
    private let limit = 48 * 1024
    private let manifestLimit = 8 * 1024

    init(root: URL?, keychain: IMEEnvelopeStorage, manifestKeychain: IMEEnvelopeStorage? = nil, domainsRoot: URL? = nil) {
        self.root = root
        self.keychain = keychain
        self.manifestKeychain = manifestKeychain
        self.domainsRootOverride = domainsRoot
    }

    #if os(iOS)
    // Both targets get the same value after checking both embedded profiles.
    // A temporarily inaccessible group must never resurrect a Keychain snapshot.
    init() throws {
        keychain = IMEKeychain(account: "personal-ime.v1")
        manifestKeychain = IMEKeychain(account: "recommended-packs.v1")
        domainsRootOverride = nil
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

    static func validRev(_ rev: String) -> Bool {
        guard let value = UInt64(rev), value > 0 else { return false }
        return String(value) == rev
    }

    static func validSHA256(_ sha: String) -> Bool {
        sha.utf8.count == 64 && sha.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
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

    // MARK: - Recommended Domain Packs (App Group or Free-Account Shared Keychain)

    private func saveRecommended(_ packs: [RecommendedPack]) throws {
        let data = try JSONEncoder().encode(packs)
        guard data.count <= manifestLimit else { throw MPYError.tooLarge }
        if let root {
            try publish(data, at: root.appendingPathComponent("recommended-packs.json"))
        } else {
            guard let manifestKeychain else { throw MPYError.unavailable }
            try manifestKeychain.write(data)
        }
        pruneObsoleteDomains(keep: Set(packs.map { $0.id }))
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
        if hasRecommendedManifest() {
            let recommended = recommendedPacks()
            let keep = Set(recommended.map { $0.id })
            pruneObsoleteDomains(keep: keep)
            var urls = [URL]()
            for item in recommended {
                if let url = domainPackURL(for: item.id), files.fileExists(atPath: url.path) {
                    urls.append(url)
                }
            }
            return Array(urls.prefix(Self.maxDomainPacks))
        }
        // If no manifest was pushed yet, pick up any pre-installed domain packs sorted by name.
        guard let entries = try? files.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil) else {
            return []
        }
        let packs = entries
            .filter { $0.pathExtension == "pack" && Self.validPackID($0.deletingPathExtension().lastPathComponent) }
            .sorted { $0.lastPathComponent < $1.lastPathComponent }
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
