import CoreGraphics
import Foundation

// Pure, UIKit-independent layout & typing-feel rules for MypelessKeyboard v3.
// Tested directly on macOS via MypelessKeyboardTests and compiled into MypelessKeyboard.appex.

enum OneHandedMode: Int, Equatable, Sendable {
    case off = 0
    case left = 1
    case right = 2

    var next: OneHandedMode {
        switch self {
        case .off: return .left
        case .left: return .right
        case .right: return .off
        }
    }

    var flipped: OneHandedMode {
        switch self {
        case .off: return .off
        case .left: return .right
        case .right: return .left
        }
    }

    var shortLabel: String {
        switch self {
        case .off: return "单手模式"
        case .left: return "单手 · 左"
        case .right: return "单手 · 右"
        }
    }

    var drawerSubtitle: String {
        switch self {
        case .off: return "全宽"
        case .left: return "左手"
        case .right: return "右手"
        }
    }
}

// 4-tier adjustable keyboard height preset synced with host app preferences.
// Portrait total heights: compact 262pt, standard 292pt (default), tall 316pt, extra 340pt.
// Landscape total heights: compact 198pt, standard 212pt, tall 224pt, extra 236pt.
enum KeyboardHeightPreset: String, CaseIterable, Equatable, Sendable {
    case compact
    case standard
    case tall
    case extra

    static let defaultPreset: KeyboardHeightPreset = .standard

    struct Metrics: Equatable, Sendable {
        let topInset: CGFloat
        let stripHeight: CGFloat
        let bodyHeight: CGFloat

        var totalHeight: CGFloat { topInset + stripHeight + bodyHeight }
    }

    static func parse(_ raw: String?) -> KeyboardHeightPreset {
        guard let raw else { return defaultPreset }
        let normalized = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return KeyboardHeightPreset(rawValue: normalized) ?? defaultPreset
    }

    func metrics(isCompactHeight: Bool, isSecure: Bool) -> Metrics {
        let topInset: CGFloat
        let baseStrip: CGFloat
        let bodyHeight: CGFloat
        if isCompactHeight {
            topInset = 0
            switch self {
            case .compact:
                baseStrip = 36
                bodyHeight = 162
            case .standard:
                baseStrip = 38
                bodyHeight = 174
            case .tall:
                baseStrip = 38
                bodyHeight = 186
            case .extra:
                baseStrip = 38
                bodyHeight = 198
            }
        } else {
            switch self {
            case .compact:
                topInset = 2
                baseStrip = 44
                bodyHeight = 216
            case .standard:
                topInset = 6
                baseStrip = 46
                bodyHeight = 240
            case .tall:
                topInset = 6
                baseStrip = 46
                bodyHeight = 264
            case .extra:
                topInset = 6
                baseStrip = 46
                bodyHeight = 288
            }
        }
        return Metrics(
            topInset: topInset,
            stripHeight: isSecure ? 0 : baseStrip,
            bodyHeight: bodyHeight
        )
    }
}

// Pure metadata for the deduplicated 2x3 Mypeless workbench drawer & top strip.
enum DrawerCardID: String, CaseIterable, Equatable, Sendable {
    case clipboard
    case phrases
    case polish
    case oneHanded
    case numpad
    case hideKeyboard
}

enum HostConnectionState: Equatable, Sendable {
    case ready
    case discovering
    case offline
}

enum DrawerWorkbenchSpec {
    static let columns = 3
    static let rows = 2
    static let cards: [DrawerCardID] = [
        .clipboard, .phrases, .polish,
        .oneHanded, .numpad, .hideKeyboard
    ]
    static let waveformBarRatios: [CGFloat] = [0.38, 0.72, 1.0, 0.68, 0.42]

    static func clipboardSubtitle(hasFullAccess: Bool, hasLink: Bool) -> String {
        guard hasFullAccess else { return "需完全访问" }
        return hasLink ? "含分享链接" : "点击直贴"
    }

