import AVFoundation
import CoreMedia
import Foundation
import Speech

struct Reply: Encodable {
    let status: String
    var language: String?
    var text: String?
}

struct DaemonRequest: Decodable {
    let id: Int64?
    let cmd: String
    let path: String?
    let pcm: String?
    let sampleRate: Double?
    let channels: Int?
    let language: String?
    let sessionId: String?
    let contextualStrings: [String]?
    let install: Bool?
}

struct DaemonResponse: Encodable {
    let id: Int64?
    let ok: Bool
    let status: String
    var language: String?
    var assetStatus: String?
    var text: String?
    var sessionId: String?
    var sampleRate: Double?
    var channels: Int?
    var latencyMs: Int64?
    var error: String?
}

struct DaemonEvent: Encodable {
    let event: String
    let sessionId: String
    var text: String?
    var segment: String?
    var language: String?
    var final: Bool?
    var rangeStartMs: Int64?
    var rangeEndMs: Int64?
    var error: String?
}

final class StdoutWriter: @unchecked Sendable {
    static let shared = StdoutWriter()
    private let lock = NSLock()
    private let encoder = JSONEncoder()
    private let handle = FileHandle.standardOutput

    func send<T: Encodable>(_ value: T) {
        lock.lock()
        defer { lock.unlock() }
        guard var data = try? encoder.encode(value) else { return }
        data.append(0x0A)
        try? handle.write(contentsOf: data)
    }
}

private func elapsedMs(since start: UInt64) -> Int64 {
    let now = DispatchTime.now().uptimeNanoseconds
    if now <= start { return 0 }
    return Int64((now - start) / 1_000_000)
}

private func cmTimeMs(_ time: CMTime) -> Int64? {
    guard time.isValid, time.isNumeric else { return nil }
    let seconds = CMTimeGetSeconds(time)
    guard seconds.isFinite else { return nil }
    return Int64((seconds * 1000.0).rounded())
}

private func normalizeLanguageTag(_ identifier: String) -> String {
    identifier.replacingOccurrences(of: "_", with: "-")
}

private func joinTranscriptSegments(_ lhs: String, _ rhs: String) -> String {
    let a = lhs.trimmingCharacters(in: .whitespacesAndNewlines)
    let b = rhs.trimmingCharacters(in: .whitespacesAndNewlines)
    if a.isEmpty { return b }
    if b.isEmpty { return a }
    if let last = a.unicodeScalars.last, let first = b.unicodeScalars.first {
        let isLatinOrDigit: (Unicode.Scalar) -> Bool = { s in
            (s.value >= 0x41 && s.value <= 0x5A) ||
            (s.value >= 0x61 && s.value <= 0x7A) ||
            (s.value >= 0x30 && s.value <= 0x39)
        }
        if isLatinOrDigit(last) && isLatinOrDigit(first) {
            return a + " " + b
        }
    }
    return a + b
}

private func isCanceledError(_ error: Error) -> Bool {
    if error is CancellationError { return true }
    let ns = error as NSError
    return ns.domain == NSCocoaErrorDomain && ns.code == NSUserCancelledError
}

// MARK: - PCM Decoding & Conversion

private enum AudioDecodeError: LocalizedError {
    case invalidBase64
    case invalidFormat
    case misalignedPCM
    case bufferAllocationFailed
    case converterCreationFailed
    case conversionFailed(String)

    var errorDescription: String? {
        switch self {
        case .invalidBase64: return "invalid base64 PCM payload"
        case .invalidFormat: return "invalid PCM sampleRate or channels"
        case .misalignedPCM: return "PCM byte length is not aligned to channel frame size"
        case .bufferAllocationFailed: return "failed to allocate AVAudioPCMBuffer"
        case .converterCreationFailed: return "failed to create AVAudioConverter"
        case .conversionFailed(let detail): return "audio conversion failed: \(detail)"
        }
    }
}

