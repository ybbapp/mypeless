import AVFoundation
import UIKit

final class RemoteInput: NSObject, MyGoPlugin {
    private var engine: AVAudioEngine?
    private weak var observed: UIView?

    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        do {
            switch method {
            case "observe": observe()
            case "start": try start()
            case "stop": stop()
            default: return reply(.failure(PluginFailure("NoMethod")))
            }
            reply(.success(nil))
        } catch {
            stop()
            reply(.failure(PluginFailure("Microphone")))
        }
    }

    private func observe() {
        guard let view = PluginHost.window else { return }
        guard observed !== view else { return }
        observed = view
        let tap = UITapGestureRecognizer(target: self, action: #selector(rightClick))
        tap.numberOfTouchesRequired = 2
        tap.cancelsTouchesInView = false
        view.addGestureRecognizer(tap)
        let pan = UIPanGestureRecognizer(target: self, action: #selector(scroll(_:)))
        pan.minimumNumberOfTouches = 2
        pan.maximumNumberOfTouches = 2
        pan.cancelsTouchesInView = false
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

    private func stop() {
        engine?.stop()
        engine?.inputNode.removeTap(onBus: 0)
        engine = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    private func start() throws {
        guard engine == nil else { return }
        let session = AVAudioSession.sharedInstance()
        try session.setCategory(.playAndRecord, mode: .measurement, options: [.defaultToSpeaker])
        try session.setActive(true)
        let audio = AVAudioEngine()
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
        engine = audio
        try audio.start()
    }
}
