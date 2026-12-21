import Foundation
#if canImport(UIKit)
import UIKit
#endif

// Pure, UIKit-independent field classification for smart layout switching,
// temporary English override (preserving user's Chinese preference),
// system/Bitwarden AutoFill quick-switch prompts, OTP clipboard labels,
// and localized return key labels.
struct InputFieldProfile: Equatable {
    enum KeyboardKind: Equatable {
        case `default`
        case asciiCapable
        case numbersAndPunctuation
        case url
        case numberPad
        case phonePad
        case namePhonePad
        case emailAddress
        case decimalPad
        case twitter
        case webSearch
        case asciiCapableNumberPad
    }

    enum ContentKind: Equatable {
        case none
        case username
        case password
        case newPassword
        case oneTimeCode
        case emailAddress
        case url
        case telephoneNumber
        case creditCardNumber
        case creditCardSecurityCode
        case creditCardName
        case creditCardExpiration
    }

    enum ReturnKeyKind: Equatable {
        case `default`
        case go
        case google
        case join
        case next
        case route
        case search
        case send
        case yahoo
        case done
        case emergencyCall
        case `continue`
    }

    enum NumpadAccessory: Equatable {
        case letters      // ABC
        case decimal      // . (+ ABC)
        case phoneSymbols // +*# (+ ABC)
    }

    enum PreferredLayout: Equatable {
        case letters
        case numbers
        case numpad(NumpadAccessory)
    }

    enum AutofillKind: Equatable {
        case oneTimeCode
        case account
        case email
        case creditCard
        case telephone
    }

    struct AutofillPrompt: Equatable {
        let kind: AutofillKind
        let symbolName: String
        let fullTitle: String
        let compactTitle: String
        let accessibilityLabel: String
    }

    struct ReturnKeyDisplay: Equatable {
        let title: String
        let isAction: Bool
    }

    struct ClipboardPatterns: OptionSet, Equatable {
        let rawValue: Int
        static let webURL = ClipboardPatterns(rawValue: 1 << 0)
        static let emailAddress = ClipboardPatterns(rawValue: 1 << 1)
        static let phoneNumber = ClipboardPatterns(rawValue: 1 << 2)
        static let number = ClipboardPatterns(rawValue: 1 << 3)
    }

    let keyboardKind: KeyboardKind
    let contentKind: ContentKind
    let isSecure: Bool

    let preferredLayout: PreferredLayout
    let forcesEnglish: Bool
    let autofill: AutofillPrompt?

    var isOneTimeCode: Bool { contentKind == .oneTimeCode }

    var allowsEnglishAutoText: Bool {
        if isSecure { return false }
        switch keyboardKind {
        case .emailAddress, .url, .webSearch, .twitter,
             .numberPad, .phonePad, .decimalPad, .asciiCapableNumberPad:
            return false
        default:
            break
        }
        switch contentKind {
        case .emailAddress, .url, .username, .password, .newPassword,
             .oneTimeCode, .telephoneNumber, .creditCardNumber,
             .creditCardSecurityCode, .creditCardExpiration:
            return false
        default:
            return true
        }
    }

    init(keyboardKind: KeyboardKind = .default,
         contentKind: ContentKind = .none,
         isSecure: Bool = false) {
        self.keyboardKind = keyboardKind
        self.contentKind = contentKind
        self.isSecure = isSecure

        let numpadByKeyboard: Bool
        switch keyboardKind {
        case .numberPad, .phonePad, .decimalPad, .asciiCapableNumberPad:
            numpadByKeyboard = true
        default:
            numpadByKeyboard = false
        }

        let numpadByContent: Bool
        switch contentKind {
        case .oneTimeCode, .telephoneNumber, .creditCardNumber, .creditCardSecurityCode:
            numpadByContent = true
        default:
            numpadByContent = false
        }

        if numpadByKeyboard || numpadByContent {
            let accessory: NumpadAccessory
            if keyboardKind == .decimalPad {
                accessory = .decimal
            } else if keyboardKind == .phonePad || contentKind == .telephoneNumber {
                accessory = .phoneSymbols
            } else {
                accessory = .letters
            }
            self.preferredLayout = .numpad(accessory)
        } else if keyboardKind == .numbersAndPunctuation {
            self.preferredLayout = .numbers
        } else {
            self.preferredLayout = .letters
        }

        let englishByKeyboard: Bool
        switch keyboardKind {
        case .emailAddress, .url, .asciiCapable, .twitter, .webSearch,
             .numberPad, .phonePad, .decimalPad, .asciiCapableNumberPad:
            englishByKeyboard = true
        default:
            englishByKeyboard = false
        }

        let englishByContent: Bool
        switch contentKind {
        case .emailAddress, .username, .url, .password, .newPassword,
             .oneTimeCode, .telephoneNumber, .creditCardNumber,
             .creditCardSecurityCode, .creditCardExpiration:
            englishByContent = true
        default:
            englishByContent = false
        }

        self.forcesEnglish = isSecure || englishByKeyboard || englishByContent

        if isSecure {
            self.autofill = nil
        } else {
            switch contentKind {
            case .oneTimeCode:
                self.autofill = AutofillPrompt(
                    kind: .oneTimeCode,
                    symbolName: "lock.shield",
                    fullTitle: "验证码 · 切系统填充",
                    compactTitle: "系统填充",
                    accessibilityLabel: "切换到系统键盘以填充验证码"
                )
            case .username, .password, .newPassword:
                self.autofill = AutofillPrompt(
                    kind: .account,
                    symbolName: "key.fill",
                    fullTitle: "自动填充 · 切系统键盘",
                    compactTitle: "自动填充",
                    accessibilityLabel: "切换到系统键盘以使用密码自动填充"
                )
            case .emailAddress:
                self.autofill = AutofillPrompt(
                    kind: .email,
                    symbolName: "key.fill",
                    fullTitle: "自动填充",
                    compactTitle: "自动填充",
                    accessibilityLabel: "切换到系统键盘以填充邮箱"
                )
            case .creditCardNumber, .creditCardSecurityCode, .creditCardName, .creditCardExpiration:
                self.autofill = AutofillPrompt(
                    kind: .creditCard,
                    symbolName: "key.fill",
                    fullTitle: "自动填充",
                    compactTitle: "自动填充",
                    accessibilityLabel: "切换到系统键盘以填充银行卡信息"
                )
            case .telephoneNumber:
                self.autofill = AutofillPrompt(
                    kind: .telephone,
                    symbolName: "key.fill",
                    fullTitle: "自动填充",
                    compactTitle: "自动填充",
                    accessibilityLabel: "切换到系统键盘以填充手机号"
                )
            case .none, .url:
                self.autofill = nil
            }
        }
    }

