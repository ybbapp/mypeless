import CryptoKit
import Foundation

public struct MacEndpoint: Codable, Equatable, Hashable, Sendable {
    public let host: String
    public let port: Int
    public let isBonjour: Bool

    public init(host: String, port: Int, isBonjour: Bool = false) {
        self.host = PairingAuth.cleanHost(host)
        self.port = port
        self.isBonjour = isBonjour
    }

    private enum CodingKeys: String, CodingKey {
        case host
        case port
        case isBonjour
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        let rawHost = try container.decode(String.self, forKey: .host)
        let decodedPort = try container.decode(Int.self, forKey: .port)
        let decodedBonjour = try container.decodeIfPresent(Bool.self, forKey: .isBonjour) ?? false
        self.init(host: rawHost, port: decodedPort, isBonjour: decodedBonjour)
    }

    public var isValid: Bool {
        !host.isEmpty && (1...65535).contains(port)
    }

    public var normalizedKey: String {
        "\(host.lowercased()):\(port)"
    }
}

public enum DeviceSource: String, Codable, Equatable, Sendable {
    case iphoneSync
    case manual
    case bonjourMatched
}

public struct SyncedMacDevice: Codable, Identifiable, Equatable, Sendable {
    public let id: String
    public var name: String
    public var os: String
    public var channel: String
    public var endpoints: [MacEndpoint]
    public var computeToken: String
    public var lastUsedAt: Date
    public var source: DeviceSource

    public init(
        id: String,
        name: String,
        os: String = "macos",
        channel: String = "",
        endpoints: [MacEndpoint],
        computeToken: String,
        lastUsedAt: Date = Date(),
        source: DeviceSource = .iphoneSync
    ) {
        self.id = id.lowercased()
        self.name = PairingAuth.shortDeviceName(from: name)
        self.os = os.lowercased()
        self.channel = channel.lowercased()
        self.endpoints = endpoints
        self.computeToken = computeToken.lowercased()
        self.lastUsedAt = lastUsedAt
        self.source = source
    }

    public var shortDisplayName: String {
        let cleaned = PairingAuth.shortDeviceName(from: name)
        if !cleaned.isEmpty {
            return cleaned
        }
        if let firstHost = endpoints.first?.host, !firstHost.isEmpty {
            return firstHost
        }
        return "Mac"
    }

    public var hasValidToken: Bool {
        PairingAuth.isValidComputeToken(computeToken)
    }
}

public struct WatchSyncEndpointDTO: Codable, Equatable, Sendable {
    public let host: String
    public let port: Int

    public init(host: String, port: Int) {
        self.host = host
        self.port = port
    }
}

public struct WatchSyncDeviceDTO: Codable, Equatable, Sendable {
    public let id: String
    public let name: String
    public let os: String
    public let channel: String
    public let endpoints: [WatchSyncEndpointDTO]
    public let computeToken: String
    public let lastUsedAt: Double

    public init(
        id: String,
        name: String,
        os: String = "macos",
        channel: String = "",
        endpoints: [WatchSyncEndpointDTO],
        computeToken: String,
        lastUsedAt: Double
    ) {
        self.id = id
        self.name = name
        self.os = os
        self.channel = channel
        self.endpoints = endpoints
        self.computeToken = computeToken
        self.lastUsedAt = lastUsedAt
    }

    private enum CodingKeys: String, CodingKey {
        case id
        case name
        case os
        case channel
        case endpoints
        case computeToken
        case lastUsedAt
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try container.decodeIfPresent(String.self, forKey: .id) ?? ""
        self.name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.os = try container.decodeIfPresent(String.self, forKey: .os) ?? ""
        self.channel = try container.decodeIfPresent(String.self, forKey: .channel) ?? ""
        self.endpoints = try container.decodeIfPresent([WatchSyncEndpointDTO].self, forKey: .endpoints) ?? []
        self.computeToken = try container.decode(String.self, forKey: .computeToken)
        self.lastUsedAt = try container.decodeIfPresent(Double.self, forKey: .lastUsedAt) ?? 0
    }

    public var lastUsedDate: Date {
        if lastUsedAt <= 0 {
            return Date(timeIntervalSince1970: 0)
        }
        // Accept both Unix seconds and milliseconds.
        let seconds = lastUsedAt > 1_000_000_000_000 ? (lastUsedAt / 1000.0) : lastUsedAt
        return Date(timeIntervalSince1970: seconds)
    }
}

public struct WatchSyncPayload: Codable, Equatable, Sendable {
    public let version: Int
    public let updatedAt: Double
    public let devices: [WatchSyncDeviceDTO]

    public init(version: Int = 1, updatedAt: Double, devices: [WatchSyncDeviceDTO]) {
        self.version = version
        self.updatedAt = updatedAt
        self.devices = devices
    }

    public static func decode(from data: Data) -> WatchSyncPayload? {
        guard let payload = try? JSONDecoder().decode(WatchSyncPayload.self, from: data),
              payload.version == 1 else {
            return nil
        }
        return payload
    }

