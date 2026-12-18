import Combine
import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif

@MainActor
final class DeviceProbeEngine: ObservableObject {
    @Published private(set) var probeStates: [String: DeviceProbeState] = [:]
    @Published private(set) var isProbing = false
    @Published private(set) var lastFullProbeAt: Date = .distantPast

    private let client: DeviceProbeClient
    private var fullProbeTask: Task<Void, Never>?
    private var sheetRefreshTask: Task<Void, Never>?

    static let minimumAutoRefreshInterval: TimeInterval = 5.0
    static let sheetRefreshInterval: TimeInterval = 8.0

    init(client: DeviceProbeClient = DeviceProbeClient(timeout: DeviceProbeClient.defaultTimeout)) {
        self.client = client
    }

    deinit {
        fullProbeTask?.cancel()
        sheetRefreshTask?.cancel()
    }

    func state(for deviceID: String?) -> DeviceProbeState {
        guard let deviceID else { return DeviceProbeState() }
        return probeStates[deviceID] ?? DeviceProbeState()
    }

    func probeAll(
        devices: [SyncedMacDevice],
        deviceID: String,
        force: Bool = false,
        onUpdate: (@MainActor (String, DeviceProbeState) -> Void)? = nil
    ) {
        if !force && Date().timeIntervalSince(lastFullProbeAt) < Self.minimumAutoRefreshInterval {
            return
        }
        guard !devices.isEmpty else {
            probeStates.removeAll()
            isProbing = false
            return
        }

        fullProbeTask?.cancel()
        isProbing = true
        lastFullProbeAt = Date()

        // Mark unknown devices as probing without wiping cached online/offline colors.
        for device in devices {
            if probeStates[device.id] == nil {
                probeStates[device.id] = DeviceProbeState(status: .probing, updatedAt: Date())
            }
        }

        let snapshot = devices
        let probeClient = client
        let stream = AsyncStream<(String, DeviceProbeState)> { continuation in
            let worker = Task {
                await probeClient.probeAllDevices(
                    snapshot,
                    deviceID: deviceID,
                    timeout: DeviceProbeClient.defaultTimeout
                ) { id, newState in
                    continuation.yield((id, newState))
                }
                continuation.finish()
            }
            continuation.onTermination = { _ in
                worker.cancel()
            }
        }
        fullProbeTask = Task { @MainActor [weak self] in
            for await (id, newState) in stream {
                guard let self, !Task.isCancelled else { break }
                self.probeStates[id] = newState
                onUpdate?(id, newState)
            }
            guard let self, !Task.isCancelled else { return }
            self.isProbing = false
        }
    }

    func probeDevice(
        _ device: SyncedMacDevice,
        deviceID: String,
        onUpdate: (@MainActor (String, DeviceProbeState) -> Void)? = nil
    ) {
        if probeStates[device.id] == nil {
            probeStates[device.id] = DeviceProbeState(status: .probing, updatedAt: Date())
        }
        let probeClient = client
        Task { [weak self] in
            let state = await probeClient.probeDevice(device, deviceID: deviceID, timeout: DeviceProbeClient.defaultTimeout)
            guard let self else { return }
            self.probeStates[device.id] = state
            onUpdate?(device.id, state)
        }
    }

    func markOnline(deviceID: String, endpoint: MacEndpoint, hostName: String, remoteEnabled: Bool, injectEnabled: Bool) {
        let existingLatency = probeStates[deviceID]?.latencyMs ?? 1
        probeStates[deviceID] = DeviceProbeState(
            status: .online(
                latencyMs: existingLatency,
                hostName: PairingAuth.shortDeviceName(from: hostName),
                remoteEnabled: remoteEnabled,
                injectEnabled: injectEnabled,
                matchedEndpoint: endpoint
            ),
            updatedAt: Date()
        )
    }

    func markOffline(deviceID: String, reason: String) {
        probeStates[deviceID] = DeviceProbeState(status: .offline(reason: reason), updatedAt: Date())
    }

    func removeStates(for deviceIDs: [String]) {
        for id in deviceIDs {
            probeStates.removeValue(forKey: id)
        }
    }

    func identifyBonjourEndpoint(_ endpoint: MacEndpoint, among devices: [SyncedMacDevice]) async -> SyncedMacDevice? {
        await client.identifyBonjourEndpoint(endpoint, among: devices, timeout: DeviceProbeClient.defaultTimeout)
    }

    func startSheetAutoRefresh(
        devicesProvider: @escaping @MainActor () -> [SyncedMacDevice],
        deviceID: String,
        onUpdate: (@MainActor (String, DeviceProbeState) -> Void)? = nil
    ) {
        stopSheetAutoRefresh()
        probeAll(devices: devicesProvider(), deviceID: deviceID, force: true, onUpdate: onUpdate)
        sheetRefreshTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(Self.sheetRefreshInterval))
                guard let self, !Task.isCancelled else { return }
                let devices = devicesProvider()
                if !devices.isEmpty {
                    self.probeAll(devices: devices, deviceID: deviceID, force: true, onUpdate: onUpdate)
                }
            }
        }
    }

    func stopSheetAutoRefresh() {
        sheetRefreshTask?.cancel()
        sheetRefreshTask = nil
    }
}
