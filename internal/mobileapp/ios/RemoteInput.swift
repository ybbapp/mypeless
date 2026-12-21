import AVFoundation
import CallKit
import CoreMotion
import UIKit
import UniformTypeIdentifiers

final class RemoteInput: NSObject, MyGoPlugin, CXProviderDelegate, UIDropInteractionDelegate {
    private var engine: AVAudioEngine?
    private var sessionCategory: AVAudioSession.Category?
    private var sessionMode: AVAudioSession.Mode?
    private var keepAlive = false
    private var callKitWanted = false
    private var proximityWanted = false
    private let motion = CMMotionManager()
    private var handsetEpoch = 0
    private var practice = false
    private var backgrounded = false
    private var posture = ""
    private var lastCallReady: Bool?
    private var isNear = false
    private var callHostName = ""
    private var recording = false
    private var tapped = false
    private var interrupted = false
    private weak var observed: UIView?

    private var callProvider: CXProvider?
    private let callController = CXCallController()
    private var activeCallUUID: UUID?
    private var callAudioActive = false {
        didSet { reportCallReady() }
    }
    private var callMuted = false
    private var endingProgrammatically = false
    private var mutingProgrammatically = false
    // The audio tap runs off the main thread. Divert its PCM while the
    // keyboard owns capture, without opening a second microphone session.
    private let routeLock = NSLock()
    private var destination: IMERecorder?
    private var bridge: IMERecorder? {
        get { routeLock.withLock { destination } }
        set {
            routeLock.withLock { destination = newValue }
            reportCallReady()
        }
    }
    private var borrowedTap = false
    private var bridgePaused = false
    private var bridgeFinished = false
    private weak var bridgeAlert: UIAlertController?
    private var reportedReady: Bool?
    private var reportedReason = ""

    private var captureTimer: Timer?
    private var keyboardCapturing = false // protected by routeLock on the audio thread
    private let lanBrowser = LANBrowser()