private func decodePCM16ToFloatBuffer(base64: String, sampleRate: Double, channels: Int) throws -> AVAudioPCMBuffer {
    guard sampleRate > 0, sampleRate.isFinite, channels >= 1, channels <= 8 else {
        throw AudioDecodeError.invalidFormat
    }
    guard let data = Data(base64Encoded: base64) else {
        throw AudioDecodeError.invalidBase64
    }
    let bytesPerFrame = channels * 2
    guard data.count % bytesPerFrame == 0 else {
        throw AudioDecodeError.misalignedPCM
    }
    let frameCount = data.count / bytesPerFrame
    guard let format = AVAudioFormat(
        commonFormat: .pcmFormatFloat32,
        sampleRate: sampleRate,
        channels: AVAudioChannelCount(channels),
        interleaved: false
    ) else {
        throw AudioDecodeError.invalidFormat
    }
    guard let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(max(frameCount, 1))) else {
        throw AudioDecodeError.bufferAllocationFailed
    }
    buffer.frameLength = AVAudioFrameCount(frameCount)
    if frameCount == 0 {
        return buffer
    }
    guard let floatData = buffer.floatChannelData else {
        throw AudioDecodeError.bufferAllocationFailed
    }
    data.withUnsafeBytes { raw in
        let samples = raw.bindMemory(to: Int16.self)
        let scale: Float = 1.0 / 32768.0
        for frame in 0..<frameCount {
            let base = frame * channels
            for ch in 0..<channels {
                floatData[ch][frame] = Float(Int16(littleEndian: samples[base + ch])) * scale
            }
        }
    }
    return buffer
}

private final class BufferConverter {
    private let sourceFormat: AVAudioFormat
    private let targetFormat: AVAudioFormat
    private let converter: AVAudioConverter?
    private let passthrough: Bool

    init(from sourceFormat: AVAudioFormat, to targetFormat: AVAudioFormat) throws {
        self.sourceFormat = sourceFormat
        self.targetFormat = targetFormat
        if sourceFormat.sampleRate == targetFormat.sampleRate &&
            sourceFormat.channelCount == targetFormat.channelCount &&
            sourceFormat.commonFormat == targetFormat.commonFormat &&
            sourceFormat.isInterleaved == targetFormat.isInterleaved {
            self.converter = nil
            self.passthrough = true
            return
        }
        guard let conv = AVAudioConverter(from: sourceFormat, to: targetFormat) else {
            throw AudioDecodeError.converterCreationFailed
        }
        self.converter = conv
        self.passthrough = false
    }

    func convert(_ input: AVAudioPCMBuffer, endOfStream: Bool = false) throws -> [AVAudioPCMBuffer] {
        if input.frameLength == 0 && !endOfStream {
            return []
        }
        if passthrough || converter == nil {
            return input.frameLength > 0 ? [input] : []
        }
        let conv = converter!
        let ratio = targetFormat.sampleRate / max(sourceFormat.sampleRate, 1.0)
        var outputs: [AVAudioPCMBuffer] = []
        var provided = false

        while true {
            let remainingFrames = provided ? 0 : Int(input.frameLength)
            let estCapacity = max(256, Int((Double(remainingFrames) * ratio).rounded(.up)) + 64)
            guard let outBuf = AVAudioPCMBuffer(pcmFormat: targetFormat, frameCapacity: AVAudioFrameCount(estCapacity)) else {
                throw AudioDecodeError.bufferAllocationFailed
            }
            var convError: NSError?
            let status = conv.convert(to: outBuf, error: &convError) { _, outStatus in
                if !provided && input.frameLength > 0 {
                    provided = true
                    outStatus.pointee = .haveData
                    return input
                }
                if endOfStream {
                    outStatus.pointee = .endOfStream
                } else {
                    outStatus.pointee = .noDataNow
                }
                return nil
            }
            if let convError {
                throw AudioDecodeError.conversionFailed(convError.localizedDescription)
            }
            if outBuf.frameLength > 0 {
                outputs.append(outBuf)
            }
            if status == .endOfStream || status == .inputRanDry || outBuf.frameLength == 0 {
                break
            }
        }
        return outputs
    }
}

// MARK: - Legacy CLI Mode

