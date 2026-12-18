import CryptoKit
import Foundation
import Security

public enum RouteVerifier {
    public static let nonceByteCount = 18
    public static let nonceHexLength = 36
    public static let nonceHeader = "X-Mypeless-Nonce"
    public static let proofHeader = "X-Mypeless-Proof"
    public static let routePath = "/api/compute/route"

    public static func generateNonce() -> String {
        var bytes = [UInt8](repeating: 0, count: nonceByteCount)
        let status = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
        if status != errSecSuccess {
            for index in bytes.indices {
                bytes[index] = UInt8.random(in: 0...255)
            }
        }
        return bytes.map { String(format: "%02x", $0) }.joined()
    }

    /// Computes `base64(HMAC-SHA256(key: UTF8(computeToken), msg: UTF8("mypeless-route:" + nonce)))`.
    /// Note: The HMAC key is the 64-byte UTF-8 representation of `computeToken`, matching Mac and iOS.
    public static func computeProof(computeToken: String, nonce: String) -> String? {
        let normalizedToken = computeToken.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard PairingAuth.isValidComputeToken(normalizedToken),
              nonce.count == nonceHexLength else {
            return nil
        }
        let key = SymmetricKey(data: Data(normalizedToken.utf8))
        let message = Data("mypeless-route:\(nonce)".utf8)
        let mac = HMAC<SHA256>.authenticationCode(for: message, using: key)
        return Data(mac).base64EncodedString()
    }

    public static func verifyProof(computeToken: String, nonce: String, receivedProof: String) -> Bool {
        let normalizedToken = computeToken.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard PairingAuth.isValidComputeToken(normalizedToken),
              nonce.count == nonceHexLength,
              let receivedData = Data(base64Encoded: receivedProof.trimmingCharacters(in: .whitespacesAndNewlines)),
              receivedData.count == 32 else {
            return false
        }
        let key = SymmetricKey(data: Data(normalizedToken.utf8))
        let message = Data("mypeless-route:\(nonce)".utf8)
        let expected = Data(HMAC<SHA256>.authenticationCode(for: message, using: key))
        return constantTimeEqual(expected, receivedData)
    }

    public static func constantTimeEqual(_ lhs: Data, _ rhs: Data) -> Bool {
        guard lhs.count == rhs.count else { return false }
        var diff: UInt8 = 0
        for (a, b) in zip(lhs, rhs) {
            diff |= a ^ b
        }
        return diff == 0
    }
}
