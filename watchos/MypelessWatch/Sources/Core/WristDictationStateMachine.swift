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

/// Pure state machine driving wrist-raise auto dictation, 1.5s silent-raise
/// cancellation, cooldown debouncing, and manual/Double-Tap overrides.
public struct WristDictationStateMachine: Sendable {
    public struct Config: Equatable, Sendable {
        public var noSpeechTimeout: TimeInterval
        public var speechThreshold: Float
        public var maxDuration: TimeInterval
        public var cooldownAfterFinish: TimeInterval
        public var successDisplayDuration: TimeInterval
        public var failureDisplayDuration: TimeInterval

        public init(
            noSpeechTimeout: TimeInterval = 1.5,
            speechThreshold: Float = 0.03,
            maxDuration: TimeInterval = 60,
            cooldownAfterFinish: TimeInterval = 2.0,
            successDisplayDuration: TimeInterval = 1.2,
            failureDisplayDuration: TimeInterval = 1.8
        ) {
            self.noSpeechTimeout = noSpeechTimeout
            self.speechThreshold = speechThreshold
            self.maxDuration = maxDuration
            self.cooldownAfterFinish = cooldownAfterFinish
            self.successDisplayDuration = successDisplayDuration
            self.failureDisplayDuration = failureDisplayDuration
        }
    }

    public let config: Config
    public private(set) var phase: DictationPhase = .idle
    public private(set) var cooldownUntil: Date = .distantPast
    private var speechDetectedDuringProbe = false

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
            return [.startRecording, .hapticStart]

        case .wristLowered:
            switch phase {
            case .probing:
                phase = .idle
                speechDetectedDuringProbe = false
                return [.cancelRecordingSilent, .returnedToIdle]
            case .recording:
                phase = .sending
                speechDetectedDuringProbe = false
                return [.finishAndSend, .hapticStop]
            default:
                return []
            }

        case .manualToggle(let at):
            switch phase {
            case .idle:
                phase = .recording(startedAt: at)
                speechDetectedDuringProbe = true
                return [.startRecording, .hapticStart]
            case .probing, .recording:
                phase = .sending
                speechDetectedDuringProbe = false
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
                    phase = .recording(startedAt: startedAt)
                    return [.speechLocked]
                }
                if at.timeIntervalSince(startedAt) >= config.noSpeechTimeout {
                    phase = .idle
                    cooldownUntil = at.addingTimeInterval(config.cooldownAfterFinish)
                    return [.cancelRecordingSilent, .returnedToIdle]
                }
                return []
            case .recording(let startedAt):
                if at.timeIntervalSince(startedAt) >= config.maxDuration {
                    phase = .sending
                    return [.finishAndSend, .hapticStop]
                }
                return []
            default:
                return []
            }

        case .sendCompleted(let outcome, let at):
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
                if !speechDetectedDuringProbe && at.timeIntervalSince(startedAt) >= config.noSpeechTimeout {
                    phase = .idle
                    cooldownUntil = at.addingTimeInterval(config.cooldownAfterFinish)
                    return [.cancelRecordingSilent, .returnedToIdle]
                }
                return []
            case .recording(let startedAt):
                if at.timeIntervalSince(startedAt) >= config.maxDuration {
                    phase = .sending
                    return [.finishAndSend, .hapticStop]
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
