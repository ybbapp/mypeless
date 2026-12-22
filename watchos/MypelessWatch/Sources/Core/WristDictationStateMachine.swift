import Foundation

public enum DictationPhase: Equatable, Sendable {
    case idle
    case probing(startedAt: Date)
    case recording(startedAt: Date)
    case sending
    case succeeded(until: Date)
    case failed(message: String, until: Date)
}

public enum SendOutcome: Equatable, Sendable {
    case success
    case failure(message: String)
}

public enum DictationEvent: Equatable, Sendable {
    case wristRaised(at: Date, autoRecordEnabled: Bool)
    case wristLowered(at: Date)
    case screenDimmed(at: Date)
    case screenBrightened(at: Date)
    case captureStarted(at: Date)
    case partialTranscriptReceived(at: Date)
    case manualToggle(at: Date)
    case manualCancel(at: Date)
    case audioLevel(rms: Float, at: Date)
    case sendCompleted(SendOutcome, at: Date)
    case tick(at: Date)
}

public enum DictationEffect: Equatable, Sendable {
    case startRecording
    case speechLocked
    case cancelRecordingSilent
    case cancelRecording
    case finishAndSend
    case hapticStart
    case hapticStop
    case hapticSuccess
    case hapticFailure
    case returnedToIdle
}

/// Pure state machine driving wrist-raise auto dictation, 4.0s silent-raise
/// cancellation, AOD-dim protection, cooldown debouncing, and manual/Double-Tap overrides.
public struct WristDictationStateMachine: Sendable {
    public struct Config: Equatable, Sendable {
        public var noSpeechTimeout: TimeInterval
        public var speechThreshold: Float
        public var maxDuration: TimeInterval
        public var cooldownAfterFinish: TimeInterval
        public var successDisplayDuration: TimeInterval
        public var failureDisplayDuration: TimeInterval
        public var dimmedSilenceTimeout: TimeInterval

        public init(
            noSpeechTimeout: TimeInterval = 4.0,
            speechThreshold: Float = 0.012,
            maxDuration: TimeInterval = 300,
            cooldownAfterFinish: TimeInterval = 2.0,
            successDisplayDuration: TimeInterval = 1.2,
            failureDisplayDuration: TimeInterval = 1.8,
            dimmedSilenceTimeout: TimeInterval = 1.8
        ) {
            self.noSpeechTimeout = noSpeechTimeout
            self.speechThreshold = speechThreshold
            self.maxDuration = maxDuration
            self.cooldownAfterFinish = cooldownAfterFinish
            self.successDisplayDuration = successDisplayDuration
            self.failureDisplayDuration = failureDisplayDuration
            self.dimmedSilenceTimeout = dimmedSilenceTimeout
        }
    }

    public let config: Config
    public private(set) var phase: DictationPhase = .idle
    public private(set) var cooldownUntil: Date = .distantPast
    private var speechDetectedDuringProbe = false
    private var dimmedAt: Date?
    private var lastSpeechAt: Date?

    public init(config: Config = Config()) {
        self.config = config
    }

    public var isListening: Bool {
        switch phase {
        case .probing, .recording:
            return true
        default:
            return false
        }
    }

    public var activeStartDate: Date? {
        switch phase {
        case .probing(let startedAt), .recording(let startedAt):
            return startedAt
        default:
            return nil
        }
    }