    static func phrasesSubtitle(count: Int) -> String {
        count > 0 ? "\(count) 条短语" : "系统文本替换"
    }

    static func numpadSubtitle(active: Bool) -> String {
        active ? "返回字母" : "3×4 大键"
    }

    static func hostPillTitle(
        hasFullAccess: Bool,
        hasHosts: Bool,
        hostName: String?,
        state: HostConnectionState
    ) -> String {
        guard hasFullAccess else { return "未开启完全访问" }
        guard hasHosts else { return "未配对电脑" }
        let name = (hostName?.isEmpty == false) ? hostName! : "电脑"
        switch state {
        case .ready: return "\(name) · 在线"
        case .discovering: return "\(name) · 连接中"
        case .offline: return "\(name) · 离线"
        }
    }
}

enum KeyboardLayoutSpec {
    static let compoundSwipeThreshold: CGFloat = -16
    static let compoundSwipeResetThreshold: CGFloat = -11
    static let doubleSpaceThreshold: TimeInterval = 0.40

    static let letterRows: [[String]] = [
        ["q", "w", "e", "r", "t", "y", "u", "i", "o", "p"],
        ["a", "s", "d", "f", "g", "h", "j", "k", "l"],
        ["z", "x", "c", "v", "b", "n", "m"]
    ]

    static let numpadRows: [[String]] = [
        ["1", "2", "3"],
        ["4", "5", "6"],
        ["7", "8", "9"]
    ]

    // Language-aware 123 number & frequent punctuation page.
    // Chinese mode puts high-frequency full-width punctuation one tap away.
    static func numberRows(chinese: Bool) -> [[String]] {
        if chinese {
            return [
                ["1", "2", "3", "4", "5", "6", "7", "8", "9", "0"],
                ["-", "/", "：", "；", "（", "）", "￥", "@", "“", "”"],
                ["，", "。", "？", "！", "、"]
            ]
        }
        return [
            ["1", "2", "3", "4", "5", "6", "7", "8", "9", "0"],
            ["-", "/", ":", ";", "(", ")", "$", "&", "@", "\""],
            [".", ",", "?", "!", "'"]
        ]
    }

    // Language-aware #+= symbol page.
    static func symbolRows(chinese: Bool) -> [[String]] {
        let row0 = ["[", "]", "{", "}", "#", "%", "^", "*", "+", "="]
        let row1 = ["_", "\\", "|", "~", "<", ">", "€", "£", "¥", "•"]
        if chinese {
            return [
                row0,
                row1,
                ["《", "》", "【", "】", "「", "」", "……", "—", "·"]
            ]
        }
        return [
            row0,
            row1,
            [".", ",", "?", "!", "'"]
        ]
    }

    static func compoundPrimary(chinese: Bool) -> String {
        chinese ? "，" : ","
    }

    static func compoundSecondary(chinese: Bool) -> String {
        chinese ? "。" : "."
    }

    static func isCompoundSwipeUp(dy: CGFloat, currentlySwiped: Bool) -> Bool {
        if currentlySwiped {
            return dy <= compoundSwipeResetThreshold
        }
        return dy <= compoundSwipeThreshold
    }

    static func resolveCompoundPunctuation(
        chinese: Bool,
        dy: CGFloat,
        currentlySwiped: Bool = false
    ) -> (text: String, swipedUp: Bool) {
        let swiped = isCompoundSwipeUp(dy: dy, currentlySwiped: currentlySwiped)
        let text = swiped ? compoundSecondary(chinese: chinese) : compoundPrimary(chinese: chinese)
        return (text, swiped)
    }

