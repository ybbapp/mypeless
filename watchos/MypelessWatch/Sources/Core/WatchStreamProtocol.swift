import Foundation

public enum WatchStreamProtocol {
    public static let path = "/api/compute/watch-stream"
    public static let defaultSampleRate = 16_000
    public static let defaultChannels = 1
    /// ~120ms per binary frame at 16kHz mono (1920 Int16 samples = 3840 bytes).
    public static let defaultChunkSamples = 1_920

    public static func buildWebSocketURL(
        endpoint: MacEndpoint,
        sessionID: String,
        sampleRate: Int = defaultSampleRate,
        channels: Int = defaultChannels,
        deviceName: String = "Apple Watch",
        appName: String = "Mypeless Watch"
    ) -> URL? {
        let host = PairingAuth.cleanHost(endpoint.host)
        guard !host.isEmpty, (1...65535).contains(endpoint.port) else { return nil }
        var components = URLComponents()
        components.scheme = "ws"
        components.host = host
        components.port = endpoint.port
        components.path = path
        var queryItems: [URLQueryItem] = []
        if !sessionID.isEmpty {
            queryItems.append(URLQueryItem(name: "sessionId", value: sessionID))
        }
        queryItems.append(URLQueryItem(name: "sampleRate", value: String(sampleRate)))
        queryItems.append(URLQueryItem(name: "channels", value: String(channels)))
        queryItems.append(URLQueryItem(name: "deviceName", value: deviceName))
        queryItems.append(URLQueryItem(name: "appName", value: appName))
        components.queryItems = queryItems
        return components.url
    }
}

/// Accumulates Int16 mono PCM samples into fixed-duration little-endian chunks (~120ms).
public struct WatchPCMChunker: Sendable {
    public let frameSamples: Int
    private var pending: [Int16] = []

    public init(frameSamples: Int = WatchStreamProtocol.defaultChunkSamples) {
        self.frameSamples = max(160, frameSamples)
    }

    public mutating func append(_ samples: [Int16]) -> [Data] {
        guard !samples.isEmpty else { return [] }
        pending.append(contentsOf: samples)
        var chunks: [Data] = []
        while pending.count >= frameSamples {
            let slice = Array(pending.prefix(frameSamples))
            pending.removeFirst(frameSamples)
            chunks.append(AudioPCM.encodeLittleEndian(slice))
        }
        return chunks
    }

    public mutating func flush() -> Data? {
        guard !pending.isEmpty else { return nil }
        let trailing = pending
        pending.removeAll(keepingCapacity: false)
        return AudioPCM.encodeLittleEndian(trailing)
    }

    public mutating func reset() {
        pending.removeAll(keepingCapacity: false)
    }
}

public enum WatchStreamClientMessage: Equatable, Sendable {
    case stop
    case cancel
    case ping

    public func encodeText() -> String {
        switch self {
        case .stop:
            return #"{"type":"stop"}"#
        case .cancel:
            return #"{"type":"cancel"}"#
        case .ping:
            return #"{"type":"ping"}"#
        }
    }
}

public struct WatchStreamResultPayload: Equatable, Sendable, Decodable {
    public let ok: Bool
    public let injected: Bool
    public let copied: Bool
    public let finalText: String
    public let rawText: String
    public let polishedText: String
    public let error: String?
    public let elapsedMs: Int64?

    public init(
        ok: Bool,
        injected: Bool = false,
        copied: Bool = false,
        finalText: String = "",
        rawText: String = "",
        polishedText: String = "",
        error: String? = nil,
        elapsedMs: Int64? = nil
    ) {
        self.ok = ok
        self.injected = injected
        self.copied = copied
        self.finalText = finalText
        self.rawText = rawText
        self.polishedText = polishedText
        self.error = error
        self.elapsedMs = elapsedMs
    }

    private enum CodingKeys: String, CodingKey {
        case ok, injected, copied, finalText, rawText, polishedText, error, elapsedMs
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.ok = try c.decodeIfPresent(Bool.self, forKey: .ok) ?? false
        self.injected = try c.decodeIfPresent(Bool.self, forKey: .injected) ?? false
        self.copied = try c.decodeIfPresent(Bool.self, forKey: .copied) ?? false
        self.finalText = try c.decodeIfPresent(String.self, forKey: .finalText) ?? ""
        self.rawText = try c.decodeIfPresent(String.self, forKey: .rawText) ?? ""
        self.polishedText = try c.decodeIfPresent(String.self, forKey: .polishedText) ?? ""
        self.error = try c.decodeIfPresent(String.self, forKey: .error)
        self.elapsedMs = try c.decodeIfPresent(Int64.self, forKey: .elapsedMs)
    }

