import Combine
import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif

@MainActor
final class WatchSettingsStore: ObservableObject {
    @Published var autoRecordOnRaise: Bool {
        didSet { defaults.set(autoRecordOnRaise, forKey: Keys.autoRecordOnRaise) }
    }
    @Published var macHost: String {
        didSet { defaults.set(macHost, forKey: Keys.macHost) }
    }
    @Published var macPort: Int {
        didSet { defaults.set(macPort, forKey: Keys.macPort) }
    }
    @Published var macName: String {
        didSet { defaults.set(macName, forKey: Keys.macName) }
    }
    @Published var pairingInput: String {
        didSet { defaults.set(pairingInput, forKey: Keys.pairingInput) }
    }

    private let defaults: UserDefaults

    private enum Keys {
        static let autoRecordOnRaise = "watch.autoRecordOnRaise"
        static let macHost = "watch.macHost"
        static let macPort = "watch.macPort"
        static let macName = "watch.macName"
        static let pairingInput = "watch.pairingInput"
    }

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        if defaults.object(forKey: Keys.autoRecordOnRaise) == nil {
            self.autoRecordOnRaise = true
        } else {
            self.autoRecordOnRaise = defaults.bool(forKey: Keys.autoRecordOnRaise)
        }
        self.macHost = defaults.string(forKey: Keys.macHost) ?? ""
        let storedPort = defaults.integer(forKey: Keys.macPort)
        self.macPort = (1...65535).contains(storedPort) ? storedPort : 19421
        self.macName = defaults.string(forKey: Keys.macName) ?? ""
        self.pairingInput = defaults.string(forKey: Keys.pairingInput) ?? ""
    }

    var bearerToken: String? {
        PairingAuth.deriveBearerToken(from: pairingInput)
    }

    var isConfigured: Bool {
        !PairingAuth.cleanHost(macHost).isEmpty && (1...65535).contains(macPort) && bearerToken != nil
    }

    var displayHostName: String {
        if !macName.isEmpty { return macName }
        let host = PairingAuth.cleanHost(macHost)
        return host.isEmpty ? "未选择 Mac" : host
    }

    func select(host: String, port: Int, name: String) {
        macHost = PairingAuth.cleanHost(host)
        macPort = (1...65535).contains(port) ? port : 19421
        macName = name
    }
}
