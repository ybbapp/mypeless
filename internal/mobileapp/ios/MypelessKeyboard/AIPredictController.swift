import Foundation

// Pure-Foundation coordinator for private LAN ✦ AI sentence candidate prediction.
// Enforces:
//   - Strict trigger guards (enabled, Chinese composing, non-secure, cursor at end, len 6..64, multi-syllable)
//   - 250ms debounce + immediate cancel on any subsequent keystroke/delete/commit
//   - Generation & raw-pinyin stale response guard
//   - 32-entry 30s LRU memory cache (cleared immediately on background / secure field)
//   - Anti-flicker Slot #2 (index 1) injection (never shifts Slot #1) + 120ms mis-tap guard
final class AIPredictController {
    static let defaultDebounceSeconds: TimeInterval = 0.25
    static let cacheCapacity = 32
    static let cacheTTLSeconds: TimeInterval = 30.0
    static let mistapGuardSeconds: TimeInterval = 0.12

    struct TriggerContext: Equatable {
        let aiCandidateEnabled: Bool
        let effectiveChinese: Bool
        let composing: Bool
        let secure: Bool
        let voice: Bool
        let drawerOpen: Bool
        let candidateExpanded: Bool
        let isTrackpadActive: Bool
        let isCursorAtEnd: Bool
        let raw: String
        let selectedPrefix: String
        let topLocal: [String]
        let contextBefore: String
        let generation: Int
        let canTransport: Bool
    }

    struct Request: Equatable {
        let rawPinyin: String
        let selectedPrefix: String
        let topLocal: [String]
        let contextBefore: String
        let generation: Int
    }

    private struct CacheKey: Hashable {
        let contextTail: String
        let selectedPrefix: String
        let cleanRaw: String
    }

    private struct CacheEntry {
        let key: CacheKey
        let text: String
        let savedAt: TimeInterval
    }

    typealias CancelHandle = () -> Void
    typealias Transport = (_ request: Request, _ completion: @escaping (String?) -> Void) -> CancelHandle?

    private let queue: DispatchQueue
    private let debounceSeconds: TimeInterval
    private let nowProvider: () -> TimeInterval

    private var activeToken: UInt64 = 0
    private var debounceWork: DispatchWorkItem?
    private var activeCancel: CancelHandle?
    private var lruCache = [CacheEntry]()

    init(
        queue: DispatchQueue = .main,
        debounceSeconds: TimeInterval = AIPredictController.defaultDebounceSeconds,
        nowProvider: @escaping () -> TimeInterval = { ProcessInfo.processInfo.systemUptime }
    ) {
        self.queue = queue
        self.debounceSeconds = debounceSeconds
        self.nowProvider = nowProvider
    }

    static func cleanPinyin(_ raw: String) -> String {
        raw.replacingOccurrences(of: "'", with: "")
    }

    static func shouldTrigger(_ ctx: TriggerContext) -> Bool {
        guard ctx.aiCandidateEnabled,
              ctx.effectiveChinese,
              ctx.composing,
              !ctx.secure,
              !ctx.voice,
              !ctx.drawerOpen,
              !ctx.candidateExpanded,
              !ctx.isTrackpadActive,
              ctx.isCursorAtEnd,
              ctx.canTransport else {
            return false
        }
        let clean = cleanPinyin(ctx.raw)
        guard (6...64).contains(clean.count) else { return false }
        guard clean.utf8.allSatisfy({ (97...122).contains($0) }) else { return false }
        // Require multi-syllable input (avoids single 6-letter syllables like zhuang/shuang/chuang).
        let formatted = PinyinDecoder.formatPreedit(ctx.raw)
        return formatted.contains(" ")
    }

    static func isWithinMistapGuard(insertedAt: TimeInterval?, now: TimeInterval) -> Bool {
        guard let insertedAt else { return false }
        let elapsed = now - insertedAt
        return elapsed >= 0 && elapsed < mistapGuardSeconds
    }

