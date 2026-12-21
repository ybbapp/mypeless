import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif

struct WatchDictateOutcome: Equatable, Sendable {
    let endpoint: MacEndpoint
    let finalText: String
    let injected: Bool
    let copied: Bool
}

private final class URLSessionWatchStreamSocket: WatchStreamSocket, @unchecked Sendable {
    private let task: URLSessionWebSocketTask
    private let lock = NSLock()
    private var preloadedMessage: WatchStreamSocketMessage?

    init(task: URLSessionWebSocketTask, preloadedMessage: WatchStreamSocketMessage? = nil) {
        self.task = task
        self.preloadedMessage = preloadedMessage
    }

    func send(_ message: WatchStreamSocketMessage) async throws {
        switch message {
        case .binary(let data):
            try await task.send(.data(data))
        case .text(let text):
            try await task.send(.string(text))
        }
    }

    func receive() async throws -> WatchStreamSocketMessage {
        if let buffered = takePreloadedMessage() {
            return buffered
        }
        let raw = try await task.receive()
        switch raw {
        case .data(let data):
            return .binary(data)
        case .string(let text):
            return .text(text)
        @unknown default:
            return .text("")
        }
    }

    private func takePreloadedMessage() -> WatchStreamSocketMessage? {
        lock.withLock {
            let buffered = preloadedMessage
            preloadedMessage = nil
            return buffered
        }
    }

    func close() async {
        task.cancel(with: .normalClosure, reason: nil)
    }
}

struct MacDictateClient: Sendable {
    private let session: URLSession
    private let notifySession: URLSession
    private let streamSession: URLSession
    private let probeClient: DeviceProbeClient

    init() {
        let config = URLSessionConfiguration.ephemeral
        config.timeoutIntervalForRequest = 4
        config.timeoutIntervalForResource = 30
        config.waitsForConnectivity = false
        let delegate = NoRedirectSessionDelegate()
        let session = URLSession(configuration: config, delegate: delegate, delegateQueue: nil)
        self.session = session
        self.probeClient = DeviceProbeClient(timeout: DeviceProbeClient.defaultTimeout, session: session)

        let notifyConfig = URLSessionConfiguration.ephemeral
        notifyConfig.timeoutIntervalForRequest = 1.0
        notifyConfig.timeoutIntervalForResource = 2.0
        notifyConfig.waitsForConnectivity = false
        self.notifySession = URLSession(configuration: notifyConfig, delegate: NoRedirectSessionDelegate(), delegateQueue: nil)

        let wsConfig = URLSessionConfiguration.ephemeral
        wsConfig.timeoutIntervalForRequest = 10
        wsConfig.timeoutIntervalForResource = 120
        wsConfig.waitsForConnectivity = false
        self.streamSession = URLSession(configuration: wsConfig, delegate: NoRedirectSessionDelegate(), delegateQueue: nil)
    }

    func makeLiveStreamSession(
        endpoints: [MacEndpoint],
        computeToken: String,
        watchClientID: String,
        sessionID: String,
        verifiedEndpoint: MacEndpoint? = nil,
        onPartial: (@Sendable (String) -> Void)? = nil,
        onFallbackActivated: (@Sendable () -> Void)? = nil,
        onServerCancelled: (@Sendable () -> Void)? = nil
    ) -> WatchLiveStreamSession {
        let client = self
        return WatchLiveStreamSession(
            sessionID: sessionID,
            connector: {
                await client.connectWatchStream(
                    endpoints: endpoints,
                    computeToken: computeToken,
                    watchClientID: watchClientID,
                    sessionID: sessionID,
                    verifiedEndpoint: verifiedEndpoint
                )
            },
            onPartial: onPartial,
            onFallbackActivated: onFallbackActivated,
            onServerCancelled: onServerCancelled
        )
    }

