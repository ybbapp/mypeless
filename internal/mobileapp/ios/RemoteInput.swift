import AVFoundation
import CallKit
import UIKit
import UniformTypeIdentifiers

final class RemoteInput: NSObject, MyGoPlugin, CXProviderDelegate, UIDropInteractionDelegate {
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
    private var bridge: IMERecorder?

    override init() {
        super.init()
        NotificationCenter.default.addObserver(self, selector: #selector(checkBridge), name: UIApplication.didBecomeActiveNotification, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(cancelBridge), name: UIApplication.didEnterBackgroundNotification, object: nil)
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

    private func saveIMEConfig(_ config: [String: Any]) throws {
        try IMEStore.save((config["ip"] as? String ?? "").isEmpty ? nil : config)
    }

    private func loadIMEConfig() -> [String: Any]? { IMEStore.load() }

    @objc private func checkBridge() {
        guard UIApplication.shared.applicationState == .active, let root = PluginHost.window?.rootViewController,
              root.presentedViewController == nil, let config = loadIMEConfig(),
              let request = IMEStore.take("request", within: 90), request == config["deviceID"] as? String else { return }
        let prompt = UIAlertController(title: "键盘语音输入", message: "音频将发送到 \(config["hostName"] as? String ?? "Mac") 处理。", preferredStyle: .alert)
        prompt.addAction(UIAlertAction(title: "取消", style: .cancel))
        prompt.addAction(UIAlertAction(title: "开始录音", style: .default) { _ in
            AVAudioSession.sharedInstance().requestRecordPermission { allowed in
                DispatchQueue.main.async {
                    guard allowed, !self.recording, self.activeCallUUID == nil, UIApplication.shared.applicationState == .active else {
                        self.bridgeMessage("请允许麦克风访问并关闭通话保活后重试")
                        return
                    }
                    self.releaseEngine()
                    let recorder = IMERecorder()
                    self.bridge = recorder
                    do { try recorder.start() } catch {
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
                        IMECompute().send(config, audio: audio) { result in
                            guard let result, (try? IMEStore.save(["value": result, "time": Date().timeIntervalSince1970], account: "result")) != nil else {
                                self.bridgeMessage("语音处理失败，请检查 Mac 连接")
                                return
                            }
                            self.bridgeMessage("请返回原应用，在键盘上点「插入录音结果」。")
                        }
                    })
                    root.present(alert, animated: true)
                    DispatchQueue.main.asyncAfter(deadline: .now() + 60) { [weak recorder, weak alert] in
                        if let recorder, self.bridge === recorder { recorder.stop(); alert?.title = "录音已停止" }
                    }
                }
            }
        })
        root.present(prompt, animated: true)
    }

    @objc private func cancelBridge() {
        guard let recorder = bridge else { return }
        recorder.stop()
        bridge = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        try? updateAudio()
    }

    private func bridgeMessage(_ message: String) {
        let alert = UIAlertController(title: "键盘语音输入", message: message, preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "好", style: .default))
        PluginHost.window?.rootViewController?.present(alert, animated: true)
    }

    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        do {
            switch method {
            case "saveIMEConfig": try saveIMEConfig(args)
            case "loadIMEConfig": return reply(.success(loadIMEConfig()))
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
                guard !interrupted, bridge == nil else { throw PluginFailure("Interrupted") }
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
        guard bridge == nil else { return }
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
        try IMERecorder.installTap(audio) { data in
            PluginHost.emit("remoteinput", "pcm", ["data": data.base64EncodedString()])
        }
        tapped = true
    }
}
