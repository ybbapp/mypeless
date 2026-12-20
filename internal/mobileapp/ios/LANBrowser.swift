import Darwin
import Foundation
import Network

final class LANBrowser: NSObject, NetServiceDelegate {
    private static let serviceType = "_mypeless._tcp"

    private struct ResolvedDevice {
        let id: String
        let name: String
        let host: String
        let ip: String
        let ips: [String]
        let port: Int
        let os: String
        let channel: String
        let rid: String
        let announce: Bool

        func toJSON() -> [String: Any] {
            return [
                "id": id,
                "name": name,
                "host": host,
                "ip": ip,
                "ips": ips,
                "port": port,
                "os": os,
                "channel": channel,
                "rid": rid,
                "announce": announce,
            ]
        }
    }

    private let browseQueue = DispatchQueue(label: "com.ybbapp.mypeless.lanbrowser")
    private var browser: NWBrowser?
    private var running = false
    private var resolvers: [String: NetService] = [:]
    private var resolverKeys: [ObjectIdentifier: String] = [:]
    private var txtByKey: [String: [String: String]] = [:]
    private var devicesByKey: [String: ResolvedDevice] = [:]
    private var lastEmittedSignature = ""

    deinit {
        stop()
    }

    func start() {
        runOnMain { [weak self] in
            self?.startOnMain()
        }
    }

    func stop() {
        runOnMain { [weak self] in
            self?.stopOnMain()
        }
    }

    private func runOnMain(_ work: @escaping () -> Void) {
        if Thread.isMainThread {
            work()
        } else {
            DispatchQueue.main.async(execute: work)
        }
    }

    private func startOnMain() {
        stopOnMain()
        running = true
        lastEmittedSignature = ""
        let descriptor = NWBrowser.Descriptor.bonjourWithTXTRecord(type: Self.serviceType, domain: nil)
        let params = NWParameters.tcp
        params.includePeerToPeer = true
        let nextBrowser = NWBrowser(for: descriptor, using: params)
        browser = nextBrowser

        nextBrowser.stateUpdateHandler = { [weak self, weak nextBrowser] state in
            DispatchQueue.main.async {
                guard let self, let nextBrowser, self.browser === nextBrowser, self.running else { return }
                if case .failed = state {
                    self.stopOnMain()
                }
            }
        }
        nextBrowser.browseResultsChangedHandler = { [weak self, weak nextBrowser] results, _ in
            DispatchQueue.main.async {
                guard let self, let nextBrowser, self.browser === nextBrowser, self.running else { return }
                self.handleResults(results)
            }
        }
        nextBrowser.start(queue: browseQueue)
        emitDevices(force: true)
    }

    private func stopOnMain() {
        running = false
        browser?.cancel()
        browser = nil
        for (_, service) in resolvers {
            service.delegate = nil
            service.stop()
        }
        resolvers.removeAll()
        resolverKeys.removeAll()
        txtByKey.removeAll()
        devicesByKey.removeAll()
        lastEmittedSignature = ""
    }

    private func handleResults(_ results: Set<NWBrowser.Result>) {
        var activeKeys = Set<String>()
        var changed = false

        for result in results {
            guard case .service(let name, let type, let domain, _) = result.endpoint else { continue }
            let key = "\(name)|\(type)|\(domain)"
            let txt = Self.extractTXTDictionary(from: result.metadata)
            if let role = txt["role"], !role.isEmpty, role.lowercased() != "desktop" {
                continue
            }
            activeKeys.insert(key)
            let previousTXT = txtByKey[key]
            let txtChanged = previousTXT != txt
            if !txt.isEmpty || previousTXT == nil {
                txtByKey[key] = txt
            }

            if let existing = devicesByKey[key], txtChanged {
                let mergedTXT = txt.isEmpty ? (previousTXT ?? [:]) : txt
                let updated = Self.makeDevice(
                    key: key,
                    serviceName: name,
                    ips: existing.ips,
                    port: existing.port,
                    txt: mergedTXT
                )
                devicesByKey[key] = updated
                changed = true
            }

            if resolvers[key] == nil && (devicesByKey[key] == nil || txtChanged) {
                resolveService(key: key, name: name, type: type, domain: domain)
            }
        }

        let staleKeys = Set(devicesByKey.keys).union(txtByKey.keys).union(resolvers.keys).subtracting(activeKeys)
        for key in staleKeys {
            if let service = resolvers.removeValue(forKey: key) {
                resolverKeys.removeValue(forKey: ObjectIdentifier(service))
                service.delegate = nil
                service.stop()
            }
            txtByKey.removeValue(forKey: key)
            if devicesByKey.removeValue(forKey: key) != nil {
                changed = true
            }
        }

        if changed {
            emitDevices(force: false)
        }
    }