    // English sentence-start auto-capitalization.
    // Triggers when document is empty, immediately after newline, or after ". " / "! " / "? ".
    static func shouldAutoCapitalize(beforeInput: String?) -> Bool {
        guard let before = beforeInput, !before.isEmpty else { return true }
        if before.last == "\n" || before.last == "\r" {
            return true
        }
        var idx = before.endIndex
        var trailingSpaces = 0
        while idx > before.startIndex {
            let prev = before.index(before: idx)
            let ch = before[prev]
            if ch == " " || ch == "\t" {
                trailingSpaces += 1
                idx = prev
            } else {
                break
            }
        }
        guard trailingSpaces > 0, idx > before.startIndex else { return false }
        let terminator = before[before.index(before: idx)]
        return terminator == "." || terminator == "!" || terminator == "?"
    }

    // English double-space period insertion (within 400ms after a word/number + single space).
    static func shouldInsertDoubleSpacePeriod(
        beforeInput: String?,
        elapsed: TimeInterval,
        threshold: TimeInterval = doubleSpaceThreshold
    ) -> Bool {
        guard elapsed >= 0, elapsed <= threshold else { return false }
        guard let before = beforeInput, before.count >= 2, before.last == " " else { return false }
        let prev = before[before.index(before.endIndex, offsetBy: -2)]
        return prev.isLetter || prev.isNumber
    }

    // Computes grid & side-rail frames for portrait one-handed mode without changing keyboard height.
    static func oneHandedFrames(
        containerWidth: CGFloat,
        containerHeight: CGFloat,
        mode: OneHandedMode,
        isCompactHeight: Bool
    ) -> (grid: CGRect, rail: CGRect?) {
        let full = CGRect(x: 0, y: 0, width: containerWidth, height: containerHeight)
        guard mode != .off, !isCompactHeight, containerWidth >= 340, containerHeight > 0 else {
            return (full, nil)
        }
        let gridW = min(containerWidth - 54, max(280, floor(containerWidth * 0.80)))
        let railW = max(0, containerWidth - gridW)
        guard railW >= 48 else { return (full, nil) }
        switch mode {
        case .left:
            return (
                CGRect(x: 0, y: 0, width: gridW, height: containerHeight),
                CGRect(x: gridW, y: 0, width: railW, height: containerHeight)
            )
        case .right:
            return (
                CGRect(x: railW, y: 0, width: gridW, height: containerHeight),
                CGRect(x: 0, y: 0, width: railW, height: containerHeight)
            )
        case .off:
            return (full, nil)
        }
    }
}

// MARK: - Top Strip Animation State Machine (Race-Free & Idempotent Self-Healing)

enum TopStripMode: Equatable, Sendable {
    case hidden
    case trackpad
    case voice
    case drawer
    case candidateExpanded
    case composing
    case association
    case englishSuggestions
    case clipboard
    case autofill
    case idle

    var showsQuickVoiceButton: Bool {
        self == .association || self == .englishSuggestions
    }
}

enum TopStripSlot: Hashable, CaseIterable, Sendable {
    case trackpad
    case voice
    case drawer
    case candidate
    case english
    case idle
    case quickVoice
}

struct TopStripSlotObservation: Equatable, Sendable {
    let isHidden: Bool
    let alpha: CGFloat
}

struct TopStripModeTransition: Equatable, Sendable {
    let generation: Int
    let isStripHidden: Bool
    let visibleSlots: Set<TopStripSlot>
    let animated: Bool
}

struct TopStripStateMachine: Equatable, Sendable {
    private(set) var mode: TopStripMode = .idle
    private(set) var modeAnimationGen: Int = 0
    private(set) var modeAnimationInFlight: Bool = false

    private(set) var polishVisible: Bool = false
    private(set) var polishAnimationGen: Int = 0
    private(set) var polishAnimationInFlight: Bool = false

    static func visibleSlots(for mode: TopStripMode) -> Set<TopStripSlot> {
        switch mode {
        case .hidden:
            return []
        case .trackpad:
            return [.trackpad]
        case .voice:
            return [.voice]
        case .drawer:
            return [.drawer]
        case .composing, .candidateExpanded:
            return [.candidate]
        case .association:
            return [.candidate, .quickVoice]
        case .englishSuggestions:
            return [.english, .quickVoice]
        case .idle, .clipboard, .autofill:
            return [.idle]
        }
    }