    public func mapClientError() -> MacClientError {
        switch error {
        case "no_speech":
            return .noSpeech
        case "remote_disabled":
            return .remoteDisabled
        case "permission_required":
            return .permissionRequired
        case "unauthorized":
            return .unauthorized
        case "forbidden":
            return .forbidden
        case "inject_failed", "inject_unavailable":
            return .injectFailed
        default:
            return .unreachable
        }
    }
}

public enum WatchStreamServerEvent: Equatable, Sendable {
    case ready(sessionID: String)
    case partial(text: String)
    case cancelled
    case pong
    case result(WatchStreamResultPayload)
    case unknown

    private struct Envelope: Decodable {
        let type: String?
        let sessionId: String?
        let text: String?
    }

    public static func decode(text: String) -> WatchStreamServerEvent {
        guard let data = text.data(using: .utf8),
              let env = try? JSONDecoder().decode(Envelope.self, from: data),
              let type = env.type else {
            return .unknown
        }
        switch type {
        case "ready":
            return .ready(sessionID: env.sessionId ?? "")
        case "partial":
            return .partial(text: env.text ?? "")
        case "cancelled":
            return .cancelled
        case "pong":
            return .pong
        case "result":
            if let payload = try? JSONDecoder().decode(WatchStreamResultPayload.self, from: data) {
                return .result(payload)
            }
            return .unknown
        default:
            return .unknown
        }
    }
}

public struct WatchStreamOutcome: Equatable, Sendable {
    public let endpoint: MacEndpoint
    public let finalText: String
    public let rawText: String
    public let injected: Bool
    public let copied: Bool

    public init(
        endpoint: MacEndpoint,
        finalText: String,
        rawText: String = "",
        injected: Bool,
        copied: Bool
    ) {
        self.endpoint = endpoint
        self.finalText = finalText
        self.rawText = rawText
        self.injected = injected
        self.copied = copied
    }
}

public enum WatchStreamFinishResult: Equatable, Sendable {
    case completed(WatchStreamOutcome)
    case failed(MacClientError)
    case cancelled
    /// Transport could not connect or dropped before receiving a definitive result;
    /// caller should fall back to HTTP POST /api/compute/dictate?inject=1 with the same sessionID.
    case fallbackRequired
}

public enum WatchStreamSocketMessage: Equatable, Sendable {
    case binary(Data)
    case text(String)
}

public protocol WatchStreamSocket: Sendable {
    func send(_ message: WatchStreamSocketMessage) async throws
    func receive() async throws -> WatchStreamSocketMessage
    func close() async
}

