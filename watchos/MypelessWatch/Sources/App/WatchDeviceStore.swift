import Combine
import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import Security

private enum KeychainDeviceStorage {
    private static let service = "dev.ybbapp.mypeless.watch.devices"
    private static let account = "synced-devices-v1"

    static func load() -> [SyncedMacDevice] {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        guard status == errSecSuccess, let data = item as? Data else {
            return []
        }
        return (try? JSONDecoder().decode([SyncedMacDevice].self, from: data)) ?? []
    }

    @discardableResult
    static func save(_ devices: [SyncedMacDevice]) -> Bool {
        guard let data = try? JSONEncoder().encode(devices) else { return false }
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
        let attributes: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        let updateStatus = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if updateStatus == errSecSuccess {
            return true
        }
        if updateStatus != errSecItemNotFound {
            SecItemDelete(query as CFDictionary)
        }
        var insertQuery = query
        for (key, value) in attributes {
            insertQuery[key] = value
        }
        return SecItemAdd(insertQuery as CFDictionary, nil) == errSecSuccess
    }
}

@MainActor
final class WatchDeviceStore: ObservableObject {
    @Published private(set) var devices: [SyncedMacDevice] = []
    @Published private(set) var lastSelectedDeviceID: String?
    @Published private(set) var lastSyncUpdatedAt: Double = 0
    @Published private(set) var hasReceivedValidSyncSnapshot: Bool = false
    @Published var autoRecordOnRaise: Bool {
        didSet { defaults.set(autoRecordOnRaise, forKey: Keys.autoRecordOnRaise) }
    }

    let watchClientID: String
    private(set) var matchedEndpoints: [String: MacEndpoint] = [:]

    private let defaults: UserDefaults

    private enum Keys {
        static let autoRecordOnRaise = "watch.autoRecordOnRaise"
        static let lastSelectedDeviceID = "watch.lastSelectedDeviceID"
        static let matchedEndpoints = "watch.matchedEndpoints"
        static let clientDeviceID = "watch.clientDeviceID"
        static let lastSyncUpdatedAt = "watch.lastSyncUpdatedAt"
        static let hasReceivedValidSyncSnapshot = "watch.hasReceivedValidSyncSnapshot"
        // Legacy Phase-0 keys migrated once and then deleted (no plaintext secrets in UserDefaults).
        static let legacyMacHost = "watch.macHost"
        static let legacyMacPort = "watch.macPort"
        static let legacyMacName = "watch.macName"
        static let legacyPairingInput = "watch.pairingInput"
    }

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        if defaults.object(forKey: Keys.autoRecordOnRaise) == nil {
            self.autoRecordOnRaise = true
        } else {
            self.autoRecordOnRaise = defaults.bool(forKey: Keys.autoRecordOnRaise)
        }

        if let existingID = defaults.string(forKey: Keys.clientDeviceID), !existingID.isEmpty {
            self.watchClientID = existingID
        } else {
            let suffix = UUID().uuidString.replacingOccurrences(of: "-", with: "").prefix(8).lowercased()
            let generated = "watch-\(suffix)"
            defaults.set(generated, forKey: Keys.clientDeviceID)
            self.watchClientID = generated
        }

        self.lastSelectedDeviceID = defaults.string(forKey: Keys.lastSelectedDeviceID)
        self.lastSyncUpdatedAt = defaults.double(forKey: Keys.lastSyncUpdatedAt)
        if let rawMatched = defaults.data(forKey: Keys.matchedEndpoints),
           let decoded = try? JSONDecoder().decode([String: MacEndpoint].self, from: rawMatched) {
            self.matchedEndpoints = decoded
        }

        var loadedDevices = KeychainDeviceStorage.load()
        let migrated = Self.migrateLegacyIfPresent(
            defaults: defaults,
            existing: loadedDevices,
            lastSelectedDeviceID: lastSelectedDeviceID
        )
        if migrated.didClean {
            loadedDevices = migrated.devices
            if migrated.didMigrate {
                KeychainDeviceStorage.save(loadedDevices)
            }
            lastSelectedDeviceID = migrated.lastSelectedDeviceID
            persistSelection()
        }

