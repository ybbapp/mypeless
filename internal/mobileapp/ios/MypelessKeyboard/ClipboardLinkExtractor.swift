import Foundation

struct ExtractedLink: Equatable {
    let url: String
    let isPureURL: Bool
    let displayHost: String

    /// Compact human-readable summary for preview capsules (e.g. "b23.tv/xyz789").
    func shortSummary(maxChars: Int = 22) -> String {
        var text = url
        let lower = text.lowercased()
        if lower.hasPrefix("https://") {
            text = String(text.dropFirst(8))
        } else if lower.hasPrefix("http://") {
            text = String(text.dropFirst(7))
        }
        if text.lowercased().hasPrefix("www.") {
            let afterWWW = text.dropFirst(4)
            let authorityEnd = afterWWW.firstIndex { $0 == "/" || $0 == "?" || $0 == "#" } ?? afterWWW.endIndex
            if afterWWW[..<authorityEnd].contains(".") {
                text = String(afterWWW)
            }
        }
        if text.hasSuffix("/"), text.firstIndex(of: "/") == text.index(before: text.endIndex) {
            text.removeLast()
        }
        guard maxChars >= 4, text.count > maxChars else { return text }
        return String(text.prefix(maxChars - 1)) + "…"
    }
}

/// Pure, Foundation-only share-link extractor tailored for iOS social/news/commerce
/// share snippets (Xiaohongshu, Douyin, Bilibili, Taobao, Weibo, Zhihu, WeChat,
/// YouTube, X/Twitter, GitHub, Wikipedia, etc.).
enum ClipboardLinkExtractor {
    static let maxInputUTF8Bytes = 256 * 1024

    static func extract(_ text: String) -> ExtractedLink? {
        guard !text.isEmpty else { return nil }

        let scanSlice: Substring
        let wasTruncated: Bool
        if text.utf8.count > maxInputUTF8Bytes {
            scanSlice = prefixWithinUTF8Limit(text, maxBytes: maxInputUTF8Bytes)
            wasTruncated = true
        } else {
            scanSlice = text[...]
            wasTruncated = false
        }

        let trimmed = trimWhitespacesAndNewlines(scanSlice)
        guard !trimmed.isEmpty else { return nil }
        if hasBlockedLeadingScheme(trimmed) {
            return nil
        }

        let utf8 = scanSlice.utf8
        let trimmedStart = trimmed.startIndex
        let trimmedEnd = trimmed.endIndex

        var cursor = utf8.startIndex
        while cursor < utf8.endIndex {
            guard let afterScheme = matchHTTPOrHTTPSScheme(in: utf8, at: cursor) else {
                cursor = utf8.index(after: cursor)
                continue
            }

            if !isValidSchemeBoundary(in: utf8, schemeStart: cursor) {
                cursor = afterScheme
                continue
            }

            var endIdx = afterScheme
            while endIdx < utf8.endIndex && isAllowedURLByte(utf8[endIdx]) {
                endIdx = utf8.index(after: endIdx)
            }

            var cleanEnd = endIdx
            while cleanEnd > afterScheme {
                let prev = utf8.index(before: cleanEnd)
                let byte = utf8[prev]
                if isAlwaysTrailingPunctuation(byte) {
                    cleanEnd = prev
                    continue
                }
                if byte == 0x29 { // ')'
                    if countByte(0x29, in: utf8[cursor..<cleanEnd]) > countByte(0x28, in: utf8[cursor..<cleanEnd]) {
                        cleanEnd = prev
                        continue
                    }
                }
                if byte == 0x5D { // ']'
                    if countByte(0x5D, in: utf8[cursor..<cleanEnd]) > countByte(0x5B, in: utf8[cursor..<cleanEnd]) {
                        cleanEnd = prev
                        continue
                    }
                }
                break
            }

            if cleanEnd > afterScheme {
                let rawCandidate = String(scanSlice[cursor..<cleanEnd])
                if let normalized = validateAndNormalize(rawCandidate) {
                    let isPure = !wasTruncated && cursor == trimmedStart && cleanEnd == trimmedEnd
                    return ExtractedLink(
                        url: normalized.url,
                        isPureURL: isPure,
                        displayHost: normalized.displayHost
                    )
                }
            }

            cursor = afterScheme
        }

        return nil
    }

    // MARK: - Helpers

    private static func prefixWithinUTF8Limit(_ text: String, maxBytes: Int) -> Substring {
        var bytes = 0
        var end = text.startIndex
        for idx in text.indices {
            let charBytes = text[idx].utf8.count
            if bytes + charBytes > maxBytes { break }
            bytes += charBytes
            end = text.index(after: idx)
        }
        return text[..<end]
    }