@available(macOS 26.0, *)
func recognizeCLI() async throws -> Reply {
    let args = CommandLine.arguments
    guard args.count >= 2 else { return Reply(status: "invalidArguments") }
    let probe = args[1] == "probe"
    guard probe || (args[1] == "transcribe" && args.count >= 4) else {
        return Reply(status: "invalidArguments")
    }
    let identifier = probe ? (args.count > 2 ? args[2] : "zh-CN") : args[3]
    let requested = identifier.isEmpty ? Locale.current : Locale(identifier: identifier)
    guard let locale = await DictationTranscriber.supportedLocale(equivalentTo: requested) else {
        return Reply(status: "unsupportedLocale")
    }
    let module = DictationTranscriber(locale: locale, preset: .longDictation)
    let status = await AssetInventory.status(forModules: [module])
    guard !probe, status == .installed || status == .supported || status == .downloading else {
        return Reply(status: String(describing: status), language: locale.identifier)
    }
    let file = try AVAudioFile(forReading: URL(fileURLWithPath: args[2]))
    let data = args.count > 4 ? Data(args[4].utf8) : FileHandle.standardInput.readDataToEndOfFile()
    let words = data.isEmpty ? [] : try JSONDecoder().decode([String].self, from: data)
    if status != .installed, let request = try await AssetInventory.assetInstallationRequest(supporting: [module]) {
        try await request.downloadAndInstall()
    }
    let analyzer = SpeechAnalyzer(modules: [module])
    let context = AnalysisContext()
    context.contextualStrings[.general] = Array(words.prefix(100))
    try await analyzer.setContext(context)
    let results = Task {
        var text = ""
        for try await result in module.results where result.isFinal {
            text += String(result.text.characters)
        }
        return text
    }
    defer { results.cancel() }
    _ = try await analyzer.analyzeSequence(from: file)
    try await analyzer.finalizeAndFinishThroughEndOfInput()
    return Reply(status: "ok", language: locale.identifier, text: try await results.value)
}

// MARK: - Daemon Streaming Session

@available(macOS 26.0, *)
private final class StreamTranscriptAccumulator: @unchecked Sendable {
    private let lock = NSLock()
    private var committed = ""
    private var volatile = ""

    func observe(segment: String, isFinal: Bool) -> String {
        lock.lock()
        defer { lock.unlock() }
        let trimmed = segment.trimmingCharacters(in: .whitespacesAndNewlines)
        if isFinal {
            if !trimmed.isEmpty {
                committed = joinTranscriptSegments(committed, trimmed)
            }
            volatile = ""
            return committed
        } else {
            volatile = trimmed
            return joinTranscriptSegments(committed, volatile)
        }
    }

    func finalText() -> String {
        lock.lock()
        defer { lock.unlock() }
        return committed.isEmpty ? volatile : joinTranscriptSegments(committed, volatile)
    }
}

@available(macOS 26.0, *)
private final class StreamingSession: @unchecked Sendable {
    let sessionId: String
    let language: String
    let targetFormat: AVAudioFormat
    private let analyzer: SpeechAnalyzer
    private let inputContinuation: AsyncStream<AnalyzerInput>.Continuation
    private let analyzerTask: Task<Void, Error>
    private let resultsTask: Task<Void, Error>
    private let transcript = StreamTranscriptAccumulator()

    private let stateLock = NSLock()
    private var converter: BufferConverter?
    private var converterKey = ""
    private var closed = false
    private var cancelled = false
    private var lastError: String?

    init(
        sessionId: String,
        locale: Locale,
        targetFormat: AVAudioFormat,
        contextualStrings: [String],
        writer: StdoutWriter
    ) async throws {
        self.sessionId = sessionId
        self.language = normalizeLanguageTag(locale.identifier)
        self.targetFormat = targetFormat

        let module = DictationTranscriber(
            locale: locale,
            contentHints: [],
            transcriptionOptions: [.punctuation],
            reportingOptions: [.volatileResults, .frequentFinalization],
            attributeOptions: [.audioTimeRange]
        )
        let analyzer = SpeechAnalyzer(modules: [module])
        self.analyzer = analyzer

        let context = AnalysisContext()
        if !contextualStrings.isEmpty {
            context.contextualStrings[.general] = Array(contextualStrings.prefix(100))
        }
        try await analyzer.setContext(context)
        try await analyzer.prepareToAnalyze(in: targetFormat)

        var capturedContinuation: AsyncStream<AnalyzerInput>.Continuation!
        let inputStream = AsyncStream<AnalyzerInput> { continuation in
            capturedContinuation = continuation
        }
        self.inputContinuation = capturedContinuation

        let languageTag = self.language
        let acc = self.transcript
        self.resultsTask = Task {
            for try await result in module.results {
                let segmentText = String(result.text.characters)
                let startMs = cmTimeMs(result.range.start)
                let endMs: Int64? = {
                    guard let s = startMs, let d = cmTimeMs(result.range.duration) else { return nil }
                    return s + max(0, d)
                }()
                let combined = acc.observe(segment: segmentText, isFinal: result.isFinal)
                if result.isFinal {
                    writer.send(DaemonEvent(
                        event: "final_segment",
                        sessionId: sessionId,
                        text: combined,
                        segment: segmentText.trimmingCharacters(in: .whitespacesAndNewlines),
                        language: languageTag,
                        final: true,
                        rangeStartMs: startMs,
                        rangeEndMs: endMs
                    ))
                } else {
                    writer.send(DaemonEvent(
                        event: "partial",
                        sessionId: sessionId,
                        text: combined,
                        segment: segmentText.trimmingCharacters(in: .whitespacesAndNewlines),
                        language: languageTag,
                        final: false,
                        rangeStartMs: startMs,
                        rangeEndMs: endMs
                    ))
                }
            }
        }

        self.analyzerTask = Task {
            _ = try await analyzer.analyzeSequence(inputStream)
        }
    }

