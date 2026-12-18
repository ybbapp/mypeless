import Combine
import Foundation
#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import Network

struct DiscoveredMac: Identifiable, Equatable, Sendable {
    let id: String
    let name: String
    let host: String
    let port: Int
    let channel: String?
    let rid: String?
    let txtHost: String?

    var asTXTRecord: BonjourTXTRecord {
        BonjourTXTRecord(
            serviceName: name,
            host: txtHost,
            channel: channel,
            rid: rid,
            resolvedHost: host,
            resolvedPort: port
        )
    }
}

@MainActor
final class BonjourMacBrowser: ObservableObject {
    @Published private(set) var discovered: [DiscoveredMac] = []
    @Published private(set) var isSearching = false

    var onRecordResolved: ((BonjourTXTRecord) -> Void)?

    private var browser: NWBrowser?
    private var resolvers: [String: NWConnection] = [:]
    private var lastTXTByService: [String: [String: String]] = [:]
    private let queue = DispatchQueue(label: "dev.ybbapp.mypeless.watch.bonjour")

    func start() {
        stop()
        let descriptor = NWBrowser.Descriptor.bonjourWithTXTRecord(type: "_mypeless._tcp", domain: nil)
        let parameters = NWParameters.tcp
        parameters.includePeerToPeer = true
        let browser = NWBrowser(for: descriptor, using: parameters)
        self.browser = browser
        isSearching = true

        browser.stateUpdateHandler = { [weak self] state in
            Task { @MainActor in
                switch state {
                case .ready:
                    self?.isSearching = true
                case .failed, .cancelled:
                    self?.isSearching = false
                default:
                    break
                }
            }
        }

        browser.browseResultsChangedHandler = { [weak self] results, _ in
            Task { @MainActor in
                self?.handleResults(results)
            }
        }

        browser.start(queue: queue)
    }

    func stop() {
        browser?.cancel()
        browser = nil
        for (_, connection) in resolvers {
            connection.cancel()
        }
        resolvers.removeAll()
        isSearching = false
    }

    private func handleResults(_ results: Set<NWBrowser.Result>) {
        var activeIDs = Set<String>()
        for result in results {
            guard case .service(let name, _, _, _) = result.endpoint else { continue }
            activeIDs.insert(name)
            let txt = Self.extractTXTDictionary(from: result.metadata)
            let txtChanged = lastTXTByService[name] != txt
            lastTXTByService[name] = txt

            if let existingIndex = discovered.firstIndex(where: { $0.id == name }) {
                if !txtChanged {
                    continue
                }
                let previous = discovered[existingIndex]
                // Update TXT fields immediately, then re-resolve IP/port in case the Mac restarted.
                let updated = DiscoveredMac(
                    id: name,
                    name: txt["host"].map(PairingAuth.shortDeviceName(from:)).flatMap { $0.isEmpty ? nil : $0 } ?? previous.name,
                    host: previous.host,
                    port: previous.port,
                    channel: txt["ch"],
                    rid: txt["rid"],
                    txtHost: txt["host"]
                )
                discovered[existingIndex] = updated
                onRecordResolved?(updated.asTXTRecord)
            }

            if resolvers[name] != nil {
                continue
            }
            resolve(name: name, endpoint: result.endpoint, txt: txt)
        }
        discovered.removeAll { !activeIDs.contains($0.id) }
        for key in lastTXTByService.keys where !activeIDs.contains(key) {
            lastTXTByService.removeValue(forKey: key)
        }
        for key in resolvers.keys where !activeIDs.contains(key) {
            resolvers[key]?.cancel()
            resolvers.removeValue(forKey: key)
        }
    }

    private func resolve(name: String, endpoint: NWEndpoint, txt: [String: String]) {
        let params = NWParameters.tcp
        params.includePeerToPeer = true
        let connection = NWConnection(to: endpoint, using: params)
        resolvers[name] = connection

        connection.stateUpdateHandler = { [weak self, weak connection] state in
            switch state {
            case .ready:
                let remote = connection?.currentPath?.remoteEndpoint
                connection?.cancel()
                Task { @MainActor in
                    guard let self else { return }
                    self.resolvers.removeValue(forKey: name)
                    guard case .hostPort(let host, let port) = remote else { return }
                    let hostString = Self.formatHost(host)
                    let shortDisplay = txt["host"]
                        .map(PairingAuth.shortDeviceName(from:))
                        .flatMap { $0.isEmpty ? nil : $0 }
                        ?? PairingAuth.shortDeviceName(from: name)
                    let entry = DiscoveredMac(
                        id: name,
                        name: shortDisplay,
                        host: hostString,
                        port: Int(port.rawValue),
                        channel: txt["ch"],
                        rid: txt["rid"],
                        txtHost: txt["host"]
                    )
                    self.upsert(entry)
                    self.onRecordResolved?(entry.asTXTRecord)
                }
            case .failed, .cancelled:
                Task { @MainActor in
                    self?.resolvers.removeValue(forKey: name)
                }
            default:
                break
            }
        }
        connection.start(queue: queue)
    }

    private func upsert(_ mac: DiscoveredMac) {
        if let index = discovered.firstIndex(where: { $0.id == mac.id }) {
            discovered[index] = mac
        } else {
            discovered.append(mac)
            discovered.sort { $0.name.localizedCaseInsensitiveCompare($1.name) == .orderedAscending }
        }
    }

    private static func extractTXTDictionary(from metadata: NWBrowser.Result.Metadata) -> [String: String] {
        guard case .bonjour(let txtRecord) = metadata else {
            return [:]
        }
        var dict: [String: String] = [:]
        for key in txtRecord.dictionary.keys {
            if let value = txtRecord.dictionary[key] {
                dict[key.lowercased()] = value
            }
        }
        return dict
    }

    private static func formatHost(_ host: NWEndpoint.Host) -> String {
        switch host {
        case .name(let name, _):
            return name
        case .ipv4(let address):
            return "\(address)"
        case .ipv6(let address):
            let raw = "\(address)"
            if let percent = raw.firstIndex(of: "%") {
                return String(raw[..<percent])
            }
            return raw
        @unknown default:
            return "\(host)"
        }
    }
}
