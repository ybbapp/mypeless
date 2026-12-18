import Combine
import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
#if canImport(WatchConnectivity)
import WatchConnectivity
#endif

@MainActor
final class WatchConnectivityClient: NSObject, ObservableObject {
    @Published private(set) var isSyncing = false
    @Published private(set) var syncFeedback: String?

    var onPayloadReceived: ((WatchSyncPayload) -> Void)?

    private var hasActivated = false

    func activate() {
        guard !hasActivated else { return }
        hasActivated = true
        #if canImport(WatchConnectivity)
        guard WCSession.isSupported() else { return }
        let session = WCSession.default
        session.delegate = self
        session.activate()
        #endif
    }

    func requestSync() {
        syncFeedback = nil
        #if canImport(WatchConnectivity)
        guard WCSession.isSupported() else {
            syncFeedback = "当前设备不支持手机同步"
            return
        }
        let session = WCSession.default
        if session.activationState != .activated {
            session.delegate = self
            session.activate()
        }

        // First absorb any cached applicationContext pushed while the watch was asleep.
        let cached = session.receivedApplicationContext
        if let payload = WatchSyncPayload.decode(applicationContext: cached) {
            onPayloadReceived?(payload)
        }

        guard session.isReachable else {
            syncFeedback = "请在 iPhone 打开 Mypeless Remote"
            return
        }

        isSyncing = true
        session.sendMessage(["action": "requestSync"]) { [weak self] reply in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.isSyncing = false
                if let payload = WatchSyncPayload.decode(applicationContext: reply) {
                    self.syncFeedback = payload.devices.isEmpty ? "手机上还没有已配对的电脑" : nil
                    self.onPayloadReceived?(payload)
                } else {
                    self.syncFeedback = "暂无可同步的电脑"
                }
            }
        } errorHandler: { [weak self] _ in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.isSyncing = false
                self.syncFeedback = "请保持 iPhone 上的 App 打开"
            }
        }
        #else
        syncFeedback = "当前环境不支持手机同步"
        #endif
    }
}

#if canImport(WatchConnectivity)
extension WatchConnectivityClient: WCSessionDelegate {
    nonisolated func session(
        _ session: WCSession,
        activationDidCompleteWith activationState: WCSessionActivationState,
        error: Error?
    ) {
        guard activationState == .activated else { return }
        let context = session.receivedApplicationContext
        let isReachable = session.isReachable
        if let payload = WatchSyncPayload.decode(applicationContext: context) {
            Task { @MainActor [weak self] in
                self?.onPayloadReceived?(payload)
            }
        }
        if isReachable {
            Task { @MainActor [weak self] in
                self?.requestSync()
            }
        }
    }

    nonisolated func session(
        _ session: WCSession,
        didReceiveApplicationContext applicationContext: [String: Any]
    ) {
        guard let payload = WatchSyncPayload.decode(applicationContext: applicationContext) else { return }
        Task { @MainActor [weak self] in
            self?.syncFeedback = nil
            self?.onPayloadReceived?(payload)
        }
    }
}
#endif
