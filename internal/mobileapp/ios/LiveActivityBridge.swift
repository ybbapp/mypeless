import Foundation
#if canImport(ActivityKit)
import ActivityKit
#endif

/// Host-side coordinator for Mypeless's Live Activity (ActivityKit, iOS 16.2+).
/// Merges two inputs into a single deduplicated capsule:
/// 1. `HostVoiceBridge` background voice state (armed / listening / transcribing / polishing)
/// 2. Go remote session state (connected, desktopActive, hostName, optional in-app voice phase)
///
/// Priority: active voice phase > armed > desktop > end immediately.
/// Gracefully no-ops on iOS < 16.2 or when Live Activities are disabled by the user.
final class LiveActivityManager {
    static let shared = LiveActivityManager()

    enum VoicePhase: String {
        case armed
        case listening
        case transcribing
        case polishing
    }

    private let lock = NSLock()
    private var voiceActivePhase: VoicePhase?
    private var voiceArmed = false
    private var voiceArmedUntil: TimeInterval = 0
    private var voiceHostName: String = ""

    private var hostConnected = false
    private var hostDesktopActive = false
    private var hostName: String = ""
    private var hostVoicePhase: VoicePhase?

    #if canImport(ActivityKit)
    private var lastAppliedStateBox: Any?
    private var currentActivityBox: Any?
    private var requestInFlight = false
    private var pendingResync = false
    #endif

    private init() {}

