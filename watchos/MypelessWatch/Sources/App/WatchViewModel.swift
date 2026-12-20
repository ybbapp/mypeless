import Combine
import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import SwiftUI
import WatchKit

@MainActor
final class WatchViewModel: ObservableObject {
    @Published var store = WatchDeviceStore()
    @Published var probeEngine = DeviceProbeEngine()
    @Published var bonjour = BonjourMacBrowser()
    @Published var connectivity = WatchConnectivityClient()

    @Published private(set) var phase: DictationPhase = .idle
    @Published private(set) var waveform = WaveformLevels(barCount: 9)
    @Published private(set) var elapsedSeconds: Int = 0
    @Published private(set) var isTestingConnection = false
    @Published var connectionFeedback: String?
    @Published var connectionSucceeded = false
    @Published var isSwitcherPresented = false
    @Published var isSettingsPresented = false

    @Published var manualHost = ""
    @Published var manualPortText = "19421"
    @Published var manualName = ""
    @Published var manualPairingInput = ""

    private var machine = WristDictationStateMachine()
    private let audio = AudioCaptureService()
    private let client = MacDictateClient()
    private var tickTask: Task<Void, Never>?
    private var wasWristActive = false
    private var didSetupCallbacks = false
    private var switcherOrderSnapshot: [String] = []
    private var cancellables = Set<AnyCancellable>()

    init() {
        store.objectWillChange
            .sink { [weak self] _ in self?.objectWillChange.send() }
            .store(in: &cancellables)
        probeEngine.objectWillChange
            .sink { [weak self] _ in self?.objectWillChange.send() }
            .store(in: &cancellables)
        bonjour.objectWillChange
            .sink { [weak self] _ in self?.objectWillChange.send() }
            .store(in: &cancellables)
        connectivity.objectWillChange
            .sink { [weak self] _ in self?.objectWillChange.send() }
            .store(in: &cancellables)
        startTickLoop()
    }

    deinit {
        tickTask?.cancel()
    }

    var selectedDevice: SyncedMacDevice? {
        store.selectedDevice
    }

    var switcherDevices: [SyncedMacDevice] {
        DeviceMerger.sortForSwitcher(
            store.devices,
            probeStates: probeEngine.probeStates,
            preserveOrderIDs: switcherOrderSnapshot
        )
    }

    var capsuleText: String {
        guard let device = selectedDevice else {
            return "从 iPhone 同步"
        }
        let state = probeEngine.state(for: device.id)
        switch state.status {
        case .online(_, _, let remoteEnabled, let injectEnabled, _):
            if remoteEnabled && injectEnabled {
                return device.shortDisplayName
            }
            return "\(device.shortDisplayName) · \(state.permissionShortText)"
        case .offline(let reason):
            return "\(device.shortDisplayName) · \(reason)"
        case .unknown, .probing:
            return device.shortDisplayName
        }
    }

    var capsuleDotColor: Color? {
        guard let device = selectedDevice else {
            return nil
        }
        let state = probeEngine.state(for: device.id)
        switch state.status {
        case .online(_, _, let remoteEnabled, let injectEnabled, _):
            return (remoteEnabled && injectEnabled) ? .green : .orange
        case .offline:
            return .gray
        case .unknown, .probing:
            return .white.opacity(0.4)
        }
    }

    var isSelectedDeviceOffline: Bool {
        guard let device = selectedDevice else { return false }
        return probeEngine.state(for: device.id).isOffline
    }

    var syncHintText: String? {
        connectivity.syncFeedback
    }

    func handleAppearance() {
        setupCallbacksIfNeeded()
        connectivity.activate()
        bonjour.start()
        probeAll(force: false)
    }

    func handleWristStateChanged(scenePhase: ScenePhase, isLuminanceReduced: Bool) {
        let isWristUp = (scenePhase == .active && !isLuminanceReduced)
        defer { wasWristActive = isWristUp }

        if isWristUp && !wasWristActive {
            // Wake straight into the last selected device; refresh silently in background.
            probeAll(force: false)
            if !store.hasDevices {
                connectivity.requestSync()
            }
            guard !isSwitcherPresented && !isSettingsPresented else { return }
            let effects = machine.handle(.wristRaised(at: Date(), autoRecordEnabled: store.autoRecordOnRaise))
            apply(effects)
        } else if !isWristUp && wasWristActive {
            let effects = machine.handle(.wristLowered(at: Date()))
            apply(effects)
        }
    }

