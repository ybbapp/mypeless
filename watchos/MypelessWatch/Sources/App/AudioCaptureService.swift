import AVFoundation
import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif

enum AudioCaptureError: Error {
    case permissionDenied
    case unavailable
}

struct AudioCaptureStopResult: Sendable {
    let fullPCM: Data
    let trailingChunk: Data?
}

final class AudioCaptureService: @unchecked Sendable {
    private let queue = DispatchQueue(label: "dev.ybbapp.mypeless.watch.audio")
    private var engine: AVAudioEngine?
    private var converter: AVAudioConverter?
    private var outputFormat: AVAudioFormat?
    private var samples: [Int16] = []
    private var chunker = WatchPCMChunker()
    private var isCapturing = false
    private var levelHandler: (@Sendable (Float) -> Void)?
    private var pcmChunkHandler: (@Sendable (Data) -> Void)?

    func requestPermission() async -> Bool {
        await withCheckedContinuation { continuation in
            AVAudioApplication.requestRecordPermission { granted in
                continuation.resume(returning: granted)
            }
        }
    }

    func start(
        onLevel: @escaping @Sendable (Float) -> Void,
        onPCMChunk: (@Sendable (Data) -> Void)? = nil
    ) throws {
        var thrownError: Error?
        queue.sync {
            stopLocked()
            do {
                let session = AVAudioSession.sharedInstance()
                try session.setCategory(.record, mode: .measurement)
                try session.setActive(true)

                let engine = AVAudioEngine()
                let input = engine.inputNode
                let inputFormat = input.outputFormat(forBus: 0)
                guard inputFormat.sampleRate > 0, inputFormat.channelCount > 0 else {
                    throw AudioCaptureError.unavailable
                }
                guard let targetFormat = AVAudioFormat(
                    commonFormat: .pcmFormatInt16,
                    sampleRate: AudioPCM.sampleRate,
                    channels: AudioPCM.channels,
                    interleaved: true
                ), let converter = AVAudioConverter(from: inputFormat, to: targetFormat) else {
                    throw AudioCaptureError.unavailable
                }

                self.samples.removeAll(keepingCapacity: true)
                self.chunker.reset()
                self.outputFormat = targetFormat
                self.converter = converter
                self.levelHandler = onLevel
                self.pcmChunkHandler = onPCMChunk
                self.engine = engine
                self.isCapturing = true

                input.installTap(onBus: 0, bufferSize: 1024, format: inputFormat) { [weak self] buffer, _ in
                    self?.process(buffer: buffer)
                }
                engine.prepare()
                try engine.start()
            } catch {
                stopLocked()
                thrownError = error
            }
        }
        if let thrownError {
            throw thrownError
        }
    }

    func stop() -> AudioCaptureStopResult {
        var full = Data()
        var trailing: Data?
        queue.sync {
            let captured = self.samples
            trailing = self.chunker.flush()
            stopLocked()
            full = AudioPCM.encodeLittleEndian(captured)
        }
        return AudioCaptureStopResult(fullPCM: full, trailingChunk: trailing)
    }

    func cancel() {
        queue.sync {
            stopLocked()
        }
    }

    private func stopLocked() {
        isCapturing = false
        levelHandler = nil
        pcmChunkHandler = nil
        if let engine {
            engine.inputNode.removeTap(onBus: 0)
            engine.stop()
        }
        engine = nil
        converter = nil
        outputFormat = nil
        chunker.reset()
        samples.removeAll(keepingCapacity: false)
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    private func process(buffer: AVAudioPCMBuffer) {
        guard isCapturing, let converter, let outputFormat else { return }
        let ratio = outputFormat.sampleRate / buffer.format.sampleRate
        let capacity = AVAudioFrameCount(max(1, Double(buffer.frameLength) * ratio + 16))
        guard let converted = AVAudioPCMBuffer(pcmFormat: outputFormat, frameCapacity: capacity) else { return }

        var error: NSError?
        var consumed = false
        let status = converter.convert(to: converted, error: &error) { _, outStatus in
            if consumed {
                outStatus.pointee = .noDataNow
                return nil
            }
            consumed = true
            outStatus.pointee = .haveData
            return buffer
        }
        guard status != .error, error == nil, let channelData = converted.int16ChannelData else { return }
        let frameCount = Int(converted.frameLength)
        guard frameCount > 0 else { return }

        let pointer = channelData[0]
        let chunk = Array(UnsafeBufferPointer(start: pointer, count: frameCount))
        let rms = AudioPCM.rms(samples: chunk)
        let handler = self.levelHandler
        let pcmHandler = self.pcmChunkHandler
        queue.async { [weak self] in
            guard let self, self.isCapturing else { return }
            let remaining = Int(AudioPCM.sampleRate * 60) - self.samples.count
            if remaining > 0 {
                let accepted = Array(chunk.prefix(remaining))
                self.samples.append(contentsOf: accepted)
                if let pcmHandler {
                    for frame in self.chunker.append(accepted) {
                        pcmHandler(frame)
                    }
                }
            }
            handler?(rms)
        }
    }
}