    public static func decode(applicationContext: [String: Any]) -> WatchSyncPayload? {
        let version = (applicationContext["version"] as? NSNumber)?.intValue
            ?? (applicationContext["version"] as? Int)
        guard version == 1, let data = applicationContext["payload"] as? Data else {
            return nil
        }
        guard let decoded = decode(from: data) else {
            return nil
        }
        // Prefer the envelope updatedAt when provided as Int64/Double/NSNumber.
        let envelopeUpdatedAt = (applicationContext["updatedAt"] as? NSNumber)?.doubleValue
        if let envelopeUpdatedAt, envelopeUpdatedAt > decoded.updatedAt {
            return WatchSyncPayload(version: decoded.version, updatedAt: envelopeUpdatedAt, devices: decoded.devices)
        }
        return decoded
    }
}

public struct DeviceProbeState: Equatable, Sendable {
    public enum Status: Equatable, Sendable {
        case unknown
        case probing
        case online(
            latencyMs: Int,
            hostName: String,
            remoteEnabled: Bool,
            injectEnabled: Bool,
            matchedEndpoint: MacEndpoint
        )
        case offline(reason: String)
    }

    public var status: Status
    public var updatedAt: Date

    public init(status: Status = .unknown, updatedAt: Date = .distantPast) {
        self.status = status
        self.updatedAt = updatedAt
    }

    public var isOnlineAndReady: Bool {
        if case .online(_, _, let remoteEnabled, let injectEnabled, _) = status {
            return remoteEnabled && injectEnabled
        }
        return false
    }

    public var needsPermission: Bool {
        if case .online(_, _, let remoteEnabled, let injectEnabled, _) = status {
            return !remoteEnabled || !injectEnabled
        }
        return false
    }

    public var isOnline: Bool {
        if case .online = status {
            return true
        }
        return false
    }

    public var isOffline: Bool {
        if case .offline = status {
            return true
        }
        return false
    }

    public var matchedEndpoint: MacEndpoint? {
        if case .online(_, _, _, _, let endpoint) = status {
            return endpoint
        }
        return nil
    }

    public var latencyMs: Int? {
        if case .online(let latencyMs, _, _, _, _) = status {
            return latencyMs
        }
        return nil
    }

    public var offlineReason: String? {
        if case .offline(let reason) = status {
            return reason
        }
        return nil
    }

    public var permissionShortText: String {
        guard case .online(_, _, let remoteEnabled, let injectEnabled, _) = status else {
            return "需权限"
        }
        if !remoteEnabled {
            return "远程已关"
        }
        if !injectEnabled {
            return "需权限"
        }
        return ""
    }
}

public struct LegacyPhase0Config: Equatable, Sendable {
    public let macHost: String
    public let macPort: Int
    public let macName: String
    public let pairingInput: String

    public init(macHost: String, macPort: Int, macName: String, pairingInput: String) {
        self.macHost = macHost
        self.macPort = macPort
        self.macName = macName
        self.pairingInput = pairingInput
    }
}

public struct BonjourTXTRecord: Equatable, Sendable {
    public let serviceName: String
    public let host: String?
    public let channel: String?
    public let rid: String?
    public let resolvedHost: String
    public let resolvedPort: Int

    public init(
        serviceName: String,
        host: String?,
        channel: String?,
        rid: String?,
        resolvedHost: String,
        resolvedPort: Int
    ) {
        self.serviceName = serviceName
        let cleanHost = host.map { PairingAuth.shortDeviceName(from: $0) }
        self.host = (cleanHost?.isEmpty == false) ? cleanHost : nil
        let cleanChannel = channel?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        self.channel = (cleanChannel?.isEmpty == false) ? cleanChannel : nil
        let cleanRID = rid?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        self.rid = (cleanRID?.isEmpty == false) ? cleanRID : nil
        self.resolvedHost = PairingAuth.cleanHost(resolvedHost)
        self.resolvedPort = resolvedPort
    }

    public static func parse(
        serviceName: String,
        txt: [String: String],
        resolvedHost: String,
        resolvedPort: Int
    ) -> BonjourTXTRecord {
        BonjourTXTRecord(
            serviceName: serviceName,
            host: txt["host"],
            channel: txt["ch"],
            rid: txt["rid"],
            resolvedHost: resolvedHost,
            resolvedPort: resolvedPort
        )
    }

    public var endpoint: MacEndpoint {
        MacEndpoint(host: resolvedHost, port: resolvedPort, isBonjour: true)
    }
}

public extension PairingAuth {
    /// Deterministic 16-char lowercase hex device ID derived from a 64-char computeToken:
    /// `hex(sha256("mypeless-rid-v1:" + computeToken))[:16]`.
    static func deviceID(fromComputeToken computeToken: String) -> String? {
        let normalized = computeToken.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard isValidComputeToken(normalized) else { return nil }
        let digest = SHA256.hash(data: Data("mypeless-rid-v1:\(normalized)".utf8))
        let hex = digest.map { String(format: "%02x", $0) }.joined()
        return String(hex.prefix(16))
    }

    static func isValidComputeToken(_ value: String) -> Bool {
        let normalized = value.lowercased()
        return normalized.count == 64 && normalized.utf8.allSatisfy { byte in
            (48...57).contains(byte) || (97...102).contains(byte)
        }
    }

    static func shortDeviceName(from raw: String) -> String {
        var name = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        while name.lowercased().hasSuffix(".local") {
            name = String(name.dropLast(6)).trimmingCharacters(in: .whitespacesAndNewlines)
        }
        return name
    }
}
