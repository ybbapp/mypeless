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
    private lazy var bundledBase: MPYFile? = packBundle.url(forResource: "base-zh", withExtension: "pack").flatMap {
        try? MPYFile(url: $0, personal: false, bundled: true)
    }
    private lazy var bundledEnglish: MPYFile? = packBundle.url(forResource: "base-en", withExtension: "pack").flatMap {
        try? MPYFile(url: $0, personal: false, bundled: true)
    }
    private lazy var bundledAssoc: AssocPack? = packBundle.url(forResource: "assoc-zh", withExtension: "pack").flatMap {
        try? AssocPack(url: $0, bundled: true)
    }
    private lazy var bundledLM: LanguageModelPack? = packBundle.url(forResource: "lm-zh", withExtension: "pack").flatMap {
        try? LanguageModelPack(url: $0, verifyFull: false)
    }
    private var overrideBase: MPYFile?
    private var overrideEnglish: MPYFile?
    private var overrideAssoc: AssocPack?
    private var overrideLM: LanguageModelPack?
    private var personal: MPYFile?
    private var domains = [MPYFile]()
    private var lexicon = SupplementaryLexicon.empty

    private var base: MPYFile? { overrideBase ?? bundledBase }
    private var english: MPYFile? { overrideEnglish ?? bundledEnglish }
    private var assoc: AssocPack? { overrideAssoc ?? bundledAssoc }
    private var lm: LanguageModelPack? { overrideLM ?? bundledLM }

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

    func clearTransientCache() {
        cachedDecoder?.clearCache()
        cachedDecoder = nil
        cachedDecoderKey = nil
    }

    private var cachedDecoder: PinyinDecoder?
    private var cachedDecoderKey: (ObjectIdentifier?, ObjectIdentifier?, ObjectIdentifier?, ObjectIdentifier?, ObjectIdentifier?, [ObjectIdentifier])?

    private func decoder() -> PinyinDecoder {
        let key: (ObjectIdentifier?, ObjectIdentifier?, ObjectIdentifier?, ObjectIdentifier?, ObjectIdentifier?, [ObjectIdentifier]) = (
            base.map(ObjectIdentifier.init),
            personal.map(ObjectIdentifier.init),
            english.map(ObjectIdentifier.init),
            assoc.map(ObjectIdentifier.init),
            lm.map(ObjectIdentifier.init),
            domains.map(ObjectIdentifier.init)
        )
        if let existing = cachedDecoder, let existingKey = cachedDecoderKey,
           existingKey.0 == key.0 && existingKey.1 == key.1 && existingKey.2 == key.2 &&
           existingKey.3 == key.3 && existingKey.4 == key.4 && existingKey.5 == key.5 {
            return existing
        }
        let created = PinyinDecoder(base: base, personal: personal, english: english, assoc: assoc, domains: domains, lm: lm)
        cachedDecoder = created
        cachedDecoderKey = key
        return created
    }

    // O(1) non-blocking atomic handle swap (<0.01ms); Keychain reads, disk checks,
    // SHA-256 verification, and pack downloads all execute off-actor.
    // On UNIX, atomically renaming a replacement file leaves existing mmap'd inodes
    // valid until the previous MPYFile is released by ARC (zero SIGBUS).
    func installExternalPacks(
        personal: MPYFile?? = nil,
        domains: [MPYFile]? = nil,
        baseOverride: (base: MPYFile?, english: MPYFile?, assoc: AssocPack?)? = nil,
        lmOverride: LanguageModelPack?? = nil
    ) {
        if let personal {
            self.personal = personal
        }
        if let domains {
            self.domains = domains
        }
        if let baseOverride {
            self.overrideBase = baseOverride.base
            self.overrideEnglish = baseOverride.english
            self.overrideAssoc = baseOverride.assoc
        }
        if let lmOverride {
            self.overrideLM = lmOverride
        }
        clearTransientCache()
    }

    func activeBaseOverrideFlags() -> (base: Bool, english: Bool, assoc: Bool) {
        (overrideBase != nil, overrideEnglish != nil, overrideAssoc != nil)
    }

    func hasActiveLMOverride() -> Bool {
        overrideLM != nil
    }

    func query(_ session: PinyinSession, limit: Int, extraAssociations: [String] = []) throws -> [PinyinCandidate] {
        try Task.checkCancellation()
        let decoder = self.decoder()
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

// Streams HTTP responses directly to a `.part` file on disk with optional `Range` resume
// so downloading the 44 MiB full base pack never buffers the payload in RAM.
private final class StreamingFileDownloader: NSObject, URLSessionDataDelegate {
    private let destination: URL
    private let expectedBytes: Int
    private let resumeOffset: Int
    private let lock = NSLock()
    private var fileHandle: FileHandle?
    private var receivedBytes = 0
    private var removePartOnError = false
    private var finished = false
    private var cancelled = false
    private var continuation: CheckedContinuation<Void, Error>?
    private var task: URLSessionDataTask?
    private var session: URLSession?

    init(destination: URL, expectedBytes: Int, resumeOffset: Int) {
        self.destination = destination
        self.expectedBytes = expectedBytes
        self.resumeOffset = resumeOffset
        self.receivedBytes = resumeOffset
    }

    func download(request: URLRequest, configuration: URLSessionConfiguration) async throws {
        try Task.checkCancellation()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                lock.lock()
                if cancelled || Task.isCancelled {
                    lock.unlock()
                    cont.resume(throwing: URLError(.cancelled))
                    return
                }
                continuation = cont
                let urlSession = URLSession(configuration: configuration, delegate: self, delegateQueue: nil)
                session = urlSession
                let dataTask = urlSession.dataTask(with: request)
                task = dataTask
                lock.unlock()
                dataTask.resume()
            }
        } onCancel: {
            lock.lock()
            cancelled = true
            let activeTask = task
            lock.unlock()
            activeTask?.cancel()
        }
    }

    private func complete(error: Error?) {
        lock.lock()
        guard !finished else {
            lock.unlock()
            return
        }
        finished = true
        let handle = fileHandle
        fileHandle = nil
        let shouldRemove = removePartOnError
        let cont = continuation
        continuation = nil
        let activeSession = session
        session = nil
        task = nil
        lock.unlock()

        if error == nil {
            try? handle?.synchronize()
        }
        try? handle?.close()
        if shouldRemove {
            try? FileManager.default.removeItem(at: destination)
        }
        activeSession?.finishTasksAndInvalidate()
        if let error {
            cont?.resume(throwing: error)
        } else {
            cont?.resume(returning: ())
        }
    }

    private func openFileForWriting(append: Bool) throws -> FileHandle {
        let fm = FileManager.default
        if append && fm.fileExists(atPath: destination.path) {
            let handle = try FileHandle(forWritingTo: destination)
            try handle.seekToEnd()
            return handle
        }
        try? fm.removeItem(at: destination)
        guard fm.createFile(atPath: destination.path, contents: nil, attributes: nil) else {
            throw MPYError.unavailable
        }
        #if os(iOS)
        try? fm.setAttributes(
            [.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication],
            ofItemAtPath: destination.path
        )
        #endif
        return try FileHandle(forWritingTo: destination)
    }

    func urlSession(
        _ session: URLSession,
        dataTask: URLSessionDataTask,
        didReceive response: URLResponse,
        completionHandler: @escaping (URLSession.ResponseDisposition) -> Void
    ) {
        guard let http = response as? HTTPURLResponse else {
            completionHandler(.cancel)
            complete(error: MPYError.unavailable)
            return
        }
        let append: Bool
        if http.statusCode == 206 && resumeOffset > 0 {
            if let contentRange = http.value(forHTTPHeaderField: "Content-Range"),
               !contentRange.hasPrefix("bytes \(resumeOffset)-") {
                lock.lock()
                removePartOnError = true
                lock.unlock()
                completionHandler(.cancel)
                complete(error: MPYError.invalid)
                return
            }
            append = true
        } else if http.statusCode == 200 {
            append = false
        } else if http.statusCode == 416 {
            lock.lock()
            removePartOnError = true
            lock.unlock()
            completionHandler(.cancel)
            complete(error: MPYError.invalid)
            return
        } else {
            completionHandler(.cancel)
            complete(error: MPYError.unavailable)
            return
        }
        do {
            let handle = try openFileForWriting(append: append)
            lock.lock()
            fileHandle = handle
            receivedBytes = append ? resumeOffset : 0
            lock.unlock()
            completionHandler(.allow)
        } catch {
            completionHandler(.cancel)
            complete(error: MPYError.unavailable)
        }
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        lock.lock()
        guard let handle = fileHandle else {
            lock.unlock()
            dataTask.cancel()
            complete(error: MPYError.unavailable)
            return
        }
        if receivedBytes + data.count > expectedBytes {
            removePartOnError = true
            lock.unlock()
            dataTask.cancel()
            complete(error: MPYError.tooLarge)
            return
        }
        do {
            try handle.write(contentsOf: data)
            receivedBytes += data.count
            lock.unlock()
        } catch {
            lock.unlock()
            dataTask.cancel()
            complete(error: MPYError.unavailable)
        }
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        if let error {
            complete(error: error)
            return
        }
        lock.lock()
        let ok = receivedBytes == expectedBytes
        if !ok {
            removePartOnError = false
        }
        lock.unlock()
        complete(error: ok ? nil : MPYError.unavailable)
    }
}

