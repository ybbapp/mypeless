import CryptoKit
import Foundation

public enum PairingAuth {
    /// Accepts a 32-char hex pairing code, a full Mypeless invite URL
    /// (`https://.../m#<code>`), or a pre-derived 64-char hex bearer token.
    public static func deriveBearerToken(from rawInput: String) -> String? {
        let trimmed = rawInput.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }

        let candidate: String
        if let hashIndex = trimmed.lastIndex(of: "#") {
            let afterHash = trimmed[trimmed.index(after: hashIndex)...]
            candidate = afterHash.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        } else {
            candidate = trimmed.lowercased()
        }

        guard isHex(candidate) else { return nil }
        if candidate.count == 64 {
            return candidate
        }
        guard candidate.count == 32 else { return nil }
        let digest = SHA256.hash(data: Data("mypeless-compute-v1:\(candidate)".utf8))
        return digest.map { String(format: "%02x", $0) }.joined()
    }

    public static func cleanHost(_ rawHost: String) -> String {
        var host = rawHost.trimmingCharacters(in: .whitespacesAndNewlines)
        if let schemeRange = host.range(of: "://") {
            host = String(host[schemeRange.upperBound...])
        }
        if let slash = host.firstIndex(of: "/") {
            host = String(host[..<slash])
        }
        if let percent = host.firstIndex(of: "%"), !host.contains("]") {
            host = String(host[..<percent])
        }
        if host.hasPrefix("["), let close = host.firstIndex(of: "]") {
            return String(host[host.index(after: host.startIndex)..<close])
        }
        if let colon = host.lastIndex(of: ":"), host.firstIndex(of: ":") == colon {
            host = String(host[..<colon])
        }
        return host
    }

    public static func buildURL(host rawHost: String, port: Int, path: String, queryItems: [URLQueryItem] = []) -> URL? {
        let host = cleanHost(rawHost)
        guard !host.isEmpty, (1...65535).contains(port) else { return nil }
        var components = URLComponents()
        components.scheme = "http"
        components.host = host
        components.port = port
        components.path = path
        if !queryItems.isEmpty {
            components.queryItems = queryItems
        }
        return components.url
    }

    private static func isHex(_ value: String) -> Bool {
        !value.isEmpty && value.utf8.allSatisfy { byte in
            (48...57).contains(byte) || (97...102).contains(byte)
        }
    }
}
