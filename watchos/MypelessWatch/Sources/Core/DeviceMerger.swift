import Foundation

public struct DeviceMergeResult: Equatable, Sendable {
    public let devices: [SyncedMacDevice]
    public let lastSelectedDeviceID: String?
    public let removedDeviceIDs: [String]
    public let changed: Bool

    public init(
        devices: [SyncedMacDevice],
        lastSelectedDeviceID: String?,
        removedDeviceIDs: [String],
        changed: Bool
    ) {
        self.devices = devices
        self.lastSelectedDeviceID = lastSelectedDeviceID
        self.removedDeviceIDs = removedDeviceIDs
        self.changed = changed
    }
}

public enum DeviceMerger {
    public static let maxEndpointsPerDevice = 6

    public static func mergeEndpoints(
        preferred: [MacEndpoint],
        secondary: [MacEndpoint] = [],
        limit: Int = maxEndpointsPerDevice
    ) -> [MacEndpoint] {
        var result: [MacEndpoint] = []
        var indexByKey: [String: Int] = [:]

        for endpoint in preferred + secondary {
            guard endpoint.isValid else { continue }
            let key = endpoint.normalizedKey
            if let existingIndex = indexByKey[key] {
                if endpoint.isBonjour && !result[existingIndex].isBonjour {
                    result[existingIndex] = MacEndpoint(host: endpoint.host, port: endpoint.port, isBonjour: true)
                }
                continue
            }
            if result.count < max(1, limit) {
                indexByKey[key] = result.count
                result.append(endpoint)
            }
        }
        return result
    }

    public static func mergeSyncPayload(
        _ payload: WatchSyncPayload,
        into existing: [SyncedMacDevice],
        matchedEndpoints: [String: MacEndpoint] = [:],
        lastSelectedDeviceID: String?,
        probeStates: [String: DeviceProbeState] = [:]
    ) -> DeviceMergeResult {
        var byID: [String: SyncedMacDevice] = [:]
        var orderedIDs: [String] = []
        for device in existing {
            byID[device.id] = device
            orderedIDs.append(device.id)
        }

        var incomingIDs = Set<String>()
        for dto in payload.devices {
            let normalizedToken = dto.computeToken.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            guard PairingAuth.isValidComputeToken(normalizedToken) else { continue }
            let computedRID = PairingAuth.deviceID(fromComputeToken: normalizedToken) ?? ""
            let deviceID = dto.id.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            let id = deviceID.isEmpty ? computedRID : deviceID
            guard !id.isEmpty else { continue }
            incomingIDs.insert(id)

            let incomingEndpoints = dto.endpoints
                .map { MacEndpoint(host: $0.host, port: $0.port, isBonjour: false) }
                .filter(\.isValid)

            let previous = byID[id]
            let preferredMatched = matchedEndpoints[id].flatMap { $0.isValid ? [$0] : nil } ?? []
            let mergedEndpoints = mergeEndpoints(
                preferred: preferredMatched + incomingEndpoints,
                secondary: previous?.endpoints ?? [],
                limit: maxEndpointsPerDevice
            )

            let mergedName = PairingAuth.shortDeviceName(from: dto.name)
            let resolvedName = mergedName.isEmpty ? (previous?.name ?? "") : mergedName
            let resolvedOS = dto.os.isEmpty ? (previous?.os ?? "macos") : dto.os.lowercased()
            let resolvedChannel = dto.channel.isEmpty ? (previous?.channel ?? "") : dto.channel.lowercased()
            let resolvedLastUsed = max(previous?.lastUsedAt ?? Date(timeIntervalSince1970: 0), dto.lastUsedDate)

            byID[id] = SyncedMacDevice(
                id: id,
                name: resolvedName,
                os: resolvedOS,
                channel: resolvedChannel,
                endpoints: mergedEndpoints,
                computeToken: normalizedToken,
                lastUsedAt: resolvedLastUsed,
                source: .iphoneSync
            )
            if !orderedIDs.contains(id) {
                orderedIDs.append(id)
            }
        }

        var removedIDs: [String] = []
        var mergedDevices: [SyncedMacDevice] = []
        for id in orderedIDs {
            guard let device = byID[id] else { continue }
            if device.source == .iphoneSync && !incomingIDs.contains(id) {
                removedIDs.append(id)
                continue
            }
            mergedDevices.append(device)
        }

        let resolvedSelection = resolveSelectedDeviceID(
            current: lastSelectedDeviceID,
            devices: mergedDevices,
            probeStates: probeStates
        )

        let changed = mergedDevices != existing || resolvedSelection != lastSelectedDeviceID
        return DeviceMergeResult(
            devices: mergedDevices,
            lastSelectedDeviceID: resolvedSelection,
            removedDeviceIDs: removedIDs,
            changed: changed
        )
    }