    mutating func transition(to next: TopStripMode, animated: Bool) -> TopStripModeTransition {
        mode = next
        modeAnimationGen &+= 1
        let slots = Self.visibleSlots(for: next)
        let runAnimated = animated && next != .hidden
        modeAnimationInFlight = runAnimated
        return TopStripModeTransition(
            generation: modeAnimationGen,
            isStripHidden: next == .hidden,
            visibleSlots: slots,
            animated: runAnimated
        )
    }

    // Returns inactive slots to hide ONLY if generation matches the latest transition.
    // Returns nil when an older animation was superseded so stale completions never hide active views.
    mutating func finishModeAnimation(generation: Int) -> Set<TopStripSlot>? {
        guard modeAnimationGen == generation else { return nil }
        modeAnimationInFlight = false
        let active = Self.visibleSlots(for: mode)
        return Set(TopStripSlot.allCases).subtracting(active)
    }

    // Idempotent self-healing check used even when setMode is called with mode == next.
    mutating func reconcileIfNeeded(
        stripHidden: Bool,
        observations: [TopStripSlot: TopStripSlotObservation]
    ) -> TopStripModeTransition? {
        if mode == .hidden {
            if !stripHidden {
                modeAnimationGen &+= 1
                modeAnimationInFlight = false
                return TopStripModeTransition(
                    generation: modeAnimationGen,
                    isStripHidden: true,
                    visibleSlots: [],
                    animated: false
                )
            }
            return nil
        }

        let active = Self.visibleSlots(for: mode)
        var anomaly = stripHidden
        if !anomaly {
            for slot in TopStripSlot.allCases {
                guard let obs = observations[slot] else { continue }
                if active.contains(slot) {
                    if obs.isHidden || (!modeAnimationInFlight && obs.alpha < 0.99) {
                        anomaly = true
                        break
                    }
                } else if !modeAnimationInFlight && !obs.isHidden {
                    anomaly = true
                    break
                }
            }
        }
        guard anomaly else { return nil }
        modeAnimationGen &+= 1
        modeAnimationInFlight = false
        return TopStripModeTransition(
            generation: modeAnimationGen,
            isStripHidden: false,
            visibleSlots: active,
            animated: false
        )
    }

    mutating func beginPolishTransition(visible: Bool, animated: Bool) -> (generation: Int, animated: Bool) {
        polishVisible = visible
        polishAnimationGen &+= 1
        polishAnimationInFlight = animated
        return (polishAnimationGen, animated)
    }

    mutating func finishPolishAnimation(generation: Int) -> Bool {
        guard polishAnimationGen == generation else { return false }
        polishAnimationInFlight = false
        return !polishVisible
    }

    mutating func needsPolishReconcile(isHidden: Bool, alpha: CGFloat) -> Bool {
        if polishVisible {
            if isHidden || alpha < 0.99 {
                polishAnimationGen &+= 1
                polishAnimationInFlight = false
                return true
            }
        } else if !polishAnimationInFlight && (!isHidden || alpha > 0.01) {
            polishAnimationGen &+= 1
            polishAnimationInFlight = false
            return true
        }
        return false
    }
}

// MARK: - Host Background Voice Bridge Protocol Spec (Shared Constants & Validation)

enum HostVoiceBridgeSpec {
    static let idleArmTimeoutSeconds: TimeInterval = 15 * 60
    static let heartbeatIntervalSeconds: TimeInterval = 15
    static let heartbeatMaxAgeSeconds: TimeInterval = 45
    static let startAckTimeoutSeconds: TimeInterval = 2.8

    static let armedAccount = "voiceArmed"
    static let commandAccount = "voiceCmd"
    static let stateAccount = "voiceState"
    static let armRequestMode = "voice-arm"

