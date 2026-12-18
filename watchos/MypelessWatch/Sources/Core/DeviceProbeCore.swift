import Foundation

public struct MacPingInfo: Equatable, Sendable {
    public let hostName: String
    public let remoteEnabled: Bool
    public let injectEnabled: Bool

    public init(hostName: String, remoteEnabled: Bool, injectEnabled: Bool) {
        self.hostName = hostName
        self.remoteEnabled = remoteEnabled
        self.injectEnabled = injectEnabled
    }
}

public enum MacClientError: Error, Equatable, Sendable {
    case notConfigured
    case invalidToken
    case routeVerificationFailed
    case unauthorized
    case forbidden
    case remoteDisabled
    case permissionRequired
    case noSpeech
    case injectFailed
    case unreachable

    public var userMessage: String {
        switch self {
        case .notConfigured:
            return "请先在手机配对 Mac"
        case .invalidToken, .unauthorized:
            return "配对已失效，请在手机重新连接"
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
        case .routeVerificationFailed, .unreachable:
            return "未连上 Mac"
        }
    }

    public var shortOfflineLabel: String {
        switch self {
        case .invalidToken, .unauthorized:
            return "配对已失效"
        case .forbidden:
            return "已被阻止"
        default:
            return "离线"
        }
    }
}

public final class NoRedirectSessionDelegate: NSObject, URLSessionTaskDelegate, Sendable {
    public func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        completionHandler(nil)
    }
}

public struct DeviceProbeClient: Sendable {
    public static let defaultTimeout: TimeInterval = 1.2

    private let session: URLSession
    private let timeout: TimeInterval

    public init(timeout: TimeInterval = DeviceProbeClient.defaultTimeout, session: URLSession? = nil) {
        self.timeout = timeout
        if let session {
            self.session = session
        } else {
            let config = URLSessionConfiguration.ephemeral
            config.timeoutIntervalForRequest = timeout
            config.timeoutIntervalForResource = timeout
            config.waitsForConnectivity = false
            self.session = URLSession(configuration: config, delegate: NoRedirectSessionDelegate(), delegateQueue: nil)
        }
    }

    /// Zero-leak identity check: sends random 36-hex nonce without Bearer token
    /// and requires HTTP 204 with matching HMAC-SHA256 proof.
    public func verifyRoute(endpoint: MacEndpoint, computeToken: String, timeout: TimeInterval? = nil) async -> Bool {
        guard endpoint.isValid,
              PairingAuth.isValidComputeToken(computeToken),
              let url = PairingAuth.buildURL(host: endpoint.host, port: endpoint.port, path: RouteVerifier.routePath) else {
            return false
        }
        let nonce = RouteVerifier.generateNonce()
        var request = URLRequest(url: url, timeoutInterval: timeout ?? self.timeout)
        request.httpMethod = "GET"
        request.setValue(nonce, forHTTPHeaderField: RouteVerifier.nonceHeader)
        request.cachePolicy = .reloadIgnoringLocalAndRemoteCacheData

        do {
            let (_, response) = try await session.data(for: request)
            guard let http = response as? HTTPURLResponse, http.statusCode == 204 else {
                return false
            }
            guard let proof = http.value(forHTTPHeaderField: RouteVerifier.proofHeader) else {
                return false
            }
            return RouteVerifier.verifyProof(computeToken: computeToken, nonce: nonce, receivedProof: proof)
        } catch {
            return false
        }
    }

