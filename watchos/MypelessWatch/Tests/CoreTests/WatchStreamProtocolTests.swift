import Foundation
import Testing
@testable import MypelessWatchCore

private enum MockSocketError: Error {
    case closed
    case sendFailed
}

private actor MockWatchStreamSocket: WatchStreamSocket {
    private(set) var sent: [WatchStreamSocketMessage] = []
    private(set) var isClosed = false
    var failSendAfter: Int?
    private var incomingQueue: [Result<WatchStreamSocketMessage, Error>] = []
    private var receiveWaiters: [CheckedContinuation<WatchStreamSocketMessage, Error>] = []

    func setFailSendAfter(_ count: Int?) {
        self.failSendAfter = count
    }

    func enqueueIncoming(_ result: Result<WatchStreamSocketMessage, Error>) {
        if !receiveWaiters.isEmpty {
            let waiter = receiveWaiters.removeFirst()
            switch result {
            case .success(let msg):
                waiter.resume(returning: msg)
            case .failure(let err):
                waiter.resume(throwing: err)
            }
            return
        }
        incomingQueue.append(result)
    }

    func send(_ message: WatchStreamSocketMessage) async throws {
        if let limit = failSendAfter, sent.count >= limit {
            throw MockSocketError.sendFailed
        }
        sent.append(message)
    }

    func receive() async throws -> WatchStreamSocketMessage {
        if !incomingQueue.isEmpty {
            let next = incomingQueue.removeFirst()
            return try next.get()
        }
        if isClosed {
            throw MockSocketError.closed
        }
        return try await withCheckedThrowingContinuation { continuation in
            receiveWaiters.append(continuation)
        }
    }

    func close() async {
        isClosed = true
        let waiters = receiveWaiters
        receiveWaiters.removeAll()
        for waiter in waiters {
            waiter.resume(throwing: MockSocketError.closed)
        }
    }

    func snapshotSent() -> [WatchStreamSocketMessage] {
        sent
    }
}

private final class AtomicFlag: @unchecked Sendable {
    private let lock = NSLock()
    private var value = false

    func set() {
        lock.withLock { value = true }
    }

    func get() -> Bool {
        lock.withLock { value }
    }
}

private final class PartialCollector: @unchecked Sendable {
    private let lock = NSLock()
    private var items: [String] = []

    func append(_ text: String) {
        lock.withLock { items.append(text) }
    }

    func snapshot() -> [String] {
        lock.withLock { items }
    }
}

@Suite("WatchStreamProtocol")
struct WatchStreamProtocolTests {
    @Test("构造 watch-stream WebSocket URL 包含 sessionId 与音频参数")
    func buildWebSocketURL() {
        let ep = MacEndpoint(host: "192.168.1.15", port: 19421)
        let url = WatchStreamProtocol.buildWebSocketURL(endpoint: ep, sessionID: "sess-123")
        #expect(url != nil)
        #expect(url?.scheme == "ws")
        #expect(url?.host == "192.168.1.15")
        #expect(url?.port == 19421)
        #expect(url?.path == "/api/compute/watch-stream")

        let comps = URLComponents(url: url!, resolvingAgainstBaseURL: false)
        let query = Dictionary(uniqueKeysWithValues: (comps?.queryItems ?? []).map { ($0.name, $0.value ?? "") })
        #expect(query["sessionId"] == "sess-123")
        #expect(query["sampleRate"] == "16000")
        #expect(query["channels"] == "1")
        #expect(query["deviceName"] == "Apple Watch")
        #expect(query["appName"] == "Mypeless Watch")
    }

    @Test("WatchPCMChunker 按 120ms 切分并 flush 尾包")
    func pcmChunkerSlicesAndFlushes() {
        var chunker = WatchPCMChunker(frameSamples: 1920)
        let firstHalf = [Int16](repeating: 1000, count: 1000)
        #expect(chunker.append(firstHalf).isEmpty)

        let secondPart = [Int16](repeating: 2000, count: 1500)
        let chunks = chunker.append(secondPart)
        #expect(chunks.count == 1)
        #expect(chunks[0].count == 1920 * 2)

        let trailing = chunker.flush()
        #expect(trailing?.count == 580 * 2)
        #expect(chunker.flush() == nil)
    }

