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

    func metrics(isCompactHeight: Bool, isSecure: Bool, isPadLandscape: Bool = false) -> Metrics {
        let topInset: CGFloat
        let baseStrip: CGFloat
        let bodyHeight: CGFloat
        if isPadLandscape {
            topInset = 2
            switch self {
            case .compact:
                baseStrip = 34
                bodyHeight = 180
            case .standard:
                baseStrip = 36
                bodyHeight = 196
            case .tall:
                baseStrip = 36
                bodyHeight = 212
            case .extra:
                baseStrip = 36
                bodyHeight = 228
            }
        } else if isCompactHeight {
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

// MARK: - Top Strip Button Geometry (Single Source of Truth Across Coordinate Spaces)

/// Computes top-strip anchor button frames without double-applying `topInset`.
/// `drawerFrame` and `voiceFrame` are in `TopStripView` coordinates.
/// `polishFrameInIdleContainer` is in `idleContainer` local coordinates (`origin.y = contentOriginY`).
/// `polishFrameInTopStrip` converts `polishButton` back to `TopStripView` coordinates so
/// callers and tests can assert identical `minY`, `midY`, `maxY`, and `height`.
struct TopStripButtonGeometry: Equatable, Sendable {
    static let horizontalPadding: CGFloat = 10
    static let polishVoiceGap: CGFloat = 7
    static let drawerToVoiceMinGap: CGFloat = 10
    static let capsuleSideGap: CGFloat = 8

    let topInset: CGFloat
    let stripHeight: CGFloat
    let contentOriginY: CGFloat
    let compact: Bool
    let btnSize: CGFloat
    let iconSquircleRadius: CGFloat
    let pillSquircleRadius: CGFloat
    let dividerHeight: CGFloat
    let drawerFrame: CGRect
    let polishFrameInIdleContainer: CGRect
    let polishFrameInTopStrip: CGRect
    let voiceRightEdge: CGFloat
    let voiceFrame: CGRect
    let maxVoiceSpace: CGFloat
    let centerCapsuleLeftBound: CGFloat
    let centerCapsuleRightBound: CGFloat

    var totalHeight: CGFloat { contentOriginY + stripHeight }

    static func compute(
        stripWidth: CGFloat,
        totalHeight: CGFloat,
        topInset: CGFloat,
        isIdleFamily: Bool,
        polishVisible: Bool,
        voiceWidth: CGFloat? = nil
    ) -> TopStripButtonGeometry {
        let clampedTopY = min(topInset, max(0, totalHeight - 1))
        let h = max(0, totalHeight - clampedTopY)
        let compact = h < 40
        let btnSize: CGFloat = compact ? min(30, max(0, h - 4)) : min(36, max(0, h - 10))
        let localY = (h - btnSize) / 2
        let stripY = clampedTopY + localY
        let iconSquircleRadius: CGFloat = compact ? 9 : 10
        let pillSquircleRadius: CGFloat = compact ? 9.5 : 11
        let dividerHeight: CGFloat = compact ? 15 : 18
        let rightEdge = stripWidth - horizontalPadding

        let drawerFrame = CGRect(x: horizontalPadding, y: stripY, width: btnSize, height: btnSize)
        let polishInIdle = CGRect(x: rightEdge - btnSize, y: localY, width: btnSize, height: btnSize)
        let polishInStrip = polishInIdle.offsetBy(dx: 0, dy: clampedTopY)

        let voiceRightEdge = (isIdleFamily && polishVisible)
            ? (rightEdge - btnSize - polishVoiceGap)
            : rightEdge
        let maxVoiceSpace = voiceRightEdge - (horizontalPadding + btnSize + drawerToVoiceMinGap)
        let resolvedVoiceW = voiceWidth ?? btnSize
        let voiceFrame = CGRect(x: voiceRightEdge - resolvedVoiceW, y: stripY, width: resolvedVoiceW, height: btnSize)

        let leftBound = horizontalPadding + btnSize + capsuleSideGap
        let rightBound = (voiceRightEdge - resolvedVoiceW) - capsuleSideGap

        return TopStripButtonGeometry(
            topInset: topInset,
            stripHeight: h,
            contentOriginY: clampedTopY,
            compact: compact,
            btnSize: btnSize,
            iconSquircleRadius: iconSquircleRadius,
            pillSquircleRadius: pillSquircleRadius,
            dividerHeight: dividerHeight,
            drawerFrame: drawerFrame,
            polishFrameInIdleContainer: polishInIdle,
            polishFrameInTopStrip: polishInStrip,
            voiceRightEdge: voiceRightEdge,
            voiceFrame: voiceFrame,
            maxVoiceSpace: maxVoiceSpace,
            centerCapsuleLeftBound: leftBound,
            centerCapsuleRightBound: rightBound
        )
    }
}

// MARK: - Top Strip Animation State Machine (Race-Free & Idempotent Self-Healing)

enum TopStripMode: Equatable, Sendable {
    case hidden
    case trackpad
    case voice
    case textPolishing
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

extension TopStripMode {
    func standaloneOverlay(embedded: Bool, picker: Bool, revert: Bool) -> Bool {
        guard !embedded else { return false }
        return (picker && (self == .idle || self == .clipboard || self == .autofill)) || (revert && self == .idle)
    }

    func effectiveAnchorState(overlay: Bool) -> (showLeft: Bool, leftFlat: Bool, showRight: Bool, rightCircular: Bool, isComposing: Bool) {
        if overlay { return (false, false, false, false, false) }
        switch self {
        case .idle, .clipboard, .autofill:
            return (true, false, true, false, false)
        case .association, .englishSuggestions:
            return (true, true, true, true, false)
        case .composing, .candidateExpanded:
            return (false, true, false, true, true)
        case .hidden, .trackpad, .voice, .drawer, .textPolishing:
            return (false, false, false, false, false)
        }
    }
}

struct TopStripPolishBarGeometry {
    enum Kind { case picker, revert, processing }

    // Content frames are local to the track.
    let raw: CGRect
    let track: CGRect
    let close: CGRect
    let spark: CGRect
    let label: CGRect
    let segments: [CGRect]

    init(kind: Kind, width: CGFloat, height: CGFloat, btnSize: CGFloat) {
        let pad = TopStripButtonGeometry.horizontalPadding
        let y = (height - btnSize) / 2
        close = CGRect(x: max(pad, width - pad - btnSize), y: y, width: btnSize, height: btnSize)
        let rawWidth = min(66, max(58, width * 0.17))
        raw = kind == .revert ? CGRect(x: pad, y: y, width: rawWidth, height: btnSize) : .zero
        let x = kind == .revert ? raw.maxX + 6 : pad
        track = CGRect(x: x, y: y, width: max(0, close.minX - 6 - x), height: btnSize)
        spark = kind == .revert ? .zero : CGRect(x: kind == .picker ? 3 : 7, y: 0, width: 22, height: btnSize)
        label = kind == .processing ? CGRect(x: 33, y: 0, width: max(0, track.width - 43), height: btnSize) : .zero
        if kind == .processing {
            segments = []
            return
        }
        let weights: [CGFloat] = kind == .picker ? [1, 1, 1.28, 1] : [1, 1.28, 1]
        var cursor = kind == .picker ? spark.maxX : 3
        let gaps = CGFloat(weights.count - 1) * 2.5
        let unit = max(0, track.width - cursor - 3 - gaps) / weights.reduce(0, +)
        segments = weights.map { weight in
            let frame = CGRect(x: cursor, y: 3, width: weight * unit, height: max(0, btnSize - 6))
            cursor = frame.maxX + 2.5
            return frame
        }
    }
}

enum TopStripSlot: Hashable, CaseIterable, Sendable {
    case trackpad
    case voice
    case textPolishing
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
        case .textPolishing:
            return [.textPolishing]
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

/// Single source of truth for deriving host bundle identity, shared Keychain
/// service/access group, and Darwin notification names across the host app and
/// extensions (.keyboard / .liveactivity / .watchkitapp).
enum MypelessBundleIdentity {
    static let officialStableHostID = "com.ybbapp.mypeless.remote"
    static let officialBetaHostID = "com.ybbapp.mypeless.remote.beta"
    private static let extensionSuffixes = [".keyboard", ".liveactivity", ".watchkitapp"]

    static func hostBaseID(from bundleIdentifier: String? = Bundle.main.bundleIdentifier) -> String {
        let trimmed = (bundleIdentifier ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return officialStableHostID }
        for suffix in extensionSuffixes where trimmed.hasSuffix(suffix) {
            let base = String(trimmed.dropLast(suffix.count))
            if !base.isEmpty { return base }
        }
        return trimmed
    }

    static func isBeta(bundleIdentifier: String? = Bundle.main.bundleIdentifier) -> Bool {
        hostBaseID(from: bundleIdentifier).hasSuffix(".beta")
    }

    /// Suffix for Darwin notifications so official builds keep their exact legacy
    /// names while team-scoped or custom bundle IDs stay isolated on the same device.
    static func notificationSuffix(bundleIdentifier: String? = Bundle.main.bundleIdentifier) -> String {
        let host = hostBaseID(from: bundleIdentifier)
        if host == officialStableHostID { return "" }
        if host == officialBetaHostID { return ".beta" }
        return "." + host
    }

    static func notificationName(_ base: String, bundleIdentifier: String? = Bundle.main.bundleIdentifier) -> String {
        base + notificationSuffix(bundleIdentifier: bundleIdentifier)
    }

    /// Shared Keychain service and access group suffix (prefixed by AppIdentifierPrefix at runtime).
    /// Official stable/beta keep the exact legacy identifiers to avoid orphaning existing Keychain data.
    static func sharedKeychainService(bundleIdentifier: String? = Bundle.main.bundleIdentifier) -> String {
        let host = hostBaseID(from: bundleIdentifier)
        if host == officialStableHostID { return "com.ybbapp.mypeless.ime.config" }
        if host == officialBetaHostID { return "com.ybbapp.mypeless.ime.config.beta" }
        return host + ".ime.config"
    }

    static func watchSyncService(bundleIdentifier: String? = Bundle.main.bundleIdentifier) -> String {
        let host = hostBaseID(from: bundleIdentifier)
        if host == officialStableHostID { return "com.ybbapp.mypeless.watch.sync" }
        if host == officialBetaHostID { return "com.ybbapp.mypeless.watch.sync.beta" }
        return host + ".watch.sync"
    }

    static func keyboardBundleID(bundleIdentifier: String? = Bundle.main.bundleIdentifier) -> String {
        hostBaseID(from: bundleIdentifier) + ".keyboard"
    }
}

enum HostVoiceBridgeSpec {
    static let idleArmTimeoutSeconds: TimeInterval = 15 * 60
    static let heartbeatIntervalSeconds: TimeInterval = 15
    static let heartbeatMaxAgeSeconds: TimeInterval = 45
    static let startAckTimeoutSeconds: TimeInterval = 2.8
    static let pingTimeoutSeconds: TimeInterval = 0.30
    static let localCaptureWatchdogSeconds: TimeInterval = 3.5
    static let autoReturnDelaySeconds: TimeInterval = 0.18
    static let autoResumeWindowSeconds: TimeInterval = 12.0

    static let armedAccount = "voiceArmed"
    static let commandAccount = "voiceCmd"
    static let stateAccount = "voiceState"
    static let armRequestMode = "voice-arm"

    static func notificationName(_ base: String, isBeta: Bool) -> String {
        base + (isBeta ? ".beta" : "")
    }

    static func pingNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.ping", isBeta: isBeta)
    }

    static func pingNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.voice.ping", bundleIdentifier: bundleID)
    }

    static func startNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.start", isBeta: isBeta)
    }

    static func startNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.voice.start", bundleIdentifier: bundleID)
    }

    static func stopNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.stop", isBeta: isBeta)
    }

    static func stopNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.voice.stop", bundleIdentifier: bundleID)
    }

    static func cancelNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.cancel", isBeta: isBeta)
    }

    static func cancelNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.voice.cancel", bundleIdentifier: bundleID)
    }

    static func skipPolishNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.skipPolish", isBeta: isBeta)
    }

    static func skipPolishNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.voice.skipPolish", bundleIdentifier: bundleID)
    }

    static func stateNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.voice.state", isBeta: isBeta)
    }

    static func stateNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.voice.state", bundleIdentifier: bundleID)
    }

    static let proxyRequestAccount = "proxyReq"
    static let proxyStateAccount = "proxyState"
    static let hostProxyAccount = "hostProxyState"
    static let hostProxyHeartbeatMaxAgeSeconds: TimeInterval = 45

    static func proxyRequestNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.proxy.request", isBeta: isBeta)
    }

    static func proxyRequestNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.proxy.request", bundleIdentifier: bundleID)
    }

    static func proxyResponseNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.proxy.response", isBeta: isBeta)
    }

    static func proxyResponseNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.proxy.response", bundleIdentifier: bundleID)
    }

    static func proxyStateUpdatedNotification(isBeta: Bool) -> String {
        notificationName("mypeless.ime.proxy.state.updated", isBeta: isBeta)
    }

    static func proxyStateUpdatedNotification(bundleID: String?) -> String {
        MypelessBundleIdentity.notificationName("mypeless.ime.proxy.state.updated", bundleIdentifier: bundleID)
    }

    struct HostProxyStateSnapshot: Equatable, Sendable {
        let canProxy: Bool
        let activeHostID: String
        let hostName: String
        let aiConfigured: Bool
        let aiConfiguredKnown: Bool
        let sttLabel: String
        let heartbeatTs: TimeInterval

        static func from(payload: [String: Any]?) -> HostProxyStateSnapshot? {
            guard let payload else { return nil }
            let canProxy = payload["canProxy"] as? Bool ?? false
            let activeHostID = (payload["activeHostID"] as? String ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            let hostName = (payload["hostName"] as? String ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            let aiExplicit = (payload["aiConfigured"] as? Bool) ?? (payload["ai"] as? Bool)
            let sttLabel = (payload["sttLabel"] as? String ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            let heartbeatTs: TimeInterval
            if let d = payload["heartbeatTs"] as? Double {
                heartbeatTs = d
            } else if let n = payload["heartbeatTs"] as? NSNumber, !(payload["heartbeatTs"] is Bool) {
                heartbeatTs = n.doubleValue
            } else {
                heartbeatTs = 0
            }
            return HostProxyStateSnapshot(
                canProxy: canProxy,
                activeHostID: activeHostID,
                hostName: hostName,
                aiConfigured: aiExplicit ?? false,
                aiConfiguredKnown: aiExplicit != nil,
                sttLabel: sttLabel,
                heartbeatTs: heartbeatTs
            )
        }

        func isFresh(now: TimeInterval, maxAge: TimeInterval = HostVoiceBridgeSpec.hostProxyHeartbeatMaxAgeSeconds) -> Bool {
            guard canProxy, heartbeatTs > 0 else { return false }
            guard heartbeatTs <= now + 5.0 else { return false }
            return (now - heartbeatTs) <= maxAge
        }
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

    func expandHitRectInTopStrip(topInset: CGFloat) -> CGRect {
        guard showExpandButton else { return .zero }
        return expandHitRect.offsetBy(dx: 0, dy: topInset)
    }
}

enum CandidateBarLayoutSpec {
    static let expandButtonWidth: CGFloat = 54
    static let expandTrailingSafeInset: CGFloat = 4
    static let expandHitOutsetTop: CGFloat = 12
    static let expandHitOutsetLeft: CGFloat = 12
    static let expandHitOutsetBottom: CGFloat = 10
    static let expandHitOutsetRight: CGFloat = 8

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
                y: expandFrame.minY - expandHitOutsetTop,
                width: expandFrame.width + expandHitOutsetLeft + expandHitOutsetRight,
                height: expandFrame.height + expandHitOutsetTop + expandHitOutsetBottom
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
    static let fastBottomSwitchRedirectWindow: TimeInterval = 0.070

    static let retargetDeadbandMin: CGFloat = 8.0
    static let retargetDeadbandWidthMultiplier: CGFloat = 0.24
    static let retargetCenterAdvantage: CGFloat = 3.0

    // Legacy guard retained for API compatibility; KeyboardGrid now uses
    // `shouldRedirectFastBottomSwitchToUpperRow` so key-cap taps are never dropped.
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
        if composing {
            return nx < 0.24 || nx > 0.76 || ny < 0.34
        }
        return nx < 0.18 || nx > 0.82 || ny < 0.24
    }

    // Zero silent drop: never swallows a tap inside the key cap's visual `faceFrame`.
    // Only redirects taps in the empty visual gap strictly above a bottom-row switch key
    // (`pointInKey.y < faceFrame.minY`) within 70ms of a letter tap while composing pinyin.
    static func shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint,
        faceFrame: CGRect,
        elapsedSinceLastLetter: TimeInterval,
        composing: Bool
    ) -> Bool {
        guard composing,
              elapsedSinceLastLetter >= 0,
              elapsedSinceLastLetter < fastBottomSwitchRedirectWindow,
              faceFrame.width > 0,
              faceFrame.height > 0 else {
            return false
        }
        return pointInKey.y < faceFrame.minY
    }

    static func retargetDeadband(keyWidth: CGFloat) -> CGFloat {
        max(retargetDeadbandMin, keyWidth * retargetDeadbandWidthMultiplier)
    }

    // Hysteresis lock for character-key drag moves:
    // - While still on the initial key, requires movement beyond `retargetDeadband`
    //   AND at least 3.0pt center-distance advantage for the candidate key.
    // - After leaving the initial key, still requires 3.0pt center-distance advantage
    //   so thumb jitter near a seam never oscillates between neighbors.
    static func shouldRetargetCharacterKey(
        startPoint: CGPoint,
        currentPoint: CGPoint,
        currentKeyCenter: CGPoint,
        candidateKeyCenter: CGPoint,
        keyWidth: CGFloat,
        isOnInitialKey: Bool
    ) -> Bool {
        if isOnInitialKey {
            let moved = hypot(currentPoint.x - startPoint.x, currentPoint.y - startPoint.y)
            guard moved > retargetDeadband(keyWidth: keyWidth) else { return false }
        }
        let currentDist = hypot(currentPoint.x - currentKeyCenter.x, currentPoint.y - currentKeyCenter.y)
        let nextDist = hypot(currentPoint.x - candidateKeyCenter.x, currentPoint.y - candidateKeyCenter.y)
        return nextDist + retargetCenterAdvantage < currentDist
    }

    // Cancels a held character key when the finger slides well past micro-adjustment range
    // so users can abort a mistapped key by sliding off before lifting.
    static func shouldCancelCharacterByDragOut(
        startPoint: CGPoint,
        currentPoint: CGPoint,
        keyWidth: CGFloat,
        gridBounds: CGRect
    ) -> Bool {
        currentPoint.y < -28 || currentPoint.y > gridBounds.height + 20 ||
            currentPoint.x < -24 || currentPoint.x > gridBounds.width + 24
    }
}

// MARK: - Narrow Outer-Edge Snapping Spec (Zero Dead Zone Without Hijacking System Gestures)

enum KeyboardEdgeSnapSpec {
    static let topMargin: CGFloat = 6.0
    static let bottomMargin: CGFloat = 12.0
    static let sideMargin: CGFloat = 8.0

    static func shouldSnapToGrid(
        pointInGrid: CGPoint,
        gridBounds: CGRect,
        snapLeft: Bool = true,
        snapRight: Bool = true,
        allowTop: Bool = true
    ) -> Bool {
        guard gridBounds.width > 0, gridBounds.height > 0 else { return false }
        let minX = snapLeft ? (gridBounds.minX - sideMargin) : gridBounds.minX
        let maxX = snapRight ? (gridBounds.maxX + sideMargin) : gridBounds.maxX
        let minY = allowTop ? (gridBounds.minY - topMargin) : gridBounds.minY
        let maxY = gridBounds.maxY + bottomMargin
        return pointInGrid.x >= minX && pointInGrid.x <= maxX &&
               pointInGrid.y >= minY && pointInGrid.y <= maxY
    }

    static func clampedPoint(in gridBounds: CGRect, point: CGPoint) -> CGPoint {
        guard gridBounds.width > 0, gridBounds.height > 0 else { return point }
        return CGPoint(
            x: min(max(gridBounds.minX + 0.5, point.x), gridBounds.maxX - 0.5),
            y: min(max(gridBounds.minY + 0.5, point.y), gridBounds.maxY - 0.5)
        )
    }
}

// MARK: - Pinyin Gap-Only Continuation Bias & Thumb Y-Offset Spec

enum PinyinHitBiasSpec {
    static let thumbYOffset: CGFloat = -2.0
    static let continuationBonus: CGFloat = 4.5

    // Base-27 packing: 1..26 for 'a'..'z'; max 6-letter code < 27^6 = 387,420,489 < UInt32.max.
    private static let validSyllables: [String] = [
        "a", "ai", "an", "ang", "ao",
        "ba", "bai", "ban", "bang", "bao", "bei", "ben", "beng", "bi", "bian", "biao", "bie", "bin", "bing", "bo", "bu",
        "ca", "cai", "can", "cang", "cao", "ce", "cei", "cen", "ceng", "cha", "chai", "chan", "chang", "chao", "che", "chen", "cheng", "chi", "chong", "chou", "chu", "chua", "chuai", "chuan", "chuang", "chui", "chun", "chuo", "ci", "cong", "cou", "cu", "cuan", "cui", "cun", "cuo",
        "da", "dai", "dan", "dang", "dao", "de", "dei", "den", "deng", "di", "dia", "dian", "diao", "die", "ding", "diu", "dong", "dou", "du", "duan", "dui", "dun", "duo",
        "e", "ei", "en", "eng", "er",
        "fa", "fan", "fang", "fei", "fen", "feng", "fiao", "fo", "fou", "fu",
        "ga", "gai", "gan", "gang", "gao", "ge", "gei", "gen", "geng", "gong", "gou", "gu", "gua", "guai", "guan", "guang", "gui", "gun", "guo",
        "ha", "hai", "han", "hang", "hao", "he", "hei", "hen", "heng", "hong", "hou", "hu", "hua", "huai", "huan", "huang", "hui", "hun", "huo",
        "ji", "jia", "jian", "jiang", "jiao", "jie", "jin", "jing", "jiong", "jiu", "ju", "juan", "jue", "jun",
        "ka", "kai", "kan", "kang", "kao", "ke", "kei", "ken", "keng", "kong", "kou", "ku", "kua", "kuai", "kuan", "kuang", "kui", "kun", "kuo",
        "la", "lai", "lan", "lang", "lao", "le", "lei", "leng", "li", "lia", "lian", "liang", "liao", "lie", "lin", "ling", "liu", "lo", "long", "lou", "lu", "luan", "lue", "lun", "luo", "lv", "lve",
        "ma", "mai", "man", "mang", "mao", "me", "mei", "men", "meng", "mi", "mian", "miao", "mie", "min", "ming", "miu", "mo", "mou", "mu",
        "na", "nai", "nan", "nang", "nao", "ne", "nei", "nen", "neng", "ni", "nian", "niang", "niao", "nie", "nin", "ning", "niu", "nong", "nou", "nu", "nuan", "nue", "nun", "nuo", "nv", "nve",
        "o", "ou",
        "pa", "pai", "pan", "pang", "pao", "pei", "pen", "peng", "pi", "pian", "piao", "pie", "pin", "ping", "po", "pou", "pu",
        "qi", "qia", "qian", "qiang", "qiao", "qie", "qin", "qing", "qiong", "qiu", "qu", "quan", "que", "qun",
        "ran", "rang", "rao", "re", "ren", "reng", "ri", "rong", "rou", "ru", "rua", "ruan", "rui", "run", "ruo",
        "sa", "sai", "san", "sang", "sao", "se", "sen", "seng", "sha", "shai", "shan", "shang", "shao", "she", "shei", "shen", "sheng", "shi", "shou", "shu", "shua", "shuai", "shuan", "shuang", "shui", "shun", "shuo", "si", "song", "sou", "su", "suan", "sui", "sun", "suo",
        "ta", "tai", "tan", "tang", "tao", "te", "tei", "teng", "ti", "tian", "tiao", "tie", "ting", "tong", "tou", "tu", "tuan", "tui", "tun", "tuo",
        "wa", "wai", "wan", "wang", "wei", "wen", "weng", "wo", "wu",
        "xi", "xia", "xian", "xiang", "xiao", "xie", "xin", "xing", "xiong", "xiu", "xu", "xuan", "xue", "xun",
        "ya", "yan", "yang", "yao", "ye", "yi", "yin", "ying", "yo", "yong", "you", "yu", "yuan", "yue", "yun",
        "za", "zai", "zan", "zang", "zao", "ze", "zei", "zen", "zeng", "zha", "zhai", "zhan", "zhang", "zhao", "zhe", "zhei", "zhen", "zheng", "zhi", "zhong", "zhou", "zhu", "zhua", "zhuai", "zhuan", "zhuang", "zhui", "zhun", "zhuo", "zi", "zong", "zou", "zu", "zuan", "zui", "zun", "zuo"
    ]

    private static let tables: (syllables: Set<UInt32>, continuations: [UInt32: UInt32], startMask: UInt32) = {
        var sylSet = Set<UInt32>(minimumCapacity: validSyllables.count)
        var contMap = [UInt32: UInt32](minimumCapacity: 600)
        var startMask: UInt32 = 0
        for syl in validSyllables {
            var code: UInt32 = 0
            for (idx, b) in syl.utf8.enumerated() {
                guard b >= 97 && b <= 122 else { break }
                let letterIdx = UInt32(b - 97)
                let bit: UInt32 = 1 << letterIdx
                if idx == 0 {
                    startMask |= bit
                } else {
                    contMap[code, default: 0] |= bit
                }
                code = code * 27 + (letterIdx + 1)
            }
            sylSet.insert(code)
        }
        return (sylSet, contMap, startMask)
    }()

    static func letterBit(_ letter: Character) -> UInt32 {
        guard letter.utf8.count == 1, let b = letter.utf8.first else { return 0 }
        let lower = (b >= 65 && b <= 90) ? (b + 32) : b
        guard lower >= 97 && lower <= 122 else { return 0 }
        return 1 << UInt32(lower - 97)
    }

    // Zero-allocation Mandarin pinyin continuation mask for the chunk after the last `'`.
    // Returns a 26-bit mask (bit 0 = 'a' .. bit 25 = 'z'). Returns 0 if the input cannot
    // be segmented as valid pinyin (falling back to pure geometric gap distance).
    static func continuationMask(for composingInput: String) -> UInt32 {
        if composingInput.isEmpty {
            return tables.startMask
        }
        let result = composingInput.utf8.withContiguousStorageIfAvailable { buf in
            computeContinuationMask(buf)
        }
        if let result {
            return result
        }
        // Rare non-contiguous bridged-string fallback
        var copy = composingInput
        copy.makeContiguousUTF8()
        return copy.utf8.withContiguousStorageIfAvailable { buf in
            computeContinuationMask(buf)
        } ?? 0
    }

    private static func computeContinuationMask(_ buf: UnsafeBufferPointer<UInt8>) -> UInt32 {
        let total = buf.count
        guard total > 0 else { return tables.startMask }
        // Restrict to the active segment after the last apostrophe separator.
        var start = total
        while start > 0 && buf[start - 1] != 39 {
            start -= 1
        }
        let n = total - start
        if n == 0 {
            return tables.startMask
        }
        // Supports arbitrary length up to 128 bytes via two-word bitset without allocation.
        if n > 127 { return 0 }
        var reachLo: UInt64 = 1
        var reachHi: UInt64 = 0
        @inline(__always) func isReachable(_ idx: Int) -> Bool {
            idx < 64 ? ((reachLo & (1 &<< UInt64(idx))) != 0) : ((reachHi & (1 &<< UInt64(idx - 64))) != 0)
        }
        @inline(__always) func markReachable(_ idx: Int) {
            if idx < 64 { reachLo |= (1 &<< UInt64(idx)) } else { reachHi |= (1 &<< UInt64(idx - 64)) }
        }

        let sylSet = tables.syllables
        let contMap = tables.continuations
        var mask: UInt32 = 0
        for i in 0..<n {
            guard isReachable(i) else { continue }
            let maxL = min(6, n - i)
            var code: UInt32 = 0
            for l in 1...maxL {
                let b = buf[start + i + l - 1]
                let lower = (b >= 65 && b <= 90) ? (b + 32) : b
                guard lower >= 97 && lower <= 122 else { return 0 }
                code = code * 27 + UInt32(lower - 96)
                if sylSet.contains(code) {
                    markReachable(i + l)
                }
                if i + l == n, let cont = contMap[code] {
                    mask |= cont
                }
            }
        }
        if isReachable(n) {
            mask |= tables.startMask
        }
        return mask
    }

    static func canContinue(composingInput: String, with letter: Character) -> Bool {
        let bit = letterBit(letter)
        guard bit != 0 else { return false }
        return (continuationMask(for: composingInput) & bit) != 0
    }

    static func distance(from point: CGPoint, to rect: CGRect) -> CGFloat {
        let dx = max(rect.minX - point.x, 0, point.x - rect.maxX)
        let dy = max(rect.minY - point.y, 0, point.y - rect.maxY)
        return hypot(dx, dy)
    }

    static func effectiveGapDistance(
        fromAdjustedPoint point: CGPoint,
        toFaceFrame faceFrame: CGRect,
        keyText: String?,
        continuationMask: UInt32,
        applyPinyinBias: Bool
    ) -> CGFloat {
        let rawDist = distance(from: point, to: faceFrame)
        guard applyPinyinBias,
              continuationMask != 0,
              let text = keyText,
              text.utf8.count == 1,
              let byte = text.utf8.first else {
            return rawDist
        }
        let lower = (byte >= 65 && byte <= 90) ? (byte + 32) : byte
        guard lower >= 97 && lower <= 122 else { return rawDist }
        let bit: UInt32 = 1 << UInt32(lower - 97)
        return (continuationMask & bit) != 0 ? (rawDist - continuationBonus) : rawDist
    }
}

// MARK: - Inline Voice Streaming Pop Queue, NDJSON Parser, MarkedText & Revert-to-Raw Specs

enum VoiceStage: String, Equatable, Sendable {
    case idle
    case listening
    case transcribing
    case polishing
    case done
}

// Smooth character-by-character pop-in queue aligned with desktop/Remote caption.go.
// Never collapses displayed text to zero on in-place ASR/polish revisions, and adapts
// pop cadence (1~3 chars per 35~50ms, faster on backlog) so words pop naturally.
struct VoicePopQueue: Equatable, Sendable {
    private(set) var stage: VoiceStage = .idle
    private(set) var rawText: String = ""
    private(set) var polishedDraft: String = ""
    private(set) var aiModel: String = ""
    private(set) var targetChars: [Character] = []
    private(set) var displayedChars: [Character] = []
    private(set) var nextStepAt: TimeInterval = 0

    var targetText: String { String(targetChars) }
    var displayedText: String { String(displayedChars) }
    var hasPendingChars: Bool { displayedChars.count < targetChars.count }
    var canSkipPolish: Bool { stage == .polishing && !rawText.isEmpty }
    var hasPolishedDraft: Bool { !polishedDraft.isEmpty }

    static func computePopStep(remaining: Int) -> (count: Int, delay: TimeInterval) {
        switch remaining {
        case ...0:
            return (0, 0)
        case 1...5:
            return (1, 0.048)
        case 6...14:
            return (1, 0.038)
        case 15...28:
            return (2, 0.036)
        case 29...56:
            return (3, 0.035)
        default:
            let n = min(remaining, max(3, (remaining + 14) / 15))
            return (n, 0.035)
        }
    }

    static func commonPrefixCount(_ a: [Character], _ b: [Character]) -> Int {
        let limit = min(a.count, b.count)
        var i = 0
        while i < limit && a[i] == b[i] {
            i += 1
        }
        return i
    }

    static func visualColumns(_ text: String) -> Int {
        var cols = 0
        for scalar in text.unicodeScalars {
            let v = scalar.value
            if (0x1100...0x115F).contains(v) ||
                ((0x2E80...0xA4CF).contains(v) && v != 0x303F) ||
                (0xAC00...0xD7A3).contains(v) ||
                (0xF900...0xFAFF).contains(v) ||
                (0xFE10...0xFE6F).contains(v) ||
                (0xFF00...0xFF60).contains(v) ||
                (0xFFE0...0xFFE6).contains(v) ||
                (0x1F300...0x1FAFF).contains(v) ||
                (0x20000...0x3FFFD).contains(v) {
                cols += 2
            } else {
                cols += 1
            }
        }
        return cols
    }

    // Formats formal AI model badge with "✦ " prefix, omitting " · <Provider>" when budget is tight.
    static func formatModelBadge(_ rawModel: String, maxCols: Int = 22) -> String {
        let trimmed = rawModel.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return "" }
        let full = "✦ " + trimmed
        guard maxCols > 0, visualColumns(full) > maxCols else { return full }
        if let dotRange = trimmed.range(of: " · ") {
            let modelOnly = String(trimmed[..<dotRange.lowerBound]).trimmingCharacters(in: .whitespacesAndNewlines)
            if !modelOnly.isEmpty {
                return "✦ " + modelOnly
            }
        }
        if let slashIdx = trimmed.lastIndex(of: "/") {
            let after = String(trimmed[trimmed.index(after: slashIdx)...]).trimmingCharacters(in: .whitespacesAndNewlines)
            if !after.isEmpty {
                return "✦ " + after
            }
        }
        return full
    }

    static func formatPolishingStatus(_ rawModel: String, maxCols: Int = 16) -> String {
        let badge = formatModelBadge(rawModel, maxCols: maxCols)
        return badge.isEmpty ? "✦ AI 润色中" : "\(badge) · 润色中"
    }

    mutating func reset() {
        stage = .idle
        rawText = ""
        polishedDraft = ""
        aiModel = ""
        targetChars = []
        displayedChars = []
        nextStepAt = 0
    }

    mutating func beginListening(now: TimeInterval) {
        reset()
        stage = .listening
        _ = now
    }

    mutating func updateLiveTranscript(_ text: String, now: TimeInterval) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        if stage == .idle { stage = .listening }
        rawText = trimmed
        setTarget(trimmed, now: now)
    }

    mutating func enterTranscribing(rawText: String?, now: TimeInterval) {
        stage = .transcribing
        if let raw = rawText?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty {
            self.rawText = raw
            setTarget(raw, now: now)
        }
    }

    mutating func enterPolishing(aiModel: String?, now: TimeInterval) {
        stage = .polishing
        if let model = aiModel?.trimmingCharacters(in: .whitespacesAndNewlines), !model.isEmpty {
            self.aiModel = model
        }
        // Keep existing recognized text visible during the brief handoff before first delta arrives.
        _ = now
    }

    mutating func appendPolishDelta(_ chunk: String, now: TimeInterval) {
        guard !chunk.isEmpty else { return }
        if stage != .polishing { stage = .polishing }
        polishedDraft += chunk
        // Never shrink or reset an already-displayed raw transcript back to 1 character when
        // streaming polish deltas begin; keep rawText steady in the input box and swap atomically on finish().
        let hasStableSource = !rawText.isEmpty || !displayedChars.isEmpty || !targetChars.isEmpty
        if !hasStableSource {
            let trimmed = polishedDraft.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty {
                setTarget(trimmed, now: now)
            }
        }
    }

    mutating func updatePolishedDraft(_ fullDraft: String, now: TimeInterval) {
        if stage != .polishing { stage = .polishing }
        polishedDraft = fullDraft
        let hasStableSource = !rawText.isEmpty || !displayedChars.isEmpty || !targetChars.isEmpty
        if !hasStableSource {
            let trimmed = fullDraft.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty {
                setTarget(trimmed, now: now)
            }
        }
    }

    @discardableResult
    mutating func skipPolish() -> String? {
        guard canSkipPolish else { return nil }
        stage = .done
        let raw = rawText
        targetChars = Array(raw)
        displayedChars = targetChars
        nextStepAt = 0
        return raw
    }

    mutating func finish(finalText: String, rawText: String?, aiModel: String?) {
        stage = .done
        if let raw = rawText?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty {
            self.rawText = raw
        }
        if let model = aiModel?.trimmingCharacters(in: .whitespacesAndNewlines), !model.isEmpty {
            self.aiModel = model
        }
        targetChars = Array(finalText)
        displayedChars = targetChars
        nextStepAt = 0
    }

    private mutating func setTarget(_ next: String, now: TimeInterval) {
        let nextChars = Array(next)
        let prefix = Self.commonPrefixCount(displayedChars, nextChars)
        if prefix < displayedChars.count {
            // In-place revision (e.g. ASR homophone fix or polish rewriting earlier phrase):
            // preserve displayed length instead of rewinding to 0/prefix so text never flickers.
            let keep = min(displayedChars.count, nextChars.count)
            displayedChars = Array(nextChars.prefix(keep))
        }
        targetChars = nextChars
        if displayedChars.count < targetChars.count {
            if nextStepAt == 0 {
                nextStepAt = now
            }
        } else {
            nextStepAt = 0
        }
    }

    // Advances the pop queue at `now`. Returns whether displayedText changed and the
    // delay until the next step (nil when caught up).
    mutating func step(now: TimeInterval) -> (changed: Bool, nextDelay: TimeInterval?) {
        let remaining = targetChars.count - displayedChars.count
        guard remaining > 0 else {
            nextStepAt = 0
            return (false, nil)
        }
        if nextStepAt > now {
            return (false, nextStepAt - now)
        }
        let (count, delay) = Self.computePopStep(remaining: remaining)
        guard count > 0 else {
            nextStepAt = 0
            return (false, nil)
        }
        let nextEnd = min(targetChars.count, displayedChars.count + count)
        displayedChars.append(contentsOf: targetChars[displayedChars.count..<nextEnd])
        if displayedChars.count < targetChars.count {
            nextStepAt = now + delay
            return (true, delay)
        } else {
            nextStepAt = 0
            return (true, nil)
        }
    }
}