    func pushPCM(base64: String, sampleRate: Double, channels: Int) throws {
        let source = try decodePCM16ToFloatBuffer(base64: base64, sampleRate: sampleRate, channels: channels)
        if source.frameLength == 0 { return }

        stateLock.lock()
        if closed || cancelled {
            stateLock.unlock()
            throw NSError(domain: "MypelessSpeechHelper", code: 1, userInfo: [NSLocalizedDescriptionKey: "stream session is closed"])
        }
        let key = "\(Int(sampleRate))x\(channels)"
        let conv: BufferConverter
        if let existing = converter, converterKey == key {
            conv = existing
        } else {
            let created = try BufferConverter(from: source.format, to: targetFormat)
            converter = created
            converterKey = key
            conv = created
        }
        let converted = try conv.convert(source, endOfStream: false)
        for buf in converted {
            inputContinuation.yield(AnalyzerInput(buffer: buf))
        }
        stateLock.unlock()
    }

    func finish() async throws -> String {
        let conv: BufferConverter? = {
            stateLock.lock()
            defer { stateLock.unlock() }
            if closed { return nil }
            closed = true
            return converter
        }()

        if let conv, let empty = AVAudioPCMBuffer(pcmFormat: targetFormat, frameCapacity: 1) {
            empty.frameLength = 0
            if let drained = try? conv.convert(empty, endOfStream: true) {
                for buf in drained {
                    inputContinuation.yield(AnalyzerInput(buffer: buf))
                }
            }
        }

        inputContinuation.finish()
        do {
            try await analyzerTask.value
            try await analyzer.finalizeAndFinishThroughEndOfInput()
            try await resultsTask.value
        } catch {
            if !isCanceledError(error) {
                let wasCancelled: Bool = stateLock.withLock {
                    lastError = error.localizedDescription
                    return cancelled
                }
                if !wasCancelled {
                    throw error
                }
            }
        }
        return transcript.finalText()
    }

    func cancel() async {
        let alreadyCancelled: Bool = {
            stateLock.lock()
            defer { stateLock.unlock() }
            closed = true
            if cancelled { return true }
            cancelled = true
            return false
        }()
        if alreadyCancelled { return }
        inputContinuation.finish()
        analyzerTask.cancel()
        resultsTask.cancel()
        await analyzer.cancelAndFinishNow()
    }
}

// MARK: - Daemon Engine

@available(macOS 26.0, *)
private struct ResolvedLocaleEntry {
    let locale: Locale
    let normalizedLanguage: String
    let targetFormat: AVAudioFormat?
    var assetStatus: String
}

