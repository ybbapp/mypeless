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

    private var isActivating = false
    private var pendingSyncAfterActivation = false

    func activate() {
        #if canImport(WatchConnectivity)
        guard WCSession.isSupported() else { return }
        let session = WCSession.default
        session.delegate = self
        guard session.activationState != .activated, !isActivating else { return }
        isActivating = true
        session.activate()
        #endif
    }

    func requestSync() {
        guard !isSyncing else { return }
        syncFeedback = nil
        #if canImport(WatchConnectivity)
        guard WCSession.isSupported() else {
            syncFeedback = "当前设备不支持手机同步"
            return
        }
        let session = WCSession.default
        session.delegate = self
        if session.activationState != .activated {
            // Wait for WCSession activation before reading receivedApplicationContext or checking reachability.
            pendingSyncAfterActivation = true
            isSyncing = true
            if !isActivating {
                isActivating = true
                session.activate()
            }
            return
        }
        performActivatedSync(alreadyAbsorbedContext: false)
        #else
        syncFeedback = "当前环境不支持手机同步"
        #endif
    }

    #if canImport(WatchConnectivity)
    private func performActivatedSync(alreadyAbsorbedContext: Bool) {
        let session = WCSession.default
        guard session.activationState == .activated else {
            isSyncing = false
            syncFeedback = "请在 iPhone 打开 Mypeless Remote"
            return
        }

        // First absorb any cached applicationContext pushed while the watch was asleep.
        if !alreadyAbsorbedContext,
           let payload = WatchSyncPayload.decode(applicationContext: session.receivedApplicationContext) {
            onPayloadReceived?(payload)
        }

        guard session.isReachable else {
            isSyncing = false
            syncFeedback = "请在 iPhone 打开 Mypeless Remote"
            return
        }

        isSyncing = true
        session.sendMessage(["action": "requestSync"]) { [weak self] reply in
            // Replies without a valid version-1 payload must NOT be treated as a valid empty snapshot.
            let decoded = WatchSyncPayload.decode(applicationContext: reply)
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.isSyncing = false
                if let payload = decoded {
                    self.syncFeedback = nil
                    self.onPayloadReceived?(payload)
                } else {
                    self.syncFeedback = "请在 iPhone 打开 Mypeless Remote"
                }
            }
        } errorHandler: { [weak self] _ in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.isSyncing = false
                self.syncFeedback = "请保持 iPhone 上的 Mypeless Remote 打开"
            }
        }
    }
    #endif
}

#if canImport(WatchConnectivity)
extension WatchConnectivityClient: WCSessionDelegate {
    nonisolated func session(
        _ session: WCSession,
        activationDidCompleteWith activationState: WCSessionActivationState,
        error: Error?
    ) {
        let isActivated = (activationState == .activated)
        let decodedContext: WatchSyncPayload? = isActivated
            ? WatchSyncPayload.decode(applicationContext: session.receivedApplicationContext)
            : nil
        let isReachable: Bool = isActivated ? session.isReachable : false

        Task { @MainActor [weak self] in
            guard let self else { return }
            self.isActivating = false
            let hadPendingSync = self.pendingSyncAfterActivation
            self.pendingSyncAfterActivation = false

            guard isActivated else {
                if hadPendingSync {
                    self.isSyncing = false
                    self.syncFeedback = "请在 iPhone 打开 Mypeless Remote"
                }
                return
            }

            if let decodedContext {
                self.syncFeedback = nil
                self.onPayloadReceived?(decodedContext)
            }

            if hadPendingSync {
                self.performActivatedSync(alreadyAbsorbedContext: true)
            } else if isReachable {
                self.performActivatedSync(alreadyAbsorbedContext: true)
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