// Pure NDJSON line parser matching /api/compute/dictate & /api/compute/shared-dictate?action=stop.
// 100% backward compatible with older Macs emitting only delta + ok/text or a single JSON object.
struct InlineVoiceNDJSONResult: Equatable, Sendable {
    let text: String
    let rawText: String?
    let aiModel: String?
    let polished: Bool
}

enum InlineVoiceNDJSONEvent: Equatable, Sendable {
    case phase(name: String, rawText: String?, aiModel: String?)
    case delta(String)
    case terminal(InlineVoiceNDJSONResult)
}

struct InlineVoiceNDJSONParser {
    private var buffer = Data()
    private(set) var invalid = false
    private(set) var terminalResult: InlineVoiceNDJSONResult?
    private(set) var latestRawText: String?
    private(set) var latestAIModel: String?
    private var sawDelta = false

    mutating func feed(_ data: Data) -> [InlineVoiceNDJSONEvent] {
        buffer.append(data)
        var events = [InlineVoiceNDJSONEvent]()
        while let end = buffer.firstIndex(of: 10) {
            if let ev = consumeLine(buffer[..<end]) {
                events.append(ev)
            }
            buffer.removeSubrange(...end)
        }
        return events
    }

    mutating func finish() -> [InlineVoiceNDJSONEvent] {
        var events = [InlineVoiceNDJSONEvent]()
        if !buffer.isEmpty {
            if let ev = consumeLine(buffer) {
                events.append(ev)
            }
            buffer.removeAll()
        }
        return events
    }