@available(macOS 26.0, *)
private actor DaemonState {
    private var localeCache: [String: ResolvedLocaleEntry] = [:]
    private var activeSession: StreamingSession?
    private var finishingSessions: [String: StreamingSession] = [:]
    private var lastWarmLanguage: String?

    func resolveLocale(identifier: String, allowInstall: Bool) async throws -> ResolvedLocaleEntry {
        let cacheKey = identifier.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if let cached = localeCache[cacheKey], cached.assetStatus == "installed" {
            return cached
        }
        let requested = cacheKey.isEmpty ? Locale.current : Locale(identifier: identifier)
        guard let locale = await DictationTranscriber.supportedLocale(equivalentTo: requested) else {
            throw NSError(domain: "MypelessSpeechHelper", code: 2, userInfo: [NSLocalizedDescriptionKey: "unsupportedLocale"])
        }
        let probeModule = DictationTranscriber(locale: locale, preset: .longDictation)
        let status = await AssetInventory.status(forModules: [probeModule])
        let statusName = String(describing: status)

        if status != .installed {
            guard allowInstall, status == .supported || status == .downloading else {
                throw NSError(domain: "MypelessSpeechHelper", code: 3, userInfo: [NSLocalizedDescriptionKey: statusName])
            }
            if let request = try await AssetInventory.assetInstallationRequest(supporting: [probeModule]) {
                try await request.downloadAndInstall()
            }
        }
        _ = try? await AssetInventory.reserve(locale: locale)
        let finalStatus = String(describing: await AssetInventory.status(forModules: [probeModule]))
        let bestFormat = await SpeechAnalyzer.bestAvailableAudioFormat(compatibleWith: [probeModule])
        let entry = ResolvedLocaleEntry(
            locale: locale,
            normalizedLanguage: normalizeLanguageTag(locale.identifier),
            targetFormat: bestFormat,
            assetStatus: finalStatus
        )
        localeCache[cacheKey] = entry
        localeCache[locale.identifier.lowercased()] = entry
        lastWarmLanguage = entry.normalizedLanguage
        return entry
    }

    func setActiveSession(_ session: StreamingSession?) -> StreamingSession? {
        let prev = activeSession
        activeSession = session
        return prev
    }

    func getActiveSession(matching sessionId: String?) -> StreamingSession? {
        guard let active = activeSession else { return nil }
        if let sessionId, !sessionId.isEmpty, active.sessionId != sessionId {
            return nil
        }
        return active
    }

    func takeActiveSession(matching sessionId: String?) -> StreamingSession? {
        guard let active = activeSession else { return nil }
        if let sessionId, !sessionId.isEmpty, active.sessionId != sessionId {
            return nil
        }
        activeSession = nil
        return active
    }

    func markFinishing(_ session: StreamingSession) {
        finishingSessions[session.sessionId] = session
    }

    func clearFinishing(sessionId: String) {
        finishingSessions.removeValue(forKey: sessionId)
    }

    func takeSessionForCancel(matching sessionId: String?) -> [StreamingSession] {
        var sessions: [StreamingSession] = []
        if let active = takeActiveSession(matching: sessionId) {
            sessions.append(active)
        }
        if let sessionId, !sessionId.isEmpty {
            if let finishing = finishingSessions.removeValue(forKey: sessionId) {
                sessions.append(finishing)
            }
        } else {
            sessions.append(contentsOf: finishingSessions.values)
            finishingSessions.removeAll()
        }
        return sessions
    }

    func defaultLanguage() -> String {
        lastWarmLanguage ?? ""
    }
}

@available(macOS 26.0, *)
private func runWarmup(state: DaemonState, req: DaemonRequest) async -> DaemonResponse {
    let started = DispatchTime.now().uptimeNanoseconds
    do {
        let lang = (req.language?.isEmpty == false) ? req.language! : await state.defaultLanguage()
        let entry = try await state.resolveLocale(identifier: lang, allowInstall: req.install ?? true)
        let module = DictationTranscriber(locale: entry.locale, preset: .longDictation)
        let format = entry.targetFormat ?? AVAudioFormat(commonFormat: .pcmFormatFloat32, sampleRate: 16000, channels: 1, interleaved: false)
        let analyzer = SpeechAnalyzer(modules: [module])
        if let words = req.contextualStrings, !words.isEmpty {
            let context = AnalysisContext()
            context.contextualStrings[.general] = Array(words.prefix(100))
            try await analyzer.setContext(context)
        }
        try await analyzer.prepareToAnalyze(in: format)
        await analyzer.cancelAndFinishNow()
        return DaemonResponse(
            id: req.id,
            ok: true,
            status: "ok",
            language: entry.normalizedLanguage,
            assetStatus: entry.assetStatus,
            sampleRate: format?.sampleRate,
            channels: format.map { Int($0.channelCount) },
            latencyMs: elapsedMs(since: started)
        )
    } catch {
        let msg = error.localizedDescription
        let code = (msg == "unsupportedLocale") ? "unsupportedLocale" : "failed"
        return DaemonResponse(id: req.id, ok: false, status: code, latencyMs: elapsedMs(since: started), error: msg)
    }
}