    /// Inserts an AI suggestion as a `✦` candidate strictly at Slot #2 (index 1).
    /// Returns `nil` when Slot #1 already matches `text` (never alters or shifts Slot #1).
    /// Deduplicates any existing identical candidate at index >= 2.
    static func injectAICandidate(
        _ rawText: String,
        raw: String,
        generation: Int,
        into candidates: [PinyinCandidate]
    ) -> [PinyinCandidate]? {
        let text = rawText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, !raw.isEmpty else { return nil }
        if candidates.first?.text == text {
            return nil
        }
        let aiCandidate = PinyinCandidate(
            text: text,
            consumed: raw.count,
            last: text,
            generation: generation,
            isAI: true
        )
        guard !candidates.isEmpty else {
            return [aiCandidate]
        }
        var updated = [PinyinCandidate]()
        updated.reserveCapacity(candidates.count + 1)
        updated.append(candidates[0]) // Slot #1 is strictly invariant.
        updated.append(aiCandidate)   // Slot #2 (index 1).
        for item in candidates.dropFirst() where item.text != text {
            updated.append(item)
        }
        return updated
    }

    func cancel() {
        activeToken &+= 1
        debounceWork?.cancel()
        debounceWork = nil
        let cancelFn = activeCancel
        activeCancel = nil
        cancelFn?()
    }

    func clearCache() {
        lruCache.removeAll(keepingCapacity: false)
    }

    func handleBackgroundOrSecure() {
        cancel()
        clearCache()
    }

    var cacheCount: Int {
        lruCache.count
    }

    private func lookupCache(_ key: CacheKey) -> String? {
        let now = nowProvider()
        guard let idx = lruCache.firstIndex(where: { $0.key == key }) else { return nil }
        let entry = lruCache.remove(at: idx)
        if now - entry.savedAt >= Self.cacheTTLSeconds {
            return nil
        }
        lruCache.insert(entry, at: 0)
        return entry.text
    }

    private func storeCache(_ key: CacheKey, text: String) {
        let now = nowProvider()
        lruCache.removeAll { $0.key == key || (now - $0.savedAt) >= Self.cacheTTLSeconds }
        lruCache.insert(CacheEntry(key: key, text: text, savedAt: now), at: 0)
        if lruCache.count > Self.cacheCapacity {
            lruCache.removeLast(lruCache.count - Self.cacheCapacity)
        }
    }

    func schedule(
        context: TriggerContext,
        transport: @escaping Transport,
        onSuggestion: @escaping (_ text: String, _ generation: Int, _ raw: String) -> Void
    ) {
        cancel()
        guard Self.shouldTrigger(context) else { return }

        let cleanRaw = Self.cleanPinyin(context.raw)
        let contextTail = String(context.contextBefore.suffix(8))
        let cacheKey = CacheKey(
            contextTail: contextTail,
            selectedPrefix: context.selectedPrefix,
            cleanRaw: cleanRaw
        )

        if let cached = lookupCache(cacheKey) {
            if cached != context.topLocal.first {
                onSuggestion(cached, context.generation, context.raw)
            }
            return
        }

        let token = activeToken
        let request = Request(
            rawPinyin: context.raw,
            selectedPrefix: context.selectedPrefix,
            topLocal: Array(context.topLocal.prefix(3)),
            contextBefore: String(context.contextBefore.suffix(40)),
            generation: context.generation
        )

        let work = DispatchWorkItem { [weak self] in
            guard let self, self.activeToken == token else { return }
            self.debounceWork = nil
            let deliveryQueue = self.queue
            self.activeCancel = transport(request) { [weak self] suggestion in
                let deliver = {
                    guard let self, self.activeToken == token else { return }
                    self.activeCancel = nil
                    guard let rawSuggestion = suggestion?.trimmingCharacters(in: .whitespacesAndNewlines),
                          !rawSuggestion.isEmpty,
                          rawSuggestion != context.topLocal.first else {
                        return
                    }
                    self.storeCache(cacheKey, text: rawSuggestion)
                    onSuggestion(rawSuggestion, context.generation, context.raw)
                }
                if Thread.isMainThread && deliveryQueue === DispatchQueue.main {
                    deliver()
                } else {
                    deliveryQueue.async(execute: deliver)
                }
            }
        }
        debounceWork = work
        if debounceSeconds <= 0 {
            queue.async(execute: work)
        } else {
            queue.asyncAfter(deadline: .now() + debounceSeconds, execute: work)
        }
    }
}
