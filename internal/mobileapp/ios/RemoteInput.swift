import AVFoundation
import VideoToolbox
import CallKit
import CoreMotion
import MediaPlayer
import UIKit
import UIKit.UIGestureRecognizerSubclass
import UniformTypeIdentifiers

private final class ThreeFingerDragGestureRecognizer: UIGestureRecognizer {
    private var trackedTouches = Set<UITouch>()
    private var lastCentroid: CGPoint = .zero
    private var active = false

    var onPreemptTwoFinger: (() -> Void)?
    var onEvent: ((_ phase: String, _ dx: Double, _ dy: Double) -> Void)?

    override init(target: Any?, action: Selector?) {
        super.init(target: target, action: action)
        cancelsTouchesInView = true
        delaysTouchesBegan = false
        delaysTouchesEnded = false
    }

    private func pruneInactiveTouches() {
        trackedTouches = trackedTouches.filter { $0.phase != .ended && $0.phase != .cancelled }
    }

    private func centroid(of touches: Set<UITouch>, in targetView: UIView?) -> CGPoint {
        guard !touches.isEmpty else { return .zero }
        var sumX: CGFloat = 0
        var sumY: CGFloat = 0
        for touch in touches {
            let p = touch.location(in: targetView)
            sumX += p.x
            sumY += p.y
        }
        let count = CGFloat(touches.count)
        return CGPoint(x: sumX / count, y: sumY / count)
    }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesBegan(touches, with: event)
        trackedTouches.formUnion(touches)
        pruneInactiveTouches()
        if !active {
            if trackedTouches.count >= 3 {
                active = true
                lastCentroid = centroid(of: trackedTouches, in: view)
                onPreemptTwoFinger?()
                state = .began
                onEvent?("begin", 0, 0)
            }
        } else {
            lastCentroid = centroid(of: trackedTouches, in: view)
        }
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesMoved(touches, with: event)
        guard active, state == .began || state == .changed else { return }
        pruneInactiveTouches()
        guard trackedTouches.count >= 3 else {
            active = false
            state = .ended
            onEvent?("end", 0, 0)
            return
        }
        let c = centroid(of: trackedTouches, in: view)
        let dx = c.x - lastCentroid.x
        let dy = c.y - lastCentroid.y
        lastCentroid = c
        if hypot(dx, dy) > 80 {
            return
        }
        if dx != 0 || dy != 0 {
            state = .changed
            onEvent?("move", Double(dx), Double(dy))
        }
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesEnded(touches, with: event)
        trackedTouches.subtract(touches)
        pruneInactiveTouches()
        if active {
            if trackedTouches.count < 3 {
                active = false
                state = .ended
                onEvent?("end", 0, 0)
            } else {
                lastCentroid = centroid(of: trackedTouches, in: view)
            }
        } else if trackedTouches.isEmpty {
            if state == .possible {
                state = .failed
            }
        }
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesCancelled(touches, with: event)
        trackedTouches.subtract(touches)
        pruneInactiveTouches()
        if active {
            if trackedTouches.count < 3 {
                active = false
                state = .ended
                onEvent?("end", 0, 0)
            } else {
                lastCentroid = centroid(of: trackedTouches, in: view)
            }
        } else if trackedTouches.isEmpty {
            if state == .possible {
                state = .failed
            }
        }
    }

    override func reset() {
        super.reset()
        if active {
            active = false
            onEvent?("end", 0, 0)
        }
        trackedTouches.removeAll()
        lastCentroid = .zero
    }
}

private final class TwoFingerArbiterGestureRecognizer: UIGestureRecognizer {
    private var trackedTouches = Set<UITouch>()
    private var active = false

    var onEvent: ((_ phase: String, _ cx: Double, _ cy: Double, _ spread: Double) -> Void)?

    override init(target: Any?, action: Selector?) {
        super.init(target: target, action: action)
        cancelsTouchesInView = true
        delaysTouchesBegan = false
        delaysTouchesEnded = false
    }

    private func pruneInactiveTouches() {
        trackedTouches = trackedTouches.filter { $0.phase != .ended && $0.phase != .cancelled }
    }

    private func geometry(of touches: Set<UITouch>, in targetView: UIView?) -> (cx: Double, cy: Double, spread: Double) {
        let pts = touches.map { $0.location(in: targetView) }
        guard pts.count >= 2 else {
            let p = pts.first ?? .zero
            return (Double(p.x), Double(p.y), 0)
        }
        let p0 = pts[0]
        let p1 = pts[1]
        let cx = Double((p0.x + p1.x) * 0.5)
        let cy = Double((p0.y + p1.y) * 0.5)
        let spread = Double(hypot(p1.x - p0.x, p1.y - p0.y))
        return (cx, cy, spread)
    }

    func preemptForThreeFinger() {
        if active {
            active = false
            onEvent?("cancel", 0, 0, 0)
        }
        if state == .began || state == .changed {
            state = .cancelled
        } else if state == .possible {
            state = .failed
        }
    }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesBegan(touches, with: event)
        trackedTouches.formUnion(touches)
        pruneInactiveTouches()
        if trackedTouches.count >= 3 {
            preemptForThreeFinger()
            return
        }
        if !active && trackedTouches.count == 2 {
            // Immediately claim the 2-finger gesture so UIKit cancels raw
            // SurfaceWindow touches and mygo never emits competing PointerZoom.
            active = true
            let g = geometry(of: trackedTouches, in: view)
            state = .began
            onEvent?("begin", g.cx, g.cy, g.spread)
        }
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesMoved(touches, with: event)
        guard active, state == .began || state == .changed else { return }
        pruneInactiveTouches()
        if trackedTouches.count >= 3 {
            preemptForThreeFinger()
            return
        }
        guard trackedTouches.count == 2 else {
            active = false
            state = .ended
            onEvent?("end", 0, 0, 0)
            return
        }
        let g = geometry(of: trackedTouches, in: view)
        state = .changed
        onEvent?("move", g.cx, g.cy, g.spread)
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesEnded(touches, with: event)
        trackedTouches.subtract(touches)
        pruneInactiveTouches()
        if active {
            if trackedTouches.count < 2 {
                active = false
                state = .ended
                onEvent?("end", 0, 0, 0)
            }
        } else if trackedTouches.isEmpty, state == .possible {
            state = .failed
        }
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesCancelled(touches, with: event)
        trackedTouches.subtract(touches)
        pruneInactiveTouches()
        if active {
            if trackedTouches.count < 2 {
                active = false
                state = .cancelled
                onEvent?("cancel", 0, 0, 0)
            }
        } else if trackedTouches.isEmpty, state == .possible {
            state = .failed
        }
    }

    override func reset() {
        super.reset()
        if active {
            active = false
            onEvent?("cancel", 0, 0, 0)
        }
        trackedTouches.removeAll()
    }
}

final class RemoteInput: NSObject, MyGoPlugin, CXProviderDelegate, UIDropInteractionDelegate, UIGestureRecognizerDelegate {
    private var engine: AVAudioEngine?
    private var sessionCategory: AVAudioSession.Category?
    private var sessionMode: AVAudioSession.Mode?
    private var keepAlive = false
    private var micKeepAlive = false
    private var standbyOff = false
    private var callKitWanted = false
    private var proximityWanted = false
    private let motion = CMMotionManager()
    private var handsetEpoch = 0
    private var practice = false
    private var backgrounded = false
    private var posture = ""
    private var lastPitchDeg: Double?
    private var lastFaceDown = false
    private var lastSideways = false
    private var accelGravity = (x: 0.0, y: 0.0, z: 0.0)
    private var accelGravityInit = false
    private var lastCallReady: Bool?
    private var isNear = false
    private var pendingProximityWork: DispatchWorkItem?
    private var bridgeWaitObservers: [NSObjectProtocol] = []
    private var bridgeWaitFallbackWork: DispatchWorkItem?
    private var callHostName = ""
    private var recording = false
    private var tapped = false
    private var interrupted = false
    private weak var observed: UIView?
    private var orientationObserver: NSObjectProtocol?
    private var orientationGenerating = false
    private var lastEmittedPhysicalOrientation = ""
    private var lastEmittedIsTablet: Bool?
    private var pendingPhysicalOrientation = ""
    private var pendingPhysicalOrientationWork: DispatchWorkItem?
    private weak var twoFingerArbiterRecognizer: TwoFingerArbiterGestureRecognizer?
    private weak var threeFingerRecognizer: ThreeFingerDragGestureRecognizer?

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
    private var volumeControlWanted = false
    private var volumeControlActive = false
    private var volumeObservation: NSKeyValueObservation?
    private var hiddenVolumeView: MPVolumeView?
    private var savedSystemVolume: Float = 0.5
    private var volumeBaseline: Float = 0.5
    private var lastObservedVolume: Float = 0.5
    private var volumeTouchedByUser = false
    private var volumeStartupIgnoreUntil: TimeInterval = 0
    private var pendingVolumeResetTarget: Float?
    private var pendingVolumeResetDeadline: TimeInterval = 0
    private var volumeResetGeneration = 0
    private var volumeSessionActivatedByUs = false
    private let lanBrowser = LANBrowser()
    private let lexiconQueue = DispatchQueue(label: "mypeless.remote.lexicon", qos: .utility)
    private var userLexicon: UserLexiconStore?
    private let clipboardQueue = DispatchQueue(label: "mypeless.remote.clipboard", qos: .utility)
    private var syncedClipboard: SyncedClipboardStore?
    private lazy var hostVoiceBridge = HostVoiceBridge(owner: self)
    private lazy var embeddedKeyboard = EmbeddedKeyboardManager()
    private lazy var photoPicker = PhotoPickerManager(onPickerDismissed: { [weak self] in
        self?.recoverAudioAfterPicker()
    })

    private func lexiconStore() -> UserLexiconStore {
        if let existing = userLexicon { return existing }
        let created = UserLexiconStore()
        userLexicon = created
        return created
    }

    private func syncedClipboardStore() -> SyncedClipboardStore {
        if let existing = syncedClipboard { return existing }
        let created = SyncedClipboardStore()
        syncedClipboard = created
        return created
    }