@available(macOS 26.0, *)
private func runTranscribeFile(state: DaemonState, req: DaemonRequest) async -> DaemonResponse {
    let started = DispatchTime.now().uptimeNanoseconds
    guard let path = req.path, !path.isEmpty else {
        return DaemonResponse(id: req.id, ok: false, status: "invalidArguments", error: "missing path")
    }
    do {
        let entry = try await state.resolveLocale(identifier: req.language ?? "", allowInstall: req.install ?? true)
        let file = try AVAudioFile(forReading: URL(fileURLWithPath: path))
        let module = DictationTranscriber(locale: entry.locale, preset: .longDictation)
        let analyzer = SpeechAnalyzer(modules: [module])
        if let words = req.contextualStrings, !words.isEmpty {
            let context = AnalysisContext()
            context.contextualStrings[.general] = Array(words.prefix(100))
            try await analyzer.setContext(context)
        }
        let acc = StreamTranscriptAccumulator()
        let results = Task {
            for try await result in module.results {
                _ = acc.observe(segment: String(result.text.characters), isFinal: result.isFinal)
            }
            return acc.finalText()
        }
        defer { results.cancel() }
        _ = try await analyzer.analyzeSequence(from: file)
        try await analyzer.finalizeAndFinishThroughEndOfInput()
        let text = try await results.value
        return DaemonResponse(
            id: req.id,
            ok: true,
            status: "ok",
            language: entry.normalizedLanguage,
            text: text,
            latencyMs: elapsedMs(since: started)
        )
    } catch {
        let msg = error.localizedDescription
        let status = (msg == "unsupportedLocale") ? "unsupportedLocale" : "failed"
        return DaemonResponse(id: req.id, ok: false, status: status, latencyMs: elapsedMs(since: started), error: msg)
    }
}

@available(macOS 26.0, *)
private func runTranscribePCM(state: DaemonState, req: DaemonRequest) async -> DaemonResponse {
    let started = DispatchTime.now().uptimeNanoseconds
    guard let pcm = req.pcm else {
        return DaemonResponse(id: req.id, ok: false, status: "invalidArguments", error: "missing pcm")
    }
    let sampleRate = req.sampleRate ?? 16000
    let channels = req.channels ?? 1
    do {
        let entry = try await state.resolveLocale(identifier: req.language ?? "", allowInstall: req.install ?? true)
        let source = try decodePCM16ToFloatBuffer(base64: pcm, sampleRate: sampleRate, channels: channels)
        if source.frameLength == 0 {
            return DaemonResponse(
                id: req.id,
                ok: true,
                status: "ok",
                language: entry.normalizedLanguage,
                text: "",
                latencyMs: elapsedMs(since: started)
            )
        }
        let module = DictationTranscriber(locale: entry.locale, preset: .longDictation)
        let targetFormat = entry.targetFormat ?? source.format
        let conv = try BufferConverter(from: source.format, to: targetFormat)
        var buffers = try conv.convert(source, endOfStream: false)
        if let empty = AVAudioPCMBuffer(pcmFormat: targetFormat, frameCapacity: 1) {
            empty.frameLength = 0
            buffers.append(contentsOf: try conv.convert(empty, endOfStream: true))
        }
        let analyzer = SpeechAnalyzer(modules: [module])
        if let words = req.contextualStrings, !words.isEmpty {
            let context = AnalysisContext()
            context.contextualStrings[.general] = Array(words.prefix(100))
            try await analyzer.setContext(context)
        }
        try await analyzer.prepareToAnalyze(in: targetFormat)
        let acc = StreamTranscriptAccumulator()
        let results = Task {
            for try await result in module.results {
                _ = acc.observe(segment: String(result.text.characters), isFinal: result.isFinal)
            }
            return acc.finalText()
        }
        defer { results.cancel() }
        let inputStream = AsyncStream<AnalyzerInput> { continuation in
            for buf in buffers {
                continuation.yield(AnalyzerInput(buffer: buf))
            }
            continuation.finish()
        }
        _ = try await analyzer.analyzeSequence(inputStream)
        try await analyzer.finalizeAndFinishThroughEndOfInput()
        let text = try await results.value
        return DaemonResponse(
            id: req.id,
            ok: true,
            status: "ok",
            language: entry.normalizedLanguage,
            text: text,
            latencyMs: elapsedMs(since: started)
        )
    } catch {
        let msg = error.localizedDescription
        let status = (msg == "unsupportedLocale") ? "unsupportedLocale" : "failed"
        return DaemonResponse(id: req.id, ok: false, status: status, latencyMs: elapsedMs(since: started), error: msg)
    }
}

