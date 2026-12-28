import Foundation
#if canImport(ActivityKit)
import ActivityKit

@available(iOS 16.2, *)
enum MypelessLivePhase: String, Codable, Hashable {
    case armed
    case listening
    case transcribing
    case polishing
    case desktop

    var title: String {
        switch self {
        case .armed: return "后台麦待命"
        case .listening: return "聆听中"
        case .transcribing: return "转写中"
        case .polishing: return "润色中"
        case .desktop: return "远程桌面中"
        }
    }

    var symbolName: String {
        switch self {
        case .armed: return "mic.fill"
        case .listening: return "waveform"
        case .transcribing: return "ellipsis.circle.fill"
        case .polishing: return "sparkles"
        case .desktop: return "display"
        }
    }

    var isVoiceActive: Bool {
        self != .desktop
    }
}

@available(iOS 16.2, *)
struct MypelessActivityAttributes: ActivityAttributes {
    struct ContentState: Codable, Hashable {
        var phase: MypelessLivePhase
        var hostName: String
        var armedUntil: Date?
        var isDesktopActive: Bool
    }

    /// "stable" uses `mypeless://live/...`; "beta" uses `mypeless-remote-beta://live/...`.
    var appChannel: String

    init(appChannel: String = "stable") {
        self.appChannel = appChannel
    }

    var deepLinkScheme: String {
        let rawID = (Bundle.main.bundleIdentifier ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let hostID = rawID.hasSuffix(".liveactivity") ? String(rawID.dropLast(".liveactivity".count)) : rawID
        if appChannel == "beta" || hostID.hasSuffix(".beta") {
            return "mypeless-remote-beta"
        }
        return "mypeless"
    }

    var stopMicURL: URL {
        URL(string: "\(deepLinkScheme)://live/stop-mic")!
    }

    var openDesktopURL: URL {
        URL(string: "\(deepLinkScheme)://live/open-desktop")!
    }

    static func sanitizeHostName(_ raw: String?) -> String {
        var name = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if name.lowercased().hasSuffix(".local"), name.count > 6 {
            name = String(name.dropLast(6)).trimmingCharacters(in: .whitespacesAndNewlines)
        }
        if name.isEmpty {
            return "Mypeless"
        }
        if name.count > 24 {
            return String(name.prefix(24))
        }
        return name
    }

    static func compactHostName(_ raw: String?) -> String {
        let name = sanitizeHostName(raw)
        if name.count > 8 {
            return String(name.prefix(7)) + "…"
        }
        return name
    }
}
#endif
