import Foundation

// Shared actor isolating dictionary page-cache access and keeping bundled/external pack
// handles cached across words for both MypelessKeyboard.appex and the in-app embedded keyboard.
// Only pure local decode/prewarm and O(1) pointer swaps run on this actor — never Keychain IPC,
// SHA-256 verification, or network I/O.
actor PinyinWorker {
    static func resolveAppexBundle() -> Bundle {
        if let pluginsURL = Bundle.main.builtInPlugInsURL {
            let appexURL = pluginsURL.appendingPathComponent("MypelessKeyboard.appex")
            if let appexBundle = Bundle(url: appexURL) {
                return appexBundle
            }
        }
        return Bundle.main
    }

    private let packBundle: Bundle
    private lazy var base: MPYFile? = packBundle.url(forResource: "base-zh", withExtension: "pack").flatMap {
        try? MPYFile(url: $0, personal: false, bundled: true)
    }
    private lazy var english: MPYFile? = packBundle.url(forResource: "base-en", withExtension: "pack").flatMap {
        try? MPYFile(url: $0, personal: false, bundled: true)
    }
    private lazy var assoc: AssocPack? = packBundle.url(forResource: "assoc-zh", withExtension: "pack").flatMap {
        try? AssocPack(url: $0, bundled: true)
    }
    private var personal: MPYFile?
    private var domains = [MPYFile]()
    private var lexicon = SupplementaryLexicon.empty

    init(packBundle: Bundle = .main) {
        self.packBundle = packBundle
    }

    func prewarmBundledPacks() {
        _ = base
        _ = english
        _ = assoc
    }

    func setLexicon(_ value: SupplementaryLexicon) {
        lexicon = value
    }

    // O(1) non-blocking atomic handle swap (<0.01ms); Keychain reads, disk checks,
    // SHA-256 verification, and domain pack downloads all execute off-actor.
    func installExternalPacks(personal: MPYFile?? = nil, domains: [MPYFile]? = nil) {
        if let personal {
            self.personal = personal
        }
        if let domains {
            self.domains = domains
        }
    }

    func query(_ session: PinyinSession, limit: Int, extraAssociations: [String] = []) throws -> [PinyinCandidate] {
        try Task.checkCancellation()
        let decoder = PinyinDecoder(base: base, personal: personal, english: english, assoc: assoc, domains: domains)
        if session.raw.isEmpty {
            return session.previous.isEmpty ? [] : try decoder.nextForContext(
                session.previous,
                generation: session.generation,
                extra: extraAssociations,
                limit: 16
            )
        }
        let decoded = try decoder.decode(session.raw, previous: session.previous, generation: session.generation, limit: limit)
        return lexicon.mergeChineseCandidates(
            raw: session.raw,
            decoded: decoded,
            generation: session.generation,
            secure: session.secure
        )
    }

    func suggestEnglish(_ word: String) -> [String] {
        guard english != nil else { return [] }
        let decoder = PinyinDecoder(base: nil, personal: nil, english: english)
        return (try? decoder.decodeEnglish(word, limit: 6)) ?? []
    }
}