@available(macOS 26.0, *)
private func runDaemon() async {
    let writer = StdoutWriter.shared
    let state = DaemonState()
    let decoder = JSONDecoder()

    var lineContinuation: AsyncStream<Data>.Continuation!
    let lines = AsyncStream<Data> { continuation in
        lineContinuation = continuation
    }

    // Dedicated blocking reader thread avoids occupying Swift's cooperative pool.
    let readerQueue = DispatchQueue(label: "dev.mypeless.speechhelper.stdin")
    readerQueue.async {
        let stdin = FileHandle.standardInput
        var pending = Data()
        let newline = UInt8(0x0A)
        while true {
            let chunk = stdin.availableData
            if chunk.isEmpty {
                if !pending.isEmpty {
                    lineContinuation.yield(pending)
                    pending.removeAll()
                }
                lineContinuation.finish()
                return
            }
            pending.append(chunk)
            while let idx = pending.firstIndex(of: newline) {
                let line = pending.subdata(in: pending.startIndex..<idx)
                pending.removeSubrange(pending.startIndex...idx)
                if !line.isEmpty {
                    lineContinuation.yield(line)
                }
            }
        }
    }

    for await line in lines {
        guard let req = try? decoder.decode(DaemonRequest.self, from: line) else {
            writer.send(DaemonResponse(id: nil, ok: false, status: "invalidJSON", error: "could not decode request line"))
            continue
        }

        switch req.cmd {
        case "ping":
            writer.send(DaemonResponse(id: req.id, ok: true, status: "ok"))

        case "shutdown":
            let sessions = await state.takeSessionForCancel(matching: nil)
            for session in sessions {
                await session.cancel()
            }
            writer.send(DaemonResponse(id: req.id, ok: true, status: "ok"))
            return

        case "warmup":
            let resp = await runWarmup(state: state, req: req)
            writer.send(resp)

        case "transcribe_file":
            let resp = await runTranscribeFile(state: state, req: req)
            writer.send(resp)

        case "transcribe_pcm":
            let resp = await runTranscribePCM(state: state, req: req)
            writer.send(resp)

        case "stream_start":
            let started = DispatchTime.now().uptimeNanoseconds
            let sessionId = (req.sessionId?.isEmpty == false) ? req.sessionId! : UUID().uuidString
            do {
                if let prev = await state.takeActiveSession(matching: nil) {
                    await prev.cancel()
                }
                let entry = try await state.resolveLocale(identifier: req.language ?? "", allowInstall: req.install ?? true)
                let fallbackRate = req.sampleRate ?? 16000
                let fallbackCh = AVAudioChannelCount(req.channels ?? 1)
                let targetFormat = entry.targetFormat ?? AVAudioFormat(commonFormat: .pcmFormatFloat32, sampleRate: fallbackRate, channels: fallbackCh, interleaved: false)!
                let session = try await StreamingSession(
                    sessionId: sessionId,
                    locale: entry.locale,
                    targetFormat: targetFormat,
                    contextualStrings: req.contextualStrings ?? [],
                    writer: writer
                )
                if let stale = await state.setActiveSession(session) {
                    await stale.cancel()
                }
                writer.send(DaemonResponse(
                    id: req.id,
                    ok: true,
                    status: "ok",
                    language: session.language,
                    assetStatus: entry.assetStatus,
                    sessionId: sessionId,
                    sampleRate: targetFormat.sampleRate,
                    channels: Int(targetFormat.channelCount),
                    latencyMs: elapsedMs(since: started)
                ))
            } catch {
                let msg = error.localizedDescription
                let status = (msg == "unsupportedLocale") ? "unsupportedLocale" : "failed"
                writer.send(DaemonResponse(
                    id: req.id,
                    ok: false,
                    status: status,
                    sessionId: sessionId,
                    latencyMs: elapsedMs(since: started),
                    error: msg
                ))
            }

        case "stream_audio":
            guard let pcm = req.pcm else {
                writer.send(DaemonResponse(id: req.id, ok: false, status: "invalidArguments", sessionId: req.sessionId, error: "missing pcm"))
                continue
            }
            guard let session = await state.getActiveSession(matching: req.sessionId) else {
                writer.send(DaemonResponse(id: req.id, ok: false, status: "noSession", sessionId: req.sessionId, error: "no active streaming session"))
                continue
            }
            do {
                try session.pushPCM(base64: pcm, sampleRate: req.sampleRate ?? 16000, channels: req.channels ?? 1)
                writer.send(DaemonResponse(id: req.id, ok: true, status: "ok", sessionId: session.sessionId))
            } catch {
                writer.send(DaemonResponse(id: req.id, ok: false, status: "failed", sessionId: session.sessionId, error: error.localizedDescription))
            }

        case "stream_finish":
            let started = DispatchTime.now().uptimeNanoseconds
            guard let session = await state.takeActiveSession(matching: req.sessionId) else {
                writer.send(DaemonResponse(id: req.id, ok: false, status: "noSession", sessionId: req.sessionId, error: "no active streaming session"))
                continue
            }
            await state.markFinishing(session)
            // Run asynchronously so a subsequent stream_cancel or EOF isn't blocked.
            let id = req.id
            Task {
                defer {
                    Task { await state.clearFinishing(sessionId: session.sessionId) }
                }
                do {
                    let text = try await session.finish()
                    writer.send(DaemonResponse(
                        id: id,
                        ok: true,
                        status: "ok",
                        language: session.language,
                        text: text,
                        sessionId: session.sessionId,
                        latencyMs: elapsedMs(since: started)
                    ))
                } catch {
                    writer.send(DaemonResponse(
                        id: id,
                        ok: false,
                        status: "failed",
                        language: session.language,
                        sessionId: session.sessionId,
                        latencyMs: elapsedMs(since: started),
                        error: error.localizedDescription
                    ))
                }
            }

        case "stream_cancel":
            let sessions = await state.takeSessionForCancel(matching: req.sessionId)
            for session in sessions {
                await session.cancel()
            }
            writer.send(DaemonResponse(id: req.id, ok: true, status: "ok", sessionId: sessions.first?.sessionId ?? req.sessionId))

        default:
            writer.send(DaemonResponse(id: req.id, ok: false, status: "unknownCommand", error: "unknown command: \(req.cmd)"))
        }
    }

    // stdin reached EOF: tear down any active session and exit cleanly (no orphan).
    let remaining = await state.takeSessionForCancel(matching: nil)
    for session in remaining {
        await session.cancel()
    }
}

