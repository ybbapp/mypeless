import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif

struct MacPingInfo: Sendable {
    let hostName: String
    let remoteEnabled: Bool
    let injectEnabled: Bool
}

enum MacClientError: Error, Sendable {
    case notConfigured
    case invalidToken
    case unauthorized
    case forbidden
    case remoteDisabled
    case permissionRequired
    case noSpeech
    case injectFailed
    case unreachable

    var userMessage: String {
        switch self {
        case .notConfigured:
            return "请先在设置中配对 Mac"
        case .invalidToken, .unauthorized:
            return "配对码不正确"
        case .forbidden:
            return "Mac 已阻止此设备"
        case .remoteDisabled:
            return "Mac 已关闭远程控制"
        case .permissionRequired:
            return "请先在 Mac 开启辅助功能"
        case .noSpeech:
            return "未检测到说话"
        case .injectFailed:
            return "识别成功，但未能上屏"
        case .unreachable:
            return "未连上 Mac"
        }
    }
}

struct MacDictateClient: Sendable {
    private let session: URLSession

    init() {
        let config = URLSessionConfiguration.ephemeral
        config.timeoutIntervalForRequest = 4
        config.timeoutIntervalForResource = 30
        config.waitsForConnectivity = false
        self.session = URLSession(configuration: config)
    }

    func ping(host: String, port: Int, pairingInput: String) async throws -> MacPingInfo {
        guard !PairingAuth.cleanHost(host).isEmpty else {
            throw MacClientError.notConfigured
        }
        guard let token = PairingAuth.deriveBearerToken(from: pairingInput) else {
            throw MacClientError.invalidToken
        }
        guard let url = PairingAuth.buildURL(host: host, port: port, path: "/api/compute/ping") else {
            throw MacClientError.unreachable
        }
        var request = URLRequest(url: url, timeoutInterval: 3.5)
        request.httpMethod = "GET"
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        request.setValue("watch-phase0", forHTTPHeaderField: "X-Mypeless-Device-ID")

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch {
            throw MacClientError.unreachable
        }
        guard let http = response as? HTTPURLResponse else {
            throw MacClientError.unreachable
        }
        switch http.statusCode {
        case 200:
            struct Payload: Decodable {
                let ok: Bool
                let hostName: String?
                let remoteEnabled: Bool?
                let injectEnabled: Bool?
            }
            guard let payload = try? JSONDecoder().decode(Payload.self, from: data), payload.ok else {
                throw MacClientError.unreachable
            }
            return MacPingInfo(
                hostName: (payload.hostName?.isEmpty == false) ? payload.hostName! : PairingAuth.cleanHost(host),
                remoteEnabled: payload.remoteEnabled ?? true,
                injectEnabled: payload.injectEnabled ?? true
            )
        case 401:
            throw MacClientError.unauthorized
        case 403:
            throw MacClientError.forbidden
        default:
            throw MacClientError.unreachable
        }
    }

    func dictateAndInject(host: String, port: Int, pairingInput: String, pcmData: Data) async throws {
        guard !pcmData.isEmpty else {
            throw MacClientError.noSpeech
        }
        guard !PairingAuth.cleanHost(host).isEmpty else {
            throw MacClientError.notConfigured
        }
        guard let token = PairingAuth.deriveBearerToken(from: pairingInput) else {
            throw MacClientError.invalidToken
        }
        guard let url = PairingAuth.buildURL(
            host: host,
            port: port,
            path: "/api/compute/dictate",
            queryItems: [
                URLQueryItem(name: "format", value: "pcm16"),
                URLQueryItem(name: "inject", value: "1"),
                URLQueryItem(name: "deviceName", value: "Apple Watch"),
                URLQueryItem(name: "appName", value: "Mypeless Watch"),
            ]
        ) else {
            throw MacClientError.unreachable
        }
        var request = URLRequest(url: url, timeoutInterval: 25)
        request.httpMethod = "POST"
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        request.setValue("watch-phase0", forHTTPHeaderField: "X-Mypeless-Device-ID")
        request.setValue("audio/pcm", forHTTPHeaderField: "Content-Type")
        request.httpBody = pcmData

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch {
            throw MacClientError.unreachable
        }
        guard let http = response as? HTTPURLResponse else {
            throw MacClientError.unreachable
        }
        struct ErrorPayload: Decodable {
            let ok: Bool?
            let error: String?
            let injected: Bool?
        }
        let payload = try? JSONDecoder().decode(ErrorPayload.self, from: data)
        switch http.statusCode {
        case 200:
            guard payload?.ok == true else {
                throw MacClientError.injectFailed
            }
            return
        case 401:
            throw MacClientError.unauthorized
        case 403:
            switch payload?.error {
            case "remote_disabled": throw MacClientError.remoteDisabled
            case "permission_required": throw MacClientError.permissionRequired
            default: throw MacClientError.forbidden
            }
        case 422:
            throw MacClientError.noSpeech
        case 502, 503:
            if payload?.injected == false || payload?.error == "inject_failed" || payload?.error == "inject_unavailable" {
                throw MacClientError.injectFailed
            }
            throw MacClientError.unreachable
        default:
            throw MacClientError.unreachable
        }
    }
}
