import AVFoundation
import CallKit
import UIKit

final class RemoteInput: NSObject, MyGoPlugin, CXProviderDelegate {
    private var engine: AVAudioEngine?
    private var sessionCategory: AVAudioSession.Category?
    private var keepAlive = false
    private var callKitWanted = false
    private var callHostName = ""
    private var recording = false
    private var tapped = false
    private var interrupted = false
    private weak var observed: UIView?

    private var callProvider: CXProvider?
    private let callController = CXCallController()
    private var activeCallUUID: UUID?
    private var callAudioActive = false
    private var callMuted = false
    private var endingProgrammatically = false
    private var mutingProgrammatically = false

    override init() {
        super.init()
        NotificationCenter.default.addObserver(self, selector: #selector(interruption(_:)),
            name: AVAudioSession.interruptionNotification, object: AVAudioSession.sharedInstance())
    }

    private func ensureProvider() -> CXProvider {
        if let existing = callProvider {
            return existing
        }
        let config = CXProviderConfiguration()
        config.supportsVideo = false
        config.maximumCallGroups = 1
        config.maximumCallsPerCallGroup = 1
        config.supportedHandleTypes = [.generic]
        config.includesCallsInRecents = false
        let provider = CXProvider(configuration: config)
        provider.setDelegate(self, queue: DispatchQueue.main)
        callProvider = provider
        return provider
    }

    private func callDisplayName() -> String {
        let host = callHostName.trimmingCharacters(in: .whitespacesAndNewlines)
        return host.isEmpty ? "Mypeless 语音连接" : "Mypeless · \(host)"
    }

    private func startCallKitSession() {
        let provider = ensureProvider()
        let title = callDisplayName()
        if let uuid = activeCallUUID {
            let update = CXCallUpdate()
            update.localizedCallerName = title
            update.hasVideo = false
            update.supportsHolding = false
            update.supportsGrouping = false
            update.supportsUngrouping = false
            update.supportsDTMF = false
            provider.reportCall(with: uuid, updated: update)
            return
        }
        let uuid = UUID()
        activeCallUUID = uuid
        endingProgrammatically = false
        let handle = CXHandle(type: .generic, value: title)
        let action = CXStartCallAction(call: uuid, handle: handle)
        action.isVideo = false
        action.contactIdentifier = title
        let tx = CXTransaction(action: action)
        callController.request(tx) { [weak self] error in
            DispatchQueue.main.async {
                guard let self else { return }
                if let error {
                    if self.activeCallUUID == uuid {
                        self.activeCallUUID = nil
                        self.callAudioActive = false
                    }
                    self.callKitWanted = false
                    PluginHost.emit("remoteinput", "callError", ["message": error.localizedDescription])
                    try? self.updateAudio()
                }
            }
        }
    }

    private func endCallKitSession() {
        guard let uuid = activeCallUUID else { return }
        endingProgrammatically = true
        let action = CXEndCallAction(call: uuid)
        let tx = CXTransaction(action: action)
        callController.request(tx) { [weak self] error in
            DispatchQueue.main.async {
                guard let self else { return }
                if error != nil, self.activeCallUUID == uuid {
                    self.activeCallUUID = nil
                    self.callAudioActive = false
                    self.endingProgrammatically = false
                    try? self.updateAudio()
                }
            }
        }
    }

    private func syncCallMuted(_ muted: Bool) {
        callMuted = muted
        guard let uuid = activeCallUUID else { return }
        mutingProgrammatically = true
        let action = CXSetMutedCallAction(call: uuid, muted: muted)
        callController.request(CXTransaction(action: action)) { [weak self] _ in
            DispatchQueue.main.async {
                self?.mutingProgrammatically = false
            }
        }
    }

    // MARK: - CXProviderDelegate

    func providerDidReset(_ provider: CXProvider) {
        activeCallUUID = nil
        callAudioActive = false
        endingProgrammatically = false
        mutingProgrammatically = false
        releaseEngine()
    }

