import Combine
import Foundation
import Network

struct DiscoveredMac: Identifiable, Equatable, Sendable {
    let id: String
    let name: String
    let host: String
    let port: Int
}

@MainActor
final class BonjourMacBrowser: ObservableObject {
    @Published private(set) var discovered: [DiscoveredMac] = []
    @Published private(set) var isSearching = false

    private var browser: NWBrowser?
    private var resolvers: [String: NWConnection] = [:]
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
            if discovered.contains(where: { $0.id == name }) || resolvers[name] != nil {
                continue
            }
            resolve(name: name, endpoint: result.endpoint)
        }
        discovered.removeAll { !activeIDs.contains($0.id) }
        for key in resolvers.keys where !activeIDs.contains(key) {
            resolvers[key]?.cancel()
            resolvers.removeValue(forKey: key)
        }
    }

    private func resolve(name: String, endpoint: NWEndpoint) {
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
                    self?.resolvers.removeValue(forKey: name)
                    guard case .hostPort(let host, let port) = remote else { return }
                    let hostString = Self.formatHost(host)
                    let entry = DiscoveredMac(id: name, name: name, host: hostString, port: Int(port.rawValue))
                    self?.upsert(entry)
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