    static func notificationName(_ base: String, isBeta: Bool) -> String {
        base + (isBeta ? ".beta" : "")
    }

    static func startNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.start", isBeta: isBeta)
    }

    static func stopNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.stop", isBeta: isBeta)
    }

    static func cancelNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.cancel", isBeta: isBeta)
    }

    static func stateNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.state", isBeta: isBeta)
    }

    static func isArmed(payload: [String: Any]?, now: TimeInterval) -> Bool {
        guard let payload,
              payload["armed"] as? Bool == true,
              let armedUntil = payload["armedUntil"] as? Double,
              let heartbeat = payload["heartbeat"] as? Double else {
            return false
        }
        guard armedUntil > now else { return false }
        guard heartbeat <= now + 5.0 else { return false }
        return (now - heartbeat) <= heartbeatMaxAgeSeconds
    }

    static func parseArmURL(_ raw: String) -> (matched: Bool, autoStart: Bool) {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              let scheme = comps.scheme?.lowercased(),
              scheme == "mypeless-remote" || scheme == "mypeless-remote-beta" else {
            return (false, false)
        }
        let host = (comps.host ?? "").lowercased()
        let path = comps.path.trimmingCharacters(in: CharacterSet(charactersIn: "/")).lowercased()
        let action = host.isEmpty ? path : host
        guard action == "voice-arm" else { return (false, false) }
        let autoStart = comps.queryItems?.contains(where: {
            $0.name == "start" && ($0.value == "1" || $0.value?.lowercased() == "true")
        }) == true
        return (true, autoStart)
    }
}

// MARK: - Candidate Bar Layout & Expand Button Hit-Target Spec

struct CandidateBarLayoutGeometry: Equatable, Sendable {
    let showExpandButton: Bool
    let scrollClipFrame: CGRect
    let expandButtonFrame: CGRect
    let expandHitRect: CGRect
}

enum CandidateBarLayoutSpec {
    static let expandButtonWidth: CGFloat = 44
    static let expandHitOutsetLeft: CGFloat = 8
    static let expandHitOutsetRight: CGFloat = 4
    static let expandHitOutsetVertical: CGFloat = 6

    static func compute(
        barWidth: CGFloat,
        barHeight: CGFloat,
        leftBackWidth: CGFloat,
        isComposing: Bool,
        isExpanded: Bool,
        candidateCount: Int,
        totalChipWidth: CGFloat
    ) -> CandidateBarLayoutGeometry {
        let contentLeftX: CGFloat = leftBackWidth > 0 ? (leftBackWidth + 6) : 0
        let maxAvailWithoutExpand = max(0, barWidth - contentLeftX)
        let showExpand = isExpanded || (isComposing && (candidateCount > 4 || (totalChipWidth + 12 > maxAvailWithoutExpand)))
        let expandW = min(expandButtonWidth, barWidth)
        let rightEdge = showExpand ? max(contentLeftX, barWidth - expandW) : barWidth
        let scrollClip = CGRect(x: contentLeftX, y: 0, width: max(0, rightEdge - contentLeftX), height: barHeight)
        let expandFrame = showExpand
            ? CGRect(x: barWidth - expandW, y: 0, width: expandW, height: barHeight)
            : .zero
        let expandHit = showExpand
            ? CGRect(
                x: expandFrame.minX - expandHitOutsetLeft,
                y: expandFrame.minY - expandHitOutsetVertical,
                width: expandFrame.width + expandHitOutsetLeft + expandHitOutsetRight,
                height: expandFrame.height + expandHitOutsetVertical * 2
            )
            : .zero
        return CandidateBarLayoutGeometry(
            showExpandButton: showExpand,
            scrollClipFrame: scrollClip,
            expandButtonFrame: expandFrame,
            expandHitRect: expandHit
        )
    }
}

// MARK: - Cursor Context Association Extraction Spec