    private mutating func consumeLine(_ line: Data) -> InlineVoiceNDJSONEvent? {
        guard !invalid, !line.isEmpty else { return nil }
        var slice = line
        while let last = slice.last, last == 13 || last == 32 || last == 9 {
            slice = slice.dropLast()
        }
        guard !slice.isEmpty else { return nil }
        guard terminalResult == nil,
              let json = (try? JSONSerialization.jsonObject(with: slice)) as? [String: Any] else {
            invalid = true
            return nil
        }
        if let ok = json["ok"] as? Bool {
            guard ok else {
                invalid = true
                return nil
            }
            let finalText = (json["finalText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            let plainText = (json["text"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            guard let resolved = finalText ?? plainText else {
                invalid = true
                return nil
            }
            let raw = (json["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? latestRawText
            let model = (json["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? latestAIModel
            let polished: Bool
            if let explicit = json["polished"] as? Bool {
                polished = explicit
            } else if let raw, !raw.isEmpty {
                polished = sawDelta && raw != resolved
            } else {
                polished = false
            }
            let res = InlineVoiceNDJSONResult(text: resolved, rawText: raw, aiModel: model, polished: polished)
            terminalResult = res
            return .terminal(res)
        }
        if let chunk = json["delta"] as? String {
            sawDelta = true
            return .delta(chunk)
        }
        if let phase = json["phase"] as? String, !phase.isEmpty {
            let raw = (json["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            let model = (json["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            if let raw { latestRawText = raw }
            if let model { latestAIModel = model }
            return .phase(name: phase, rawText: raw, aiModel: model)
        }
        invalid = true
        return nil
    }
}

// Pure state machine for Scheme B inline setMarkedText lifecycle:
// guarantees zero double-write on commit, zero residue on cancel, and zero corruption
// when the user switches input fields or creates a selection mid-dictation.
enum InlineVoiceProxyAction: Equatable, Sendable {
    case setMarkedText(String)
    case clearMarkedText
    case insertText(String)
}

enum InlineVoiceCommitOutcome: Equatable, Sendable {
    case committedInline(actions: [InlineVoiceProxyAction])
    case fallbackRecoveryBar(text: String)
}

struct InlineVoiceEditTracker: Equatable, Sendable {
    // Low-frequency host setMarkedText sync cadence while speaking/previewing:
    // decouples 35-50ms VoiceDeckView caption animation from host XPC markedText writes
    // (~25 writes/sec -> ~1.4 writes/sec) to avoid triggering iOS Shake-to-Undo in iMessage.
    static let inlinePreviewSyncInterval: TimeInterval = 0.70
    static let inlinePreviewPunctuationMinInterval: TimeInterval = 0.25

    private(set) var originFingerprint: String?
    private(set) var originDocumentID: UUID?
    private(set) var inlineEligible: Bool = false
    private(set) var markedActive: Bool = false
    private(set) var lastMarkedText: String = ""
    private(set) var previousMarkedText: String = ""
    private(set) var lastMarkedSyncAt: TimeInterval = 0

    static func endsWithSentencePunctuation(_ text: String) -> Bool {
        guard let last = text.last else { return false }
        return last == "。" || last == "！" || last == "？" ||
            last == "." || last == "!" || last == "?" ||
            last == "\n" || last == "\r\n"
    }

    mutating func reset() {
        originFingerprint = nil
        originDocumentID = nil
        inlineEligible = false
        markedActive = false
        lastMarkedText = ""
        previousMarkedText = ""
        lastMarkedSyncAt = 0
    }

    mutating func beginSession(
        originFingerprint: String?,
        originDocumentID: UUID?,
        isSecure: Bool,
        hasSelection: Bool
    ) {
        self.originFingerprint = originFingerprint
        self.originDocumentID = originDocumentID
        self.markedActive = false
        self.lastMarkedText = ""
        self.previousMarkedText = ""
        self.lastMarkedSyncAt = 0
        self.inlineEligible = !isSecure && originFingerprint != nil && !hasSelection
    }

    func remainingInlineSyncDelay(for displayed: String, now: TimeInterval) -> TimeInterval? {
        guard inlineEligible, !displayed.isEmpty else { return nil }
        if !markedActive {
            return 0
        }
        if lastMarkedText == displayed {
            return nil
        }
        let targetInterval = Self.endsWithSentencePunctuation(displayed)
            ? Self.inlinePreviewPunctuationMinInterval
            : Self.inlinePreviewSyncInterval
        let elapsed = now - lastMarkedSyncAt
        if elapsed >= targetInterval {
            return 0
        }
        return max(0, targetInterval - elapsed)
    }

    mutating func updateInlinePreview(
        _ displayed: String,
        now: TimeInterval,
        force: Bool = false,
        isSecure: Bool,
        currentDocumentID: UUID?,
        matchesOrigin: Bool,
        hasSelection: Bool
    ) -> InlineVoiceProxyAction? {
        guard inlineEligible else { return nil }
        if isSecure || currentDocumentID != originDocumentID {
            // Document switched or became secure: reset local state ONLY, never delete new field text.
            inlineEligible = false
            markedActive = false
            lastMarkedText = ""
            previousMarkedText = ""
            lastMarkedSyncAt = 0
            return nil
        }
        if hasSelection || !matchesOrigin {
            inlineEligible = false
            markedActive = false
            lastMarkedText = ""
            previousMarkedText = ""
            lastMarkedSyncAt = 0
            return nil
        }
        guard !displayed.isEmpty else {
            if markedActive {
                previousMarkedText = lastMarkedText
                markedActive = false
                lastMarkedText = ""
                lastMarkedSyncAt = 0
                return .clearMarkedText
            }
            return nil
        }
        if markedActive && lastMarkedText == displayed {
            return nil
        }
        if markedActive && !force {
            let elapsed = now - lastMarkedSyncAt
            let reachedRegularCadence = elapsed >= Self.inlinePreviewSyncInterval
            let reachedPunctuationCadence = Self.endsWithSentencePunctuation(displayed) &&
                elapsed >= Self.inlinePreviewPunctuationMinInterval
            if !reachedRegularCadence && !reachedPunctuationCadence {
                return nil
            }
        }
        previousMarkedText = lastMarkedText
        markedActive = true
        lastMarkedText = displayed
        lastMarkedSyncAt = now
        return .setMarkedText(displayed)
    }

    mutating func updateInlinePreview(
        _ displayed: String,
        isSecure: Bool,
        currentDocumentID: UUID?,
        matchesOrigin: Bool,
        hasSelection: Bool
    ) -> InlineVoiceProxyAction? {
        updateInlinePreview(
            displayed,
            now: lastMarkedSyncAt + Self.inlinePreviewSyncInterval,
            force: true,
            isSecure: isSecure,
            currentDocumentID: currentDocumentID,
            matchesOrigin: matchesOrigin,
            hasSelection: hasSelection
        )
    }

    // Atomic final delivery: always clears markedText before insertText (zero double-write),
    // or falls back to recovery bar when document/origin/selection diverged.
    mutating func commit(
        finalText: String,
        isSecure: Bool,
        currentDocumentID: UUID?,
        matchesOrigin: Bool,
        hasSelection: Bool
    ) -> InlineVoiceCommitOutcome {
        let wasMarked = markedActive
        let sameDoc = (originDocumentID == nil || currentDocumentID == originDocumentID)
        inlineEligible = false
        markedActive = false
        lastMarkedText = ""
        previousMarkedText = ""
        lastMarkedSyncAt = 0
        guard !isSecure, sameDoc, matchesOrigin, !hasSelection else {
            return .fallbackRecoveryBar(text: finalText)
        }
        if wasMarked {
            return .committedInline(actions: [.clearMarkedText, .insertText(finalText)])
        }
        return .committedInline(actions: [.insertText(finalText)])
    }

    mutating func cancel(
        currentDocumentID: UUID?,
        matchesOrigin: Bool,
        hasSelection: Bool
    ) -> [InlineVoiceProxyAction] {
        let wasMarked = markedActive
        let sameDoc = (originDocumentID != nil && currentDocumentID == originDocumentID)
        reset()
        if wasMarked && sameDoc && matchesOrigin && !hasSelection {
            return [.clearMarkedText]
        }
        return []
    }

    // Handles external textDidChange / selectionDidChange callbacks while voice is active.
    // Never clears host text; only drops local inline tracking if user switched documents
    // or manually moved cursor/selection outside our own self-edit window.
    mutating func handleExternalChange(
        sameDocument: Bool,
        matchesOrigin: Bool,
        hasSelection: Bool,
        withinSelfEditWindow: Bool
    ) {
        if !sameDocument {
            inlineEligible = false
            markedActive = false
            lastMarkedText = ""
            lastMarkedSyncAt = 0
            return
        }
        if withinSelfEditWindow {
            return
        }
        if hasSelection || !matchesOrigin {
            inlineEligible = false
            markedActive = false
            lastMarkedText = ""
            lastMarkedSyncAt = 0
        }
    }
}

// Lightweight post-polish "✦ 已润色 · 用原稿" micro-pill state machine (6s expiry, dismiss on next key).
struct RevertToRawState: Equatable, Sendable {
    static let displayDuration: TimeInterval = 6.0

    let finalText: String
    let rawText: String
    let aiModel: String
    let documentID: UUID?
    let expiresAt: TimeInterval
    let appliedStyleRaw: String

    var isSameText: Bool { finalText == rawText }

    static func make(
        finalText: String,
        rawText: String?,
        polished: Bool,
        aiModel: String?,
        documentID: UUID?,
        now: TimeInterval,
        allowSameText: Bool = false,
        appliedStyleRaw: String = ""
    ) -> RevertToRawState? {
        guard polished || allowSameText, !finalText.isEmpty,
              let raw = rawText?.trimmingCharacters(in: .whitespacesAndNewlines),
              !raw.isEmpty else {
            return nil
        }
        if !allowSameText && raw == finalText {
            return nil
        }
        return RevertToRawState(
            finalText: finalText,
            rawText: raw,
            aiModel: aiModel?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "",
            documentID: documentID,
            expiresAt: now + displayDuration,
            appliedStyleRaw: appliedStyleRaw
        )
    }

    func isExpired(now: TimeInterval) -> Bool {
        now >= expiresAt
    }

    // Safely verifies document + cursor tail before returning exact deleteBackward count & rawText.
    func resolveRevert(
        currentDocumentID: UUID?,
        beforeInput: String?,
        hasSelection: Bool,
        now: TimeInterval
    ) -> (deleteCount: Int, replacement: String)? {
        guard !isExpired(now: now),
              !hasSelection,
              currentDocumentID == documentID else {
            return nil
        }
        if let before = beforeInput, !before.isEmpty {
            if before.count >= finalText.count {
                guard before.hasSuffix(finalText) else { return nil }
            } else {
                // UITextDocumentProxy may truncate very long beforeInput to trailing context.
                guard finalText.hasSuffix(before) else { return nil }
            }
        }
        return (finalText.count, rawText)
    }
}

// MARK: - Voice Deck Telemetry, Desktop-Capsule Sync Formatting & First-Time Background Mic Guide

struct VoiceDeckRouteTelemetry: Equatable, Sendable {
    var stt: String = ""
    var sttModel: String = ""
    var sttLabel: String = ""
    var aiConfigured: Bool? = nil
    var aiProvider: String = ""
    var aiModel: String = ""
    var aiModelFull: String = ""
    var aiSessionTurns: Int = 0
    var aiSessionInputTokens: Int = 0
    var aiSessionCachePct: Int = -1
    var capsulePhase: String = ""
    var capsuleStage: String = ""
    var capsuleStageDetail: String = ""
    var sharedMicActive: Bool = false

    static func parse(from json: [String: Any]) -> VoiceDeckRouteTelemetry {
        func str(_ key: String) -> String {
            (json[key] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        }
        func optInt(_ key: String) -> Int? {
            if let v = json[key] as? Int { return v }
            if let n = json[key] as? NSNumber, !(json[key] is Bool) { return n.intValue }
            return nil
        }
        return VoiceDeckRouteTelemetry(
            stt: str("stt"),
            sttModel: str("sttModel"),
            sttLabel: str("sttLabel"),
            aiConfigured: (json["aiConfigured"] as? Bool) ?? (json["ai"] as? Bool),
            aiProvider: str("aiProvider"),
            aiModel: str("aiModel"),
            aiModelFull: str("aiModelFull"),
            aiSessionTurns: max(0, optInt("aiSessionTurns") ?? 0),
            aiSessionInputTokens: max(0, optInt("aiSessionInputTokens") ?? 0),
            aiSessionCachePct: optInt("aiSessionCachePct") ?? -1,
            capsulePhase: str("capsulePhase"),
            capsuleStage: str("capsuleStage"),
            capsuleStageDetail: str("capsuleStageDetail"),
            sharedMicActive: json["sharedMicActive"] as? Bool ?? false
        )
    }

    mutating func merge(from json: [String: Any]) {
        func nonEmpty(_ key: String) -> String? {
            guard let raw = json[key] as? String else { return nil }
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            return trimmed.isEmpty ? nil : trimmed
        }
        func optInt(_ key: String) -> Int? {
            if let v = json[key] as? Int { return v }
            if let n = json[key] as? NSNumber, !(json[key] is Bool) { return n.intValue }
            return nil
        }
        if let v = nonEmpty("stt") { stt = v }
        if let v = nonEmpty("sttModel") { sttModel = v }
        if let v = nonEmpty("sttLabel") { sttLabel = v }
        if let v = (json["aiConfigured"] as? Bool) ?? (json["ai"] as? Bool) { aiConfigured = v }
        if let v = nonEmpty("aiProvider") { aiProvider = v }
        if let v = nonEmpty("aiModel") { aiModel = v }
        if let v = nonEmpty("aiModelFull") { aiModelFull = v }
        if let v = optInt("aiSessionTurns") { aiSessionTurns = max(0, v) }
        if let v = optInt("aiSessionInputTokens") { aiSessionInputTokens = max(0, v) }
        if let v = optInt("aiSessionCachePct") { aiSessionCachePct = v }
        if let v = nonEmpty("capsulePhase") { capsulePhase = v }
        if let v = nonEmpty("capsuleStage") { capsuleStage = v }
        if let v = nonEmpty("capsuleStageDetail") { capsuleStageDetail = v }
        if let v = json["sharedMicActive"] as? Bool { sharedMicActive = v }
    }
}

enum BackgroundMicGuideSpec {
    static let defaultsKey = "voiceDeckBgMicGuideSeen"

    static func shouldShow(
        hasSeenGuide: Bool,
        isArmed: Bool,
        sharedActive: Bool,
        hasFullAccess: Bool,
        hasHosts: Bool
    ) -> Bool {
        guard hasFullAccess, hasHosts else { return false }
        guard !hasSeenGuide, !isArmed, !sharedActive else { return false }
        return true
    }
}

enum VoiceDeckTelemetryFormatter {
    struct AIHUDResult: Equatable, Sendable {
        let text: String
        let isActive: Bool
    }

    static func normalizeSTTEngine(_ raw: String) -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return "" }
        switch trimmed.lowercased() {
        case "sglang_omni", "sglang-omni", "sglang":
            return "sglang-omni"
        case "apple_speech", "apple-speech", "apple", "applespeech":
            return "Apple 语音"
        case "omlx":
            return "oMLX"
        case "whisper_cpp", "whisper.cpp", "whisper":
            return "Whisper"
        case "sherpa_onnx", "sherpa-onnx", "sherpa":
            return "Sherpa ONNX"
        case "openai_compatible", "compatible", "openai":
            return "云端语音"
        default:
            return trimmed
        }
    }

    static func formatCompactTokens(_ tokens: Int) -> String {
        guard tokens > 0 else { return "" }
        if tokens < 1000 {
            return "\(tokens)"
        }
        if tokens < 100_000 {
            let k = Double(tokens) / 1000.0
            let formatted = String(format: "%.1fk", k)
            if formatted.hasSuffix(".0k") {
                return "\(tokens / 1000)k"
            }
            return formatted
        }
        if tokens < 1_000_000 {
            return "\(tokens / 1000)k"
        }
        return String(format: "%.1fM", Double(tokens) / 1_000_000.0)
    }

    static func formatHostPill(
        hostName: String?,
        hasFullAccess: Bool,
        hasHosts: Bool,
        isConnected: Bool,
        isDiscovering: Bool,
        isLocal: Bool,
        latencyMs: Int,
        maxCols: Int = 28,
        isHostProxy: Bool = false
    ) -> String {
        guard hasFullAccess else { return "未开启完全访问" }
        guard hasHosts else { return "未配对电脑" }
        let cleanName = (hostName?.trimmingCharacters(in: .whitespacesAndNewlines)).flatMap { $0.isEmpty ? nil : $0 } ?? "电脑"
        guard isConnected else {
            return isDiscovering ? "\(cleanName) · 探测中" : "\(cleanName) · 离线"
        }
        let routeWide = isHostProxy ? "宿主通道" : (isLocal ? "局域网直连" : "在线")
        let routeShort = isHostProxy ? "宿主" : (isLocal ? "局域网" : "在线")
        let lat = latencyMs > 0 ? "\(latencyMs)ms" : ""

        var candidates = [String]()
        if isHostProxy {
            candidates.append("\(cleanName) · 宿主通道")
            candidates.append("\(cleanName) · 宿主")
            candidates.append(cleanName)
        } else {
            if !lat.isEmpty {
                candidates.append("\(cleanName) · \(routeWide) · \(lat)")
                candidates.append("\(cleanName) · \(routeShort) · \(lat)")
            }
            candidates.append("\(cleanName) · \(routeWide)")
            candidates.append("\(cleanName) · \(routeShort)")
            candidates.append(cleanName)
        }

        guard maxCols > 0 else { return candidates[0] }
        for c in candidates where VoicePopQueue.visualColumns(c) <= maxCols {
            return c
        }
        return candidates.last ?? cleanName
    }

    static func resolveSTTDisplay(_ telemetry: VoiceDeckRouteTelemetry) -> String {
        let explicit = telemetry.sttLabel.trimmingCharacters(in: .whitespacesAndNewlines)
        if !explicit.isEmpty {
            return explicit
        }
        let engine = normalizeSTTEngine(telemetry.stt)
        let model = telemetry.sttModel.trimmingCharacters(in: .whitespacesAndNewlines)
        if !engine.isEmpty && !model.isEmpty {
            if engine.caseInsensitiveCompare(model) == .orderedSame {
                return engine
            }
            return "\(engine) · \(model)"
        }
        if !model.isEmpty { return model }
        if !engine.isEmpty { return engine }
        return ""
    }

    static func formatSTTPill(
        telemetry: VoiceDeckRouteTelemetry,
        hasFullAccess: Bool,
        hasHosts: Bool,
        isConnected: Bool,
        maxCols: Int = 28
    ) -> String {
        guard hasFullAccess, hasHosts else { return "未连接语音引擎" }
        let resolved = resolveSTTDisplay(telemetry)
        let full = resolved.isEmpty ? (isConnected ? "电脑语音引擎" : "等待连接") : resolved
        guard maxCols > 0, VoicePopQueue.visualColumns(full) > maxCols else { return full }
        if let dotRange = full.range(of: " · ") {
            let modelPart = String(full[dotRange.upperBound...]).trimmingCharacters(in: .whitespacesAndNewlines)
            if !modelPart.isEmpty && VoicePopQueue.visualColumns(modelPart) <= maxCols {
                return modelPart
            }
            let enginePart = String(full[..<dotRange.lowerBound]).trimmingCharacters(in: .whitespacesAndNewlines)
            if !enginePart.isEmpty && VoicePopQueue.visualColumns(enginePart) <= maxCols {
                return enginePart
            }
            if !modelPart.isEmpty { return modelPart }
        }
        return full
    }

    static var isDebugBuild: Bool {
        let mode = (Bundle.main.object(forInfoDictionaryKey: "MypelessBuildMode") as? String)?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        return mode != "release"
    }

    // Mirrors desktop canvas_line.go formatCodexHUD 4-tier progressive width adaptation:
    // Tier 1 (wide):          ✦ GPT-6 Luna · Codex · 3 轮 · 4.8k · 96%
    // Tier 2 (medium):        ✦ GPT-6 Luna · 3 轮 · 4.8k · 96%
    // Tier 3 (medium-narrow): ✦ GPT-6 Luna · 96%
    // Tier 4 (narrow):        ✦ GPT-6 Luna
    // Release builds keep only the model name and hide turns/tokens/cache%.
    // Strictly distinguishes aiSessionCachePct == -1 (unknown -> omitted) vs 0 (known -> "0%").
    static func formatAIHUD(
        telemetry: VoiceDeckRouteTelemetry,
        isConnected: Bool,
        maxCols: Int = 44,
        includeSessionMetrics: Bool = isDebugBuild
    ) -> AIHUDResult {
        if telemetry.aiConfigured == false {
            return AIHUDResult(text: "仅转写", isActive: false)
        }

        let cleanFull = telemetry.aiModelFull.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanModel = telemetry.aiModel.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanProvider = telemetry.aiProvider.trimmingCharacters(in: .whitespacesAndNewlines)

        let identityWithProv: String
        let modelOnly: String
        if !cleanModel.isEmpty && !cleanProvider.isEmpty &&
            cleanModel.caseInsensitiveCompare(cleanProvider) != .orderedSame {
            identityWithProv = "\(cleanModel) · \(cleanProvider)"
            modelOnly = cleanModel
        } else if !cleanFull.isEmpty {
            identityWithProv = cleanFull
            if let dotRange = cleanFull.range(of: " · ") {
                let head = String(cleanFull[..<dotRange.lowerBound]).trimmingCharacters(in: .whitespacesAndNewlines)
                modelOnly = head.isEmpty ? cleanFull : head
            } else {
                modelOnly = cleanFull
            }
        } else if !cleanModel.isEmpty {
            identityWithProv = cleanModel
            modelOnly = cleanModel
        } else if !cleanProvider.isEmpty {
            identityWithProv = cleanProvider
            modelOnly = cleanProvider
        } else {
            if telemetry.aiConfigured == true {
                let wide = "✦ AI 润色就绪"
                let short = "✦ AI 就绪"
                if maxCols > 0 && VoicePopQueue.visualColumns(wide) > maxCols {
                    return AIHUDResult(text: short, isActive: true)
                }
                return AIHUDResult(text: wide, isActive: true)
            }
            return AIHUDResult(text: isConnected ? "AI 状态未知" : "仅转写", isActive: false)
        }

        if !includeSessionMetrics {
            let label = modelOnly.isEmpty ? identityWithProv : modelOnly
            return AIHUDResult(text: "✦ \(label)", isActive: true)
        }

        let turnsText = telemetry.aiSessionTurns > 0 ? "\(telemetry.aiSessionTurns) 轮" : ""
        let tokensText = formatCompactTokens(telemetry.aiSessionInputTokens)
        // Strict unknown (-1) vs known 0% distinction
        let cacheText: String
        if telemetry.aiSessionCachePct >= 0 {
            let clamped = min(100, telemetry.aiSessionCachePct)
            cacheText = "\(clamped)%"
        } else {
            cacheText = ""
        }

        func joinParts(_ parts: [String]) -> String {
            "✦ " + parts.filter { !$0.isEmpty }.joined(separator: " · ")
        }

        var tiers = [String]()
        // Tier 1: full identity + all available session metrics
        tiers.append(joinParts([identityWithProv, turnsText, tokensText, cacheText]))
        // Tier 2: drop provider, keep model + all available session metrics
        if modelOnly != identityWithProv {
            tiers.append(joinParts([modelOnly, turnsText, tokensText, cacheText]))
        }
        // Tier 3: model + cache% (or model + turns when cache unknown)
        if !cacheText.isEmpty {
            tiers.append(joinParts([modelOnly, cacheText]))
        } else if !turnsText.isEmpty {
            tiers.append(joinParts([modelOnly, turnsText]))
        }
        // Tier 4: model only
        tiers.append(joinParts([modelOnly]))

        guard maxCols > 0 else {
            return AIHUDResult(text: tiers[0], isActive: true)
        }
        for candidate in tiers where VoicePopQueue.visualColumns(candidate) <= maxCols {
            return AIHUDResult(text: candidate, isActive: true)
        }
        return AIHUDResult(text: tiers.last ?? "✦ \(modelOnly)", isActive: true)
    }

    static func shortSTTModel(from telemetry: VoiceDeckRouteTelemetry) -> String {
        let model = telemetry.sttModel.trimmingCharacters(in: .whitespacesAndNewlines)
        if !model.isEmpty { return model }
        let label = resolveSTTDisplay(telemetry)
        if let dotRange = label.range(of: " · ") {
            let right = String(label[dotRange.upperBound...]).trimmingCharacters(in: .whitespacesAndNewlines)
            if !right.isEmpty { return right }
        }
        return label
    }

    static func shortAIModel(from telemetry: VoiceDeckRouteTelemetry, overrideModel: String? = nil) -> String {
        if let ov = overrideModel?.trimmingCharacters(in: .whitespacesAndNewlines), !ov.isEmpty {
            if let dotRange = ov.range(of: " · ") {
                let left = String(ov[..<dotRange.lowerBound]).trimmingCharacters(in: .whitespacesAndNewlines)
                if !left.isEmpty { return left }
            }
            return ov
        }
        let m = telemetry.aiModel.trimmingCharacters(in: .whitespacesAndNewlines)
        if !m.isEmpty { return m }
        let full = telemetry.aiModelFull.trimmingCharacters(in: .whitespacesAndNewlines)
        if let dotRange = full.range(of: " · ") {
            let left = String(full[..<dotRange.lowerBound]).trimmingCharacters(in: .whitespacesAndNewlines)
            if !left.isEmpty { return left }
        }
        return full
    }
}

enum VoiceDeckStreamingSpec {
    // High-frequency preview cadence keeping phone caption streaming aligned with PC capsule.
    static let sharedMicPreviewInterval: TimeInterval = 0.55
    static let localMicPreviewInterval: TimeInterval = 0.75
    static let hostMicPreviewInterval: TimeInterval = 0.75
    static let recordingTickInterval: TimeInterval = 0.20
}

enum VoiceDeckStageMode: Equatable, Sendable {
    case spectrum
    case liveCaption
    case recovery
}

enum VoiceDeckStageSpec {
    static func resolveMode(
        isActiveSession: Bool,
        liveCaptionText: String,
        hasPending: Bool,
        hasBuffered: Bool,
        needsGuide: Bool,
        hasIdleFeedback: Bool
    ) -> VoiceDeckStageMode {
        if hasPending || hasBuffered || needsGuide || hasIdleFeedback {
            return .recovery
        }
        if isActiveSession && !liveCaptionText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return .liveCaption
        }
        return .spectrum
    }
}

// MARK: - Synced Clipboard Top-Strip Capsule Spec

enum SyncedClipboardCapsuleSpec {
    static let defaultOriginName = "Mac"

    struct Formatted: Equatable, Sendable {
        let preferredTitles: [String]
        let compactTitles: [String]
        let accessibilityLabel: String
    }

    static func sanitizeSingleLine(_ text: String, maxChars: Int) -> String {
        let limit = maxChars > 0 ? maxChars : 24
        var out = ""
        out.reserveCapacity(min(text.count, limit + 1))
        var pendingSpace = false
        var count = 0
        for ch in text {
            if ch.isWhitespace || ch.isNewline {
                if count > 0 { pendingSpace = true }
                continue
            }
            if pendingSpace {
                if count + 1 >= limit {
                    out.append("…")
                    return out
                }
                out.append(" ")
                count += 1
                pendingSpace = false
            }
            if count >= limit {
                out.append("…")
                return out
            }
            out.append(ch)
            count += 1
        }
        return out
    }

    static func normalizedOrigin(_ originName: String) -> String {
        let trimmed = originName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return defaultOriginName }
        return sanitizeSingleLine(trimmed, maxChars: 12)
    }

    static func format(originName: String, preview: String, text: String = "") -> Formatted {
        let origin = normalizedOrigin(originName)
        let source = preview.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? text : preview
        let fullSnippet = sanitizeSingleLine(source, maxChars: 24)
        let medSnippet = sanitizeSingleLine(source, maxChars: 16)
        let shortSnippet = sanitizeSingleLine(source, maxChars: 10)

        var preferred = [String]()
        var compact = [String]()
        if !fullSnippet.isEmpty {
            preferred.append("📋 \(origin): \(fullSnippet)")
            if medSnippet != fullSnippet {
                preferred.append("📋 \(origin): \(medSnippet)")
            }
            compact.append("📋 \(origin): \(shortSnippet)")
        }
        preferred.append("📋 \(origin)")
        compact.append("📋 \(origin)")

        let a11y = fullSnippet.isEmpty
            ? "粘贴来自\(origin)的剪贴板"
            : "粘贴来自\(origin)的剪贴板：\(fullSnippet)"
        return Formatted(
            preferredTitles: preferred,
            compactTitles: compact,
            accessibilityLabel: a11y
        )
    }
}

enum KeyPage: Equatable {
    case letters
    case numbers
    case symbols
    case numpad(InputFieldProfile.NumpadAccessory)

    func rows(chinese: Bool) -> [[String]] {
        switch self {
        case .letters: return KeyboardLayoutSpec.letterRows
        case .numbers: return KeyboardLayoutSpec.numberRows(chinese: chinese)
        case .symbols: return KeyboardLayoutSpec.symbolRows(chinese: chinese)
        case .numpad: return KeyboardLayoutSpec.numpadRows
        }
    }

    var isNumpad: Bool {
        if case .numpad = self { return true }
        return false
    }
}

enum KeyStroke: Equatable {
    case type(String), compoundPunctuation, shift, page(KeyPage), phoneSymbols, delete, globe, language, space, enter

    var showsPopup: Bool {
        switch self {
        case .type, .compoundPunctuation: return true
        default: return false
        }
    }

    var isRolloverEligible: Bool {
        switch self {
        case .type, .compoundPunctuation, .space: return true
        default: return false
        }
    }
}

extension KeyPage {
    func strokes(chinese: Bool, composing: Bool, secure: Bool, globe: Bool) -> [[KeyStroke]] {
        let page = self
        var layout = page.rows(chinese: chinese).map { $0.map { KeyStroke.type($0) } }
        switch page {
        case .numpad(let accessory):
            var bottom = [KeyStroke]()
            if globe { bottom.append(.globe) }
            bottom.append(.page(.letters))
            switch accessory {
            case .letters: break
            case .decimal: bottom.append(.type("."))
            case .phoneSymbols: bottom.append(.phoneSymbols)
            }
            bottom += [.type("0"), .delete, .enter]
            layout.append(bottom)
        case .letters, .numbers, .symbols:
            let row2Left: KeyStroke
            if page == .letters {
                // Keep clean Shift key in Chinese idle mode; only switch to "'" separator while composing pinyin.
                row2Left = (chinese && composing) ? .type("'") : .shift
            } else {
                row2Left = .page(page == .numbers ? .symbols : .numbers)
            }
            layout[2].insert(row2Left, at: 0)
            layout[2].append(.delete)
            var bottom: [KeyStroke] = [.page(page == .letters ? .numbers : .letters)]
            if globe { bottom.append(.globe) }
            bottom += [.compoundPunctuation, .space]
            if !secure { bottom.append(.language) }
            bottom.append(.enter)
            layout.append(bottom)
        }

        return layout
    }

    static func face(in bounds: CGRect) -> CGRect {
        let compact = bounds.height < 51
        let dx: CGFloat = bounds.width < 32 ? 1.8 : 2.8
        let dy: CGFloat = compact
            ? max(2.4, min(3.6, bounds.height * 0.07))
            : max(4.2, min(6.2, bounds.height / 11.8))
        return bounds.insetBy(dx: dx, dy: dy)
    }

    func geometry(_ rows: [[KeyStroke]], size: CGSize, globe: Bool, secure: Bool) -> [[KeyRegion]] {
        let page = self
        let width = size.width
        let rowH = size.height / 4
        var result = [[KeyRegion]]()
        for (index, row) in rows.enumerated() {
            let inset = (index == 1 && page == .letters) ? width * 0.05 : 0
            var x = inset
            var regions = [KeyRegion]()
            for (col, cell) in row.enumerated() {
                let w: CGFloat
                if isNumpad {
                    let third = width / 3
                    let zero = row.count - 3
                    if index < 3 || col == zero {
                        w = third
                    } else if col < zero {
                        let first: CGFloat = globe ? 0.44 : 0.47
                        w = zero == 2 ? third * (col == 0 ? first : 1 - first) : third / CGFloat(zero)
                    } else {
                        w = third * (col == zero + 1 ? 0.46 : 0.54)
                    }
                } else {
                    switch cell {
                    case .enter: w = width * (globe ? 0.21 : 0.22)
                    case .language: w = width * 0.11
                    case .compoundPunctuation: w = width * (globe ? 0.095 : 0.10)
                    case .space: w = width * ((globe ? 0.355 : 0.42) + (secure ? 0.11 : 0))
                    case .type("'") where page == .letters: w = width * 0.15
                    case .globe: w = width * 0.105
                    case .page where index == 3: w = width * (globe ? 0.125 : 0.15)
                    case .shift, .page, .delete, .phoneSymbols: w = width * 0.15
                    default:
                        w = index == 2
                            ? width * 0.7 / CGFloat(max(1, row.count - 2))
                            : (width - 2 * inset) / CGFloat(max(1, row.count))
                    }
                }
                let finalW = (col == row.count - 1 && inset == 0) ? max(0, width - x) : w
                let frame = CGRect(x: x, y: CGFloat(index) * rowH, width: finalW, height: rowH)
                regions.append(KeyRegion(frame: frame, key: cell))
                x += finalW
            }
            result.append(regions)
        }
        return result
    }
}

struct KeyRegion {
    let frame: CGRect
    let face: CGRect
    var key: KeyStroke

    init(frame: CGRect, key: KeyStroke) {
        self.frame = frame
        face = KeyPage.face(in: frame)
        self.key = key
    }
}

extension KeyPage {
    func hit(_ point: CGPoint, in rows: [[KeyRegion]], mask: UInt32) -> (row: Int, col: Int)? {
        hit(point, in: rows, mask: mask) { rows[$0][$1].face }
    }

    func hit(_ point: CGPoint, in rows: [[KeyRegion]], mask: UInt32,
             face: (Int, Int) -> CGRect) -> (row: Int, col: Int)? {
        guard rows.count == 4, let first = rows[0].first, first.frame.height > 0 else { return nil }
        let r = Int(min(3, max(0, point.y / first.frame.height)))
        let row = rows[r]
        guard !row.isEmpty else { return nil }
        let x = point.x
        // These rows tile the width. Use half-open intervals and extend both end cells.
        if self != .letters || r == 3 {
            return (r, row.firstIndex { x < $0.frame.maxX } ?? row.count - 1)
        }
        if let col = row.indices.first(where: { face(r, $0).contains(point) }) { return (r, col) }
        if r == 1 {
            if x < face(r, 0).minX { return (1, 0) }
            if x >= face(r, row.count - 1).maxX { return (1, row.count - 1) }
        }
        if r == 2 {
            let left = face(r, 0)
            let z = face(r, 1)
            if x < left.minX { return (2, 0) }
            if x >= face(r, row.count - 1).maxX { return (2, row.count - 1) }
            if row[0].key == .type("'"), x < z.minX {
                return (2, x < (left.maxX + z.minX) / 2 ? 0 : 1)
            }
            if x >= left.maxX && x < z.minX { return (2, 1) }
            if x >= face(r, row.count - 2).maxX && x < face(r, row.count - 1).minX { return (2, row.count - 2) }
        }
        let adjusted = CGPoint(x: x, y: max(0, point.y + PinyinHitBiasSpec.thumbYOffset))
        var winner = (0, 0)
        var best = CGFloat.infinity
        var nearest = CGFloat.infinity
        for i in 0...2 {
            for (j, region) in rows[i].enumerated() {
                guard case .type(let text) = region.key else { continue }
                let rect = face(i, j)
                let raw = PinyinHitBiasSpec.distance(from: adjusted, to: rect)
                let score = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: adjusted,
                    toFaceFrame: rect, keyText: text, continuationMask: mask, applyPinyinBias: mask != 0)
                if score < best || (score == best && raw < nearest) {
                    best = score
                    nearest = raw
                    winner = (i, j)
                }
            }
        }
        return winner
    }
}

struct KeyDownOrder: Comparable {
    let time: TimeInterval
    let shift: Bool
    let point: CGPoint

    static func < (lhs: Self, rhs: Self) -> Bool {
        if lhs.time != rhs.time { return lhs.time < rhs.time }
        if lhs.shift != rhs.shift { return lhs.shift }
        if lhs.point.y != rhs.point.y { return lhs.point.y < rhs.point.y }
        return lhs.point.x < rhs.point.x
    }
}

// Tiny batches: insertion sort needs no temporary array or auxiliary sort storage.
func orderTouches<T>(_ batch: inout [T], by before: (T, T) -> Bool) {
    for i in batch.indices {
        var j = i
        while j > 0 && before(batch[j], batch[j - 1]) {
            batch.swapAt(j, j - 1)
            j -= 1
        }
    }
}

struct KeyDownSnapshot {
    let layoutVersion: UInt64
    let page: KeyPage
    let frozenKey: KeyStroke
    let uppercase: Bool
    let chinese: Bool
    let mask: UInt32
    let gap: Bool

    var isLetter: Bool {
        if case .type(let text) = frozenKey { return page == .letters && text != "'" }
        return false
    }

    func shouldRecalibrate(page current: KeyPage, mask latest: UInt32) -> Bool {
        gap && isLetter && page == current && mask != latest
    }

    var stopsDelete: Bool { frozenKey.showsPopup || frozenKey == .space }

    func output(_ key: KeyStroke, swiped: Bool = false) -> KeyStroke {
        if case .type(let text) = key, uppercase, page == .letters { return .type(text.uppercased()) }
        if key == .compoundPunctuation {
            return .type(swiped ? KeyboardLayoutSpec.compoundSecondary(chinese: chinese)
                                : KeyboardLayoutSpec.compoundPrimary(chinese: chinese))
        }
        return key
    }
}

enum KeyboardShift {
    case off, once, locked

    func released(chord: Bool, doubleTap: Bool) -> Self {
        if chord { return self == .locked ? .locked : .off }
        if self == .once && doubleTap { return .locked }
        return self == .off ? .once : .off
    }
}

struct KeyPressCount {
    private(set) var count = 0
    mutating func change(_ pressed: Bool) {
        count += pressed ? 1 : -1
        precondition(count >= 0)
    }
}

// Shared by the UIKit tracker and the deterministic event replay tests.
struct KeyPressState {
    let downSeq: UInt64
    let snapshot: KeyDownSnapshot
    let frozenStroke: KeyStroke
    var usedAsChord = false
    var committed = false
    var replacement: KeyStroke?

    init(seq: UInt64, snapshot: KeyDownSnapshot) {
        downSeq = seq
        self.snapshot = snapshot
        frozenStroke = snapshot.output(snapshot.frozenKey)
    }

    mutating func holdShift(for key: KeyStroke, on page: KeyPage) -> Bool {
        guard snapshot.frozenKey == .shift, page == .letters,
              case .type(let text) = key, text != "'" else { return false }
        usedAsChord = true
        return true
    }

    func rollsOver(before seq: UInt64) -> Bool {
        downSeq < seq && !committed && snapshot.frozenKey.isRolloverEligible
    }

    mutating func settle(swiped: Bool = false) -> KeyStroke? {
        guard !committed else { return nil }
        committed = true
        if usedAsChord { return nil }
        if let replacement { return snapshot.output(replacement) }
        return swiped ? snapshot.output(snapshot.frozenKey, swiped: true) : frozenStroke
    }
}