    func cleanupOrphans() {
        #if canImport(ActivityKit)
        if #available(iOS 16.2, *) {
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                let existing = Activity<MypelessActivityAttributes>.activities
                guard !existing.isEmpty else { return }
                self.lock.withLock {
                    self.currentActivityBox = nil
                    self.lastAppliedStateBox = nil
                }
                Task {
                    for activity in existing {
                        await activity.end(nil, dismissalPolicy: .immediate)
                    }
                }
            }
        }
        #endif
    }

    func updateVoiceBridge(armed: Bool, phase: VoicePhase?, armedUntil: TimeInterval, hostName: String?) {
        let shouldSync: Bool = lock.withLock {
            let trimmedHost = (hostName ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            let changed =
                voiceArmed != armed ||
                voiceActivePhase != phase ||
                abs(voiceArmedUntil - armedUntil) >= 1.0 ||
                (!trimmedHost.isEmpty && voiceHostName != trimmedHost)
            voiceArmed = armed
            voiceActivePhase = phase
            voiceArmedUntil = armed ? armedUntil : 0
            if !trimmedHost.isEmpty {
                voiceHostName = trimmedHost
            } else if !armed && phase == nil {
                voiceHostName = ""
            }
            return changed
        }
        if shouldSync {
            scheduleSync()
        }
    }

    func updateHost(connected: Bool, desktopActive: Bool, hostName: String, voicePhaseRaw: String) {
        let parsedVoice: VoicePhase?
        switch voicePhaseRaw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "listening": parsedVoice = .listening
        case "transcribing": parsedVoice = .transcribing
        case "polishing": parsedVoice = .polishing
        default: parsedVoice = nil
        }
        let shouldSync: Bool = lock.withLock {
            let trimmedHost = hostName.trimmingCharacters(in: .whitespacesAndNewlines)
            let effectiveHost = connected ? trimmedHost : ""
            let effectiveDesktop = connected && desktopActive
            let effectiveVoice = connected ? parsedVoice : nil
            let changed =
                hostConnected != connected ||
                hostDesktopActive != effectiveDesktop ||
                self.hostName != effectiveHost ||
                hostVoicePhase != effectiveVoice
            hostConnected = connected
            hostDesktopActive = effectiveDesktop
            self.hostName = effectiveHost
            hostVoicePhase = effectiveVoice
            return changed
        }
        if shouldSync {
            scheduleSync()
        }
    }

    func endImmediately() {
        lock.withLock {
            voiceArmed = false
            voiceActivePhase = nil
            voiceArmedUntil = 0
            voiceHostName = ""
            hostConnected = false
            hostDesktopActive = false
            hostName = ""
            hostVoicePhase = nil
        }
        scheduleSync()
    }

    private func scheduleSync() {
        #if canImport(ActivityKit)
        if #available(iOS 16.2, *) {
            DispatchQueue.main.async { [weak self] in
                self?.syncNow()
            }
        }
        #endif
    }

    #if canImport(ActivityKit)
    @available(iOS 16.2, *)
    private func resolveDesiredState(now: TimeInterval = Date().timeIntervalSince1970) -> MypelessActivityAttributes.ContentState? {
        lock.withLock {
            let rawHost: String
            if !hostName.isEmpty {
                rawHost = hostName
            } else if !voiceHostName.isEmpty {
                rawHost = voiceHostName
            } else {
                rawHost = "Mypeless"
            }
            let cleanHost = MypelessActivityAttributes.sanitizeHostName(rawHost)
            let desktopActive = hostConnected && hostDesktopActive

            // 1. Active voice from HostVoiceBridge (listening / transcribing / polishing)
            if let phase = voiceActivePhase, phase != .armed {
                let mapped: MypelessLivePhase
                switch phase {
                case .listening: mapped = .listening
                case .transcribing: mapped = .transcribing
                case .polishing: mapped = .polishing
                case .armed: mapped = .armed
                }
                return MypelessActivityAttributes.ContentState(
                    phase: mapped,
                    hostName: cleanHost,
                    armedUntil: nil,
                    isDesktopActive: desktopActive
                )
            }

            // 2. Active in-app remote dictation phase from Go
            if hostConnected, let phase = hostVoicePhase, phase != .armed {
                let mapped: MypelessLivePhase
                switch phase {
                case .listening: mapped = .listening
                case .transcribing: mapped = .transcribing
                case .polishing: mapped = .polishing
                case .armed: mapped = .armed
                }
                return MypelessActivityAttributes.ContentState(
                    phase: mapped,
                    hostName: cleanHost,
                    armedUntil: nil,
                    isDesktopActive: desktopActive
                )
            }

            // 3. Background mic armed (with real expiry timestamp for timerInterval countdown)
            if voiceArmed && voiceArmedUntil > now {
                let roundedUntil = Date(timeIntervalSince1970: floor(voiceArmedUntil))
                return MypelessActivityAttributes.ContentState(
                    phase: .armed,
                    hostName: cleanHost,
                    armedUntil: roundedUntil,
                    isDesktopActive: desktopActive
                )
            }

            // 4. Connected remote desktop active
            if desktopActive {
                return MypelessActivityAttributes.ContentState(
                    phase: .desktop,
                    hostName: cleanHost,
                    armedUntil: nil,
                    isDesktopActive: true
                )
            }

            return nil
        }
    }

    @available(iOS 16.2, *)
    private static func statesEquivalent(
        _ lhs: MypelessActivityAttributes.ContentState,
        _ rhs: MypelessActivityAttributes.ContentState
    ) -> Bool {
        guard lhs.phase == rhs.phase,
              lhs.hostName == rhs.hostName,
              lhs.isDesktopActive == rhs.isDesktopActive else {
            return false
        }
        switch (lhs.armedUntil, rhs.armedUntil) {
        case (nil, nil):
            return true
        case let (a?, b?):
            // Suppress heartbeat drift under 15s; Text(timerInterval:) counts down natively.
            return abs(a.timeIntervalSince(b)) < 15.0
        default:
            return false
        }
    }

    @available(iOS 16.2, *)
    private func syncNow() {
        let info = ActivityAuthorizationInfo()
        guard info.areActivitiesEnabled else {
            endAllExistingActivities()
            return
        }
        if requestInFlight {
            pendingResync = true
            return
        }

        guard let desired = resolveDesiredState() else {
            endAllExistingActivities()
            return
        }

        let current = currentActivityBox as? Activity<MypelessActivityAttributes>
        if let current,
           current.activityState == .active || current.activityState == .stale {
            if let last = lastAppliedStateBox as? MypelessActivityAttributes.ContentState,
               Self.statesEquivalent(last, desired) {
                return
            }
            lastAppliedStateBox = desired
            let staleDate: Date? = (desired.phase == .armed) ? desired.armedUntil : nil
            let content = ActivityContent(state: desired, staleDate: staleDate)
            Task {
                await current.update(content)
            }
            return
        }

        // Start a fresh Live Activity after clearing any stale/orphan activities.
        let orphans = Activity<MypelessActivityAttributes>.activities
        let isBeta = (Bundle.main.bundleIdentifier ?? "").split(separator: ".").contains("beta")
        let attributes = MypelessActivityAttributes(appChannel: isBeta ? "beta" : "stable")
        let staleDate: Date? = (desired.phase == .armed) ? desired.armedUntil : nil
        let content = ActivityContent(state: desired, staleDate: staleDate)

        requestInFlight = true
        Task { @MainActor [weak self] in
            for orphan in orphans {
                await orphan.end(nil, dismissalPolicy: .immediate)
            }
            guard let self else { return }
            do {
                let activity = try Activity.request(attributes: attributes, content: content, pushType: nil)
                self.currentActivityBox = activity
                self.lastAppliedStateBox = desired
            } catch {
                self.currentActivityBox = nil
                self.lastAppliedStateBox = nil
            }
            self.requestInFlight = false
            if self.pendingResync {
                self.pendingResync = false
                self.syncNow()
            }
        }
    }

    @available(iOS 16.2, *)
    private func endAllExistingActivities() {
        let current = currentActivityBox as? Activity<MypelessActivityAttributes>
        let all = Activity<MypelessActivityAttributes>.activities
        currentActivityBox = nil
        lastAppliedStateBox = nil
        var toEnd = all
        if let current, !toEnd.contains(where: { $0.id == current.id }) {
            toEnd.append(current)
        }
        guard !toEnd.isEmpty else { return }
        Task {
            for activity in toEnd {
                await activity.end(nil, dismissalPolicy: .immediate)
            }
        }
    }
    #endif
}
