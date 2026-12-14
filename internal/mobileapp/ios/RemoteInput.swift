import AVFoundation
import UIKit

final class RemoteInput: NSObject, MyGoPlugin {
    private var engine: AVAudioEngine?
    private var sessionCategory: AVAudioSession.Category?
    private var keepAlive = false
    private var recording = false
    private var tapped = false
    private var interrupted = false
    private weak var observed: UIView?

    override init() {
        super.init()
        NotificationCenter.default.addObserver(self, selector: #selector(interruption(_:)),
            name: AVAudioSession.interruptionNotification, object: AVAudioSession.sharedInstance())
    }

    @objc private func interruption(_ note: Notification) {
        guard let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
              let kind = AVAudioSession.InterruptionType(rawValue: raw) else { return }
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.interrupted = kind == .began
            if self.interrupted {
                self.releaseEngine()
            } else if self.keepAlive || self.recording {
                do { try self.updateAudio() } catch {
                    PluginHost.emit("remoteinput", "powerError")
                }
            }
        }
    }

    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        do {
            switch method {
            case "observe": observe()
            case "keepScreenOn": UIApplication.shared.isIdleTimerDisabled = args["enabled"] as? Bool == true
            case "keepAlive":
                keepAlive = args["enabled"] as? Bool == true
                try updateAudio()
            case "start":
                guard !interrupted else { throw PluginFailure("Interrupted") }
                recording = true
                try updateAudio()
            case "stop":
                recording = false
                try updateAudio()
            default: return reply(.failure(PluginFailure("NoMethod")))
            }
            reply(.success(nil))
        } catch {
            if method == "start" {
                recording = false
                try? updateAudio()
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

    private func updateAudio() throws {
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
            engine = audio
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