    private func resolveService(key: String, name: String, type: String, domain: String) {
        if let old = resolvers.removeValue(forKey: key) {
            resolverKeys.removeValue(forKey: ObjectIdentifier(old))
            old.delegate = nil
            old.stop()
        }
        let service = NetService(domain: domain, type: type, name: name)
        service.includesPeerToPeer = true
        service.delegate = self
        resolvers[key] = service
        resolverKeys[ObjectIdentifier(service)] = key
        service.schedule(in: .main, forMode: .common)
        service.resolve(withTimeout: 5.0)
    }

    // MARK: - NetServiceDelegate

    func netServiceDidResolveAddress(_ sender: NetService) {
        let oid = ObjectIdentifier(sender)
        guard let key = resolverKeys.removeValue(forKey: oid) else { return }
        if resolvers[key] === sender {
            resolvers.removeValue(forKey: key)
        }
        sender.delegate = nil
        sender.stop()
        guard running else { return }

        let port = sender.port
        guard (1...65535).contains(port) else { return }
        let ips = Self.extractIPs(from: sender.addresses ?? [])
        guard !ips.isEmpty else { return }

        var txt = txtByKey[key] ?? [:]
        if let rawTXT = sender.txtRecordData() {
            let parsed = Self.extractTXTDictionary(from: rawTXT)
            for (k, v) in parsed where !v.isEmpty {
                txt[k] = v
            }
        }
        if let role = txt["role"], !role.isEmpty, role.lowercased() != "desktop" {
            if devicesByKey.removeValue(forKey: key) != nil {
                emitDevices(force: false)
            }
            return
        }
        txtByKey[key] = txt
        devicesByKey[key] = Self.makeDevice(
            key: key,
            serviceName: sender.name,
            ips: ips,
            port: port,
            txt: txt
        )
        emitDevices(force: false)
    }

    func netService(_ sender: NetService, didNotResolve errorDict: [String: NSNumber]) {
        let oid = ObjectIdentifier(sender)
        guard let key = resolverKeys.removeValue(forKey: oid) else { return }
        if resolvers[key] === sender {
            resolvers.removeValue(forKey: key)
        }
        sender.delegate = nil
        sender.stop()
    }

    // MARK: - Helpers

    private func emitDevices(force: Bool) {
        let sorted = devicesByKey.values.sorted {
            let lhs = $0.host.lowercased()
            let rhs = $1.host.lowercased()
            if lhs != rhs { return lhs < rhs }
            return $0.id < $1.id
        }
        let payload = sorted.map { $0.toJSON() }
        let sig: String
        if let data = try? JSONSerialization.data(withJSONObject: payload, options: [.sortedKeys]),
           let text = String(data: data, encoding: .utf8) {
            sig = text
        } else {
            sig = ""
        }
        if !force && sig == lastEmittedSignature {
            return
        }
        lastEmittedSignature = sig
        PluginHost.emit("remoteinput", "lanDevices", payload)
    }