    deinit {
        stopOrientationMonitoring()
        cancelBridgeWindowWait()
        pendingProximityWork?.cancel()
        pendingProximityWork = nil
        volumeObservation?.invalidate()
        volumeObservation = nil
        hostVoiceBridge.shutdown()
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
        ReturnAppSourceCapture.installIfNeeded()
        shareInbox.report = { id, failure in
            PluginHost.emit("remoteinput", "system-share-error", ["batchId": id, "code": failure.rawValue])
        }
        for event in [IMEStore.captureBegin, IMEStore.captureEnd, ShareInbox.notification] {
            CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(),
                Unmanaged.passUnretained(self).toOpaque(), { _, observer, name, _, _ in
                    guard let observer, let name else { return }
                    let remote = Unmanaged<RemoteInput>.fromOpaque(observer).takeUnretainedValue()
                    if name.rawValue == ShareInbox.notification {
                        remote.scanShares()
                        return
                    }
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
        NotificationCenter.default.addObserver(self, selector: #selector(willTerminate),
            name: UIApplication.willTerminateNotification, object: nil)
        LiveActivityManager.shared.cleanupOrphans()
        hostVoiceBridge.startObserving()
        WatchSync.shared.activate()
    }

    @objc private func willTerminate() {
        LiveActivityManager.shared.endImmediately()
    }

    private let shareQueue = DispatchQueue(label: "remoteinput.share")
    private let shareInbox = ShareInbox()

    private func scanShares() {
        shareQueue.async { [shareInbox] in
            guard let snapshot = try? shareInbox.consume(), let root = snapshot["root"] as? String,
                  let batches = snapshot["batches"] as? [Any] else { return }
            for batch in batches {
                PluginHost.emit("remoteinput", "system-share", ["root": root, "batch": batch])
            }
        }
    }

    @objc private func becameActive() {
        scanShares()
        backgrounded = false
        startOrientationMonitoring()
        syncProximityMonitoring()
        if volumeControlWanted && !volumeControlActive {
            startVolumeControl()
        }
        checkBridge()
        hostVoiceBridge.handleDidBecomeActive()
        persistHostProxyState(notify: true)
        embeddedKeyboard.syncBasePacks(hostConfig: nil, allowCloudFallback: true)
    }

    @objc private func enteredBackground() {
        backgrounded = true
        stopOrientationMonitoring()
        embeddedKeyboard.hide()
        stopVolumeControl()
        lanBrowser.stop()
        cancelBridge()
        syncProximityMonitoring()
        hostVoiceBridge.handleDidEnterBackground()
        // Without background audio/CallKit keep-alive iOS suspends the host process promptly,
        // so mark compute proxy unavailable immediately to save the keyboard a 300ms dead wait.
        let keepAliveActive = hasBackgroundKeepAlive || hostVoiceBridge.isArmed
        persistHostProxyState(notify: true, forceCanProxy: keepAliveActive ? nil : false)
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
        lastPitchDeg = nil
        lastFaceDown = false
        lastSideways = false
        accelGravityInit = false
    }

    // CoreMotion gravity points downward toward Earth (in units of g):
    //   pitchDeg   : top-edge elevation angle above horizon (-90..+90)
    //                0° = flat on desk, +90° = vertical portrait, -90° = upside down
    //   faceDown   : screen faces ground / desk        -> g.z >  0.80
    //   upsideDown : top edge faces ground / pocket    -> g.y >  0.68
    //   flat       : desk or low resting hold (<= 38°) -> pitchDeg <= 38 && g.z < -0.65
    //   raised     : held up to mouth/chin (>= 48°)    -> pitchDeg >= 48, g.z <= 0.50, |g.x| <= 0.65
    //                with tight hysteresis (>= 42°) so natural lowering exits raised promptly
    //   upright    : intermediate viewing/oblique angles or sideways landscape
    private func classifyGravity(x: Double, y: Double, z: Double) -> (posture: String, pitchDeg: Double, faceDown: Bool, sideways: Bool) {
        let pitchDeg = atan2(-y, hypot(x, z)) * 180.0 / .pi
        let faceDown = z > 0.80
        let sideways = abs(x) > (posture == "raised" ? 0.68 : 0.65)
        let nextPosture: String
        if faceDown {
            nextPosture = "faceDown"
        } else if y > 0.68 {
            nextPosture = "upsideDown"
        } else if posture == "raised" {
            if pitchDeg >= 42.0 && z <= 0.56 && !sideways {
                nextPosture = "raised"
            } else if pitchDeg <= 38.0 && z < -0.65 {
                nextPosture = "flat"
            } else {
                nextPosture = "upright"
            }
        } else if pitchDeg <= 38.0 && z < -0.65 {
            nextPosture = "flat"
        } else if pitchDeg >= 48.0 && z <= 0.50 && !sideways {
            nextPosture = "raised"
        } else {
            nextPosture = "upright"
        }
        return (nextPosture, pitchDeg, faceDown, sideways)
    }

    private func syncProximityMonitoring() {
        let device = UIDevice.current
        // Only enable iOS proximity screen-off when the user allows proximity audio;
        // Raise-to-Speak works independently via CoreMotion without blacking out the screen near chin/mouth.
        let wanted = proximityWanted && (monitoringHandset || recording || activeCallUUID != nil)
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
                        let classified = self.classifyGravity(x: g.x, y: g.y, z: g.z)
                        self.sendPosture(classified.posture, pitchDeg: classified.pitchDeg, faceDown: classified.faceDown, sideways: classified.sideways)
                    }
                }
            } else if !motion.isAccelerometerActive {
                motion.accelerometerUpdateInterval = 0.05
                let epoch = handsetEpoch
                motion.startAccelerometerUpdates(to: .main) { [weak self] sample, _ in
                    guard let self, self.monitoringHandset, self.handsetEpoch == epoch,
                          let a = sample?.acceleration else { return }
                    if !self.accelGravityInit {
                        self.accelGravity = (a.x, a.y, a.z)
                        self.accelGravityInit = true
                    } else {
                        let alpha = 0.65
                        self.accelGravity = (
                            alpha * self.accelGravity.x + (1 - alpha) * a.x,
                            alpha * self.accelGravity.y + (1 - alpha) * a.y,
                            alpha * self.accelGravity.z + (1 - alpha) * a.z
                        )
                    }
                    let gx = self.accelGravity.x
                    let gy = self.accelGravity.y
                    let gz = self.accelGravity.z
                    let norm = (gx * gx + gy * gy + gz * gz).squareRoot()
                    guard norm > 0.2 else { return }
                    let classified = self.classifyGravity(x: gx / norm, y: gy / norm, z: gz / norm)
                    self.sendPosture(classified.posture, pitchDeg: classified.pitchDeg, faceDown: classified.faceDown, sideways: classified.sideways)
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

    private func sendPosture(_ value: String, pitchDeg: Double? = nil, faceDown: Bool = false, sideways: Bool = false) {
        let roundedPitch = pitchDeg.map { ($0 * 10.0).rounded() / 10.0 }
        let postureChanged = value != posture || faceDown != lastFaceDown || sideways != lastSideways
        let pitchChanged: Bool
        if let roundedPitch {
            if let lastPitchDeg {
                pitchChanged = abs(roundedPitch - lastPitchDeg) >= 2.0
            } else {
                pitchChanged = true
            }
        } else {
            pitchChanged = lastPitchDeg != nil
        }
        guard postureChanged || pitchChanged else { return }
        posture = value
        lastFaceDown = faceDown
        lastSideways = sideways
        lastPitchDeg = roundedPitch
        var payload: [String: Any] = [
            "epoch": handsetEpoch,
            "posture": value,
            "faceDown": faceDown,
            "sideways": sideways,
        ]
        if let roundedPitch {
            payload["pitchDeg"] = roundedPitch
        }
        PluginHost.emit("remoteinput", "posture", payload)
    }

    @objc private func proximityChanged() {
        guard UIDevice.current.isProximityMonitoringEnabled, proximityWanted else { return }
        let near = UIDevice.current.proximityState
        PluginHost.emit("remoteinput", "proximity", ["epoch": handsetEpoch, "near": near])
        // Audio routing can roll back independently of the physical sensor.
        guard near != isNear else {
            pendingProximityWork?.cancel()
            pendingProximityWork = nil
            return
        }
        // Debounce proximity sensor flips to avoid spurious engine teardown and 300-1500ms BT/HFP renegotiation.
        pendingProximityWork?.cancel()
        let work = DispatchWorkItem { [weak self] in
            guard let self else { return }
            self.pendingProximityWork = nil
            guard UIDevice.current.isProximityMonitoringEnabled, self.proximityWanted else { return }
            let confirmedNear = UIDevice.current.proximityState
            guard confirmedNear != self.isNear else { return }
            self.isNear = confirmedNear
            PluginHost.emit("remoteinput", "audioProfile", ["profile": confirmedNear ? "earpiece" : "open", "near": confirmedNear])
            guard self.bridge == nil, !self.interrupted else { return }
            guard self.activeCallUUID == nil ? self.recording : self.callAudioActive else { return }
            // Rebuild the tap for the new hardware format. If routing fails, restore
            // the previous working mode instead of leaving the engine stopped.
            let previous = self.sessionMode == .voiceChat
            self.releaseEngine()
            do { try self.updateAudio() } catch {
                self.releaseEngine()
                self.isNear = previous
                self.recoverAudio()
            }
        }
        pendingProximityWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.25, execute: work)
    }

    @objc private func engineChanged(_ note: Notification) {
        guard let changed = note.object as? AVAudioEngine else { return }
        DispatchQueue.main.async { [weak self] in
            guard let self, !self.interrupted, !changed.isRunning else { return }
            if self.hostVoiceBridge.owns(changed) {
                self.hostVoiceBridge.handleConfigurationChange()
                return
            }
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

    private func recoverAudioAfterPicker() {
        DispatchQueue.main.async { [weak self] in
            guard let self, !self.keyboardCapturing else { return }
            let shouldBeLive = self.recording || self.bridge != nil || self.keepAlive ||
                self.hostVoiceBridge.isArmed || (self.activeCallUUID != nil && self.callAudioActive)
            guard shouldBeLive else { return }
            let sessionInterrupted = self.interrupted
            let bridgeNeedsResume = self.bridge != nil && self.bridgePaused && !self.bridgeFinished
            let engineNeedsResume = self.bridge == nil &&
                (self.recording || self.keepAlive || (self.activeCallUUID != nil && self.callAudioActive)) &&
                (self.engine?.isRunning != true || (self.recording && !self.tapped))
            if sessionInterrupted {
                self.interrupted = false
                self.reportCallReady()
                self.hostVoiceBridge.handleInterruption(began: false)
            }
            if sessionInterrupted || engineNeedsResume || bridgeNeedsResume {
                self.recoverAudio()
            }
        }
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
        let keyboardID = MypelessBundleIdentity.keyboardBundleID()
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
            micKeepAlive = false
            callKitWanted = false
            recording = false
            PluginHost.emit("remoteinput", "callEnded")
        } else {
            recoverAudio()
            if standbyOff && !recording && !hostVoiceBridge.isArmed && !volumeControlActive {
                try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            }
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
        hostVoiceBridge.armSilentlyIfBackgroundReady()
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
            self.hostVoiceBridge.handleInterruption(began: self.interrupted)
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

    private let hostStateLock = NSLock()
    private var liveHostConnected = false
    private var liveHostCanProxy = false
    private var liveActiveHostID = ""
    private var liveHostName = ""
    private var liveConnectedIP = ""
    private var liveHostAIConfigured: Bool?
    private var liveHostSTTLabel = ""

    fileprivate var canProxyCompute: Bool {
        hostStateLock.withLock { liveHostConnected && liveHostCanProxy }
    }

    fileprivate var activeHostIDSnapshot: String {
        hostStateLock.withLock { liveActiveHostID }
    }

    fileprivate func hostProxyMetadataPayload(forceCanProxy: Bool? = nil) -> [String: Any] {
        let snap = hostStateLock.withLock {
            (
                connected: liveHostConnected,
                canProxy: liveHostCanProxy,
                activeHostID: liveActiveHostID,
                hostName: liveHostName,
                aiConfigured: liveHostAIConfigured,
                sttLabel: liveHostSTTLabel
            )
        }
        var aiConfigured = snap.aiConfigured
        var sttLabel = snap.sttLabel
        var hostName = snap.hostName
        if aiConfigured == nil || sttLabel.isEmpty || hostName.isEmpty {
            if let config = IMEStore.load() {
                let candidates = (config["hosts"] as? [[String: Any]]) ?? [config]
                let matched = candidates.first { item in
                    guard !snap.activeHostID.isEmpty, let token = item["computeToken"] as? String else { return false }
                    return IMEStore.matchesHostID(token, id: snap.activeHostID)
                } ?? (snap.activeHostID.isEmpty ? candidates.first : nil)
                if let matched {
                    if aiConfigured == nil {
                        aiConfigured = (matched["aiConfigured"] as? Bool) ?? (matched["ai"] as? Bool)
                    }
                    if sttLabel.isEmpty {
                        sttLabel = ((matched["sttLabel"] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                    }
                    if hostName.isEmpty {
                        hostName = ((matched["hostName"] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                    }
                }
            }
        }
        let effectiveCanProxy = forceCanProxy ?? (snap.connected && snap.canProxy)
        var payload: [String: Any] = [
            "canProxy": effectiveCanProxy,
            "activeHostID": snap.activeHostID,
            "hostName": hostName,
            "sttLabel": sttLabel,
            "heartbeatTs": effectiveCanProxy ? Date().timeIntervalSince1970 : 0
        ]
        if let aiConfigured {
            payload["aiConfigured"] = aiConfigured
        }
        return payload
    }

    fileprivate func persistHostProxyState(notify: Bool, forceCanProxy: Bool? = nil) {
        hostVoiceBridge.persistHostProxyState(notify: notify, forceCanProxy: forceCanProxy)
    }

    private func updateLiveHostState(_ args: [String: Any]) {
        let aiExplicit = (args["aiConfigured"] as? Bool) ?? (args["ai"] as? Bool)
        let sttExplicit = ((args["sttLabel"] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        var becameConnected = false
        hostStateLock.withLock {
            let nowConnected = args["connected"] as? Bool == true
            becameConnected = nowConnected && !liveHostConnected
            liveHostConnected = nowConnected
            liveHostCanProxy = args["canProxy"] as? Bool == true
            liveActiveHostID = (args["activeHostID"] as? String ?? "").lowercased()
            liveHostName = args["hostName"] as? String ?? ""
            liveConnectedIP = args["connectedIP"] as? String ?? ""
            liveHostAIConfigured = aiExplicit
            liveHostSTTLabel = sttExplicit
        }
        persistHostProxyState(notify: true)
        if becameConnected {
            embeddedKeyboard.syncBasePacks(hostConfig: nil, allowCloudFallback: true)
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
        IMEStore.notifyConfigUpdated()
        if canProxyCompute {
            persistHostProxyState(notify: true)
        }
        if !(config["ip"] as? String ?? "").isEmpty || !(config["hosts"] as? [[String: Any]] ?? []).isEmpty {
            embeddedKeyboard.syncBasePacks(hostConfig: config, allowCloudFallback: true)
        }
    }

    private func loadIMEConfig() -> [String: Any]? { IMEStore.load() }

    private func saveIMEPrefs(_ prefs: [String: Any]) throws {
        var current = IMEStore.load("prefs") ?? [:]
        for (k, v) in prefs {
            if k == "keyboardHeight" {
                current[k] = Self.normalizeKeyboardHeight(v) ?? "standard"
            } else if k == "aiCandidateEnabled", let enabled = v as? Bool {
                current[k] = enabled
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
            if let aiEnabled = current["aiCandidateEnabled"] as? Bool {
                suite.set(aiEnabled, forKey: "aiCandidateEnabled")
            }
        }
        if prefs["aiCandidateEnabled"] != nil {
            IMEStore.notifyConfigUpdated()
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
        if prefs["aiCandidateEnabled"] == nil, let suite,
           suite.object(forKey: "aiCandidateEnabled") != nil {
            prefs["aiCandidateEnabled"] = suite.bool(forKey: "aiCandidateEnabled")
        }
        if prefs["aiCandidateEnabled"] == nil {
            prefs["aiCandidateEnabled"] = true
        }
        return prefs
    }

    private func buildIMEDictStatus(syncingOverride: Bool? = nil) async -> [String: Any] {
        let syncing: Bool
        if let syncingOverride {
            syncing = syncingOverride
        } else {
            syncing = await MainActor.run { self.embeddedKeyboard }.isDictSyncing()
        }
        let bundledBaseURL = PinyinWorker.resolveAppexBundle().url(forResource: "base-zh", withExtension: "pack")
        let unsyncedLocal: Int = await withCheckedContinuation { cont in
            lexiconQueue.async { [weak self] in
                cont.resume(returning: self?.lexiconStore().unsyncedWordCount() ?? 0)
            }
        }
        return await withCheckedContinuation { cont in
            IMEPackStore.writer.async {
                if let store = try? IMEPackStore() {
                    cont.resume(returning: store.dictStatusSnapshot(
                        bundledBaseZhURL: bundledBaseURL,
                        unsyncedLocalCount: unsyncedLocal,
                        syncing: syncing
                    ))
                } else {
                    cont.resume(returning: [
                        "tier": "seed",
                        "version": "seed",
                        "wordCountEstimate": 20_000,
                        "lmInstalled": false,
                        "lmVersion": "",
                        "personalCount": unsyncedLocal,
                        "domainCount": 0,
                        "domainNames": [String](),
                        "syncing": syncing,
                        "lastSyncAt": Int64(0),
                        "lastSyncSource": "seed",
                        "lastError": ""
                    ])
                }
            }
        }
    }

    private func cancelBridgeWindowWait() {
        bridgeWaitFallbackWork?.cancel()
        bridgeWaitFallbackWork = nil
        if !bridgeWaitObservers.isEmpty {
            let center = NotificationCenter.default
            for obs in bridgeWaitObservers {
                center.removeObserver(obs)
            }
            bridgeWaitObservers.removeAll()
        }
    }

    private func scheduleBridgeCheckWhenWindowReady(requestTime: Double?) {
        guard let time = requestTime, Date().timeIntervalSince1970 - time < 90 else {
            cancelBridgeWindowWait()
            return
        }
        guard bridgeWaitObservers.isEmpty else { return }
        let center = NotificationCenter.default
        let wake: (Notification) -> Void = { [weak self] _ in
            DispatchQueue.main.async { [weak self] in
                self?.checkBridge()
            }
        }
        bridgeWaitObservers = [
            center.addObserver(forName: UIWindow.didBecomeVisibleNotification, object: nil, queue: .main, using: wake),
            center.addObserver(forName: UIWindow.didBecomeKeyNotification, object: nil, queue: .main, using: wake),
            center.addObserver(forName: UIScene.didActivateNotification, object: nil, queue: .main, using: wake),
        ]
        // Short deadlock-guard fallback in case window attached before observer registration.
        let fallback = DispatchWorkItem { [weak self] in
            self?.cancelBridgeWindowWait()
            self?.checkBridge()
        }
        bridgeWaitFallbackWork = fallback
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.25, execute: fallback)
    }

    @objc private func checkBridge() {
        guard UIApplication.shared.applicationState == .active, bridge == nil,
              let pending = IMEStore.load("request") else {
            cancelBridgeWindowWait()
            return
        }
        let mode = pending["mode"] as? String
        if mode == "voice-arm" {
            guard let root = PluginHost.window?.rootViewController, root.viewIfLoaded?.window != nil else {
                scheduleBridgeCheckWhenWindowReady(requestTime: pending["time"] as? Double)
                return
            }
            cancelBridgeWindowWait()
            guard let request = IMEStore.take("request", within: 90) else { return }
            clearKeyboardCaptureForVoiceArm()
            let selected = resolveHostConfig(preferredToken: request["target"] as? String,
                                             expectedDeviceID: request["value"] as? String)
            let autoStart = request["autoStart"] as? Bool == true
            let context = request["context"] as? String ?? ""
            hostVoiceBridge.arm(config: selected, autoStart: autoStart, context: context)
            return
        }
        guard let root = PluginHost.window?.rootViewController, root.viewIfLoaded?.window != nil,
              root.presentedViewController == nil else {
            scheduleBridgeCheckWhenWindowReady(requestTime: pending["time"] as? Double)
            return
        }
        cancelBridgeWindowWait()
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

    fileprivate func resolveHostConfig(preferredToken: String?, expectedDeviceID: String? = nil) -> [String: Any]? {
        guard let config = loadIMEConfig() else { return nil }
        let device = config["deviceID"] as? String
        if let expectedDeviceID, !expectedDeviceID.isEmpty, let device, expectedDeviceID != device {
            return nil
        }
        let hostList = config["hosts"] as? [[String: Any]] ?? [config]
        var selected: [String: Any]?
        if let preferredToken, !preferredToken.isEmpty {
            selected = hostList.first(where: { $0["computeToken"] as? String == preferredToken })
        }
        if selected == nil {
            let liveID = activeHostIDSnapshot
            if !liveID.isEmpty {
                selected = hostList.first(where: {
                    guard let token = $0["computeToken"] as? String else { return false }
                    return IMEStore.matchesHostID(token, id: liveID)
                })
            }
        }
        if selected == nil, let cfgActive = config["activeHostID"] as? String, !cfgActive.isEmpty {
            selected = hostList.first(where: {
                guard let token = $0["computeToken"] as? String else { return false }
                return IMEStore.matchesHostID(token, id: cfgActive)
            })
        }
        if selected == nil {
            selected = hostList.first
        }
        guard var target = selected else { return nil }
        if let device { target["deviceID"] = device }
        target["verifyRoute"] = true
        if target["ips"] == nil, let ip = target["ip"] as? String { target["ips"] = [ip] }
        return target
    }

    fileprivate var isStandbyOff: Bool {
        standbyOff
    }

    fileprivate var canHostBridgeDeactivateAudioSession: Bool {
        if standbyOff && !recording && bridge == nil && !keyboardCapturing && !volumeControlActive {
            return true
        }
        return !recording && !keepAlive && activeCallUUID == nil && bridge == nil && !keyboardCapturing && !volumeControlActive
    }

    fileprivate var hasLiveRemoteInputTap: Bool {
        tapped && engine?.isRunning == true && !interrupted
    }

    fileprivate var hasActiveCallKitAudio: Bool {
        activeCallUUID != nil && callAudioActive && !interrupted
    }

    fileprivate var hasBackgroundKeepAlive: Bool {
        keepAlive || activeCallUUID != nil || callAudioActive || hasLiveRemoteInputTap
    }

    fileprivate func clearKeyboardCaptureForVoiceArm() {
        if keyboardCapturing {
            keyboardCapture(false)
        }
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
            case "consumePendingShare", "markShareAttempt", "finishPendingShare":
                shareQueue.async { [shareInbox] in
                    do {
                        if method == "consumePendingShare" {
                            reply(.success(try shareInbox.consume()))
                            return
                        }
                        let id = args["batchId"] as? String ?? ""
                        if method == "markShareAttempt" {
                            try shareInbox.mark(id)
                        } else {
                            try shareInbox.finish(id, outcome: args["outcome"] as? String ?? "")
                        }
                        reply(.success(["ok": true]))
                    } catch {
                        reply(.failure(PluginFailure((error as? ShareInbox.Failure)?.rawValue ?? "unreadable")))
                    }
                }
            case "screenVideoCapabilities":
                // Conservative: VTIsHardwareDecodeSupported(kCMVideoCodecType_HEVC) alone does not verify
                // 10-bit IOSurface zero-copy compatibility; keep Main10 off to avoid Mac encoder rebuild & NV12 fallback.
                let pixelLongEdge = Int(max(UIScreen.main.nativeBounds.width, UIScreen.main.nativeBounds.height))
                reply(.success(["zeroCopy": true, "maxRefreshHz": UIScreen.main.maximumFramesPerSecond, "hevcMain10": false, "hevcMain444": false, "pixelLongEdge": pixelLongEdge]))
            case "applyIMEPack", "imePackState":
                IMEPackStore.writer.async { [weak self] in
                    do {
                        let store = try IMEPackStore()
                        let state = try store.call(method == "imePackState" ? nil : args)
                        if method == "applyIMEPack" {
                            IMEPackStore.postBasePacksUpdatedNotification()
                            self?.embeddedKeyboard.refreshExternalPacks()
                        }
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
            case "imeDictStatus":
                Task.detached(priority: .userInitiated) { [weak self] in
                    guard let self else {
                        reply(.failure(PluginFailure("unavailable")))
                        return
                    }
                    let snapshot = await self.buildIMEDictStatus()
                    reply(.success(snapshot))
                }
                return
            case "imeDictSyncNow":
                let allowCloudFallback = (args["allowCloudFallback"] as? Bool) ?? true
                let force = (args["force"] as? Bool) ?? true
                let hostCfg = resolveHostConfig(preferredToken: nil)
                Task.detached(priority: .userInitiated) { [weak self] in
                    guard let self else {
                        reply(.failure(PluginFailure("unavailable")))
                        return
                    }
                    let initialSnapshot = await self.buildIMEDictStatus(syncingOverride: true)
                    PluginHost.emit("remoteinput", "imeDictStatus", initialSnapshot)
                    reply(.success(initialSnapshot))
                    await MainActor.run {
                        self.embeddedKeyboard.syncBasePacks(
                            hostConfig: hostCfg,
                            allowCloudFallback: allowCloudFallback,
                            force: force
                        ) { [weak self] in
                            guard let self else { return }
                            Task.detached(priority: .utility) {
                                let finalSnapshot = await self.buildIMEDictStatus(syncingOverride: false)
                                PluginHost.emit("remoteinput", "imeDictStatus", finalSnapshot)
                            }
                        }
                    }
                }
                return
            case "imeSyncUserDomains":
                let hostCfg = resolveHostConfig(preferredToken: nil)
                embeddedKeyboard.syncUserDomains(hostConfig: hostCfg) { [weak self] in
                    guard let self else {
                        reply(.success(nil))
                        return
                    }
                    Task.detached(priority: .utility) {
                        let finalSnapshot = await self.buildIMEDictStatus()
                        PluginHost.emit("remoteinput", "imeDictStatus", finalSnapshot)
                        reply(.success(finalSnapshot))
                    }
                }
                return
            case "imeLearnPending":
                let rawLimit = (args["limit"] as? Int) ?? (args["limit"] as? NSNumber)?.intValue ?? 16
                let limit = min(max(rawLimit, 0), 16)
                lexiconQueue.async { [weak self] in
                    guard let self else {
                        reply(.success(["entries": [[String: Any]]()]))
                        return
                    }
                    let entries = self.lexiconStore().pendingSyncEntries(limit: limit)
                    let payload: [[String: Any]] = entries.map { entry in
                        var item: [String: Any] = [
                            "text": entry.text,
                            "count": entry.count,
                            "lastUsedAt": entry.lastUsedAt
                        ]
                        if let pinyin = entry.pinyin, !pinyin.isEmpty {
                            item["pinyin"] = pinyin
                        }
                        return item
                    }
                    reply(.success(["entries": payload]))
                }
                return
            case "imeLearnMark":
                guard let rawEntries = args["entries"] as? [[String: Any]] else {
                    reply(.failure(PluginFailure("invalid")))
                    return
                }
                var entries = [UserLexiconStore.SyncEntry]()
                entries.reserveCapacity(rawEntries.count)
                for item in rawEntries {
                    guard let text = item["text"] as? String,
                          let count = (item["count"] as? Int) ?? (item["count"] as? NSNumber)?.intValue,
                          let lastUsedAt = (item["lastUsedAt"] as? Int64) ?? (item["lastUsedAt"] as? NSNumber)?.int64Value else {
                        continue
                    }
                    let pinyin = (item["pinyin"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                    entries.append(UserLexiconStore.SyncEntry(
                        text: text,
                        pinyin: pinyin,
                        count: count,
                        lastUsedAt: lastUsedAt
                    ))
                }
                lexiconQueue.async { [weak self] in
                    self?.lexiconStore().markSynced(entries)
                    reply(.success(nil))
                }
                return
            case "deviceName": reply(.success(["name": mypelessDeviceName()]))
            case "setSyncedClipboard":
                let text = args["text"] as? String ?? ""
                if !text.isEmpty && text.utf8.count > SyncedClipboardStore.maxTextBytes {
                    reply(.failure(PluginFailure("too_large")))
                    return
                }
                guard SyncedClipboardStore.isValidText(text) else {
                    reply(.failure(PluginFailure("invalid")))
                    return
                }
                let id = args["id"] as? String ?? ""
                let sha256 = args["sha256"] as? String ?? ""
                let preview = args["preview"] as? String ?? ""
                let originName = args["originName"] as? String ?? ""
                let rawCreated: Int64
                if let v = args["createdAtMs"] as? Int64 {
                    rawCreated = v
                } else if let v = args["createdAtMs"] as? Int {
                    rawCreated = Int64(v)
                } else if let n = args["createdAtMs"] as? NSNumber, !(args["createdAtMs"] is Bool) {
                    rawCreated = n.int64Value
                } else {
                    rawCreated = SyncedClipboardStore.currentTimeMs()
                }
                let createdAtMs = rawCreated > 0 ? rawCreated : SyncedClipboardStore.currentTimeMs()
                let autoWrite = (args["autoWrite"] as? Bool) == true
                let item = SyncedClipboardStore.Item(
                    id: id,
                    sha256: sha256,
                    text: text,
                    preview: preview,
                    originName: originName,
                    createdAtMs: createdAtMs
                )
                clipboardQueue.async { [weak self] in
                    guard let self else {
                        reply(.failure(PluginFailure("unavailable")))
                        return
                    }
                    guard self.syncedClipboardStore().save(item, notify: true) else {
                        reply(.failure(PluginFailure("unavailable")))
                        return
                    }
                    if autoWrite {
                        DispatchQueue.main.async {
                            UIPasteboard.general.string = text
                            reply(.success(nil))
                        }
                    } else {
                        reply(.success(nil))
                    }
                }
                return
            case "readClipboard":
                // Invoked strictly on explicit user tap ("发送手机剪贴板到电脑"), never polled silently.
                DispatchQueue.main.async {
                    let raw = UIPasteboard.general.string ?? ""
                    let text = SyncedClipboardStore.capUTF8(raw, maxBytes: SyncedClipboardStore.maxTextBytes)
                    reply(.success(["text": text]))
                }
                return
            case "writeClipboard":
                let text = args["text"] as? String ?? ""
                if !text.isEmpty && text.utf8.count > SyncedClipboardStore.maxTextBytes {
                    reply(.failure(PluginFailure("too_large")))
                    return
                }
                guard SyncedClipboardStore.isValidText(text) else {
                    reply(.failure(PluginFailure("invalid")))
                    return
                }
                DispatchQueue.main.async {
                    UIPasteboard.general.string = text
                    reply(.success(nil))
                }
                return
            case "saveIMEConfig": try saveIMEConfig(args)
            case "loadIMEConfig": return reply(.success(loadIMEConfig()))
            case "syncHostState": updateLiveHostState(args)
            case "computeProxyResponse": hostVoiceBridge.handleComputeProxyResponse(args)
            case "saveIMEPrefs": try saveIMEPrefs(args)
            case "loadIMEPrefs": return reply(.success(loadIMEPrefs()))
            case "showBuiltinKeyboard": embeddedKeyboard.show(args: args)
            case "updateBuiltinKeyboard": embeddedKeyboard.update(args: args)
            case "hideBuiltinKeyboard": embeddedKeyboard.hide()
            case "pickPhotos":
                photoPicker.pick(args: args, reply: reply)
                return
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
                if let prox = args["proximity"] as? Bool {
                    proximityWanted = prox
                }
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
            case "setVolumeControl":
                let enabled = args["enabled"] as? Bool == true
                DispatchQueue.main.async { [weak self] in
                    self?.setVolumeControl(enabled)
                }
            case "setSystemBarTheme":
                let dark = args["dark"] as? Bool == true
                let immersive = args["immersive"] as? Bool == true
                DispatchQueue.main.async {
                    guard let win = PluginHost.window else { return }
                    if immersive {
                        win.overrideUserInterfaceStyle = .dark
                        win.backgroundColor = UIColor(red: 5.0 / 255.0, green: 8.0 / 255.0, blue: 16.0 / 255.0, alpha: 1)
                    } else {
                        win.overrideUserInterfaceStyle = dark ? .dark : .unspecified
                        win.backgroundColor = dark
                            ? UIColor(red: 9.0 / 255.0, green: 12.0 / 255.0, blue: 17.0 / 255.0, alpha: 1)
                            : UIColor(red: 242.0 / 255.0, green: 245.0 / 255.0, blue: 249.0 / 255.0, alpha: 1)
                    }
                    win.rootViewController?.setNeedsStatusBarAppearanceUpdate()
                }
            case "setOrientation":
                let mode = (args["mode"] as? String ?? "auto").lowercased()
                DispatchQueue.main.async {
                    guard let win = PluginHost.window else { return }
                    if #available(iOS 16.0, *), let scene = win.windowScene {
                        let mask: UIInterfaceOrientationMask
                        switch mode {
                        case "landscape":
                            mask = .landscape
                        case "portrait":
                            mask = .portrait
                        default:
                            mask = .all
                        }
                        win.rootViewController?.setNeedsUpdateOfSupportedInterfaceOrientations()
                        let prefs = UIWindowScene.GeometryPreferences.iOS(interfaceOrientations: mask)
                        scene.requestGeometryUpdate(prefs) { _ in }
                    }
                }
            case "confirmDictation": confirmDictation()
            case "voiceArm":
                clearKeyboardCaptureForVoiceArm()
                let urlArg = args["url"] as? String ?? ""
                let parsed = HostVoiceBridge.parseArmURL(urlArg)
                let autoStart = (args["start"] as? Bool == true) || parsed.autoStart
                let preferredToken = args["target"] as? String
                let context = args["context"] as? String ?? ""
                let config = resolveHostConfig(preferredToken: preferredToken)
                hostVoiceBridge.arm(config: config, autoStart: autoStart, context: context)
            case "voiceDisarm":
                hostVoiceBridge.disarm(reason: "user")
            case "voiceBridgeStatus":
                return reply(.success(hostVoiceBridge.statusPayload()))
            case "syncLiveActivity":
                let connected = args["connected"] as? Bool == true
                let desktopActive = args["desktopActive"] as? Bool == true
                let hostName = args["hostName"] as? String ?? ""
                let voicePhase = args["voicePhase"] as? String ?? ""
                LiveActivityManager.shared.updateHost(
                    connected: connected,
                    desktopActive: desktopActive,
                    hostName: hostName,
                    voicePhaseRaw: voicePhase
                )
            case "keepScreenOn": UIApplication.shared.isIdleTimerDisabled = args["enabled"] as? Bool == true
            case "keepAlive":
                let enabled = args["enabled"] as? Bool == true
                let nextStandbyOff = args["standbyOff"] as? Bool == true
                let nextMicKeepAlive = (args["micKeepAlive"] as? Bool) ?? (enabled && !nextStandbyOff)
                let wasStandbyOff = standbyOff
                let hadEngine = engine != nil
                standbyOff = nextStandbyOff
                micKeepAlive = nextMicKeepAlive
                keepAlive = enabled && nextMicKeepAlive && !nextStandbyOff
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
                    if standbyOff && !recording && !hostVoiceBridge.isRecording && hostVoiceBridge.isArmed {
                        hostVoiceBridge.disarm(reason: "idle_timeout")
                    }
                    if activeCallUUID != nil {
                        endCallKitSession()
                    } else {
                        try updateAudio()
                        if standbyOff && !wasStandbyOff && !recording && !hostVoiceBridge.isRecording &&
                            !hostVoiceBridge.isArmed && !volumeControlActive && !hadEngine {
                            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
                        }
                    }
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

    private var isPadDevice: Bool {
        UIDevice.current.userInterfaceIdiom == .pad
    }

    private func currentPhysicalOrientationName() -> String {
        switch UIDevice.current.orientation {
        case .portrait:
            return "portrait"
        case .landscapeLeft, .landscapeRight:
            return "landscape"
        default:
            return ""
        }
    }

    private func emitDeviceOrientation(_ orientation: String) {
        let tablet = isPadDevice
        if orientation.isEmpty && lastEmittedIsTablet == tablet { return }
        if !orientation.isEmpty && orientation == lastEmittedPhysicalOrientation && lastEmittedIsTablet == tablet { return }
        if !orientation.isEmpty {
            lastEmittedPhysicalOrientation = orientation
        }
        lastEmittedIsTablet = tablet
        var payload: [String: Any] = ["isTablet": tablet]
        if !orientation.isEmpty {
            payload["orientation"] = orientation
        }
        PluginHost.emit("remoteinput", "deviceOrientation", payload)
    }

    private func startOrientationMonitoring() {
        guard !backgrounded else { return }
        if !orientationGenerating {
            UIDevice.current.beginGeneratingDeviceOrientationNotifications()
            orientationGenerating = true
        }
        if orientationObserver == nil {
            orientationObserver = NotificationCenter.default.addObserver(
                forName: UIDevice.orientationDidChangeNotification,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                self?.handlePhysicalOrientationChange()
            }
        }
        emitDeviceOrientation(currentPhysicalOrientationName())
    }

    private func stopOrientationMonitoring() {
        pendingPhysicalOrientationWork?.cancel()
        pendingPhysicalOrientationWork = nil
        pendingPhysicalOrientation = ""
        if let orientationObserver {
            NotificationCenter.default.removeObserver(orientationObserver)
            self.orientationObserver = nil
        }
        if orientationGenerating {
            UIDevice.current.endGeneratingDeviceOrientationNotifications()
            orientationGenerating = false
        }
    }

    private func handlePhysicalOrientationChange() {
        guard !backgrounded else { return }
        let next = currentPhysicalOrientationName()
        guard !next.isEmpty else { return }
        if next == lastEmittedPhysicalOrientation && lastEmittedIsTablet == isPadDevice {
            pendingPhysicalOrientationWork?.cancel()
            pendingPhysicalOrientationWork = nil
            pendingPhysicalOrientation = ""
            return
        }
        guard next != pendingPhysicalOrientation else { return }
        pendingPhysicalOrientationWork?.cancel()
        pendingPhysicalOrientation = next
        let work = DispatchWorkItem { [weak self] in
            guard let self, !self.backgrounded else { return }
            self.pendingPhysicalOrientationWork = nil
            self.pendingPhysicalOrientation = ""
            self.emitDeviceOrientation(next)
        }
        pendingPhysicalOrientationWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.18, execute: work)
    }

    private func observe() {
        scanShares()
        checkBridge()
        DispatchQueue.main.async { [weak self] in
            self?.startOrientationMonitoring()
        }
        guard let view = PluginHost.window else { return }
        if volumeControlWanted && !volumeControlActive && !backgrounded {
            startVolumeControl()
        }
        guard observed !== view else { return }
        observed = view
        let twoArbiter = TwoFingerArbiterGestureRecognizer(target: nil, action: nil)
        twoArbiter.delegate = self
        twoArbiter.onEvent = { phase, cx, cy, spread in
            if phase == "begin" || phase == "move" {
                PluginHost.emit("remoteinput", "two", ["phase": phase, "cx": cx, "cy": cy, "spread": spread])
            } else {
                PluginHost.emit("remoteinput", "two", ["phase": phase])
            }
        }
        view.addGestureRecognizer(twoArbiter)
        twoFingerArbiterRecognizer = twoArbiter

        let three = ThreeFingerDragGestureRecognizer(target: nil, action: nil)
        three.delegate = self
        three.onPreemptTwoFinger = { [weak self] in
            self?.twoFingerArbiterRecognizer?.preemptForThreeFinger()
        }
        three.onEvent = { phase, dx, dy in
            if phase == "move" {
                PluginHost.emit("remoteinput", "three", ["phase": phase, "dx": dx, "dy": dy])
            } else {
                PluginHost.emit("remoteinput", "three", ["phase": phase])
            }
        }
        view.addGestureRecognizer(three)
        threeFingerRecognizer = three
        let drop = UIDropInteraction(delegate: self)
        view.addInteraction(drop)
    }

    private func setVolumeControl(_ enabled: Bool) {
        volumeControlWanted = enabled
        if enabled && !backgrounded {
            startVolumeControl()
        } else {
            stopVolumeControl()
        }
    }

    private func volumeSlider(in view: UIView?) -> UISlider? {
        guard let view else { return nil }
        for subview in view.subviews {
            if let slider = subview as? UISlider {
                return slider
            }
            if let nested = volumeSlider(in: subview) {
                return nested
            }
        }
        return nil
    }

    @discardableResult
    private func setSystemVolume(_ value: Float, in view: MPVolumeView?) -> Bool {
        guard let slider = volumeSlider(in: view) else { return false }
        let clamped = min(max(value, 0.0), 1.0)
        slider.setValue(clamped, animated: false)
        slider.sendActions(for: .valueChanged)
        slider.sendActions(for: .touchUpInside)
        return true
    }

    private func scheduleVolumeReset(delay: TimeInterval) {
        volumeResetGeneration += 1
        let gen = volumeResetGeneration
        DispatchQueue.main.asyncAfter(deadline: .now() + delay) { [weak self] in
            guard let self, self.volumeControlActive, self.volumeResetGeneration == gen else { return }
            let current = AVAudioSession.sharedInstance().outputVolume
            if abs(current - self.volumeBaseline) <= 0.01 {
                self.lastObservedVolume = current
                return
            }
            self.pendingVolumeResetTarget = self.volumeBaseline
            self.pendingVolumeResetDeadline = ProcessInfo.processInfo.systemUptime + 0.35
            if !self.setSystemVolume(self.volumeBaseline, in: self.hiddenVolumeView) {
                self.pendingVolumeResetTarget = nil
            }
        }
    }

    private func startVolumeControl() {
        guard !volumeControlActive, !backgrounded else { return }
        guard let window = PluginHost.window else { return }
        let session = AVAudioSession.sharedInstance()
        let hasExistingSession = recording || keepAlive || activeCallUUID != nil || bridge != nil || hostVoiceBridge.isArmed
        if !hasExistingSession {
            do {
                try session.setCategory(.ambient, options: [.mixWithOthers])
                try session.setActive(true)
                volumeSessionActivatedByUs = true
            } catch {
                volumeSessionActivatedByUs = false
            }
        } else {
            volumeSessionActivatedByUs = false
        }

        let volumeView = MPVolumeView(frame: CGRect(x: 0, y: 0, width: 1, height: 1))
        volumeView.alpha = 0.01
        volumeView.clipsToBounds = true
        volumeView.isUserInteractionEnabled = false
        volumeView.isAccessibilityElement = false
        volumeView.accessibilityElementsHidden = true
        window.addSubview(volumeView)
        hiddenVolumeView = volumeView

        savedSystemVolume = session.outputVolume
        volumeBaseline = savedSystemVolume
        lastObservedVolume = savedSystemVolume
        volumeTouchedByUser = false
        volumeControlActive = true
        volumeResetGeneration += 1
        pendingVolumeResetTarget = nil
        pendingVolumeResetDeadline = 0
        volumeStartupIgnoreUntil = ProcessInfo.processInfo.systemUptime + 0.15

        volumeObservation = session.observe(\.outputVolume, options: [.old, .new]) { [weak self] _, change in
            guard let newValue = change.newValue else { return }
            let oldValue = change.oldValue
            DispatchQueue.main.async { [weak self] in
                self?.handleOutputVolumeChange(oldValue: oldValue, newValue: newValue)
            }
        }
    }

    private func handleOutputVolumeChange(oldValue: Float?, newValue: Float) {
        guard volumeControlActive else { return }
        let now = ProcessInfo.processInfo.systemUptime
        let previous = oldValue ?? lastObservedVolume
        if now < volumeStartupIgnoreUntil {
            lastObservedVolume = newValue
            return
        }
        if let target = pendingVolumeResetTarget {
            if now < pendingVolumeResetDeadline {
                if abs(newValue - target) <= 0.02 {
                    pendingVolumeResetTarget = nil
                    lastObservedVolume = newValue
                    return
                }
                let movingTowardTarget =
                    (target > previous && newValue > previous && newValue < target) ||
                    (target < previous && newValue < previous && newValue > target)
                if movingTowardTarget {
                    lastObservedVolume = newValue
                    return
                }
            }
            pendingVolumeResetTarget = nil
        }

        let delta = newValue - previous
        lastObservedVolume = newValue
        guard abs(delta) > 0.001 else { return }
        volumeTouchedByUser = true
        let action = delta > 0 ? "volume-up" : "volume-down"
        PluginHost.emit("remoteinput", "volumeKey", ["action": action])
        let resetDelay: TimeInterval = (newValue <= 0.125 || newValue >= 0.875) ? 0.04 : 0.08
        scheduleVolumeReset(delay: resetDelay)
    }

    private func stopVolumeControl() {
        volumeObservation?.invalidate()
        volumeObservation = nil
        volumeResetGeneration += 1
        pendingVolumeResetTarget = nil
        pendingVolumeResetDeadline = 0
        guard volumeControlActive else {
            volumeTouchedByUser = false
            hiddenVolumeView?.removeFromSuperview()
            hiddenVolumeView = nil
            return
        }
        volumeControlActive = false
        let touched = volumeTouchedByUser
        volumeTouchedByUser = false
        let viewToRemove = hiddenVolumeView
        hiddenVolumeView = nil
        let current = AVAudioSession.sharedInstance().outputVolume
        let restore = savedSystemVolume
        if touched && abs(current - restore) > 0.005, let viewToRemove {
            setSystemVolume(restore, in: viewToRemove)
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) {
                viewToRemove.removeFromSuperview()
            }
        } else {
            viewToRemove?.removeFromSuperview()
        }
        if volumeSessionActivatedByUs {
            volumeSessionActivatedByUs = false
            let hasOtherAudio = recording || keepAlive || activeCallUUID != nil || bridge != nil || hostVoiceBridge.isArmed
            if !hasOtherAudio {
                try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            }
        }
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
        var isDir: ObjCBool = false
        guard fm.fileExists(atPath: sourceURL.path, isDirectory: &isDir) else { return }
        let fileURL: URL
        if isDir.boolValue {
            guard let inner = PhotoPickerManager.extractImageFileFromDirectory(sourceURL) else { return }
            fileURL = inner
        } else {
            fileURL = sourceURL
        }
        let rawBase = fileURL.lastPathComponent.trimmingCharacters(in: .whitespacesAndNewlines)
        var name = rawBase.isEmpty ? suggestedName.trimmingCharacters(in: .whitespacesAndNewlines) : rawBase
        if name.isEmpty {
            let ext = (fallbackExt?.isEmpty == false) ? ".\(fallbackExt!)" : ".bin"
            name = "drop-\(Int(Date().timeIntervalSince1970))\(ext)"
        } else if (name as NSString).pathExtension.isEmpty, let ext = fallbackExt, !ext.isEmpty {
            name += ".\(ext)"
        }
        let dest = fm.temporaryDirectory.appendingPathComponent("mypeless-drop-\(UUID().uuidString)-\(name)")
        do {
            try fm.copyItem(at: fileURL, to: dest)
            PluginHost.emit("remoteinput", "droppedFile", ["path": dest.path, "name": name])
        } catch {
            if let data = try? Data(contentsOf: fileURL) {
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

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        !embeddedKeyboard.ownsTouch(touch)
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer) -> Bool {
        guard let three = threeFingerRecognizer, let two = twoFingerArbiterRecognizer else { return false }
        return (gestureRecognizer === three && otherGestureRecognizer === two) ||
               (gestureRecognizer === two && otherGestureRecognizer === three)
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
            if !hostVoiceBridge.isArmed && !volumeControlActive {
                try session.setActive(false, options: .notifyOthersOnDeactivation)
            } else if volumeControlActive && !hostVoiceBridge.isArmed {
                try? session.setCategory(.ambient, options: [.mixWithOthers])
                try? session.setActive(true)
                volumeSessionActivatedByUs = true
            }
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
        if hasLiveRemoteInputTap {
            hostVoiceBridge.armSilentlyIfBackgroundReady()
        }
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
            if self.hostVoiceBridge.consumeBorrowedPCM(data) { return }
            PluginHost.emit("remoteinput", "pcm", ["data": data.base64EncodedString()])
        }
        tapped = true
    }
}

// MARK: - Lightweight Background Voice Engine (HostVoiceBridge)
// Keeps a low-power .playAndRecord AVAudioSession + silent AVAudioEngine armed in background
// for up to 15 minutes of inactivity so the iOS keyboard extension can start/stop/cancel
// native microphone dictation via Darwin notifications with zero app switching and zero WKWebView.
private final class HostVoiceBridge {
    private static let channelSuffix = MypelessBundleIdentity.notificationSuffix()
    private static let pingNotification = ("mypeless.ime.voice.ping" + channelSuffix) as CFString
    private static let startNotification = ("mypeless.ime.voice.start" + channelSuffix) as CFString
    private static let stopNotification = ("mypeless.ime.voice.stop" + channelSuffix) as CFString
    private static let cancelNotification = ("mypeless.ime.voice.cancel" + channelSuffix) as CFString
    private static let skipPolishNotification = ("mypeless.ime.voice.skipPolish" + channelSuffix) as CFString
    private static let stateNotification = ("mypeless.ime.voice.state" + channelSuffix) as CFString
    private static let proxyRequestNotification = ("mypeless.ime.proxy.request" + channelSuffix) as CFString
    private static let proxyResponseNotification = ("mypeless.ime.proxy.response" + channelSuffix) as CFString
    private static let proxyStateUpdatedNotification = ("mypeless.ime.proxy.state.updated" + channelSuffix) as CFString
    private static let proxyRequestAccount = "proxyReq"
    private static let proxyStateAccount = "proxyState"
    private static let hostProxyAccount = "hostProxyState"

    private static let armedAccount = "voiceArmed"
    private static let commandAccount = "voiceCmd"
    private static let stateAccount = "voiceState"

    private static let idleTimeoutSeconds: TimeInterval = 15 * 60
    private static let heartbeatIntervalSeconds: TimeInterval = 15
    private static let autoReturnDelaySeconds: TimeInterval = 0.18
    private static let maxRecordBytes = 60 * 32000

    private weak var owner: RemoteInput?
    private let storeQueue = DispatchQueue(label: "mypeless.host.voice.store", qos: .userInitiated)
    private let audioQueue = DispatchQueue(label: "mypeless.host.voice.audio", qos: .userInteractive)
    private let audioLock = NSLock()
    private var preparedEngine: AVAudioEngine?
    private var preparedTargetFormat: AVAudioFormat?
    private var timingClickUptimeMs: Double = 0
    private var timingScenario: String = "cold"
    private var timingFirstPCMLogged = false

    private(set) var isArmed = false
    private var everArmed = false
    private(set) var armedUntil: TimeInterval = 0
    private var armedAt: TimeInterval = 0
    private var lastReturnSourceBundleID: String?
    private var lastReturnTargetApp: String?
    private var lastReturnSucceeded = false
    private var pendingAutoReturnWork: DispatchWorkItem?
    private var returningToPreviousApp = false

    private var recordingFlag = false
    private var pcmBuffer = Data()
    private var latestRMS: Double = 0

    private var engine: AVAudioEngine?
    private var tapped = false
    private var borrowedFromOwner = false
    private var observing = false

    private var activeSessionID: String?
    private var activeConfig: [String: Any]?
    private var defaultConfig: [String: Any]?
    private var activeContext = ""
    private var isForegroundAutoStart = false
    private var recordStartedAt = Date()
    private var liveText = ""
    private var currentRawText = ""
    private var currentAIModel = ""
    private var currentPolishedDraft = ""
    private var currentTelemetry = IMEStreamTelemetry()
    private var previewBytesSent = 0
    private var lastPreviewAt = Date.distantPast
    private var previewTask: IMERouteTask?
    private var submitTask: IMERouteTask?
    private var activeProxyID: String?
    private var proxyCallbacks: [String: (onEvent: (IMEStreamEvent) -> Void, onDone: (IMEStreamResult?, String?) -> Void)] = [:]
    private var proxySeq = 0
    private var stateSeq = 0

    private var heartbeatTimer: Timer?
    private var telemetryTimer: Timer?
    private var maxDurationTimer: Timer?
    private var statusCard: HostVoiceStatusCard?

    var isRecording: Bool {
        audioLock.withLock { recordingFlag }
    }

    init(owner: RemoteInput) {
        self.owner = owner
    }

    func owns(_ candidate: AVAudioEngine) -> Bool {
        engine === candidate
    }

    static func parseArmURL(_ raw: String) -> (matched: Bool, autoStart: Bool) {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              let scheme = comps.scheme?.lowercased(),
              scheme == "mypeless-remote" || scheme == "mypeless-remote-beta" else {
            return (false, false)
        }
        let host = (comps.host ?? "").lowercased()
        let path = comps.path.trimmingCharacters(in: CharacterSet(charactersIn: "/")).lowercased()
        let action = host.isEmpty ? path : host
        guard action == "voice-arm" else { return (false, false) }
        let autoStart = comps.queryItems?.contains(where: {
            $0.name == "start" && ($0.value == "1" || $0.value?.lowercased() == "true")
        }) == true
        return (true, autoStart)
    }

    func statusPayload() -> [String: Any] {
        [
            "armed": isArmed,
            "armedUntil": armedUntil,
            "recording": isRecording,
            "lastReturnSourceBundleID": lastReturnSourceBundleID ?? ReturnAppSourceCapture.lastSourceBundleIDSnapshot() ?? "",
            "lastReturnTargetApp": lastReturnTargetApp ?? "",
            "lastReturnSucceeded": lastReturnSucceeded
        ]
    }

    func startObserving() {
        guard !observing else { return }
        observing = true
        let center = CFNotificationCenterGetDarwinNotifyCenter()
        let observer = Unmanaged.passUnretained(self).toOpaque()
        for event in [Self.pingNotification, Self.startNotification, Self.stopNotification, Self.cancelNotification, Self.skipPolishNotification, Self.proxyRequestNotification] {
            CFNotificationCenterAddObserver(center, observer, { _, obs, name, _, _ in
                guard let obs, let name else { return }
                let bridge = Unmanaged<HostVoiceBridge>.fromOpaque(obs).takeUnretainedValue()
                let raw = name.rawValue as String
                DispatchQueue.main.async { [weak bridge] in
                    bridge?.handleDarwinCommand(raw)
                }
            }, event, nil, .deliverImmediately)
        }
        // Clear any stale armed & proxy records left over from a previous terminated process.
        persistArmedState(armed: false, armedAt: 0, armedUntil: 0, notify: false)
        persistHostProxyState(notify: false, forceCanProxy: false)
        preprepareEngine()
    }

    // Pre-allocate reusable AVAudioEngine and target PCM format off the main thread.
    // Does NOT touch AVAudioSession, inputNode, or start() — zero mic usage, zero privacy yellow dot.
    func preprepareEngine() {
        audioQueue.async { [weak self] in
            guard let self else { return }
            self.audioLock.lock()
            let needEngine = self.preparedEngine == nil && self.engine == nil
            let needFormat = self.preparedTargetFormat == nil
            self.audioLock.unlock()
            let newEngine = needEngine ? AVAudioEngine() : nil
            let newFormat = needFormat ? AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: false) : nil
            self.audioLock.lock()
            if self.preparedEngine == nil && self.engine == nil, let newEngine {
                self.preparedEngine = newEngine
            }
            if self.preparedTargetFormat == nil, let newFormat {
                self.preparedTargetFormat = newFormat
            }
            self.audioLock.unlock()
        }
    }

    private func detectTimingScenario(borrowed: Bool, warm: Bool) -> String {
        if borrowed { return "borrowed" }
        let outputs = AVAudioSession.sharedInstance().currentRoute.outputs
        if outputs.contains(where: {
            $0.portType == .bluetoothHFP || $0.portType == .bluetoothA2DP || $0.portType == .bluetoothLE
        }) {
            return "bluetooth"
        }
        return warm ? "warm" : "cold"
    }

    private func nowUptimeMs() -> Double {
        ProcessInfo.processInfo.systemUptime * 1000.0
    }

    private func syncLiveActivity(phase: LiveActivityManager.VoicePhase?) {
        let hostName =
            (activeConfig?["hostName"] as? String) ??
            (defaultConfig?["hostName"] as? String) ??
            (owner?.resolveHostConfig(preferredToken: nil)?["hostName"] as? String)
        LiveActivityManager.shared.updateVoiceBridge(
            armed: isArmed,
            phase: phase,
            armedUntil: armedUntil,
            hostName: hostName
        )
    }

    func shutdown() {
        if observing {
            observing = false
            CFNotificationCenterRemoveEveryObserver(
                CFNotificationCenterGetDarwinNotifyCenter(),
                Unmanaged.passUnretained(self).toOpaque()
            )
        }
        disarm(reason: "shutdown", notifyKeyboard: false)
        LiveActivityManager.shared.endImmediately()
    }

    func handleDidBecomeActive() {
        if isArmed {
            refreshCardUI()
        } else {
            preprepareEngine()
        }
    }

    func handleDidEnterBackground() {
        pendingAutoReturnWork?.cancel()
        pendingAutoReturnWork = nil
        returningToPreviousApp = false
        if isArmed {
            if owner?.isStandbyOff == true && !isRecording {
                disarm(reason: "idle_timeout")
                return
            }
            let now = Date().timeIntervalSince1970
            armedUntil = max(armedUntil, now + Self.idleTimeoutSeconds)
            persistArmedState(armed: true, armedAt: armedAt, armedUntil: armedUntil, notify: false)
        } else {
            armSilentlyIfBackgroundReady()
        }
    }

    func armSilentlyIfBackgroundReady() {
        guard !isArmed else { return }
        guard owner?.isStandbyOff != true else { return }
        guard AVAudioSession.sharedInstance().recordPermission == .granted else { return }
        guard owner?.hasLiveRemoteInputTap == true || owner?.hasActiveCallKitAudio == true else { return }
        do {
            try startArmedEngineIfNeeded()
        } catch {
            return
        }
        let now = Date().timeIntervalSince1970
        isArmed = true
        everArmed = true
        armedAt = now
        armedUntil = now + Self.idleTimeoutSeconds
        startHeartbeatTimer()
        persistArmedState(armed: true, armedAt: now, armedUntil: armedUntil, notify: true)
        if owner?.canProxyCompute == true {
            persistHostProxyState(notify: true)
        }
        syncLiveActivity(phase: .armed)
    }

    private func handleVoicePing() {
        guard AVAudioSession.sharedInstance().recordPermission == .granted else { return }
        let now = Date().timeIntervalSince1970
        if isArmed {
            do {
                try startArmedEngineIfNeeded()
            } catch {
                disarm(reason: "audio_error")
                return
            }
            armedUntil = max(armedUntil, now + Self.idleTimeoutSeconds)
            persistArmedState(armed: true, armedAt: armedAt, armedUntil: armedUntil, notify: true)
            syncLiveActivity(phase: isRecording ? .listening : (submitTask != nil ? .transcribing : .armed))
            return
        }
        // Host app is alive (foreground or kept alive in background): try arming silently on demand
        // so the keyboard's 300ms ping immediately gets a ready pong with zero app switching.
        guard UIApplication.shared.applicationState == .active ||
              owner?.hasBackgroundKeepAlive == true || everArmed else { return }
        do {
            try startArmedEngineIfNeeded()
        } catch {
            return
        }
        isArmed = true
        everArmed = true
        armedAt = now
        armedUntil = now + Self.idleTimeoutSeconds
        startHeartbeatTimer()
        persistArmedState(armed: true, armedAt: now, armedUntil: armedUntil, notify: true)
        if owner?.canProxyCompute == true {
            persistHostProxyState(notify: true)
        }
        syncLiveActivity(phase: .armed)
    }

    private func attemptReturnToPreviousApp(completion: @escaping (Bool) -> Void) {
        guard !returningToPreviousApp else {
            completion(false)
            return
        }
        let sourceBundleID = ReturnAppSourceCapture.recentSourceBundleID(maxAge: 30)
        lastReturnSourceBundleID = sourceBundleID
        guard let targetApp = ReturnAppRegistry.resolve(bundleID: sourceBundleID) else {
            lastReturnTargetApp = nil
            lastReturnSucceeded = false
            completion(false)
            return
        }
        lastReturnTargetApp = targetApp.rawValue
        returningToPreviousApp = true
        ReturnAppSourceCapture.openResolvedApp(targetApp) { [weak self] ok in
            DispatchQueue.main.async {
                self?.returningToPreviousApp = false
                self?.lastReturnSucceeded = ok
                completion(ok)
            }
        }
    }

    func arm(config: [String: Any]?, autoStart: Bool, context: String) {
        if let config {
            defaultConfig = config
        }
        AVAudioSession.sharedInstance().requestRecordPermission { [weak self] allowed in
            DispatchQueue.main.async {
                guard let self else { return }
                guard allowed else {
                    self.publishVoiceState(sessionID: "", phase: "error", rms: 0, text: "", final: false,
                                           error: "请在系统设置中允许 Mypeless Remote 访问麦克风", context: context)
                    self.presentFailureAlert("请在「设置 -> Mypeless Remote」中开启麦克风权限，再返回键盘重试。")
                    return
                }
                do {
                    try self.startArmedEngineIfNeeded()
                } catch {
                    self.disarm(reason: "audio_error")
                    self.presentFailureAlert("无法激活后台麦克风通道，请关闭其他占用录音的应用后重试。")
                    return
                }
                let feedback = UINotificationFeedbackGenerator()
                feedback.prepare()
                feedback.notificationOccurred(.success)
                let now = Date().timeIntervalSince1970
                self.isArmed = true
                self.everArmed = true
                self.armedAt = now
                self.armedUntil = now + Self.idleTimeoutSeconds
                self.persistArmedState(armed: true, armedAt: now, armedUntil: self.armedUntil, notify: true)
                self.startHeartbeatTimer()
                self.syncLiveActivity(phase: .armed)
                if autoStart {
                    self.pendingAutoReturnWork?.cancel()
                    self.pendingAutoReturnWork = nil
                    self.showStatusCard()
                    let sid = "fg-\(UUID().uuidString)"
                    self.beginSession(sessionID: sid,
                                      config: config ?? self.defaultConfig ?? self.owner?.resolveHostConfig(preferredToken: nil),
                                      context: context,
                                      foregroundAutoStart: true)
                } else {
                    self.showStatusCard()
                    self.refreshCardUI()
                    // Wait ~180ms for AVAudioSession stabilization and Keychain armed state persistence,
                    // then automatically bounce back to the captured source app via its public URL scheme.
                    self.pendingAutoReturnWork?.cancel()
                    let work = DispatchWorkItem { [weak self] in
                        guard let self else { return }
                        self.pendingAutoReturnWork = nil
                        guard self.isArmed, UIApplication.shared.applicationState == .active else { return }
                        self.attemptReturnToPreviousApp { [weak self] ok in
                            guard let self, self.isArmed else { return }
                            if ok {
                                self.dismissStatusCard()
                            } else {
                                self.showStatusCard()
                                self.refreshCardUI()
                            }
                        }
                    }
                    self.pendingAutoReturnWork = work
                    DispatchQueue.main.asyncAfter(deadline: .now() + Self.autoReturnDelaySeconds, execute: work)
                }
            }
        }
    }

    func disarm(reason: String, notifyKeyboard: Bool = true) {
        let wasArmed = isArmed
        let activeSid = activeSessionID
        pendingAutoReturnWork?.cancel()
        pendingAutoReturnWork = nil
        returningToPreviousApp = false
        isArmed = false
        armedUntil = 0
        armedAt = 0
        heartbeatTimer?.invalidate(); heartbeatTimer = nil
        stopTelemetryAndLimits()
        previewTask?.cancel(); previewTask = nil
        submitTask?.cancel(); submitTask = nil
        activeSessionID = nil
        activeConfig = nil
        activeContext = ""
        isForegroundAutoStart = false
        liveText = ""
        currentRawText = ""
        currentAIModel = ""
        currentPolishedDraft = ""
        audioLock.withLock {
            recordingFlag = false
            pcmBuffer.removeAll(keepingCapacity: false)
            latestRMS = 0
        }
        stopArmedEngine()
        preprepareEngine()
        dismissStatusCard()
        syncLiveActivity(phase: nil)
        if wasArmed || notifyKeyboard {
            persistArmedState(armed: false, armedAt: 0, armedUntil: 0, notify: false)
            if notifyKeyboard && owner?.hasBackgroundKeepAlive != true && UIApplication.shared.applicationState != .active {
                persistHostProxyState(notify: true, forceCanProxy: false)
            }
            if notifyKeyboard {
                publishVoiceState(sessionID: activeSid ?? "",
                                  phase: "disarmed",
                                  rms: 0,
                                  text: "",
                                  final: false,
                                  error: reason,
                                  context: "")
            }
        }
    }

    func handleInterruption(began: Bool) {
        guard isArmed else { return }
        if began {
            if isRecording {
                stopSession(sendToCompute: true)
            }
            stopArmedEngine(deactivateSession: false)
            refreshCardUI()
        } else {
            guard Date().timeIntervalSince1970 < armedUntil else {
                disarm(reason: "idle_timeout")
                return
            }
            do {
                try startArmedEngineIfNeeded()
                refreshCardUI()
            } catch {
                disarm(reason: "interrupted")
            }
        }
    }

    func handleConfigurationChange() {
        guard isArmed else { return }
        let wasRecording = isRecording
        stopArmedEngine(deactivateSession: false)
        do {
            try startArmedEngineIfNeeded()
            if wasRecording {
                audioLock.withLock { recordingFlag = true }
            }
        } catch {
            disarm(reason: "route_error")
        }
    }

    // Called on CoreAudio render thread when RemoteInput already owns the live AVAudioEngine tap.
    func consumeBorrowedPCM(_ data: Data) -> Bool {
        guard borrowedFromOwner else { return false }
        let active = audioLock.withLock { recordingFlag }
        guard active else { return false }
        appendPCM(data)
        return true
    }

    private func startArmedEngineIfNeeded(clickUptimeMs: Double? = nil) throws {
        let startMs = clickUptimeMs ?? nowUptimeMs()
        if owner?.hasLiveRemoteInputTap == true {
            borrowedFromOwner = true
            let scenario = detectTimingScenario(borrowed: true, warm: true)
            audioLock.withLock {
                timingClickUptimeMs = startMs
                timingScenario = scenario
                timingFirstPCMLogged = false
            }
            NSLog("[MypelessMicTiming] scenario=%@ click=0ms sessionActive=0ms engineStarted=0ms", scenario)
            return
        }
        borrowedFromOwner = false
        if let existing = engine, existing.isRunning, tapped {
            let scenario = detectTimingScenario(borrowed: false, warm: true)
            audioLock.withLock {
                timingClickUptimeMs = startMs
                timingScenario = scenario
                timingFirstPCMLogged = false
            }
            NSLog("[MypelessMicTiming] scenario=%@ click=0ms sessionActive=0ms engineStarted=0ms", scenario)
            return
        }
        let hadPrepared = audioLock.withLock { preparedEngine != nil }
        let scenario = detectTimingScenario(borrowed: false, warm: hadPrepared)
        stopArmedEngine(deactivateSession: false)
        let session = AVAudioSession.sharedInstance()
        if owner?.hasActiveCallKitAudio != true {
            try session.setCategory(
                .playAndRecord,
                mode: .default,
                options: [.allowBluetoothHFP, .mixWithOthers, .defaultToSpeaker]
            )
            try? session.setAllowHapticsAndSystemSoundsDuringRecording(true)
            try session.setActive(true)
        }
        let sessionActiveMs = Int(nowUptimeMs() - startMs)
        guard session.isInputAvailable else { throw CocoaError(.featureUnsupported) }

        let (reusedEngine, cachedTargetFormat) = audioLock.withLock { () -> (AVAudioEngine?, AVAudioFormat?) in
            let eng = preparedEngine
            preparedEngine = nil
            return (eng, preparedTargetFormat)
        }
        let audio = reusedEngine ?? AVAudioEngine()
        // Ultra-low-power silent source keeps the background audio pipeline warm across apps.
        let silence = AVAudioSourceNode { silent, _, _, buffers in
            silent.pointee = true
            for buffer in UnsafeMutableAudioBufferListPointer(buffers) {
                if let bytes = buffer.mData { memset(bytes, 0, Int(buffer.mDataByteSize)) }
            }
            return noErr
        }
        audio.attach(silence)
        audio.connect(silence, to: audio.mainMixerNode, format: nil)

        let input = audio.inputNode
        let sourceFormat = input.outputFormat(forBus: 0)
        guard sourceFormat.sampleRate > 0, sourceFormat.channelCount > 0,
              let targetFormat = cachedTargetFormat ?? AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: false),
              let converter = AVAudioConverter(from: sourceFormat, to: targetFormat) else {
            throw CocoaError(.featureUnsupported)
        }
        input.installTap(onBus: 0, bufferSize: 1024, format: sourceFormat) { [weak self] buffer, _ in
            guard let self else { return }
            let isRec = self.audioLock.withLock { self.recordingFlag }
            guard isRec else { return }
            let frames = AVAudioFrameCount(ceil(Double(buffer.frameLength) * 16000 / sourceFormat.sampleRate)) + 32
            guard let output = AVAudioPCMBuffer(pcmFormat: targetFormat, frameCapacity: frames) else { return }
            var supplied = false
            let result = converter.convert(to: output, error: nil) { _, status in
                if supplied { status.pointee = .noDataNow; return nil }
                supplied = true
                status.pointee = .haveData
                return buffer
            }
            guard result != .error, output.frameLength > 0, let samples = output.int16ChannelData else { return }
            let data = Data(bytes: samples[0], count: Int(output.frameLength) * 2)
            self.appendPCM(data)
        }
        tapped = true
        audio.prepare()
        try audio.start()
        engine = audio
        let engineStartedMs = Int(nowUptimeMs() - startMs)
        audioLock.withLock {
            timingClickUptimeMs = startMs
            timingScenario = scenario
            timingFirstPCMLogged = false
        }
        NSLog("[MypelessMicTiming] scenario=%@ click=0ms sessionActive=%dms engineStarted=%dms prepared=%d",
              scenario, sessionActiveMs, engineStartedMs, hadPrepared ? 1 : 0)
    }

    private func startArmedEngineAsync(clickUptimeMs: Double, completion: @escaping (Error?) -> Void) {
        audioQueue.async { [weak self] in
            guard let self else { return }
            do {
                try self.startArmedEngineIfNeeded(clickUptimeMs: clickUptimeMs)
                DispatchQueue.main.async { completion(nil) }
            } catch {
                DispatchQueue.main.async { completion(error) }
            }
        }
    }

    private func stopArmedEngine(deactivateSession: Bool = true) {
        borrowedFromOwner = false
        if tapped {
            engine?.inputNode.removeTap(onBus: 0)
            tapped = false
        }
        engine?.stop()
        engine = nil
        if deactivateSession, owner?.canHostBridgeDeactivateAudioSession == true {
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        }
    }

    private func appendPCM(_ data: Data) {
        let rms = Self.computeRMS(pcm16: data)
        var firstPCMElapsedMs: Int?
        var scenario = ""
        audioLock.lock()
        if recordingFlag {
            let remaining = Self.maxRecordBytes - pcmBuffer.count
            if remaining > 0 {
                pcmBuffer.append(data.prefix(remaining))
            }
            latestRMS = rms
            if !timingFirstPCMLogged && timingClickUptimeMs > 0 {
                timingFirstPCMLogged = true
                firstPCMElapsedMs = Int(nowUptimeMs() - timingClickUptimeMs)
                scenario = timingScenario
            }
        }
        audioLock.unlock()
        if let firstPCMElapsedMs {
            NSLog("[MypelessMicTiming] scenario=%@ firstPCM=%dms", scenario, firstPCMElapsedMs)
        }
    }

    private static func computeRMS(pcm16: Data) -> Double {
        let sampleCount = pcm16.count / 2
        guard sampleCount > 0 else { return 0 }
        var sumSq: Double = 0
        pcm16.withUnsafeBytes { raw in
            let ptr = raw.bindMemory(to: Int16.self)
            for i in 0..<sampleCount {
                let s = Double(ptr[i]) / 32768.0
                sumSq += s * s
            }
        }
        return sqrt(sumSq / Double(sampleCount))
    }

    private func startHeartbeatTimer() {
        heartbeatTimer?.invalidate()
        heartbeatTimer = Timer.scheduledTimer(withTimeInterval: Self.heartbeatIntervalSeconds, repeats: true) { [weak self] _ in
            guard let self, self.isArmed else { return }
            let now = Date().timeIntervalSince1970
            if self.isRecording || self.submitTask != nil {
                self.armedUntil = max(self.armedUntil, now + Self.idleTimeoutSeconds)
            } else if now >= self.armedUntil {
                self.disarm(reason: "idle_timeout")
                return
            }
            self.persistArmedState(armed: true, armedAt: self.armedAt, armedUntil: self.armedUntil, notify: false)
            if self.owner?.canProxyCompute == true {
                self.persistHostProxyState(notify: false)
            }
            self.refreshCardUI()
        }
    }

    func handleComputeProxyResponse(_ args: [String: Any]) {
        guard let id = args["id"] as? String, !id.isEmpty else { return }
        let kind = args["type"] as? String ?? ""
        DispatchQueue.main.async { [weak self] in
            guard let self, let cb = self.proxyCallbacks[id] else { return }
            if kind == "event" {
                if let phase = args["phase"] as? String, !phase.isEmpty {
                    let raw = (args["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                    let model = (args["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                    cb.onEvent(.phase(name: phase, rawText: raw, aiModel: model))
                } else if let delta = args["delta"] as? String, !delta.isEmpty {
                    cb.onEvent(.delta(delta))
                }
                return
            }
            self.proxyCallbacks.removeValue(forKey: id)
            if args["ok"] as? Bool == true {
                let text = args["text"] as? String ?? ""
                let raw = (args["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                let model = (args["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                let polished = args["polished"] as? Bool ?? false
                var telemetry = IMEStreamTelemetry.parse(from: args)
                if let nested = args["telemetry"] as? [String: Any] {
                    telemetry.merge(IMEStreamTelemetry.parse(from: nested))
                }
                cb.onDone(IMEStreamResult(text: text, rawText: raw, aiModel: model, polished: polished, rawJSON: args, telemetry: telemetry), nil)
            } else {
                cb.onDone(nil, args["error"] as? String ?? "compute_failed")
            }
        }
    }

    private func sendComputeProxy(
        id: String,
        op: String,
        text: String? = nil,
        audio: Data? = nil,
        audioPath: String? = nil,
        extraFields: [String: Any] = [:],
        onEvent: @escaping (IMEStreamEvent) -> Void,
        onDone: @escaping (IMEStreamResult?, String?) -> Void
    ) {
        var payload: [String: Any] = [
            "id": id,
            "op": op,
            "scene": "auto",
            "appName": "Mypeless Keyboard",
            "deviceName": mypelessDeviceName()
        ]
        for (k, v) in extraFields {
            payload[k] = v
        }
        if let text { payload["text"] = text }
        if let audioPath, !audioPath.isEmpty {
            payload["audioPath"] = audioPath
            payload["format"] = "pcm16"
        } else if let audio, !audio.isEmpty {
            if let tmp = IMEStore.writeTempProxyAudio(audio, id: id) {
                payload["audioPath"] = tmp.path
                payload["format"] = "pcm16"
            } else {
                payload["audio"] = audio.base64EncodedString()
                payload["format"] = "pcm16"
            }
        }
        proxyCallbacks[id] = (onEvent: onEvent, onDone: onDone)
        PluginHost.emit("remoteinput", "computeProxyRequest", payload)
    }

    private func handleExternalProxyRequest() {
        storeQueue.async { [weak self] in
            let req = IMEStore.load(Self.proxyRequestAccount)
            DispatchQueue.main.async { [weak self] in
                guard let self, let req, let id = req["id"] as? String, !id.isEmpty else { return }
                let op = req["op"] as? String ?? ""
                let audioPath = req["audioPath"] as? String
                if op == "cancel" {
                    IMEStore.removeTempProxyAudio(audioPath)
                    self.proxyCallbacks.removeValue(forKey: id)
                    PluginHost.emit("remoteinput", "computeProxyRequest", ["id": id, "op": "cancel"])
                    return
                }
                guard self.owner?.canProxyCompute == true else {
                    IMEStore.removeTempProxyAudio(audioPath)
                    self.publishProxyState(["id": id, "type": "result", "ok": false, "error": "host_offline"])
                    return
                }
                if op == "ime_predict" {
                    var extra = [String: Any]()
                    if let rawPinyin = req["rawPinyin"] as? String { extra["rawPinyin"] = rawPinyin }
                    if let selectedPrefix = req["selectedPrefix"] as? String { extra["selectedPrefix"] = selectedPrefix }
                    if let topLocal = req["topLocal"] as? [String] { extra["topLocal"] = topLocal }
                    if let contextBefore = req["contextBefore"] as? String { extra["contextBefore"] = contextBefore }
                    if let hostId = req["hostId"] as? String { extra["hostId"] = hostId }
                    self.sendComputeProxy(
                        id: id,
                        op: "ime_predict",
                        extraFields: extra,
                        onEvent: { _ in },
                        onDone: { [weak self] result, err in
                            guard let self else { return }
                            if let result,
                               let candidates = result.rawJSON["candidates"] as? [[String: Any]],
                               !candidates.isEmpty {
                                let latencyMs = (result.rawJSON["latencyMs"] as? Int)
                                    ?? (result.rawJSON["latencyMs"] as? NSNumber)?.intValue ?? 0
                                self.publishProxyState([
                                    "id": id,
                                    "type": "result",
                                    "ok": true,
                                    "candidates": candidates,
                                    "latencyMs": latencyMs
                                ])
                            } else {
                                self.publishProxyState([
                                    "id": id,
                                    "type": "result",
                                    "ok": false,
                                    "error": err ?? "no_candidate"
                                ])
                            }
                        }
                    )
                    return
                }
                // Immediate ack so the keyboard knows the host is alive within 300ms.
                self.publishProxyState(["id": id, "type": "ack", "ok": true])
                var lastDelta = Date.distantPast
                var draft = ""
                var raw = ""
                var model = ""
                self.sendComputeProxy(
                    id: id,
                    op: op,
                    text: req["text"] as? String,
                    audioPath: audioPath,
                    onEvent: { [weak self] event in
                        guard let self else { return }
                        switch event {
                        case .phase(let name, let rawText, let aiModel):
                            if let rawText, !rawText.isEmpty { raw = rawText }
                            if let aiModel, !aiModel.isEmpty { model = aiModel }
                            self.publishProxyState([
                                "id": id, "type": "event", "phase": name,
                                "rawText": raw, "aiModel": model
                            ])
                        case .delta(let chunk):
                            draft += chunk
                            let now = Date()
                            if now.timeIntervalSince(lastDelta) >= 0.10 {
                                lastDelta = now
                                self.publishProxyState([
                                    "id": id, "type": "event", "phase": "polishing",
                                    "rawText": raw, "aiModel": model, "draft": draft
                                ])
                            }
                        }
                    },
                    onDone: { [weak self] result, err in
                        IMEStore.removeTempProxyAudio(audioPath)
                        guard let self else { return }
                        if let result, !result.text.isEmpty {
                            var payload: [String: Any] = [
                                "id": id, "type": "result", "ok": true,
                                "text": result.text,
                                "rawText": result.rawText ?? raw,
                                "aiModel": result.aiModel ?? model,
                                "polished": result.polished
                            ]
                            if !result.telemetry.isEmpty {
                                payload["telemetry"] = result.telemetry.toDictionary()
                            }
                            self.publishProxyState(payload)
                        } else {
                            self.publishProxyState([
                                "id": id, "type": "result", "ok": false,
                                "error": err ?? "compute_failed"
                            ])
                        }
                    }
                )
            }
        }
    }

    private func publishProxyState(_ payload: [String: Any]) {
        proxySeq &+= 1
        var enriched = payload
        enriched["seq"] = proxySeq
        enriched["time"] = Date().timeIntervalSince1970
        storeQueue.async {
            try? IMEStore.save(enriched, account: Self.proxyStateAccount)
            CFNotificationCenterPostNotification(
                CFNotificationCenterGetDarwinNotifyCenter(),
                CFNotificationName(Self.proxyResponseNotification),
                nil, nil, true
            )
        }
    }

    private func handleDarwinCommand(_ rawName: String) {
        if rawName == (Self.pingNotification as String) {
            handleVoicePing()
            return
        }
        if rawName == (Self.proxyRequestNotification as String) {
            handleExternalProxyRequest()
            return
        }
        storeQueue.async { [weak self] in
            let cmd = IMEStore.load(Self.commandAccount)
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                let sid = cmd?["sessionId"] as? String ?? ""
                if rawName == (Self.startNotification as String) {
                    guard self.isArmed else {
                        self.publishVoiceState(sessionID: sid, phase: "error", rms: 0, text: "", final: false,
                                               error: "not_armed", context: "")
                        return
                    }
                    let token = cmd?["target"] as? String
                    let deviceID = cmd?["deviceID"] as? String
                    let context = cmd?["context"] as? String ?? ""
                    let config = self.owner?.resolveHostConfig(preferredToken: token, expectedDeviceID: deviceID)
                        ?? self.defaultConfig
                    self.beginSession(sessionID: sid.isEmpty ? UUID().uuidString : sid,
                                      config: config,
                                      context: context,
                                      foregroundAutoStart: false)
                } else if rawName == (Self.stopNotification as String) {
                    guard self.activeSessionID != nil,
                          sid.isEmpty || sid == self.activeSessionID else { return }
                    self.stopSession(sendToCompute: true)
                } else if rawName == (Self.cancelNotification as String) {
                    guard self.activeSessionID != nil,
                          sid.isEmpty || sid == self.activeSessionID else { return }
                    self.stopSession(sendToCompute: false)
                } else if rawName == (Self.skipPolishNotification as String) {
                    guard self.activeSessionID != nil,
                          sid.isEmpty || sid == self.activeSessionID else { return }
                    self.skipPolishSession()
                }
            }
        }
    }

    private func beginSession(sessionID: String, config: [String: Any]?, context: String, foregroundAutoStart: Bool) {
        guard isArmed else {
            publishVoiceState(sessionID: sessionID, phase: "error", rms: 0, text: "", final: false,
                              error: "not_armed", context: context)
            return
        }
        guard let config else {
            publishVoiceState(sessionID: sessionID, phase: "error", rms: 0, text: "", final: false,
                              error: "未配对电脑，请先在 Mypeless Remote 配对", context: context)
            return
        }

        // Cancel any previous in-flight session cleanly while remaining armed.
        stopTelemetryAndLimits()
        previewTask?.cancel(); previewTask = nil
        submitTask?.cancel(); submitTask = nil

        let clickMs = nowUptimeMs()
        let now = Date().timeIntervalSince1970
        armedUntil = now + Self.idleTimeoutSeconds
        persistArmedState(armed: true, armedAt: armedAt, armedUntil: armedUntil, notify: false)

        activeSessionID = sessionID
        activeConfig = config
        activeContext = context
        isForegroundAutoStart = foregroundAutoStart
        recordStartedAt = Date()
        liveText = ""
        currentRawText = ""
        currentAIModel = ""
        currentPolishedDraft = ""
        previewBytesSent = 0
        lastPreviewAt = Date()

        audioLock.withLock {
            pcmBuffer.removeAll(keepingCapacity: true)
            latestRMS = 0
            recordingFlag = true
            timingClickUptimeMs = clickMs
            timingFirstPCMLogged = false
        }

        // Optimistically notify UI/IME immediately so the user gets instant feedback while audio starts asynchronously.
        publishVoiceState(sessionID: sessionID, phase: "recording", rms: 0, text: "", final: false,
                          error: "", context: context)
        syncLiveActivity(phase: .listening)
        refreshCardUI()

        let alreadyLive = (owner?.hasLiveRemoteInputTap == true) || (engine?.isRunning == true && tapped)
        let activateTimers = { [weak self] in
            guard let self, self.activeSessionID == sessionID, self.isRecording else { return }
            let micLiveMs = Int(self.nowUptimeMs() - clickMs)
            NSLog("[MypelessMicTiming] scenario=%@ micLive=%dms", self.audioLock.withLock { self.timingScenario }, micLiveMs)
            self.telemetryTimer = Timer.scheduledTimer(withTimeInterval: 0.18, repeats: true) { [weak self] _ in
                self?.tickRecordingTelemetry()
            }
            self.maxDurationTimer = Timer.scheduledTimer(withTimeInterval: 60.0, repeats: false) { [weak self] _ in
                guard let self, self.activeSessionID == sessionID, self.isRecording else { return }
                self.stopSession(sendToCompute: true)
            }
        }
        if alreadyLive {
            borrowedFromOwner = owner?.hasLiveRemoteInputTap == true
            let scenario = detectTimingScenario(borrowed: borrowedFromOwner, warm: true)
            audioLock.withLock { timingScenario = scenario }
            activateTimers()
        } else {
            startArmedEngineAsync(clickUptimeMs: clickMs) { [weak self] error in
                guard let self, self.activeSessionID == sessionID else { return }
                if error != nil {
                    self.disarm(reason: "audio_error")
                    self.publishVoiceState(sessionID: sessionID, phase: "error", rms: 0, text: "", final: false,
                                           error: "not_armed", context: context)
                    return
                }
                activateTimers()
            }
        }
    }

    private func tickRecordingTelemetry() {
        guard let sid = activeSessionID, isRecording else { return }
        let (rms, byteCount) = audioLock.withLock { (latestRMS, pcmBuffer.count) }
        publishVoiceState(sessionID: sid, phase: "recording", rms: rms, text: liveText, final: false,
                          error: "", context: activeContext)
        if byteCount >= Self.maxRecordBytes {
            stopSession(sendToCompute: true)
            return
        }
        requestLivePreviewIfDue(sessionID: sid)
    }

    private func requestLivePreviewIfDue(sessionID: String) {
        guard previewTask == nil, let config = activeConfig,
              Date().timeIntervalSince(lastPreviewAt) >= 0.75 else { return }
        let snapshot: Data = audioLock.withLock {
            guard pcmBuffer.count > previewBytesSent else { return Data() }
            previewBytesSent = pcmBuffer.count
            return pcmBuffer
        }
        guard !snapshot.isEmpty else { return }
        lastPreviewAt = Date()
        previewTask = IMECompute().send(config, audio: snapshot, preview: true) { [weak self] text in
            guard let self, self.activeSessionID == sessionID else { return }
            self.previewTask = nil
            guard self.isRecording, let text, !text.isEmpty else { return }
            self.liveText = text
            let rms = self.audioLock.withLock { self.latestRMS }
            self.publishVoiceState(sessionID: sessionID, phase: "recording", rms: rms, text: text,
                                   final: false, error: "", context: self.activeContext)
        }
    }

    private func stopSession(sendToCompute: Bool) {
        guard let sid = activeSessionID else { return }
        let config = activeConfig
        let context = activeContext
        let foreground = isForegroundAutoStart
        stopTelemetryAndLimits()
        previewTask?.cancel(); previewTask = nil
        submitTask?.cancel(); submitTask = nil

        let audioData: Data = audioLock.withLock {
            recordingFlag = false
            let copy = pcmBuffer
            pcmBuffer.removeAll(keepingCapacity: true)
            latestRMS = 0
            return copy
        }

        let now = Date().timeIntervalSince1970
        if isArmed {
            armedUntil = now + Self.idleTimeoutSeconds
            persistArmedState(armed: true, armedAt: armedAt, armedUntil: armedUntil, notify: false)
        }

        guard sendToCompute else {
            if let pid = activeProxyID {
                activeProxyID = nil
                proxyCallbacks.removeValue(forKey: pid)
                PluginHost.emit("remoteinput", "computeProxyRequest", ["id": pid, "op": "cancel"])
            }
            activeSessionID = nil
            activeConfig = nil
            activeContext = ""
            isForegroundAutoStart = false
            liveText = ""
            currentRawText = ""
            currentAIModel = ""
            currentPolishedDraft = ""
            publishVoiceState(sessionID: sid, phase: "cancelled", rms: 0, text: "", final: false,
                              error: "", context: context)
            syncLiveActivity(phase: isArmed ? .armed : nil)
            refreshCardUI()
            return
        }

        guard !audioData.isEmpty else {
            activeSessionID = nil
            activeConfig = nil
            isForegroundAutoStart = false
            currentRawText = ""
            currentAIModel = ""
            currentPolishedDraft = ""
            publishVoiceState(sessionID: sid, phase: "error", rms: 0, text: "", final: false,
                              error: "未收到声音，请重试", context: context)
            syncLiveActivity(phase: isArmed ? .armed : nil)
            refreshCardUI()
            return
        }

        guard let config else {
            activeSessionID = nil
            isForegroundAutoStart = false
            currentRawText = ""
            currentAIModel = ""
            currentPolishedDraft = ""
            publishVoiceState(sessionID: sid, phase: "error", rms: 0, text: "", final: false,
                              error: "未连接电脑，请检查配对状态", context: context)
            syncLiveActivity(phase: isArmed ? .armed : nil)
            refreshCardUI()
            return
        }

        currentRawText = liveText
        currentAIModel = ""
        currentPolishedDraft = ""
        currentTelemetry = IMEStreamTelemetry()
        publishVoiceState(sessionID: sid, phase: "transcribing", rms: 0, text: liveText, final: false,
                          error: "", context: context, rawText: liveText, aiModel: "", polished: false)
        syncLiveActivity(phase: .transcribing)
        refreshCardUI(overrideSubtitle: "电脑正在转写与润色…")

        var lastDeltaPublish = Date.distantPast
        let handleStreamEvent: (IMEStreamEvent) -> Void = { [weak self] event in
            guard let self, self.activeSessionID == sid else { return }
            switch event {
            case .phase(let name, let rawText, let aiModel):
                if let rawText, !rawText.isEmpty {
                    self.currentRawText = rawText
                }
                if let aiModel, !aiModel.isEmpty {
                    self.currentAIModel = aiModel
                }
                if name == "transcribing" {
                    let display = self.currentRawText.isEmpty ? self.liveText : self.currentRawText
                    self.publishVoiceState(sessionID: sid, phase: "transcribing", rms: 0, text: display,
                                           final: false, error: "", context: context,
                                           rawText: self.currentRawText, aiModel: self.currentAIModel, polished: false)
                    self.syncLiveActivity(phase: .transcribing)
                    self.refreshCardUI(overrideSubtitle: "语音转写完成，准备润色…")
                } else if name == "polishing" {
                    let display = self.currentPolishedDraft.isEmpty ? self.currentRawText : self.currentPolishedDraft
                    self.publishVoiceState(sessionID: sid, phase: "polishing", rms: 0, text: display,
                                           final: false, error: "", context: context,
                                           rawText: self.currentRawText, aiModel: self.currentAIModel, polished: false)
                    self.syncLiveActivity(phase: .polishing)
                    let modelTip = self.currentAIModel.isEmpty ? "AI 正在润色…" : "✦ \(self.currentAIModel) 正在润色…"
                    self.refreshCardUI(overrideSubtitle: modelTip)
                }
            case .delta(let chunk):
                let wasEmpty = self.currentPolishedDraft.isEmpty
                self.currentPolishedDraft += chunk
                let nowDate = Date()
                if wasEmpty || nowDate.timeIntervalSince(lastDeltaPublish) >= 0.10 {
                    lastDeltaPublish = nowDate
                    self.publishVoiceState(sessionID: sid, phase: "polishing", rms: 0, text: self.currentPolishedDraft,
                                           final: false, error: "", context: context,
                                           rawText: self.currentRawText, aiModel: self.currentAIModel, polished: false)
                }
            }
        }
        let finishSubmission: (IMEStreamResult?) -> Void = { [weak self] result in
            guard let self, self.activeSessionID == sid else { return }
            let fallbackRaw = self.currentRawText.isEmpty ? self.liveText : self.currentRawText
            let fallbackModel = self.currentAIModel
            if let result, !result.telemetry.isEmpty {
                self.currentTelemetry.merge(result.telemetry)
            }
            let finalTelemetry = self.currentTelemetry
            self.submitTask = nil
            self.activeProxyID = nil
            self.activeSessionID = nil
            self.activeConfig = nil
            self.activeContext = ""
            self.isForegroundAutoStart = false
            self.liveText = ""
            self.currentRawText = ""
            self.currentAIModel = ""
            self.currentPolishedDraft = ""
            self.currentTelemetry = IMEStreamTelemetry()
            guard let result, !result.text.isEmpty else {
                self.publishVoiceState(sessionID: sid, phase: "error", rms: 0, text: "", final: false,
                                       error: "请检查电脑连接", context: context)
                self.syncLiveActivity(phase: self.isArmed ? .armed : nil)
                self.refreshCardUI(overrideSubtitle: "转写失败，请检查电脑连接后重试")
                return
            }
            let rawText = result.rawText ?? fallbackRaw
            let aiModel = result.aiModel ?? fallbackModel
            if foreground {
                self.storeQueue.async {
                    try? IMEStore.save([
                        "value": result.text,
                        "rawText": rawText,
                        "aiModel": aiModel,
                        "polished": result.polished,
                        "context": context,
                        "time": Date().timeIntervalSince1970
                    ], account: "result")
                    CFNotificationCenterPostNotification(
                        CFNotificationCenterGetDarwinNotifyCenter(),
                        CFNotificationName(IMEStore.resultNotification),
                        nil, nil, true
                    )
                }
                self.syncLiveActivity(phase: self.isArmed ? .armed : nil)
                self.refreshCardUI(overrideSubtitle: "已写回 · 轻点左上角返回原应用，之后 15 分钟内免跳转秒开语音")
            } else {
                self.currentTelemetry = finalTelemetry
                self.publishVoiceState(sessionID: sid, phase: "done", rms: 0, text: result.text, final: true,
                                       error: "", context: context, rawText: rawText, aiModel: aiModel, polished: result.polished)
                self.currentTelemetry = IMEStreamTelemetry()
                self.syncLiveActivity(phase: self.isArmed ? .armed : nil)
                self.refreshCardUI()
            }
        }
        let submitDirectHTTP: () -> Void = { [weak self] in
            guard let self, self.activeSessionID == sid else { return }
            self.submitTask = IMECompute().sendStream(config, audio: audioData, onEvent: handleStreamEvent, onTelemetry: { [weak self] patch in
                guard let self, self.activeSessionID == sid else { return }
                self.currentTelemetry.merge(patch)
            }, done: finishSubmission)
        }
        if owner?.canProxyCompute == true {
            let pid = "voice-\(sid)"
            activeProxyID = pid
            sendComputeProxy(id: pid, op: "dictate", audio: audioData, onEvent: handleStreamEvent) { [weak self] result, err in
                guard let self, self.activeSessionID == sid else { return }
                self.activeProxyID = nil
                if let result, !result.text.isEmpty {
                    finishSubmission(result)
                    return
                }
                if err == "host_offline" || err == "send_failed" || err == "session_closed" {
                    submitDirectHTTP()
                    return
                }
                finishSubmission(nil)
            }
        } else {
            submitDirectHTTP()
        }
    }

    private func skipPolishSession() {
        guard let sid = activeSessionID else { return }
        let raw = currentRawText.isEmpty ? liveText : currentRawText
        let model = currentAIModel
        let context = activeContext
        let foreground = isForegroundAutoStart
        stopTelemetryAndLimits()
        previewTask?.cancel(); previewTask = nil
        submitTask?.cancel(); submitTask = nil
        activeSessionID = nil
        activeConfig = nil
        activeContext = ""
        isForegroundAutoStart = false
        liveText = ""
        currentRawText = ""
        currentAIModel = ""
        currentPolishedDraft = ""
        guard !raw.isEmpty else {
            publishVoiceState(sessionID: sid, phase: "cancelled", rms: 0, text: "", final: false,
                              error: "", context: context)
            syncLiveActivity(phase: isArmed ? .armed : nil)
            refreshCardUI()
            return
        }
        if foreground {
            storeQueue.async {
                try? IMEStore.save([
                    "value": raw,
                    "rawText": raw,
                    "aiModel": model,
                    "polished": false,
                    "context": context,
                    "time": Date().timeIntervalSince1970
                ], account: "result")
                CFNotificationCenterPostNotification(
                    CFNotificationCenterGetDarwinNotifyCenter(),
                    CFNotificationName(IMEStore.resultNotification),
                    nil, nil, true
                )
            }
            syncLiveActivity(phase: isArmed ? .armed : nil)
            refreshCardUI(overrideSubtitle: "已跳过润色并写回原稿")
        } else {
            publishVoiceState(sessionID: sid, phase: "done", rms: 0, text: raw, final: true,
                              error: "", context: context, rawText: raw, aiModel: model, polished: false)
            syncLiveActivity(phase: isArmed ? .armed : nil)
            refreshCardUI()
        }
    }

    private func stopTelemetryAndLimits() {
        telemetryTimer?.invalidate(); telemetryTimer = nil
        maxDurationTimer?.invalidate(); maxDurationTimer = nil
    }

    func persistHostProxyState(notify: Bool, forceCanProxy: Bool? = nil) {
        storeQueue.async { [weak self] in
            guard let owner = self?.owner else { return }
            let payload = owner.hostProxyMetadataPayload(forceCanProxy: forceCanProxy)
            try? IMEStore.save(payload, account: Self.hostProxyAccount)
            if notify {
                CFNotificationCenterPostNotification(
                    CFNotificationCenterGetDarwinNotifyCenter(),
                    CFNotificationName(Self.proxyStateUpdatedNotification),
                    nil, nil, true
                )
            }
        }
    }

    private func persistArmedState(armed: Bool, armedAt: TimeInterval, armedUntil: TimeInterval, notify: Bool) {
        let now = Date().timeIntervalSince1970
        let payload: [String: Any] = [
            "armed": armed,
            "armedAt": armedAt,
            "armedUntil": armedUntil,
            "heartbeat": armed ? now : 0,
            "pid": Int(ProcessInfo.processInfo.processIdentifier)
        ]
        storeQueue.async {
            try? IMEStore.save(payload, account: Self.armedAccount)
            if notify {
                CFNotificationCenterPostNotification(
                    CFNotificationCenterGetDarwinNotifyCenter(),
                    CFNotificationName(Self.stateNotification),
                    nil, nil, true
                )
            }
        }
    }

    private func publishVoiceState(sessionID: String, phase: String, rms: Double, text: String,
                                   final: Bool, error: String, context: String,
                                   rawText: String = "", aiModel: String = "", polished: Bool = false) {
        stateSeq &+= 1
        let seq = stateSeq
        let elapsed = isRecording ? max(0, Date().timeIntervalSince(recordStartedAt)) : 0
        var payload: [String: Any] = [
            "sessionId": sessionID,
            "phase": phase,
            "rms": rms,
            "text": text,
            "rawText": rawText,
            "aiModel": aiModel,
            "polished": polished,
            "final": final,
            "error": error,
            "context": context,
            "elapsed": elapsed,
            "seq": seq,
            "time": Date().timeIntervalSince1970
        ]
        if let v = currentTelemetry.sttLabel { payload["sttLabel"] = v }
        if let v = currentTelemetry.sttModel { payload["sttModel"] = v }
        if let v = currentTelemetry.aiModelFull { payload["aiModelFull"] = v }
        if let v = currentTelemetry.aiProvider { payload["aiProvider"] = v }
        if let v = currentTelemetry.aiSessionTurns { payload["aiSessionTurns"] = v }
        if let v = currentTelemetry.aiSessionInputTokens { payload["aiSessionInputTokens"] = v }
        if let v = currentTelemetry.aiSessionCachePct { payload["aiSessionCachePct"] = v }
        storeQueue.async {
            try? IMEStore.save(payload, account: Self.stateAccount)
            CFNotificationCenterPostNotification(
                CFNotificationCenterGetDarwinNotifyCenter(),
                CFNotificationName(Self.stateNotification),
                nil, nil, true
            )
        }
    }

    // MARK: - Foreground Armed Status Card

    private func showStatusCard() {
        guard UIApplication.shared.applicationState == .active,
              let window = PluginHost.window else { return }
        if let existing = statusCard {
            existing.superview?.bringSubviewToFront(existing)
            refreshCardUI()
            return
        }
        let card = HostVoiceStatusCard()
        card.onStopArming = { [weak self] in self?.disarm(reason: "user") }
        card.onStopForegroundRecording = { [weak self] in self?.stopSession(sendToCompute: true) }
        card.onDismissCard = { [weak self] in self?.dismissStatusCard() }
        card.translatesAutoresizingMaskIntoConstraints = false
        window.addSubview(card)
        let safe = window.safeAreaLayoutGuide
        NSLayoutConstraint.activate([
            card.leadingAnchor.constraint(equalTo: safe.leadingAnchor, constant: 10),
            card.trailingAnchor.constraint(equalTo: safe.trailingAnchor, constant: -16),
            card.topAnchor.constraint(equalTo: safe.topAnchor, constant: 4)
        ])
        card.alpha = 0
        card.transform = CGAffineTransform(translationX: 0, y: -12)
        UIView.animate(withDuration: 0.22, delay: 0, options: [.curveEaseOut]) {
            card.alpha = 1
            card.transform = .identity
        }
        statusCard = card
        refreshCardUI()
    }

    private func refreshCardUI(overrideSubtitle: String? = nil) {
        guard let card = statusCard else { return }
        let remainMin = max(1, Int(ceil(max(0, armedUntil - Date().timeIntervalSince1970) / 60.0)))
        if isRecording && isForegroundAutoStart {
            card.update(
                title: "正在聆听…",
                subtitle: overrideSubtitle ?? "说完轻点「停止并写回」，之后切回原应用可免跳转说话",
                badge: "录音中",
                recording: true,
                showFinishButton: true,
                showReturnPointer: false
            )
        } else if isRecording {
            card.update(
                title: "后台键盘语音录音中",
                subtitle: overrideSubtitle ?? "正在为键盘实时采集声音并转写",
                badge: "录音中",
                recording: true,
                showFinishButton: false,
                showReturnPointer: false
            )
        } else if submitTask != nil {
            card.update(
                title: "正在转写语音…",
                subtitle: overrideSubtitle ?? "转写完成后将自动传回键盘",
                badge: "处理中",
                recording: false,
                showFinishButton: false,
                showReturnPointer: false
            )
        } else {
            card.update(
                title: "后台麦已激活",
                subtitle: overrideSubtitle ?? "后台麦已激活 · 轻点左上角返回原应用，之后 15 分钟内免跳转秒开语音",
                badge: "剩余 \(remainMin) 分钟",
                recording: false,
                showFinishButton: false,
                showReturnPointer: true
            )
        }
    }

    private func dismissStatusCard() {
        guard let card = statusCard else { return }
        statusCard = nil
        UIView.animate(withDuration: 0.16, animations: {
            card.alpha = 0
            card.transform = CGAffineTransform(translationX: 0, y: -8)
        }, completion: { _ in
            card.removeFromSuperview()
        })
    }

    private func presentFailureAlert(_ message: String) {
        guard UIApplication.shared.applicationState == .active else { return }
        let alert = UIAlertController(title: "后台语音通道", message: message, preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "好", style: .default))
        PluginHost.window?.rootViewController?.present(alert, animated: true)
    }
}

private final class HostVoiceStatusCard: UIView {
    var onStopArming: (() -> Void)?
    var onStopForegroundRecording: (() -> Void)?
    var onDismissCard: (() -> Void)?

    private let blurView = UIVisualEffectView(effect: UIBlurEffect(style: .systemChromeMaterial))
    private let returnPointerBadge = UILabel()
    private let dot = UIView()
    private let titleLabel = UILabel()
    private let badgeLabel = UILabel()
    private let closeButton = UIButton(type: .system)
    private let subtitleLabel = UILabel()
    private let finishButton = UIButton(type: .system)
    private let stopButton = UIButton(type: .system)
    private let actionStack = UIStackView()
    private var titleLeadingToPointer: NSLayoutConstraint!
    private var titleLeadingToDot: NSLayoutConstraint!

    override init(frame: CGRect) {
        super.init(frame: frame)
        layer.cornerRadius = 18
        layer.cornerCurve = .continuous
        layer.shadowColor = UIColor.black.cgColor
        layer.shadowOpacity = 0.16
        layer.shadowRadius = 16
        layer.shadowOffset = CGSize(width: 0, height: 6)

        blurView.layer.cornerRadius = 18
        blurView.layer.cornerCurve = .continuous
        blurView.clipsToBounds = true
        blurView.layer.borderWidth = 0.5
        blurView.layer.borderColor = UIColor.separator.cgColor
        blurView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(blurView)

        returnPointerBadge.text = "↖"
        returnPointerBadge.font = .systemFont(ofSize: 14, weight: .bold)
        returnPointerBadge.textColor = UIColor(red: 0.04, green: 0.42, blue: 0.38, alpha: 1)
        returnPointerBadge.backgroundColor = UIColor(red: 0.20, green: 0.83, blue: 0.60, alpha: 0.22)
        returnPointerBadge.layer.cornerRadius = 11
        returnPointerBadge.layer.masksToBounds = true
        returnPointerBadge.textAlignment = .center
        returnPointerBadge.accessibilityLabel = "轻点左上角返回原应用"
        returnPointerBadge.translatesAutoresizingMaskIntoConstraints = false

        dot.backgroundColor = UIColor(red: 0.20, green: 0.83, blue: 0.60, alpha: 1)
        dot.layer.cornerRadius = 4.5
        dot.translatesAutoresizingMaskIntoConstraints = false

        titleLabel.font = .systemFont(ofSize: 15, weight: .semibold)
        titleLabel.textColor = .label
        titleLabel.translatesAutoresizingMaskIntoConstraints = false

        badgeLabel.font = .monospacedDigitSystemFont(ofSize: 11.5, weight: .medium)
        badgeLabel.textColor = UIColor(red: 0.06, green: 0.46, blue: 0.43, alpha: 1)
        badgeLabel.backgroundColor = UIColor(red: 0.20, green: 0.83, blue: 0.60, alpha: 0.16)
        badgeLabel.layer.cornerRadius = 8
        badgeLabel.layer.masksToBounds = true
        badgeLabel.textAlignment = .center
        badgeLabel.translatesAutoresizingMaskIntoConstraints = false

        let closeCfg = UIImage.SymbolConfiguration(pointSize: 12, weight: .semibold)
        closeButton.setImage(UIImage(systemName: "xmark", withConfiguration: closeCfg), for: .normal)
        closeButton.tintColor = .secondaryLabel
        closeButton.accessibilityLabel = "收起提示卡"
        closeButton.translatesAutoresizingMaskIntoConstraints = false
        closeButton.addAction(UIAction { [weak self] _ in self?.onDismissCard?() }, for: .touchUpInside)

        subtitleLabel.font = .systemFont(ofSize: 13.5, weight: .regular)
        subtitleLabel.textColor = .secondaryLabel
        subtitleLabel.numberOfLines = 0
        subtitleLabel.translatesAutoresizingMaskIntoConstraints = false

        finishButton.setTitle("停止并写回", for: .normal)
        finishButton.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        finishButton.setTitleColor(UIColor(red: 0.02, green: 0.18, blue: 0.18, alpha: 1), for: .normal)
        finishButton.backgroundColor = UIColor(red: 0.20, green: 0.83, blue: 0.60, alpha: 1)
        finishButton.layer.cornerRadius = 11
        finishButton.layer.cornerCurve = .continuous
        finishButton.isHidden = true
        finishButton.addAction(UIAction { [weak self] _ in self?.onStopForegroundRecording?() }, for: .touchUpInside)

        stopButton.setTitle("立即停止", for: .normal)
        stopButton.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        stopButton.setTitleColor(.systemRed, for: .normal)
        stopButton.backgroundColor = UIColor.systemRed.withAlphaComponent(0.12)
        stopButton.layer.cornerRadius = 11
        stopButton.layer.cornerCurve = .continuous
        stopButton.addAction(UIAction { [weak self] _ in self?.onStopArming?() }, for: .touchUpInside)

        actionStack.axis = .horizontal
        actionStack.spacing = 8
        actionStack.distribution = .fillEqually
        actionStack.translatesAutoresizingMaskIntoConstraints = false
        actionStack.addArrangedSubview(finishButton)
        actionStack.addArrangedSubview(stopButton)

        let content = blurView.contentView
        for sub in [returnPointerBadge, dot, titleLabel, badgeLabel, closeButton, subtitleLabel, actionStack] {
            content.addSubview(sub)
        }

        titleLeadingToPointer = titleLabel.leadingAnchor.constraint(equalTo: returnPointerBadge.trailingAnchor, constant: 8)
        titleLeadingToDot = titleLabel.leadingAnchor.constraint(equalTo: dot.trailingAnchor, constant: 8)

        NSLayoutConstraint.activate([
            blurView.topAnchor.constraint(equalTo: topAnchor),
            blurView.bottomAnchor.constraint(equalTo: bottomAnchor),
            blurView.leadingAnchor.constraint(equalTo: leadingAnchor),
            blurView.trailingAnchor.constraint(equalTo: trailingAnchor),

            returnPointerBadge.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 12),
            returnPointerBadge.centerYAnchor.constraint(equalTo: titleLabel.centerYAnchor),
            returnPointerBadge.widthAnchor.constraint(equalToConstant: 22),
            returnPointerBadge.heightAnchor.constraint(equalToConstant: 22),

            dot.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 16),
            dot.centerYAnchor.constraint(equalTo: titleLabel.centerYAnchor),
            dot.widthAnchor.constraint(equalToConstant: 9),
            dot.heightAnchor.constraint(equalToConstant: 9),

            titleLabel.topAnchor.constraint(equalTo: content.topAnchor, constant: 12),
            titleLeadingToPointer,

            badgeLabel.centerYAnchor.constraint(equalTo: titleLabel.centerYAnchor),
            badgeLabel.leadingAnchor.constraint(equalTo: titleLabel.trailingAnchor, constant: 8),
            badgeLabel.heightAnchor.constraint(equalToConstant: 20),

            closeButton.centerYAnchor.constraint(equalTo: titleLabel.centerYAnchor),
            closeButton.trailingAnchor.constraint(equalTo: content.trailingAnchor, constant: -10),
            closeButton.widthAnchor.constraint(equalToConstant: 28),
            closeButton.heightAnchor.constraint(equalToConstant: 28),
            badgeLabel.trailingAnchor.constraint(lessThanOrEqualTo: closeButton.leadingAnchor, constant: -6),

            subtitleLabel.topAnchor.constraint(equalTo: titleLabel.bottomAnchor, constant: 8),
            subtitleLabel.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 14),
            subtitleLabel.trailingAnchor.constraint(equalTo: content.trailingAnchor, constant: -14),

            actionStack.topAnchor.constraint(equalTo: subtitleLabel.bottomAnchor, constant: 12),
            actionStack.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 14),
            actionStack.trailingAnchor.constraint(equalTo: content.trailingAnchor, constant: -14),
            actionStack.bottomAnchor.constraint(equalTo: content.bottomAnchor, constant: -12),
            actionStack.heightAnchor.constraint(equalToConstant: 36)
        ])
    }

    required init?(coder: NSCoder) { fatalError() }

    func update(title: String, subtitle: String, badge: String, recording: Bool,
                showFinishButton: Bool, showReturnPointer: Bool = false) {
        titleLabel.text = title
        subtitleLabel.text = subtitle
        badgeLabel.text = "  \(badge)  "
        returnPointerBadge.isHidden = !showReturnPointer
        dot.isHidden = showReturnPointer
        titleLeadingToPointer.isActive = showReturnPointer
        titleLeadingToDot.isActive = !showReturnPointer
        dot.backgroundColor = recording
            ? UIColor(red: 0.98, green: 0.44, blue: 0.52, alpha: 1)
            : UIColor(red: 0.20, green: 0.83, blue: 0.60, alpha: 1)
        finishButton.isHidden = !showFinishButton
    }
}
