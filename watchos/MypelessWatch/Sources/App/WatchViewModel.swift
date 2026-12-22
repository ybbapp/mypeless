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

    @Published var faceConfig: WatchFaceConfig {
        didSet { faceConfig.save() }
    }
    @Published private(set) var dailyStats: WatchDailyStats
    @Published private(set) var countdownTimer: WatchCountdownTimer
    @Published private(set) var batteryLevel: Float = -1
    @Published private(set) var batteryState: WKInterfaceDeviceBatteryState = .unknown

    @Published private(set) var phase: DictationPhase = .idle
    @Published private(set) var waveform = WaveformLevels(barCount: 9)
    @Published private(set) var elapsedSeconds: Int = 0
    @Published private(set) var livePartialText: String = ""
    @Published private(set) var lastDictateOutcome: WatchDictateOutcome?
    @Published private(set) var isTestingConnection = false
    @Published var connectionFeedback: String?
    @Published var connectionSucceeded = false
    @Published var isSwitcherPresented = false
    @Published var isSettingsPresented = false
    @Published var isFaceCustomizerPresented = false

    @Published var manualHost = ""
    @Published var manualPortText = "19421"
    @Published var manualName = ""
    @Published var manualPairingInput = ""

    private var machine = WristDictationStateMachine()
    private let audio = AudioCaptureService()
    private let client = MacDictateClient()
    private var activeSessionID = ""
    private var activeStream: WatchLiveStreamSession?
    private var activeStreamUsedLegacyState = false
    private var tickTask: Task<Void, Never>?
    private var tickCounter = 0
    private var wasWristActive = false
    private var didSetupCallbacks = false
    private var switcherOrderSnapshot: [String] = []
    private var cancellables = Set<AnyCancellable>()

    init() {
        self.faceConfig = WatchFaceConfig.load()
        self.dailyStats = WatchDailyStats.load()
        self.countdownTimer = WatchCountdownTimer.load()

        let device = WKInterfaceDevice.current()
        device.isBatteryMonitoringEnabled = true
        self.batteryLevel = device.batteryLevel
        self.batteryState = device.batteryState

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

    var selectedDeviceProbeState: DeviceProbeState {
        probeEngine.state(for: selectedDevice?.id)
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

    var batteryPercent: Int? {
        guard batteryLevel >= 0 else { return nil }
        return min(100, max(0, Int((batteryLevel * 100).rounded())))
    }

    var isBatteryCharging: Bool {
        batteryState == .charging || batteryState == .full
    }

    func stats(at date: Date) -> WatchDailyStats {
        dailyStats.normalized(for: date)
    }

    func handleAppearance() {
        setupCallbacksIfNeeded()
        refreshBatteryState()
        rollOverDailyStatsIfNeeded(at: Date())
        connectivity.activate()
        bonjour.start()
        probeAll(force: false)
    }

    func handleWristStateChanged(scenePhase: ScenePhase, isLuminanceReduced: Bool) {
        let now = Date()
        if scenePhase != .active {
            wasWristActive = false
            if machine.isListening {
                let effects = machine.handle(.wristLowered(at: now))
                apply(effects)
            }
            return
        }

        if isLuminanceReduced {
            wasWristActive = false
            if machine.isListening {
                let effects = machine.handle(.screenDimmed(at: now))
                if !effects.isEmpty {
                    apply(effects)
                }
            }
            return
        }

        let wasActive = wasWristActive
        wasWristActive = true
        if machine.isListening {
            let brightenEffects = machine.handle(.screenBrightened(at: now))
            if !brightenEffects.isEmpty {
                apply(brightenEffects)
            }
        }

        guard !wasActive else { return }
        refreshBatteryState()
        rollOverDailyStatsIfNeeded(at: now)
        // Wake straight into the last selected device; refresh silently in background.
        probeAll(force: false)
        if !store.hasDevices {
            connectivity.requestSync()
        }
        guard !isSwitcherPresented && !isSettingsPresented && !isFaceCustomizerPresented else { return }
        let effects = machine.handle(.wristRaised(at: now, autoRecordEnabled: store.autoRecordOnRaise))
        apply(effects)
    }

    func primaryActionTapped() {
        let effects = machine.handle(.manualToggle(at: Date()))
        apply(effects)
    }

    func cancelTapped() {
        let effects = machine.handle(.manualCancel(at: Date()))
        apply(effects)
    }

    func openFaceCustomizer() {
        WKInterfaceDevice.current().play(.click)
        isFaceCustomizerPresented = true
    }

    func openSettingsFromCustomizer() {
        isFaceCustomizerPresented = false
        Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(220))
            self.prepareManualFormFromSelected()
            self.isSettingsPresented = true
        }
    }

    // MARK: - Countdown Timer Controls

    func startTimer(minutes: Int) {
        WKInterfaceDevice.current().play(.click)
        countdownTimer.start(minutes: minutes, at: Date())
        countdownTimer.save()
    }

    func toggleTimerPauseResume() {
        WKInterfaceDevice.current().play(.click)
        let now = Date()
        switch countdownTimer.state {
        case .running:
            countdownTimer.pause(at: now)
        case .paused:
            countdownTimer.resume(at: now)
        case .idle, .finished:
            countdownTimer.start(minutes: 5, at: now)
        }
        countdownTimer.save()
    }

    func resetTimer() {
        WKInterfaceDevice.current().play(.click)
        countdownTimer.reset()
        countdownTimer.save()
    }

    // MARK: - Switcher & Settings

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
        autoSelectBestDeviceIfNeeded()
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
        autoSelectBestDeviceIfNeeded()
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
        autoSelectBestDeviceIfNeeded()
    }

    private func autoSelectBestDeviceIfNeeded(forceBeforeRecording: Bool = false) {
        if !forceBeforeRecording {
            guard !machine.isListening && phase != .sending else { return }
        }
        guard let bestID = DeviceMerger.autoSelectDeviceID(
            currentSelectedID: store.lastSelectedDeviceID,
            devices: store.devices,
            probeStates: probeEngine.probeStates
        ), bestID != store.lastSelectedDeviceID else {
            return
        }
        store.selectDevice(id: bestID)
    }

    private func prepareManualFormFromSelected() {
        if manualHost.isEmpty, let endpoint = selectedDevice?.endpoints.first {
            manualHost = endpoint.host
            manualPortText = String(endpoint.port)
            manualName = selectedDevice?.name ?? ""
        }
    }

    private func refreshBatteryState() {
        let device = WKInterfaceDevice.current()
        if !device.isBatteryMonitoringEnabled {
            device.isBatteryMonitoringEnabled = true
        }
        let level = device.batteryLevel
        let state = device.batteryState
        if level != batteryLevel {
            batteryLevel = level
        }
        if state != batteryState {
            batteryState = state
        }
    }

    private func rollOverDailyStatsIfNeeded(at date: Date) {
        if dailyStats.resetIfNeeded(for: date) {
            dailyStats.save()
        }
    }

    private func notifyMacWatchState(_ state: String, sessionID: String) {
        guard !sessionID.isEmpty, let device = selectedDevice else { return }
        let endpoints = store.orderedEndpoints(for: device)
        let verifiedEndpoint = probeEngine.state(for: device.id).matchedEndpoint
        let token = device.computeToken
        let clientID = store.watchClientID
        let dictateClient = client
        Task.detached(priority: .userInitiated) {
            await dictateClient.notifyWatchState(
                endpoints: endpoints,
                computeToken: token,
                watchClientID: clientID,
                state: state,
                sessionID: sessionID,
                verifiedEndpoint: verifiedEndpoint
            )
        }
    }

    private func apply(_ effects: [DictationEffect]) {
        phase = machine.phase
        for effect in effects {
            switch effect {
            case .startRecording:
                autoSelectBestDeviceIfNeeded(forceBeforeRecording: true)
                waveform.reset()
                elapsedSeconds = 0
                livePartialText = ""
                lastDictateOutcome = nil
                activeStreamUsedLegacyState = false
                let sessionID = UUID().uuidString
                activeSessionID = sessionID
                let stream = startLiveStreamIfAvailable(sessionID: sessionID)
                activeStream = stream
                beginAudioCapture(stream: stream)
            case .speechLocked:
                break
            case .cancelRecordingSilent, .cancelRecording:
                audio.cancel()
                waveform.reset()
                elapsedSeconds = 0
                livePartialText = ""
                let stream = activeStream
                let usedLegacy = activeStreamUsedLegacyState
                let cancelledSession = activeSessionID
                activeStream = nil
                activeStreamUsedLegacyState = false
                activeSessionID = ""
                if let stream {
                    Task { await stream.cancel() }
                }
                if usedLegacy || stream == nil {
                    notifyMacWatchState("cancelled", sessionID: cancelledSession)
                }
            case .finishAndSend:
                let capture = audio.stop()
                waveform.reset()
                let stream = activeStream
                let usedLegacy = activeStreamUsedLegacyState
                let sessionID = activeSessionID.isEmpty ? UUID().uuidString : activeSessionID
                activeStream = nil
                activeStreamUsedLegacyState = false
                activeSessionID = ""
                finishDictation(stream: stream, capture: capture, sessionID: sessionID, usedLegacyState: usedLegacy)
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
                livePartialText = ""
            }
        }
    }

    private func startLiveStreamIfAvailable(sessionID: String) -> WatchLiveStreamSession? {
        guard let device = selectedDevice else { return nil }
        let endpoints = store.orderedEndpoints(for: device)
        let verifiedEndpoint = probeEngine.state(for: device.id).matchedEndpoint
        return client.makeLiveStreamSession(
            endpoints: endpoints,
            computeToken: device.computeToken,
            watchClientID: store.watchClientID,
            sessionID: sessionID,
            verifiedEndpoint: verifiedEndpoint,
            onPartial: { [weak self] text in
                Task { @MainActor [weak self] in
                    guard let self, self.activeSessionID == sessionID, self.machine.isListening else { return }
                    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
                    let changed = trimmed != self.livePartialText
                    self.livePartialText = trimmed
                    let isProbing: Bool
                    if case .probing = self.machine.phase {
                        isProbing = true
                    } else {
                        isProbing = false
                    }
                    if !trimmed.isEmpty && (changed || isProbing) {
                        let effects = self.machine.handle(.partialTranscriptReceived(at: Date()))
                        if !effects.isEmpty {
                            self.apply(effects)
                        }
                    }
                }
            },
            onFallbackActivated: { [weak self] in
                Task { @MainActor [weak self] in
                    guard let self, self.activeSessionID == sessionID, self.machine.isListening else { return }
                    self.activeStreamUsedLegacyState = true
                    self.notifyMacWatchState("listening", sessionID: sessionID)
                }
            },
            onServerCancelled: { [weak self] in
                Task { @MainActor [weak self] in
                    guard let self, self.activeSessionID == sessionID, self.machine.isListening else { return }
                    self.activeStream = nil
                    self.activeStreamUsedLegacyState = false
                    self.activeSessionID = ""
                    let effects = self.machine.handle(.manualCancel(at: Date()))
                    self.apply(effects)
                }
            }
        )
    }

    private func beginAudioCapture(stream: WatchLiveStreamSession?) {
        Task { [weak self] in
            guard let self else { return }
            let granted = await self.audio.requestPermission()
            guard granted else {
                let cancelledStream = self.activeStream
                let usedLegacy = self.activeStreamUsedLegacyState
                let cancelledSession = self.activeSessionID
                self.activeStream = nil
                self.activeStreamUsedLegacyState = false
                self.activeSessionID = ""
                if let cancelledStream {
                    await cancelledStream.cancel()
                }
                if usedLegacy || cancelledStream == nil {
                    self.notifyMacWatchState("cancelled", sessionID: cancelledSession)
                }
                let effects = self.machine.handle(.sendCompleted(.failure(message: "请允许麦克风权限"), at: Date()))
                self.apply(effects)
                return
            }
            // User may have lowered wrist or cancelled while awaiting permission.
            guard self.machine.isListening else { return }
            do {
                try self.audio.start(
                    onLevel: { [weak self] rms in
                        Task { @MainActor in
                            self?.handleAudioLevel(rms)
                        }
                    },
                    onPCMChunk: { chunk in
                        guard let stream else { return }
                        Task {
                            await stream.pushPCM(chunk)
                        }
                    }
                )
                let captureEffects = self.machine.handle(.captureStarted(at: Date()))
                self.apply(captureEffects)
            } catch {
                let cancelledStream = self.activeStream
                let usedLegacy = self.activeStreamUsedLegacyState
                let cancelledSession = self.activeSessionID
                self.activeStream = nil
                self.activeStreamUsedLegacyState = false
                self.activeSessionID = ""
                if let cancelledStream {
                    await cancelledStream.cancel()
                }
                if usedLegacy || cancelledStream == nil {
                    self.notifyMacWatchState("cancelled", sessionID: cancelledSession)
                }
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

    private func finishDictation(
        stream: WatchLiveStreamSession?,
        capture: AudioCaptureStopResult,
        sessionID: String,
        usedLegacyState: Bool
    ) {
        guard let device = selectedDevice else {
            if let stream {
                Task { await stream.cancel() }
            }
            let effects = machine.handle(.sendCompleted(.failure(message: "请先在手机配对 Mac"), at: Date()))
            apply(effects)
            return
        }
        guard !capture.fullPCM.isEmpty else {
            if let stream {
                Task { await stream.cancel() }
            }
            if usedLegacyState || stream == nil {
                notifyMacWatchState("cancelled", sessionID: sessionID)
            }
            let effects = machine.handle(.sendCompleted(.failure(message: MacClientError.noSpeech.userMessage), at: Date()))
            apply(effects)
            return
        }

        let endpoints = store.orderedEndpoints(for: device)
        let token = device.computeToken
        let clientID = store.watchClientID
        let deviceID = device.id
        let shortName = device.shortDisplayName
        let existingInjectEnabled: Bool = {
            if case .online(_, _, _, let injectEnabled, _) = probeEngine.state(for: deviceID).status {
                return injectEnabled
            }
            return true
        }()

        Task {
            if let stream {
                let result = await stream.finish(trailingPCM: capture.trailingChunk)
                switch result {
                case .completed(let streamOutcome):
                    let outcome = WatchDictateOutcome(
                        endpoint: streamOutcome.endpoint,
                        finalText: streamOutcome.finalText,
                        injected: streamOutcome.injected,
                        copied: streamOutcome.copied
                    )
                    completeDictationSuccess(
                        outcome: outcome,
                        deviceID: deviceID,
                        shortName: shortName,
                        existingInjectEnabled: existingInjectEnabled
                    )
                    return
                case .failed(let error):
                    if error == .noSpeech && usedLegacyState {
                        notifyMacWatchState("cancelled", sessionID: sessionID)
                    }
                    completeDictationError(error, deviceID: deviceID, shortName: shortName)
                    return
                case .cancelled:
                    let effects = machine.handle(.sendCompleted(.failure(message: "已取消"), at: Date()))
                    apply(effects)
                    return
                case .fallbackRequired:
                    break
                }
            }

            // Smooth HTTP fallback using the exact same sessionID (deduplicated on Mac) and full local PCM buffer.
            do {
                let outcome = try await client.dictateAndInject(
                    endpoints: endpoints,
                    computeToken: token,
                    watchClientID: clientID,
                    sessionID: sessionID,
                    pcmData: capture.fullPCM
                )
                completeDictationSuccess(
                    outcome: outcome,
                    deviceID: deviceID,
                    shortName: shortName,
                    existingInjectEnabled: existingInjectEnabled
                )
            } catch let error as MacClientError {
                if error == .noSpeech {
                    notifyMacWatchState("cancelled", sessionID: sessionID)
                }
                completeDictationError(error, deviceID: deviceID, shortName: shortName)
            } catch {
                probeEngine.markOffline(deviceID: deviceID, reason: "离线")
                let effects = machine.handle(.sendCompleted(.failure(message: "\(shortName) 不在线 · 点此切换"), at: Date()))
                apply(effects)
                autoSelectBestDeviceIfNeeded()
            }
        }
    }

    private func completeDictationSuccess(
        outcome: WatchDictateOutcome,
        deviceID: String,
        shortName: String,
        existingInjectEnabled: Bool
    ) {
        lastDictateOutcome = outcome
        let now = Date()
        dailyStats.record(text: outcome.finalText, at: now)
        dailyStats.save()

        store.recordMatchedEndpoint(outcome.endpoint, forDeviceID: deviceID)
        probeEngine.markOnline(
            deviceID: deviceID,
            endpoint: outcome.endpoint,
            hostName: shortName,
            remoteEnabled: true,
            injectEnabled: outcome.injected ? true : existingInjectEnabled
        )
        let effects = machine.handle(.sendCompleted(.success, at: now))
        apply(effects)
    }

    private func completeDictationError(_ error: MacClientError, deviceID: String, shortName: String) {
        let message: String
        var shouldAutoSwitch = false
        switch error {
        case .unreachable, .routeVerificationFailed:
            probeEngine.markOffline(deviceID: deviceID, reason: "离线")
            message = "\(shortName) 不在线 · 点此切换"
            shouldAutoSwitch = true
        case .unauthorized, .invalidToken:
            probeEngine.markOffline(deviceID: deviceID, reason: "配对已失效")
            message = error.userMessage
            shouldAutoSwitch = true
        case .forbidden:
            probeEngine.markOffline(deviceID: deviceID, reason: "已被阻止")
            message = error.userMessage
            shouldAutoSwitch = true
        default:
            message = error.userMessage
        }
        let effects = machine.handle(.sendCompleted(.failure(message: message), at: Date()))
        apply(effects)
        if shouldAutoSwitch {
            autoSelectBestDeviceIfNeeded()
        }
    }

    private func startTickLoop() {
        tickTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(for: .milliseconds(150))
                guard let self else { return }
                let now = Date()
                self.tickCounter &+= 1
                if let startedAt = self.machine.activeStartDate {
                    let secs = max(0, Int(now.timeIntervalSince(startedAt)))
                    if secs != self.elapsedSeconds {
                        self.elapsedSeconds = secs
                    }
                }
                if self.countdownTimer.checkCompletion(at: now) {
                    self.countdownTimer.save()
                    WKInterfaceDevice.current().play(.notification)
                }
                if self.tickCounter % 30 == 0 {
                    self.refreshBatteryState()
                    self.rollOverDailyStatsIfNeeded(at: now)
                }
                let effects = self.machine.handle(.tick(at: now))
                if !effects.isEmpty {
                    self.apply(effects)
                }
            }
        }
    }
}