    deinit {
        lanBrowser.stop()
        motion.stopDeviceMotionUpdates()
        motion.stopAccelerometerUpdates()
        CFNotificationCenterRemoveEveryObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque())
        captureTimer?.invalidate()
    }

    private func keyboardCapture(_ active: Bool) {
        captureTimer?.invalidate()
        captureTimer = nil
        if active {
            captureTimer = Timer.scheduledTimer(withTimeInterval: 65, repeats: false) { [weak self] _ in
                self?.keyboardCapture(false)
            }
        }
        guard active != keyboardCapturing else { return }
        routeLock.withLock { keyboardCapturing = active }
        reportCallReady()
        if !active {
            recoverAudio()
            return
        }
        guard engine != nil || bridge != nil else { return }
        pauseBridge()
        releaseEngine()
        // CallKit owns activation for an ongoing call. Leave its UUID and desired state intact.
        if activeCallUUID == nil {
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        }
        if recording { emitMic(reason: "interrupted") }
    }

    override init() {
        super.init()
        for event in [IMEStore.captureBegin, IMEStore.captureEnd] {
            CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(),
                Unmanaged.passUnretained(self).toOpaque(), { _, observer, name, _, _ in
                    guard let observer, let name else { return }
                    let remote = Unmanaged<RemoteInput>.fromOpaque(observer).takeUnretainedValue()
                    let active = name.rawValue == IMEStore.captureBegin
                    DispatchQueue.main.async { [weak remote] in remote?.keyboardCapture(active) }
                }, event, nil, .deliverImmediately)
        }
        NotificationCenter.default.addObserver(self, selector: #selector(becameActive), name: UIApplication.didBecomeActiveNotification, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(enteredBackground), name: UIApplication.didEnterBackgroundNotification, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(interruption(_:)),
            name: AVAudioSession.interruptionNotification, object: AVAudioSession.sharedInstance())
        NotificationCenter.default.addObserver(self, selector: #selector(engineChanged(_:)),
            name: .AVAudioEngineConfigurationChange, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(proximityChanged),
            name: UIDevice.proximityStateDidChangeNotification, object: nil)
        WatchSync.shared.activate()
    }

    @objc private func becameActive() {
        backgrounded = false
        syncProximityMonitoring()
        checkBridge()
    }

    @objc private func enteredBackground() {
        backgrounded = true
        lanBrowser.stop()
        cancelBridge()
        syncProximityMonitoring()
        PluginHost.emit("remoteinput", "background")
    }

    private func reportCallReady() {
        let ready = callAudioActive && callKitWanted && activeCallUUID != nil &&
            !endingProgrammatically && !interrupted && !keyboardCapturing && bridge == nil
        guard ready != lastCallReady else { return }
        lastCallReady = ready
        PluginHost.emit("remoteinput", "keepAliveReady", ["ready": ready])
        syncProximityMonitoring()
    }

    private var monitoringHandset: Bool {
        handsetEpoch != 0 && (practice || lastCallReady == true || !backgrounded)
    }

    private func stopHandsetMotion() {
        motion.stopDeviceMotionUpdates()
        motion.stopAccelerometerUpdates()
        posture = ""
    }

    // CoreMotion gravity points downward toward Earth (in units of g):
    //   faceDown   : screen faces ground       -> g.z >  0.82
    //   upsideDown : top edge faces ground     -> g.y >  0.70
    //   flat       : screen up / low tilt      -> abs(g.z) > 0.82 && g.y > -0.48
    //   raised     : ~38°-85° upright to mouth -> g.y <= -0.62, g.z in [-0.80, 0.20], |g.x| <= 0.45
    //   upright    : other upright angles
    private func classifyGravity(x: Double, y: Double, z: Double) -> String {
        if z > 0.82 { return "faceDown" }
        if y > 0.70 { return "upsideDown" }
        if abs(z) > 0.82 && y > -0.48 { return "flat" }
        if y <= -0.62 && z >= -0.80 && z <= 0.20 && abs(x) <= 0.45 { return "raised" }
        return "upright"
    }

    private func syncProximityMonitoring() {
        let device = UIDevice.current
        let wanted = proximityWanted || monitoringHandset
        if device.isProximityMonitoringEnabled != wanted {
            device.isProximityMonitoringEnabled = wanted
        }
        let proximityAvailable = device.isProximityMonitoringEnabled
        let raiseAvailable = motion.isDeviceMotionAvailable || motion.isAccelerometerAvailable
        let available = proximityAvailable || raiseAvailable
        if monitoringHandset {
            PluginHost.emit("remoteinput", "proximityAvailable", [
                "epoch": handsetEpoch,
                "available": available,
                "proximityAvailable": proximityAvailable,
                "raiseAvailable": raiseAvailable,
                "screenOff": proximityAvailable,
            ])
        }
        if monitoringHandset && available {
            if !raiseAvailable {
                sendPosture("upright")
            } else if motion.isDeviceMotionAvailable {
                if !motion.isDeviceMotionActive {
                    motion.deviceMotionUpdateInterval = 0.05
                    let epoch = handsetEpoch
                    motion.startDeviceMotionUpdates(to: .main) { [weak self] sample, _ in
                        guard let self, self.monitoringHandset, self.handsetEpoch == epoch,
                              let g = sample?.gravity else { return }
                        self.sendPosture(self.classifyGravity(x: g.x, y: g.y, z: g.z))
                    }
                }
            } else if !motion.isAccelerometerActive {
                motion.accelerometerUpdateInterval = 0.05
                let epoch = handsetEpoch
                motion.startAccelerometerUpdates(to: .main) { [weak self] sample, _ in
                    guard let self, self.monitoringHandset, self.handsetEpoch == epoch,
                          let a = sample?.acceleration else { return }
                    self.sendPosture(self.classifyGravity(x: a.x, y: a.y, z: a.z))
                }
            }
        } else {
            stopHandsetMotion()
        }
        if proximityAvailable {
            proximityChanged()
        } else if isNear {
            isNear = false
            PluginHost.emit("remoteinput", "audioProfile", ["profile": "open", "near": false])
        }
    }

    private func sendPosture(_ value: String) {
        guard value != posture else { return }
        posture = value
        PluginHost.emit("remoteinput", "posture", ["epoch": handsetEpoch, "posture": value])
    }

    @objc private func proximityChanged() {
        guard UIDevice.current.isProximityMonitoringEnabled else { return }
        let near = UIDevice.current.proximityState
        PluginHost.emit("remoteinput", "proximity", ["epoch": handsetEpoch, "near": near])
        // Audio routing can roll back independently of the physical sensor.
        guard near != isNear else { return }
        isNear = near
        PluginHost.emit("remoteinput", "audioProfile", ["profile": near ? "earpiece" : "open", "near": near])
        guard bridge == nil, !interrupted else { return }
        guard activeCallUUID == nil ? recording : callAudioActive else { return }
        // Rebuild the tap for the new hardware format. If routing fails, restore
        // the previous working mode instead of leaving the engine stopped.
        let previous = sessionMode == .voiceChat
        releaseEngine()
        do { try updateAudio() } catch {
            releaseEngine()
            isNear = previous
            recoverAudio()
        }
    }

    @objc private func engineChanged(_ note: Notification) {
        guard let changed = note.object as? AVAudioEngine else { return }
        DispatchQueue.main.async { [weak self] in
            guard let self, !self.interrupted, !changed.isRunning else { return }
            if changed === self.engine {
                self.releaseEngine()
            } else if !self.borrowedTap, !self.bridgePaused, self.bridge?.owns(changed) == true {
                self.pauseBridge()
            } else { return }
            self.recoverAudio()
        }
    }

    private func pauseBridge() {
        guard let bridge, !bridgeFinished, !bridgePaused else { return }
        bridge.stop()
        bridgePaused = true
        bridgeAlert?.title = "录音中断，可发送已录部分"
    }

    private func recoverAudio() {
        guard !keyboardCapturing else { return }
        do {
            if let bridge {
                guard bridgePaused, !bridgeFinished, !interrupted else { return }
                if borrowedTap {
                    if activeCallUUID != nil && !callAudioActive { return }
                    try configureCaptureSession(near: proximityWanted && isNear)
                    if activeCallUUID == nil { try AVAudioSession.sharedInstance().setActive(true) }
                    let audio = makeSilentEngine()
                    engine = audio
                    try installTap(audio)
                    try audio.start()
                } else {
                    try bridge.start()
                }
                bridgePaused = false
                bridgeAlert?.title = "录音中 · 最长 60 秒"
                return
            }
            try updateAudio()
        } catch {
            bridge?.stop()
            releaseEngine()
            emitMic(reason: "interrupted")
            PluginHost.emit("remoteinput", "powerError")
        }
    }

    private func configureCaptureSession(near: Bool) throws {
        let session = AVAudioSession.sharedInstance()
        let desiredMode: AVAudioSession.Mode = near ? .voiceChat : .default
        let options: AVAudioSession.CategoryOptions = near
            ? [.allowBluetoothHFP, .allowBluetoothA2DP]
            : [.defaultToSpeaker, .allowBluetoothHFP, .allowBluetoothA2DP, .mixWithOthers]
        try session.setCategory(.playAndRecord, mode: desiredMode, options: options)
        try? session.setAllowHapticsAndSystemSoundsDuringRecording(true)
        sessionCategory = .playAndRecord
        sessionMode = desiredMode
    }

    private func micModeName(_ mode: AVCaptureDevice.MicrophoneMode) -> String {
        switch mode {
        case .voiceIsolation: return "voiceIsolation"
        case .wideSpectrum: return "wideSpectrum"
        default: return "standard"
        }
    }

    private func micModeStatus() -> [String: Any] {
        return [
            "supported": true,
            "preferred": micModeName(AVCaptureDevice.preferredMicrophoneMode),
            "active": micModeName(AVCaptureDevice.activeMicrophoneMode),
            "audioProfile": isNear ? "earpiece" : "open",
        ]
    }

    private func keyboardStatus() -> [String: Any] {
        let list = UserDefaults.standard.stringArray(forKey: "AppleKeyboards") ?? []
        let hostID = Bundle.main.bundleIdentifier ?? "com.ybbapp.mypeless.remote"
        let keyboardID = hostID.hasSuffix(".keyboard") ? hostID : hostID + ".keyboard"
        let enabled = list.contains { $0.contains(keyboardID) }
        return ["enabled": enabled, "platform": "ios"]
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
                if let error, self.activeCallUUID == uuid {
                    self.activeCallUUID = nil
                    self.callAudioActive = false
                    self.callKitWanted = false
                    PluginHost.emit("remoteinput", "callError", ["message": error.localizedDescription])
                    self.recoverAudio()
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
                    self.recoverAudio()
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
        recoverAudio()
    }

    func provider(_ provider: CXProvider, perform action: CXStartCallAction) {
        guard activeCallUUID == action.callUUID else { action.fail(); return }
        do {
            // Default to open wide-band capture when held away from ear;
            // switch to near-field .voiceChat automatically when proximity sensor triggers.
            try configureCaptureSession(near: proximityWanted && isNear)
        } catch {
            activeCallUUID = nil
            callAudioActive = false
            action.fail()
            PluginHost.emit("remoteinput", "callError")
            recoverAudio()
            return
        }
        syncProximityMonitoring()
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
        guard activeCallUUID == action.callUUID else { action.fulfill(); return }
        let programmatic = endingProgrammatically
        endingProgrammatically = false
        activeCallUUID = nil
        callAudioActive = false
        releaseEngine()
        syncProximityMonitoring()
        action.fulfill()
        if !programmatic {
            keepAlive = false
            callKitWanted = false
            recording = false
            PluginHost.emit("remoteinput", "callEnded")
        } else {
            recoverAudio()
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
        guard activeCallUUID != nil else { return }
        interrupted = false
        callAudioActive = true
        recoverAudio()
    }

    func provider(_ provider: CXProvider, didDeactivate audioSession: AVAudioSession) {
        // A delayed deactivation may belong to a call already torn down.
        guard activeCallUUID != nil else { recoverAudio(); return }
        callAudioActive = false
        releaseEngine()
        emitMic(reason: "interrupted")
    }

    // MARK: - AVAudioSession Interruption

    @objc private func interruption(_ note: Notification) {
        guard let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
              let kind = AVAudioSession.InterruptionType(rawValue: raw) else { return }
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.interrupted = kind == .began
            self.reportCallReady()
            if self.interrupted {
                self.pauseBridge()
                self.releaseEngine()
                self.emitMic(reason: "interrupted")
            } else {
                self.recoverAudio()
            }
        }
    }

    // MARK: - MyGoPlugin

    private static func normalizeKeyboardHeight(_ raw: Any?) -> String? {
        guard let str = raw as? String else { return nil }
        let normalized = str.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        switch normalized {
        case "compact", "standard", "tall", "extra":
            return normalized
        default:
            return nil
        }
    }

    private func saveIMEConfig(_ config: [String: Any]) throws {
        var prefUpdates = [String: Any]()
        if let preview = config["clipboardPreview"] as? Bool {
            prefUpdates["clipboardPreview"] = preview
        }
        if let height = Self.normalizeKeyboardHeight(config["keyboardHeight"]) {
            prefUpdates["keyboardHeight"] = height
        }
        if !prefUpdates.isEmpty {
            try? saveIMEPrefs(prefUpdates)
        }
        try IMEStore.save((config["ip"] as? String ?? "").isEmpty ? nil : config)
    }

    private func loadIMEConfig() -> [String: Any]? { IMEStore.load() }

    private func saveIMEPrefs(_ prefs: [String: Any]) throws {
        var current = IMEStore.load("prefs") ?? [:]
        for (k, v) in prefs {
            if k == "keyboardHeight" {
                current[k] = Self.normalizeKeyboardHeight(v) ?? "standard"
            } else {
                current[k] = v
            }
        }
        try IMEStore.save(current, account: "prefs")
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let suite = UserDefaults(suiteName: group) {
            if let preview = current["clipboardPreview"] as? Bool {
                suite.set(preview, forKey: "clipboardPreview")
            }
            if let height = Self.normalizeKeyboardHeight(current["keyboardHeight"]) {
                suite.set(height, forKey: "keyboardHeight")
            }
        }
    }

    private func loadIMEPrefs() -> [String: Any] {
        var prefs = IMEStore.load("prefs") ?? [:]
        let suite: UserDefaults? = (Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String)
            .flatMap { UserDefaults(suiteName: $0) }
        if prefs["clipboardPreview"] == nil, let suite,
           suite.object(forKey: "clipboardPreview") != nil {
            prefs["clipboardPreview"] = suite.bool(forKey: "clipboardPreview")
        }
        if prefs["clipboardPreview"] == nil {
            prefs["clipboardPreview"] = false
        }
        if Self.normalizeKeyboardHeight(prefs["keyboardHeight"]) == nil, let suite,
           let fromGroup = Self.normalizeKeyboardHeight(suite.string(forKey: "keyboardHeight")) {
            prefs["keyboardHeight"] = fromGroup
        }
        prefs["keyboardHeight"] = Self.normalizeKeyboardHeight(prefs["keyboardHeight"]) ?? "standard"
        return prefs
    }

    @objc private func checkBridge() {
        guard UIApplication.shared.applicationState == .active, bridge == nil,
              IMEStore.load("request") != nil else { return }
        guard let root = PluginHost.window?.rootViewController, root.viewIfLoaded?.window != nil,
              root.presentedViewController == nil else {
            if let time = IMEStore.load("request")?["time"] as? Double, Date().timeIntervalSince1970 - time < 90 {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { [weak self] in self?.checkBridge() }
            }
            return
        }
        guard let config = loadIMEConfig(), let request = IMEStore.take("request", within: 90),
              let device = request["value"] as? String, device == config["deviceID"] as? String else { return }
        guard let token = request["target"] as? String,
              var selected = (config["hosts"] as? [[String: Any]] ?? [config]).first(where: {
                  $0["computeToken"] as? String == token
              }) else { return }
        selected["deviceID"] = device
        selected["verifyRoute"] = true
        if selected["ips"] == nil, let ip = selected["ip"] as? String { selected["ips"] = [ip] }
        startBridge(root, config: selected, context: request["context"] as? String ?? "")
    }

    // A URL alone cannot authorize recording. If the keyboard could not write
    // a shared request, ask in the foreground and require a preview on return.
    private func confirmDictation(_ retries: Int = 10) {
        guard bridge == nil else { return }
        guard UIApplication.shared.applicationState == .active, let root = PluginHost.window?.rootViewController,
              root.viewIfLoaded?.window != nil, root.presentedViewController == nil else {
            if retries > 0 {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.3) { [weak self] in self?.confirmDictation(retries - 1) }
            }
            return
        }
        guard let config = loadIMEConfig() else { bridgeMessage("请先在设置中选择电脑"); return }
        let prompt = UIAlertController(title: "键盘语音输入", message: "将音频发送到已配对的电脑转写？", preferredStyle: .alert)
        prompt.addAction(UIAlertAction(title: "取消", style: .cancel))
        prompt.addAction(UIAlertAction(title: "开始录音", style: .default) { _ in
            self.startBridge(root, config: config, context: "")
        })
        root.present(prompt, animated: true)
    }

    private func startBridge(_ root: UIViewController, config: [String: Any], context: String) {
        AVAudioSession.sharedInstance().requestRecordPermission { allowed in
            DispatchQueue.main.async {
                let live = self.tapped && self.engine?.isRunning == true
                guard allowed, !self.keyboardCapturing, !self.interrupted, self.bridge == nil, live || self.activeCallUUID == nil,
                      UIApplication.shared.applicationState == .active else {
                    self.bridgeMessage("请允许麦克风访问并关闭通话保活后重试")
                    return
                }
                self.bridgePaused = false
                self.bridgeFinished = false
                self.borrowedTap = live
                if !live { self.releaseEngine() }
                let recorder = IMERecorder()
                self.bridge = recorder
                self.emitMic(reason: "interrupted")
                do { if !live { try recorder.start() } } catch {
                    self.cancelBridge()
                    self.bridgeMessage("无法启动麦克风")
                    return
                }
                let alert = UIAlertController(title: "录音中 · 最长 60 秒", message: nil, preferredStyle: .alert)
                alert.addAction(UIAlertAction(title: "取消", style: .cancel) { _ in self.cancelBridge() })
                alert.addAction(UIAlertAction(title: "停止并发送", style: .default) { _ in
                    guard self.bridge === recorder else { return }
                    let audio = recorder.stop()
                    self.cancelBridge()
                    guard !audio.isEmpty else { self.bridgeMessage("未收到音频，请重试"); return }
                    IMECompute().send(config, audio: audio) { result in
                        guard let result, (try? IMEStore.save(["value": result, "context": context, "time": Date().timeIntervalSince1970], account: "result")) != nil else {
                            self.bridgeMessage("语音处理失败，请检查电脑连接")
                            return
                        }
                        CFNotificationCenterPostNotification(CFNotificationCenterGetDarwinNotifyCenter(), CFNotificationName(IMEStore.resultNotification), nil, nil, true)
                        self.bridgeMessage("请返回原应用，光标未变时将自动插入。")
                    }
                })
                self.bridgeAlert = alert
                root.present(alert, animated: true)
                DispatchQueue.main.asyncAfter(deadline: .now() + 60) { [weak recorder, weak alert] in
                    if let recorder, self.bridge === recorder {
                        self.bridgeFinished = true
                        recorder.stop()
                        alert?.title = "录音已停止"
                    }
                }
            }
        }
    }

    @objc private func cancelBridge() {
        guard let recorder = bridge else { return }
        recorder.stop()
        bridge = nil
        if bridgeAlert?.isBeingDismissed == false { bridgeAlert?.dismiss(animated: false) }
        bridgeAlert = nil
        if !borrowedTap { try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation) }
        borrowedTap = false
        recoverAudio()
    }

    private func bridgeMessage(_ message: String) {
        let alert = UIAlertController(title: "键盘语音输入", message: message, preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "好", style: .default))
        PluginHost.window?.rootViewController?.present(alert, animated: true)
    }

    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        do {
            switch method {
            case "applyIMEPack", "imePackState":
                IMEPackStore.writer.async {
                    do {
                        let store = try IMEPackStore()
                        let state = try store.call(method == "imePackState" ? nil : args)
                        reply(.success(state))
                    } catch MPYError.tooLarge {
                        reply(.failure(PluginFailure("too_large", "共享钥匙串个人词包上限为 48 KiB，已停用个人词库")))
                    } catch MPYError.stale {
                        reply(.failure(PluginFailure("stale")))
                    } catch MPYError.invalid {
                        reply(.failure(PluginFailure("invalid")))
                    } catch {
                        reply(.failure(PluginFailure("unavailable", "个人词库未同步")))
                    }
                }
                return
            case "deviceName": reply(.success(["name": mypelessDeviceName()]))
            case "saveIMEConfig": try saveIMEConfig(args)
            case "loadIMEConfig": return reply(.success(loadIMEConfig()))
            case "saveIMEPrefs": try saveIMEPrefs(args)
            case "loadIMEPrefs": return reply(.success(loadIMEPrefs()))
            case "syncWatchDevices": WatchSync.shared.update(args)
            case "startLANDiscovery": lanBrowser.start()
            case "stopLANDiscovery": lanBrowser.stop()
            case "keyboardStatus": return reply(.success(keyboardStatus()))
            case "openAppSettings":
                DispatchQueue.main.async {
                    if let url = URL(string: UIApplication.openSettingsURLString) {
                        UIApplication.shared.open(url, options: [:], completionHandler: nil)
                    }
                }
            case "micModeStatus": return reply(.success(micModeStatus()))
            case "showMicModes":
                DispatchQueue.main.async { [weak self] in
                    guard let self else { return }
                    if !self.keyboardCapturing && self.activeCallUUID == nil && !self.recording {
                        try? self.configureCaptureSession(near: false)
                        try? AVAudioSession.sharedInstance().setActive(true)
                    }
                    AVCaptureDevice.showSystemUserInterface(.microphoneModes)
                }
                return reply(.success(micModeStatus()))
            case "handset":
                stopHandsetMotion()
                handsetEpoch = args["epoch"] as? Int ?? 0
                practice = args["practice"] as? Bool == true
                syncProximityMonitoring()
            case "handsetHaptic":
                switch args["action"] as? String {
                case "start":
                    UIImpactFeedbackGenerator(style: .light).impactOccurred()
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.07) {
                        UIImpactFeedbackGenerator(style: .medium).impactOccurred()
                    }
                case "stop": UINotificationFeedbackGenerator().notificationOccurred(.success)
                default: UINotificationFeedbackGenerator().notificationOccurred(.warning)
                }
            case "observe": observe()
            case "setSystemBarTheme": break
            case "confirmDictation": confirmDictation()
            case "keepScreenOn": UIApplication.shared.isIdleTimerDisabled = args["enabled"] as? Bool == true
            case "keepAlive":
                keepAlive = args["enabled"] as? Bool == true
                callKitWanted = keepAlive && (args["callKit"] as? Bool == true)
                if let prox = args["proximity"] as? Bool {
                    proximityWanted = prox
                }
                if let host = args["host"] as? String {
                    callHostName = host
                }
                reportCallReady()
                if callKitWanted {
                    startCallKitSession()
                } else {
                    if activeCallUUID != nil {
                        endCallKitSession()
                    }
                    try updateAudio()
                }
                syncProximityMonitoring()
            case "setCallMuted":
                syncCallMuted(args["muted"] as? Bool == true)
            case "start":
                recording = true
                if interrupted { emitMic(reason: "interrupted"); break }
                if bridge != nil { break }
                syncProximityMonitoring()
                if activeCallUUID != nil {
                    if callAudioActive {
                        try startEngineForCallKit()
                    }
                } else {
                    try updateAudio()
                }
                emitMic(reason: "opening")
            case "stop":
                recording = false
                syncProximityMonitoring()
                if bridge != nil && borrowedTap { break }
                if activeCallUUID != nil {
                    removeTap()
                } else {
                    try updateAudio()
                }
                emitMic(reason: "closed")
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
            reply(.failure(PluginFailure(method == "saveIMEConfig" ? "Keychain" : "Microphone")))
        }
    }

    private func observe() {
        checkBridge()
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
        let drop = UIDropInteraction(delegate: self)
        view.addInteraction(drop)
    }

    // MARK: - UIDropInteractionDelegate (iOS screenshot thumbnail, Photos, Files drag-and-drop)

    func dropInteraction(_ interaction: UIDropInteraction, canHandle session: UIDropSession) -> Bool {
        let types = [
            UTType.image.identifier,
            UTType.fileURL.identifier,
            UTType.data.identifier,
            UTType.item.identifier,
        ]
        return session.hasItemsConforming(toTypeIdentifiers: types) || session.canLoadObjects(ofClass: UIImage.self)
    }

    func dropInteraction(_ interaction: UIDropInteraction, sessionDidEnter session: UIDropSession) {
        PluginHost.emit("remoteinput", "dropHover", ["active": true])
    }

    func dropInteraction(_ interaction: UIDropInteraction, sessionDidUpdate session: UIDropSession) -> UIDropProposal {
        return UIDropProposal(operation: .copy)
    }

    func dropInteraction(_ interaction: UIDropInteraction, sessionDidExit session: UIDropSession) {
        PluginHost.emit("remoteinput", "dropHover", ["active": false])
    }

    func dropInteraction(_ interaction: UIDropInteraction, sessionDidEnd session: UIDropSession) {
        PluginHost.emit("remoteinput", "dropHover", ["active": false])
    }

    func dropInteraction(_ interaction: UIDropInteraction, performDrop session: UIDropSession) {
        PluginHost.emit("remoteinput", "dropHover", ["active": false])
        for item in session.items {
            extractDroppedItem(item.itemProvider)
        }
    }

    private func extractDroppedItem(_ provider: NSItemProvider) {
        let preferredTypes: [UTType] = [
            .png, .jpeg, .heic, .gif, .webP, .pdf, .image, .data, .item,
        ]
        if let matched = preferredTypes.first(where: { provider.hasItemConformingToTypeIdentifier($0.identifier) }) {
            let suggested = provider.suggestedName ?? ""
            provider.loadFileRepresentation(forTypeIdentifier: matched.identifier) { [weak self] url, error in
                if let url, error == nil, let self {
                    self.stageAndEmitDroppedURL(url, suggestedName: suggested, fallbackExt: matched.preferredFilenameExtension)
                    return
                }
                if provider.canLoadObject(ofClass: UIImage.self) {
                    self?.loadDroppedUIImage(provider, suggestedName: suggested)
                }
            }
            return
        }
        if provider.canLoadObject(ofClass: UIImage.self) {
            loadDroppedUIImage(provider, suggestedName: provider.suggestedName ?? "")
        }
    }

    private func stageAndEmitDroppedURL(_ sourceURL: URL, suggestedName: String, fallbackExt: String?) {
        let fm = FileManager.default
        let rawBase = sourceURL.lastPathComponent.trimmingCharacters(in: .whitespacesAndNewlines)
        var name = rawBase.isEmpty ? suggestedName.trimmingCharacters(in: .whitespacesAndNewlines) : rawBase
        if name.isEmpty {
            let ext = (fallbackExt?.isEmpty == false) ? ".\(fallbackExt!)" : ".bin"
            name = "drop-\(Int(Date().timeIntervalSince1970))\(ext)"
        } else if (name as NSString).pathExtension.isEmpty, let ext = fallbackExt, !ext.isEmpty {
            name += ".\(ext)"
        }
        let dest = fm.temporaryDirectory.appendingPathComponent("mypeless-drop-\(UUID().uuidString)-\(name)")
        do {
            try fm.copyItem(at: sourceURL, to: dest)
            PluginHost.emit("remoteinput", "droppedFile", ["path": dest.path, "name": name])
        } catch {
            if let data = try? Data(contentsOf: sourceURL) {
                try? data.write(to: dest, options: .atomic)
                PluginHost.emit("remoteinput", "droppedFile", ["path": dest.path, "name": name])
            }
        }
    }

    private func loadDroppedUIImage(_ provider: NSItemProvider, suggestedName: String) {
        provider.loadObject(ofClass: UIImage.self) { object, _ in
            guard let image = object as? UIImage else { return }
            let clean = suggestedName.trimmingCharacters(in: .whitespacesAndNewlines)
            var name: String
            let data: Data?
            if let png = image.pngData() {
                data = png
                name = clean.isEmpty ? "screenshot-\(Int(Date().timeIntervalSince1970)).png" : (clean.hasSuffix(".png") ? clean : "\(clean).png")
            } else if let jpg = image.jpegData(compressionQuality: 0.92) {
                data = jpg
                name = clean.isEmpty ? "screenshot-\(Int(Date().timeIntervalSince1970)).jpg" : (clean.hasSuffix(".jpg") ? clean : "\(clean).jpg")
            } else {
                return
            }
            guard let payload = data else { return }
            let dest = FileManager.default.temporaryDirectory.appendingPathComponent("mypeless-drop-\(UUID().uuidString)-\(name)")
            do {
                try payload.write(to: dest, options: .atomic)
                PluginHost.emit("remoteinput", "droppedFile", ["path": dest.path, "name": name])
            } catch {}
        }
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
        if borrowedTap { pauseBridge() }
        removeTap()
        engine?.stop()
        engine = nil
        sessionCategory = nil
        sessionMode = nil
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
        guard !keyboardCapturing, !interrupted, activeCallUUID != nil else { return }
        let desiredNear = proximityWanted && isNear
        let desiredMode: AVAudioSession.Mode = desiredNear ? .voiceChat : .default
        if sessionCategory != .playAndRecord || sessionMode != desiredMode {
            try configureCaptureSession(near: desiredNear)
        }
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
        emitMic(reason: "opening")
    }

    private func updateAudio() throws {
        guard !keyboardCapturing, bridge == nil else { return }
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
        let desiredMode: AVAudioSession.Mode = (recording && proximityWanted && isNear) ? .voiceChat : .default
        if engine == nil || sessionCategory != desiredCategory || (recording && sessionMode != desiredMode) {
            releaseEngine()
            if recording {
                try configureCaptureSession(near: proximityWanted && isNear)
            } else {
                try session.setCategory(.playback, mode: .default, options: [.mixWithOthers])
                sessionCategory = .playback
                sessionMode = .default
            }
            try session.setActive(true)
            engine = makeSilentEngine()
            sessionCategory = desiredCategory
        }
        guard let audio = engine else { return }
        if !recording { removeTap() }
        if recording && !tapped { try installTap(audio) }
        if !audio.isRunning { try audio.start() }
        emitMic(reason: recording ? "opening" : "closed")
    }

    private func emitMic(reason: String) {
        let ready = recording && bridge == nil && tapped && engine?.isRunning == true && !interrupted
        let next = ready ? "live" : reason
        if reportedReady == ready && reportedReason == next {
            return
        }
        reportedReady = ready
        reportedReason = next
        PluginHost.emit("remoteinput", "micState", ["ready": ready, "reason": next])
    }

    private func installTap(_ audio: AVAudioEngine) throws {
        try IMERecorder.installTap(audio) { [weak self] data in
            guard let self, !self.routeLock.withLock({ self.keyboardCapturing }) else { return }
            if let recorder = self.bridge { recorder.append(data); return }
            PluginHost.emit("remoteinput", "pcm", ["data": data.base64EncodedString()])
        }
        tapped = true
    }
}