    private static func makeDevice(key: String, serviceName: String, ips: [String], port: Int, txt: [String: String]) -> ResolvedDevice {
        let host = (txt["host"]?.trimmingCharacters(in: .whitespacesAndNewlines)).flatMap { $0.isEmpty ? nil : $0 } ?? serviceName
        let osRaw = (txt["os"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()).flatMap { $0.isEmpty ? nil : $0 } ?? "darwin"
        let channel = (txt["ch"]?.trimmingCharacters(in: .whitespacesAndNewlines)).flatMap { $0.isEmpty ? nil : $0 } ?? "stable"
        let rid = (txt["rid"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()) ?? ""
        let announceRaw = (txt["announce"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()) ?? ""
        let announce = announceRaw == "1" || announceRaw == "true"
        return ResolvedDevice(
            id: key,
            name: serviceName,
            host: host,
            ip: ips[0],
            ips: ips,
            port: port,
            os: osRaw,
            channel: channel,
            rid: rid,
            announce: announce
        )
    }

    private static func extractTXTDictionary(from metadata: NWBrowser.Result.Metadata) -> [String: String] {
        guard case .bonjour(let txtRecord) = metadata else { return [:] }
        var dict: [String: String] = [:]
        for (key, value) in txtRecord.dictionary {
            dict[key.lowercased()] = value.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        return dict
    }

    private static func extractTXTDictionary(from data: Data) -> [String: String] {
        let raw = NetService.dictionary(fromTXTRecord: data)
        var dict: [String: String] = [:]
        for (key, valueData) in raw {
            if let str = String(data: valueData, encoding: .utf8) {
                dict[key.lowercased()] = str.trimmingCharacters(in: .whitespacesAndNewlines)
            }
        }
        return dict
    }

    private static func extractIPs(from addresses: [Data]) -> [String] {
        var privateV4: [String] = []
        var otherV4: [String] = []
        var linkLocalV4: [String] = []
        var v6: [String] = []
        var seen = Set<String>()

        for data in addresses {
            guard data.count >= MemoryLayout<sockaddr>.size else { continue }
            let family: Int32 = data.withUnsafeBytes { ptr in
                Int32(ptr.load(as: sockaddr.self).sa_family)
            }
            if family == AF_INET, data.count >= MemoryLayout<sockaddr_in>.size {
                var addr = data.withUnsafeBytes { $0.load(as: sockaddr_in.self) }
                let hostOrder = UInt32(bigEndian: addr.sin_addr.s_addr)
                let a = (hostOrder >> 24) & 0xFF
                let b = (hostOrder >> 16) & 0xFF
                // Skip unspecified, loopback, and multicast/reserved.
                if a == 0 || a == 127 || a >= 224 { continue }
                var buf = [CChar](repeating: 0, count: Int(INET_ADDRSTRLEN))
                guard inet_ntop(AF_INET, &addr.sin_addr, &buf, socklen_t(buf.count)) != nil else { continue }
                let ip = String(cString: buf)
                guard seen.insert(ip).inserted else { continue }
                if a == 10 || (a == 172 && (16...31).contains(b)) || (a == 192 && b == 168) {
                    privateV4.append(ip)
                } else if a == 169 && b == 254 {
                    linkLocalV4.append(ip)
                } else {
                    otherV4.append(ip)
                }
            } else if family == AF_INET6, data.count >= MemoryLayout<sockaddr_in6>.size {
                var addr = data.withUnsafeBytes { $0.load(as: sockaddr_in6.self) }
                let bytes = withUnsafeBytes(of: &addr.sin6_addr) { Array($0) }
                guard bytes.count == 16 else { continue }
                // Skip unspecified (::), loopback (::1), multicast (ff00::/8), and link-local (fe80::/10).
                let isZeroPrefix = bytes[0..<15].allSatisfy { $0 == 0 }
                if isZeroPrefix && (bytes[15] == 0 || bytes[15] == 1) { continue }
                if bytes[0] == 0xFF { continue }
                if bytes[0] == 0xFE && (bytes[1] & 0xC0) == 0x80 { continue }
                var buf = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
                guard inet_ntop(AF_INET6, &addr.sin6_addr, &buf, socklen_t(buf.count)) != nil else { continue }
                let ip = String(cString: buf)
                guard seen.insert(ip).inserted else { continue }
                v6.append(ip)
            }
        }
        return privateV4 + otherV4 + linkLocalV4 + v6
    }
}