// Isolated background coordinator for all Keychain IPC (IMEPackStore), disk
// pack verification, base pack LAN/cloud sync, and recommended domain downloads
// so PinyinWorker.query is never head-of-line blocked during startup or sync.
actor ExternalPackLoader {
    private static let baseSyncFailureCooldown: TimeInterval = 5 * 60
    private static let baseManifestTimeout: TimeInterval = 5
    private static let basePackRequestTimeout: TimeInterval = 30
    private static let basePackResourceTimeout: TimeInterval = 180
    private static let basePackMaxConcurrentDownloads = 4

    private let storeFactory: () -> IMEPackStore?
    private var personalStamp: String = ""
    private var baseManifestStamp: String = ""
    private var domainSignature: String = ""
    private var failedDomainDownloads = Set<String>()
    private var inFlightDomains = Set<String>()
    private var baseSyncInFlight = false
    private var userDomainsSyncInFlight = false
    private var baseSyncFailedAt = [String: TimeInterval]()

    #if os(iOS)
    init(storeFactory: @escaping () -> IMEPackStore? = { try? IMEPackStore() }) {
        self.storeFactory = storeFactory
    }
    #else
    init(storeFactory: @escaping () -> IMEPackStore? = { nil }) {
        self.storeFactory = storeFactory
    }
    #endif

    func isSyncing() -> Bool {
        baseSyncInFlight || userDomainsSyncInFlight
    }

    func refreshPacks(shared: Bool, into worker: PinyinWorker) async {
        guard !Task.isCancelled else { return }
        let store = storeFactory()
        var personalUpdate: MPYFile?? = nil
        if !shared {
            if !personalStamp.isEmpty {
                personalStamp = ""
                personalUpdate = .some(nil)
            }
        } else if let store {
            let stamp = store.fastStamp()
            if stamp != personalStamp {
                let loaded = try? store.snapshot()
                personalStamp = stamp
                personalUpdate = .some(loaded)
            }
        }
        let baseAndLM = loadChangedBaseAndLMOverride(store: store)
        let domainsUpdate = loadChangedDomains(store: store, force: false)
        if personalUpdate != nil || domainsUpdate != nil || baseAndLM != nil {
            let lmUpdate: LanguageModelPack?? = baseAndLM.map { $0.lm }
            await worker.installExternalPacks(
                personal: personalUpdate,
                domains: domainsUpdate,
                baseOverride: baseAndLM?.baseOverride,
                lmOverride: lmUpdate
            )
        }
    }

    // Background full base pack + optional lm-zh sync:
    // 1. Prefer LAN PC HTTP endpoint when host config provides ip/lanIP + computePort + computeToken.
    // 2. Fall back to GitHub Release (ime-packs-latest primary -> latest fallback) when allowCloudFallback == true,
    //    no complete core pack or missing lm-zh, and non-expensive network access (Wi-Fi) is available.
    // 3. Stream directly to disk with Range resume, verify 64 KiB SHA-256 + magic, atomic rename,
    //    and commit manifest.json last (core 3 packs commit even if optional lm-zh fails).
    // 4. Persist sync-meta.json and post Darwin notification so .appex hot-reloads immediately.
    @discardableResult
    func syncBasePacks(
        hostConfig: [String: Any]?,
        allowCloudFallback: Bool,
        shared: Bool = true,
        force: Bool = false,
        into worker: PinyinWorker?
    ) async -> Bool {
        guard !Task.isCancelled, !baseSyncInFlight, let store = storeFactory() else { return false }
        baseSyncInFlight = true
        defer { baseSyncInFlight = false }

        if force {
            baseSyncFailedAt.removeAll()
        }

        let now = Date().timeIntervalSince1970
        let installed = store.installedBaseManifest()
        let installedComplete = installed.map { store.hasCompleteBasePacks(for: $0) } ?? false
        let installedLM = store.installedOptionalPackURL(id: "lm-zh") != nil
        var lastError = ""
        var lanAttempted = false

        if let lan = Self.extractLANHost(from: hostConfig) {
            let sourceKey = "lan:\(lan.ip):\(lan.port)"
            if force || !isInCooldown(sourceKey: sourceKey, now: now) {
                lanAttempted = true
                let result = await syncBasePacksFromSource(
                    baseURL: nil,
                    lanHost: lan,
                    allowExpensive: true,
                    installed: installedComplete ? installed : nil,
                    store: store
                )
                switch result {
                case .synced:
                    baseSyncFailedAt.removeValue(forKey: sourceKey)
                    store.cleanupBasePackPartFiles()
                    let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
                    store.writeSyncMeta(BaseSyncMeta(lastSyncAt: nowMs, lastSyncSource: "lan", lastError: ""))
                    IMEPackStore.postBasePacksUpdatedNotification()
                    if let worker {
                        await refreshPacks(shared: shared, into: worker)
                    }
                    return true
                case .upToDate:
                    baseSyncFailedAt.removeValue(forKey: sourceKey)
                    let prevMeta = store.readSyncMeta()
                    let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
                    let ts = prevMeta.lastSyncAt > 0 ? prevMeta.lastSyncAt : nowMs
                    let src = prevMeta.lastSyncSource == "seed" ? "lan" : prevMeta.lastSyncSource
                    store.writeSyncMeta(BaseSyncMeta(lastSyncAt: ts, lastSyncSource: src, lastError: ""))
                    return true
                case .cancelled:
                    return false
                case .failed(let code):
                    lastError = code
                    baseSyncFailedAt[sourceKey] = Date().timeIntervalSince1970
                }
            }
        }

        let needsCloud = !installedComplete || !installedLM
        if allowCloudFallback && needsCloud && !Task.isCancelled {
            let cloudKey = "cloud:github"
            if force || !isInCooldown(sourceKey: cloudKey, now: Date().timeIntervalSince1970) {
                var cloudFinalOutcome: BaseSyncOutcome = .failed("offline")
                for cloudBaseURL in IMEPackStore.cloudBaseURLs {
                    if Task.isCancelled {
                        cloudFinalOutcome = .cancelled
                        break
                    }
                    let outcome = await syncBasePacksFromSource(
                        baseURL: cloudBaseURL,
                        lanHost: nil,
                        allowExpensive: false,
                        installed: installedComplete ? installed : nil,
                        store: store
                    )
                    cloudFinalOutcome = outcome
                    switch outcome {
                    case .synced, .upToDate, .cancelled:
                        break
                    case .failed(let code):
                        // Don't retry fallback URL on metered network.
                        if code == "metered" {
                            break
                        }
                        continue
                    }
                    break
                }
                switch cloudFinalOutcome {
                case .synced:
                    baseSyncFailedAt.removeValue(forKey: cloudKey)
                    store.cleanupBasePackPartFiles()
                    let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
                    store.writeSyncMeta(BaseSyncMeta(lastSyncAt: nowMs, lastSyncSource: "cloud", lastError: ""))
                    IMEPackStore.postBasePacksUpdatedNotification()
                    if let worker {
                        await refreshPacks(shared: shared, into: worker)
                    }
                    return true
                case .upToDate:
                    baseSyncFailedAt.removeValue(forKey: cloudKey)
                    let prevMeta = store.readSyncMeta()
                    let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
                    let ts = prevMeta.lastSyncAt > 0 ? prevMeta.lastSyncAt : nowMs
                    let src = prevMeta.lastSyncSource == "seed" ? "cloud" : prevMeta.lastSyncSource
                    store.writeSyncMeta(BaseSyncMeta(lastSyncAt: ts, lastSyncSource: src, lastError: ""))
                    return true
                case .cancelled:
                    return false
                case .failed(let code):
                    lastError = code
                    baseSyncFailedAt[cloudKey] = Date().timeIntervalSince1970
                }
            }
        }

        if force || !installedComplete {
            var meta = store.readSyncMeta()
            if installedComplete && !lanAttempted && lastError.isEmpty {
                meta.lastError = ""
            } else {
                meta.lastError = lastError.isEmpty ? (installedComplete ? "" : "offline") : lastError
            }
            store.writeSyncMeta(meta)
        }
        return false
    }

    // Background LAN user-imported domain sync (`/api/compute/ime/domains/manifest` + `<id>.pack`).
    // Prioritized ahead of hosted recommended packs, prunes obsolete `user-*.pack` cleanly, and
    // fires Darwin notification `mypeless.ime.basepacks.updated` so .appex hot-reloads immediately.
    @discardableResult
    func syncUserDomains(hostConfig: [String: Any]?, into worker: PinyinWorker?) async -> Bool {
        guard !Task.isCancelled, !userDomainsSyncInFlight,
              let store = storeFactory(),
              let lan = Self.extractLANHost(from: hostConfig) else {
            return false
        }
        userDomainsSyncInFlight = true
        defer { userDomainsSyncInFlight = false }

        var comps = URLComponents()
        comps.scheme = "http"
        comps.host = lan.ip.contains(":") ? "[\(lan.ip)]" : lan.ip
        comps.port = lan.port
        comps.path = "/api/compute/ime/domains/manifest"
        guard let manifestURL = comps.url else { return false }

        let sessionConfig = URLSessionConfiguration.ephemeral
        sessionConfig.timeoutIntervalForRequest = Self.baseManifestTimeout
        sessionConfig.timeoutIntervalForResource = 30
        let session = URLSession(configuration: sessionConfig)
        defer { session.finishTasksAndInvalidate() }

        var manifestReq = URLRequest(url: manifestURL, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: Self.baseManifestTimeout)
        manifestReq.setValue("Bearer " + lan.token, forHTTPHeaderField: "Authorization")
        if let deviceID = lan.deviceID {
            manifestReq.setValue(deviceID, forHTTPHeaderField: "X-Mypeless-Device-ID")
        }

        let remote: UserDomainsManifest
        do {
            let (data, response) = try await session.data(for: manifestReq)
            guard (response as? HTTPURLResponse)?.statusCode == 200 else {
                return false
            }
            remote = try IMEPackStore.parseUserDomainsManifest(from: data)
        } catch {
            return false
        }

        let installed = store.installedUserDomainsManifest()
        let allPresent = remote.packs.allSatisfy { entry in
            store.installedDomainSHA(for: entry.id) == entry.sha256
        }
        if let installed, installed.revision == remote.revision && allPresent {
            return true
        }

        var downloadedPacks = [UserDomainPackEntry]()
        for entry in remote.packs {
            if Task.isCancelled { return false }
            if store.installedDomainSHA(for: entry.id) == entry.sha256 {
                downloadedPacks.append(entry)
                continue
            }
            var packComps = URLComponents()
            packComps.scheme = "http"
            packComps.host = lan.ip.contains(":") ? "[\(lan.ip)]" : lan.ip
            packComps.port = lan.port
            packComps.path = entry.path ?? "/api/compute/ime/domains/\(entry.file)"
            guard let packURL = packComps.url else { continue }
            var req = URLRequest(url: packURL, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 20)
            req.setValue("Bearer " + lan.token, forHTTPHeaderField: "Authorization")
            if let deviceID = lan.deviceID {
                req.setValue(deviceID, forHTTPHeaderField: "X-Mypeless-Device-ID")
            }
            do {
                let (data, response) = try await session.data(for: req)
                guard (response as? HTTPURLResponse)?.statusCode == 200,
                      data.count == entry.bytes else {
                    continue
                }
                try store.installDomainPack(id: entry.id, expectedSHA: entry.sha256, expectedBytes: entry.bytes, data: data)
                downloadedPacks.append(entry)
            } catch {
                if Task.isCancelled || (error as? URLError)?.code == .cancelled {
                    return false
                }
                continue
            }
        }

        // Only persist manifest when all listed packs succeeded (or remote.packs is empty for delete-all).
        guard downloadedPacks.count == remote.packs.count else {
            return false
        }
        do {
            try store.saveUserDomainsManifest(remote)
            IMEPackStore.postBasePacksUpdatedNotification()
            if let worker, let domains = loadChangedDomains(store: store, force: true) {
                await worker.installExternalPacks(domains: domains)
            }
            return true
        } catch {
            return false
        }
    }

    // Background domain pack sync: works on free Apple developer accounts (no App Group required)
    // by reading the small recommendedPacks manifest from shared Keychain and caching verified
    // packs into the keyboard extension's own Application Support/IME/domains/ directory.
    func syncRecommendedDomains(hostConfig: [String: Any]?, into worker: PinyinWorker) async {
        guard !Task.isCancelled, let store = storeFactory() else { return }
        let recommended = store.recommendedPacks()
        guard !recommended.isEmpty else {
            if let domains = loadChangedDomains(store: store, force: false) {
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
        if updated, let domains = loadChangedDomains(store: store, force: true) {
            await worker.installExternalPacks(domains: domains)
        }
    }

    private enum BaseSyncOutcome {
        case synced
        case upToDate
        case failed(String)
        case cancelled
    }

    private static func mapSyncError(_ error: Error, allowExpensive: Bool) -> String {
        if let urlErr = error as? URLError {
            switch urlErr.code {
            case .timedOut:
                return "timeout"
            case .dataNotAllowed:
                return "metered"
            case .notConnectedToInternet, .networkConnectionLost, .cannotConnectToHost, .cannotFindHost, .dnsLookupFailed:
                if !allowExpensive {
                    return "metered"
                }
                return "offline"
            default:
                return "failed"
            }
        }
        if let mpyErr = error as? MPYError, mpyErr == .invalid {
            return "verify_failed"
        }
        return "failed"
    }

    private struct LANHostInfo {
        let ip: String
        let port: Int
        let token: String
        let deviceID: String?
    }

    private static func extractLANHost(from rawConfig: [String: Any]?) -> LANHostInfo? {
        guard let rawConfig else { return nil }
        let selected: [String: Any]
        let outerDeviceID = (rawConfig["deviceID"] as? String).flatMap { $0.isEmpty ? nil : $0 }
        if let hosts = rawConfig["hosts"] as? [[String: Any]], !hosts.isEmpty {
            let activeID = (rawConfig["activeHostID"] as? String)?.lowercased() ?? ""
            selected = hosts.first { item in
                guard !activeID.isEmpty, let token = item["computeToken"] as? String else { return false }
                return tokenMatchesID(token, id: activeID)
            } ?? hosts.first!
        } else {
            selected = rawConfig
        }
        let rawIP = (selected["ip"] as? String)
            ?? (selected["lanIP"] as? String)
            ?? (selected["ips"] as? [String])?.first
        guard let ip = rawIP?.trimmingCharacters(in: .whitespacesAndNewlines),
              !ip.isEmpty,
              let port = (selected["computePort"] as? Int) ?? (selected["computePort"] as? NSNumber)?.intValue,
              (1...65535).contains(port),
              let token = selected["computeToken"] as? String,
              !token.isEmpty else {
            return nil
        }
        let deviceID = (selected["deviceID"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? outerDeviceID
        return LANHostInfo(ip: ip, port: port, token: token, deviceID: deviceID)
    }

    private static func tokenMatchesID(_ token: String, id: String) -> Bool {
        let lower = id.lowercased()
        return lower.count >= 8 && token.lowercased().hasPrefix(lower)
    }

    private func isInCooldown(sourceKey: String, now: TimeInterval) -> Bool {
        guard let failedAt = baseSyncFailedAt[sourceKey] else { return false }
        if now - failedAt >= Self.baseSyncFailureCooldown {
            baseSyncFailedAt.removeValue(forKey: sourceKey)
            return false
        }
        return true
    }

    private func makeManifestURL(baseURL: String?, lanHost: LANHostInfo?) -> URL? {
        if let lanHost {
            var comps = URLComponents()
            comps.scheme = "http"
            comps.host = lanHost.ip.contains(":") ? "[\(lanHost.ip)]" : lanHost.ip
            comps.port = lanHost.port
            comps.path = "/api/compute/ime/packs/manifest"
            return comps.url
        }
        guard let baseURL else { return nil }
        return URL(string: baseURL + "ime-base-manifest.json")
    }

    private static func makePackURL(entry: BasePackEntry, baseURL: String?, lanHost: LANHostInfo?) -> URL? {
        if let lanHost {
            var comps = URLComponents()
            comps.scheme = "http"
            comps.host = lanHost.ip.contains(":") ? "[\(lanHost.ip)]" : lanHost.ip
            comps.port = lanHost.port
            comps.path = entry.path ?? "/api/compute/ime/packs/\(entry.file)"
            return comps.url
        }
        guard let baseURL else { return nil }
        return URL(string: baseURL + entry.file)
    }

    private struct PackDownloadJob {
        let entry: BasePackEntry
        let isOptional: Bool
    }

    private struct PackDownloadResult {
        let entry: BasePackEntry
        let isOptional: Bool
        let result: Result<Void, Error>
    }

    private static func makePackSessionConfiguration(allowExpensive: Bool) -> URLSessionConfiguration {
        let packConfig = URLSessionConfiguration.ephemeral
        packConfig.timeoutIntervalForRequest = Self.basePackRequestTimeout
        packConfig.timeoutIntervalForResource = Self.basePackResourceTimeout
        packConfig.allowsExpensiveNetworkAccess = allowExpensive
        packConfig.allowsConstrainedNetworkAccess = allowExpensive
        return packConfig
    }

    // Off-actor streaming download + 64 KiB SHA-256 verification + atomic fsync/rename into
    // a distinct `.part` file per entry.id so up to 4 packs download and verify concurrently.
    private static func downloadAndCommitPack(
        _ entry: BasePackEntry,
        baseURL: String?,
        lanHost: LANHostInfo?,
        allowExpensive: Bool,
        store: IMEPackStore
    ) async -> Result<Void, Error> {
        if Task.isCancelled {
            return .failure(URLError(.cancelled))
        }
        guard let dir = store.baseDirectory else { return .failure(MPYError.unavailable) }
        let existingURL = dir.appendingPathComponent(entry.file)
        if (try? IMEPackStore.verifyPackFile(
            at: existingURL,
            expectedBytes: entry.bytes,
            expectedSHA256: entry.sha256,
            format: entry.format
        )) != nil {
            return .success(())
        }
        guard let partURL = store.basePackPartURL(for: entry),
              let packURL = makePackURL(entry: entry, baseURL: baseURL, lanHost: lanHost) else {
            return .failure(MPYError.unavailable)
        }

        var resumeOffset = 0
        var st = stat()
        if lstat(partURL.path, &st) == 0 && (st.st_mode & S_IFMT) == S_IFREG {
            let currentSize = Int(st.st_size)
            if currentSize == entry.bytes {
                if (try? store.commitBasePackFile(id: entry.id, tempFileURL: partURL, entry: entry)) != nil {
                    return .success(())
                }
                try? FileManager.default.removeItem(at: partURL)
            } else if currentSize > 0 && currentSize < entry.bytes {
                resumeOffset = currentSize
            } else {
                try? FileManager.default.removeItem(at: partURL)
            }
        }

        var req = URLRequest(url: packURL, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: Self.basePackRequestTimeout)
        if let lanHost {
            req.setValue("Bearer " + lanHost.token, forHTTPHeaderField: "Authorization")
            if let deviceID = lanHost.deviceID {
                req.setValue(deviceID, forHTTPHeaderField: "X-Mypeless-Device-ID")
            }
        }
        if resumeOffset > 0 {
            req.setValue("bytes=\(resumeOffset)-", forHTTPHeaderField: "Range")
        }

        let downloader = StreamingFileDownloader(
            destination: partURL,
            expectedBytes: entry.bytes,
            resumeOffset: resumeOffset
        )
        let packConfig = makePackSessionConfiguration(allowExpensive: allowExpensive)
        do {
            try await downloader.download(request: req, configuration: packConfig)
        } catch {
            return .failure(error)
        }
        if Task.isCancelled {
            return .failure(URLError(.cancelled))
        }
        do {
            try store.commitBasePackFile(id: entry.id, tempFileURL: partURL, entry: entry)
            return .success(())
        } catch {
            try? FileManager.default.removeItem(at: partURL)
            return .failure(error)
        }
    }

    private func syncBasePacksFromSource(
        baseURL: String?,
        lanHost: LANHostInfo?,
        allowExpensive: Bool,
        installed: BasePackManifest?,
        store: IMEPackStore
    ) async -> BaseSyncOutcome {
        guard let manifestURL = makeManifestURL(baseURL: baseURL, lanHost: lanHost) else {
            return .failed("failed")
        }
        let manifestConfig = URLSessionConfiguration.ephemeral
        manifestConfig.timeoutIntervalForRequest = Self.baseManifestTimeout
        manifestConfig.timeoutIntervalForResource = Self.baseManifestTimeout * 2
        manifestConfig.allowsExpensiveNetworkAccess = allowExpensive
        manifestConfig.allowsConstrainedNetworkAccess = allowExpensive
        let manifestSession = URLSession(configuration: manifestConfig)
        defer { manifestSession.finishTasksAndInvalidate() }

        var manifestReq = URLRequest(url: manifestURL, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: Self.baseManifestTimeout)
        if let lanHost {
            manifestReq.setValue("Bearer " + lanHost.token, forHTTPHeaderField: "Authorization")
            if let deviceID = lanHost.deviceID {
                manifestReq.setValue(deviceID, forHTTPHeaderField: "X-Mypeless-Device-ID")
            }
        }

        let remote: BasePackManifest
        do {
            let (data, response) = try await manifestSession.data(for: manifestReq)
            let statusCode = (response as? HTTPURLResponse)?.statusCode ?? 0
            if statusCode == 503 || statusCode == 404 {
                return .failed(lanHost != nil ? "server_unavailable" : "failed")
            }
            guard statusCode == 200 else {
                return .failed("failed")
            }
            remote = try IMEPackStore.parseBaseManifest(from: data)
        } catch {
            if Task.isCancelled || (error as? URLError)?.code == .cancelled {
                return .cancelled
            }
            return .failed(Self.mapSyncError(error, allowExpensive: allowExpensive))
        }

        let coreUpToDate = installed?.version == remote.version
        let remoteOptionals = remote.optionalPacks ?? []
        let optionalsUpToDate = remoteOptionals.allSatisfy { opt in
            installed?.optionalEntry(id: opt.id)?.sha256 == opt.sha256 &&
            store.installedOptionalPackURL(id: opt.id) != nil
        }
        if coreUpToDate && optionalsUpToDate {
            return .upToDate
        }

        _ = try? store.ensureBaseDirectory()

        // Build the wave of needed required core packs + optional packs (up to 4 concurrent).
        var jobs = [PackDownloadJob]()
        if !coreUpToDate {
            for entry in remote.packs {
                jobs.append(PackDownloadJob(entry: entry, isOptional: false))
            }
        }
        var succeededOptionalIDs = Set<String>()
        for entry in remoteOptionals {
            let alreadyInstalled = installed?.optionalEntry(id: entry.id)?.sha256 == entry.sha256 &&
                store.installedOptionalPackURL(id: entry.id) != nil
            if alreadyInstalled {
                succeededOptionalIDs.insert(entry.id)
            } else {
                jobs.append(PackDownloadJob(entry: entry, isOptional: true))
            }
        }

        var firstCoreError: Error?
        var optionalChanged = false
        var optionalErrorCode: String?

        await withTaskGroup(of: PackDownloadResult.self) { group in
            let maxConcurrent = min(Self.basePackMaxConcurrentDownloads, jobs.count)
            var nextIndex = 0

            func enqueueNext() {
                guard nextIndex < jobs.count, firstCoreError == nil, !Task.isCancelled else { return }
                let job = jobs[nextIndex]
                nextIndex += 1
                group.addTask {
                    let result = await Self.downloadAndCommitPack(
                        job.entry,
                        baseURL: baseURL,
                        lanHost: lanHost,
                        allowExpensive: allowExpensive,
                        store: store
                    )
                    return PackDownloadResult(entry: job.entry, isOptional: job.isOptional, result: result)
                }
            }

            for _ in 0..<maxConcurrent {
                enqueueNext()
            }

            while let item = await group.next() {
                if !item.isOptional {
                    switch item.result {
                    case .success:
                        enqueueNext()
                    case .failure(let error):
                        // Required core pack failure cancels all sibling downloads immediately.
                        if firstCoreError == nil {
                            firstCoreError = error
                        }
                        group.cancelAll()
                    }
                } else {
                    switch item.result {
                    case .success:
                        succeededOptionalIDs.insert(item.entry.id)
                        if installed?.optionalEntry(id: item.entry.id)?.sha256 != item.entry.sha256 {
                            optionalChanged = true
                        }
                    case .failure(let error):
                        // Optional pack failure is isolated & non-fatal; never cancel core packs.
                        if !Task.isCancelled && (error as? URLError)?.code != .cancelled {
                            optionalErrorCode = Self.mapSyncError(error, allowExpensive: allowExpensive)
                        }
                    }
                    enqueueNext()
                }
            }
        }

        if Task.isCancelled {
            return .cancelled
        }
        if let coreError = firstCoreError {
            if (coreError as? URLError)?.code == .cancelled {
                return .cancelled
            }
            return .failed(Self.mapSyncError(coreError, allowExpensive: allowExpensive))
        }

        // Preserve manifest order for optional packs (falling back to previously verified optional on failure).
        var committedOptionals = [BasePackEntry]()
        for entry in remoteOptionals {
            if succeededOptionalIDs.contains(entry.id) {
                committedOptionals.append(entry)
            } else if let prevOpt = installed?.optionalEntry(id: entry.id),
                      store.installedOptionalPackURL(id: prevOpt.id) != nil {
                committedOptionals.append(prevOpt)
            }
        }

        // If core was already up-to-date and no optional pack succeeded/changed, report optional failure.
        if coreUpToDate && !optionalChanged {
            return .failed(optionalErrorCode ?? "failed")
        }

        let manifestToCommit = BasePackManifest(
            schema: remote.schema,
            version: remote.version,
            tier: remote.tier,
            packs: remote.packs,
            optionalPacks: committedOptionals.isEmpty ? nil : committedOptionals
        )
        do {
            try store.commitBaseManifest(manifestToCommit)
            return .synced
        } catch {
            return .failed(Self.mapSyncError(error, allowExpensive: allowExpensive))
        }
    }

    private func loadChangedBaseAndLMOverride(store: IMEPackStore?) -> (
        baseOverride: (base: MPYFile?, english: MPYFile?, assoc: AssocPack?),
        lm: LanguageModelPack?
    )? {
        guard let store else { return nil }
        let stamp = store.baseManifestStamp()
        guard stamp != baseManifestStamp else { return nil }
        baseManifestStamp = stamp
        guard !stamp.isEmpty else {
            return ((nil, nil, nil), nil)
        }
        let newLM: LanguageModelPack?
        if let lmURL = store.installedOptionalPackURL(id: "lm-zh") {
            // O(1) header + mmap open (`verifyFull: false`) inside .appex prevents Jetsam OOM.
            newLM = try? LanguageModelPack(url: lmURL, verifyFull: false)
        } else {
            newLM = nil
        }
        guard store.installedBaseManifest() != nil,
              let baseURL = store.installedBasePackURL(id: "base-zh"),
              let englishURL = store.installedBasePackURL(id: "base-en"),
              let assocURL = store.installedBasePackURL(id: "assoc-zh"),
              // Files committed via IMEPackStore.commitBasePackFile already passed streaming
              // 64 KiB SHA-256 + magic + atomic manifest verification. Use bundled: true here
              // for O(1) header validation (~4 KiB) instead of touching all 46.4 MiB pages on
              // every .appex cold start (prevents iOS Keyboard Extension Jetsam OOM).
              let newBase = try? MPYFile(url: baseURL, personal: false, bundled: true),
              let newEnglish = try? MPYFile(url: englishURL, personal: false, bundled: true),
              let newAssoc = try? AssocPack(url: assocURL, bundled: true) else {
            return ((nil, nil, nil), newLM)
        }
        return ((newBase, newEnglish, newAssoc), newLM)
    }

    private func loadChangedDomains(store: IMEPackStore?, force: Bool) -> [MPYFile]? {
        guard let store else { return nil }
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
