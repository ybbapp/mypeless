import Foundation
import Security
import WatchConnectivity

final class WatchSync: NSObject, WCSessionDelegate {
    static let shared = WatchSync()

    private static let service = "com.ybbapp.mypeless.watch.sync" + (
        (Bundle.main.bundleIdentifier ?? "").split(separator: ".").contains("beta") ? ".beta" : ""
    )
    private static let account = "devices"

    private let lock = NSLock()
    private var cachedContext: [String: Any]?
    private var activated = false

    private override init() {
        super.init()
        cachedContext = loadFromKeychain()
    }

    func activate() {
        guard WCSession.isSupported() else { return }
        let shouldActivate = lock.withLock { () -> Bool in
            if activated { return false }
            activated = true
            return true
        }
        guard shouldActivate else { return }
        let session = WCSession.default
        session.delegate = self
        session.activate()
    }

    func update(_ args: [String: Any]) {
        guard let devices = args["devices"] as? [Any] else { return }
        let version = (args["version"] as? NSNumber)?.intValue ?? 1
        let updatedAt = (args["updatedAt"] as? NSNumber)?.int64Value ?? Int64(Date().timeIntervalSince1970)
        let payloadObject: [String: Any] = [
            "version": version,
            "updatedAt": updatedAt,
            "devices": devices,
        ]
        guard JSONSerialization.isValidJSONObject(payloadObject),
              let data = try? JSONSerialization.data(withJSONObject: payloadObject, options: []) else {
            return
        }
        let context: [String: Any] = [
            "version": version,
            "updatedAt": updatedAt,
            "payload": data,
        ]
        lock.withLock {
            cachedContext = context
        }
        saveToKeychain(data)
        pushIfReady()
    }

    private func pushIfReady() {
        guard WCSession.isSupported() else { return }
        let session = WCSession.default
        guard session.activationState == .activated,
              session.isPaired,
              session.isWatchAppInstalled else {
            return
        }
        guard let context = lock.withLock({ cachedContext }) else { return }
        try? session.updateApplicationContext(context)
    }

    private func saveToKeychain(_ data: Data) {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: Self.service,
            kSecAttrAccount as String: Self.account,
        ]
        let attributes: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        let status = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if status == errSecItemNotFound {
            var item = query
            item.merge(attributes) { _, new in new }
            _ = SecItemAdd(item as CFDictionary, nil)
        }
    }

    private func loadFromKeychain() -> [String: Any]? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: Self.service,
            kSecAttrAccount as String: Self.account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var result: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &result) == errSecSuccess,
              let data = result as? Data,
              let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] else {
            return nil
        }
        let version = (json["version"] as? NSNumber)?.intValue ?? 1
        let updatedAt = (json["updatedAt"] as? NSNumber)?.int64Value ?? 0
        return [
            "version": version,
            "updatedAt": updatedAt,
            "payload": data,
        ]
    }

    // MARK: - WCSessionDelegate

    func session(_ session: WCSession,
                 activationDidCompleteWith activationState: WCSessionActivationState,
                 error: Error?) {
        guard activationState == .activated, error == nil else { return }
        pushIfReady()
    }

    func sessionWatchStateDidChange(_ session: WCSession) {
        pushIfReady()
    }

    func sessionDidBecomeInactive(_ session: WCSession) {}

    func sessionDidDeactivate(_ session: WCSession) {
        session.activate()
    }

    func session(_ session: WCSession,
                 didReceiveMessage message: [String: Any],
                 replyHandler: @escaping ([String: Any]) -> Void) {
        if message["action"] as? String == "requestSync" {
            let reply = lock.withLock { cachedContext } ?? ["version": 1, "updatedAt": Int64(0)]
            replyHandler(reply)
            return
        }
        replyHandler([:])
    }
}