    func provider(_ provider: CXProvider, perform action: CXStartCallAction) {
        let session = AVAudioSession.sharedInstance()
        do {
            try session.setCategory(.playAndRecord, mode: .voiceChat,
                options: [.allowBluetooth, .allowBluetoothA2DP, .defaultToSpeaker])
        } catch {
            action.fail()
            return
        }
        let update = CXCallUpdate()
        update.localizedCallerName = callDisplayName()
        update.hasVideo = false
        update.supportsHolding = false
        update.supportsGrouping = false
        update.supportsUngrouping = false
        update.supportsDTMF = false
        provider.reportCall(with: action.callUUID, updated: update)
        provider.reportOutgoingCall(with: action.callUUID, startedConnectingAt: Date())
        provider.reportOutgoingCall(with: action.callUUID, connectedAt: Date())
        action.fulfill()
    }

    func provider(_ provider: CXProvider, perform action: CXEndCallAction) {
        let programmatic = endingProgrammatically
        endingProgrammatically = false
        if activeCallUUID == action.callUUID {
            activeCallUUID = nil
        }
        callAudioActive = false
        releaseEngine()
        action.fulfill()
        if !programmatic {
            keepAlive = false
            callKitWanted = false
            recording = false
            PluginHost.emit("remoteinput", "callEnded")
        } else {
            try? updateAudio()
        }
    }

    func provider(_ provider: CXProvider, perform action: CXSetMutedCallAction) {
        let programmatic = mutingProgrammatically
        mutingProgrammatically = false
        callMuted = action.isMuted
        action.fulfill()
        if !programmatic {
            PluginHost.emit("remoteinput", "callMuted", ["muted": action.isMuted])
        }
    }

    func provider(_ provider: CXProvider, didActivate audioSession: AVAudioSession) {
        callAudioActive = true
        do {
            try startEngineForCallKit()
        } catch {
            PluginHost.emit("remoteinput", "powerError")
        }
    }

    func provider(_ provider: CXProvider, didDeactivate audioSession: AVAudioSession) {
        callAudioActive = false
        releaseEngine()
    }

    // MARK: - AVAudioSession Interruption

