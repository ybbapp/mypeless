import Combine
import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import SwiftUI
import WatchKit

@MainActor
final class WatchViewModel: ObservableObject {
    @Published var settings = WatchSettingsStore()
    @Published var bonjour = BonjourMacBrowser()

    @Published private(set) var phase: DictationPhase = .idle
    @Published private(set) var waveform = WaveformLevels(barCount: 9)
    @Published private(set) var elapsedSeconds: Int = 0
    @Published private(set) var macReachable = false
    @Published private(set) var macStatusText = "未连接 Mac"
    @Published private(set) var isTestingConnection = false
    @Published var connectionFeedback: String?
    @Published var selectedPage: Int = 0

    private var machine = WristDictationStateMachine()
    private let audio = AudioCaptureService()
    private let client = MacDictateClient()
    private var tickTask: Task<Void, Never>?
    private var pingTask: Task<Void, Never>?
    private var wasWristActive = false
    private var settingsCancellable: AnyCancellable?
    private var bonjourCancellable: AnyCancellable?

    init() {
        settingsCancellable = settings.objectWillChange.sink { [weak self] _ in
            self?.objectWillChange.send()
        }
        bonjourCancellable = bonjour.objectWillChange.sink { [weak self] _ in
            self?.objectWillChange.send()
        }
        startTickLoop()
    }

    deinit {
        tickTask?.cancel()
        pingTask?.cancel()
    }

    func handleAppearance() {
        bonjour.start()
        refreshConnectionStatus()
    }

    func handleWristStateChanged(scenePhase: ScenePhase, isLuminanceReduced: Bool) {
        let isWristUp = (scenePhase == .active && !isLuminanceReduced)
        defer { wasWristActive = isWristUp }

        if isWristUp && !wasWristActive {
            refreshConnectionStatus()
            // Do not auto-record while user is configuring Settings.
            guard selectedPage == 0 else { return }
            let effects = machine.handle(.wristRaised(at: Date(), autoRecordEnabled: settings.autoRecordOnRaise))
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

    func selectDiscoveredMac(_ mac: DiscoveredMac) {
        settings.select(host: mac.host, port: mac.port, name: mac.name)
        connectionFeedback = nil
        refreshConnectionStatus()
    }

    func testConnection() {
        guard !isTestingConnection else { return }
        isTestingConnection = true
        connectionFeedback = nil
        let host = settings.macHost
        let port = settings.macPort
        let pairing = settings.pairingInput

        Task {
            defer { isTestingConnection = false }
            do {
                let info = try await client.ping(host: host, port: port, pairingInput: pairing)
                settings.macName = info.hostName
                macReachable = info.remoteEnabled && info.injectEnabled
                if !info.remoteEnabled {
                    connectionFeedback = "已连上 \(info.hostName)，但 Mac 已关闭远程控制"
                    macStatusText = "需开启远程控制"
                } else if !info.injectEnabled {
                    connectionFeedback = "已连上 \(info.hostName)，请开启 Mac 辅助功能"
                    macStatusText = "需开启辅助功能"
                } else {
                    connectionFeedback = "已连上 \(info.hostName)"
                    macStatusText = "Mac 已连接"
                }
            } catch let error as MacClientError {
                macReachable = false
                macStatusText = "未连接 Mac"
                connectionFeedback = error.userMessage
            } catch {
                macReachable = false
                macStatusText = "未连接 Mac"
                connectionFeedback = "未连上 Mac"
            }
        }
    }

    func refreshConnectionStatus() {
        pingTask?.cancel()
        guard settings.isConfigured else {
            macReachable = false
            macStatusText = "未连接 Mac"
            return
        }
        let host = settings.macHost
        let port = settings.macPort
        let pairing = settings.pairingInput
        pingTask = Task {
            do {
                let info = try await client.ping(host: host, port: port, pairingInput: pairing)
                guard !Task.isCancelled else { return }
                if settings.macName.isEmpty {
                    settings.macName = info.hostName
                }
                macReachable = info.remoteEnabled && info.injectEnabled
                macStatusText = macReachable ? "Mac 已连接" : "Mac 需检查权限"
            } catch {
                guard !Task.isCancelled else { return }
                macReachable = false
                macStatusText = "未连接 Mac"
            }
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
        guard settings.isConfigured else {
            let effects = machine.handle(.sendCompleted(.failure(message: "请先在设置中配对 Mac"), at: Date()))
            apply(effects)
            return
        }
        let host = settings.macHost
        let port = settings.macPort
        let pairing = settings.pairingInput
        Task {
            do {
                try await client.dictateAndInject(host: host, port: port, pairingInput: pairing, pcmData: pcmData)
                macReachable = true
                macStatusText = "Mac 已连接"
                let effects = machine.handle(.sendCompleted(.success, at: Date()))
                apply(effects)
            } catch let error as MacClientError {
                if error == .unreachable {
                    macReachable = false
                    macStatusText = "未连接 Mac"
                }
                let effects = machine.handle(.sendCompleted(.failure(message: error.userMessage), at: Date()))
                apply(effects)
            } catch {
                macReachable = false
                macStatusText = "未连接 Mac"
                let effects = machine.handle(.sendCompleted(.failure(message: "未连上 Mac"), at: Date()))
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