    func primaryActionTapped() {
        let effects = machine.handle(.manualToggle(at: Date()))
        apply(effects)
    }

    func cancelTapped() {
        let effects = machine.handle(.manualCancel(at: Date()))
        apply(effects)
    }

    func openSwitcher() {
        switcherOrderSnapshot = DeviceMerger.sortForSwitcher(
            store.devices,
            probeStates: probeEngine.probeStates,
            preserveOrderIDs: store.devices.map(\.id)
        ).map(\.id)
        isSwitcherPresented = true
        bonjour.start()
        if !store.hasDevices {
            connectivity.requestSync()
        }
        probeEngine.startSheetAutoRefresh(
            devicesProvider: { [weak self] in self?.store.devices ?? [] },
            deviceID: store.watchClientID
        ) { [weak self] id, state in
            self?.handleProbeUpdate(deviceID: id, state: state)
        }
    }

    func handleSwitcherDismissed() {
        probeEngine.stopSheetAutoRefresh()
        switcherOrderSnapshot = []
    }

    func openSettingsFromSwitcher() {
        probeEngine.stopSheetAutoRefresh()
        isSwitcherPresented = false
        Task { @MainActor in
            // Wait briefly so watchOS completes dismissing the switcher sheet before presenting Settings.
            try? await Task.sleep(for: .milliseconds(250))
            self.prepareManualFormFromSelected()
            self.isSettingsPresented = true
        }
    }

    func selectDevice(_ device: SyncedMacDevice) {
        WKInterfaceDevice.current().play(.click)
        store.selectDevice(id: device.id)
        probeEngine.probeDevice(device, deviceID: store.watchClientID) { [weak self] id, state in
            self?.handleProbeUpdate(deviceID: id, state: state)
        }
    }

    func selectDeviceFromSwitcher(_ device: SyncedMacDevice) {
        probeEngine.stopSheetAutoRefresh()
        isSwitcherPresented = false
        selectDevice(device)
    }

    func handleSettingsAppeared() {
        connectivity.requestSync()
        if store.hasDevices {
            probeAll(force: false)
        }
    }

    func syncDevicesFromPhone() {
        connectivity.requestSync()
        if store.hasDevices {
            probeAll(force: true)
        }
    }

    func refreshAll() {
        connectivity.requestSync()
        bonjour.start()
        probeAll(force: true)
    }

    func saveAndTestManualDevice() {
        guard !isTestingConnection else { return }
        connectionFeedback = nil
        connectionSucceeded = false

        let host = PairingAuth.cleanHost(manualHost)
        let parsedPort = Int(manualPortText.trimmingCharacters(in: .whitespaces)) ?? 19421
        let port = (1...65535).contains(parsedPort) ? parsedPort : 19421

        guard !host.isEmpty else {
            connectionFeedback = "请输入 Mac 地址"
            return
        }
        guard PairingAuth.deriveBearerToken(from: manualPairingInput) != nil else {
            connectionFeedback = "配对码格式不正确"
            return
        }

        isTestingConnection = true
        let name = manualName
        let pairing = manualPairingInput
        let clientID = store.watchClientID

        Task {
            defer { isTestingConnection = false }
            do {
                let info = try await client.ping(host: host, port: port, pairingInput: pairing, watchClientID: clientID)
                let resolvedName = info.hostName.isEmpty ? name : info.hostName
                guard let saved = store.upsertManualDevice(
                    host: host,
                    port: port,
                    name: resolvedName,
                    pairingInput: pairing
                ) else {
                    connectionFeedback = "保存失败，请检查输入"
                    return
                }
                let endpoint = MacEndpoint(host: host, port: port, isBonjour: false)
                probeEngine.markOnline(
                    deviceID: saved.id,
                    endpoint: endpoint,
                    hostName: saved.shortDisplayName,
                    remoteEnabled: info.remoteEnabled,
                    injectEnabled: info.injectEnabled
                )
                manualPairingInput = ""
                if !info.remoteEnabled {
                    connectionSucceeded = false
                    connectionFeedback = "已连上 \(saved.shortDisplayName)，但远程控制已关闭"
                } else if !info.injectEnabled {
                    connectionSucceeded = false
                    connectionFeedback = "已连上 \(saved.shortDisplayName)，请开启辅助功能"
                } else {
                    connectionSucceeded = true
                    connectionFeedback = "已连上 \(saved.shortDisplayName)"
                }
            } catch let error as MacClientError {
                connectionSucceeded = false
                connectionFeedback = error.userMessage
            } catch {
                connectionSucceeded = false
                connectionFeedback = "未连上 Mac"
            }
        }
    }

