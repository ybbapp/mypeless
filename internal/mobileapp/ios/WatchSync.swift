import Foundation
import os
import Security
import WatchConnectivity

final class WatchSync: NSObject, WCSessionDelegate {
    static let shared = WatchSync()

    private static let logger = Logger(
        subsystem: Bundle.main.bundleIdentifier ?? "com.ybbapp.mypeless.remote",
        category: "WatchSync"
    )
    private static let service = "com.ybbapp.mypeless.watch.sync" + (
        (Bundle.main.bundleIdentifier ?? "").split(separator: ".").contains("beta") ? ".beta" : ""
    )
    private static let account = "devices"

    private struct CachedSnapshot {
        let context: [String: Any]
        let deviceCount: Int
        let updatedAt: Int64
    }

    private let lock = NSLock()
    private var cached: CachedSnapshot?
    private var activatingOrActivated = false

    private override init() {
        super.init()
        cached = loadFromKeychain()
    }

    func activate() {
        guard WCSession.isSupported() else { return }
        let session = WCSession.default
        if session.activationState == .activated {
            lock.withLock { activatingOrActivated = true }
            return
        }
        let shouldActivate = lock.withLock { () -> Bool in
            if activatingOrActivated { return false }
            activatingOrActivated = true
            return true
        }
        guard shouldActivate else { return }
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
            Self.logger.error("watch sync update skipped: invalid payload JSON devices=\(devices.count, privacy: .public) updatedAt=\(updatedAt, privacy: .public)")
            return
        }
        let context: [String: Any] = [
            "version": version,
            "updatedAt": updatedAt,
            "payload": data,
        ]
        let snapshot = CachedSnapshot(context: context, deviceCount: devices.count, updatedAt: updatedAt)
        lock.withLock {
            cached = snapshot
        }
        saveToKeychain(data)
        activate()
        pushIfReady()
    }

    private func pushIfReady() {
        guard WCSession.isSupported() else { return }
        let session = WCSession.default
        let state = session.activationState.rawValue
        let paired = session.isPaired
        let installed = session.isWatchAppInstalled
        guard let snapshot = lock.withLock({ cached }) else {
            Self.logger.info("watch sync push skipped: cache not ready activationState=\(state, privacy: .public) isPaired=\(paired, privacy: .public) isWatchAppInstalled=\(installed, privacy: .public)")
            return
        }
        guard session.activationState == .activated, paired, installed else {
            Self.logger.info("watch sync push gated activationState=\(state, privacy: .public) isPaired=\(paired, privacy: .public) isWatchAppInstalled=\(installed, privacy: .public) devices=\(snapshot.deviceCount, privacy: .public) updatedAt=\(snapshot.updatedAt, privacy: .public)")
            return
        }
        do {
            try session.updateApplicationContext(snapshot.context)
            Self.logger.info("watch sync pushed devices=\(snapshot.deviceCount, privacy: .public) updatedAt=\(snapshot.updatedAt, privacy: .public)")
        } catch {
            let nsErr = error as NSError
            Self.logger.error("watch sync updateApplicationContext failed domain=\(nsErr.domain, privacy: .public) code=\(nsErr.code, privacy: .public) activationState=\(state, privacy: .public) isPaired=\(paired, privacy: .public) isWatchAppInstalled=\(installed, privacy: .public) devices=\(snapshot.deviceCount, privacy: .public) updatedAt=\(snapshot.updatedAt, privacy: .public)")
        }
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
            let addStatus = SecItemAdd(item as CFDictionary, nil)
            if addStatus != errSecSuccess {
                Self.logger.error("watch sync keychain add failed status=\(addStatus, privacy: .public)")
            }
        } else if status != errSecSuccess {
            Self.logger.error("watch sync keychain update failed status=\(status, privacy: .public)")
        }
    }

    private func loadFromKeychain() -> CachedSnapshot? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: Self.service,
            kSecAttrAccount as String: Self.account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        guard status == errSecSuccess,
              let data = result as? Data,
              let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] else {
            if status != errSecItemNotFound {
                Self.logger.error("watch sync keychain load failed status=\(status, privacy: .public)")
            }
            return nil
        }
        let version = (json["version"] as? NSNumber)?.intValue ?? 1
        let updatedAt = (json["updatedAt"] as? NSNumber)?.int64Value ?? 0
        let count = (json["devices"] as? [Any])?.count ?? 0
        let context: [String: Any] = [
            "version": version,
            "updatedAt": updatedAt,
            "payload": data,
        ]
        return CachedSnapshot(context: context, deviceCount: count, updatedAt: updatedAt)
    }

    // MARK: - WCSessionDelegate

    func session(_ session: WCSession,
                 activationDidCompleteWith activationState: WCSessionActivationState,
                 error: Error?) {
        if let error {
            let nsErr = error as NSError
            lock.withLock { activatingOrActivated = false }
            Self.logger.error("watch sync activation failed domain=\(nsErr.domain, privacy: .public) code=\(nsErr.code, privacy: .public) activationState=\(activationState.rawValue, privacy: .public)")
            return
        }
        guard activationState == .activated else {
            lock.withLock { activatingOrActivated = false }
            Self.logger.warning("watch sync activation incomplete activationState=\(activationState.rawValue, privacy: .public)")
            return
        }
        Self.logger.info("watch sync activated isPaired=\(session.isPaired, privacy: .public) isWatchAppInstalled=\(session.isWatchAppInstalled, privacy: .public)")
        pushIfReady()
    }

    func sessionWatchStateDidChange(_ session: WCSession) {
        pushIfReady()
    }

    func sessionDidBecomeInactive(_ session: WCSession) {
        lock.withLock { activatingOrActivated = false }
    }

    func sessionDidDeactivate(_ session: WCSession) {
        lock.withLock { activatingOrActivated = false }
        activate()
    }

    func session(_ session: WCSession,
                 didReceiveMessage message: [String: Any],
                 replyHandler: @escaping ([String: Any]) -> Void) {
        if message["action"] as? String == "requestSync" {
            if let snapshot = lock.withLock({ cached }) {
                Self.logger.info("watch sync requestSync replied with cache devices=\(snapshot.deviceCount, privacy: .public) updatedAt=\(snapshot.updatedAt, privacy: .public)")
                replyHandler(snapshot.context)
            } else {
                Self.logger.warning("watch sync requestSync received before cache ready activationState=\(session.activationState.rawValue, privacy: .public) isPaired=\(session.isPaired, privacy: .public) isWatchAppInstalled=\(session.isWatchAppInstalled, privacy: .public)")
                replyHandler(["version": 1, "updatedAt": Int64(0)])
            }
            return
        }
        replyHandler([:])
    }
}