/// Manages one Apple Watch live PCM streaming session with strict FIFO framing,
/// pre-connect chunk buffering, real-time partial forwarding, and automatic
/// degradation to HTTP fallback when the WebSocket is unavailable or drops.
public actor WatchLiveStreamSession {
    public typealias Connector = @Sendable () async -> (MacEndpoint, any WatchStreamSocket)?

    private enum State {
        case connecting
        case streaming
        case stopping
        case degraded
        case finished(WatchStreamFinishResult)
    }

    public let sessionID: String
    private static let maxPendingChunks = 64

    private let onPartial: (@Sendable (String) -> Void)?
    private let onFallbackActivated: (@Sendable () -> Void)?
    private let onServerCancelled: (@Sendable () -> Void)?

    private var state: State = .connecting
    private var endpoint: MacEndpoint?
    private var socket: (any WatchStreamSocket)?
    private var pendingPCM: [Data] = []
    private var sendQueue: [WatchStreamSocketMessage] = []
    private var isDraining = false
    private var fallbackNotified = false
    private var finishWaiters: [CheckedContinuation<WatchStreamFinishResult, Never>] = []
    private var connectTask: Task<Void, Never>?
    private var receiveTask: Task<Void, Never>?
    private var finishTimeoutTask: Task<Void, Never>?

    public init(
        sessionID: String,
        connector: @escaping Connector,
        onPartial: (@Sendable (String) -> Void)? = nil,
        onFallbackActivated: (@Sendable () -> Void)? = nil,
        onServerCancelled: (@Sendable () -> Void)? = nil
    ) {
        self.sessionID = sessionID
        self.onPartial = onPartial
        self.onFallbackActivated = onFallbackActivated
        self.onServerCancelled = onServerCancelled
        self.connectTask = nil
        Task { [weak self] in
            await self?.beginConnect(connector: connector)
        }
    }

    public var isDegraded: Bool {
        if case .degraded = state { return true }
        if case .finished(.fallbackRequired) = state { return true }
        return false
    }

    private func beginConnect(connector: @escaping Connector) {
        guard connectTask == nil else { return }
        switch state {
        case .connecting, .stopping:
            break
        case .streaming, .degraded, .finished:
            return
        }
        connectTask = Task { [weak self] in
            let connected = await connector()
            await self?.handleConnected(connected)
        }
    }

    private func handleConnected(_ connected: (MacEndpoint, any WatchStreamSocket)?) async {
        connectTask = nil
        guard let (ep, sock) = connected else {
            await markDegraded()
            return
        }
        switch state {
        case .connecting:
            self.endpoint = ep
            self.socket = sock
            self.state = .streaming
            let queued = self.pendingPCM
            self.pendingPCM.removeAll(keepingCapacity: false)
            for chunk in queued {
                self.sendQueue.append(.binary(chunk))
            }
            startReceiveLoop(socket: sock)
            await drainSendQueue()

        case .stopping:
            // User finished speaking while handshake was still in flight: flush buffered audio + stop.
            self.endpoint = ep
            self.socket = sock
            let queued = self.pendingPCM
            self.pendingPCM.removeAll(keepingCapacity: false)
            for chunk in queued {
                self.sendQueue.append(.binary(chunk))
            }
            self.sendQueue.append(.text(WatchStreamClientMessage.stop.encodeText()))
            startReceiveLoop(socket: sock)
            await drainSendQueue()

        case .degraded, .finished:
            await sock.close()

        case .streaming:
            await sock.close()
        }
    }

    public func pushPCM(_ chunk: Data) async {
        guard !chunk.isEmpty else { return }
        switch state {
        case .connecting:
            if pendingPCM.count < Self.maxPendingChunks {
                pendingPCM.append(chunk)
            }
        case .streaming:
            sendQueue.append(.binary(chunk))
            await drainSendQueue()
        case .stopping, .degraded, .finished:
            break
        }
    }

    public func finish(trailingPCM: Data? = nil, timeoutSeconds: TimeInterval = 25) async -> WatchStreamFinishResult {
        if let trailingPCM, !trailingPCM.isEmpty {
            await pushPCM(trailingPCM)
        }
        switch state {
        case .finished(let result):
            return result
        case .degraded:
            let res = WatchStreamFinishResult.fallbackRequired
            complete(with: res)
            return res
        case .connecting:
            state = .stopping
            scheduleFinishTimeout(seconds: timeoutSeconds)
            return await withCheckedContinuation { continuation in
                finishWaiters.append(continuation)
            }
        case .streaming:
            state = .stopping
            sendQueue.append(.text(WatchStreamClientMessage.stop.encodeText()))
            scheduleFinishTimeout(seconds: timeoutSeconds)
            await drainSendQueue()
            if case .finished(let result) = state {
                return result
            }
            if case .degraded = state {
                let res = WatchStreamFinishResult.fallbackRequired
                complete(with: res)
                return res
            }
            return await withCheckedContinuation { continuation in
                finishWaiters.append(continuation)
            }
        case .stopping:
            return await withCheckedContinuation { continuation in
                finishWaiters.append(continuation)
            }
        }
    }

    public func cancel() async {
        switch state {
        case .finished:
            return
        case .streaming, .stopping:
            let sock = self.socket
            complete(with: .cancelled)
            if let sock {
                try? await sock.send(.text(WatchStreamClientMessage.cancel.encodeText()))
                await sock.close()
            }
        case .connecting, .degraded:
            let sock = self.socket
            complete(with: .cancelled)
            if let sock {
                await sock.close()
            }
        }
    }

    private func scheduleFinishTimeout(seconds: TimeInterval) {
        finishTimeoutTask?.cancel()
        let clamped = max(0.05, seconds)
        finishTimeoutTask = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(Int((clamped * 1000).rounded())))
            guard !Task.isCancelled else { return }
            await self?.handleFinishTimeout()
        }
    }

    private func handleFinishTimeout() async {
        if case .stopping = state {
            await markDegraded()
        }
    }

    private func drainSendQueue() async {
        guard !isDraining else { return }
        isDraining = true
        defer { isDraining = false }

        while !sendQueue.isEmpty {
            guard let sock = self.socket else { return }
            switch state {
            case .streaming, .stopping:
                break
            case .connecting, .degraded, .finished:
                sendQueue.removeAll(keepingCapacity: false)
                return
            }
            let message = sendQueue.removeFirst()
            do {
                try await sock.send(message)
            } catch {
                await markDegraded()
                return
            }
        }
    }

    private func startReceiveLoop(socket sock: any WatchStreamSocket) {
        receiveTask?.cancel()
        receiveTask = Task { [weak self] in
            while !Task.isCancelled {
                do {
                    let message = try await sock.receive()
                    await self?.handleServerMessage(message)
                } catch {
                    await self?.handleReceiveError()
                    return
                }
            }
        }
    }

    private func handleServerMessage(_ message: WatchStreamSocketMessage) async {
        guard case .text(let raw) = message else { return }
        let event = WatchStreamServerEvent.decode(text: raw)
        switch event {
        case .ready, .pong, .unknown:
            break
        case .partial(let text):
            let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty, case .streaming = state {
                onPartial?(trimmed)
            }
        case .cancelled:
            let wasListening: Bool
            if case .streaming = state {
                wasListening = true
            } else {
                wasListening = false
            }
            let sock = self.socket
            complete(with: .cancelled)
            if let sock {
                await sock.close()
            }
            if wasListening {
                onServerCancelled?()
            }
        case .result(let payload):
            let sock = self.socket
            let resolution: WatchStreamFinishResult
            if payload.ok, let ep = self.endpoint {
                let finalText = payload.finalText.trimmingCharacters(in: .whitespacesAndNewlines)
                let rawText = payload.rawText.trimmingCharacters(in: .whitespacesAndNewlines)
                let outcome = WatchStreamOutcome(
                    endpoint: ep,
                    finalText: finalText,
                    rawText: rawText,
                    injected: payload.injected || !payload.copied,
                    copied: payload.copied
                )
                resolution = .completed(outcome)
            } else if payload.error == "cancelled" {
                resolution = .cancelled
            } else {
                resolution = .failed(payload.mapClientError())
            }
            complete(with: resolution)
            if let sock {
                await sock.close()
            }
        }
    }

    private func handleReceiveError() async {
        switch state {
        case .finished:
            return
        case .connecting, .streaming, .stopping, .degraded:
            await markDegraded()
        }
    }

    private func markDegraded() async {
        switch state {
        case .finished:
            return
        case .stopping:
            let sock = self.socket
            complete(with: .fallbackRequired)
            if let sock {
                await sock.close()
            }
        case .connecting, .streaming, .degraded:
            let shouldNotify = !fallbackNotified
            fallbackNotified = true
            let sock = self.socket
            self.socket = nil
            self.pendingPCM.removeAll(keepingCapacity: false)
            self.sendQueue.removeAll(keepingCapacity: false)
            self.state = .degraded
            self.receiveTask?.cancel()
            self.receiveTask = nil
            if let sock {
                await sock.close()
            }
            if shouldNotify {
                onFallbackActivated?()
            }
        }
    }

    private func complete(with result: WatchStreamFinishResult) {
        if case .finished = state {
            return
        }
        state = .finished(result)
        socket = nil
        pendingPCM.removeAll(keepingCapacity: false)
        sendQueue.removeAll(keepingCapacity: false)
        connectTask?.cancel()
        connectTask = nil
        receiveTask?.cancel()
        receiveTask = nil
        finishTimeoutTask?.cancel()
        finishTimeoutTask = nil

        let waiters = finishWaiters
        finishWaiters.removeAll(keepingCapacity: false)
        for waiter in waiters {
            waiter.resume(returning: result)
        }
    }
}