    func removeManualDevice(id: String) {
        store.removeDevice(id: id)
        probeEngine.removeStates(for: [id])
    }

    private func setupCallbacksIfNeeded() {
        guard !didSetupCallbacks else { return }
        didSetupCallbacks = true

        connectivity.onPayloadReceived = { [weak self] payload in
            self?.handleSyncPayload(payload)
        }
        bonjour.onRecordResolved = { [weak self] record in
            self?.handleBonjourRecord(record)
        }
    }

    private func handleSyncPayload(_ payload: WatchSyncPayload) {
        let result = store.applySyncPayload(payload, probeStates: probeEngine.probeStates)
        if !result.removedDeviceIDs.isEmpty {
            probeEngine.removeStates(for: result.removedDeviceIDs)
        }
        if result.changed || !store.devices.isEmpty {
            probeAll(force: true)
        }
    }

    private func handleBonjourRecord(_ record: BonjourTXTRecord) {
        guard record.endpoint.isValid else { return }
        if let matchedID = store.applyBonjourRecord(record),
           let device = store.devices.first(where: { $0.id == matchedID }) {
            probeEngine.probeDevice(device, deviceID: store.watchClientID) { [weak self] id, state in
                self?.handleProbeUpdate(deviceID: id, state: state)
            }
            return
        }
        // Fallback for older Macs without TXT `rid`: identify strictly via `/api/compute/route` HMAC.
        let candidates = store.devices
        guard !candidates.isEmpty else { return }
        Task { [weak self] in
            guard let self else { return }
            guard let matched = await self.probeEngine.identifyBonjourEndpoint(record.endpoint, among: candidates) else {
                return
            }
            self.store.bindBonjourEndpoint(
                record.endpoint,
                channel: record.channel,
                name: record.host ?? record.serviceName,
                toDeviceID: matched.id
            )
            if let refreshed = self.store.devices.first(where: { $0.id == matched.id }) {
                self.probeEngine.probeDevice(refreshed, deviceID: self.store.watchClientID) { [weak self] id, state in
                    self?.handleProbeUpdate(deviceID: id, state: state)
                }
            }
        }
    }

    private func probeAll(force: Bool) {
        probeEngine.probeAll(
            devices: store.devices,
            deviceID: store.watchClientID,
            force: force
        ) { [weak self] id, state in
            self?.handleProbeUpdate(deviceID: id, state: state)
        }
    }

    private func handleProbeUpdate(deviceID: String, state: DeviceProbeState) {
        if case .online(_, let hostName, _, _, let endpoint) = state.status {
            store.recordMatchedEndpoint(endpoint, forDeviceID: deviceID, hostName: hostName)
        }
    }

    private func prepareManualFormFromSelected() {
        if manualHost.isEmpty, let endpoint = selectedDevice?.endpoints.first {
            manualHost = endpoint.host
            manualPortText = String(endpoint.port)
            manualName = selectedDevice?.name ?? ""
        }
    }