    @Test("流式控制与服务端事件 JSON 编解码正确")
    func codecRoundTrip() {
        #expect(WatchStreamClientMessage.stop.encodeText() == #"{"type":"stop"}"#)
        #expect(WatchStreamClientMessage.cancel.encodeText() == #"{"type":"cancel"}"#)
        #expect(WatchStreamClientMessage.ping.encodeText() == #"{"type":"ping"}"#)

        #expect(WatchStreamServerEvent.decode(text: #"{"type":"ready","sessionId":"s1"}"#) == .ready(sessionID: "s1"))
        #expect(WatchStreamServerEvent.decode(text: #"{"type":"partial","text":"实时字幕"}"#) == .partial(text: "实时字幕"))
        #expect(WatchStreamServerEvent.decode(text: #"{"type":"cancelled"}"#) == .cancelled)
        #expect(WatchStreamServerEvent.decode(text: #"{"type":"pong"}"#) == .pong)

        let resultJSON = #"{"type":"result","ok":true,"injected":false,"copied":true,"finalText":"已复制文本","rawText":"原始","elapsedMs":321}"#
        if case .result(let payload) = WatchStreamServerEvent.decode(text: resultJSON) {
            #expect(payload.ok == true)
            #expect(payload.injected == false)
            #expect(payload.copied == true)
            #expect(payload.finalText == "已复制文本")
            #expect(payload.rawText == "原始")
        } else {
            Issue.record("expected decoded result event")
        }

        let errJSON = #"{"type":"result","ok":false,"error":"permission_required"}"#
        if case .result(let payload) = WatchStreamServerEvent.decode(text: errJSON) {
            #expect(payload.mapClientError() == .permissionRequired)
        } else {
            Issue.record("expected decoded error result")
        }
    }