private func runUnsupportedDaemon() {
    let writer = StdoutWriter.shared
    let decoder = JSONDecoder()
    let stdin = FileHandle.standardInput
    var pending = Data()
    let newline = UInt8(0x0A)
    while true {
        let chunk = stdin.availableData
        if chunk.isEmpty { break }
        pending.append(chunk)
        while let idx = pending.firstIndex(of: newline) {
            let line = pending.subdata(in: pending.startIndex..<idx)
            pending.removeSubrange(pending.startIndex...idx)
            if line.isEmpty { continue }
            guard let req = try? decoder.decode(DaemonRequest.self, from: line) else {
                writer.send(DaemonResponse(id: nil, ok: false, status: "invalidJSON", error: "could not decode request line"))
                continue
            }
            if req.cmd == "ping" || req.cmd == "shutdown" {
                writer.send(DaemonResponse(id: req.id, ok: true, status: "ok"))
                if req.cmd == "shutdown" { return }
            } else {
                writer.send(DaemonResponse(id: req.id, ok: false, status: "unsupportedOS", error: "SpeechAnalyzer requires macOS 26 or later"))
            }
        }
    }
}

// MARK: - Entry Point

let cliArgs = CommandLine.arguments
if cliArgs.count >= 2 && cliArgs[1] == "--serve" {
    if #available(macOS 26.0, *) {
        await runDaemon()
    } else {
        runUnsupportedDaemon()
    }
} else {
    let reply: Reply
    if #available(macOS 26.0, *) {
        reply = (try? await recognizeCLI()) ?? Reply(status: "failed")
    } else {
        reply = Reply(status: "unsupportedOS")
    }
    FileHandle.standardOutput.write(try JSONEncoder().encode(reply))
}