// Isolated background coordinator for all Keychain IPC (IMEPackStore), disk
// pack verification, and recommended domain downloads so PinyinWorker.query is
// never head-of-line blocked during keyboard startup or remote sync.
actor ExternalPackLoader {
    private var personalStamp: String = ""
    private var domainSignature: String = ""
    private var failedDomainDownloads = Set<String>()
    private var inFlightDomains = Set<String>()

    func refreshPacks(shared: Bool, into worker: PinyinWorker) async {
        guard !Task.isCancelled else { return }
        var personalUpdate: MPYFile?? = nil
        if !shared {
            if !personalStamp.isEmpty {
                personalStamp = ""
                personalUpdate = .some(nil)
            }
        } else if let store = try? IMEPackStore() {
            let stamp = store.fastStamp()
            if stamp != personalStamp {
                let loaded = try? store.snapshot()
                personalStamp = stamp
                personalUpdate = .some(loaded)
            }
        }
        let domainsUpdate = loadChangedDomains(force: false)
        if personalUpdate != nil || domainsUpdate != nil {
            await worker.installExternalPacks(personal: personalUpdate, domains: domainsUpdate)
        }
    }

    // Background domain pack sync: works on free Apple developer accounts (no App Group required)
    // by reading the small recommendedPacks manifest from shared Keychain and caching verified
    // packs into the keyboard extension's own Application Support/IME/domains/ directory.
    func syncRecommendedDomains(hostConfig: [String: Any]?, into worker: PinyinWorker) async {
        guard !Task.isCancelled, let store = try? IMEPackStore() else { return }
        let recommended = store.recommendedPacks()
        guard !recommended.isEmpty else {
            if let domains = loadChangedDomains(force: false) {
                await worker.installExternalPacks(domains: domains)
            }
            return
        }
        var updated = false
        for pack in recommended {
            if Task.isCancelled { break }
            let key = "\(pack.id):\(pack.sha)"
            if store.installedDomainSHA(for: pack.id) == pack.sha { continue }
            if failedDomainDownloads.contains(key) || inFlightDomains.contains(key) { continue }
            guard let request = makeDomainRequest(pack: pack, hostConfig: hostConfig) else { continue }
            inFlightDomains.insert(key)
            defer { inFlightDomains.remove(key) }
            do {
                let config = URLSessionConfiguration.ephemeral
                config.timeoutIntervalForRequest = 15
                config.timeoutIntervalForResource = 45
                let session = URLSession(configuration: config)
                defer { session.finishTasksAndInvalidate() }
                let (data, response) = try await session.data(for: request)
                guard (response as? HTTPURLResponse)?.statusCode == 200,
                      data.count == pack.bytes else {
                    failedDomainDownloads.insert(key)
                    continue
                }
                try store.installDomainPack(id: pack.id, expectedSHA: pack.sha, expectedBytes: pack.bytes, data: data)
                updated = true
            } catch {
                if Task.isCancelled || (error as? URLError)?.code == .cancelled {
                    break
                }
                failedDomainDownloads.insert(key)
            }
        }
        if updated, let domains = loadChangedDomains(force: true) {
            await worker.installExternalPacks(domains: domains)
        }
    }

    private func loadChangedDomains(force: Bool) -> [MPYFile]? {
        guard let store = try? IMEPackStore() else { return nil }
        let urls = store.installedDomainURLs()
        let sig = urls.map { url -> String in
            let sha = store.installedDomainSHA(for: url.deletingPathExtension().lastPathComponent) ?? ""
            return url.lastPathComponent + ":" + sha
        }.joined(separator: "|")
        guard force || sig != domainSignature else { return nil }
        domainSignature = sig
        return urls.prefix(IMEPackStore.maxDomainPacks).compactMap {
            try? MPYFile(url: $0, personal: false, bundled: true)
        }
    }

    private func makeDomainRequest(pack: RecommendedPack, hostConfig: [String: Any]?) -> URLRequest? {
        if pack.url.hasPrefix("https://") || pack.url.hasPrefix("http://") {
            guard let url = URL(string: pack.url) else { return nil }
            return URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 15)
        }
        guard pack.url.hasPrefix("/"),
              let host = hostConfig,
              let ip = host["ip"] as? String,
              let port = host["computePort"] as? Int,
              let token = host["computeToken"] as? String,
              let device = host["deviceID"] as? String else { return nil }
        var comps = URLComponents()
        comps.scheme = "http"
        comps.host = ip.contains(":") ? "[\(ip)]" : ip
        comps.port = port
        if let qIdx = pack.url.firstIndex(of: "?") {
            comps.path = String(pack.url[..<qIdx])
            comps.percentEncodedQuery = String(pack.url[pack.url.index(after: qIdx)...])
        } else {
            comps.path = pack.url
        }
        guard let url = comps.url else { return nil }
        var req = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 15)
        req.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
        req.setValue(device, forHTTPHeaderField: "X-Mypeless-Device-ID")
        return req
    }
}
