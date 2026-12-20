import Foundation
import Security

protocol IMEEnvelopeStorage {
    func read() throws -> Data?
    func write(_ data: Data) throws
    func remove() throws
}

#if os(iOS)
private struct IMEKeychain: IMEEnvelopeStorage {
    private func query() throws -> [String: Any] {
        var item = try IMEStore.query("personal-ime.v1")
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
    private let root: URL?
    private let keychain: IMEEnvelopeStorage
    private let files = FileManager.default
    private let limit = 48 * 1024

    init(root: URL?, keychain: IMEEnvelopeStorage) {
        self.root = root
        self.keychain = keychain
    }

    #if os(iOS)
    // Both targets get the same value after checking both embedded profiles.
    // A temporarily inaccessible group must never resurrect a Keychain snapshot.
    init() throws {
        keychain = IMEKeychain()
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String {
            guard let container = files.containerURL(forSecurityApplicationGroupIdentifier: group) else {
                throw MPYError.unavailable
            }
            root = container.appendingPathComponent("Library/Application Support/IME", isDirectory: true)
        } else { root = nil }
    }
    #endif

    private struct Active: Codable, Equatable {
        var source = ""
        var epoch: UInt64 = 0
        var data: Data?
        var blockedRevision: UInt64?
    }

    private func valid(_ source: String) -> Bool {
        source.utf8.count == 32 && source.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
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

    // Read-only extension entry point. Recheck selection around the open so a
    // concurrent switch cannot attach a previous source's handle to a new edit.
    func snapshot() throws -> MPYFile? {
        let active = try read()
        guard active.blockedRevision == nil else { return nil }
        let pack = try load(active)
        if root != nil, try read() != active { return nil }
        return pack
    }

    private func publish(_ data: Data, at url: URL, pack: Bool = false) throws {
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
        if pack { _ = try MPYFile(url: temp, personal: true) }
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
            case "install":
                guard source == active.source, epoch == active.epoch else { throw MPYError.stale }
                guard args["base"] as? Int == 1, let encoded = args["data"] as? String,
                      encoded.utf8.count <= 174764, let data = Data(base64Encoded: encoded),
                      data.count <= 131072 else { throw MPYError.invalid }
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
                    try publish(data, at: path(root, source), pack: true)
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