    /// Merges a Bonjour TXT record that carries a matching `rid`.
    /// Records without `rid` are left unmatched so the caller can verify via `/api/compute/route`.
    public static func applyBonjourRecord(
        _ record: BonjourTXTRecord,
        to existing: [SyncedMacDevice]
    ) -> (devices: [SyncedMacDevice], matchedDeviceID: String?) {
        guard let rid = record.rid, !rid.isEmpty, record.endpoint.isValid else {
            return (existing, nil)
        }
        guard let index = existing.firstIndex(where: { $0.id == rid }) else {
            return (existing, nil)
        }
        var updated = existing
        var device = updated[index]
        device.endpoints = mergeEndpoints(
            preferred: [record.endpoint],
            secondary: device.endpoints,
            limit: maxEndpointsPerDevice
        )
        if let channel = record.channel, !channel.isEmpty {
            device.channel = channel
        }
        if device.name.isEmpty, let host = record.host, !host.isEmpty {
            device.name = host
        }
        updated[index] = device
        return (updated, device.id)
    }

    public static func bindBonjourEndpoint(
        _ endpoint: MacEndpoint,
        channel: String?,
        name: String? = nil,
        toDeviceID deviceID: String,
        in existing: [SyncedMacDevice]
    ) -> [SyncedMacDevice] {
        guard endpoint.isValid, let index = existing.firstIndex(where: { $0.id == deviceID }) else {
            return existing
        }
        var updated = existing
        var device = updated[index]
        let bonjourEndpoint = MacEndpoint(host: endpoint.host, port: endpoint.port, isBonjour: true)
        device.endpoints = mergeEndpoints(
            preferred: [bonjourEndpoint],
            secondary: device.endpoints,
            limit: maxEndpointsPerDevice
        )
        if let channel, !channel.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            device.channel = channel.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        }
        if device.name.isEmpty, let name, !PairingAuth.shortDeviceName(from: name).isEmpty {
            device.name = PairingAuth.shortDeviceName(from: name)
        }
        updated[index] = device
        return updated
    }

    public static func promoteMatchedEndpoint(
        _ endpoint: MacEndpoint,
        forDeviceID deviceID: String,
        in existing: [SyncedMacDevice]
    ) -> [SyncedMacDevice] {
        guard endpoint.isValid, let index = existing.firstIndex(where: { $0.id == deviceID }) else {
            return existing
        }
        var updated = existing
        var device = updated[index]
        device.endpoints = mergeEndpoints(
            preferred: [endpoint],
            secondary: device.endpoints,
            limit: maxEndpointsPerDevice
        )
        updated[index] = device
        return updated
    }

    public static func resolveSelectedDeviceID(
        current: String?,
        devices: [SyncedMacDevice],
        probeStates: [String: DeviceProbeState] = [:]
    ) -> String? {
        if let current, devices.contains(where: { $0.id == current }) {
            return current
        }
        if let firstOnline = sortForSwitcher(devices, probeStates: probeStates).first(where: {
            probeStates[$0.id]?.isOnlineAndReady == true
        }) {
            return firstOnline.id
        }
        return devices.max(by: { $0.lastUsedAt < $1.lastUsedAt })?.id
    }

    /// Returns true when the host refers to a local LAN address (RFC1918 IPv4, `.local` mDNS,
    /// or local IPv6 excluding Tailscale CGNAT/overlay prefixes).
    public static func isLocalLANHost(_ rawHost: String) -> Bool {
        let host = PairingAuth.cleanHost(rawHost).lowercased()
        guard !host.isEmpty else { return false }
        if host.hasSuffix(".local") {
            return true
        }
        let parts = host.split(separator: ".", omittingEmptySubsequences: false)
        if parts.count == 4 {
            let octets = parts.compactMap { UInt8($0) }
            if octets.count == 4 {
                let a = octets[0]
                let b = octets[1]
                if a == 10 { return true }
                if a == 172 && (16...31).contains(b) { return true }
                if a == 192 && b == 168 { return true }
                return false
            }
        }
        if host.contains(":") {
            if host.hasPrefix("fe80:") {
                return true
            }
            if (host.hasPrefix("fc") || host.hasPrefix("fd")) && !host.hasPrefix("fd7a:115c:a1e0:") {
                return true
            }
        }
        return false
    }

    /// Automatically selects the best available paired Mac when the current selection is
    /// empty, missing, offline, or not permission-ready.
    ///
    /// Rules:
    /// 1. If `currentSelectedID` exists in `devices` and is `.online` with
    ///    `remoteEnabled && injectEnabled`, keep it unchanged (respect manual choice).
    /// 2. If `currentSelectedID` is empty, missing, `.offline`, or online with missing
    ///    permissions (`!remoteEnabled || !injectEnabled`), pick the best candidate:
    ///    - Tier 1: `online && remoteEnabled && injectEnabled` (Bonjour > private LAN > other,
    ///      then lower `latencyMs`).
    ///    - Tier 2 (only when current is absent/nil/offline and no Tier 1 exists): other `online`
    ///      devices (same LAN priority and latency tie-breaking).
    ///    - Otherwise keep `currentSelectedID`.
    public static func autoSelectDeviceID(
        currentSelectedID: String?,
        devices: [SyncedMacDevice],
        probeStates: [String: DeviceProbeState]
    ) -> String? {
        guard !devices.isEmpty else {
            return nil
        }

        let currentDevice = currentSelectedID.flatMap { id in
            devices.first(where: { $0.id == id })
        }
        let currentState = currentDevice.flatMap { probeStates[$0.id] }

        // Rule 1: Never jump away from an online & ready selected device.
        if let currentDevice, currentState?.isOnlineAndReady == true {
            return currentDevice.id
        }

        let isCurrentAbsentOrOffline: Bool
        let shouldAutoSwitch: Bool
        if currentDevice == nil {
            isCurrentAbsentOrOffline = true
            shouldAutoSwitch = true
        } else if let currentState {
            switch currentState.status {
            case .offline:
                isCurrentAbsentOrOffline = true
                shouldAutoSwitch = true
            case .online(_, _, let remoteEnabled, let injectEnabled, _):
                isCurrentAbsentOrOffline = false
                shouldAutoSwitch = !(remoteEnabled && injectEnabled)
            case .unknown, .probing:
                isCurrentAbsentOrOffline = false
                shouldAutoSwitch = false
            }
        } else {
            isCurrentAbsentOrOffline = false
            shouldAutoSwitch = false
        }

        guard shouldAutoSwitch else {
            return currentSelectedID
        }

        struct Candidate {
            let device: SyncedMacDevice
            let latencyMs: Int
            let localityRank: Int
            let originalIndex: Int
        }

        func localityRank(for device: SyncedMacDevice, endpoint: MacEndpoint) -> Int {
            let isBonjour = endpoint.isBonjour || device.endpoints.contains {
                $0.isBonjour && $0.normalizedKey == endpoint.normalizedKey
            }
            if isBonjour { return 0 }
            if isLocalLANHost(endpoint.host) { return 1 }
            return 2
        }

        func isBetter(_ lhs: Candidate, _ rhs: Candidate) -> Bool {
            if lhs.localityRank != rhs.localityRank { return lhs.localityRank < rhs.localityRank }
            if lhs.latencyMs != rhs.latencyMs { return lhs.latencyMs < rhs.latencyMs }
            if lhs.device.lastUsedAt != rhs.device.lastUsedAt {
                return lhs.device.lastUsedAt > rhs.device.lastUsedAt
            }
            return lhs.originalIndex < rhs.originalIndex
        }

        var tier1: [Candidate] = []
        var tier2: [Candidate] = []
        for (index, device) in devices.enumerated() {
            guard let state = probeStates[device.id],
                  case .online(let latencyMs, _, let remoteEnabled, let injectEnabled, let matchedEndpoint) = state.status else {
                continue
            }
            let candidate = Candidate(
                device: device,
                latencyMs: latencyMs,
                localityRank: localityRank(for: device, endpoint: matchedEndpoint),
                originalIndex: index
            )
            if remoteEnabled && injectEnabled {
                tier1.append(candidate)
            } else {
                tier2.append(candidate)
            }
        }

        if let bestTier1 = tier1.min(by: isBetter) {
            return bestTier1.device.id
        }
        if isCurrentAbsentOrOffline, let bestTier2 = tier2.min(by: isBetter) {
            return bestTier2.device.id
        }
        return currentSelectedID
    }

    /// IME-style ordering:
    /// 1. Online & injectable (`remoteEnabled && injectEnabled`) by latency ascending
    /// 2. Online but permission/remote check needed by latency ascending
    /// 3. Probing / unknown preserving existing order to prevent jumping
    /// 4. Offline by `lastUsedAt` descending
    public static func sortForSwitcher(
        _ devices: [SyncedMacDevice],
        probeStates: [String: DeviceProbeState],
        preserveOrderIDs: [String] = []
    ) -> [SyncedMacDevice] {
        var originalRank: [String: Int] = [:]
        for (idx, id) in preserveOrderIDs.enumerated() where originalRank[id] == nil {
            originalRank[id] = idx
        }
        for (idx, device) in devices.enumerated() where originalRank[device.id] == nil {
            originalRank[device.id] = preserveOrderIDs.count + idx
        }

        func group(for device: SyncedMacDevice) -> Int {
            guard let state = probeStates[device.id] else { return 2 }
            switch state.status {
            case .online(_, _, let remoteEnabled, let injectEnabled, _):
                return (remoteEnabled && injectEnabled) ? 0 : 1
            case .unknown, .probing:
                return 2
            case .offline:
                return 3
            }
        }

        return devices.sorted { lhs, rhs in
            let lg = group(for: lhs)
            let rg = group(for: rhs)
            if lg != rg {
                return lg < rg
            }
            switch lg {
            case 0, 1:
                let ll = probeStates[lhs.id]?.latencyMs ?? Int.max
                let rl = probeStates[rhs.id]?.latencyMs ?? Int.max
                if ll != rl { return ll < rl }
                if lhs.lastUsedAt != rhs.lastUsedAt { return lhs.lastUsedAt > rhs.lastUsedAt }
                return (originalRank[lhs.id] ?? 0) < (originalRank[rhs.id] ?? 0)
            case 2:
                return (originalRank[lhs.id] ?? 0) < (originalRank[rhs.id] ?? 0)
            default:
                if lhs.lastUsedAt != rhs.lastUsedAt { return lhs.lastUsedAt > rhs.lastUsedAt }
                return (originalRank[lhs.id] ?? 0) < (originalRank[rhs.id] ?? 0)
            }
        }
    }

    public static func migrateLegacyPhase0(
        _ legacy: LegacyPhase0Config,
        into existing: [SyncedMacDevice],
        lastSelectedDeviceID: String?,
        now: Date = Date()
    ) -> (devices: [SyncedMacDevice], lastSelectedDeviceID: String?, didMigrate: Bool) {
        let host = PairingAuth.cleanHost(legacy.macHost)
        let port = (1...65535).contains(legacy.macPort) ? legacy.macPort : 19421
        guard !host.isEmpty,
              let token = PairingAuth.deriveBearerToken(from: legacy.pairingInput),
              let deviceID = PairingAuth.deviceID(fromComputeToken: token) else {
            return (existing, lastSelectedDeviceID, false)
        }

        let endpoint = MacEndpoint(host: host, port: port, isBonjour: false)
        var updated = existing
        if let index = updated.firstIndex(where: { $0.id == deviceID }) {
            var current = updated[index]
            current.endpoints = mergeEndpoints(
                preferred: current.endpoints,
                secondary: [endpoint],
                limit: maxEndpointsPerDevice
            )
            if current.name.isEmpty {
                current.name = PairingAuth.shortDeviceName(from: legacy.macName)
            }
            updated[index] = current
        } else {
            let device = SyncedMacDevice(
                id: deviceID,
                name: PairingAuth.shortDeviceName(from: legacy.macName),
                os: "macos",
                channel: "",
                endpoints: [endpoint],
                computeToken: token,
                lastUsedAt: now,
                source: .manual
            )
            updated.append(device)
        }

        let resolvedSelection = resolveSelectedDeviceID(current: lastSelectedDeviceID, devices: updated)
        return (updated, resolvedSelection, true)
    }
}
