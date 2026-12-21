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