    /// Verifies `/api/compute/route` FIRST and only sends `Authorization: Bearer` if proof matches.
    public func verifyAndPing(
        endpoint: MacEndpoint,
        computeToken: String,
        deviceID: String,
        timeout: TimeInterval? = nil
    ) async -> Result<(MacPingInfo, Int), MacClientError> {
        guard endpoint.isValid else {
            return .failure(.unreachable)
        }
        let normalizedToken = computeToken.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard PairingAuth.isValidComputeToken(normalizedToken) else {
            return .failure(.invalidToken)
        }

        let effectiveTimeout = timeout ?? self.timeout
        let start = CFAbsoluteTimeGetCurrent()
        let verified = await verifyRoute(endpoint: endpoint, computeToken: normalizedToken, timeout: effectiveTimeout)
        guard verified else {
            return .failure(.routeVerificationFailed)
        }

        guard let pingURL = PairingAuth.buildURL(host: endpoint.host, port: endpoint.port, path: "/api/compute/ping") else {
            return .failure(.unreachable)
        }

        var request = URLRequest(url: pingURL, timeoutInterval: effectiveTimeout)
        request.httpMethod = "GET"
        request.setValue("Bearer \(normalizedToken)", forHTTPHeaderField: "Authorization")
        request.setValue(deviceID, forHTTPHeaderField: "X-Mypeless-Device-ID")
        request.cachePolicy = .reloadIgnoringLocalAndRemoteCacheData

        do {
            let (data, response) = try await session.data(for: request)
            guard let http = response as? HTTPURLResponse else {
                return .failure(.unreachable)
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
                    return .failure(.unreachable)
                }
                let elapsedMs = max(1, Int(((CFAbsoluteTimeGetCurrent() - start) * 1000).rounded()))
                let hostName = (payload.hostName?.isEmpty == false) ? payload.hostName! : endpoint.host
                return .success((
                    MacPingInfo(
                        hostName: PairingAuth.shortDeviceName(from: hostName),
                        remoteEnabled: payload.remoteEnabled ?? true,
                        injectEnabled: payload.injectEnabled ?? true
                    ),
                    elapsedMs
                ))
            case 401:
                return .failure(.unauthorized)
            case 403:
                return .failure(.forbidden)
            default:
                return .failure(.unreachable)
            }
        } catch {
            return .failure(.unreachable)
        }
    }

    /// Races all candidate endpoints for one device in parallel.
    /// First verified endpoint wins and cancels the remaining probes.
    public func probeDevice(
        _ device: SyncedMacDevice,
        deviceID: String,
        timeout: TimeInterval? = nil
    ) async -> DeviceProbeState {
        let validEndpoints = device.endpoints.filter(\.isValid)
        guard !validEndpoints.isEmpty else {
            return DeviceProbeState(status: .offline(reason: "离线"), updatedAt: Date())
        }
        guard device.hasValidToken else {
            return DeviceProbeState(status: .offline(reason: "配对已失效"), updatedAt: Date())
        }

        let effectiveTimeout = timeout ?? self.timeout
        return await withTaskGroup(of: (MacEndpoint, Result<(MacPingInfo, Int), MacClientError>).self) { group in
            for endpoint in validEndpoints {
                group.addTask {
                    let result = await verifyAndPing(
                        endpoint: endpoint,
                        computeToken: device.computeToken,
                        deviceID: deviceID,
                        timeout: effectiveTimeout
                    )
                    return (endpoint, result)
                }
            }

            var authError: MacClientError?
            for await (endpoint, result) in group {
                switch result {
                case .success(let (info, latencyMs)):
                    group.cancelAll()
                    return DeviceProbeState(
                        status: .online(
                            latencyMs: latencyMs,
                            hostName: info.hostName,
                            remoteEnabled: info.remoteEnabled,
                            injectEnabled: info.injectEnabled,
                            matchedEndpoint: endpoint
                        ),
                        updatedAt: Date()
                    )
                case .failure(let error):
                    if error == .unauthorized || error == .forbidden || error == .invalidToken {
                        authError = error
                    }
                }
            }
            let reason = authError?.shortOfflineLabel ?? "离线"
            return DeviceProbeState(status: .offline(reason: reason), updatedAt: Date())
        }
    }

    /// Probes all devices in parallel and calls `onUpdate` progressively as each finishes.
    public func probeAllDevices(
        _ devices: [SyncedMacDevice],
        deviceID: String,
        timeout: TimeInterval? = nil,
        onUpdate: @Sendable @escaping (String, DeviceProbeState) async -> Void
    ) async {
        guard !devices.isEmpty else { return }
        let effectiveTimeout = timeout ?? self.timeout
        await withTaskGroup(of: (String, DeviceProbeState).self) { group in
            for device in devices {
                group.addTask {
                    let state = await probeDevice(device, deviceID: deviceID, timeout: effectiveTimeout)
                    return (device.id, state)
                }
            }
            for await (id, state) in group {
                guard !Task.isCancelled else {
                    group.cancelAll()
                    return
                }
                await onUpdate(id, state)
            }
        }
    }

    /// Identifies which known device owns a Bonjour endpoint without TXT `rid`
    /// using only `/api/compute/route` HMAC proofs (never sends Bearer token).
    public func identifyBonjourEndpoint(
        _ endpoint: MacEndpoint,
        among devices: [SyncedMacDevice],
        timeout: TimeInterval? = nil
    ) async -> SyncedMacDevice? {
        guard endpoint.isValid, !devices.isEmpty else { return nil }
        let effectiveTimeout = timeout ?? self.timeout
        return await withTaskGroup(of: SyncedMacDevice?.self) { group in
            for device in devices where device.hasValidToken {
                group.addTask {
                    let ok = await verifyRoute(endpoint: endpoint, computeToken: device.computeToken, timeout: effectiveTimeout)
                    return ok ? device : nil
                }
            }
            for await matched in group {
                if let matched {
                    group.cancelAll()
                    return matched
                }
            }
            return nil
        }
    }
}