    func clipboardHintLabel(for patterns: ClipboardPatterns) -> String {
        if isOneTimeCode && patterns.contains(.number) &&
            !patterns.contains(.webURL) && !patterns.contains(.emailAddress) {
            return "粘贴验证码"
        }
        if patterns.contains(.webURL) {
            return "粘贴网址"
        }
        if patterns.contains(.emailAddress) {
            return "粘贴邮箱"
        }
        if patterns.contains(.phoneNumber) {
            return "粘贴号码"
        }
        if patterns.contains(.number) {
            return "粘贴数字"
        }
        return "粘贴剪贴板"
    }

    static func returnKeyDisplay(for kind: ReturnKeyKind) -> ReturnKeyDisplay {
        switch kind {
        case .send: return ReturnKeyDisplay(title: "发送", isAction: true)
        case .search, .google, .yahoo: return ReturnKeyDisplay(title: "搜索", isAction: true)
        case .go: return ReturnKeyDisplay(title: "前往", isAction: true)
        case .next: return ReturnKeyDisplay(title: "下一项", isAction: true)
        case .done: return ReturnKeyDisplay(title: "完成", isAction: true)
        case .join: return ReturnKeyDisplay(title: "加入", isAction: true)
        case .route: return ReturnKeyDisplay(title: "路线", isAction: true)
        case .continue: return ReturnKeyDisplay(title: "继续", isAction: true)
        case .emergencyCall: return ReturnKeyDisplay(title: "紧急呼叫", isAction: true)
        case .default: return ReturnKeyDisplay(title: "换行", isAction: false)
        }
    }
}

#if canImport(UIKit)
extension InputFieldProfile {
    init(proxy: UITextDocumentProxy) {
        self.init(
            keyboardKind: Self.mapKeyboardType(proxy.keyboardType ?? .default),
            contentKind: Self.mapContentType(proxy.textContentType),
            isSecure: proxy.isSecureTextEntry == true
        )
    }

    static func mapKeyboardType(_ type: UIKeyboardType) -> KeyboardKind {
        switch type {
        case .default: return .default
        case .asciiCapable: return .asciiCapable
        case .numbersAndPunctuation: return .numbersAndPunctuation
        case .URL: return .url
        case .numberPad: return .numberPad
        case .phonePad: return .phonePad
        case .namePhonePad: return .namePhonePad
        case .emailAddress: return .emailAddress
        case .decimalPad: return .decimalPad
        case .twitter: return .twitter
        case .webSearch: return .webSearch
        case .asciiCapableNumberPad: return .asciiCapableNumberPad
        @unknown default: return .default
        }
    }

    static func mapContentType(_ type: UITextContentType?) -> ContentKind {
        guard let type else { return .none }
        switch type {
        case .username: return .username
        case .password: return .password
        case .newPassword: return .newPassword
        case .oneTimeCode: return .oneTimeCode
        case .emailAddress: return .emailAddress
        case .URL: return .url
        case .telephoneNumber: return .telephoneNumber
        case .creditCardNumber: return .creditCardNumber
        default: break
        }
        if #available(iOS 17.0, *) {
            switch type {
            case .creditCardSecurityCode:
                return .creditCardSecurityCode
            case .creditCardName, .creditCardGivenName, .creditCardMiddleName, .creditCardFamilyName:
                return .creditCardName
            case .creditCardExpiration, .creditCardExpirationMonth, .creditCardExpirationYear, .creditCardType:
                return .creditCardExpiration
            default:
                break
            }
        }
        return .none
    }

    static func returnKeyDisplay(for type: UIReturnKeyType) -> ReturnKeyDisplay {
        let kind: ReturnKeyKind
        switch type {
        case .go: kind = .go
        case .google: kind = .google
        case .join: kind = .join
        case .next: kind = .next
        case .route: kind = .route
        case .search: kind = .search
        case .send: kind = .send
        case .yahoo: kind = .yahoo
        case .done: kind = .done
        case .emergencyCall: kind = .emergencyCall
        case .continue: kind = .continue
        case .default: kind = .default
        @unknown default: kind = .default
        }
        return returnKeyDisplay(for: kind)
    }

    static func clipboardPatterns(from detected: Set<PartialKeyPath<UIPasteboard.DetectedValues>>) -> ClipboardPatterns {
        var result = ClipboardPatterns()
        if detected.contains(\.probableWebURL) { result.insert(.webURL) }
        if detected.contains(\.emailAddresses) { result.insert(.emailAddress) }
        if detected.contains(\.phoneNumbers) { result.insert(.phoneNumber) }
        if detected.contains(\.number) { result.insert(.number) }
        return result
    }
}
#endif