    private func apply(_ effects: [DictationEffect]) {
        phase = machine.phase
        for effect in effects {
            switch effect {
            case .startRecording:
                waveform.reset()
                elapsedSeconds = 0
                beginAudioCapture()
            case .speechLocked:
                break
            case .cancelRecordingSilent, .cancelRecording:
                audio.cancel()
                waveform.reset()
                elapsedSeconds = 0
            case .finishAndSend:
                let pcmData = audio.stop()
                waveform.reset()
                uploadAudio(pcmData)
            case .hapticStart:
                WKInterfaceDevice.current().play(.start)
            case .hapticStop:
                WKInterfaceDevice.current().play(.stop)
            case .hapticSuccess:
                WKInterfaceDevice.current().play(.success)
            case .hapticFailure:
                WKInterfaceDevice.current().play(.failure)
            case .returnedToIdle:
                elapsedSeconds = 0
            }
        }
    }

    private func beginAudioCapture() {
        Task { [weak self] in
            guard let self else { return }
            let granted = await self.audio.requestPermission()
            guard granted else {
                let effects = self.machine.handle(.sendCompleted(.failure(message: "请允许麦克风权限"), at: Date()))
                self.apply(effects)
                return
            }
            // User may have lowered wrist or cancelled while awaiting permission.
            guard self.machine.isListening else { return }
            do {
                try self.audio.start { [weak self] rms in
                    Task { @MainActor in
                        self?.handleAudioLevel(rms)
                    }
                }
            } catch {
                let effects = self.machine.handle(.sendCompleted(.failure(message: "无法开启麦克风"), at: Date()))
                self.apply(effects)
            }
        }
    }

    private func handleAudioLevel(_ rms: Float) {
        waveform.push(rms: rms)
        let effects = machine.handle(.audioLevel(rms: rms, at: Date()))
        if !effects.isEmpty {
            apply(effects)
        }
    }

    private func uploadAudio(_ pcmData: Data) {
        guard let device = selectedDevice else {
            let effects = machine.handle(.sendCompleted(.failure(message: "请先在手机配对 Mac"), at: Date()))
            apply(effects)
            return
        }
        let endpoints = store.orderedEndpoints(for: device)
        let token = device.computeToken
        let clientID = store.watchClientID
        let deviceID = device.id
        let shortName = device.shortDisplayName

        Task {
            do {
                let matched = try await client.dictateAndInject(
                    endpoints: endpoints,
                    computeToken: token,
                    watchClientID: clientID,
                    pcmData: pcmData
                )
                store.recordMatchedEndpoint(matched, forDeviceID: deviceID)
                probeEngine.markOnline(
                    deviceID: deviceID,
                    endpoint: matched,
                    hostName: shortName,
                    remoteEnabled: true,
                    injectEnabled: true
                )
                let effects = machine.handle(.sendCompleted(.success, at: Date()))
                apply(effects)
            } catch let error as MacClientError {
                let message: String
                switch error {
                case .unreachable, .routeVerificationFailed:
                    probeEngine.markOffline(deviceID: deviceID, reason: "离线")
                    message = "\(shortName) 不在线 · 点此切换"
                case .unauthorized, .invalidToken:
                    probeEngine.markOffline(deviceID: deviceID, reason: "配对已失效")
                    message = error.userMessage
                case .forbidden:
                    probeEngine.markOffline(deviceID: deviceID, reason: "已被阻止")
                    message = error.userMessage
                default:
                    message = error.userMessage
                }
                let effects = machine.handle(.sendCompleted(.failure(message: message), at: Date()))
                apply(effects)
            } catch {
                probeEngine.markOffline(deviceID: deviceID, reason: "离线")
                let effects = machine.handle(.sendCompleted(.failure(message: "\(shortName) 不在线 · 点此切换"), at: Date()))
                apply(effects)
            }
        }
    }

    private func startTickLoop() {
        tickTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(for: .milliseconds(150))
                guard let self else { return }
                let now = Date()
                if let startedAt = self.machine.activeStartDate {
                    let secs = max(0, Int(now.timeIntervalSince(startedAt)))
                    if secs != self.elapsedSeconds {
                        self.elapsedSeconds = secs
                    }
                }
                let effects = self.machine.handle(.tick(at: now))
                if !effects.isEmpty {
                    self.apply(effects)
                }
            }
        }
    }
}