    @Test("流式主链路：连接前预缓冲保序发送、接收实时 partial、stop 后返回最终结果")
    func liveStreamHappyPathWithPreConnectQueue() async {
        let ep = MacEndpoint(host: "192.168.1.9", port: 19421)
        let socket = MockWatchStreamSocket()
        let partials = PartialCollector()
        let fallbackTriggered = AtomicFlag()

        let session = WatchLiveStreamSession(
            sessionID: "sess-live-1",
            connector: {
                try? await Task.sleep(for: .milliseconds(30))
                return (ep, socket)
            },
            onPartial: { text in
                partials.append(text)
            },
            onFallbackActivated: {
                fallbackTriggered.set()
            }
        )

        let frame1 = Data([0x01, 0x02, 0x03, 0x04])
        let frame2 = Data([0x05, 0x06, 0x07, 0x08])
        let trailing = Data([0x09, 0x0A])

        // Push frame1 before WebSocket handshake finishes.
        await session.pushPCM(frame1)
        try? await Task.sleep(for: .milliseconds(60))
        await session.pushPCM(frame2)

        await socket.enqueueIncoming(.success(.text(#"{"type":"partial","text":"今天天气"}"#)))
        await socket.enqueueIncoming(.success(.text(#"{"type":"partial","text":"今天天气真好"}"#)))
        try? await Task.sleep(for: .milliseconds(30))

        let finishTask = Task {
            await session.finish(trailingPCM: trailing, timeoutSeconds: 2.0)
        }
        try? await Task.sleep(for: .milliseconds(30))
        await socket.enqueueIncoming(.success(.text(#"{"type":"result","ok":true,"injected":true,"copied":false,"finalText":"今天天气真好。","rawText":"今天天气真好"}"#)))

        let result = await finishTask.value
        #expect(!fallbackTriggered.get())
        #expect(partials.snapshot() == ["今天天气", "今天天气真好"])
        #expect(result == .completed(WatchStreamOutcome(
            endpoint: ep,
            finalText: "今天天气真好。",
            rawText: "今天天气真好",
            injected: true,
            copied: false
        )))

        let sent = await socket.snapshotSent()
        #expect(sent == [
            .binary(frame1),
            .binary(frame2),
            .binary(trailing),
            .text(#"{"type":"stop"}"#),
        ])
    }

    @Test("旧版 Mac 握手失败时激活兼容降级且 finish 返回 fallbackRequired")
    func legacyMacHandshakeFailureFallsBackCleanly() async {
        let fallbackTriggered = AtomicFlag()
        let session = WatchLiveStreamSession(
            sessionID: "sess-legacy",
            connector: { nil },
            onFallbackActivated: { fallbackTriggered.set() }
        )

        await session.pushPCM(Data([0x10, 0x20]))
        try? await Task.sleep(for: .milliseconds(30))
        #expect(fallbackTriggered.get())
        #expect(await session.isDegraded)

        let finishResult = await session.finish(timeoutSeconds: 1.0)
        #expect(finishResult == .fallbackRequired)
    }

    @Test("录音中途断流自动降级，停录时返回 fallbackRequired 不丢音频")
    func midStreamDisconnectFallsBackWithoutLosingAudio() async {
        let ep = MacEndpoint(host: "192.168.1.9", port: 19421)
        let socket = MockWatchStreamSocket()
        await socket.setFailSendAfter(1)
        let fallbackTriggered = AtomicFlag()

        let session = WatchLiveStreamSession(
            sessionID: "sess-mid-drop",
            connector: { (ep, socket) },
            onFallbackActivated: { fallbackTriggered.set() }
        )
        try? await Task.sleep(for: .milliseconds(30))

        await session.pushPCM(Data([0x01, 0x02]))
        await session.pushPCM(Data([0x03, 0x04])) // triggers sendFailed
        try? await Task.sleep(for: .milliseconds(30))

        #expect(fallbackTriggered.get())
        #expect(await session.isDegraded)
        let result = await session.finish(timeoutSeconds: 1.0)
        #expect(result == .fallbackRequired)
    }

    @Test("发送 stop 后未收到 result 即断流返回 fallbackRequired（供同 sessionId 去重兜底）")
    func postStopDisconnectReturnsFallbackRequired() async {
        let ep = MacEndpoint(host: "192.168.1.9", port: 19421)
        let socket = MockWatchStreamSocket()

        let session = WatchLiveStreamSession(
            sessionID: "sess-post-stop-drop",
            connector: { (ep, socket) }
        )
        try? await Task.sleep(for: .milliseconds(30))
        await session.pushPCM(Data([0x01, 0x02]))

        let finishTask = Task {
            await session.finish(timeoutSeconds: 2.0)
        }
        try? await Task.sleep(for: .milliseconds(30))
        await socket.enqueueIncoming(.failure(MockSocketError.closed))

        let result = await finishTask.value
        #expect(result == .fallbackRequired)
    }

    @Test("客户端 cancel 发送 cancel 帧且不触发降级；服务端取消回调正常通知")
    func clientAndServerCancel() async {
        let ep = MacEndpoint(host: "192.168.1.9", port: 19421)
        let socket1 = MockWatchStreamSocket()
        let fallback1 = AtomicFlag()
        let session1 = WatchLiveStreamSession(
            sessionID: "sess-cancel-client",
            connector: { (ep, socket1) },
            onFallbackActivated: { fallback1.set() }
        )
        try? await Task.sleep(for: .milliseconds(30))
        await session1.cancel()
        #expect(!fallback1.get())
        let sent1 = await socket1.snapshotSent()
        #expect(sent1.last == .text(#"{"type":"cancel"}"#))
        #expect(await session1.finish() == .cancelled)

        let socket2 = MockWatchStreamSocket()
        let serverCancelled = AtomicFlag()
        let session2 = WatchLiveStreamSession(
            sessionID: "sess-cancel-server",
            connector: { (ep, socket2) },
            onServerCancelled: { serverCancelled.set() }
        )
        try? await Task.sleep(for: .milliseconds(30))
        await socket2.enqueueIncoming(.success(.text(#"{"type":"cancelled"}"#)))
        try? await Task.sleep(for: .milliseconds(30))
        #expect(serverCancelled.get())
        #expect(await session2.finish() == .cancelled)
    }

    @Test("服务端明确返回 no_speech / remote_disabled 等错误时不走无意义 HTTP 重试")
    func serverDefinitiveErrorsDoNotFallback() async {
        let ep = MacEndpoint(host: "192.168.1.9", port: 19421)
        let socket = MockWatchStreamSocket()
        let session = WatchLiveStreamSession(
            sessionID: "sess-no-speech",
            connector: { (ep, socket) }
        )
        try? await Task.sleep(for: .milliseconds(30))
        let finishTask = Task {
            await session.finish(timeoutSeconds: 2.0)
        }
        try? await Task.sleep(for: .milliseconds(30))
        await socket.enqueueIncoming(.success(.text(#"{"type":"result","ok":false,"error":"no_speech"}"#)))
        #expect(await finishTask.value == .failed(.noSpeech))
    }
}