enum ContextAssociationSpec {
    static func isHanScalar(_ scalar: UnicodeScalar) -> Bool {
        let v = scalar.value
        return (0x4E00...0x9FFF).contains(v) ||
            (0x3400...0x4DBF).contains(v) ||
            (0xF900...0xFAFF).contains(v) ||
            (0x20000...0x2FA1F).contains(v)
    }

    // Extracts up to `maxChars` consecutive Han characters immediately preceding the cursor.
    // Returns "" when the cursor does not immediately follow a Chinese character.
    static func extractHanTail(from beforeInput: String?, maxChars: Int = 4) -> String {
        guard let beforeInput, !beforeInput.isEmpty, maxChars > 0 else { return "" }
        var chars = [Character]()
        chars.reserveCapacity(maxChars)
        for ch in beforeInput.reversed() {
            guard ch.unicodeScalars.count == 1,
                  let scalar = ch.unicodeScalars.first,
                  isHanScalar(scalar) else {
                break
            }
            chars.append(ch)
            if chars.count >= maxChars { break }
        }
        guard !chars.isEmpty else { return "" }
        return String(chars.reversed())
    }

    // Returns longest-to-shortest suffix candidates (4/3/2/1 chars) for assoc lookup.
    static func suffixQueries(from beforeInput: String?, maxChars: Int = 4) -> [String] {
        let tail = extractHanTail(from: beforeInput, maxChars: maxChars)
        guard !tail.isEmpty else { return [] }
        let chars = Array(tail)
        var out = [String]()
        out.reserveCapacity(chars.count)
        for start in 0..<chars.count {
            out.append(String(chars[start...]))
        }
        return out
    }
}

// MARK: - Anti-Mistouch Guard & Drag-Out Cancel Spec

enum TypingMistouchSpec {
    static let fastTypingGuardWindow: TimeInterval = 0.18
    static let dragOutCancelMinDistance: CGFloat = 58
    static let dragOutCancelWidthMultiplier: CGFloat = 1.65

    // Protects bottom-row switch keys (中/英, 123) from accidental thumb grazes during fast
    // continuous letter typing (<180ms since last letter key). Within the guard window, edge/top
    // grazes are suppressed while deliberate centered taps still pass through.
    static func shouldSuppressBottomSwitchTap(
        pointInKey: CGPoint,
        keyBounds: CGRect,
        elapsedSinceLastLetter: TimeInterval,
        composing: Bool
    ) -> Bool {
        guard elapsedSinceLastLetter >= 0, elapsedSinceLastLetter < fastTypingGuardWindow else {
            return false
        }
        guard keyBounds.width > 0, keyBounds.height > 0 else { return false }
        let nx = (pointInKey.x - keyBounds.minX) / keyBounds.width
        let ny = (pointInKey.y - keyBounds.minY) / keyBounds.height
        // While actively composing pinyin within 180ms of a letter tap, require a very deliberate
        // lower-center hit to avoid wiping in-progress pinyin on a stray thumb brush.
        if composing {
            return nx < 0.24 || nx > 0.76 || ny < 0.34
        }
        // Outside composing but still within fast-typing burst, guard the top & side borders.
        return nx < 0.18 || nx > 0.82 || ny < 0.24
    }

    // Cancels a held character key when the finger slides well past micro-adjustment range
    // so users can abort a mistapped key by sliding off before lifting.
    static func shouldCancelCharacterByDragOut(
        startPoint: CGPoint,
        currentPoint: CGPoint,
        keyWidth: CGFloat,
        gridBounds: CGRect
    ) -> Bool {
        if currentPoint.y < -24 || currentPoint.y > gridBounds.height + 16 {
            return true
        }
        if currentPoint.x < -12 || currentPoint.x > gridBounds.width + 12 {
            return true
        }
        let threshold = max(dragOutCancelMinDistance, keyWidth * dragOutCancelWidthMultiplier)
        return hypot(currentPoint.x - startPoint.x, currentPoint.y - startPoint.y) > threshold
    }
}