    @discardableResult
    public mutating func handle(_ event: DictationEvent) -> [DictationEffect] {
        switch event {
        case .wristRaised(let at, let autoRecordEnabled):
            guard case .idle = phase, autoRecordEnabled, at >= cooldownUntil else {
                return []
            }
            phase = .probing(startedAt: at)
            speechDetectedDuringProbe = false
            dimmedAt = nil
            lastSpeechAt = nil
            return [.startRecording, .hapticStart]

        case .wristLowered:
            switch phase {
            case .probing:
                phase = .idle
                speechDetectedDuringProbe = false
                dimmedAt = nil
                lastSpeechAt = nil
                return [.cancelRecordingSilent, .returnedToIdle]
            case .recording:
                phase = .sending
                speechDetectedDuringProbe = false
                dimmedAt = nil
                lastSpeechAt = nil
                return [.finishAndSend, .hapticStop]
            default:
                dimmedAt = nil
                lastSpeechAt = nil
                return []
            }

        case .screenDimmed(let at):
            if isListening && dimmedAt == nil {
                dimmedAt = at
            }
            return []

        case .screenBrightened:
            dimmedAt = nil
            return []

        case .captureStarted(let at):
            if case .probing = phase {
                phase = .probing(startedAt: at)
            }
            return []

        case .partialTranscriptReceived(let at):
            switch phase {
            case .probing(let startedAt):
                speechDetectedDuringProbe = true
                lastSpeechAt = at
                phase = .recording(startedAt: startedAt)
                return [.speechLocked]
            case .recording:
                lastSpeechAt = at
                return []
            default:
                return []
            }

        case .manualToggle(let at):
            switch phase {
            case .idle:
                phase = .recording(startedAt: at)
                speechDetectedDuringProbe = true
                dimmedAt = nil
                lastSpeechAt = at
                return [.startRecording, .hapticStart]
            case .probing, .recording:
                phase = .sending
                speechDetectedDuringProbe = false
                dimmedAt = nil
                lastSpeechAt = nil
                return [.finishAndSend, .hapticStop]
            case .succeeded, .failed:
                phase = .idle
                return [.returnedToIdle]
            case .sending:
                return []
            }

        case .manualCancel(let at):
            switch phase {
            case .probing, .recording:
                phase = .idle
                speechDetectedDuringProbe = false
                dimmedAt = nil
                lastSpeechAt = nil
                cooldownUntil = at.addingTimeInterval(config.cooldownAfterFinish)
                return [.cancelRecording, .returnedToIdle]
            default:
                return []
            }

        case .audioLevel(let rms, let at):
            switch phase {
            case .probing(let startedAt):
                if rms >= config.speechThreshold {
                    speechDetectedDuringProbe = true
                    lastSpeechAt = at
                    phase = .recording(startedAt: startedAt)
                    return [.speechLocked]
                }
                if at >= startedAt.addingTimeInterval(config.noSpeechTimeout) {
                    phase = .idle
                    dimmedAt = nil
                    lastSpeechAt = nil
                    cooldownUntil = at.addingTimeInterval(config.cooldownAfterFinish)
                    return [.cancelRecordingSilent, .returnedToIdle]
                }
                if let dimmedAt, at >= dimmedAt.addingTimeInterval(config.dimmedSilenceTimeout) {
                    phase = .idle
                    self.dimmedAt = nil
                    lastSpeechAt = nil
                    cooldownUntil = at.addingTimeInterval(config.cooldownAfterFinish)
                    return [.cancelRecordingSilent, .returnedToIdle]
                }
                return []
            case .recording(let startedAt):
                if rms >= config.speechThreshold {
                    lastSpeechAt = at
                }
                if at >= startedAt.addingTimeInterval(config.maxDuration) {
                    phase = .sending
                    dimmedAt = nil
                    lastSpeechAt = nil
                    return [.finishAndSend, .hapticStop]
                }
                if let dimmedAt {
                    let silenceAnchor = max(dimmedAt, lastSpeechAt ?? dimmedAt)
                    if at >= silenceAnchor.addingTimeInterval(config.dimmedSilenceTimeout) {
                        phase = .sending
                        self.dimmedAt = nil
                        lastSpeechAt = nil
                        return [.finishAndSend, .hapticStop]
                    }
                }
                return []
            default:
                return []
            }

        case .sendCompleted(let outcome, let at):
            dimmedAt = nil
            lastSpeechAt = nil
            cooldownUntil = at.addingTimeInterval(config.cooldownAfterFinish)
            switch outcome {
            case .success:
                phase = .succeeded(until: at.addingTimeInterval(config.successDisplayDuration))
                return [.hapticSuccess]
            case .failure(let message):
                phase = .failed(message: message, until: at.addingTimeInterval(config.failureDisplayDuration))
                return [.hapticFailure]
            }

        case .tick(let at):
            switch phase {
            case .probing(let startedAt):
                if !speechDetectedDuringProbe && at >= startedAt.addingTimeInterval(config.noSpeechTimeout) {
                    phase = .idle
                    dimmedAt = nil
                    lastSpeechAt = nil
                    cooldownUntil = at.addingTimeInterval(config.cooldownAfterFinish)
                    return [.cancelRecordingSilent, .returnedToIdle]
                }
                if let dimmedAt, !speechDetectedDuringProbe,
                   at >= dimmedAt.addingTimeInterval(config.dimmedSilenceTimeout) {
                    phase = .idle
                    self.dimmedAt = nil
                    lastSpeechAt = nil
                    cooldownUntil = at.addingTimeInterval(config.cooldownAfterFinish)
                    return [.cancelRecordingSilent, .returnedToIdle]
                }
                return []
            case .recording(let startedAt):
                if at >= startedAt.addingTimeInterval(config.maxDuration) {
                    phase = .sending
                    dimmedAt = nil
                    lastSpeechAt = nil
                    return [.finishAndSend, .hapticStop]
                }
                if let dimmedAt {
                    let silenceAnchor = max(dimmedAt, lastSpeechAt ?? dimmedAt)
                    if at >= silenceAnchor.addingTimeInterval(config.dimmedSilenceTimeout) {
                        phase = .sending
                        self.dimmedAt = nil
                        lastSpeechAt = nil
                        return [.finishAndSend, .hapticStop]
                    }
                }
                return []
            case .succeeded(let until), .failed(_, let until):
                if at >= until {
                    phase = .idle
                    return [.returnedToIdle]
                }
                return []
            default:
                return []
            }
        }
    }
}
