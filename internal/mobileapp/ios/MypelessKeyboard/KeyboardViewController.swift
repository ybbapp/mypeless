import CryptoKit
import UIKit
import WebKit

enum Palette {
    static func rgb(_ value: Int, alpha: CGFloat = 1) -> UIColor {
        UIColor(red: CGFloat(value >> 16) / 255, green: CGFloat((value >> 8) & 255) / 255,
                blue: CGFloat(value & 255) / 255, alpha: alpha)
    }

    static func adaptive(_ light: Int, _ dark: Int) -> UIColor {
        UIColor { trait in rgb(trait.userInterfaceStyle == .dark ? dark : light) }
    }

    static func adaptiveColor(light: UIColor, dark: UIColor) -> UIColor {
        UIColor { trait in trait.userInterfaceStyle == .dark ? dark : light }
    }

    // Native Liquid Glass translucent palette (aligned with iOS 26 system keyboard chrome)
    static let canvas: UIColor = .clear
    static let surface = adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.88),
        dark: UIColor.white.withAlphaComponent(0.14)
    )
    static let pressed = adaptiveColor(
        light: UIColor(red: 0.86, green: 0.90, blue: 0.95, alpha: 0.92),
        dark: UIColor.white.withAlphaComponent(0.26)
    )
    static let cardSurface = adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.86),
        dark: UIColor.white.withAlphaComponent(0.13)
    )
    static let cardPressed = adaptiveColor(
        light: UIColor(red: 0.86, green: 0.90, blue: 0.95, alpha: 0.92),
        dark: UIColor.white.withAlphaComponent(0.24)
    )
    static let cardBorder = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.08),
        dark: UIColor.white.withAlphaComponent(0.12)
    )
    static let capsuleSurface = adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.90),
        dark: UIColor.white.withAlphaComponent(0.16)
    )
    static let capsulePressed = adaptiveColor(
        light: UIColor(red: 0.86, green: 0.90, blue: 0.95, alpha: 0.94),
        dark: UIColor.white.withAlphaComponent(0.28)
    )
    static let bannerSurface = adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.94),
        dark: UIColor(red: 0.10, green: 0.13, blue: 0.19, alpha: 0.88)
    )

    static let primary = adaptive(0x0f172a, 0xf8fafc)
    static let secondary = adaptiveColor(
        light: rgb(0x475569),
        dark: UIColor.white.withAlphaComponent(0.72)
    )
    static let border = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.08),
        dark: UIColor.white.withAlphaComponent(0.14)
    )
    static let divider = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.12),
        dark: UIColor.white.withAlphaComponent(0.16)
    )
    static let candidatePressed = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.10),
        dark: UIColor.white.withAlphaComponent(0.28)
    )
    static let candidatePrimary = capsuleSurface

    // Mypeless Mint Wave signature tokens (Voice CTA & Teal accents)
    static let mintSoft = adaptiveColor(
        light: UIColor(red: 0.86, green: 0.96, blue: 0.93, alpha: 0.88),
        dark: UIColor(red: 0.08, green: 0.24, blue: 0.21, alpha: 0.72)
    )
    static let mintSoftPressed = adaptiveColor(
        light: UIColor(red: 0.78, green: 0.93, blue: 0.89, alpha: 0.96),
        dark: UIColor(red: 0.11, green: 0.31, blue: 0.27, alpha: 0.86)
    )
    static let mintSoftBorder = adaptiveColor(
        light: rgb(0x0d9488, alpha: 0.28),
        dark: rgb(0x2dd4bf, alpha: 0.38)
    )
    static let mintIcon = adaptive(0x0f766e, 0x5eead4)
    static let mintText = adaptive(0x0f766e, 0xecfefa)

    // Mypeless Indigo signature tokens (AI Polish & Active Host switcher)
    static let indigoSoft = adaptiveColor(
        light: UIColor(red: 0.92, green: 0.94, blue: 1.0, alpha: 0.88),
        dark: UIColor(red: 0.14, green: 0.17, blue: 0.32, alpha: 0.72)
    )
    static let indigoSoftPressed = adaptiveColor(
        light: UIColor(red: 0.85, green: 0.89, blue: 0.99, alpha: 0.96),
        dark: UIColor(red: 0.19, green: 0.23, blue: 0.42, alpha: 0.86)
    )
    static let indigoSoftBorder = adaptiveColor(
        light: rgb(0x4f46e5, alpha: 0.24),
        dark: rgb(0x818cf8, alpha: 0.38)
    )
    static let indigoIcon = adaptive(0x4338ca, 0xa5b4fc)
    static let indigoAccent = adaptive(0x4f46e5, 0x818cf8)

    // Precision Slate & Blue utility badge tokens
    static let slateBadge = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.06),
        dark: UIColor.white.withAlphaComponent(0.10)
    )
    static let blueSoft = adaptiveColor(
        light: UIColor(red: 0.90, green: 0.94, blue: 1.0, alpha: 0.88),
        dark: UIColor(red: 0.14, green: 0.26, blue: 0.48, alpha: 0.68)
    )
    static let blueAccent = adaptive(0x2563eb, 0x3b82f6)

    static let micFill = mintSoft
    static let micPressed = mintSoftPressed
    static let placeholder = secondary
    static let warning = adaptive(0xb45309, 0xfdba74)
    static let mint = rgb(0x34d399), coral = rgb(0xfb7185), indigo = rgb(0x818cf8), amber = rgb(0xfbbf24)
}

// Thread-safe holder so UserLexiconStore is initialized off the main thread
// without blocking first-frame keyboard startup, while reads stay non-blocking.
private final class UserLexiconBox {
    private let lock = NSLock()
    private var store: UserLexiconStore?

    func current() -> UserLexiconStore? {
        lock.lock()
        defer { lock.unlock() }
        return store
    }

    func getOrCreate() -> UserLexiconStore {
        if let existing = current() { return existing }
        let created = UserLexiconStore()
        lock.lock()
        if let existing = store {
            lock.unlock()
            return existing
        }
        store = created
        lock.unlock()
        return created
    }
}

// Thread-safe holder so SyncedClipboardStore is initialized off the main thread
// without blocking first-frame keyboard startup.
private final class SyncedClipboardBox {
    private let lock = NSLock()
    private var store: SyncedClipboardStore?

    func current() -> SyncedClipboardStore? {
        lock.lock()
        defer { lock.unlock() }
        return store
    }

    func getOrCreate() -> SyncedClipboardStore {
        if let existing = current() { return existing }
        let created = SyncedClipboardStore()
        lock.lock()
        if let existing = store {
            lock.unlock()
            return existing
        }
        store = created
        lock.unlock()
        return created
    }
}