    private func connectWatchStream(
        endpoints: [MacEndpoint],
        computeToken: String,
        watchClientID: String,
        sessionID: String,
        verifiedEndpoint: MacEndpoint?
    ) async -> (MacEndpoint, any WatchStreamSocket)? {
        let normalizedToken = computeToken.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard PairingAuth.isValidComputeToken(normalizedToken) else { return nil }

        // Security invariant: always verify /api/compute/route HMAC before sending Bearer token.
        var matchedEndpoint: MacEndpoint?
        if let preferred = verifiedEndpoint, preferred.isValid {
            if await probeClient.verifyRoute(endpoint: preferred, computeToken: normalizedToken, timeout: 0.9) {
                matchedEndpoint = preferred
            }
        }
        if matchedEndpoint == nil {
            let validEndpoints = endpoints.filter(\.isValid)
            guard !validEndpoints.isEmpty else { return nil }
            matchedEndpoint = await firstVerifiedEndpoint(
                from: validEndpoints,
                computeToken: normalizedToken,
                timeout: DeviceProbeClient.defaultTimeout
            )
        }
        guard let endpoint = matchedEndpoint,
              let wsURL = WatchStreamProtocol.buildWebSocketURL(
                  endpoint: endpoint,
                  sessionID: sessionID
              ) else {
            return nil
        }

        var request = URLRequest(url: wsURL, timeoutInterval: 2.5)
        request.setValue("Bearer \(normalizedToken)", forHTTPHeaderField: "Authorization")
        request.setValue(watchClientID, forHTTPHeaderField: "X-Mypeless-Device-ID")

        let task = streamSession.webSocketTask(with: request)
        task.maximumMessageSize = 256 * 1024
        task.resume()

        // Confirm WebSocket upgrade succeeded by awaiting the server's immediate "ready" (or cached "result") frame.
        let handshake: WatchStreamSocketMessage? = await withTaskGroup(of: WatchStreamSocketMessage?.self) { group in
            group.addTask {
                do {
                    let msg = try await task.receive()
                    switch msg {
                    case .string(let text):
                        return .text(text)
                    case .data(let data):
                        return .binary(data)
                    @unknown default:
                        return nil
                    }
                } catch {
                    return nil
                }
            }
            group.addTask {
                try? await Task.sleep(for: .milliseconds(2500))
                return nil
            }
            let first = await group.next() ?? nil
            group.cancelAll()
            return first
        }

        guard case .text(let rawText) = handshake else {
            task.cancel(with: .goingAway, reason: nil)
            return nil
        }
        switch WatchStreamServerEvent.decode(text: rawText) {
        case .ready:
            return (endpoint, URLSessionWatchStreamSocket(task: task))
        case .result, .partial, .cancelled:
            return (endpoint, URLSessionWatchStreamSocket(task: task, preloadedMessage: .text(rawText)))
        default:
            task.cancel(with: .goingAway, reason: nil)
            return nil
        }
    }

    func ping(host: String, port: Int, pairingInput: String, watchClientID: String) async throws -> MacPingInfo {
        let endpoint = MacEndpoint(host: host, port: port)
        guard endpoint.isValid else {
            throw MacClientError.notConfigured
        }
        guard let token = PairingAuth.deriveBearerToken(from: pairingInput) else {
            throw MacClientError.invalidToken
        }
        let result = await probeClient.verifyAndPing(
            endpoint: endpoint,
            computeToken: token,
            deviceID: watchClientID,
            timeout: 2.5
        )
        switch result {
        case .success(let (info, _)):
            return info
        case .failure(let error):
            throw error
        }
    }

    /// Fire-and-forget Mac desktop capsule notification (<= 2s total timeout, never throws).
    /// Silently ignores 404 or network errors for backward compatibility with older Mac builds.
    func notifyWatchState(
        endpoints: [MacEndpoint],
        computeToken: String,
        watchClientID: String,
        state: String,
        sessionID: String,
        verifiedEndpoint: MacEndpoint? = nil
    ) async {
        let normalizedToken = computeToken.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard PairingAuth.isValidComputeToken(normalizedToken) else { return }

        let targetEndpoint: MacEndpoint?
        if let verifiedEndpoint, verifiedEndpoint.isValid {
            targetEndpoint = verifiedEndpoint
        } else {
            let validEndpoints = endpoints.filter(\.isValid)
            guard !validEndpoints.isEmpty else { return }
            targetEndpoint = await firstVerifiedEndpoint(
                from: validEndpoints,
                computeToken: normalizedToken,
                timeout: 0.8
            )
        }
        guard let endpoint = targetEndpoint,
              let url = PairingAuth.buildURL(
                  host: endpoint.host,
                  port: endpoint.port,
                  path: "/api/compute/watch-state"
              ) else {
            return
        }

        struct WatchStateBody: Encodable {
            let state: String
            let deviceName: String
            let sessionId: String
        }
        guard let body = try? JSONEncoder().encode(
            WatchStateBody(state: state, deviceName: "Apple Watch", sessionId: sessionID)
        ) else {
            return
        }

        var request = URLRequest(url: url, timeoutInterval: 1.0)
        request.httpMethod = "POST"
        request.setValue("Bearer \(normalizedToken)", forHTTPHeaderField: "Authorization")
        request.setValue(watchClientID, forHTTPHeaderField: "X-Mypeless-Device-ID")
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.httpBody = body

        _ = try? await notifySession.data(for: request)
    }