    private static func trimWhitespacesAndNewlines(_ slice: Substring) -> Substring {
        var start = slice.startIndex
        var end = slice.endIndex
        while start < end && isWhitespaceOrNewline(slice[start]) {
            start = slice.index(after: start)
        }
        while end > start {
            let prev = slice.index(before: end)
            if isWhitespaceOrNewline(slice[prev]) {
                end = prev
            } else {
                break
            }
        }
        return slice[start..<end]
    }

    private static func isWhitespaceOrNewline(_ ch: Character) -> Bool {
        ch.unicodeScalars.allSatisfy { CharacterSet.whitespacesAndNewlines.contains($0) }
    }

    private static func hasBlockedLeadingScheme(_ trimmed: Substring) -> Bool {
        let prefixes = ["javascript:", "vbscript:", "data:", "file:"]
        let head = trimmed.prefix(12).lowercased()
        return prefixes.contains { head.hasPrefix($0) }
    }

    /// Matches case-insensitive "http://" or "https://" at `start`, returning the index right after "://".
    private static func matchHTTPOrHTTPSScheme(in utf8: Substring.UTF8View, at start: String.Index) -> String.Index? {
        func lower(_ b: UInt8) -> UInt8 {
            (b >= 0x41 && b <= 0x5A) ? (b + 32) : b
        }
        var idx = start
        guard idx < utf8.endIndex, lower(utf8[idx]) == 0x68 else { return nil } // 'h'
        idx = utf8.index(after: idx)
        guard idx < utf8.endIndex, lower(utf8[idx]) == 0x74 else { return nil } // 't'
        idx = utf8.index(after: idx)
        guard idx < utf8.endIndex, lower(utf8[idx]) == 0x74 else { return nil } // 't'
        idx = utf8.index(after: idx)
        guard idx < utf8.endIndex, lower(utf8[idx]) == 0x70 else { return nil } // 'p'
        idx = utf8.index(after: idx)
        if idx < utf8.endIndex, lower(utf8[idx]) == 0x73 { // optional 's'
            idx = utf8.index(after: idx)
        }
        guard idx < utf8.endIndex, utf8[idx] == 0x3A else { return nil } // ':'
        idx = utf8.index(after: idx)
        guard idx < utf8.endIndex, utf8[idx] == 0x2F else { return nil } // '/'
        idx = utf8.index(after: idx)
        guard idx < utf8.endIndex, utf8[idx] == 0x2F else { return nil } // '/'
        return utf8.index(after: idx)
    }

    private static func isValidSchemeBoundary(in utf8: Substring.UTF8View, schemeStart: String.Index) -> Bool {
        guard schemeStart > utf8.startIndex else { return true }
        let prevIdx = utf8.index(before: schemeStart)
        let prev = utf8[prevIdx]
        if isASCIILetter(prev) {
            return false
        }
        if prev == 0x3A { // ':'
            let blocked = ["javascript:", "vbscript:", "data:", "file:"]
            var back = schemeStart
            var count = 0
            while back > utf8.startIndex && count < 12 {
                back = utf8.index(before: back)
                count += 1
            }
            let suffix = String(decoding: utf8[back..<schemeStart], as: UTF8.self).lowercased()
            if blocked.contains(where: { suffix.hasSuffix($0) }) {
                return false
            }
        }
        return true
    }

    private static func isASCIILetter(_ b: UInt8) -> Bool {
        (b >= 0x41 && b <= 0x5A) || (b >= 0x61 && b <= 0x7A)
    }

    private static func isAllowedURLByte(_ b: UInt8) -> Bool {
        guard b > 0x20 && b < 0x7F else { return false }
        switch b {
        case 0x22, // '"'
             0x3C, // '<'
             0x3E, // '>'
             0x5C, // '\'
             0x5E, // '^'
             0x60, // '`'
             0x7B, // '{'
             0x7C, // '|'
             0x7D: // '}'
            return false
        default:
            return true
        }
    }

    private static func isAlwaysTrailingPunctuation(_ b: UInt8) -> Bool {
        switch b {
        case 0x21, // '!'
             0x27, // '\''
             0x2C, // ','
             0x2E, // '.'
             0x3A, // ':'
             0x3B, // ';'
             0x3F: // '?'
            return true
        default:
            return false
        }
    }