    @objc private func interruption(_ note: Notification) {
        guard let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
              let kind = AVAudioSession.InterruptionType(rawValue: raw) else { return }
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.interrupted = kind == .began
            if self.interrupted {
                self.releaseEngine()
            } else if self.activeCallUUID != nil {
                if self.callAudioActive {
                    try? self.startEngineForCallKit()
                }
            } else if self.keepAlive || self.recording {
                do { try self.updateAudio() } catch {
                    PluginHost.emit("remoteinput", "powerError")
                }
            }
        }
    }

    // MARK: - MyGoPlugin

    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        do {
            switch method {
            case "observe": observe()
            case "keepScreenOn": UIApplication.shared.isIdleTimerDisabled = args["enabled"] as? Bool == true
            case "keepAlive":
                keepAlive = args["enabled"] as? Bool == true
                callKitWanted = keepAlive && (args["callKit"] as? Bool == true)
                if let host = args["host"] as? String {
                    callHostName = host
                }
                if callKitWanted {
                    startCallKitSession()
                } else {
                    if activeCallUUID != nil {
                        endCallKitSession()
                    }
                    try updateAudio()
                }
            case "setCallMuted":
                syncCallMuted(args["muted"] as? Bool == true)
            case "start":
                guard !interrupted else { throw PluginFailure("Interrupted") }
                recording = true
                if activeCallUUID != nil {
                    if callAudioActive {
                        try startEngineForCallKit()
                    }
                } else {
                    try updateAudio()
                }
            case "stop":
                recording = false
                if activeCallUUID != nil {
                    removeTap()
                } else {
                    try updateAudio()
                }
            default: return reply(.failure(PluginFailure("NoMethod")))
            }
            reply(.success(nil))
        } catch {
            if method == "start" {
                recording = false
                if activeCallUUID == nil {
                    try? updateAudio()
                }
            }
            reply(.failure(PluginFailure("Microphone")))
        }
    }

    private func observe() {
        guard let view = PluginHost.window else { return }
        guard observed !== view else { return }
        observed = view
        let tap = UITapGestureRecognizer(target: self, action: #selector(rightClick))
        tap.numberOfTouchesRequired = 2
        tap.cancelsTouchesInView = true
        view.addGestureRecognizer(tap)
        let pan = UIPanGestureRecognizer(target: self, action: #selector(scroll(_:)))
        pan.minimumNumberOfTouches = 2
        pan.maximumNumberOfTouches = 2
        pan.cancelsTouchesInView = true
        view.addGestureRecognizer(pan)
    }

    @objc private func rightClick() {
        PluginHost.emit("remoteinput", "two", ["tap": true])
    }

    @objc private func scroll(_ pan: UIPanGestureRecognizer) {
        guard pan.state == .began || pan.state == .changed else { return }
        let delta = pan.translation(in: pan.view)
        pan.setTranslation(.zero, in: pan.view)
        PluginHost.emit("remoteinput", "two", ["dx": delta.x, "dy": delta.y])
    }

    private func removeTap() {
        if tapped {
            engine?.inputNode.removeTap(onBus: 0)
            tapped = false
        }
    }

    private func releaseEngine() {
        removeTap()
        engine?.stop()
        engine = nil
        sessionCategory = nil
    }

    private func makeSilentEngine() -> AVAudioEngine {
        let audio = AVAudioEngine()
        let silence = AVAudioSourceNode { silent, _, _, buffers in
            silent.pointee = true
            for buffer in UnsafeMutableAudioBufferListPointer(buffers) {
                if let bytes = buffer.mData { memset(bytes, 0, Int(buffer.mDataByteSize)) }
            }
            return noErr
        }
        audio.attach(silence)
        audio.connect(silence, to: audio.mainMixerNode, format: nil)
        return audio
    }

    private func startEngineForCallKit() throws {
        guard !interrupted, activeCallUUID != nil else { return }
        if engine == nil {
            engine = makeSilentEngine()
            sessionCategory = .playAndRecord
        }
        guard let audio = engine else { return }
        if !recording {
            removeTap()
            if !audio.isRunning {
                audio.prepare()
                try audio.start()
            }
            return
        }
        if !tapped {
            if audio.isRunning {
                audio.stop()
            }
            try installTap(audio)
        }
        if !audio.isRunning {
            audio.prepare()
            try audio.start()
        }
    }

    private func updateAudio() throws {
        guard activeCallUUID == nil else {
            if callAudioActive {
                try startEngineForCallKit()
            }
            return
        }
        let session = AVAudioSession.sharedInstance()
        if !recording && !keepAlive {
            guard engine != nil else { return }
            releaseEngine()
            try session.setActive(false, options: .notifyOthersOnDeactivation)
            return
        }
        guard !interrupted else { return }
        let desiredCategory: AVAudioSession.Category = recording ? .playAndRecord : .playback
        if engine == nil || sessionCategory != desiredCategory {
            releaseEngine()
            if recording {
                try session.setCategory(.playAndRecord, mode: .default,
                    options: [.defaultToSpeaker, .allowBluetooth, .allowBluetoothA2DP, .mixWithOthers])
            } else {
                try session.setCategory(.playback, mode: .default, options: [.mixWithOthers])
            }
            try session.setActive(true)
            engine = makeSilentEngine()
            sessionCategory = desiredCategory
        }
        guard let audio = engine else { return }
        if !recording { removeTap() }
        if recording && !tapped { try installTap(audio) }
        if !audio.isRunning { try audio.start() }
    }

    private func installTap(_ audio: AVAudioEngine) throws {
        let input = audio.inputNode
        let source = input.outputFormat(forBus: 0)
        guard source.sampleRate > 0, source.channelCount > 0,
              let target = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: false),
              let converter = AVAudioConverter(from: source, to: target) else { throw PluginFailure("Format") }
        input.installTap(onBus: 0, bufferSize: 960, format: source) { buffer, _ in
            let capacity = AVAudioFrameCount(ceil(Double(buffer.frameLength) * 16000 / source.sampleRate)) + 32
            guard let output = AVAudioPCMBuffer(pcmFormat: target, frameCapacity: capacity) else { return }
            var supplied = false
            let result = converter.convert(to: output, error: nil) { _, status in
                if supplied { status.pointee = .noDataNow; return nil }
                supplied = true
                status.pointee = .haveData
                return buffer
            }
            if result != .error, output.frameLength > 0, let samples = output.int16ChannelData {
                let data = Data(bytes: samples[0], count: Int(output.frameLength) * 2)
                PluginHost.emit("remoteinput", "pcm", ["data": data.base64EncodedString()])
            }
        }
        tapped = true
    }
}