    func dictateAndInject(
        endpoints: [MacEndpoint],
        computeToken: String,
        watchClientID: String,
        sessionID: String,
        pcmData: Data
    ) async throws -> WatchDictateOutcome {
        guard !pcmData.isEmpty else {
            throw MacClientError.noSpeech
        }
        let validEndpoints = endpoints.filter(\.isValid)
        guard !validEndpoints.isEmpty else {
            throw MacClientError.notConfigured
        }
        let normalizedToken = computeToken.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard PairingAuth.isValidComputeToken(normalizedToken) else {
            throw MacClientError.invalidToken
        }

        // Security invariant: only send Authorization Bearer / audio after /api/compute/route passes.
        guard let verifiedEndpoint = await firstVerifiedEndpoint(
            from: validEndpoints,
            computeToken: normalizedToken,
            timeout: DeviceProbeClient.defaultTimeout
        ) else {
            throw MacClientError.unreachable
        }

        var queryItems: [URLQueryItem] = [
            URLQueryItem(name: "format", value: "pcm16"),
            URLQueryItem(name: "inject", value: "1"),
            URLQueryItem(name: "deviceName", value: "Apple Watch"),
            URLQueryItem(name: "appName", value: "Mypeless Watch"),
        ]
        if !sessionID.isEmpty {
            queryItems.append(URLQueryItem(name: "sessionId", value: sessionID))
        }

        guard let url = PairingAuth.buildURL(
            host: verifiedEndpoint.host,
            port: verifiedEndpoint.port,
            path: "/api/compute/dictate",
            queryItems: queryItems
        ) else {
            throw MacClientError.unreachable
        }

        var request = URLRequest(url: url, timeoutInterval: 25)
        request.httpMethod = "POST"
        request.setValue("Bearer \(normalizedToken)", forHTTPHeaderField: "Authorization")
        request.setValue(watchClientID, forHTTPHeaderField: "X-Mypeless-Device-ID")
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
        struct ResponsePayload: Decodable {
            let ok: Bool?
            let error: String?
            let injected: Bool?
            let copied: Bool?
            let finalText: String?
        }
        let payload = try? JSONDecoder().decode(ResponsePayload.self, from: data)
        switch http.statusCode {
        case 200:
            guard payload?.ok == true else {
                throw MacClientError.injectFailed
            }
            let copied = payload?.copied ?? false
            let injected = payload?.injected ?? !copied
            let finalText = payload?.finalText?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return WatchDictateOutcome(
                endpoint: verifiedEndpoint,
                finalText: finalText,
                injected: injected,
                copied: copied
            )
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

    private func firstVerifiedEndpoint(
        from endpoints: [MacEndpoint],
        computeToken: String,
        timeout: TimeInterval
    ) async -> MacEndpoint? {
        if endpoints.count == 1, let only = endpoints.first {
            let ok = await probeClient.verifyRoute(
                endpoint: only,
                computeToken: computeToken,
                timeout: timeout
            )
            return ok ? only : nil
        }
        return await withTaskGroup(of: MacEndpoint?.self) { group in
            for endpoint in endpoints {
                group.addTask {
                    let ok = await probeClient.verifyRoute(
                        endpoint: endpoint,
                        computeToken: computeToken,
                        timeout: timeout
                    )
                    return ok ? endpoint : nil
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