    private static func countByte(_ target: UInt8, in slice: Substring.UTF8View) -> Int {
        var n = 0
        for b in slice where b == target {
            n += 1
        }
        return n
    }

    private static func validateAndNormalize(_ candidate: String) -> (url: String, displayHost: String)? {
        // Normalize uppercase scheme (e.g. HTTPS:// -> https://) while preserving path/query casing.
        let normalizedURL: String
        let lowerPrefix = candidate.prefix(8).lowercased()
        if lowerPrefix.hasPrefix("https://") {
            normalizedURL = "https://" + candidate.dropFirst(8)
        } else if lowerPrefix.hasPrefix("http://") {
            normalizedURL = "http://" + candidate.dropFirst(7)
        } else {
            return nil
        }

        guard let host = extractValidatedHost(from: normalizedURL) else {
            return nil
        }

        let lowerHost = host.lowercased()
        let displayHost: String
        if lowerHost.hasPrefix("www.") {
            let stripped = String(lowerHost.dropFirst(4))
            displayHost = stripped.contains(".") ? stripped : lowerHost
        } else {
            displayHost = lowerHost
        }
        return (normalizedURL, displayHost)
    }

    private static func extractValidatedHost(from urlString: String) -> String? {
        if let comps = URLComponents(string: urlString),
           let scheme = comps.scheme?.lowercased(),
           scheme == "http" || scheme == "https",
           let host = comps.host,
           !host.isEmpty,
           isValidHost(host) {
            return host
        }

        // Fallback for valid web URLs carrying unencoded brackets in query strings (e.g. ?a[0]=1).
        guard let schemeEnd = urlString.range(of: "://")?.upperBound else { return nil }
        let rest = urlString[schemeEnd...]
        let authorityEnd = rest.firstIndex { $0 == "/" || $0 == "?" || $0 == "#" } ?? rest.endIndex
        let authority = String(rest[..<authorityEnd])
        guard !authority.isEmpty else { return nil }
        let probe = String(urlString[..<schemeEnd]) + authority
        guard let comps = URLComponents(string: probe),
              let scheme = comps.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              let host = comps.host,
              !host.isEmpty,
              isValidHost(host) else {
            return nil
        }
        return host
    }

    private static func isValidHost(_ host: String) -> Bool {
        let lower = host.lowercased()
        if lower == "localhost" {
            return true
        }
        if lower.contains(":") {
            return isValidIPv6(lower)
        }
        if isAllDigitsOrDots(lower) {
            return isValidIPv4(lower)
        }
        guard lower.utf8.count <= 253,
              lower.contains("."),
              !lower.hasPrefix("."),
              !lower.hasSuffix(".") else {
            return false
        }
        let labels = lower.split(separator: ".", omittingEmptySubsequences: false)
        guard labels.count >= 2 else { return false }
        for label in labels {
            let bytes = label.utf8
            guard !bytes.isEmpty, bytes.count <= 63 else { return false }
            guard let first = bytes.first, let last = bytes.last,
                  first != 0x2D, last != 0x2D else { // '-'
                return false
            }
            for b in bytes {
                let ok = (b >= 0x61 && b <= 0x7A) || (b >= 0x30 && b <= 0x39) || b == 0x2D
                if !ok { return false }
            }
        }
        let tld = labels[labels.count - 1]
        if tld.hasPrefix("xn--") {
            return tld.count >= 6
        }
        return tld.count >= 2 && tld.utf8.allSatisfy { $0 >= 0x61 && $0 <= 0x7A }
    }

    private static func isAllDigitsOrDots(_ s: String) -> Bool {
        !s.isEmpty && s.utf8.allSatisfy { ($0 >= 0x30 && $0 <= 0x39) || $0 == 0x2E }
    }

    private static func isValidIPv4(_ s: String) -> Bool {
        let parts = s.split(separator: ".", omittingEmptySubsequences: false)
        guard parts.count == 4 else { return false }
        for part in parts {
            guard !part.isEmpty, part.count <= 3,
                  let val = Int(part), (0...255).contains(val) else {
                return false
            }
        }
        return true
    }

    private static func isValidIPv6(_ s: String) -> Bool {
        var core = s[...]
        if core.hasPrefix("[") && core.hasSuffix("]") {
            core = core.dropFirst().dropLast()
        }
        guard core.count >= 2, core.contains(":") else { return false }
        return core.utf8.allSatisfy { b in
            (b >= 0x30 && b <= 0x39) ||
            (b >= 0x61 && b <= 0x66) ||
            b == 0x3A || b == 0x2E
        }
    }
}