        self.devices = loadedDevices
        self.hasReceivedValidSyncSnapshot = defaults.bool(forKey: Keys.hasReceivedValidSyncSnapshot)
            || self.lastSyncUpdatedAt > 0
            || loadedDevices.contains(where: { $0.source == .iphoneSync })
        if lastSelectedDeviceID == nil || !loadedDevices.contains(where: { $0.id == lastSelectedDeviceID }) {
            self.lastSelectedDeviceID = DeviceMerger.resolveSelectedDeviceID(current: nil, devices: loadedDevices)
            persistSelection()
        }
    }

    var selectedDevice: SyncedMacDevice? {
        if let id = lastSelectedDeviceID, let match = devices.first(where: { $0.id == id }) {
            return match
        }
        return devices.max(by: { $0.lastUsedAt < $1.lastUsedAt })
    }

    var hasDevices: Bool {
        !devices.isEmpty
    }

    func orderedEndpoints(for device: SyncedMacDevice) -> [MacEndpoint] {
        let preferred = matchedEndpoints[device.id].flatMap { $0.isValid ? [$0] : nil } ?? []
        return DeviceMerger.mergeEndpoints(preferred: preferred, secondary: device.endpoints)
    }

    @discardableResult
    func applySyncPayload(
        _ payload: WatchSyncPayload,
        probeStates: [String: DeviceProbeState]
    ) -> DeviceMergeResult {
        // Ignore clearly older snapshots if already applied a newer timestamp.
        if payload.updatedAt > 0 && lastSyncUpdatedAt > 0 && payload.updatedAt < lastSyncUpdatedAt {
            return DeviceMergeResult(
                devices: devices,
                lastSelectedDeviceID: lastSelectedDeviceID,
                removedDeviceIDs: [],
                changed: false
            )
        }
        let result = DeviceMerger.mergeSyncPayload(
            payload,
            into: devices,
            matchedEndpoints: matchedEndpoints,
            lastSelectedDeviceID: lastSelectedDeviceID,
            probeStates: probeStates
        )
        if !hasReceivedValidSyncSnapshot {
            hasReceivedValidSyncSnapshot = true
            defaults.set(true, forKey: Keys.hasReceivedValidSyncSnapshot)
        }
        if payload.updatedAt > lastSyncUpdatedAt {
            lastSyncUpdatedAt = payload.updatedAt
            defaults.set(lastSyncUpdatedAt, forKey: Keys.lastSyncUpdatedAt)
        }
        if !result.removedDeviceIDs.isEmpty {
            for id in result.removedDeviceIDs {
                matchedEndpoints.removeValue(forKey: id)
            }
            persistMatchedEndpoints()
        }
        if result.changed {
            devices = result.devices
            lastSelectedDeviceID = result.lastSelectedDeviceID
            persistDevices()
            persistSelection()
        }
        return result
    }

    @discardableResult
    func applyBonjourRecord(_ record: BonjourTXTRecord) -> String? {
        let merged = DeviceMerger.applyBonjourRecord(record, to: devices)
        guard let matchedID = merged.matchedDeviceID else { return nil }
        if merged.devices != devices {
            devices = merged.devices
            persistDevices()
        }
        return matchedID
    }

    func bindBonjourEndpoint(_ endpoint: MacEndpoint, channel: String?, name: String?, toDeviceID deviceID: String) {
        let updated = DeviceMerger.bindBonjourEndpoint(
            endpoint,
            channel: channel,
            name: name,
            toDeviceID: deviceID,
            in: devices
        )
        if updated != devices {
            devices = updated
            persistDevices()
        }
    }

    func recordMatchedEndpoint(_ endpoint: MacEndpoint, forDeviceID deviceID: String, hostName: String? = nil) {
        var didChangeMatched = false
        if matchedEndpoints[deviceID] != endpoint {
            matchedEndpoints[deviceID] = endpoint
            persistMatchedEndpoints()
            didChangeMatched = true
        }
        var updated = DeviceMerger.promoteMatchedEndpoint(endpoint, forDeviceID: deviceID, in: devices)
        if let hostName, !PairingAuth.shortDeviceName(from: hostName).isEmpty,
           let idx = updated.firstIndex(where: { $0.id == deviceID }),
           updated[idx].name.isEmpty {
            updated[idx].name = PairingAuth.shortDeviceName(from: hostName)
        }
        if updated != devices {
            devices = updated
            persistDevices()
        } else if didChangeMatched {
            objectWillChange.send()
        }
    }

    func selectDevice(id: String) {
        guard let index = devices.firstIndex(where: { $0.id == id }) else { return }
        devices[index].lastUsedAt = Date()
        lastSelectedDeviceID = id
        persistDevices()
        persistSelection()
    }

    @discardableResult
    func upsertManualDevice(host: String, port: Int, name: String, pairingInput: String) -> SyncedMacDevice? {
        let cleanHost = PairingAuth.cleanHost(host)
        let validPort = (1...65535).contains(port) ? port : 19421
        guard !cleanHost.isEmpty,
              let token = PairingAuth.deriveBearerToken(from: pairingInput),
              let deviceID = PairingAuth.deviceID(fromComputeToken: token) else {
            return nil
        }

        let endpoint = MacEndpoint(host: cleanHost, port: validPort, isBonjour: false)
        let shortName = PairingAuth.shortDeviceName(from: name)
        let saved: SyncedMacDevice
        if let index = devices.firstIndex(where: { $0.id == deviceID }) {
            var existing = devices[index]
            existing.endpoints = DeviceMerger.mergeEndpoints(preferred: [endpoint], secondary: existing.endpoints)
            if !shortName.isEmpty {
                existing.name = shortName
            }
            existing.lastUsedAt = Date()
            existing.computeToken = token
            devices[index] = existing
            saved = existing
        } else {
            let device = SyncedMacDevice(
                id: deviceID,
                name: shortName,
                os: "macos",
                channel: "",
                endpoints: [endpoint],
                computeToken: token,
                lastUsedAt: Date(),
                source: .manual
            )
            devices.append(device)
            saved = device
        }
        lastSelectedDeviceID = saved.id
        matchedEndpoints[saved.id] = endpoint
        persistMatchedEndpoints()
        persistDevices()
        persistSelection()
        return saved
    }

    func removeDevice(id: String) {
        guard let index = devices.firstIndex(where: { $0.id == id }) else { return }
        devices.remove(at: index)
        matchedEndpoints.removeValue(forKey: id)
        if lastSelectedDeviceID == id {
            lastSelectedDeviceID = DeviceMerger.resolveSelectedDeviceID(current: nil, devices: devices)
        }
        persistMatchedEndpoints()
        persistDevices()
        persistSelection()
    }

    func updateDeviceName(_ hostName: String, forDeviceID deviceID: String) {
        let short = PairingAuth.shortDeviceName(from: hostName)
        guard !short.isEmpty, let index = devices.firstIndex(where: { $0.id == deviceID }) else { return }
        if devices[index].name != short {
            devices[index].name = short
            persistDevices()
        }
    }

    private func persistDevices() {
        KeychainDeviceStorage.save(devices)
    }

    private func persistSelection() {
        if let lastSelectedDeviceID {
            defaults.set(lastSelectedDeviceID, forKey: Keys.lastSelectedDeviceID)
        } else {
            defaults.removeObject(forKey: Keys.lastSelectedDeviceID)
        }
    }

    private func persistMatchedEndpoints() {
        if let data = try? JSONEncoder().encode(matchedEndpoints) {
            defaults.set(data, forKey: Keys.matchedEndpoints)
        }
    }

    private static func migrateLegacyIfPresent(
        defaults: UserDefaults,
        existing: [SyncedMacDevice],
        lastSelectedDeviceID: String?
    ) -> (devices: [SyncedMacDevice], lastSelectedDeviceID: String?, didMigrate: Bool, didClean: Bool) {
        let hasAnyLegacyKey = defaults.object(forKey: Keys.legacyMacHost) != nil
            || defaults.object(forKey: Keys.legacyMacPort) != nil
            || defaults.object(forKey: Keys.legacyMacName) != nil
            || defaults.object(forKey: Keys.legacyPairingInput) != nil
        guard hasAnyLegacyKey else {
            return (existing, lastSelectedDeviceID, false, false)
        }

        let legacy = LegacyPhase0Config(
            macHost: defaults.string(forKey: Keys.legacyMacHost) ?? "",
            macPort: defaults.integer(forKey: Keys.legacyMacPort),
            macName: defaults.string(forKey: Keys.legacyMacName) ?? "",
            pairingInput: defaults.string(forKey: Keys.legacyPairingInput) ?? ""
        )
        let migrated = DeviceMerger.migrateLegacyPhase0(
            legacy,
            into: existing,
            lastSelectedDeviceID: lastSelectedDeviceID
        )

        // Always delete legacy keys including plaintext pairingInput.
        defaults.removeObject(forKey: Keys.legacyMacHost)
        defaults.removeObject(forKey: Keys.legacyMacPort)
        defaults.removeObject(forKey: Keys.legacyMacName)
        defaults.removeObject(forKey: Keys.legacyPairingInput)

        return (migrated.devices, migrated.lastSelectedDeviceID, migrated.didMigrate, true)
    }
}