// Actor isolation serializes page-cache access and keeps bundled/external pack
// handles cached across words. Only pure local decode/prewarm and O(1) pointer
// swaps run on this actor — never Keychain IPC, SHA-256 verification, or network I/O.
private actor PinyinWorker {
    private lazy var base: MPYFile? = Bundle.main.url(forResource: "base-zh", withExtension: "pack").flatMap {
        try? MPYFile(url: $0, personal: false, bundled: true)
    }
    private lazy var english: MPYFile? = Bundle.main.url(forResource: "base-en", withExtension: "pack").flatMap {
        try? MPYFile(url: $0, personal: false, bundled: true)
    }
    private lazy var assoc: AssocPack? = Bundle.main.url(forResource: "assoc-zh", withExtension: "pack").flatMap {
        try? AssocPack(url: $0, bundled: true)
    }
    private var personal: MPYFile?
    private var domains = [MPYFile]()
    private var lexicon = SupplementaryLexicon.empty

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
private actor ExternalPackLoader {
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

final class KeyboardViewController: UIInputViewController, WKScriptMessageHandler, WKNavigationDelegate, WKUIDelegate {
    private enum Phase { case idle, opening, recording, processing }
    private var phase = Phase.idle
    private var host: [String: Any]?
    private var hosts = [[String: Any]]()
    private var routes = [IMEEndpoint]()
    private var choice: Int?
    private var route: IMEEndpoint? { routes.first { choice == nil || $0.index == choice } }
    private var discovery: IMERouteTask?
    private var submission: IMERouteTask?
    private var retry: Timer?
    private var expiry: Timer?
    private var buffered: Data?
    private var reachedLimit = false
    private var pending: String?
    private var pendingMeta: (rawText: String?, aiModel: String?, polished: Bool)?
    private var fallback = false
    private var needsVoiceArm = false
    private var hostVoiceArmed = false
    private var hostBridgeSessionID: String?
    private var lastHostBridgeSeq = -1
    private var hostBridgeDeliveredSessionID: String?
    private var hostStartAckTimer: Timer?
    private var hostProcessingTimeout: Timer?
    private var hostPingTimer: Timer?
    private var awaitingHostPing = false
    private var localCaptureWatchdog: Timer?
    private var triedLocalCaptureInAttempt = false
    private var fetchingHostVoiceState = false
    private var hostVoiceStateQueued = false
    private var generation = 0
    private var origin: String?
    private var liveText = ""
    private var sharedID: String?
    private var previewTask: IMERouteTask?
    private var previewBytes = 0
    private var lastPreview = Date()
    private var web: WKWebView?
    private var audio = Data()
    private let pendingAutoVoiceKey = "mypeless.ime.pendingAutoVoiceAt"
    private let pendingReopenVoiceDeckKey = "mypeless.ime.pendingReopenVoiceDeckAt"
    private var clock: Timer?
    private var started = Date()
    private var lastChunk = Date()
    private var visible = false
    private var attention = false
    private var liveTelemetryPatch = IMEStreamTelemetry()
    private var textPolishPreview = ""

    // Scheme B inline voice caption state (markedText + pop queue + post-polish revert)
    private var voicePopQueue = VoicePopQueue()
    private var voicePopTimer: Timer?
    private var voiceInlineTailTimer: Timer?
    private var inlineTracker = InlineVoiceEditTracker()
    private var voiceMarkedActive: Bool { inlineTracker.markedActive }
    private var lastVoiceMarkedText: String { inlineTracker.lastMarkedText }
    private var revertToRawState: RevertToRawState?
    private var revertExpiryTimer: Timer?
    private var textPolishActive = false

    // Unified v3 UI structure
    private let topStrip = TopStripView()
    private let body = UIView()
    private let grid = KeyboardGrid()
    private let oneHandedRail = UIView()
    private let oneHandedRestoreButton = UIButton(type: .system)
    private let oneHandedFlipButton = UIButton(type: .system)
    private let candidateGrid = CandidateGridPanel()
    private let drawerPanel = DrawerPanelView()
    private let popupOverlay = KeyPopupView()

    // Redesigned Voice Deck UI (inside body)
    private let voiceDeck = VoiceDeckView()

    // Zero-conflict integration hooks for external personal lexicon / local learning units.
    var onCandidateBoost: ((_ raw: String, _ candidates: [PinyinCandidate], _ previous: String) -> [PinyinCandidate])?
    var onExtraAssociations: ((_ contextTail: String, _ limit: Int) -> [String])?
    var onWordCommitted: ((_ text: String, _ keys: String, _ previous: String) -> Void)?

    // IME state
    private let worker = PinyinWorker()
    private let packLoader = ExternalPackLoader()
    private let storeQueue = DispatchQueue(label: "mypeless.ime.store", qos: .utility, target: .global(qos: .utility))
    private let lexiconQueue = DispatchQueue(label: "mypeless.ime.lexicon", qos: .utility, target: .global(qos: .utility))
    private let userLexicon = UserLexiconBox()
    private let syncedClipboard = SyncedClipboardBox()
    private var lexiconStore = SupplementaryLexicon.empty
    private var session = PinyinSession()
    private var dismissedAssocTail: String?
    private var decoding: Task<Void, Never>?
    private var expansionTask: Task<Void, Never>?
    private var packRefreshTask: Task<Void, Never>?
    private var domainSyncTask: Task<Void, Never>?
    private var domainSyncHostKey: String?
    private var activeDecodeID = 0
    private var decodeWatchdog: DispatchWorkItem?
    private var appearGeneration = 0
    private var receivingResult = false
    private var receiveQueued = false
    private var edit = 0
    private var document: UUID?
    private var hadAccess = false
    private var selfEditUntil: TimeInterval = 0
    private var markedTextActive = false
    private var lastMarkedText = ""
    private var queued = [PinyinSession.Event]()
    private var showingVoice = false
    private var drawerOpen = false
    private var candidateExpanded = false
    private var expandedFetched = false
    private var lastLimitHit = false
    private var feedbackMessage: String?

    // Clipboard quick-paste state
    private var clipState: TopStripView.ClipboardDisplay = .none
    private var syncedClipOffer: SyncedClipboardStore.Item?
    private var syncedClipExpiryTimer: Timer?
    private var clipChangeCount: Int?
    private var lastProbedClipCount: Int?
    private var initialClipboardProbeArmed = false
    private var cachedClipPreviewText: String?
    private var cachedExtractedLink: ExtractedLink?
    private var clipDetectedPatterns: InputFieldProfile.ClipboardPatterns?
    private let dismissedClipDefaultsKey = "mypeless.ime.dismissedClipChangeCount"

    // Smart input field profile & AutoFill quick-switch state
    private var fieldProfile = InputFieldProfile()
    private var autofillDismissedInDocument = false

    // One-handed mode state (portrait only; automatically full-width in landscape)
    private var oneHandedMode: OneHandedMode = .off
    private let oneHandedDefaultsKey = "mypeless.ime.oneHandedMode"

    // Adjustable 4-tier keyboard height preset & clipboard preview (fast local mirror cache; synced async from Keychain)
    private var heightPreset: KeyboardHeightPreset = .defaultPreset
    private var pendingHeightSync = false
    private var clipboardPreviewPref = false
    private let cachedHeightPresetKey = "mypeless.ime.cached.keyboardHeight"
    private let cachedClipboardPreviewKey = "mypeless.ime.cached.clipboardPreview"

    // Layout constraints
    private var keyboardHeight: NSLayoutConstraint!
    private var topStripTop: NSLayoutConstraint!
    private var topStripHeight: NSLayoutConstraint!

    override func loadView() {
        inputView = KeyboardInputView(frame: .zero, inputViewStyle: .keyboard)
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .clear
        view.isOpaque = false
        body.backgroundColor = .clear
        body.isOpaque = false

        heightPreset = loadCachedHeightPreset()
        clipboardPreviewPref = loadCachedClipboardPreview()
        // Immediately prewarm bundled local dictionaries (pure mmap/pread, zero Keychain/network)
        // so the very first keystroke hits warm handles.
        Task(priority: .userInitiated) { [worker] in
            await worker.prewarmBundledPacks()
        }
        // Initialize local self-learning lexicon strictly off the main thread so first-frame
        // keyboard startup is never blocked by App Group container / JSON I/O.
        lexiconQueue.async { [userLexicon] in
            _ = userLexicon.getOrCreate()
        }
        wireUserLexiconHooks()
        let initialMetrics = heightPreset.metrics(
            isCompactHeight: traitCollection.verticalSizeClass == .compact,
            isSecure: secure
        )
        keyboardHeight = view.heightAnchor.constraint(equalToConstant: initialMetrics.totalHeight)
        keyboardHeight.priority = UILayoutPriority(999)
        keyboardHeight.isActive = true

        grid.controller = self
        grid.popupOverlay = popupOverlay
        grid.send = { [weak self] event in self?.handle(event) }
        grid.onCharacterTyped = { [weak self] in
            self?.dismissClipboardOnTyping()
            self?.dismissRevertToRaw()
        }
        grid.onDoubleSpacePeriod = { [weak self] in self?.insertDoubleSpacePeriod() }
        grid.onTrackpadChanged = { [weak self] active in self?.handleTrackpadChanged(active) }
        grid.onMoveCursor = { [weak self] dir in self?.moveCursor(by: dir) ?? false }

        topStrip.onToggleDrawer = { [weak self] in self?.toggleDrawer() }
        topStrip.onToggleDrawerHosts = { [weak self] in self?.toggleDrawerHostsPage() }
        topStrip.onOpenSettings = { [weak self] in self?.openSettingsPage() }
        topStrip.onStartVoice = { [weak self] in self?.startVoice() }
        topStrip.onPolish = { [weak self] in self?.polish() }
        topStrip.onExitVoice = { [weak self] in self?.reject() }
        topStrip.onToggleVoiceHosts = { [weak self] in self?.toggleDrawerInVoice() }
        topStrip.onSkipPolish = { [weak self] in self?.skipPolish() }
        topStrip.onRevertToRaw = { [weak self] in self?.applyRevertToRaw() }
        topStrip.onDismissRevertToRaw = { [weak self] in self?.dismissRevertToRaw() }
        topStrip.onPasteClipboard = { [weak self] in self?.pasteFromTopStrip() }
        topStrip.onPasteClipboardLink = { [weak self] in self?.pasteLinkFromTopStrip() }
        topStrip.onDismissClipboard = { [weak self] in self?.dismissClipboard() }
        topStrip.onPasteSyncedClipboard = { [weak self] in self?.pasteSyncedClipboardFromTopStrip() }
        topStrip.onDismissSyncedClipboard = { [weak self] in self?.dismissSyncedClipboard() }
        topStrip.onSwitchForAutofill = { [weak self] in self?.switchToSystemKeyboardForAutofill() }
        topStrip.onDismissAutofill = { [weak self] in self?.dismissAutofillPrompt() }
        topStrip.onReturnFromSuggestions = { [weak self] in self?.returnToIdleToolbar() }
        topStrip.candidateBar.send = { [weak self] event in self?.handle(event) }
        topStrip.candidateBar.onToggleExpand = { [weak self] in self?.toggleCandidateExpanded() }
        topStrip.englishSuggestions.offlineSuggest = { [weak self] word in
            guard let self else { return [] }
            return await self.worker.suggestEnglish(word)
        }
        topStrip.englishSuggestions.lexiconLookup = { [weak self] word in
            guard let self else { return .empty }
            return self.lexiconStore.match(word, secure: self.secure)
        }
        topStrip.englishSuggestions.pick = { [weak self] word, prefix in
            self?.applyEnglishSuggestion(word: word, prefix: prefix)
        }
        topStrip.englishSuggestions.onAvailabilityChanged = { [weak self] _ in
            self?.syncTopStripMode()
        }

        candidateGrid.isHidden = true
        candidateGrid.onPick = { [weak self] index in
            self?.handle(.pickCandidate(index))
        }
        candidateGrid.onDelete = { [weak self] in
            self?.handle(.delete)
        }
        candidateGrid.onCollapse = { [weak self] in
            self?.setCandidateExpanded(false)
        }

        drawerPanel.isHidden = true
        drawerPanel.onPolish = { [weak self] in self?.polishFromDrawer() }
        drawerPanel.onPaste = { [weak self] in self?.pasteFromDrawer() }
        drawerPanel.onPickPhrase = { [weak self] text in self?.insertCommonPhrase(text) }
        drawerPanel.onSelectHost = { [weak self] idx in self?.selectHost(idx) }
        drawerPanel.onCycleOneHanded = { [weak self] in self?.cycleOneHandedMode() }
        drawerPanel.onToggleNumpad = { [weak self] in self?.toggleNumpadFromDrawer() }
        drawerPanel.onDismissKeyboard = { [weak self] in self?.hideKeyboard() }
        drawerPanel.onOpenSettings = { [weak self] in self?.openSettingsPage() }
        drawerPanel.onPageChanged = { [weak self] _ in self?.refreshDrawerTopStrip() }

        setupOneHandedRail()
        setupVoicePanel()

        topStrip.translatesAutoresizingMaskIntoConstraints = false
        body.translatesAutoresizingMaskIntoConstraints = false
        popupOverlay.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(topStrip)
        view.addSubview(body)

        body.addSubview(grid)
        body.addSubview(oneHandedRail)

        for child in [candidateGrid, drawerPanel, voiceDeck] {
            body.addSubview(child)
            child.translatesAutoresizingMaskIntoConstraints = false
            NSLayoutConstraint.activate([
                child.topAnchor.constraint(equalTo: body.topAnchor),
                child.bottomAnchor.constraint(equalTo: body.bottomAnchor),
                child.leadingAnchor.constraint(equalTo: body.leadingAnchor),
                child.trailingAnchor.constraint(equalTo: body.trailingAnchor)
            ])
        }

        view.addSubview(popupOverlay)
        let safe = view.safeAreaLayoutGuide
        let initialStripTopInset: CGFloat = secure ? 0 : initialMetrics.topInset
        let initialFullStripHeight: CGFloat = secure ? 0 : (initialMetrics.topInset + initialMetrics.stripHeight)
        topStrip.contentTopInset = initialStripTopInset
        topStripTop = topStrip.topAnchor.constraint(equalTo: safe.topAnchor, constant: secure ? initialMetrics.topInset : 0)
        topStripHeight = topStrip.heightAnchor.constraint(equalToConstant: initialFullStripHeight)
        NSLayoutConstraint.activate([
            topStrip.leadingAnchor.constraint(equalTo: safe.leadingAnchor),
            topStrip.trailingAnchor.constraint(equalTo: safe.trailingAnchor),
            topStripTop,
            topStripHeight,

            body.leadingAnchor.constraint(equalTo: safe.leadingAnchor),
            body.trailingAnchor.constraint(equalTo: safe.trailingAnchor),
            body.topAnchor.constraint(equalTo: topStrip.bottomAnchor),
            body.bottomAnchor.constraint(equalTo: safe.bottomAnchor),

            popupOverlay.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            popupOverlay.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            popupOverlay.topAnchor.constraint(equalTo: view.topAnchor),
            popupOverlay.bottomAnchor.constraint(equalTo: view.bottomAnchor)
        ])

        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeReady, object: nil) }
        }, IMEStore.resultNotification, nil, .deliverImmediately)
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeHostVoiceState, object: nil) }
        }, HostVoiceBridgeSpec.stateNotification(isBeta: Self.isBetaChannel) as CFString, nil, .deliverImmediately)
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeSyncedClipboardUpdated, object: nil) }
        }, SyncedClipboardStore.updatedNotification, nil, .deliverImmediately)
        NotificationCenter.default.addObserver(self, selector: #selector(receive), name: .imeReady, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleHostVoiceStateNotification), name: .imeHostVoiceState, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleSyncedClipboardUpdated), name: .imeSyncedClipboardUpdated, object: nil)
        loadSupplementaryLexicon()
    }

    private func setupVoicePanel() {
        voiceDeck.isHidden = true
        voiceDeck.onTapHostPill = { [weak self] in self?.toggleDrawerInVoice() }
        voiceDeck.onTapBackgroundMic = { [weak self] in self?.activateBackgroundMicFromDeck() }
        voiceDeck.onAcceptBgMicGuide = { [weak self] in self?.activateBackgroundMicFromDeck() }
        voiceDeck.onDismissBgMicGuide = { [weak self] in self?.dismissBackgroundMicGuide() }
        voiceDeck.onPrimaryAction = { [weak self] in self?.dictate() }
        voiceDeck.onOpenGuide = { [weak self] in self?.openApp() }
        voiceDeck.onBackToKeyboard = { [weak self] in self?.reject() }
        voiceDeck.onCancel = { [weak self] in self?.reject() }
        voiceDeck.onRedo = { [weak self] in self?.redoVoice() }
        voiceDeck.onReturnKey = { [weak self] in self?.handleVoiceDeckReturnKey() }
        voiceDeck.onCopyPending = { [weak self] in self?.copyPendingText() }
        voiceDeck.onInsertPending = { [weak self] in self?.accept() }
        voiceDeck.onSkipPolish = { [weak self] in self?.skipPolish() }
    }

    deinit {
        CFNotificationCenterRemoveEveryObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque())
    }

    // MARK: - Lifecycle & Adjustable 4-Tier Layout Heights (zero jump across modes)

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        appearGeneration += 1
        let currentAppear = appearGeneration
        visible = true
        fallback = false
        needsVoiceArm = false
        showingVoice = false
        drawerOpen = false
        candidateExpanded = false
        expandedFetched = false
        feedbackMessage = nil
        initialClipboardProbeArmed = false
        pendingHeightSync = false

        heightPreset = loadCachedHeightPreset()
        clipboardPreviewPref = loadCachedClipboardPreview()
        oneHandedMode = OneHandedMode(rawValue: sharedDefaults.integer(forKey: oneHandedDefaultsKey)) ?? .off

        grid.prepareHaptics()
        resetTyping(newField: true)
        grid.reset(preferredLayout: fieldProfile.preferredLayout)
        // Shield initial slide-up transition from spurious host selectionDidChange wiping first keystroke.
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.12

        syncContextAssociation(allowDuringSelfEdit: true)
        choice = nil
        hosts = []
        host = nil
        routes = []

        updateHeights()
        render()

        let shared = hasFullAccess
        packRefreshTask?.cancel()
        packRefreshTask = Task.detached(priority: .utility) { [packLoader, worker] in
            await packLoader.refreshPacks(shared: shared, into: worker)
        }
        loadAsyncStoreState(appearGeneration: currentAppear, fullAccess: shared)
        refreshSyncedClipboardOffer(appearGeneration: currentAppear)
        scheduleDeferredClipboardProbe(appearGeneration: currentAppear)
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        if !session.composing && queued.isEmpty {
            let latestProfile = InputFieldProfile(proxy: textDocumentProxy)
            if latestProfile != fieldProfile {
                applyFieldProfile(forceReset: true)
                grid.show(session)
                syncTopStripMode()
            }
            syncContextAssociation(allowDuringSelfEdit: true)
            grid.refresh()
            receive()
        } else {
            grid.syncGlobe()
        }
    }

    override func viewWillDisappear(_ animated: Bool) {
        visible = false
        appearGeneration += 1
        resetTyping()
        grid.suspend()
        candidateGrid.stopDeleting()
        popupOverlay.dismissAll()
        generation += 1
        discovery?.cancel(); discovery = nil
        packRefreshTask?.cancel(); packRefreshTask = nil
        domainSyncTask?.cancel(); domainSyncTask = nil
        domainSyncHostKey = nil
        receivingResult = false
        receiveQueued = false
        initialClipboardProbeArmed = false
        pendingHeightSync = false
        retry?.invalidate()
        expiry?.invalidate()
        hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
        hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
        hostPingTimer?.invalidate(); hostPingTimer = nil
        awaitingHostPing = false
        localCaptureWatchdog?.invalidate(); localCaptureWatchdog = nil
        triedLocalCaptureInAttempt = false
        fetchingHostVoiceState = false
        hostVoiceStateQueued = false
        submission?.cancel(); submission = nil
        invalidateVoiceTimers()
        voicePopQueue.reset()
        inlineTracker.reset()
        dismissRevertToRaw(syncStrip: false)
        buffered = nil
        pending = nil
        pendingMeta = nil
        textPolishActive = false
        textPolishPreview = ""
        liveTelemetryPatch = IMEStreamTelemetry()
        drawerOpen = false
        candidateExpanded = false
        closeCapture()
        phase = .idle
        needsVoiceArm = false
        liveText = ""
        host = nil
        routes = []
        choice = nil
        hosts = []
        lastProbedClipCount = nil
        autofillDismissedInDocument = false
        clearSyncedClipboardDisplay()
        clearClipboardDisplay()
        super.viewWillDisappear(animated)
    }

    private func loadCachedHeightPreset() -> KeyboardHeightPreset {
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let suite = UserDefaults(suiteName: group),
           let raw = suite.string(forKey: "keyboardHeight") {
            return KeyboardHeightPreset.parse(raw)
        }
        if let raw = UserDefaults.standard.string(forKey: cachedHeightPresetKey) {
            return KeyboardHeightPreset.parse(raw)
        }
        return .defaultPreset
    }

    private func loadCachedClipboardPreview() -> Bool {
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let suite = UserDefaults(suiteName: group),
           suite.object(forKey: "clipboardPreview") != nil {
            return suite.bool(forKey: "clipboardPreview")
        }
        return UserDefaults.standard.bool(forKey: cachedClipboardPreviewKey)
    }

    private func loadAsyncStoreState(appearGeneration: Int, fullAccess: Bool) {
        storeQueue.async { [weak self] in
            let prefs = IMEStore.load("prefs")
            var loadedHosts = [[String: Any]]()
            var loadedChoice: Int?
            var armed = false
            if fullAccess {
                armed = HostVoiceBridgeSpec.isArmed(
                    payload: IMEStore.load(HostVoiceBridgeSpec.armedAccount),
                    now: Date().timeIntervalSince1970
                )
            }
            if fullAccess, let config = IMEStore.load() {
                loadedHosts = (config["hosts"] as? [[String: Any]] ?? [config]).map {
                    var item = $0
                    item["deviceID"] = config["deviceID"]
                    return item
                }
                if let id = IMEStore.load("keyboardChoice")?["id"] as? String {
                    loadedChoice = loadedHosts.firstIndex {
                        guard let token = $0["computeToken"] as? String else { return false }
                        return Data(SHA256.hash(data: Data(token.utf8))).base64EncodedString() == id
                    }
                }
            }
            DispatchQueue.main.async { [weak self] in
                guard let self, self.visible, self.appearGeneration == appearGeneration else { return }

                self.hostVoiceArmed = armed
                self.topStrip.setVoiceArmed(armed)

                if let rawHeight = prefs?["keyboardHeight"] as? String {
                    let parsed = KeyboardHeightPreset.parse(rawHeight)
                    UserDefaults.standard.set(parsed.rawValue, forKey: self.cachedHeightPresetKey)
                    if parsed != self.heightPreset {
                        self.heightPreset = parsed
                        if !self.session.composing && self.queued.isEmpty {
                            self.updateHeights()
                        } else {
                            self.pendingHeightSync = true
                        }
                    }
                }

                if let previewVal = prefs?["clipboardPreview"] as? Bool {
                    UserDefaults.standard.set(previewVal, forKey: self.cachedClipboardPreviewKey)
                    let changed = previewVal != self.clipboardPreviewPref
                    self.clipboardPreviewPref = previewVal
                    if changed && self.initialClipboardProbeArmed &&
                        !self.session.composing && self.queued.isEmpty &&
                        !self.secure && self.hasFullAccess &&
                        self.phase == .idle && !self.showingVoice {
                        self.probeClipboard()
                    }
                }

                if fullAccess && self.hasFullAccess {
                    self.hosts = loadedHosts
                    self.choice = loadedChoice
                    self.refreshRoutes()
                    self.triggerDomainSync(hostConfig: self.host)
                    if self.phase == .idle && !self.showingVoice {
                        self.updateStatusDot()
                        self.updatePolish()
                        if self.drawerOpen {
                            self.refreshDrawerHosts()
                        }
                    } else {
                        self.render()
                    }
                }

                self.receive()
                if armed && !self.secure && self.hasFullAccess && !loadedHosts.isEmpty &&
                    self.phase == .idle && self.pending == nil && !self.session.composing {
                    if self.consumeFreshPendingAutoVoice() {
                        self.startVoice()
                    } else if self.consumeFreshPendingReopenVoiceDeck() {
                        self.openVoiceDeckStandby()
                    }
                }
            }
        }
    }

    private func consumeFreshPendingAutoVoice() -> Bool {
        let ts = sharedDefaults.double(forKey: pendingAutoVoiceKey)
        guard ts > 0 else { return false }
        sharedDefaults.removeObject(forKey: pendingAutoVoiceKey)
        let age = Date().timeIntervalSince1970 - ts
        return age >= 0 && age <= HostVoiceBridgeSpec.autoResumeWindowSeconds
    }

    private func consumeFreshPendingReopenVoiceDeck() -> Bool {
        let ts = sharedDefaults.double(forKey: pendingReopenVoiceDeckKey)
        guard ts > 0 else { return false }
        sharedDefaults.removeObject(forKey: pendingReopenVoiceDeckKey)
        let age = Date().timeIntervalSince1970 - ts
        return age >= 0 && age <= HostVoiceBridgeSpec.autoResumeWindowSeconds
    }

    private func openVoiceDeckStandby() {
        dismissRevertToRaw(syncStrip: false)
        guard prepareVoice() else { return }
        showingVoice = true
        feedbackMessage = nil
        needsVoiceArm = false
        fallback = false
        render()
    }

    private func scheduleDeferredClipboardProbe(appearGeneration: Int) {
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) { [weak self] in
            guard let self, self.visible, self.appearGeneration == appearGeneration else { return }
            self.initialClipboardProbeArmed = true
            guard !self.session.composing, self.queued.isEmpty,
                  !self.secure, self.hasFullAccess,
                  self.phase == .idle, !self.showingVoice else { return }
            self.probeClipboard()
        }
    }

    private func updateHeights() {
        let compact = traitCollection.verticalSizeClass == .compact
        let metrics = heightPreset.metrics(isCompactHeight: compact, isSecure: secure)
        let stripTopConst: CGFloat = secure ? metrics.topInset : 0
        let stripContentTopInset: CGFloat = secure ? 0 : metrics.topInset
        let fullStripHeight: CGFloat = secure ? 0 : (metrics.topInset + metrics.stripHeight)
        var changed = false
        if topStripTop.constant != stripTopConst {
            topStripTop.constant = stripTopConst
            changed = true
        }
        if topStrip.contentTopInset != stripContentTopInset {
            topStrip.contentTopInset = stripContentTopInset
            changed = true
        }
        if topStripHeight.constant != fullStripHeight {
            topStripHeight.constant = fullStripHeight
            changed = true
        }
        if keyboardHeight.constant != metrics.totalHeight {
            keyboardHeight.constant = metrics.totalHeight
            changed = true
        }
        if changed {
            layoutKeyboard()
        }
    }

    private func layoutKeyboard() {
        layoutOneHanded()
        topStrip.setNeedsLayout()
        grid.setNeedsLayout()
        drawerPanel.setNeedsLayout()
        candidateGrid.setNeedsLayout()
        voiceDeck.setNeedsLayout()
        view.setNeedsLayout()
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        updateHeights()
        layoutOneHanded()
        if visible { grid.syncGlobe() }
    }

    private func setupOneHandedRail() {
        oneHandedRail.isHidden = true
        oneHandedRail.backgroundColor = .clear

        let cfg = UIImage.SymbolConfiguration(pointSize: 16, weight: .semibold)
        oneHandedRestoreButton.setImage(UIImage(systemName: "arrow.left.and.right", withConfiguration: cfg), for: .normal)
        oneHandedRestoreButton.tintColor = Palette.primary
        oneHandedRestoreButton.backgroundColor = Palette.surface
        oneHandedRestoreButton.layer.cornerRadius = 18
        oneHandedRestoreButton.layer.cornerCurve = .continuous
        oneHandedRestoreButton.layer.borderWidth = 0.5
        oneHandedRestoreButton.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
        oneHandedRestoreButton.accessibilityLabel = "恢复全宽键盘"
        oneHandedRestoreButton.addAction(UIAction { [weak self] _ in
            self?.setOneHandedMode(.off)
        }, for: .touchUpInside)
        oneHandedRail.addSubview(oneHandedRestoreButton)

        oneHandedFlipButton.tintColor = Palette.secondary
        oneHandedFlipButton.backgroundColor = Palette.surface
        oneHandedFlipButton.layer.cornerRadius = 18
        oneHandedFlipButton.layer.cornerCurve = .continuous
        oneHandedFlipButton.layer.borderWidth = 0.5
        oneHandedFlipButton.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
        oneHandedFlipButton.accessibilityLabel = "切换单手方向"
        oneHandedFlipButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            self.setOneHandedMode(self.oneHandedMode.flipped)
        }, for: .touchUpInside)
        oneHandedRail.addSubview(oneHandedFlipButton)
    }

    private func layoutOneHanded() {
        let bw = body.bounds.width
        let bh = body.bounds.height
        guard bw > 0, bh > 0 else { return }

        let compact = traitCollection.verticalSizeClass == .compact
        let frames = KeyboardLayoutSpec.oneHandedFrames(
            containerWidth: bw,
            containerHeight: bh,
            mode: oneHandedMode,
            isCompactHeight: compact
        )
        grid.frame = frames.grid

        let showRail = !grid.isHidden && frames.rail != nil
        oneHandedRail.isHidden = !showRail
        guard let railFrame = frames.rail else { return }

        oneHandedRail.frame = railFrame
        let btnSize: CGFloat = min(38, max(32, railFrame.width - 14))
        let gap: CGFloat = 14
        let totalH = btnSize * 2 + gap
        let topY = (railFrame.height - totalH) / 2
        let x = (railFrame.width - btnSize) / 2

        oneHandedRestoreButton.frame = CGRect(x: x, y: topY, width: btnSize, height: btnSize)
        oneHandedRestoreButton.layer.cornerRadius = 11
        oneHandedRestoreButton.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor

        oneHandedFlipButton.frame = CGRect(x: x, y: topY + btnSize + gap, width: btnSize, height: btnSize)
        oneHandedFlipButton.layer.cornerRadius = 11
        oneHandedFlipButton.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
        let flipSymbol = oneHandedMode == .left ? "chevron.right" : "chevron.left"
        let cfg = UIImage.SymbolConfiguration(pointSize: 15, weight: .semibold)
        oneHandedFlipButton.setImage(UIImage(systemName: flipSymbol, withConfiguration: cfg), for: .normal)
    }

    private func setOneHandedMode(_ next: OneHandedMode) {
        guard oneHandedMode != next else { return }
        oneHandedMode = next
        sharedDefaults.set(next.rawValue, forKey: oneHandedDefaultsKey)
        UIImpactFeedbackGenerator(style: .light).impactOccurred(intensity: 0.5)
        refreshDrawerCardState()
        if !UIAccessibility.isReduceMotionEnabled {
            UIView.animate(withDuration: 0.18, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                self.layoutOneHanded()
                self.grid.layoutIfNeeded()
            }
        } else {
            layoutOneHanded()
        }
    }

    private func cycleOneHandedMode() {
        let next = oneHandedMode.next
        setOneHandedMode(next)
        setDrawerOpen(false)
    }

    override func textDidChange(_ textInput: UITextInput?) {
        super.textDidChange(textInput)
        refreshTyping(isSelectionOnly: false)
    }

    override func selectionDidChange(_ textInput: UITextInput?) {
        super.selectionDidChange(textInput)
        refreshTyping(isSelectionOnly: true)
    }

    // MARK: - Lightweight Editor Tracking (zero per-keystroke SHA-256)

    private var secure: Bool { textDocumentProxy.isSecureTextEntry == true }

    private func rememberDocument() {
        hadAccess = hasFullAccess
        document = textDocumentProxy.documentIdentifier
    }

    private var sameDocument: Bool {
        document == textDocumentProxy.documentIdentifier &&
            session.secure == secure &&
            hadAccess == hasFullAccess
    }

    // SHA-256 fingerprint is ONLY computed for voice dictation, AI polish, and bridged results.
    private var fingerprint: String? {
        let proxy = textDocumentProxy
        let before = proxy.documentContextBeforeInput, after = proxy.documentContextAfterInput
        guard before != nil || after != nil || proxy.selectedText?.isEmpty == false,
              let data = try? JSONEncoder().encode([proxy.documentIdentifier.uuidString, before, after, proxy.selectedText]) else { return nil }
        return Data(SHA256.hash(data: data)).base64EncodedString()
    }

    // Always-present document + cursor fingerprint for voice inline tracking (works in empty fields too).
    private func voiceFingerprint(beforeOverride: String?? = nil) -> String {
        let proxy = textDocumentProxy
        let before = (beforeOverride ?? proxy.documentContextBeforeInput) ?? ""
        let after = proxy.documentContextAfterInput ?? ""
        let selected = proxy.selectedText ?? ""
        let data = (try? JSONEncoder().encode([proxy.documentIdentifier.uuidString, before, after, selected])) ?? Data()
        return Data(SHA256.hash(data: data)).base64EncodedString()
    }

    private func matchesVoiceOrigin() -> Bool {
        guard let origin else { return false }
        if voiceFingerprint() == origin || fingerprint == origin { return true }
        guard inlineTracker.markedActive else { return false }
        let proxy = textDocumentProxy
        guard let before = proxy.documentContextBeforeInput else { return false }
        for candidate in [inlineTracker.lastMarkedText, inlineTracker.previousMarkedText] where !candidate.isEmpty {
            guard before.hasSuffix(candidate) else { continue }
            let stripped = String(before.dropLast(candidate.count))
            if voiceFingerprint(beforeOverride: .some(stripped)) == origin { return true }
            if stripped.isEmpty, voiceFingerprint(beforeOverride: .some(nil)) == origin { return true }
        }
        return false
    }

    private func cancelDecodeWatchdog() {
        decodeWatchdog?.cancel()
        decodeWatchdog = nil
    }

    private func armDecodeWatchdogIfNeeded() {
        guard decoding != nil, !queued.isEmpty, decodeWatchdog == nil else { return }
        let expectedDecodeID = activeDecodeID
        let item = DispatchWorkItem { [weak self] in
            guard let self else { return }
            self.decodeWatchdog = nil
            guard self.visible, self.activeDecodeID == expectedDecodeID,
                  self.decoding != nil, !self.queued.isEmpty else { return }
            // Safety valve: never allow queued keystrokes to stall indefinitely if worker is delayed.
            self.decoding?.cancel()
            self.decoding = nil
            let pendingEvents = self.queued
            self.queued = []
            for event in pendingEvents { self.handle(event) }
        }
        decodeWatchdog = item
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.35, execute: item)
    }

    private func cancelTyping() {
        decoding?.cancel(); decoding = nil
        cancelDecodeWatchdog()
        expansionTask?.cancel(); expansionTask = nil
        queued.removeAll()
        edit += 1
        expandedFetched = false
    }

    private func resetMarkedTextTracking() {
        markedTextActive = false
        lastMarkedText = ""
    }

    private func syncMarkedText() {
        if session.composing && !secure && !showingVoice && session.enabled {
            let preedit = session.preedit
            guard !preedit.isEmpty else {
                clearMarkedText(commit: false)
                return
            }
            if !markedTextActive || lastMarkedText != preedit {
                selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
                let cursor = (preedit as NSString).length
                textDocumentProxy.setMarkedText(preedit, selectedRange: NSRange(location: cursor, length: 0))
                markedTextActive = true
                lastMarkedText = preedit
            }
        } else if markedTextActive {
            clearMarkedText(commit: false)
        }
    }

    private func clearMarkedText(commit: Bool) {
        guard markedTextActive else {
            lastMarkedText = ""
            return
        }
        let text = lastMarkedText
        markedTextActive = false
        lastMarkedText = ""
        guard sameDocument else { return }
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
        textDocumentProxy.setMarkedText("", selectedRange: NSRange(location: 0, length: 0))
        textDocumentProxy.unmarkText()
        if commit && !text.isEmpty {
            textDocumentProxy.insertText(text)
        }
    }

    private func applyFieldProfile(forceReset: Bool) {
        let next = InputFieldProfile(proxy: textDocumentProxy)
        let profileChanged = next != fieldProfile
        let autofillChanged = next.autofill != fieldProfile.autofill
        fieldProfile = next

        if forceReset || autofillChanged {
            autofillDismissedInDocument = false
        }

        session.setFieldForcesEnglish(next.forcesEnglish, resetManualOverride: forceReset || profileChanged)
        grid.allowsEnglishAutoText = next.allowsEnglishAutoText
        topStrip.setAutofill(next.autofill)

        if forceReset || profileChanged {
            grid.applyPreferredLayout(next.preferredLayout)
        }
        grid.syncAutoCapitalization()

        if let patterns = clipDetectedPatterns, cachedClipPreviewText == nil, clipState != .none {
            let updated = clipboardHintDisplay(for: patterns)
            if clipState != updated {
                clipState = updated
                syncClipboardTopStripDisplay()
            }
        }
    }

    private func resetTyping(newField: Bool = false, clearProxyMarkedText: Bool = true) {
        cancelTyping()
        if clearProxyMarkedText && !newField {
            clearMarkedText(commit: false)
        } else {
            resetMarkedTextTracking()
        }
        if candidateExpanded { setCandidateExpanded(false, animated: false) }
        _ = session.send(.reset)
        dismissedAssocTail = nil
        session.setSecure(secure)
        applyFieldProfile(forceReset: newField)
        rememberDocument()
        lastLimitHit = false
        grid.show(session)
        topStrip.candidateBar.show(session, limit: false, expanded: false)
        topStrip.englishSuggestions.cancel()
        topStrip.setVoiceEnabled(!secure)
        if secure {
            clearSyncedClipboardDisplay()
            clearClipboardDisplay()
        }
        pendingHeightSync = false
        updateHeights()
        syncTopStripMode()
        if isViewLoaded && showingVoice { render() }
    }

    // MARK: - Local Self-Learning User Lexicon Wiring

    private func wireUserLexiconHooks() {
        if onCandidateBoost == nil {
            onCandidateBoost = { [weak self, userLexicon] raw, candidates, _ in
                guard let self else { return candidates }
                let isSecure = self.secure || self.session.secure
                guard !isSecure, let store = userLexicon.current() else {
                    return candidates
                }
                let generation = candidates.first?.generation ?? self.session.generation
                return UserLexiconBridge.apply(
                    store: store,
                    raw: raw,
                    candidates: candidates,
                    generation: generation,
                    secure: isSecure
                )
            }
        }
        if onExtraAssociations == nil {
            onExtraAssociations = { [weak self, userLexicon] contextTail, limit in
                guard let self, !self.secure, !self.session.secure, !contextTail.isEmpty,
                      let store = userLexicon.current() else {
                    return []
                }
                return store.associations(after: contextTail, limit: limit)
            }
        }
        if onWordCommitted == nil {
            onWordCommitted = { [weak self, userLexicon, lexiconQueue] text, keys, previous in
                guard let self else { return }
                let isSecure = self.secure || self.session.secure
                guard !isSecure else { return }
                let pinyin: String? = keys.isEmpty ? nil : keys
                let prevContext: String? = previous.isEmpty ? nil : previous
                lexiconQueue.async {
                    userLexicon.getOrCreate().recordCommit(
                        text: text,
                        pinyin: pinyin,
                        prevContext: prevContext,
                        secure: isSecure
                    )
                }
            }
        }
    }

    // MARK: - Two-Stage Decode (limit: 64 normal, limit: 100 on expand)

    private func decode(limit: Int = 64, isExpansion: Bool = false) {
        if isExpansion {
            expansionTask?.cancel()
        } else {
            decoding?.cancel()
            cancelDecodeWatchdog()
            expansionTask?.cancel()
            expansionTask = nil
            expandedFetched = false
            activeDecodeID += 1
        }
        let current = session, revision = edit, shared = hasFullAccess, decodeID = activeDecodeID
        let extraAssoc = current.raw.isEmpty ? (onExtraAssociations?(current.previous, 16) ?? []) : []
        let priority: TaskPriority = isExpansion ? .utility : .userInitiated
        let task = Task(priority: priority) { [weak self, worker] in
            var values = (try? await worker.query(current, limit: limit, extraAssociations: extraAssoc)) ?? []
            guard let self else { return }
            if !isExpansion && self.activeDecodeID == decodeID {
                self.decoding = nil
                self.cancelDecodeWatchdog()
            }
            guard !Task.isCancelled, self.visible, self.edit == revision,
                  self.session.generation == current.generation else { return }
            if isExpansion {
                self.expansionTask = nil
                self.expandedFetched = true
            }
            guard self.sameDocument, self.hasFullAccess == shared else { self.resetTyping(); return }
            if !current.raw.isEmpty, let boost = self.onCandidateBoost {
                values = boost(current.raw, values, current.previous)
            }
            self.session.receive(values, generation: current.generation)
            self.topStrip.candidateBar.show(self.session, limit: self.lastLimitHit, expanded: self.candidateExpanded)
            if self.candidateExpanded {
                self.candidateGrid.update(candidates: self.session.displayCandidates,
                                          composing: self.session.composing,
                                          preserveOffset: isExpansion)
            }
            self.syncTopStripMode()
            if !isExpansion {
                let pendingEvents = self.queued
                self.queued = []
                for event in pendingEvents { self.handle(event) }
            }
        }
        if isExpansion {
            expansionTask = task
        } else {
            decoding = task
            if !queued.isEmpty {
                armDecodeWatchdogIfNeeded()
            }
        }
    }

    private func handle(_ event: PinyinSession.Event) {
        guard visible, !showingVoice else { return }
        dismissRevertToRaw(syncStrip: false)
        if event == .reset { resetTyping(); return }
        if !sameDocument {
            resetTyping(newField: true)
            switch event {
            case .pick, .pickCandidate: return
            default: break
            }
        }
        if drawerOpen {
            setDrawerOpen(false)
        }
        // A fast space or punctuation must use the current query, never stale candidates.
        if decoding != nil && session.composing {
            var wait = !queued.isEmpty
            switch event {
            case .space, .toggle, .numbers: wait = true
            case .type(let s): wait = wait || (s != "'" && s.first?.isLetter != true)
            default: break
            }
            if wait {
                queued.append(event)
                armDecodeWatchdogIfNeeded()
                return
            }
        }
        let token = session.generation
        let wasComposing = session.composing
        let actions = session.send(event)
        if let committed = session.lastCommit {
            dismissedAssocTail = nil
            var prevContext = committed.previous
            if prevContext.isEmpty && !secure && !session.secure {
                var before = textDocumentProxy.documentContextBeforeInput ?? ""
                if markedTextActive && !lastMarkedText.isEmpty && before.hasSuffix(lastMarkedText) {
                    before.removeLast(lastMarkedText.count)
                }
                prevContext = ContextAssociationSpec.extractHanTail(from: before, maxChars: 4)
            }
            onWordCommitted?(committed.text, committed.keys, prevContext)
        }
        var mutatedProxy = false
        for action in actions {
            switch action {
            case .insert(let text):
                if markedTextActive {
                    clearMarkedText(commit: false)
                }
                selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
                textDocumentProxy.insertText(text)
                mutatedProxy = true
            case .delete:
                if markedTextActive {
                    clearMarkedText(commit: false)
                }
                selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
                textDocumentProxy.deleteBackward()
                mutatedProxy = true
            case .limit: break
            }
        }
        syncMarkedText()
        if mutatedProxy {
            selfEditUntil = max(selfEditUntil, ProcessInfo.processInfo.systemUptime + 0.35)
        }
        rememberDocument()
        lastLimitHit = actions.contains(.limit)

        // Auto-collapse expanded candidate panel when a candidate is picked or pinyin becomes empty
        let picked: Bool
        switch event {
        case .pick, .pickCandidate, .toggle, .numbers, .space, .enter: picked = true
        default: picked = false
        }
        if candidateExpanded && (picked || (!session.composing && session.candidates.isEmpty)) {
            setCandidateExpanded(false)
        }

        if token != session.generation {
            decoding?.cancel(); decoding = nil
            cancelDecodeWatchdog()
            expansionTask?.cancel(); expansionTask = nil
            expandedFetched = false
            if !wasComposing && session.composing {
                dismissedAssocTail = nil
                edit += 1
            }
            if session.enabled && (session.composing || !session.previous.isEmpty) {
                decode(limit: candidateExpanded ? 100 : 64, isExpansion: false)
            } else if session.enabled && !session.composing && event == .delete {
                // After backspacing idle text, re-evaluate cursor context associations.
                syncContextAssociation(allowDuringSelfEdit: true)
            }
        }
        grid.show(session)
        topStrip.candidateBar.show(session, limit: lastLimitHit, expanded: candidateExpanded)
        if candidateExpanded {
            candidateGrid.update(candidates: session.displayCandidates,
                                 composing: session.composing,
                                 preserveOffset: false)
        }
        updateEnglishSuggestions()
        updatePolish()
        if pendingHeightSync && !session.composing && queued.isEmpty {
            pendingHeightSync = false
            updateHeights()
        }
        syncTopStripMode()
    }

    // Reads trailing Han context before cursor (up to 4 chars) to surface contextual associations
    // when the user repositions the cursor behind an existing Chinese word or finishes editing.
    private func syncContextAssociation(allowDuringSelfEdit: Bool = false) {
        guard visible, session.enabled, !session.composing, !secure, !showingVoice, !drawerOpen, !grid.isTrackpadActive else {
            return
        }
        if textDocumentProxy.selectedText?.isEmpty == false {
            dismissedAssocTail = nil
            if !session.previous.isEmpty || !session.candidates.isEmpty {
                if session.setContextPrevious("") {
                    decoding?.cancel(); decoding = nil
                    topStrip.candidateBar.show(session, limit: false, expanded: false)
                }
            }
            return
        }
        let now = ProcessInfo.processInfo.systemUptime
        if !allowDuringSelfEdit && now <= selfEditUntil && !session.previous.isEmpty {
            // Host documentContextBeforeInput can lag briefly behind our own insertText; keep fresh post-commit seed.
            return
        }
        let tail = ContextAssociationSpec.extractHanTail(from: textDocumentProxy.documentContextBeforeInput, maxChars: 4)
        if tail.isEmpty {
            dismissedAssocTail = nil
            if !session.previous.isEmpty || !session.candidates.isEmpty {
                if session.setContextPrevious("") {
                    decoding?.cancel(); decoding = nil
                    topStrip.candidateBar.show(session, limit: false, expanded: false)
                    syncTopStripMode()
                }
            }
            return
        }
        if tail == dismissedAssocTail {
            return
        }
        dismissedAssocTail = nil
        if session.previous == tail && (!session.candidates.isEmpty || decoding != nil) {
            return
        }
        if session.setContextPrevious(tail) {
            decode(limit: 16, isExpansion: false)
            syncTopStripMode()
        }
    }

    private func refreshTyping(isSelectionOnly: Bool) {
        guard visible else { return }
        // Ignore selectionDidChange while spacebar trackpad is moving cursor!
        if grid.isTrackpadActive { return }

        let now = ProcessInfo.processInfo.systemUptime
        let latestProfile = InputFieldProfile(proxy: textDocumentProxy)

        // Protect active inline voice dictation/polishing from host async selectionDidChange
        // callbacks triggered by setMarkedText, and never wipe a new field on document switch.
        if phase != .idle || voiceMarkedActive {
            if !sameDocument {
                dismissRevertToRaw(syncStrip: false)
                voiceInlineTailTimer?.invalidate(); voiceInlineTailTimer = nil
                inlineTracker.handleExternalChange(
                    sameDocument: false,
                    matchesOrigin: false,
                    hasSelection: false,
                    withinSelfEditWindow: false
                )
                rememberDocument()
                applyFieldProfile(forceReset: true)
                render()
                return
            }
            if now <= selfEditUntil {
                return
            }
            let wasEligible = inlineTracker.inlineEligible
            inlineTracker.handleExternalChange(
                sameDocument: true,
                matchesOrigin: matchesVoiceOrigin(),
                hasSelection: textDocumentProxy.selectedText?.isEmpty == false,
                withinSelfEditWindow: false
            )
            if wasEligible && !inlineTracker.inlineEligible {
                voiceInlineTailTimer?.invalidate(); voiceInlineTailTimer = nil
                render()
            }
            return
        }

        if pending != nil {
            if !sameDocument {
                dismissRevertToRaw(syncStrip: false)
                rememberDocument()
                applyFieldProfile(forceReset: true)
            }
            render()
            return
        }

        if !sameDocument {
            dismissRevertToRaw(syncStrip: false)
            if showingVoice { reject() }
            resetTyping(newField: true, clearProxyMarkedText: false)
            syncContextAssociation(allowDuringSelfEdit: true)
            refreshSyncedClipboardOffer(appearGeneration: appearGeneration)
            scheduleDeferredClipboardProbe(appearGeneration: appearGeneration)
        } else if latestProfile != fieldProfile && !session.composing && queued.isEmpty {
            dismissRevertToRaw(syncStrip: false)
            if showingVoice { reject() }
            resetTyping(newField: true, clearProxyMarkedText: false)
            syncContextAssociation(allowDuringSelfEdit: true)
            refreshSyncedClipboardOffer(appearGeneration: appearGeneration)
            scheduleDeferredClipboardProbe(appearGeneration: appearGeneration)
        } else if now > selfEditUntil && (session.composing || candidateExpanded || markedTextActive) {
            // Distinguish genuine external tap/cursor move from delayed host selectionDidChange
            // callbacks: if the text before cursor still ends with our active marked text and
            // nothing is selected, preserve composing & partial-pick state!
            let hasSelection = textDocumentProxy.selectedText?.isEmpty == false
            let before = textDocumentProxy.documentContextBeforeInput ?? ""
            let stillOnMarkedText = session.composing && markedTextActive && !lastMarkedText.isEmpty &&
                !hasSelection && before.hasSuffix(lastMarkedText)
            if !stillOnMarkedText {
                resetTyping(newField: false, clearProxyMarkedText: false)
            }
        }
        if let revert = revertToRawState, now > selfEditUntil {
            let stillValid = revert.resolveRevert(
                currentDocumentID: textDocumentProxy.documentIdentifier,
                beforeInput: textDocumentProxy.documentContextBeforeInput,
                hasSelection: textDocumentProxy.selectedText?.isEmpty == false,
                now: now
            ) != nil
            if !stillValid {
                dismissRevertToRaw(syncStrip: false)
            }
        }
        guard phase == .idle, !showingVoice else { return }
        if !session.composing && queued.isEmpty {
            syncContextAssociation(allowDuringSelfEdit: false)
        }
        if initialClipboardProbeArmed && now > selfEditUntil && !session.composing && queued.isEmpty && !secure && hasFullAccess {
            let count = UIPasteboard.general.changeCount
            if count != lastProbedClipCount && count != lastDismissedClipCount {
                probeClipboard()
            }
        }
        grid.refresh()
        if !isSelectionOnly || now > selfEditUntil {
            updateEnglishSuggestions()
            updatePolish()
            syncTopStripMode()
        }
        if pending != nil { render() }
    }

    private func loadSupplementaryLexicon() {
        let worker = self.worker
        requestSupplementaryLexicon { [weak self] lexicon in
            let items = SupplementaryLexicon.extractItems(from: lexicon)
            Task.detached(priority: .utility) { [weak self] in
                let built = SupplementaryLexicon(items: items)
                await worker.setLexicon(built)
                await MainActor.run { [weak self] in
                    guard let self else { return }
                    self.lexiconStore = built
                    if self.drawerOpen {
                        self.drawerPanel.updatePhrases(built.commonPhrases(secure: self.secure))
                        self.refreshDrawerCardState()
                    }
                    guard self.visible, !self.secure, !self.showingVoice else { return }
                    if self.session.enabled && self.session.composing && self.queued.isEmpty {
                        self.decode(limit: self.candidateExpanded ? 100 : 64, isExpansion: false)
                    } else if !self.session.enabled && !self.drawerOpen && self.grid.isLettersPage {
                        self.updateEnglishSuggestions(force: true)
                    }
                }
            }
        }
    }

    private func updateEnglishSuggestions(force: Bool = false) {
        if !session.enabled && !secure && !showingVoice && !drawerOpen && grid.isLettersPage {
            topStrip.englishSuggestions.update(textDocumentProxy, enabled: true, force: force)
        } else {
            topStrip.englishSuggestions.cancel()
        }
    }

    private func applyEnglishSuggestion(word: String, prefix: String?) {
        guard !session.enabled, !secure else { return }
        dismissRevertToRaw(syncStrip: false)
        let proxy = textDocumentProxy
        if let prefix {
            guard EnglishSuggestions.wordPrefix(proxy) == prefix else {
                updateEnglishSuggestions()
                return
            }
            for _ in prefix { proxy.deleteBackward() }
        }
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.14
        let appendSpace = word.allSatisfy(\.isASCII) && !word.contains("@") && !word.contains("://")
        proxy.insertText(appendSpace ? (word + " ") : word)
        topStrip.englishSuggestions.cancel()
        grid.syncAutoCapitalization()
        updatePolish()
        syncTopStripMode()
    }

    private func insertDoubleSpacePeriod() {
        guard visible, !secure, !session.enabled, !session.composing else { return }
        dismissRevertToRaw(syncStrip: false)
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.14
        textDocumentProxy.deleteBackward()
        textDocumentProxy.insertText(". ")
        rememberDocument()
        updateEnglishSuggestions()
        updatePolish()
        syncTopStripMode()
    }

    // MARK: - Candidate Expanded Grid Panel

    private func toggleCandidateExpanded() {
        setCandidateExpanded(!candidateExpanded)
    }

    private func setCandidateExpanded(_ expanded: Bool, animated: Bool = true) {
        guard candidateExpanded != expanded else { return }
        if expanded && (secure || showingVoice || session.displayCandidates.isEmpty) { return }
        candidateExpanded = expanded
        if expanded {
            setDrawerOpen(false)
            grid.suspend()
            candidateGrid.update(candidates: session.displayCandidates,
                                 composing: session.composing,
                                 preserveOffset: false)
            candidateGrid.isHidden = false
            grid.isHidden = true
            oneHandedRail.isHidden = true
            if animated && !UIAccessibility.isReduceMotionEnabled {
                candidateGrid.alpha = 0
                candidateGrid.transform = CGAffineTransform(translationX: 0, y: 6)
                UIView.animate(withDuration: 0.15, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                    self.candidateGrid.alpha = 1
                    self.candidateGrid.transform = .identity
                }
            } else {
                candidateGrid.alpha = 1
                candidateGrid.transform = .identity
            }
            // Two-stage background expansion: 64 -> 100 candidates without blocking open
            if session.composing && session.candidates.count >= 48 && !expandedFetched {
                decode(limit: 100, isExpansion: true)
            }
        } else {
            candidateGrid.stopDeleting()
            candidateGrid.isHidden = true
            candidateGrid.transform = .identity
            grid.isHidden = showingVoice || drawerOpen
            layoutOneHanded()
        }
        topStrip.candidateBar.setExpanded(expanded, animated: animated)
        syncTopStripMode()
    }

    // MARK: - Spacebar Trackpad

    private func handleTrackpadChanged(_ active: Bool) {
        if active {
            if candidateExpanded { setCandidateExpanded(false, animated: false) }
            if drawerOpen { setDrawerOpen(false) }
        } else {
            rememberDocument()
            syncContextAssociation(allowDuringSelfEdit: true)
            updateEnglishSuggestions()
            updatePolish()
        }
        syncTopStripMode()
    }

    private func moveCursor(by dir: Int) -> Bool {
        let proxy = textDocumentProxy
        let beforePrev = proxy.documentContextBeforeInput?.suffix(4)
        let afterPrev = proxy.documentContextAfterInput?.prefix(4)
        proxy.adjustTextPosition(byCharacterOffset: dir)
        let beforeNow = proxy.documentContextBeforeInput?.suffix(4)
        let afterNow = proxy.documentContextAfterInput?.prefix(4)
        return beforePrev != beforeNow || afterPrev != afterNow
    }

    // MARK: - Top Strip Priority State Machine

    private func syncTopStripMode() {
        if secure {
            topStrip.setMode(.hidden, animated: false)
            return
        }
        if grid.isTrackpadActive {
            topStrip.setMode(.trackpad)
            return
        }
        if drawerOpen {
            refreshDrawerTopStrip()
            topStrip.setMode(.drawer)
            return
        }
        if showingVoice {
            topStrip.setMode(.voice)
            return
        }
        if candidateExpanded {
            topStrip.setMode(.candidateExpanded)
            return
        }
        if session.enabled && session.composing {
            topStrip.setMode(.composing)
            return
        }
        if session.enabled && (!session.displayCandidates.isEmpty || (decoding != nil && !session.previous.isEmpty)) && !drawerOpen {
            topStrip.setMode(.association)
            return
        }
        if !session.enabled && topStrip.englishSuggestions.hasSuggestions && !drawerOpen {
            topStrip.setMode(.englishSuggestions)
            return
        }
        if revertToRawState != nil && !drawerOpen {
            topStrip.setRevertToRawVisible(true)
            topStrip.setMode(.idle)
            return
        }
        if let offer = activeSyncedClipOffer(), !drawerOpen {
            topStrip.setClipboard(.synced(originName: offer.originName, preview: offer.preview))
            topStrip.setMode(.clipboard)
            return
        }
        if clipState != .none && !drawerOpen {
            topStrip.setClipboard(clipState)
            topStrip.setMode(.clipboard)
            return
        }
        if let prompt = fieldProfile.autofill, !autofillDismissedInDocument && !drawerOpen {
            topStrip.setAutofill(prompt)
            topStrip.setMode(.autofill)
            return
        }
        topStrip.setMode(.idle)
    }

    override func advanceToNextInputMode() {
        if markedTextActive {
            clearMarkedText(commit: false)
        }
        super.advanceToNextInputMode()
    }

    private func switchToSystemKeyboardForAutofill() {
        guard visible, !secure else { return }
        UIDevice.current.playInputClick()
        UIImpactFeedbackGenerator(style: .light).impactOccurred(intensity: 0.55)
        grid.suspend()
        resetTyping()
        advanceToNextInputMode()
    }

    private func dismissAutofillPrompt() {
        autofillDismissedInDocument = true
        syncTopStripMode()
    }

    private func returnToIdleToolbar() {
        if session.composing { return }
        let currentTail = ContextAssociationSpec.extractHanTail(from: textDocumentProxy.documentContextBeforeInput, maxChars: 4)
        dismissedAssocTail = currentTail.isEmpty ? nil : currentTail
        decoding?.cancel(); decoding = nil
        _ = session.send(.reset)
        topStrip.candidateBar.show(session, limit: false, expanded: false)
        topStrip.englishSuggestions.cancel()
        syncTopStripMode()
    }

    // MARK: - Clipboard Quick-Paste (Native Capsule, Zero-Popup Default + Opt-In Preview)

    private var lastDismissedClipCount: Int {
        get { sharedDefaults.integer(forKey: dismissedClipDefaultsKey) }
        set { sharedDefaults.set(newValue, forKey: dismissedClipDefaultsKey) }
    }

    private var sharedDefaults: UserDefaults {
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let suite = UserDefaults(suiteName: group) {
            return suite
        }
        return .standard
    }

    private var clipboardPreviewEnabled: Bool {
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let suite = UserDefaults(suiteName: group),
           suite.object(forKey: "clipboardPreview") != nil {
            return suite.bool(forKey: "clipboardPreview")
        }
        return clipboardPreviewPref
    }

    private func clearClipboardDisplay() {
        clipState = .none
        clipChangeCount = nil
        cachedClipPreviewText = nil
        cachedExtractedLink = nil
        clipDetectedPatterns = nil
        syncClipboardTopStripDisplay()
    }

    // MARK: - Cross-Device Synced Clipboard Top-Strip Capsule (Shared AppGroup Store, Zero UIPasteboard Read)

    private func activeSyncedClipOffer(nowMs: Int64 = SyncedClipboardStore.currentTimeMs()) -> SyncedClipboardStore.Item? {
        guard !secure, let offer = syncedClipOffer else { return nil }
        if offer.isExpired(nowMs: nowMs) {
            clearSyncedClipboardDisplay()
            return nil
        }
        return offer
    }

    private func syncClipboardTopStripDisplay() {
        if let offer = activeSyncedClipOffer() {
            topStrip.setClipboard(.synced(originName: offer.originName, preview: offer.preview))
        } else {
            topStrip.setClipboard(clipState)
        }
    }

    private func clearSyncedClipboardDisplay() {
        syncedClipExpiryTimer?.invalidate()
        syncedClipExpiryTimer = nil
        syncedClipOffer = nil
        topStrip.setClipboard(clipState)
    }

    @objc private func handleSyncedClipboardUpdated() {
        guard visible, !secure else { return }
        refreshSyncedClipboardOffer(appearGeneration: appearGeneration)
    }

    private func refreshSyncedClipboardOffer(appearGeneration expectedGen: Int) {
        guard !secure, hasFullAccess else {
            clearSyncedClipboardDisplay()
            syncTopStripMode()
            return
        }
        let box = syncedClipboard
        storeQueue.async { [weak self] in
            let nowMs = SyncedClipboardStore.currentTimeMs()
            let offer = box.getOrCreate().activeOffer(nowMs: nowMs)
            DispatchQueue.main.async { [weak self] in
                guard let self, self.visible, self.appearGeneration == expectedGen else { return }
                guard !self.secure, self.hasFullAccess else {
                    self.clearSyncedClipboardDisplay()
                    self.syncTopStripMode()
                    return
                }
                self.syncedClipExpiryTimer?.invalidate()
                self.syncedClipExpiryTimer = nil
                self.syncedClipOffer = offer
                if let offer {
                    let delaySec = max(0.05, Double(offer.remainingMs(nowMs: nowMs)) / 1000.0)
                    let targetSha = offer.sha256
                    self.syncedClipExpiryTimer = Timer.scheduledTimer(withTimeInterval: delaySec, repeats: false) { [weak self] _ in
                        guard let self, self.syncedClipOffer?.sha256 == targetSha else { return }
                        self.clearSyncedClipboardDisplay()
                        self.syncTopStripMode()
                    }
                }
                self.syncClipboardTopStripDisplay()
                self.syncTopStripMode()
            }
        }
    }

    private func pasteSyncedClipboardFromTopStrip() {
        guard visible, !secure, let offer = activeSyncedClipOffer() else {
            clearSyncedClipboardDisplay()
            syncTopStripMode()
            return
        }
        clearSyncedClipboardDisplay()
        let box = syncedClipboard
        let sha = offer.sha256
        storeQueue.async {
            box.getOrCreate().markConsumed(sha)
        }
        dismissRevertToRaw(syncStrip: false)
        if drawerOpen { setDrawerOpen(false) }
        if candidateExpanded { setCandidateExpanded(false) }
        if markedTextActive { clearMarkedText(commit: false) }
        if session.composing { _ = session.send(.reset) }
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.22
        textDocumentProxy.insertText(offer.text)
        UIImpactFeedbackGenerator(style: .light).impactOccurred(intensity: 0.35)
        rememberDocument()
        grid.syncAutoCapitalization()
        updateEnglishSuggestions()
        updatePolish()
        syncTopStripMode()
    }

    private func dismissSyncedClipboard() {
        let sha = syncedClipOffer?.sha256
        clearSyncedClipboardDisplay()
        if let sha, !sha.isEmpty {
            let box = syncedClipboard
            storeQueue.async {
                box.getOrCreate().markConsumed(sha)
            }
        }
        syncTopStripMode()
    }

    private func clipboardHintDisplay(for patterns: InputFieldProfile.ClipboardPatterns) -> TopStripView.ClipboardDisplay {
        if patterns.contains(.webURL) {
            return .linkExtract(
                preferredTitles: ["仅粘链接"],
                compactTitles: ["粘链接"],
                secondaryTitle: "原文",
                accessibilityLabel: "仅粘贴剪贴板中的链接"
            )
        }
        return .hint(label: fieldProfile.clipboardHintLabel(for: patterns))
    }

    private func probeClipboard() {
        guard !secure, hasFullAccess else {
            clearClipboardDisplay()
            syncTopStripMode()
            return
        }
        guard !session.composing, queued.isEmpty else { return }
        let pb = UIPasteboard.general
        let count = pb.changeCount
        lastProbedClipCount = count
        guard count != 0, count != lastDismissedClipCount, pb.hasStrings else {
            clearClipboardDisplay()
            syncTopStripMode()
            return
        }
        clipChangeCount = count
        if clipboardPreviewEnabled {
            // Opt-in preview mode: read snippet once; if denied/empty, mark dismissed so we never spam prompts.
            guard let raw = pb.string else {
                lastDismissedClipCount = count
                clearClipboardDisplay()
                syncTopStripMode()
                return
            }
            let capped = Self.capUTF8(raw, maxBytes: 64 * 1024)
            if let extracted = ClipboardLinkExtractor.extract(capped) {
                cachedClipPreviewText = capped
                cachedExtractedLink = extracted
                clipDetectedPatterns = nil
                if extracted.isPureURL {
                    clipState = .pureLink(summary: extracted.shortSummary(maxChars: 22))
                } else {
                    let host = extracted.displayHost
                    let preferred = host.isEmpty ? ["仅粘链接"] : ["仅粘链接 · \(host)", "仅粘链接"]
                    let compact = host.isEmpty ? ["粘链接"] : ["粘链接 · \(host)", "粘链接"]
                    clipState = .linkExtract(
                        preferredTitles: preferred,
                        compactTitles: compact,
                        secondaryTitle: "原文",
                        accessibilityLabel: host.isEmpty ? "仅粘贴链接" : "仅粘贴链接：\(host)"
                    )
                }
                syncClipboardTopStripDisplay()
                syncTopStripMode()
                return
            }
            guard let snippet = Self.makeClipboardSnippet(capped, maxChars: 14) else {
                lastDismissedClipCount = count
                clearClipboardDisplay()
                syncTopStripMode()
                return
            }
            cachedClipPreviewText = capped
            cachedExtractedLink = nil
            clipDetectedPatterns = nil
            clipState = .preview(snippet: snippet)
            syncClipboardTopStripDisplay()
            syncTopStripMode()
            return
        }

        // Default mode (zero system paste alert on appear): native capsule + silent detectPatterns tag.
        cachedClipPreviewText = nil
        cachedExtractedLink = nil
        clipDetectedPatterns = nil
        clipState = .hint(label: "粘贴剪贴板")
        syncClipboardTopStripDisplay()
        syncTopStripMode()

        let expectedCount = count
        let keyPaths: Set<PartialKeyPath<UIPasteboard.DetectedValues>> = [
            \.probableWebURL, \.emailAddresses, \.phoneNumbers, \.number
        ]
        pb.detectPatterns(for: keyPaths) { [weak self] result in
            DispatchQueue.main.async {
                guard let self, self.visible, !self.secure,
                      self.clipChangeCount == expectedCount,
                      self.cachedClipPreviewText == nil,
                      self.clipState != .none else { return }
                if case .success(let detected) = result {
                    let patterns = InputFieldProfile.clipboardPatterns(from: detected)
                    self.clipDetectedPatterns = patterns
                    let next = self.clipboardHintDisplay(for: patterns)
                    if self.clipState != next {
                        self.clipState = next
                        self.syncClipboardTopStripDisplay()
                    }
                    if self.drawerOpen {
                        self.refreshDrawerCardState()
                    }
                }
            }
        }
    }

    private func pasteLinkFromTopStrip() {
        guard visible, !secure, hasFullAccess else {
            dismissClipboard()
            return
        }
        if let cached = cachedExtractedLink, !cached.url.isEmpty {
            insertPastedText(cached.url)
            return
        }
        guard let raw = UIPasteboard.general.string else {
            dismissClipboard()
            return
        }
        let safeText = Self.capUTF8(raw, maxBytes: 64 * 1024)
        guard !safeText.isEmpty else {
            dismissClipboard()
            return
        }
        if let extracted = ClipboardLinkExtractor.extract(safeText) {
            insertPastedText(extracted.url)
        } else {
            insertPastedText(safeText)
        }
    }

    private func pasteFromTopStrip() {
        guard visible, !secure, hasFullAccess else {
            dismissClipboard()
            return
        }
        if let text = cachedClipPreviewText, !text.isEmpty {
            insertPastedText(text)
            return
        }
        guard let raw = UIPasteboard.general.string else {
            dismissClipboard()
            return
        }
        let safeText = Self.capUTF8(raw, maxBytes: 64 * 1024)
        guard !safeText.isEmpty else {
            dismissClipboard()
            return
        }
        insertPastedText(safeText)
    }

    private func pasteFromDrawer() {
        guard visible, !secure else { return }
        guard hasFullAccess else {
            drawerPanel.showBanner("开启完全访问后即可一键粘贴")
            return
        }
        let pb = UIPasteboard.general
        guard pb.hasStrings else {
            drawerPanel.showBanner("剪贴板暂无可粘贴文字")
            return
        }
        guard let raw = pb.string else {
            drawerPanel.showBanner("未获取剪贴板权限，请允许粘贴")
            return
        }
        let safeText = Self.capUTF8(raw, maxBytes: 64 * 1024)
        guard !safeText.isEmpty else {
            drawerPanel.showBanner("剪贴板暂无可粘贴文字")
            return
        }
        // Automatically extract clean URL from share snippets (e.g. Xiaohongshu/Douyin/Bilibili),
        // or paste regular text directly in one tap.
        if let extracted = ClipboardLinkExtractor.extract(safeText), !extracted.url.isEmpty {
            insertPastedText(extracted.url)
        } else {
            insertPastedText(safeText)
        }
    }

    private func insertCommonPhrase(_ text: String) {
        guard visible, !secure, !text.isEmpty else { return }
        dismissRevertToRaw(syncStrip: false)
        if drawerOpen { setDrawerOpen(false) }
        if candidateExpanded { setCandidateExpanded(false) }
        if markedTextActive { clearMarkedText(commit: false) }
        if session.composing { _ = session.send(.reset) }
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.22
        textDocumentProxy.insertText(text)
        UIImpactFeedbackGenerator(style: .light).impactOccurred(intensity: 0.5)
        rememberDocument()
        grid.syncAutoCapitalization()
        updateEnglishSuggestions()
        updatePolish()
        syncTopStripMode()
    }

    private func insertPastedText(_ text: String) {
        dismissRevertToRaw(syncStrip: false)
        if drawerOpen { setDrawerOpen(false) }
        if candidateExpanded { setCandidateExpanded(false) }
        if markedTextActive { clearMarkedText(commit: false) }
        if session.composing { _ = session.send(.reset) }
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.22
        textDocumentProxy.insertText(text)
        UIImpactFeedbackGenerator(style: .light).impactOccurred(intensity: 0.5)
        let latestCount = UIPasteboard.general.changeCount
        lastDismissedClipCount = latestCount
        lastProbedClipCount = latestCount
        clearClipboardDisplay()
        rememberDocument()
        updateEnglishSuggestions()
        updatePolish()
        syncTopStripMode()
    }

    private func dismissClipboard() {
        let dismissed = clipChangeCount ?? UIPasteboard.general.changeCount
        lastDismissedClipCount = dismissed
        lastProbedClipCount = dismissed
        clearClipboardDisplay()
        syncTopStripMode()
    }

    private func dismissClipboardOnTyping() {
        guard clipState != .none else { return }
        dismissClipboard()
    }

    private static func makeClipboardSnippet(_ text: String, maxChars: Int = 14) -> String? {
        var result = ""
        result.reserveCapacity(maxChars + 1)
        var pendingSpace = false
        var count = 0
        for ch in text {
            if ch.isWhitespace || ch.isNewline {
                if count > 0 { pendingSpace = true }
                continue
            }
            if pendingSpace {
                if count >= maxChars { return result + "…" }
                result.append(" ")
                count += 1
                pendingSpace = false
            }
            if count >= maxChars { return result + "…" }
            result.append(ch)
            count += 1
        }
        return result.isEmpty ? nil : result
    }

    private static func capUTF8(_ text: String, maxBytes: Int) -> String {
        guard text.utf8.count > maxBytes else { return text }
        var bytes = 0
        var end = text.startIndex
        for idx in text.indices {
            let charBytes = text[idx].utf8.count
            if bytes + charBytes > maxBytes { break }
            bytes += charBytes
            end = text.index(after: idx)
        }
        return String(text[..<end])
    }

    // MARK: - Quick Utility Drawer (2x3 Workbench + Hosts + Common Phrases)

    private func toggleDrawer() {
        guard phase == .idle, pending == nil else { return }
        setDrawerOpen(!drawerOpen, initialPage: .grid)
    }

    private func toggleDrawerInVoice() {
        guard phase == .idle, pending == nil, !hosts.isEmpty else { return }
        setDrawerOpen(!drawerOpen, initialPage: .hosts)
    }

    private func toggleDrawerHostsPage() {
        guard drawerOpen else { return }
        drawerPanel.showPage(drawerPanel.page == .hosts ? .grid : .hosts)
        refreshDrawerTopStrip()
    }

    private func toggleNumpadFromDrawer() {
        grid.toggleNumpad()
        setDrawerOpen(false)
    }

    private func setDrawerOpen(_ open: Bool, initialPage: DrawerPanelView.Page = .grid) {
        guard drawerOpen != open else { return }
        drawerOpen = open
        if open {
            if candidateExpanded { setCandidateExpanded(false, animated: false) }
            grid.suspend()
            drawerPanel.clearBanner()
            drawerPanel.showPage(initialPage, notify: false)
            drawerPanel.updatePhrases(lexiconStore.commonPhrases(secure: secure))
            refreshDrawerCardState()
            refreshDrawerHosts()
            refreshDrawerTopStrip()
            drawerPanel.isHidden = false
            grid.isHidden = true
            oneHandedRail.isHidden = true
            voiceDeck.isHidden = true
        } else {
            drawerPanel.isHidden = true
            grid.isHidden = showingVoice || candidateExpanded
            voiceDeck.isHidden = !showingVoice
            layoutOneHanded()
        }
        syncTopStripMode()
    }

    private var currentDotTone: TopStripView.DotTone {
        if !hasFullAccess || hosts.isEmpty {
            return .offline
        } else if route != nil {
            return .ready
        } else if discovery != nil {
            return .discovering
        }
        return .offline
    }

    private var drawerClipboardHasLink: Bool {
        guard hasFullAccess else { return false }
        if cachedExtractedLink != nil { return true }
        if clipDetectedPatterns?.contains(.webURL) == true { return true }
        switch clipState {
        case .linkExtract, .pureLink: return true
        default: return false
        }
    }

    private func refreshDrawerCardState() {
        drawerPanel.updateCardState(
            oneHandedMode: oneHandedMode,
            numpadActive: grid.isNumpadPage,
            hasFullAccess: hasFullAccess,
            hasClipboardLink: drawerClipboardHasLink,
            phraseCount: lexiconStore.commonPhrases(secure: secure).count
        )
    }

    private func refreshDrawerTopStrip() {
        let tone = currentDotTone
        let state: HostConnectionState
        switch tone {
        case .ready: state = .ready
        case .discovering: state = .discovering
        case .offline: state = .offline
        }
        let hostName = (host ?? choice.map { hosts[$0] } ?? hosts.first)?["hostName"] as? String
        let title = DrawerWorkbenchSpec.hostPillTitle(
            hasFullAccess: hasFullAccess,
            hasHosts: !hosts.isEmpty,
            hostName: hostName,
            state: state
        )
        topStrip.updateDrawerHost(
            title: title,
            dotTone: tone,
            hostsActive: drawerPanel.page == .hosts
        )
    }

    private func refreshDrawerHosts() {
        guard hasFullAccess else {
            drawerPanel.updateHosts([], emptyHint: "请先在系统设置中开启「允许完全访问」以连接电脑")
            return
        }
        guard !hosts.isEmpty else {
            drawerPanel.updateHosts([], emptyHint: "尚未配对电脑，轻点打开主 App 设置")
            return
        }
        var rows = [DrawerPanelView.HostRow]()
        let autoOnline = route != nil
        rows.append(DrawerPanelView.HostRow(
            index: nil,
            title: "自动（局域网优先）",
            detail: autoOnline ? "已就绪" : (discovery != nil ? "探测中…" : "离线"),
            dotColor: autoOnline ? Palette.mint : (discovery != nil ? Palette.amber : Palette.rgb(0x94a3b8)),
            selected: choice == nil
        ))
        for (i, item) in hosts.enumerated() {
            let title = item["hostName"] as? String ?? "电脑"
            let detail: String
            let dotColor: UIColor
            if let r = routes.first(where: { $0.index == i }) {
                let net = r.local ? "局域网" : "远程"
                let ai = r.ai == true ? " · AI" : (r.ai == false ? " · 无AI" : "")
                detail = "\(net) \(r.milliseconds)ms\(ai)"
                dotColor = Palette.mint
            } else if discovery != nil {
                detail = "探测中…"
                dotColor = Palette.amber
            } else {
                detail = "离线"
                dotColor = Palette.rgb(0x94a3b8)
            }
            rows.append(DrawerPanelView.HostRow(
                index: i, title: title, detail: detail, dotColor: dotColor, selected: choice == i
            ))
        }
        drawerPanel.updateHosts(rows)
    }

    private func selectHost(_ index: Int?) {
        guard phase == .idle else { return }
        let payload: [String: Any]?
        if let index, let token = hosts[index]["computeToken"] as? String {
            payload = ["id": Data(SHA256.hash(data: Data(token.utf8))).base64EncodedString()]
        } else {
            payload = nil
        }
        storeQueue.async {
            try? IMEStore.save(payload, account: "keyboardChoice")
        }
        choice = index
        fallback = false
        liveTelemetryPatch = IMEStreamTelemetry()
        host = route?.config
        setDrawerOpen(false)
        if showingVoice {
            render()
        } else {
            updateStatusDot()
            updatePolish()
        }
        retry?.invalidate()
        refreshRoutes()
    }

    private func polishFromDrawer() {
        if !hasFullAccess {
            drawerPanel.showBanner("请先开启键盘完全访问权限")
            return
        }
        if hosts.isEmpty || host == nil {
            drawerPanel.showBanner("当前未连接电脑")
            return
        }
        if route?.ai != true {
            drawerPanel.showBanner("当前电脑未配置 AI 润色")
            return
        }
        guard polishSource?.isEmpty == false else {
            drawerPanel.showBanner("请先输入或选中需要润色的文字")
            return
        }
        setDrawerOpen(false)
        polish()
    }

    private static let isBetaChannel: Bool = {
        (Bundle.main.bundleIdentifier ?? "").split(separator: ".").contains("beta")
    }()

    private static let hostAppScheme: String = {
        isBetaChannel ? "mypeless-remote-beta" : "mypeless-remote"
    }()

    private func openSettingsPage() {
        guard hasFullAccess else {
            drawerPanel.showBanner("请先打开「Mypeless Remote」App 并在系统设置中开启完全访问")
            return
        }
        guard let url = URL(string: "\(Self.hostAppScheme)://keyboard-settings") else { return }
        openExternalURL(url) { [weak self] opened in
            guard let self, self.visible else { return }
            if opened {
                self.setDrawerOpen(false)
            } else {
                self.drawerPanel.showBanner("请切换到「Mypeless Remote」App 查看设置")
            }
        }
    }

    // MARK: - Routes & Dynamic Domain Sync

    private func refreshRoutes() {
        guard visible, hasFullAccess, !hosts.isEmpty, discovery == nil else { return }
        updateStatusDot()
        discovery = IMECompute().discover(hosts) { [weak self] endpoints in
            guard let self, self.visible else { return }
            self.discovery = nil
            guard self.hasFullAccess else { self.reject(); return }
            if self.host == nil || self.phase == .idle {
                self.routes = endpoints
                self.host = self.route?.config
                if self.phase == .idle {
                    self.liveTelemetryPatch = IMEStreamTelemetry()
                }
                if let hostConfig = self.host {
                    self.triggerDomainSync(hostConfig: hostConfig)
                }
                if self.phase == .opening, self.hostBridgeSessionID == nil, self.sharedID == nil, self.web == nil, !self.awaitingHostPing {
                    if self.drawerOpen {
                        self.refreshDrawerHosts()
                        self.refreshDrawerCardState()
                        self.refreshDrawerTopStrip()
                    }
                    self.beginCapture()
                } else if self.host != nil, let pcm = self.buffered {
                    if self.drawerOpen {
                        self.refreshDrawerHosts()
                        self.refreshDrawerCardState()
                        self.refreshDrawerTopStrip()
                    }
                    self.buffered = nil
                    self.expiry?.invalidate()
                    self.submit(pcm: pcm)
                } else if self.phase == .idle && !self.showingVoice {
                    self.updateStatusDot()
                    self.updatePolish()
                    if self.drawerOpen {
                        self.refreshDrawerHosts()
                    }
                } else {
                    if self.drawerOpen {
                        self.refreshDrawerHosts()
                        self.refreshDrawerCardState()
                        self.refreshDrawerTopStrip()
                    }
                    self.render()
                }
            }
            self.retry?.invalidate()
            self.retry = Timer.scheduledTimer(withTimeInterval: self.host == nil ? 1 : 10, repeats: false) { [weak self] _ in
                guard let self else { return }
                if self.phase == .idle || self.host == nil { self.refreshRoutes() }
            }
        }
    }

    private func triggerDomainSync(hostConfig: [String: Any]?) {
        guard hasFullAccess else { return }
        let key: String
        if let ip = hostConfig?["ip"] as? String, let port = hostConfig?["computePort"] as? Int {
            key = "\(ip):\(port)"
        } else {
            key = "none"
        }
        if domainSyncTask != nil && domainSyncHostKey == key {
            return
        }
        domainSyncTask?.cancel()
        domainSyncHostKey = key
        let currentAppear = appearGeneration
        domainSyncTask = Task.detached(priority: .utility) { [weak self, packLoader, worker] in
            await packLoader.syncRecommendedDomains(hostConfig: hostConfig, into: worker)
            await MainActor.run { [weak self] in
                guard let self, self.appearGeneration == currentAppear, self.domainSyncHostKey == key else { return }
                self.domainSyncTask = nil
            }
        }
    }

    private func updateStatusDot() {
        let tone = currentDotTone
        topStrip.setStatusDot(tone)
        if drawerOpen {
            refreshDrawerCardState()
            refreshDrawerTopStrip()
        }
    }

    // MARK: - Polish & Voice Input

    private var polishSource: String? {
        let proxy = textDocumentProxy
        if let selection = proxy.selectedText, !selection.isEmpty { return selection }
        guard let before = proxy.documentContextBeforeInput, !before.isEmpty else { return nil }
        if let nl = before.lastIndex(of: "\n") {
            let tail = before[before.index(after: nl)...]
            return tail.isEmpty ? nil : String(tail)
        }
        return before
    }

    private func hasFastPolishContext() -> Bool {
        let proxy = textDocumentProxy
        if let selection = proxy.selectedText, !selection.isEmpty { return true }
        guard let before = proxy.documentContextBeforeInput, let last = before.last else { return false }
        return last != "\n" && last != "\r"
    }

    private func updatePolish() {
        let eligible = !secure && phase == .idle && hasFullAccess && route?.ai == true &&
            pending == nil && !session.composing && hasFastPolishContext()
        topStrip.setPolishVisible(eligible, animated: visible)
    }

    private func prepareVoice() -> Bool {
        guard !secure, visible, view.window != nil else { return false }
        if !sameDocument { resetTyping(newField: true, clearProxyMarkedText: false); return false }
        guard queued.isEmpty else { return false }
        let proxy = textDocumentProxy
        guard session.beginVoice(commit: { text in
            if self.markedTextActive {
                self.clearMarkedText(commit: false)
            }
            self.selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.22
            proxy.insertText(text)
            return true
        }) else { return false }
        if markedTextActive {
            clearMarkedText(commit: false)
        }
        cancelTyping()
        if candidateExpanded { setCandidateExpanded(false, animated: false) }
        if drawerOpen { setDrawerOpen(false) }
        grid.suspend()
        rememberDocument()
        return true
    }

    @objc private func hideKeyboard() {
        setDrawerOpen(false)
        resetTyping()
        dismissKeyboard()
    }

    @objc private func startVoice() {
        dismissRevertToRaw(syncStrip: false)
        guard prepareVoice() else { return }
        showingVoice = true
        feedbackMessage = nil
        guard hasFullAccess, !hosts.isEmpty else { render(); return }
        dictate()
    }

    private var hasSeenBgMicGuide: Bool {
        get { sharedDefaults.bool(forKey: BackgroundMicGuideSpec.defaultsKey) }
        set { sharedDefaults.set(newValue, forKey: BackgroundMicGuideSpec.defaultsKey) }
    }

    private func currentDeckTelemetry() -> VoiceDeckRouteTelemetry {
        var t = VoiceDeckRouteTelemetry()
        if let r = route {
            t = VoiceDeckRouteTelemetry(
                stt: r.stt,
                sttModel: r.sttModel,
                sttLabel: r.sttLabel,
                aiConfigured: r.ai,
                aiProvider: r.aiProvider,
                aiModel: r.aiModel,
                aiModelFull: r.aiModelFull,
                aiSessionTurns: r.aiSessionTurns,
                aiSessionInputTokens: r.aiSessionInputTokens,
                aiSessionCachePct: r.aiSessionCachePct,
                capsulePhase: r.capsulePhase,
                capsuleStage: r.capsuleStage,
                capsuleStageDetail: r.capsuleStageDetail,
                sharedMicActive: r.sharedMicActive
            )
        }
        if let v = liveTelemetryPatch.stt { t.stt = v }
        if let v = liveTelemetryPatch.sttModel { t.sttModel = v }
        if let v = liveTelemetryPatch.sttLabel { t.sttLabel = v }
        if let v = liveTelemetryPatch.aiConfigured { t.aiConfigured = v }
        if let v = liveTelemetryPatch.aiProvider { t.aiProvider = v }
        if let v = liveTelemetryPatch.aiModel { t.aiModel = v }
        if let v = liveTelemetryPatch.aiModelFull { t.aiModelFull = v }
        if let v = liveTelemetryPatch.aiSessionTurns { t.aiSessionTurns = max(0, v) }
        if let v = liveTelemetryPatch.aiSessionInputTokens { t.aiSessionInputTokens = max(0, v) }
        if let v = liveTelemetryPatch.aiSessionCachePct { t.aiSessionCachePct = v }
        if let v = liveTelemetryPatch.capsulePhase { t.capsulePhase = v }
        if let v = liveTelemetryPatch.capsuleStage { t.capsuleStage = v }
        if let v = liveTelemetryPatch.capsuleStageDetail { t.capsuleStageDetail = v }
        if let v = liveTelemetryPatch.sharedMicActive { t.sharedMicActive = v }
        if !voicePopQueue.aiModel.isEmpty {
            if t.aiModelFull.isEmpty { t.aiModelFull = voicePopQueue.aiModel }
            if t.aiModel.isEmpty { t.aiModel = VoiceDeckTelemetryFormatter.shortAIModel(from: t, overrideModel: voicePopQueue.aiModel) }
        }
        return t
    }

    private func activateBackgroundMicFromDeck() {
        hasSeenBgMicGuide = true
        let sharedOnline = sharedID != nil || route?.sharedMicActive == true
        if hostVoiceArmed || sharedOnline {
            triggerSoftVoiceHaptic()
            render()
            return
        }
        triggerSoftVoiceHaptic()
        if phase == .recording || phase == .opening {
            generation += 1
            expiry?.invalidate()
            invalidateVoiceTimers()
            let clearActions = inlineTracker.cancel(
                currentDocumentID: textDocumentProxy.documentIdentifier,
                matchesOrigin: matchesVoiceOrigin(),
                hasSelection: textDocumentProxy.selectedText?.isEmpty == false
            )
            executeProxyActions(clearActions)
            voicePopQueue.reset()
            closeCapture()
            phase = .idle
            liveText = ""
            showingVoice = true
        }
        openVoiceArm(autoStart: false, resumeDictation: false)
    }

    private func dismissBackgroundMicGuide() {
        hasSeenBgMicGuide = true
        UIImpactFeedbackGenerator(style: .light).impactOccurred(intensity: 0.5)
        render()
    }

    private func redoVoice() {
        guard phase == .recording, !secure, hasFullAccess, !hosts.isEmpty else { return }
        triggerSoftVoiceHaptic()
        generation += 1
        expiry?.invalidate()
        invalidateVoiceTimers()
        submission?.cancel(); submission = nil
        buffered = nil
        let clearActions = inlineTracker.cancel(
            currentDocumentID: textDocumentProxy.documentIdentifier,
            matchesOrigin: matchesVoiceOrigin(),
            hasSelection: textDocumentProxy.selectedText?.isEmpty == false
        )
        executeProxyActions(clearActions)
        voicePopQueue.reset()
        closeCapture()
        phase = .idle
        liveText = ""
        textPolishActive = false
        textPolishPreview = ""
        showingVoice = true
        feedbackMessage = nil
        dictate()
    }

    private func handleVoiceDeckReturnKey() {
        guard !secure, phase == .idle, pending == nil else { return }
        UIDevice.current.playInputClick()
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.20
        textDocumentProxy.insertText("\n")
        rememberDocument()
        updatePolish()
    }

    private func render(_ message: String? = nil) {
        showingVoice = showingVoice || phase != .idle || pending != nil
        if showingVoice {
            if candidateExpanded { setCandidateExpanded(false, animated: false) }
            grid.suspend()
        }
        grid.isHidden = showingVoice || drawerOpen || candidateExpanded
        voiceDeck.isHidden = !showingVoice || drawerOpen
        drawerPanel.isHidden = !drawerOpen
        candidateGrid.isHidden = !candidateExpanded || showingVoice || drawerOpen
        layoutOneHanded()

        let message = message ?? feedbackMessage
        let recording = phase == .recording
        let waiting = phase == .processing || phase == .opening
        let needsGuide = !hasFullAccess || hosts.isEmpty || ((fallback || needsVoiceArm) && phase == .idle)
        attention = needsGuide || (!waiting && pending == nil && phase == .idle && message != nil)

        let label = (host ?? choice.map { hosts[$0] } ?? hosts.first)?["hostName"] as? String
        let hostTitle = hosts.isEmpty ? "Mypeless" : (choice == nil ? (label ?? "自动") : (label ?? "电脑"))

        let isPolishing = phase == .processing && voicePopQueue.stage == .polishing
        let showSkipPolish = isPolishing && !textPolishActive && voicePopQueue.canSkipPolish
        let statusText: String
        let showSparkLead: Bool
        if pending != nil {
            statusText = "待插入"
            showSparkLead = false
        } else if isPolishing {
            statusText = VoicePopQueue.formatPolishingStatus(voicePopQueue.aiModel, maxCols: showSkipPolish ? 16 : 22)
            showSparkLead = true
        } else {
            statusText = message ?? statusTitle(recording: recording, needsGuide: needsGuide)
            showSparkLead = false
        }
        let dotColor = attention || (host == nil && phase == .idle) ? Palette.amber : accent
        topStrip.updateVoiceBar(
            dotColor: dotColor,
            status: statusText,
            statusColor: attention ? Palette.warning : Palette.primary,
            hostTitle: hostTitle,
            showHostButton: false,
            showSkipPolish: showSkipPolish,
            showSparkLead: showSparkLead
        )
        updateStatusDot()
        topStrip.setVoiceEnabled(!secure)
        topStrip.setVoiceArmed(hostVoiceArmed && hasFullAccess && !secure)
        syncTopStripMode()
        updatePolish()

        let telemetry = currentDeckTelemetry()
        let sharedOnline = sharedID != nil || telemetry.sharedMicActive
        let isRecoveryBar = pending != nil
        let deckPhase: VoiceDeckView.DeckPhase
        if isRecoveryBar {
            deckPhase = .recovery
        } else if recording {
            deckPhase = .recording
        } else if phase == .opening {
            deckPhase = .opening
        } else if isPolishing {
            deckPhase = .polishing
        } else if phase == .processing {
            deckPhase = .transcribing
        } else {
            deckPhase = .idle
        }

        let elapsed = recording ? max(0, Int(Date().timeIntervalSince(started))) : 0
        let interrupted = recording && hostBridgeSessionID == nil && sharedID == nil && web == nil && !audio.isEmpty
        let sendBuffered = interrupted && host != nil

        let recoveryInfo = resolveDeckStageContent(
            message: message,
            recording: recording,
            waiting: waiting,
            needsGuide: needsGuide,
            telemetry: telemetry
        )

        let showGuideBanner = BackgroundMicGuideSpec.shouldShow(
            hasSeenGuide: hasSeenBgMicGuide,
            isArmed: hostVoiceArmed,
            sharedActive: sharedOnline,
            hasFullAccess: hasFullAccess,
            hasHosts: !hosts.isEmpty
        )

        let guideIconName = needsVoiceArm ? "waveform.circle.fill" : (fallback ? "mic.fill" : hasFullAccess ? "desktopcomputer" : "lock.fill")
        let guideTitle = needsVoiceArm ? "激活后台语音" : "打开主 App"
        let guideA11y = !hasFullAccess ? "打开主 App，键盘需完全访问"
            : hosts.isEmpty ? "打开主 App 配对电脑"
            : needsVoiceArm ? "前往主 App 激活后台语音通道"
            : "打开主 App 录音"

        let deckState = VoiceDeckView.State(
            phase: deckPhase,
            stageMode: recoveryInfo.stageMode,
            hasFullAccess: hasFullAccess,
            hasHosts: !hosts.isEmpty,
            hostCount: hosts.count,
            hostName: label,
            isConnected: route != nil,
            isDiscovering: discovery != nil,
            isLocalRoute: route?.local ?? false,
            latencyMs: route?.milliseconds ?? 0,
            telemetry: telemetry,
            hostVoiceArmed: hostVoiceArmed,
            sharedMicActive: sharedOnline,
            showBgMicGuide: showGuideBanner,
            elapsedSeconds: elapsed,
            stageStatusText: recoveryInfo.stageStatus,
            stageStatusIsWarning: recoveryInfo.stageWarning,
            stageStatusSparkAccent: recoveryInfo.stageSpark,
            showSkipPolish: showSkipPolish,
            recoveryHeader: recoveryInfo.recoveryHeader,
            transcriptText: recoveryInfo.transcriptText,
            transcriptTone: recoveryInfo.transcriptTone,
            needsGuideAction: needsGuide && !isRecoveryBar,
            guideSymbolName: guideIconName,
            guideTitle: guideTitle,
            guideAccessibilityLabel: guideA11y,
            guideIsMint: fallback || needsVoiceArm,
            interruptedReadyToSend: sendBuffered,
            canInsertPending: textDocumentProxy.selectedText?.isEmpty != false,
            returnKeyDisplay: InputFieldProfile.returnKeyDisplay(for: textDocumentProxy.returnKeyType ?? .default),
            attention: attention
        )
        voiceDeck.apply(deckState)
    }

    private func statusTitle(recording: Bool, needsGuide: Bool) -> String {
        if needsVoiceArm && phase == .idle { return "需激活后台语音" }
        if needsGuide { return "需要设置" }
        if recording {
            let elapsed = max(0, Int(Date().timeIntervalSince(started)))
            let clock = String(format: "%02d:%02d", elapsed / 60, elapsed % 60)
            let prefix = sharedID != nil ? "共享 · " : hostBridgeSessionID != nil ? "后台麦 · " : (host == nil ? "缓存中 · " : "录音中 · ")
            return prefix + clock
        }
        if phase == .opening { return "正在连接" }
        if phase == .processing {
            if buffered != nil { return "等待连接" }
            if voicePopQueue.stage == .transcribing { return "语音转写中…" }
            if voicePopQueue.stage == .polishing {
                return VoicePopQueue.formatPolishingStatus(voicePopQueue.aiModel, maxCols: voicePopQueue.canSkipPolish ? 16 : 22)
            }
            return "正在处理"
        }
        guard let route else { return discovery != nil ? "探测中…" : "离线" }
        return route.ai == nil ? "AI 状态未知" : route.ai == true ? "已就绪 · AI" : "就绪 · 未配置 AI"
    }

    private struct DeckStageContent {
        var stageMode: VoiceDeckStageMode
        var recoveryHeader: String?
        var transcriptText: String
        var transcriptTone: VoiceDeckView.RecoveryTone
        var stageStatus: String
        var stageWarning: Bool
        var stageSpark: Bool
    }

    private func resolveDeckStageContent(
        message: String?,
        recording: Bool,
        waiting: Bool,
        needsGuide: Bool,
        telemetry: VoiceDeckRouteTelemetry
    ) -> DeckStageContent {
        if buffered != nil {
            let text = (reachedLimit ? "已达 60 秒上限，录音已停止。" : "已停止。") + "等待连接后转写，最多等待 30 秒。"
            return DeckStageContent(
                stageMode: .recovery, recoveryHeader: "离线暂存 · 等待重连",
                transcriptText: text, transcriptTone: .preview,
                stageStatus: "等待连接", stageWarning: true, stageSpark: false
            )
        }
        if let pending {
            let hasSel = textDocumentProxy.selectedText?.isEmpty == false
            return DeckStageContent(
                stageMode: .recovery,
                recoveryHeader: hasSel ? "请先取消选区，再点插入" : "待插入 · 切换输入框已为你保留",
                transcriptText: pending,
                transcriptTone: .final,
                stageStatus: "待插入",
                stageWarning: hasSel,
                stageSpark: false
            )
        }
        if needsGuide {
            let text = !hasFullAccess
                ? "开启完全访问后，本键盘即可直接语音输入，并在原输入框实时出字与润色。"
                : hosts.isEmpty
                    ? "请先打开主 App 并配对一台电脑，再返回键盘开始语音输入。"
                    : needsVoiceArm
                        ? "点下方按钮将短暂拉起 Mypeless Remote 激活后台麦并自动返回，之后秒开语音免等待。"
                        : "当前麦克风暂不可用，可轻点下方按钮前往主 App 激活后台语音。"
            return DeckStageContent(
                stageMode: .recovery,
                recoveryHeader: nil,
                transcriptText: text,
                transcriptTone: .placeholder,
                stageStatus: "需要设置",
                stageWarning: true,
                stageSpark: false
            )
        }
        let hasIdleError: Bool = {
            guard let message, !waiting, phase == .idle else { return false }
            return message != "就绪" && message != "已就绪"
        }()
        if hasIdleError, let message {
            return DeckStageContent(
                stageMode: .recovery,
                recoveryHeader: nil,
                transcriptText: message,
                transcriptTone: .feedback,
                stageStatus: message,
                stageWarning: true,
                stageSpark: false
            )
        }

        // Resolve live caption text (synced with PC desktop capsule: pops live ASR during listening/transcribing,
        // and streams live AI polish draft during polishing while keeping host setMarkedText flicker-free!)
        let activeCaptionText: String
        let activeCaptionTone: VoiceDeckView.RecoveryTone
        if textPolishActive && !textPolishPreview.isEmpty {
            activeCaptionText = textPolishPreview
            activeCaptionTone = .preview
        } else if phase == .processing && voicePopQueue.stage == .polishing && !voicePopQueue.polishedDraft.isEmpty {
            activeCaptionText = voicePopQueue.polishedDraft
            activeCaptionTone = .preview
        } else {
            let popOrLive = !voicePopQueue.displayedText.isEmpty ? voicePopQueue.displayedText : liveText
            activeCaptionText = popOrLive
            activeCaptionTone = recording ? .live : .preview
        }

        let resolvedMode = VoiceDeckStageSpec.resolveMode(
            isActiveSession: phase != .idle,
            liveCaptionText: activeCaptionText,
            hasPending: false,
            hasBuffered: false,
            needsGuide: false,
            hasIdleFeedback: false
        )

        if recording {
            if let message, !Self.isClock(message) {
                return DeckStageContent(
                    stageMode: resolvedMode, recoveryHeader: nil,
                    transcriptText: activeCaptionText, transcriptTone: activeCaptionTone,
                    stageStatus: message, stageWarning: true, stageSpark: false
                )
            }
            let st: String
            if host == nil {
                st = "离线缓存中 · 恢复连接后自动转写"
            } else if resolvedMode == .liveCaption {
                st = inlineTracker.inlineEligible ? "实时出字 · 同步写入输入框" : "实时转写中"
            } else if sharedID != nil {
                st = "共享麦聆听中 · 文字实时写入输入框"
            } else {
                st = "正在聆听 · 文字实时写入输入框"
            }
            return DeckStageContent(
                stageMode: resolvedMode, recoveryHeader: nil,
                transcriptText: activeCaptionText, transcriptTone: activeCaptionTone,
                stageStatus: st, stageWarning: false, stageSpark: false
            )
        }
        if phase == .opening {
            return DeckStageContent(
                stageMode: .spectrum, recoveryHeader: nil,
                transcriptText: "", transcriptTone: .placeholder,
                stageStatus: message ?? "正在连接语音通道…", stageWarning: false, stageSpark: false
            )
        }
        if phase == .processing {
            if voicePopQueue.stage == .polishing || textPolishActive {
                let modelShort = VoiceDeckTelemetryFormatter.shortAIModel(from: telemetry, overrideModel: voicePopQueue.aiModel)
                let label = modelShort.isEmpty ? "✦ 正在润色 · 完成后自动替换" : "✦ 正在润色 · \(modelShort)"
                return DeckStageContent(
                    stageMode: resolvedMode, recoveryHeader: nil,
                    transcriptText: activeCaptionText, transcriptTone: activeCaptionTone,
                    stageStatus: label, stageWarning: false, stageSpark: true
                )
            }
            let sttShort = VoiceDeckTelemetryFormatter.shortSTTModel(from: telemetry)
            let label = sttShort.isEmpty ? "正在语音转写…" : "正在转写 · \(sttShort)"
            return DeckStageContent(
                stageMode: resolvedMode, recoveryHeader: nil,
                transcriptText: activeCaptionText, transcriptTone: activeCaptionTone,
                stageStatus: label, stageWarning: false, stageSpark: false
            )
        }
        // Idle standby -> full 21-bar liquid spectrum stage
        if !telemetry.capsuleStageDetail.isEmpty {
            return DeckStageContent(
                stageMode: .spectrum, recoveryHeader: nil,
                transcriptText: "", transcriptTone: .placeholder,
                stageStatus: telemetry.capsuleStageDetail, stageWarning: false, stageSpark: false
            )
        }
        let idleStatus = hostVoiceArmed
            ? "就绪 · 后台麦已待命，轻点下方开始说话"
            : (sharedID != nil || telemetry.sharedMicActive ? "就绪 · 共享麦在线，轻点下方开始说话" : "就绪 · 轻点下方开始说话")
        return DeckStageContent(
            stageMode: .spectrum, recoveryHeader: nil,
            transcriptText: "", transcriptTone: .placeholder,
            stageStatus: idleStatus, stageWarning: false, stageSpark: false
        )
    }

    private static func isClock(_ message: String) -> Bool {
        ["共享音频", "缓存中 · ", "录音中 · ", "共享 · ", "后台麦 · "].contains(where: message.hasPrefix) || (message.count == 5 && message.dropFirst(2).first == ":")
    }

    private var accent: UIColor {
        switch phase {
        case .idle: return Palette.mint
        case .recording: return Palette.coral
        case .opening, .processing: return Palette.indigo
        }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        guard isViewLoaded, traitCollection.hasDifferentColorAppearance(comparedTo: previous) else { return }
        render()
    }

    @objc private func receive() {
        guard visible, !secure, !session.composing, queued.isEmpty,
              view.window != nil, phase == .idle, pending == nil else { return }
        if receivingResult {
            receiveQueued = true
            return
        }
        let currentAppear = appearGeneration
        receivingResult = true
        receiveQueued = false
        storeQueue.async { [weak self] in
            let item = IMEStore.take("result", within: 300)
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.receivingResult = false
                let shouldRetry = self.receiveQueued
                self.receiveQueued = false
                guard self.visible, self.appearGeneration == currentAppear,
                      !self.secure, !self.session.composing, self.queued.isEmpty,
                      self.view.window != nil, self.phase == .idle, self.pending == nil else { return }
                if let text = item?["value"] as? String {
                    let rawText = (item?["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                    let aiModel = (item?["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                    let polished = item?["polished"] as? Bool ?? false
                    self.deliver(text, context: item?["context"] as? String,
                                 rawText: rawText, aiModel: aiModel, polished: polished)
                } else if shouldRetry {
                    self.receive()
                }
            }
        }
    }

    // MARK: - Scheme B Inline Voice Pop Queue, Atomic Delivery, Skip Polish & Revert-to-Raw

    private func invalidateVoiceTimers() {
        voicePopTimer?.invalidate(); voicePopTimer = nil
        voiceInlineTailTimer?.invalidate(); voiceInlineTailTimer = nil
    }

    private func triggerSoftVoiceHaptic() {
        UIImpactFeedbackGenerator(style: .light).impactOccurred(intensity: 0.35)
    }

    private func currentInlineSyncText() -> String {
        if (voicePopQueue.stage == .transcribing || voicePopQueue.stage == .polishing),
           !voicePopQueue.rawText.isEmpty {
            return voicePopQueue.rawText
        }
        return voicePopQueue.displayedText
    }

    private func beginInlineVoiceSession() {
        invalidateVoiceTimers()
        let now = ProcessInfo.processInfo.systemUptime
        voicePopQueue.beginListening(now: now)
        inlineTracker.beginSession(
            originFingerprint: origin,
            originDocumentID: textDocumentProxy.documentIdentifier,
            isSecure: secure,
            hasSelection: textDocumentProxy.selectedText?.isEmpty == false
        )
    }

    private func executeProxyActions(_ actions: [InlineVoiceProxyAction]) {
        guard !actions.isEmpty else { return }
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
        for action in actions {
            switch action {
            case .setMarkedText(let text):
                let len = (text as NSString).length
                textDocumentProxy.setMarkedText(text, selectedRange: NSRange(location: len, length: 0))
            case .clearMarkedText:
                textDocumentProxy.setMarkedText("", selectedRange: NSRange(location: 0, length: 0))
                textDocumentProxy.unmarkText()
            case .insertText(let text):
                textDocumentProxy.insertText(text)
            }
        }
    }

    private func applyInlineMarkedTextIfEligible(_ displayed: String, now: TimeInterval, force: Bool = false) {
        guard !textPolishActive else { return }
        let action = inlineTracker.updateInlinePreview(
            displayed,
            now: now,
            force: force,
            isSecure: secure,
            currentDocumentID: textDocumentProxy.documentIdentifier,
            matchesOrigin: matchesVoiceOrigin(),
            hasSelection: textDocumentProxy.selectedText?.isEmpty == false
        )
        if let action {
            executeProxyActions([action])
        }
    }

    private func flushDeferredInlinePreview(expectedGeneration: Int) {
        voiceInlineTailTimer?.invalidate(); voiceInlineTailTimer = nil
        guard visible, generation == expectedGeneration, !textPolishActive,
              phase == .recording || phase == .processing else { return }
        let now = ProcessInfo.processInfo.systemUptime
        let inlineTarget = currentInlineSyncText()
        guard !inlineTarget.isEmpty else { return }
        if let remaining = inlineTracker.remainingInlineSyncDelay(for: inlineTarget, now: now), remaining > 0.02 {
            voiceInlineTailTimer = Timer.scheduledTimer(withTimeInterval: remaining, repeats: false) { [weak self] _ in
                self?.flushDeferredInlinePreview(expectedGeneration: expectedGeneration)
            }
            return
        }
        applyInlineMarkedTextIfEligible(inlineTarget, now: now, force: true)
    }

    private func driveVoicePopStep(forceInlineSync: Bool = false) {
        invalidateVoiceTimers()
        let now = ProcessInfo.processInfo.systemUptime
        let step = voicePopQueue.step(now: now)
        let displayed = voicePopQueue.displayedText
        liveText = displayed
        let inlineTarget = currentInlineSyncText()
        if !textPolishActive {
            applyInlineMarkedTextIfEligible(inlineTarget, now: now, force: forceInlineSync)
        }
        if step.changed || !displayed.isEmpty {
            render()
        }
        if let delay = step.nextDelay {
            voicePopTimer = Timer.scheduledTimer(withTimeInterval: max(0.016, delay), repeats: false) { [weak self] _ in
                self?.driveVoicePopStep()
            }
        } else if !textPolishActive,
                  let tailDelay = inlineTracker.remainingInlineSyncDelay(for: inlineTarget, now: now) {
            let expectedGen = generation
            voiceInlineTailTimer = Timer.scheduledTimer(withTimeInterval: max(0.016, tailDelay), repeats: false) { [weak self] _ in
                self?.flushDeferredInlinePreview(expectedGeneration: expectedGen)
            }
        }
    }

    private func armRevertToRaw(finalText: String, rawText: String?, aiModel: String?, polished: Bool) {
        dismissRevertToRaw(syncStrip: false)
        let now = ProcessInfo.processInfo.systemUptime
        guard let state = RevertToRawState.make(
            finalText: finalText,
            rawText: rawText,
            polished: polished,
            aiModel: aiModel,
            documentID: textDocumentProxy.documentIdentifier,
            now: now
        ) else { return }
        revertToRawState = state
        topStrip.setRevertToRawVisible(true)
        revertExpiryTimer = Timer.scheduledTimer(withTimeInterval: RevertToRawState.displayDuration, repeats: false) { [weak self] _ in
            self?.dismissRevertToRaw()
        }
    }

    private func dismissRevertToRaw(syncStrip: Bool = true) {
        revertExpiryTimer?.invalidate(); revertExpiryTimer = nil
        let hadState = revertToRawState != nil
        revertToRawState = nil
        topStrip.setRevertToRawVisible(false)
        if syncStrip && hadState {
            syncTopStripMode()
        }
    }

    private func applyRevertToRaw() {
        guard visible, !secure, phase == .idle, let state = revertToRawState else {
            dismissRevertToRaw()
            return
        }
        let resolved = state.resolveRevert(
            currentDocumentID: textDocumentProxy.documentIdentifier,
            beforeInput: textDocumentProxy.documentContextBeforeInput,
            hasSelection: textDocumentProxy.selectedText?.isEmpty == false,
            now: ProcessInfo.processInfo.systemUptime
        )
        dismissRevertToRaw(syncStrip: false)
        if let resolved {
            selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
            for _ in 0..<resolved.deleteCount {
                textDocumentProxy.deleteBackward()
            }
            textDocumentProxy.insertText(resolved.replacement)
            triggerSoftVoiceHaptic()
            rememberDocument()
        }
        updatePolish()
        syncTopStripMode()
    }

    private func skipPolish() {
        guard phase == .processing, !textPolishActive,
              let raw = voicePopQueue.skipPolish(), !raw.isEmpty else { return }
        let model = voicePopQueue.aiModel
        generation += 1
        invalidateVoiceTimers()
        submission?.cancel(); submission = nil
        hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
        if let sid = hostBridgeSessionID {
            hostBridgeSessionID = nil
            hostBridgeDeliveredSessionID = sid
            let cmd: [String: Any] = [
                "action": "skipPolish",
                "sessionId": sid,
                "time": Date().timeIntervalSince1970
            ]
            let skipNotif = HostVoiceBridgeSpec.skipPolishNotification(isBeta: Self.isBetaChannel) as CFString
            storeQueue.async {
                try? IMEStore.save(cmd, account: HostVoiceBridgeSpec.commandAccount)
                CFNotificationCenterPostNotification(
                    CFNotificationCenterGetDarwinNotifyCenter(),
                    CFNotificationName(skipNotif),
                    nil, nil, true
                )
            }
        }
        phase = .idle
        finishVoiceDelivery(finalText: raw, rawText: raw, aiModel: model.isEmpty ? nil : model, polished: false)
    }

    private func closeVoicePanelAfterCommit(keepRevertState: Bool) {
        generation += 1
        expiry?.invalidate()
        invalidateVoiceTimers()
        submission?.cancel(); submission = nil
        buffered = nil
        if phase != .idle { closeCapture() }
        phase = .idle
        liveText = ""
        textPolishActive = false
        textPolishPreview = ""
        voicePopQueue.reset()
        inlineTracker.reset()
        setDrawerOpen(false)
        showingVoice = false
        feedbackMessage = nil
        fallback = false
        needsVoiceArm = false
        pending = nil
        pendingMeta = nil
        if !keepRevertState {
            dismissRevertToRaw(syncStrip: false)
        }
        resetTyping()
        if visible { retry?.invalidate(); refreshRoutes(); grid.refresh() }
        render()
    }

    private func finishVoiceDelivery(finalText: String, rawText: String?, aiModel: String?, polished: Bool) {
        invalidateVoiceTimers()
        guard !secure, !session.composing else { return }
        cancelTyping()
        grid.suspend()
        setDrawerOpen(false)
        voicePopQueue.finish(finalText: finalText, rawText: rawText, aiModel: aiModel)
        let outcome = inlineTracker.commit(
            finalText: finalText,
            isSecure: secure,
            currentDocumentID: textDocumentProxy.documentIdentifier,
            matchesOrigin: matchesVoiceOrigin(),
            hasSelection: textDocumentProxy.selectedText?.isEmpty == false
        )
        switch outcome {
        case .committedInline(let actions):
            executeProxyActions(actions)
            triggerSoftVoiceHaptic()
            armRevertToRaw(finalText: finalText, rawText: rawText, aiModel: aiModel, polished: polished)
            closeVoicePanelAfterCommit(keepRevertState: revertToRawState != nil)
        case .fallbackRecoveryBar(let text):
            pending = text
            pendingMeta = (rawText, aiModel, polished)
            showingVoice = true
            phase = .idle
            render()
        }
    }

    private func deliver(_ text: String, context: String?,
                         rawText: String? = nil, aiModel: String? = nil, polished: Bool = false) {
        guard !secure, !session.composing else { return }
        cancelTyping()
        grid.suspend()
        setDrawerOpen(false)
        let sameContext = context != nil && (context == fingerprint || context == voiceFingerprint())
        if sameContext, textDocumentProxy.selectedText?.isEmpty != false {
            selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
            textDocumentProxy.insertText(text)
            triggerSoftVoiceHaptic()
            armRevertToRaw(finalText: text, rawText: rawText, aiModel: aiModel, polished: polished)
            closeVoicePanelAfterCommit(keepRevertState: revertToRawState != nil)
        } else {
            pending = text
            pendingMeta = (rawText, aiModel, polished)
            render()
        }
    }

    @objc private func accept() {
        guard !secure, phase == .idle, let pending, textDocumentProxy.selectedText?.isEmpty != false else { return }
        let meta = pendingMeta
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
        textDocumentProxy.insertText(pending)
        triggerSoftVoiceHaptic()
        armRevertToRaw(finalText: pending, rawText: meta?.rawText, aiModel: meta?.aiModel, polished: meta?.polished ?? false)
        closeVoicePanelAfterCommit(keepRevertState: revertToRawState != nil)
    }

    @objc private func copyPendingText() {
        guard let text = pending, !text.isEmpty else { return }
        UIPasteboard.general.string = text
        let count = UIPasteboard.general.changeCount
        lastDismissedClipCount = count
        lastProbedClipCount = count
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        reject()
    }

    @objc private func reject() {
        generation += 1
        expiry?.invalidate()
        invalidateVoiceTimers()
        submission?.cancel(); submission = nil
        buffered = nil
        let clearActions = inlineTracker.cancel(
            currentDocumentID: textDocumentProxy.documentIdentifier,
            matchesOrigin: matchesVoiceOrigin(),
            hasSelection: textDocumentProxy.selectedText?.isEmpty == false
        )
        executeProxyActions(clearActions)
        voicePopQueue.reset()
        if phase != .idle { closeCapture() }
        phase = .idle
        liveText = ""
        textPolishActive = false
        textPolishPreview = ""
        setDrawerOpen(false)
        showingVoice = false
        feedbackMessage = nil
        fallback = false
        needsVoiceArm = false
        pending = nil
        pendingMeta = nil
        dismissRevertToRaw(syncStrip: false)
        resetTyping()
        if visible { retry?.invalidate(); refreshRoutes(); grid.refresh() }
        render()
    }

    private func applyTranscript(_ text: String, final: Bool,
                                 rawText: String? = nil, aiModel: String? = nil, polished: Bool = false) {
        if final {
            finishVoiceDelivery(finalText: text, rawText: rawText, aiModel: aiModel, polished: polished)
            return
        }
        guard !text.isEmpty else { return }
        voicePopQueue.updateLiveTranscript(text, now: ProcessInfo.processInfo.systemUptime)
        driveVoicePopStep()
    }

    private func requestPreview() {
        let current = generation
        let minInterval = sharedID != nil
            ? VoiceDeckStreamingSpec.sharedMicPreviewInterval
            : VoiceDeckStreamingSpec.localMicPreviewInterval
        guard previewTask == nil, let host,
              Date().timeIntervalSince(lastPreview) >= minInterval else { return }
        if let id = sharedID {
            lastPreview = Date()
            previewTask = IMECompute().shared(host, "preview", id: id, done: { [weak self] result in
                guard let self, self.sharedID == id, self.phase == .recording else { return }
                self.previewTask = nil
                guard let result, self.hasFullAccess else { return }
                self.lastChunk = Date()
                let patch = IMEStreamTelemetry.parse(from: result)
                if !patch.isEmpty {
                    self.liveTelemetryPatch.merge(patch)
                    self.render()
                }
                self.updateWave(result["rms"] as? Double ?? 0)
                if let text = result["text"] as? String, !text.isEmpty { self.applyTranscript(text, final: false) }
                if result["active"] as? Bool == false { self.dictate() }
            })
            return
        }
        guard audio.count > previewBytes, let page = web else { return }
        previewBytes = audio.count
        lastPreview = Date()
        previewTask = IMECompute().send(host, audio: audio, preview: true) { [weak self, weak page] text in
            guard let self, self.generation == current, let page, self.web === page, self.phase == .recording else { return }
            self.previewTask = nil
            if let text, !text.isEmpty, self.hasFullAccess { self.applyTranscript(text, final: false) }
        }
    }

    @objc private func polish() {
        dismissRevertToRaw(syncStrip: false)
        guard phase == .idle, pending == nil, route?.ai == true, hasFullAccess, prepareVoice() else { return }
        generation += 1
        guard let text = polishSource, !text.isEmpty, fingerprint != nil else {
            fail("请将光标移到文字末尾")
            return
        }
        liveText = ""
        origin = fingerprint
        inlineTracker.reset()
        voicePopQueue.reset()
        textPolishActive = true
        submit(text: text)
    }

    private func submit(text: String? = nil, pcm: Data? = nil, shared: String? = nil) {
        guard let host, hasFullAccess else { fail("请检查完全访问权限"); return }
        generation += 1
        let current = generation, context = origin
        let isTextPolish = text != nil
        textPolishActive = isTextPolish
        textPolishPreview = ""
        phase = .processing
        if isTextPolish {
            voicePopQueue.enterPolishing(aiModel: nil, now: ProcessInfo.processInfo.systemUptime)
            render("AI 润色中…")
        } else {
            voicePopQueue.enterTranscribing(rawText: nil, now: ProcessInfo.processInfo.systemUptime)
            driveVoicePopStep(forceInlineSync: true)
            render()
        }
        var polishDraft = ""
        let handleTelemetry: (IMEStreamTelemetry) -> Void = { [weak self] patch in
            guard let self, self.generation == current else { return }
            self.liveTelemetryPatch.merge(patch)
            if self.showingVoice { self.render() }
        }
        let handleEvent: (IMEStreamEvent) -> Void = { [weak self] event in
            guard let self, self.generation == current, self.phase == .processing else { return }
            let now = ProcessInfo.processInfo.systemUptime
            switch event {
            case .phase(let name, let rawText, let aiModel):
                if isTextPolish {
                    if name == "polishing" {
                        self.voicePopQueue.enterPolishing(aiModel: aiModel, now: now)
                        self.render()
                    }
                    return
                }
                if name == "transcribing" {
                    self.voicePopQueue.enterTranscribing(rawText: rawText, now: now)
                    self.driveVoicePopStep(forceInlineSync: true)
                    self.render()
                } else if name == "polishing" {
                    self.voicePopQueue.enterPolishing(aiModel: aiModel, now: now)
                    self.driveVoicePopStep(forceInlineSync: true)
                    self.render()
                }
            case .delta(let chunk):
                if isTextPolish {
                    polishDraft += chunk
                    self.textPolishPreview = polishDraft
                    self.render()
                } else {
                    self.voicePopQueue.appendPolishDelta(chunk, now: now)
                    self.driveVoicePopStep()
                    self.render()
                }
            }
        }
        let complete: (IMEStreamResult?) -> Void = { [weak self] result in
            guard let self, self.generation == current else { return }
            self.submission = nil
            self.invalidateVoiceTimers()
            self.phase = .idle
            self.retry?.invalidate()
            if let result, !result.telemetry.isEmpty {
                self.liveTelemetryPatch.merge(result.telemetry)
            }
            self.refreshRoutes()
            guard self.hasFullAccess, !self.secure else { self.reject(); return }
            guard let result, !result.text.isEmpty else { self.fail("请检查电脑连接"); return }
            if let text {
                guard let context, context == self.fingerprint, text == self.polishSource else {
                    self.fail("光标已变，未替换")
                    return
                }
                let proxy = self.textDocumentProxy
                self.selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.25
                if proxy.selectedText?.isEmpty != false {
                    for _ in text { proxy.deleteBackward() }
                }
                proxy.insertText(result.text)
                self.armRevertToRaw(finalText: result.text, rawText: text, aiModel: result.aiModel, polished: result.text != text)
                self.closeVoicePanelAfterCommit(keepRevertState: self.revertToRawState != nil)
            } else {
                let raw = result.rawText ?? (self.voicePopQueue.rawText.isEmpty ? nil : self.voicePopQueue.rawText)
                let model = result.aiModel ?? (self.voicePopQueue.aiModel.isEmpty ? nil : self.voicePopQueue.aiModel)
                self.finishVoiceDelivery(finalText: result.text, rawText: raw, aiModel: model, polished: result.polished)
            }
        }
        if let shared {
            submission = IMECompute().sharedStream(host, "stop", id: shared, onEvent: handleEvent, onTelemetry: handleTelemetry, done: complete)
        } else {
            submission = IMECompute().sendStream(host, text: text, audio: pcm, onEvent: handleEvent, onTelemetry: handleTelemetry, done: complete)
        }
    }

    private func fail(_ reason: String) {
        UINotificationFeedbackGenerator().notificationOccurred(.error)
        invalidateVoiceTimers()
        let clearActions = inlineTracker.cancel(
            currentDocumentID: textDocumentProxy.documentIdentifier,
            matchesOrigin: matchesVoiceOrigin(),
            hasSelection: textDocumentProxy.selectedText?.isEmpty == false
        )
        executeProxyActions(clearActions)
        voicePopQueue.reset()
        textPolishActive = false
        textPolishPreview = ""
        phase = .idle
        showingVoice = true
        feedbackMessage = reason
        render(reason)
    }

    @objc private func openApp() {
        guard hasFullAccess else {
            feedbackMessage = "请先打开「Mypeless Remote」App 并在系统设置中开启完全访问"
            render()
            return
        }
        if needsVoiceArm || !hosts.isEmpty {
            openVoiceArm()
            return
        }
        guard let url = URL(string: "\(Self.hostAppScheme)://confirm-dictation") else { return }
        openExternalURL(url) { [weak self] opened in
            guard let self, !opened, self.visible else { return }
            self.feedbackMessage = "请切换到「Mypeless Remote」App 继续操作"
            self.render()
        }
    }

    private func selectedHostConfig() -> [String: Any]? {
        if let host { return host }
        if let choice, hosts.indices.contains(choice) { return hosts[choice] }
        return hosts.first
    }

    private func openVoiceArm(autoStart: Bool = false, resumeDictation: Bool = true) {
        guard hasFullAccess else {
            feedbackMessage = "请先打开「Mypeless Remote」App 并在系统设置中开启完全访问"
            render()
            return
        }
        let targetConfig = selectedHostConfig()
        var payload: [String: Any] = [
            "mode": HostVoiceBridgeSpec.armRequestMode,
            "autoStart": autoStart,
            "context": fingerprint ?? "",
            "time": Date().timeIntervalSince1970
        ]
        if let device = targetConfig?["deviceID"] as? String { payload["value"] = device }
        if let token = targetConfig?["computeToken"] as? String { payload["target"] = token }
        try? IMEStore.save(payload, account: "request")
        if !autoStart {
            if resumeDictation {
                sharedDefaults.set(Date().timeIntervalSince1970, forKey: pendingAutoVoiceKey)
                sharedDefaults.removeObject(forKey: pendingReopenVoiceDeckKey)
            } else {
                sharedDefaults.set(Date().timeIntervalSince1970, forKey: pendingReopenVoiceDeckKey)
                sharedDefaults.removeObject(forKey: pendingAutoVoiceKey)
            }
        }

        let query = autoStart ? "?start=1" : ""
        guard let url = URL(string: "\(Self.hostAppScheme)://voice-arm\(query)") else { return }
        openExternalURL(url) { [weak self] opened in
            guard let self, self.visible else { return }
            if !opened {
                self.needsVoiceArm = true
                self.feedbackMessage = "请轻点下方按钮，或手动切换到「Mypeless Remote」激活后台语音"
                self.render()
            }
        }
    }

    private func openExternalURL(_ url: URL, completion: ((Bool) -> Void)? = nil) {
        let finish: (Bool) -> Void = { opened in
            if Thread.isMainThread {
                completion?(opened)
            } else {
                DispatchQueue.main.async { completion?(opened) }
            }
        }
        guard hasFullAccess else {
            finish(false)
            return
        }
        openViaResponder(url, completion: finish)
    }

    private func openViaResponder(_ url: URL, completion: @escaping (Bool) -> Void) {
        // Walk the responder chain with strict type checks instead of responds(to:):
        // UIWindowScene (UIScene) sits before UIApplication and implements the same
        // selector openURL:options:completionHandler:, but expects UISceneOpenExternalURLOptions
        // rather than NSDictionary. Passing [:] via unsafeBitCast crashes the keyboard
        // extension with NSInvalidArgumentException and causes iOS to fall back to the
        // system keyboard.
        var responder: UIResponder? = self
        var foundApp: UIApplication?
        var fallbackScene: UIScene?
        while let current = responder {
            if let app = current as? UIApplication {
                foundApp = app
                break
            }
            if fallbackScene == nil, let scene = current as? UIScene {
                fallbackScene = scene
            }
            responder = current.next
        }
        let scene = fallbackScene ?? view.window?.windowScene
        if let app = foundApp {
            app.open(url, options: [:]) { opened in
                if opened {
                    completion(true)
                } else if let scene {
                    scene.open(url, options: nil, completionHandler: completion)
                } else {
                    completion(false)
                }
            }
            return
        }
        if let scene {
            scene.open(url, options: nil, completionHandler: completion)
            return
        }
        if let extensionContext {
            extensionContext.open(url, completionHandler: completion)
            return
        }
        completion(false)
    }

    @objc private func dictate() {
        guard !secure, hasFullAccess, !hosts.isEmpty else { reject(); return }
        if phase == .recording {
            expiry?.invalidate()
            if let sid = hostBridgeSessionID {
                stopHostVoiceRecording(sessionID: sid)
                return
            }
            let pcm = audio, id = sharedID
            sharedID = nil
            closeCapture()
            guard id != nil || !pcm.isEmpty else { fail("未收到声音，请重试"); return }
            if host != nil { submit(pcm: pcm, shared: id); return }
            buffered = pcm
            phase = .processing
            render("等待连接")
            let current = generation
            expiry = Timer.scheduledTimer(withTimeInterval: 30, repeats: false) { [weak self] _ in
                guard let self, self.generation == current, self.buffered != nil else { return }
                self.reject()
                self.fail("连接超时，录音已清除")
            }
            retry?.invalidate()
            refreshRoutes()
            return
        }
        guard phase == .idle, pending == nil else { return }
        setDrawerOpen(false)
        dismissRevertToRaw(syncStrip: false)
        generation += 1
        origin = voiceFingerprint()
        liveText = ""
        textPolishActive = false
        reachedLimit = false
        previewBytes = 0
        triedLocalCaptureInAttempt = false
        beginInlineVoiceSession()
        phase = .opening
        feedbackMessage = nil
        fallback = false
        needsVoiceArm = false
        if host == nil, discovery != nil { render("正在寻找电脑…"); return }
        beginCapture()
    }

    // 4-step 3-tier priority voice capture (zero unnecessary app switches):
    // Priority 1a: Mac WebRTC shared mic (shared-dictate) if already live.
    // Priority 1b: Background host app armed (or responds to 300ms Darwin ping) via AVAudioEngine (0 jump).
    // Priority 2:  Keyboard-direct microphone capture via WKWebView getUserMedia with 3.5s fast watchdog (0 jump).
    // Priority 3:  Jump to mypeless-remote://voice-arm to arm background mic, then auto-return to keyboard.
    private func beginCapture() {
        guard let host else {
            beginHostVoiceOrProbe()
            return
        }
        render("正在连接语音通道…")
        let current = generation
        IMECompute().shared(host, "start", done: { [weak self] result in
            let id = result?["sessionId"] as? String
            guard let self, self.generation == current, self.phase == .opening, self.hasFullAccess else {
                if let id { IMECompute().shared(host, "cancel", id: id) }
                if let self, self.generation == current { self.fail("请检查完全访问权限") }
                return
            }
            guard result?["shared"] as? Bool == true, let id, !id.isEmpty else {
                self.beginHostVoiceOrProbe()
                return
            }
            self.sharedID = id
            self.started = Date()
            self.lastPreview = self.started
            self.lastChunk = self.started
            self.phase = .recording
            self.clock = Timer.scheduledTimer(withTimeInterval: VoiceDeckStreamingSpec.recordingTickInterval, repeats: true) { [weak self] _ in self?.tick() }
            self.triggerSoftVoiceHaptic()
            self.render("共享 · 00:00")
        })
    }

    private func beginHostVoiceOrProbe() {
        let current = generation
        storeQueue.async { [weak self] in
            let armedPayload = IMEStore.load(HostVoiceBridgeSpec.armedAccount)
            let armed = HostVoiceBridgeSpec.isArmed(payload: armedPayload, now: Date().timeIntervalSince1970)
            DispatchQueue.main.async { [weak self] in
                guard let self, self.visible, self.generation == current, self.phase == .opening else { return }
                self.hostVoiceArmed = armed
                self.topStrip.setVoiceArmed(armed && self.hasFullAccess && !self.secure)
                if armed {
                    self.startHostVoiceRecording()
                } else {
                    self.probeBackgroundHostApp(generation: current)
                }
            }
        }
    }

    private func probeBackgroundHostApp(generation current: Int) {
        awaitingHostPing = true
        hostPingTimer?.invalidate()
        render("正在探测后台通道…")
        let pingNotif = HostVoiceBridgeSpec.pingNotification(isBeta: Self.isBetaChannel) as CFString
        CFNotificationCenterPostNotification(
            CFNotificationCenterGetDarwinNotifyCenter(),
            CFNotificationName(pingNotif),
            nil, nil, true
        )
        hostPingTimer = Timer.scheduledTimer(withTimeInterval: HostVoiceBridgeSpec.pingTimeoutSeconds, repeats: false) { [weak self] _ in
            guard let self, self.visible, self.generation == current,
                  self.phase == .opening, self.awaitingHostPing else { return }
            self.awaitingHostPing = false
            self.hostPingTimer = nil
            self.beginLocalCapture()
        }
    }

    private func startHostVoiceRecording() {
        let sid = UUID().uuidString
        let current = generation
        let targetConfig = selectedHostConfig()
        var cmd: [String: Any] = [
            "action": "start",
            "sessionId": sid,
            "context": origin ?? "",
            "time": Date().timeIntervalSince1970
        ]
        if let token = targetConfig?["computeToken"] as? String { cmd["target"] = token }
        if let device = targetConfig?["deviceID"] as? String { cmd["deviceID"] = device }

        hostBridgeSessionID = sid
        lastHostBridgeSeq = -1
        started = Date()
        lastChunk = started
        render("正在启动后台麦…")

        let startNotif = HostVoiceBridgeSpec.startNotification(isBeta: Self.isBetaChannel) as CFString
        storeQueue.async {
            try? IMEStore.save(cmd, account: HostVoiceBridgeSpec.commandAccount)
            CFNotificationCenterPostNotification(
                CFNotificationCenterGetDarwinNotifyCenter(),
                CFNotificationName(startNotif),
                nil, nil, true
            )
        }

        hostStartAckTimer?.invalidate()
        hostStartAckTimer = Timer.scheduledTimer(withTimeInterval: HostVoiceBridgeSpec.startAckTimeoutSeconds, repeats: false) { [weak self] _ in
            guard let self, self.generation == current, self.hostBridgeSessionID == sid, self.phase == .opening else { return }
            self.hostBridgeSessionID = nil
            self.hostVoiceArmed = false
            self.topStrip.setVoiceArmed(false)
            if !self.triedLocalCaptureInAttempt {
                self.beginLocalCapture()
            } else {
                self.promptVoiceArm(autoOpen: true, reason: "后台语音通道已休眠，正在前往主 App 重新激活…")
            }
        }
    }

    private func beginLocalCapture() {
        guard visible, phase == .opening, hasFullAccess else { return }
        triedLocalCaptureInAttempt = true
        hostPingTimer?.invalidate(); hostPingTimer = nil
        awaitingHostPing = false
        localCaptureWatchdog?.invalidate(); localCaptureWatchdog = nil
        audio = Data()
        previewBytes = 0
        render("正在打开麦克风…")
        IMEStore.notifyCapture(true)
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.allowsInlineMediaPlayback = true
        config.mediaTypesRequiringUserActionForPlayback = []
        config.userContentController.add(self, name: "capture")
        let page = WKWebView(frame: CGRect(x: 0, y: 0, width: 1, height: 1), configuration: config)
        page.alpha = 0.01
        page.isUserInteractionEnabled = false
        page.accessibilityElementsHidden = true
        page.navigationDelegate = self
        page.uiDelegate = self
        view.addSubview(page)
        web = page
        page.loadHTMLString(Self.capturePage, baseURL: URL(string: "https://localhost/"))
        started = Date()
        clock?.invalidate()
        clock = Timer.scheduledTimer(withTimeInterval: VoiceDeckStreamingSpec.recordingTickInterval, repeats: true) { [weak self] _ in self?.tick() }
        let current = generation
        localCaptureWatchdog = Timer.scheduledTimer(withTimeInterval: HostVoiceBridgeSpec.localCaptureWatchdogSeconds, repeats: false) { [weak self] _ in
            guard let self, self.visible, self.generation == current, self.phase == .opening, self.web === page else { return }
            self.fallbackToPriority3VoiceArm(reason: "键盘麦克风受限，正在跳转主 App 激活后自动返回…")
        }
    }

    private func fallbackToPriority3VoiceArm(reason: String) {
        promptVoiceArm(autoOpen: true, reason: reason)
    }

    private func degrade(_ reason: String = "键盘录音不可用") {
        if phase == .idle { closeCapture(); return }
        if phase == .opening {
            fallbackToPriority3VoiceArm(reason: "键盘麦克风暂不可用，正在跳转主 App 激活后自动返回…")
            return
        }
        if phase == .recording, !audio.isEmpty, hasFullAccess {
            let saved = audio
            closeCapture()
            audio = saved
            expiry = Timer.scheduledTimer(withTimeInterval: 30, repeats: false) { [weak self] _ in self?.reject() }
            render(host == nil ? "录音中断，点停止后等待连接" : "录音中断，轻点发送已录部分")
            return
        }
        closeCapture()
        fallback = true
        fail(reason)
    }

    @available(iOS 15.0, *)
    func webView(_ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin,
                 initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType,
                 decisionHandler: @escaping (WKPermissionDecision) -> Void) {
        decisionHandler(webView === web && visible && frame.isMainFrame && origin.protocol == "https" && origin.host == "localhost" && hasFullAccess && type == .microphone ? .grant : .deny)
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        if webView === web { degrade() }
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let web, message.webView === web, message.frameInfo.isMainFrame else { return }
        guard hasFullAccess, let chunk = message.body as? [String: Any] else { degrade(); return }
        if let err = chunk["error"] as? String {
            if phase == .opening {
                fallbackToPriority3VoiceArm(reason: "键盘无法直采麦克风，正在跳转主 App 激活后自动返回…")
            } else {
                degrade(err.contains("NotAllowed") ? "麦克风权限被拒，请在设置中允许" : "键盘录音不可用 (\(err))")
            }
            return
        }
        if chunk["ready"] as? Bool == true {
            if phase == .opening { web.evaluateJavaScript("window.begin()") }
            return
        }
        guard phase == .opening || phase == .recording else { return }
        guard let encoded = chunk["pcm"] as? String,
              let bytes = Data(base64Encoded: encoded), !bytes.isEmpty, bytes.count.isMultiple(of: 2),
              let rms = chunk["rms"] as? Double, rms.isFinite else { degrade(); return }
        lastChunk = Date()
        if phase == .opening {
            localCaptureWatchdog?.invalidate(); localCaptureWatchdog = nil
            phase = .recording
            started = lastChunk
            lastPreview = lastChunk
            IMEStore.notifyCapture(true)
            triggerSoftVoiceHaptic()
            render(host == nil ? "缓存中 · 00:00" : "录音中 · 00:00")
        }
        audio.append(bytes.prefix(60 * 32000 - audio.count))
        updateWave(rms)
        if audio.count >= 60 * 32000 { stopAtLimit() }
    }

    private func stopHostVoiceRecording(sessionID: String) {
        clock?.invalidate(); clock = nil
        hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
        phase = .processing
        voicePopQueue.enterTranscribing(rawText: nil, now: ProcessInfo.processInfo.systemUptime)
        driveVoicePopStep(forceInlineSync: true)
        render()

        let cmd: [String: Any] = [
            "action": "stop",
            "sessionId": sessionID,
            "time": Date().timeIntervalSince1970
        ]
        let stopNotif = HostVoiceBridgeSpec.stopNotification(isBeta: Self.isBetaChannel) as CFString
        storeQueue.async {
            try? IMEStore.save(cmd, account: HostVoiceBridgeSpec.commandAccount)
            CFNotificationCenterPostNotification(
                CFNotificationCenterGetDarwinNotifyCenter(),
                CFNotificationName(stopNotif),
                nil, nil, true
            )
        }

        let current = generation
        hostProcessingTimeout?.invalidate()
        hostProcessingTimeout = Timer.scheduledTimer(withTimeInterval: 45, repeats: false) { [weak self] _ in
            guard let self, self.generation == current, self.hostBridgeSessionID == sessionID, self.phase == .processing else { return }
            self.hostBridgeSessionID = nil
            self.fail("转写超时，请检查电脑连接")
        }
    }

    private func promptVoiceArm(autoOpen: Bool, reason: String?) {
        closeCapture()
        phase = .idle
        needsVoiceArm = true
        showingVoice = true
        feedbackMessage = reason
        render(reason)
        if autoOpen {
            openVoiceArm(autoStart: false)
        }
    }

    @objc private func handleHostVoiceStateNotification() {
        guard visible, !secure, hasFullAccess else { return }
        if fetchingHostVoiceState {
            hostVoiceStateQueued = true
            return
        }
        let currentAppear = appearGeneration
        fetchingHostVoiceState = true
        hostVoiceStateQueued = false
        storeQueue.async { [weak self] in
            let armedPayload = IMEStore.load(HostVoiceBridgeSpec.armedAccount)
            let statePayload = IMEStore.load(HostVoiceBridgeSpec.stateAccount)
            let armed = HostVoiceBridgeSpec.isArmed(payload: armedPayload, now: Date().timeIntervalSince1970)
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.fetchingHostVoiceState = false
                let retryAgain = self.hostVoiceStateQueued
                self.hostVoiceStateQueued = false
                guard self.visible, self.appearGeneration == currentAppear else { return }
                self.applyHostVoiceUpdate(armed: armed, state: statePayload)
                if retryAgain {
                    self.handleHostVoiceStateNotification()
                }
            }
        }
    }

    private func applyHostVoiceUpdate(armed: Bool, state: [String: Any]?) {
        if hostVoiceArmed != armed {
            hostVoiceArmed = armed
            topStrip.setVoiceArmed(armed && hasFullAccess && !secure)
            if armed && phase == .idle {
                if needsVoiceArm {
                    needsVoiceArm = false
                    feedbackMessage = nil
                    if consumeFreshPendingAutoVoice() && !secure && hasFullAccess && !hosts.isEmpty && pending == nil {
                        dictate()
                        return
                    }
                }
                if showingVoice {
                    render()
                }
            }
        }
        // Priority 1b pong arrived within 300ms ping window -> start background host recording immediately (0 jump)!
        if armed && awaitingHostPing && phase == .opening {
            awaitingHostPing = false
            hostPingTimer?.invalidate(); hostPingTimer = nil
            startHostVoiceRecording()
            return
        }
        guard let sid = hostBridgeSessionID, let state else { return }
        let stateSid = state["sessionId"] as? String ?? ""
        let statePhase = state["phase"] as? String ?? ""
        if statePhase == "disarmed" {
            hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
            hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
            clock?.invalidate(); clock = nil
            hostBridgeSessionID = nil
            hostVoiceArmed = false
            topStrip.setVoiceArmed(false)
            if phase == .opening && !triedLocalCaptureInAttempt {
                beginLocalCapture()
                return
            }
            promptVoiceArm(autoOpen: false, reason: "后台语音通道已停止，轻点重新激活")
            return
        }
        guard stateSid == sid else { return }
        let seq = state["seq"] as? Int ?? 0
        guard seq >= lastHostBridgeSeq else { return }
        lastHostBridgeSeq = seq

        let telemetryPatch = IMEStreamTelemetry.parse(from: state)
        if !telemetryPatch.isEmpty {
            liveTelemetryPatch.merge(telemetryPatch)
        }

        let text = state["text"] as? String ?? ""
        let rawText = (state["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
        let aiModel = (state["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 }
        let polished = state["polished"] as? Bool ?? false
        let rms = state["rms"] as? Double ?? 0
        let err = state["error"] as? String ?? ""
        let now = ProcessInfo.processInfo.systemUptime

        switch statePhase {
        case "recording":
            hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
            lastChunk = Date()
            if phase == .opening {
                phase = .recording
                started = lastChunk
                clock?.invalidate()
                clock = Timer.scheduledTimer(withTimeInterval: VoiceDeckStreamingSpec.recordingTickInterval, repeats: true) { [weak self] _ in self?.tick() }
                triggerSoftVoiceHaptic()
                render("后台麦 · 00:00")
            }
            if phase == .recording {
                updateWave(rms)
                if !text.isEmpty {
                    applyTranscript(text, final: false)
                }
            }
        case "transcribing", "processing":
            hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
            clock?.invalidate(); clock = nil
            phase = .processing
            voicePopQueue.enterTranscribing(rawText: rawText ?? (text.isEmpty ? nil : text), now: now)
            driveVoicePopStep(forceInlineSync: true)
            render()
        case "polishing":
            hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
            clock?.invalidate(); clock = nil
            phase = .processing
            if let rawText, !rawText.isEmpty, rawText != voicePopQueue.rawText {
                voicePopQueue.enterTranscribing(rawText: rawText, now: now)
            }
            voicePopQueue.enterPolishing(aiModel: aiModel, now: now)
            if !text.isEmpty, text != rawText {
                voicePopQueue.updatePolishedDraft(text, now: now)
            }
            driveVoicePopStep(forceInlineSync: true)
            render()
        case "done":
            hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
            hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
            clock?.invalidate(); clock = nil
            hostBridgeSessionID = nil
            phase = .idle
            guard hostBridgeDeliveredSessionID != sid else { return }
            hostBridgeDeliveredSessionID = sid
            if !text.isEmpty {
                let resolvedRaw = rawText ?? (voicePopQueue.rawText.isEmpty ? nil : voicePopQueue.rawText)
                let resolvedModel = aiModel ?? (voicePopQueue.aiModel.isEmpty ? nil : voicePopQueue.aiModel)
                applyTranscript(text, final: true, rawText: resolvedRaw, aiModel: resolvedModel, polished: polished)
            } else {
                fail("未识别到语音内容")
            }
        case "error":
            hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
            hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
            clock?.invalidate(); clock = nil
            hostBridgeSessionID = nil
            if err == "not_armed" || err == "disarmed" {
                hostVoiceArmed = false
                topStrip.setVoiceArmed(false)
                if phase == .opening && !triedLocalCaptureInAttempt {
                    beginLocalCapture()
                    return
                }
                promptVoiceArm(autoOpen: false, reason: "后台语音通道已休眠，轻点激活后即可免跳转使用")
            } else {
                fail(err.isEmpty ? "语音处理失败，请重试" : err)
            }
        case "cancelled":
            hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
            hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
            clock?.invalidate(); clock = nil
            hostBridgeSessionID = nil
            if phase != .idle {
                phase = .idle
                render()
            }
        default:
            break
        }
    }

    private func tick() {
        let elapsed = Int(Date().timeIntervalSince(started))
        if !hasFullAccess { reject(); closeCapture(); return }
        guard phase == .recording || phase == .opening else { return }
        if phase == .opening {
            if web == nil && elapsed >= 10 {
                promptVoiceArm(autoOpen: false, reason: "连接语音通道超时，请重新激活后台语音")
            }
        } else if sharedID != nil && Date().timeIntervalSince(lastChunk) > 9 {
            dictate()
        } else if hostBridgeSessionID != nil && Date().timeIntervalSince(lastChunk) > 10 {
            hostVoiceArmed = false
            topStrip.setVoiceArmed(false)
            promptVoiceArm(autoOpen: false, reason: "后台语音流已中断，轻点重新激活")
        } else if web != nil && Date().timeIntervalSince(lastChunk) > 6 {
            degrade("录音流中断")
        } else if elapsed >= 60 { stopAtLimit() }
        else {
            if sharedID != nil || web != nil {
                requestPreview()
            }
            let prefix = sharedID != nil ? "共享 · " : hostBridgeSessionID != nil ? "后台麦 · " : (host == nil ? "缓存中 · " : "录音中 · ")
            let clockText = prefix + String(format: "%02d:%02d", elapsed / 60, elapsed % 60)
            let label = (host ?? choice.map { hosts[$0] })?["hostName"] as? String
            topStrip.updateVoiceBar(
                dotColor: Palette.coral,
                status: clockText,
                statusColor: Palette.primary,
                hostTitle: label ?? "电脑",
                showHostButton: false,
                showSkipPolish: false,
                showSparkLead: false
            )
            voiceDeck.updateRecordingTimer(elapsedSeconds: elapsed)
        }
    }

    private func stopAtLimit() {
        reachedLimit = true
        dictate()
        if phase == .processing {
            render(buffered == nil ? "已达 60 秒 · 转写中" : "已达 60 秒 · 等待连接")
        }
    }

    private func closeCapture() {
        clock?.invalidate(); clock = nil
        hostPingTimer?.invalidate(); hostPingTimer = nil
        awaitingHostPing = false
        localCaptureWatchdog?.invalidate(); localCaptureWatchdog = nil
        hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
        hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
        if let sharedID, let host { IMECompute().shared(host, "cancel", id: sharedID) }
        sharedID = nil
        if let sid = hostBridgeSessionID {
            hostBridgeSessionID = nil
            let cmd: [String: Any] = [
                "action": "cancel",
                "sessionId": sid,
                "time": Date().timeIntervalSince1970
            ]
            let cancelNotif = HostVoiceBridgeSpec.cancelNotification(isBeta: Self.isBetaChannel) as CFString
            storeQueue.async {
                try? IMEStore.save(cmd, account: HostVoiceBridgeSpec.commandAccount)
                CFNotificationCenterPostNotification(
                    CFNotificationCenterGetDarwinNotifyCenter(),
                    CFNotificationName(cancelNotif),
                    nil, nil, true
                )
            }
        }
        previewTask?.cancel(); previewTask = nil
        let wasCapturing = web != nil
        web?.configuration.userContentController.removeScriptMessageHandler(forName: "capture")
        web?.evaluateJavaScript("window.finish?.()")
        web?.stopLoading()
        web?.removeFromSuperview()
        web = nil
        if wasCapturing { IMEStore.notifyCapture(false) }
        audio = Data()
    }

    private func updateWave(_ rms: Double) {
        voiceDeck.feedRMS(rms)
    }

    // No external resources. WebKit may deny capture even with Full Access; the 3.5s watchdog
    // and error bridge seamlessly fall through to Priority 3 host-app arm + auto-return.
    private static let capturePage = """
    <!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'">
    <script>
    const post = value => window.webkit.messageHandlers.capture.postMessage(value);
    let stream, ctx, source, node, sink, ended = false;
    window.finish = () => {
      ended = true;
      source?.disconnect();
      node?.disconnect();
      sink?.disconnect();
      stream?.getTracks().forEach(t => t.stop());
      ctx?.close();
      window.__audioRefs = null;
    };
    window.onpagehide = finish;
    const fail = e => { if (!ended) { finish(); post({error: String(e?.name || e?.message || e || 'unknown')}); } };
    window.onerror = (_, __, ___, ____, e) => fail(e || 'script');
    (async () => {
      if (!navigator.mediaDevices?.getUserMedia) return fail('no-mediaDevices');
      stream = await navigator.mediaDevices.getUserMedia({audio:true});
      if (ended) return finish();
      stream.getAudioTracks()[0].onended = () => fail('ended');
      const AC = window.AudioContext || window.webkitAudioContext;
      ctx = new AC();
      const resume = () => {
        if (!ended && (ctx.state === 'suspended' || ctx.state === 'interrupted')) ctx.resume().catch(fail);
      };
      ctx.onstatechange = resume;
      stream.getAudioTracks()[0].onunmute = resume;
      document.onvisibilitychange = () => { if (!document.hidden) resume(); };
      const srcRate = ctx.sampleRate || 48000;
      const ratio = srcRate / 16000;
      source = ctx.createMediaStreamSource(stream);
      node = ctx.createScriptProcessor(2048, 1, 1);
      sink = ctx.createGain();
      sink.gain.value = 0;
      window.__audioRefs = { stream, ctx, source, node, sink };
      let offset = 0, retaining = false;
      let armed = false;
      window.begin = () => { armed = true; };
      post({ready: true});
      node.onaudioprocess = e => {
        if (ended) return;
        if (!retaining) { retaining = armed; return; }
        const input = e.inputBuffer.getChannelData(0);
        const outLen = Math.ceil((input.length - offset) / ratio);
        const pcm = new DataView(new ArrayBuffer(outLen * 2));
        let power = 0;
        for (let i = 0; i < outLen; i++) {
          const pos = offset + i * ratio;
          const idx = Math.floor(pos);
          const frac = pos - idx;
          const a = input[idx] || 0;
          const b = input[Math.min(idx + 1, input.length - 1)] ?? a;
          const s = a + (b - a) * frac;
          power += s * s;
          pcm.setInt16(i * 2, Math.max(-32768, Math.min(32767, Math.round(s * 32768))), true);
        }
        offset = Math.max(0, offset + outLen * ratio - input.length);
        const u8 = new Uint8Array(pcm.buffer);
        let bin = '';
        for (let i = 0; i < u8.length; i += 0x8000) bin += String.fromCharCode(...u8.subarray(i, i + 0x8000));
        post({pcm: btoa(bin), rms: Math.sqrt(power / outLen)});
      };
      source.connect(node);
      node.connect(sink);
      sink.connect(ctx.destination);
      await ctx.resume();
    })().catch(fail);
    </script>
    """
}

private extension Notification.Name {
    static let imeReady = Notification.Name("mypeless.ime.result")
    static let imeHostVoiceState = Notification.Name("mypeless.ime.voice.state")
    static let imeSyncedClipboardUpdated = Notification.Name("mypeless.ime.clipboard.updated")
}
