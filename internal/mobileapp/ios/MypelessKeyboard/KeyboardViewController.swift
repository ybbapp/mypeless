import CryptoKit
import UIKit
import WebKit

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

// Outer narrow-edge snapper wrapping the keyboard grid without stealing taps from
// topStrip (candidate bar), one-handed rail buttons, or lower Home Indicator gestures.
private final class KeyboardBodyContainerView: UIView {
    weak var edgeSnapGrid: KeyboardGrid?
    weak var topStripView: UIView?

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard !isHidden, alpha > 0.01, isUserInteractionEnabled else { return nil }
        if let hit = super.hitTest(point, with: event), hit !== self {
            return hit
        }
        guard let grid = edgeSnapGrid, !grid.isHidden, grid.alpha > 0.01 else { return nil }
        let ptInGrid = convert(point, to: grid)
        if ptInGrid.y < 0, let topStrip = topStripView, !topStrip.isHidden, topStrip.alpha > 0.01 {
            let ptInStrip = convert(point, to: topStrip)
            if topStrip.hitTest(ptInStrip, with: event) != nil {
                return nil
            }
        }
        return grid.edgeSnapHitTest(ptInGrid, allowTop: true)
    }
}

final class KeyboardViewController: UIInputViewController, WKScriptMessageHandler, WKNavigationDelegate, WKUIDelegate {
    private enum Phase { case idle, opening, recording, processing }
    private var phase = Phase.idle
    private var host: [String: Any]?
    private var hosts = [[String: Any]]()
    private var routes = [IMEEndpoint]()
    private var choice: Int?
    private var pinnedChoiceID: String?
    private var activeHostID: String?
    private var hostSelectionMode = "followHost"
    private struct WarmRouteCache {
        var host: [String: Any]?
        var hosts: [[String: Any]]
        var routes: [IMEEndpoint]
        var choice: Int?
        var pinnedChoiceID: String?
        var activeHostID: String?
        var hostSelectionMode: String
        var configRevision: Int
        var verifiedAt: TimeInterval
    }
    private static let routeFreshnessWindowSeconds: TimeInterval = 30.0
    private static let persistedProcessingMaxAgeSeconds: TimeInterval = 90.0
    private static var warmRouteCache: WarmRouteCache?
    private static var suspendedComposing: PinyinSession.SuspendedComposingRecord?
    private let persistedProcessingTaskKey = "mypeless.ime.activeProcessingTask"
    private let persistedRouteSnapshotKey = "mypeless.ime.routeSnapshot.v1"
    private let suspendedComposingKey = "mypeless.ime.suspendedComposing.v1"

    private var hostProxyState: HostVoiceBridgeSpec.HostProxyStateSnapshot?
    private var lastConfigRevision = -1
    private var lastVerifiedRoutesAt: TimeInterval = 0
    private var lastVerifiedConfigRevision = -1
    private var forceNextRouteRefresh = false
    private var pendingTextPolishSource: String?
    private var pendingTextPolishRawText: String?
    private var pendingTextPolishStyle: PolishStyle = .natural
    private var processingStartedAt: TimeInterval = 0
    private var proxyRequestID: String?
    private var proxyAudioPath: String?
    private var proxyPingTimer: Timer?
    private var proxyAcked = false
    private var proxyFallback: (() -> Void)?
    private var proxyOnEvent: ((IMEStreamEvent) -> Void)?
    private var proxyOnDone: ((IMEStreamResult?) -> Void)?
    private var lastProxySeq = -1
    private var proxyLastDraft = ""
    private var route: IMEEndpoint? {
        let ranked = IMEEndpoint.rankEndpoints(routes, pinnedID: pinnedChoiceID, activeHostID: activeHostID)
        if let choice, let pinned = ranked.first(where: { $0.index == choice }) {
            return pinned
        }
        return ranked.first
    }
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
    private var voiceTapAtUptime: TimeInterval = 0
    private var voiceLiveLogged = false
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
    private var polishNoticeTimer: Timer?

    // Unified v3 UI structure
    private let topStrip = TopStripView()
    private let body = KeyboardBodyContainerView()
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
    private let aiPredict = AIPredictController()
    private var aiProxyRequestID: String?
    private var aiProxyCompletion: ((String?) -> Void)?
    private var aiProxyTimer: Timer?
    private let storeQueue = DispatchQueue(label: "mypeless.ime.store", qos: .utility, target: .global(qos: .utility))
    private let lexiconQueue = DispatchQueue(label: "mypeless.ime.lexicon", qos: .utility, target: .global(qos: .utility))
    private let userLexicon = UserLexiconBox()
    private let syncedClipboard = SyncedClipboardBox()
    private let lightFeedback = UIImpactFeedbackGenerator(style: .light)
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
    private var lastMarkedCursorUTF16 = -1
    private var queued = [PinyinSession.Event]()
    private var showingVoice = false
    private var drawerOpen = false
    private var candidateExpanded = false
    private var expandedFetched = false
    private var lastLimitHit = false
    private var feedbackMessage: String?
    private var cachedPolishHasContext: Bool?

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

    // Adjustable 4-tier keyboard height preset, clipboard preview & AI candidate (fast local mirror cache; synced async from Keychain)
    private var heightPreset: KeyboardHeightPreset = .defaultPreset
    private var pendingHeightSync = false
    private var clipboardPreviewPref = false
    private var aiCandidateEnabledPref = true
    private let cachedHeightPresetKey = "mypeless.ime.cached.keyboardHeight"
    private let cachedClipboardPreviewKey = "mypeless.ime.cached.clipboardPreview"
    private let cachedAICandidateKey = "mypeless.ime.cached.aiCandidateEnabled"

    // Layout constraints
    private struct LayoutSignature: Equatable {
        let compact: Bool
        let secure: Bool
        let heightPreset: KeyboardHeightPreset
        let bodySize: CGSize

        func matchesGeometry(of other: LayoutSignature) -> Bool {
            compact == other.compact &&
                abs(bodySize.width - other.bodySize.width) <= 0.5 &&
                abs(bodySize.height - other.bodySize.height) <= 0.5
        }

        func matchesHeightInputs(of other: LayoutSignature) -> Bool {
            compact == other.compact &&
                secure == other.secure &&
                heightPreset == other.heightPreset
        }
    }
    private var lastLayoutSignature: LayoutSignature?
    private var keyboardHeight: NSLayoutConstraint!
    private var topStripTop: NSLayoutConstraint!
    private var topStripHeight: NSLayoutConstraint!

    override func loadView() {
        let preset = loadCachedHeightPreset()
        heightPreset = preset
        let screenBounds = UIScreen.main.bounds
        let isCompact = screenBounds.width > screenBounds.height && screenBounds.height < 500
        let initialMetrics = preset.metrics(isCompactHeight: isCompact, isSecure: false)
        let initialFrame = CGRect(
            x: 0,
            y: 0,
            width: max(320, screenBounds.width),
            height: initialMetrics.totalHeight
        )
        let kv = KeyboardInputView(frame: initialFrame, inputViewStyle: .keyboard)
        kv.preferredHeight = initialMetrics.totalHeight
        inputView = kv
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.isMultipleTouchEnabled = true
        view.isExclusiveTouch = false
        body.isMultipleTouchEnabled = true
        body.isExclusiveTouch = false
        view.backgroundColor = .clear
        view.isOpaque = false
        body.backgroundColor = .clear
        body.isOpaque = false
        body.clipsToBounds = false
        body.edgeSnapGrid = grid
        body.topStripView = topStrip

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
        UIView.performWithoutAnimation {
            if let kv = inputView as? KeyboardInputView {
                kv.preferredHeight = initialMetrics.totalHeight
            }
            keyboardHeight.isActive = true
        }

        grid.controller = self
        grid.popupOverlay = popupOverlay
        grid.send = { [weak self] event in
            self?.handleCancelTextPolish()
            self?.handle(event)
        }
        grid.onCharacterTyped = { [weak self] in
            self?.handleCancelTextPolish()
            self?.dismissClipboardOnTyping()
            self?.dismissRevertToRaw()
        }
        grid.onDoubleSpacePeriod = { [weak self] in self?.insertDoubleSpacePeriod() }
        grid.onTrackpadChanged = { [weak self] active in self?.handleTrackpadChanged(active) }
        grid.onMoveCursor = { [weak self] dir in self?.moveCursor(by: dir) ?? false }

        topStrip.onCancelTextPolish = { [weak self] in self?.handleCancelTextPolish() }
        topStrip.onToggleDrawer = { [weak self] in self?.toggleDrawer() }
        topStrip.onToggleDrawerHosts = { [weak self] in self?.toggleDrawerHostsPage() }
        topStrip.onOpenSettings = { [weak self] in self?.openSettingsPage() }
        topStrip.onStartVoice = { [weak self] in self?.startVoice() }
        topStrip.onPolish = { [weak self] in self?.polish() }
        topStrip.onPolishWithStyle = { [weak self] style in self?.polish(style: style) }
        topStrip.onRepolishWithStyle = { [weak self] style in self?.repolishFromRevert(style: style) }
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
        topStrip.candidateBar.onPreeditCursorTap = { [weak self] displayOffset in
            self?.handlePreeditCursorTap(displayOffset)
        }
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
        }, HostVoiceBridgeSpec.stateNotification(bundleID: Bundle.main.bundleIdentifier) as CFString, nil, .deliverImmediately)
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeSyncedClipboardUpdated, object: nil) }
        }, SyncedClipboardStore.updatedNotification, nil, .deliverImmediately)
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeConfigUpdated, object: nil) }
        }, IMEStore.configUpdatedNotification, nil, .deliverImmediately)
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeProxyResponse, object: nil) }
        }, HostVoiceBridgeSpec.proxyResponseNotification(bundleID: Bundle.main.bundleIdentifier) as CFString, nil, .deliverImmediately)
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeProxyStateUpdated, object: nil) }
        }, HostVoiceBridgeSpec.proxyStateUpdatedNotification(bundleID: Bundle.main.bundleIdentifier) as CFString, nil, .deliverImmediately)
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeBasePacksUpdated, object: nil) }
        }, IMEPackStore.basePacksUpdatedNotification, nil, .deliverImmediately)
        NotificationCenter.default.addObserver(self, selector: #selector(receive), name: .imeReady, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleHostVoiceStateNotification), name: .imeHostVoiceState, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleSyncedClipboardUpdated), name: .imeSyncedClipboardUpdated, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleConfigUpdatedNotification), name: .imeConfigUpdated, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleProxyResponseNotification), name: .imeProxyResponse, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleProxyStateUpdatedNotification), name: .imeProxyStateUpdated, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleBasePacksUpdatedNotification), name: .imeBasePacksUpdated, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleHostDidEnterBackground), name: .NSExtensionHostDidEnterBackground, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleHostWillResignActive), name: .NSExtensionHostWillResignActive, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(handleHostDidBecomeActive), name: .NSExtensionHostDidBecomeActive, object: nil)
        lightFeedback.prepare()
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
        let hasLiveProcessing = phase == .processing && hasFullAccess && !secure &&
            (proxyRequestID != nil || hostBridgeSessionID != nil || submission != nil)
        topStrip.polishingMotionSuspended = false
        showingVoice = hasLiveProcessing && !textPolishActive
        drawerOpen = false
        candidateExpanded = false
        expandedFetched = false
        feedbackMessage = nil
        initialClipboardProbeArmed = false
        pendingHeightSync = false

        heightPreset = loadCachedHeightPreset()
        clipboardPreviewPref = loadCachedClipboardPreview()
        aiCandidateEnabledPref = loadCachedAICandidateEnabled()
        oneHandedMode = OneHandedMode(rawValue: sharedDefaults.integer(forKey: oneHandedDefaultsKey)) ?? .off

        grid.prepareHaptics()
        lightFeedback.prepare()
        let resumedComposing = !hasLiveProcessing && restoreSuspendedComposingIfValid(clearZombieOnMismatch: true)
        if !resumedComposing {
            resetTyping(newField: true)
            grid.reset(preferredLayout: fieldProfile.preferredLayout)
            // Shield initial slide-up transition from spurious host selectionDidChange wiping first keystroke.
            selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.12
            syncContextAssociation(allowDuringSelfEdit: true)
        } else {
            grid.reset(preferredLayout: fieldProfile.preferredLayout)
            grid.show(session)
        }
        // Preserve in-process warm route cache across keyboard dismiss/reappear to avoid amnesia re-probes.
        if !hasFullAccess {
            Self.warmRouteCache = nil
            hostProxyState = nil
            sharedDefaults.removeObject(forKey: persistedRouteSnapshotKey)
            host = nil
            routes = []
            hosts = []
            choice = nil
            pinnedChoiceID = nil
            lastVerifiedRoutesAt = 0
            lastVerifiedConfigRevision = -1
            forceNextRouteRefresh = false
            clearPersistedProcessingTask()
        } else {
            if hosts.isEmpty, let cache = Self.warmRouteCache {
                hosts = cache.hosts
                routes = cache.routes
                choice = cache.choice
                pinnedChoiceID = cache.pinnedChoiceID
                activeHostID = cache.activeHostID
                hostSelectionMode = cache.hostSelectionMode
                lastConfigRevision = cache.configRevision
                lastVerifiedRoutesAt = cache.verifiedAt
                lastVerifiedConfigRevision = cache.configRevision
                host = cache.host ?? route?.config
            } else if host == nil, let cached = route?.config {
                host = cached
            }
        }

        if hasLiveProcessing {
            resumePreservedProcessingIfNeeded()
        } else if phase == .idle {
            restorePersistedProcessingTaskIfNeeded()
        }

        UIView.performWithoutAnimation {
            updateHeights()
        }
        render()
        if view.bounds.width > 0 {
            UIView.performWithoutAnimation {
                view.layoutIfNeeded()
                layoutOneHanded()
                grid.layoutIfNeeded()
            }
        }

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
        verifyAndRecoverGeometry()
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
        // Full 44 MiB base pack downloads are owned by the Host App to avoid Jetsam OOM in .appex.
        // The extension only performs zero-network refreshPacks() to mmap already-committed packs.
    }

    override func viewWillDisappear(_ animated: Bool) {
        visible = false
        topStrip.polishingMotionSuspended = true
        polishNoticeTimer?.invalidate()
        polishNoticeTimer = nil
        appearGeneration += 1
        topStrip.dismissPolishStylePicker()
        if session.composing && !secure && !showingVoice && session.enabled {
            saveSuspendedComposingSnapshot()
            resetTyping(newField: true, clearProxyMarkedText: false)
        } else {
            clearSuspendedComposingSnapshot()
            resetTyping()
        }
        grid.suspend()
        candidateGrid.stopDeleting()
        popupOverlay.dismissAll()
        discovery?.cancel(); discovery = nil
        packRefreshTask?.cancel(); packRefreshTask = nil
        domainSyncTask?.cancel(); domainSyncTask = nil
        domainSyncHostKey = nil
        aiPredict.cancel()
        cancelAIProxyRequest()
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
        proxyPingTimer?.invalidate(); proxyPingTimer = nil
        invalidateVoiceTimers()
        drawerOpen = false
        candidateExpanded = false

        // Keep in-flight processing tasks (especially HostVoiceBridge / WebRTC compute proxy)
        // alive across keyboard dismissals so results are never dropped. Recording/opening is
        // still cancelled strictly for microphone privacy.
        let preserveProcessing = phase == .processing && hasFullAccess && !secure &&
            (proxyRequestID != nil || hostBridgeSessionID != nil || submission != nil)
        if preserveProcessing {
            clearMarkedTextBeforeDisappear()
            persistActiveProcessingTaskIfNeeded()
            closeCapture(cancelHostSession: false)
        } else {
            generation += 1
            submission?.cancel(); submission = nil
            voicePopQueue.reset()
            inlineTracker.reset()
            dismissRevertToRaw(syncStrip: false)
            buffered = nil
            pending = nil
            pendingMeta = nil
            textPolishActive = false
            textPolishPreview = ""
            pendingTextPolishSource = nil
            pendingTextPolishRawText = nil
            pendingTextPolishStyle = .natural
            processingStartedAt = 0
            liveTelemetryPatch = IMEStreamTelemetry()
            closeCapture(cancelHostSession: true)
            cancelActiveProxyRequest()
            clearPersistedProcessingTask()
            phase = .idle
            needsVoiceArm = false
            liveText = ""
        }
        // Keep cached host/routes/hosts/choice warm across dismissals; only cancel in-flight probes above.
        lastProbedClipCount = nil
        autofillDismissedInDocument = false
        clearSyncedClipboardDisplay()
        clearClipboardDisplay()
        flushUserLexiconAsync()
        super.viewWillDisappear(animated)
    }

    override func didReceiveMemoryWarning() {
        super.didReceiveMemoryWarning()
        if candidateExpanded {
            setCandidateExpanded(false, animated: false)
        }
        candidateGrid.update(candidates: [], composing: false, preserveOffset: false)
        topStrip.englishSuggestions.cancel()
        cachedClipPreviewText = nil
        cachedExtractedLink = nil
        cachedPolishHasContext = nil
        expansionTask?.cancel()
        expansionTask = nil
        expandedFetched = false
        Task.detached(priority: .utility) { [worker] in
            await worker.clearTransientCache()
        }
    }

    @objc private func handleHostDidEnterBackground() {
        topStrip.polishingMotionSuspended = true
        aiPredict.handleBackgroundOrSecure()
        cancelAIProxyRequest()
        flushUserLexiconAsync()
    }

    @objc private func handleBasePacksUpdatedNotification() {
        guard visible else { return }
        let shared = hasFullAccess
        packRefreshTask?.cancel()
        packRefreshTask = Task.detached(priority: .utility) { [packLoader, worker] in
            await packLoader.refreshPacks(shared: shared, into: worker)
        }
    }

    @objc private func handleHostWillResignActive() {
        if session.composing && !secure && !showingVoice && session.enabled {
            saveSuspendedComposingSnapshot()
        }
        flushUserLexiconAsync()
    }

    @objc private func handleHostDidBecomeActive() {
        guard visible else { return }
        topStrip.polishingMotionSuspended = polishNoticeTimer != nil
        selfEditUntil = max(selfEditUntil, ProcessInfo.processInfo.systemUptime + 0.35)
        if !session.composing && !secure && !showingVoice && phase == .idle {
            _ = restoreSuspendedComposingIfValid(clearZombieOnMismatch: true)
        } else if session.composing && markedTextActive && !secure && !showingVoice && session.enabled {
            syncMarkedText(force: true)
            if session.candidates.isEmpty && decoding == nil {
                decode(limit: candidateExpanded ? 100 : 64, isExpansion: false)
            }
            topStrip.candidateBar.show(
                session,
                limit: lastLimitHit,
                expanded: candidateExpanded,
                showInlinePreedit: shouldShowInlinePreedit
            )
            syncTopStripMode()
        }
        verifyAndRecoverGeometry()
    }

    private func verifyAndRecoverGeometry() {
        guard visible, isViewLoaded else { return }
        let bodyZero = body.bounds.width <= 0.5 || body.bounds.height <= 0.5
        let sigZero = (lastLayoutSignature?.bodySize.width ?? 0) <= 0.5 || (lastLayoutSignature?.bodySize.height ?? 0) <= 0.5
        let gridEmpty = grid.frame.isEmpty
        let gridUnexpectedlyHidden = !showingVoice && !drawerOpen && !candidateExpanded && grid.isHidden
        guard bodyZero || sigZero || gridEmpty || gridUnexpectedlyHidden else { return }
        lastLayoutSignature = nil
        if gridUnexpectedlyHidden {
            grid.isHidden = false
        }
        UIView.performWithoutAnimation {
            updateHeights()
            layoutKeyboard()
            view.layoutIfNeeded()
            layoutOneHanded()
            grid.setNeedsLayout()
            topStrip.reconcileVisibility()
        }
    }

    private func saveSuspendedComposingSnapshot() {
        guard session.composing, !secure, !showingVoice, session.enabled else { return }
        let effectiveMarked = lastMarkedText.isEmpty ? session.preedit : lastMarkedText
        guard let snapshot = session.makeComposingSnapshot(lastMarkedText: effectiveMarked) else { return }
        let record = PinyinSession.SuspendedComposingRecord(
            documentID: textDocumentProxy.documentIdentifier.uuidString,
            snapshot: snapshot,
            savedAt: Date().timeIntervalSince1970
        )
        Self.suspendedComposing = record
        if let data = try? JSONEncoder().encode(record) {
            sharedDefaults.set(data, forKey: suspendedComposingKey)
        }
    }

    private func loadSuspendedComposingSnapshot() -> PinyinSession.SuspendedComposingRecord? {
        if let mem = Self.suspendedComposing {
            return mem
        }
        if let data = sharedDefaults.data(forKey: suspendedComposingKey),
           let decoded = try? JSONDecoder().decode(PinyinSession.SuspendedComposingRecord.self, from: data) {
            return decoded
        }
        return nil
    }

    private func clearSuspendedComposingSnapshot() {
        Self.suspendedComposing = nil
        sharedDefaults.removeObject(forKey: suspendedComposingKey)
    }

    private func restoreSuspendedComposingIfValid(clearZombieOnMismatch: Bool) -> Bool {
        guard let record = loadSuspendedComposingSnapshot() else { return false }
        clearSuspendedComposingSnapshot()
        guard !secure, !showingVoice, phase == .idle else {
            return false
        }
        let proxy = textDocumentProxy
        let before = proxy.documentContextBeforeInput ?? ""
        let after = proxy.documentContextAfterInput ?? ""
        let hasSelection = proxy.selectedText?.isEmpty == false
        let now = Date().timeIntervalSince1970
        guard let split = record.matchedCursor(
            currentDocumentID: proxy.documentIdentifier.uuidString,
            beforeInput: before,
            afterInput: after,
            hasSelection: hasSelection,
            now: now
        ) else {
            if clearZombieOnMismatch {
                proxy.unmarkText()
            }
            return false
        }
        cancelTyping()
        session.setSecure(false)
        applyFieldProfile(forceReset: false)
        guard session.restore(from: record.snapshot) else {
            if clearZombieOnMismatch {
                proxy.unmarkText()
            }
            return false
        }
        if record.snapshot.lastMarkedText == session.preedit {
            let targetCursor = session.rawOffset(forFullDisplayOffset: split)
            _ = session.setCursor(targetCursor)
        }
        rememberDocument()
        markedTextActive = true
        lastMarkedText = record.snapshot.lastMarkedText
        lastMarkedCursorUTF16 = (String(lastMarkedText.prefix(split)) as NSString).length
        selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
        syncMarkedText(force: true)
        topStrip.setVoiceEnabled(true)
        topStrip.candidateBar.show(
            session,
            limit: false,
            expanded: false,
            showInlinePreedit: shouldShowInlinePreedit
        )
        syncTopStripMode()
        decode(limit: 64, isExpansion: false)
        return true
    }

    private func flushUserLexiconAsync() {
        guard let store = userLexicon.current() else { return }
        lexiconQueue.async {
            store.flush()
        }
    }

    private func saveCachedHeightPreset(_ preset: KeyboardHeightPreset) {
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let suite = UserDefaults(suiteName: group) {
            suite.set(preset.rawValue, forKey: "keyboardHeight")
        }
        UserDefaults.standard.set(preset.rawValue, forKey: cachedHeightPresetKey)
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

    private func loadCachedAICandidateEnabled() -> Bool {
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let suite = UserDefaults(suiteName: group),
           suite.object(forKey: "aiCandidateEnabled") != nil {
            return suite.bool(forKey: "aiCandidateEnabled")
        }
        if UserDefaults.standard.object(forKey: cachedAICandidateKey) != nil {
            return UserDefaults.standard.bool(forKey: cachedAICandidateKey)
        }
        return true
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
            var loadedPinnedID: String?
            var loadedActiveID: String?
            var loadedMode = "followHost"
            var loadedRevision = -1
            var armed = false
            var loadedProxyState: HostVoiceBridgeSpec.HostProxyStateSnapshot?
            if fullAccess {
                armed = HostVoiceBridgeSpec.isArmed(
                    payload: IMEStore.load(HostVoiceBridgeSpec.armedAccount),
                    now: Date().timeIntervalSince1970
                )
                loadedProxyState = HostVoiceBridgeSpec.HostProxyStateSnapshot.from(
                    payload: IMEStore.load(HostVoiceBridgeSpec.hostProxyAccount)
                )
            }
            if fullAccess, let config = IMEStore.load() {
                loadedHosts = (config["hosts"] as? [[String: Any]] ?? [config]).map {
                    var item = $0
                    item["deviceID"] = config["deviceID"]
                    return item
                }
                loadedActiveID = (config["activeHostID"] as? String).flatMap { $0.isEmpty ? nil : $0.lowercased() }
                if let mode = config["selectionMode"] as? String, !mode.isEmpty {
                    loadedMode = mode
                }
                if let rev = config["revision"] as? Int {
                    loadedRevision = rev
                }
                if let saved = IMEStore.load("keyboardChoice"),
                   let id = saved["id"] as? String, !id.isEmpty,
                   (saved["mode"] as? String ?? "pinned") == "pinned" {
                    loadedPinnedID = id
                    loadedChoice = loadedHosts.firstIndex {
                        guard let token = $0["computeToken"] as? String else { return false }
                        return IMEStore.matchesHostID(token, id: id)
                    }
                    if loadedChoice == nil {
                        loadedPinnedID = nil
                    }
                }
            }
            DispatchQueue.main.async { [weak self] in
                guard let self, self.visible, self.appearGeneration == appearGeneration else { return }

                self.hostVoiceArmed = armed
                self.hostProxyState = loadedProxyState
                self.topStrip.setVoiceArmed(armed)

                if let rawHeight = prefs?["keyboardHeight"] as? String {
                    let parsed = KeyboardHeightPreset.parse(rawHeight)
                    self.saveCachedHeightPreset(parsed)
                    if parsed != self.heightPreset {
                        self.heightPreset = parsed
                        if !self.session.composing && self.queued.isEmpty {
                            UIView.performWithoutAnimation {
                                self.updateHeights()
                                self.view.layoutIfNeeded()
                            }
                        } else {
                            self.pendingHeightSync = true
                        }
                    }
                }

                if let aiVal = prefs?["aiCandidateEnabled"] as? Bool {
                    UserDefaults.standard.set(aiVal, forKey: self.cachedAICandidateKey)
                    self.aiCandidateEnabledPref = aiVal
                    if !aiVal {
                        self.aiPredict.cancel()
                        self.cancelAIProxyRequest()
                    }
                } else {
                    self.aiCandidateEnabledPref = self.loadCachedAICandidateEnabled()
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
                    let prevActive = self.activeHostID
                    let prevHostsCount = self.hosts.count
                    self.hosts = loadedHosts
                    self.activeHostID = loadedActiveID
                    self.hostSelectionMode = loadedMode
                    self.lastConfigRevision = loadedRevision
                    self.choice = loadedChoice
                    self.pinnedChoiceID = loadedPinnedID
                    if self.pinnedChoiceID == nil, prevActive != loadedActiveID {
                        self.host = self.route?.config
                    } else if self.host == nil || prevHostsCount == 0 {
                        self.host = self.route?.config
                    }
                    // Cold-start recovery: restore non-sensitive verified HTTP route snapshot from App Group
                    // so the keyboard never flashes offline/amnesia after iOS Jetsam restarts the extension.
                    var restoredSnapshotAge: TimeInterval?
                    if self.routes.isEmpty && !loadedHosts.isEmpty {
                        if let restored = self.restorePersistedRouteSnapshot(hosts: loadedHosts, revision: loadedRevision) {
                            self.routes = restored.routes
                            self.host = self.route?.config
                            restoredSnapshotAge = restored.ageSeconds
                            if restored.revisionMatches && restored.ageSeconds < Self.routeFreshnessWindowSeconds {
                                self.lastVerifiedConfigRevision = loadedRevision
                                self.lastVerifiedRoutesAt = max(0.01, ProcessInfo.processInfo.systemUptime - restored.ageSeconds)
                            }
                            self.saveWarmRouteCache()
                        }
                    }
                    let configChanged = prevActive != loadedActiveID ||
                        prevHostsCount != loadedHosts.count ||
                        loadedRevision != self.lastVerifiedConfigRevision
                    let snapshotStale = restoredSnapshotAge.map { $0 >= Self.routeFreshnessWindowSeconds } ?? false
                    if configChanged || snapshotStale || !self.isRouteCacheFresh(revision: loadedRevision) {
                        self.refreshRoutes()
                    }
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
        if let kv = inputView as? KeyboardInputView, abs(kv.preferredHeight - metrics.totalHeight) > 0.5 {
            kv.preferredHeight = metrics.totalHeight
            changed = true
        }
        if keyboardHeight.constant != metrics.totalHeight {
            keyboardHeight.constant = metrics.totalHeight
            changed = true
        }
        lastLayoutSignature = LayoutSignature(
            compact: compact,
            secure: secure,
            heightPreset: heightPreset,
            bodySize: body.bounds.size
        )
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
        let current = LayoutSignature(
            compact: traitCollection.verticalSizeClass == .compact,
            secure: secure,
            heightPreset: heightPreset,
            bodySize: body.bounds.size
        )
        let prev = lastLayoutSignature
        let heightChanged = prev.map { !current.matchesHeightInputs(of: $0) } ?? true
        let geometryChanged = prev.map { !current.matchesGeometry(of: $0) } ?? true
        lastLayoutSignature = current
        if heightChanged || geometryChanged {
            UIView.performWithoutAnimation {
                if heightChanged {
                    updateHeights()
                }
                if geometryChanged {
                    layoutOneHanded()
                    grid.layoutIfNeeded()
                }
            }
        }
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
        grid.snapLeftEdge = !(showRail && oneHandedMode == .right)
        grid.snapRightEdge = !(showRail && oneHandedMode == .left)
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
        fireLightFeedback(intensity: 0.5)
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

    private func fireLightFeedback(intensity: CGFloat = 1.0) {
        lightFeedback.impactOccurred(intensity: intensity)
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
            // Safety valve (60ms): never allow queued commit events to stall typing.
            self.decoding?.cancel()
            self.decoding = nil
            let pendingEvents = self.queued
            self.queued = []
            for event in pendingEvents { self.handle(event) }
        }
        decodeWatchdog = item
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.06, execute: item)
    }

    private func cancelTyping() {
        decoding?.cancel(); decoding = nil
        cancelDecodeWatchdog()
        expansionTask?.cancel(); expansionTask = nil
        queued.removeAll()
        edit += 1
        expandedFetched = false
    }

    private var shouldShowInlinePreedit: Bool {
        session.composing && !markedTextActive
    }

    private func handlePreeditCursorTap(_ displayOffset: Int) {
        guard visible, !showingVoice, session.enabled, session.composing else { return }
        let target = session.rawOffset(forFullDisplayOffset: displayOffset)
        if session.setCursor(target) {
            syncMarkedText(force: true)
            topStrip.candidateBar.show(
                session,
                limit: lastLimitHit,
                expanded: candidateExpanded,
                showInlinePreedit: shouldShowInlinePreedit
            )
        }
    }

    private func resetMarkedTextTracking() {
        markedTextActive = false
        lastMarkedText = ""
        lastMarkedCursorUTF16 = -1
    }

    private func syncMarkedText(force: Bool = false) {
        if session.composing && !secure && !showingVoice && session.enabled {
            let preedit = session.preedit
            guard !preedit.isEmpty else {
                clearMarkedText(commit: false)
                return
            }
            let displayCursor = session.fullDisplayCursorOffset()
            let cursorUTF16 = (String(preedit.prefix(displayCursor)) as NSString).length
            if force || !markedTextActive || lastMarkedText != preedit || lastMarkedCursorUTF16 != cursorUTF16 {
                selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
                textDocumentProxy.setMarkedText(preedit, selectedRange: NSRange(location: cursorUTF16, length: 0))
                markedTextActive = true
                lastMarkedText = preedit
                lastMarkedCursorUTF16 = cursorUTF16
            }
        } else if markedTextActive {
            clearMarkedText(commit: false)
        }
    }

    private func clearMarkedText(commit: Bool) {
        guard markedTextActive else {
            lastMarkedText = ""
            lastMarkedCursorUTF16 = -1
            return
        }
        let text = lastMarkedText
        markedTextActive = false
        lastMarkedText = ""
        lastMarkedCursorUTF16 = -1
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
        if secure {
            aiPredict.handleBackgroundOrSecure()
        } else {
            aiPredict.cancel()
        }
        cancelAIProxyRequest()
        cachedPolishHasContext = nil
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
        // Note: UserLexiconBridge boosting & extra associations execute strictly inside
        // decode()'s detached background task to avoid main-thread lock contention with
        // lexiconQueue's flock/atomic disk writes.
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
        let lexBox = userLexicon
        let externalBoost = onCandidateBoost
        let externalExtra = onExtraAssociations
        let isSecure = secure || current.secure
        let priority: TaskPriority = isExpansion ? .utility : .userInitiated
        let task = Task.detached(priority: priority) { [weak self, worker] in
            var extraAssoc = [String]()
            if current.raw.isEmpty && !isSecure && !current.previous.isEmpty {
                var seenAssoc = Set<String>()
                if let store = lexBox.current() {
                    for word in store.associations(after: current.previous, limit: 16)
                    where seenAssoc.insert(word).inserted {
                        extraAssoc.append(word)
                    }
                }
                if let externalExtra {
                    for word in externalExtra(current.previous, 16)
                    where seenAssoc.insert(word).inserted {
                        extraAssoc.append(word)
                        if extraAssoc.count == 16 { break }
                    }
                }
            }
            var values = (try? await worker.query(current, limit: limit, extraAssociations: extraAssoc)) ?? []
            if !Task.isCancelled && !current.raw.isEmpty && !isSecure {
                if let store = lexBox.current() {
                    values = UserLexiconBridge.apply(
                        store: store,
                        raw: current.raw,
                        candidates: values,
                        generation: current.generation,
                        secure: false
                    )
                }
                if let externalBoost {
                    values = externalBoost(current.raw, values, current.previous)
                }
            }
            guard !Task.isCancelled else { return }
            let finalValues = values
            await MainActor.run { [weak self] in
                guard let self else { return }
                if !isExpansion && self.activeDecodeID == decodeID {
                    self.decoding = nil
                    self.cancelDecodeWatchdog()
                }
                guard self.visible, self.edit == revision,
                      self.session.generation == current.generation else { return }
                if isExpansion {
                    self.expansionTask = nil
                    self.expandedFetched = true
                }
                guard self.sameDocument, self.hasFullAccess == shared else { self.resetTyping(); return }
                self.session.receive(finalValues, generation: current.generation)
                self.topStrip.candidateBar.show(
                    self.session,
                    limit: self.lastLimitHit,
                    expanded: self.candidateExpanded,
                    showInlinePreedit: self.shouldShowInlinePreedit
                )
                if self.candidateExpanded {
                    self.candidateGrid.update(candidates: self.session.displayCandidates,
                                              composing: self.session.composing,
                                              preserveOffset: isExpansion)
                }
                self.syncTopStripMode()
                if !isExpansion {
                    self.scheduleAIPredictIfNeeded()
                    let pendingEvents = self.queued
                    self.queued = []
                    for event in pendingEvents { self.handle(event) }
                }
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
        // Letters never head-of-line block on `queued` or an in-flight decode.
        // Only space/punctuation/mode-switch waits briefly (<= 60ms watchdog) when composing with no fresh candidates yet.
        let isComposingKeyEvent: Bool
        switch event {
        case .type(let s): isComposingKeyEvent = (s == "'" || s.first?.isLetter == true)
        case .delete: isComposingKeyEvent = true
        default: isComposingKeyEvent = false
        }
        if isComposingKeyEvent {
            if !queued.isEmpty {
                // Flush any queued commit event immediately with current best/preedit so key order is preserved without stalling.
                decoding?.cancel()
                decoding = nil
                cancelDecodeWatchdog()
                let pendingEvents = queued
                queued = []
                for pendingEvent in pendingEvents {
                    handle(pendingEvent)
                }
            }
        } else if decoding != nil && session.composing && session.candidates.isEmpty {
            let shouldWait: Bool
            switch event {
            case .space, .toggle, .numbers: shouldWait = true
            case .type: shouldWait = true
            default: shouldWait = false
            }
            if shouldWait {
                queued.append(event)
                armDecodeWatchdogIfNeeded()
                return
            }
        }
        let token = session.generation
        let wasComposing = session.composing
        aiPredict.cancel()
        cancelAIProxyRequest()
        let actions = session.send(event)
        if let committed = session.lastCommit {
            dismissedAssocTail = nil
            var prevContext = committed.previous
            if prevContext.isEmpty && !secure && !session.secure {
                var before = textDocumentProxy.documentContextBeforeInput ?? ""
                let after = textDocumentProxy.documentContextAfterInput ?? ""
                if markedTextActive && !lastMarkedText.isEmpty,
                   let split = PinyinSession.matchMarkedTextInternalCursor(before: before, after: after, markedText: lastMarkedText) {
                    before.removeLast(split)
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
                if let last = text.last {
                    cachedPolishHasContext = (last != "\n" && last != "\r")
                }
                mutatedProxy = true
            case .delete:
                if markedTextActive {
                    clearMarkedText(commit: false)
                }
                selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.35
                textDocumentProxy.deleteBackward()
                cachedPolishHasContext = nil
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
        topStrip.candidateBar.show(
            session,
            limit: lastLimitHit,
            expanded: candidateExpanded,
            showInlinePreedit: shouldShowInlinePreedit
        )
        if candidateExpanded {
            candidateGrid.update(candidates: session.displayCandidates,
                                 composing: session.composing,
                                 preserveOffset: false)
        }
        if !session.enabled {
            updateEnglishSuggestions()
        }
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
        guard visible, session.enabled, !session.composing, !secure, !showingVoice, !textPolishActive, !drawerOpen, !grid.isTrackpadActive else {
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
        if now > selfEditUntil || !isSelectionOnly {
            cachedPolishHasContext = nil
        }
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
            // callbacks or user tapping directly inside the active marked pinyin string.
            let hasSelection = textDocumentProxy.selectedText?.isEmpty == false
            let before = textDocumentProxy.documentContextBeforeInput ?? ""
            let after = textDocumentProxy.documentContextAfterInput ?? ""
            if session.composing && markedTextActive && !lastMarkedText.isEmpty && !hasSelection,
               let split = PinyinSession.matchMarkedTextInternalCursor(before: before, after: after, markedText: lastMarkedText) {
                if lastMarkedText == session.preedit {
                    let target = session.rawOffset(forFullDisplayOffset: split)
                    if session.setCursor(target) {
                        lastMarkedCursorUTF16 = (String(lastMarkedText.prefix(split)) as NSString).length
                        topStrip.candidateBar.show(
                            session,
                            limit: lastLimitHit,
                            expanded: candidateExpanded,
                            showInlinePreedit: shouldShowInlinePreedit
                        )
                    }
                }
            } else {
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
        if !session.enabled {
            updateEnglishSuggestions()
        }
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
        if active { handleCancelTextPolish() }
        if active {
            if candidateExpanded { setCandidateExpanded(false, animated: false) }
            if drawerOpen { setDrawerOpen(false) }
        } else {
            rememberDocument()
            syncContextAssociation(allowDuringSelfEdit: true)
            updateEnglishSuggestions()
            updatePolish()
        }
        if session.composing {
            topStrip.candidateBar.show(
                session,
                limit: lastLimitHit,
                expanded: candidateExpanded,
                showInlinePreedit: shouldShowInlinePreedit
            )
        }
        syncTopStripMode()
    }

    private func moveCursor(by dir: Int) -> Bool {
        if session.composing && session.enabled && !secure && !showingVoice {
            guard session.moveCursor(delta: dir) else { return false }
            syncMarkedText()
            topStrip.candidateBar.show(
                session,
                limit: lastLimitHit,
                expanded: candidateExpanded,
                showInlinePreedit: shouldShowInlinePreedit
            )
            return true
        }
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
            if session.enabled && session.composing {
                topStrip.setMode(.composing)
            } else {
                topStrip.setMode(.trackpad)
            }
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
        if textPolishActive && phase == .processing && !drawerOpen {
            updateTextPolishStrip()
            topStrip.setMode(.textPolishing)
            return
        }
        if polishNoticeTimer != nil {
            topStrip.setMode(.textPolishing)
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
        if let revert = revertToRawState, !drawerOpen {
            topStrip.setRevertToRawVisible(
                true,
                appliedStyle: PolishStyle.from(rawValue: revert.appliedStyleRaw),
                sameText: revert.isSameText
            )
            topStrip.setMode(.idle)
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
        fireLightFeedback(intensity: 0.55)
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
        fireLightFeedback(intensity: 0.35)
        rememberDocument()
        grid.syncAutoCapitalization()
        if !session.enabled {
            updateEnglishSuggestions()
        }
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
        fireLightFeedback(intensity: 0.5)
        rememberDocument()
        grid.syncAutoCapitalization()
        if !session.enabled {
            updateEnglishSuggestions()
        }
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
        fireLightFeedback(intensity: 0.5)
        let latestCount = UIPasteboard.general.changeCount
        lastDismissedClipCount = latestCount
        lastProbedClipCount = latestCount
        clearClipboardDisplay()
        rememberDocument()
        if !session.enabled {
            updateEnglishSuggestions()
        }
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
        let next: DrawerPanelView.Page = drawerPanel.page == .hosts ? .grid : .hosts
        drawerPanel.showPage(next)
        if next == .hosts {
            forceNextRouteRefresh = true
            refreshRoutes()
        }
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
            if initialPage == .hosts {
                forceNextRouteRefresh = true
                refreshRoutes()
            }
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

    private func isHostProxyFresh(now: TimeInterval = Date().timeIntervalSince1970) -> Bool {
        guard hasFullAccess, !secure, let proxy = hostProxyState else { return false }
        guard proxy.canProxy else { return false }
        // If user explicitly pinned a different host, do not proxy through an unrelated host connection.
        if let pinnedID = pinnedChoiceID, !pinnedID.isEmpty,
           !proxy.activeHostID.isEmpty,
           proxy.activeHostID != pinnedID.lowercased() {
            let matchesPinned = choice.flatMap { idx -> Bool? in
                guard hosts.indices.contains(idx), let token = hosts[idx]["computeToken"] as? String else { return nil }
                return IMEStore.matchesHostID(token, id: proxy.activeHostID)
            } ?? false
            if !matchesPinned { return false }
        }
        if proxy.isFresh(now: now) { return true }
        return hostVoiceArmed && proxy.heartbeatTs > 0
    }

    private var canUseAIPolish: Bool {
        if route?.ai == true { return true }
        return isHostProxyFresh() && hostProxyState?.aiConfigured == true
    }

    private var currentDotTone: TopStripView.DotTone {
        if !hasFullAccess || hosts.isEmpty {
            return .offline
        } else if route != nil || isHostProxyFresh() {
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
        let proxyFresh = isHostProxyFresh()
        let autoOnline = route != nil || proxyFresh
        let autoTitle = choice != nil ? "已固定 · 恢复自动跟随" : "自动（跟随宿主 · 局域网优先）"
        let autoDetail: String
        if proxyFresh {
            autoDetail = canUseAIPolish ? "宿主通道 · AI" : "宿主通道"
        } else if let r = route {
            let ai = r.ai == true ? " · AI" : ""
            autoDetail = "直连 · \(r.milliseconds)ms\(ai)"
        } else {
            autoDetail = discovery != nil ? "探测中…" : "离线"
        }
        rows.append(DrawerPanelView.HostRow(
            index: nil,
            title: autoTitle,
            detail: autoDetail,
            dotColor: autoOnline ? Palette.mint : (discovery != nil ? Palette.amber : Palette.rgb(0x94a3b8)),
            selected: choice == nil
        ))
        for (i, item) in hosts.enumerated() {
            let title = item["hostName"] as? String ?? "电脑"
            let token = item["computeToken"] as? String
            let isHostActive = token.map { IMEStore.matchesHostID($0, id: activeHostID) } ?? false
            let isProxyMatch = proxyFresh && (token.flatMap { t in
                guard let pid = hostProxyState?.activeHostID, !pid.isEmpty else { return false }
                return IMEStore.matchesHostID(t, id: pid)
            } ?? false)
            let detail: String
            let dotColor: UIColor
            if isProxyMatch {
                let aiFlag: Bool? = routeForIndex(i)?.ai ?? (hostProxyState?.aiConfiguredKnown == true ? hostProxyState?.aiConfigured : nil)
                let ai = aiFlag == true ? " · AI" : (aiFlag == false ? " · 无AI" : "")
                detail = "宿主通道\(ai)"
                dotColor = Palette.mint
            } else if let r = routes.first(where: { $0.index == i }) {
                let net = r.local ? "局域网" : "远程"
                let ai = r.ai == true ? " · AI" : (r.ai == false ? " · 无AI" : "")
                let tag = (choice == nil && isHostActive) ? "宿主 · " : "直连 · "
                detail = "\(tag)\(net) \(r.milliseconds)ms\(ai)"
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

    private func routeForIndex(_ index: Int) -> IMEEndpoint? {
        routes.first(where: { $0.index == index })
    }

    private func selectHost(_ index: Int?) {
        guard phase == .idle else { return }
        let payload: [String: Any]?
        let newPinnedID: String?
        if let index, let token = hosts[index]["computeToken"] as? String {
            let tid = IMEStore.tokenID(token)
            newPinnedID = tid
            payload = ["id": tid, "mode": "pinned"]
        } else {
            newPinnedID = nil
            payload = nil
        }
        storeQueue.async {
            try? IMEStore.save(payload, account: "keyboardChoice")
        }
        choice = index
        pinnedChoiceID = newPinnedID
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

    @objc private func handleConfigUpdatedNotification() {
        guard visible, hasFullAccess else { return }
        storeQueue.async { [weak self] in
            guard let config = IMEStore.load() else { return }
            let loadedHosts = (config["hosts"] as? [[String: Any]] ?? [config]).map {
                var item = $0
                item["deviceID"] = config["deviceID"]
                return item
            }
            let loadedActiveID = (config["activeHostID"] as? String).flatMap { $0.isEmpty ? nil : $0.lowercased() }
            let loadedMode = (config["selectionMode"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? "followHost"
            let loadedRev = config["revision"] as? Int ?? -1
            var loadedPinnedID: String?
            var loadedChoice: Int?
            if let saved = IMEStore.load("keyboardChoice"),
               let id = saved["id"] as? String, !id.isEmpty,
               (saved["mode"] as? String ?? "pinned") == "pinned" {
                loadedPinnedID = id
                loadedChoice = loadedHosts.firstIndex {
                    guard let token = $0["computeToken"] as? String else { return false }
                    return IMEStore.matchesHostID(token, id: id)
                }
                if loadedChoice == nil { loadedPinnedID = nil }
            }
            DispatchQueue.main.async { [weak self] in
                guard let self, self.visible, self.hasFullAccess else { return }
                let revChanged = loadedRev != self.lastConfigRevision || loadedActiveID != self.activeHostID
                self.hosts = loadedHosts
                self.activeHostID = loadedActiveID
                self.hostSelectionMode = loadedMode
                self.lastConfigRevision = loadedRev
                self.choice = loadedChoice
                self.pinnedChoiceID = loadedPinnedID
                if self.pinnedChoiceID == nil {
                    self.host = self.route?.config
                }
                if revChanged {
                    self.forceNextRouteRefresh = true
                    self.discovery?.cancel()
                    self.discovery = nil
                    self.refreshRoutes()
                }
                if self.drawerOpen {
                    self.refreshDrawerHosts()
                    self.refreshDrawerTopStrip()
                } else {
                    self.updateStatusDot()
                    self.updatePolish()
                }
            }
        }
    }

    @objc private func handleProxyStateUpdatedNotification() {
        guard visible, hasFullAccess else { return }
        storeQueue.async { [weak self] in
            let snap = HostVoiceBridgeSpec.HostProxyStateSnapshot.from(
                payload: IMEStore.load(HostVoiceBridgeSpec.hostProxyAccount)
            )
            DispatchQueue.main.async { [weak self] in
                guard let self, self.visible, self.hasFullAccess else { return }
                let changed = self.hostProxyState != snap
                self.hostProxyState = snap
                guard changed else { return }
                if self.drawerOpen {
                    self.refreshDrawerHosts()
                    self.refreshDrawerTopStrip()
                }
                self.updateStatusDot()
                self.updatePolish()
                if self.showingVoice {
                    self.render()
                }
            }
        }
    }

    private func cancelActiveProxyRequest() {
        proxyPingTimer?.invalidate()
        proxyPingTimer = nil
        proxyAcked = false
        proxyFallback = nil
        proxyOnEvent = nil
        proxyOnDone = nil
        let oldID = proxyRequestID
        let oldPath = proxyAudioPath
        proxyRequestID = nil
        proxyAudioPath = nil
        if let oldID {
            let cancelNotif = HostVoiceBridgeSpec.proxyRequestNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
            storeQueue.async {
                IMEStore.removeTempProxyAudio(oldPath)
                try? IMEStore.save(["id": oldID, "op": "cancel", "time": Date().timeIntervalSince1970],
                                   account: HostVoiceBridgeSpec.proxyRequestAccount)
                CFNotificationCenterPostNotification(
                    CFNotificationCenterGetDarwinNotifyCenter(),
                    CFNotificationName(cancelNotif),
                    nil, nil, true
                )
            }
        } else if let oldPath {
            storeQueue.async { IMEStore.removeTempProxyAudio(oldPath) }
        }
    }

    private func cancelAIProxyRequest() {
        aiProxyTimer?.invalidate()
        aiProxyTimer = nil
        let oldID = aiProxyRequestID
        aiProxyRequestID = nil
        aiProxyCompletion = nil
        if let oldID {
            let cancelNotif = HostVoiceBridgeSpec.proxyRequestNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
            storeQueue.async {
                try? IMEStore.save(["id": oldID, "op": "cancel", "time": Date().timeIntervalSince1970],
                                   account: HostVoiceBridgeSpec.proxyRequestAccount)
                CFNotificationCenterPostNotification(
                    CFNotificationCenterGetDarwinNotifyCenter(),
                    CFNotificationName(cancelNotif),
                    nil, nil, true
                )
            }
        }
    }

    private func sendAIProxyPredict(request: AIPredictController.Request, completion: @escaping (String?) -> Void) -> AIPredictController.CancelHandle? {
        guard proxyRequestID == nil, isHostProxyFresh() else {
            completion(nil)
            return nil
        }
        cancelAIProxyRequest()
        let pid = "kb-aip-\(UUID().uuidString)"
        var payload: [String: Any] = [
            "id": pid,
            "op": "ime_predict",
            "rawPinyin": request.rawPinyin,
            "topLocal": request.topLocal,
            "time": Date().timeIntervalSince1970
        ]
        if !request.selectedPrefix.isEmpty { payload["selectedPrefix"] = request.selectedPrefix }
        if !request.contextBefore.isEmpty { payload["contextBefore"] = request.contextBefore }
        if let activeHostID, !activeHostID.isEmpty { payload["hostId"] = activeHostID }

        aiProxyRequestID = pid
        aiProxyCompletion = completion
        let reqNotif = HostVoiceBridgeSpec.proxyRequestNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
        storeQueue.async {
            try? IMEStore.save(payload, account: HostVoiceBridgeSpec.proxyRequestAccount)
            CFNotificationCenterPostNotification(
                CFNotificationCenterGetDarwinNotifyCenter(),
                CFNotificationName(reqNotif),
                nil, nil, true
            )
        }
        aiProxyTimer = Timer.scheduledTimer(withTimeInterval: 1.5, repeats: false) { [weak self] _ in
            guard let self, self.aiProxyRequestID == pid else { return }
            let cb = self.aiProxyCompletion
            self.cancelAIProxyRequest()
            cb?(nil)
        }
        return { [weak self] in
            guard let self, self.aiProxyRequestID == pid else { return }
            self.cancelAIProxyRequest()
        }
    }

    private func currentContextBeforeForAIPredict() -> String {
        guard !secure, !session.secure else { return "" }
        var before = textDocumentProxy.documentContextBeforeInput ?? ""
        let after = textDocumentProxy.documentContextAfterInput ?? ""
        if markedTextActive && !lastMarkedText.isEmpty,
           let split = PinyinSession.matchMarkedTextInternalCursor(before: before, after: after, markedText: lastMarkedText) {
            before.removeLast(split)
        }
        return String(before.suffix(40))
    }

    private func scheduleAIPredictIfNeeded() {
        guard visible, hasFullAccess, !showingVoice, !secure, !session.secure else {
            if secure || session.secure {
                aiPredict.handleBackgroundOrSecure()
            } else {
                aiPredict.cancel()
            }
            return
        }
        let directRoute = (route?.aiPredictSupported == true) ? route : nil
        let proxyReady = directRoute == nil && proxyRequestID == nil && isHostProxyFresh()
        let canTransport = (directRoute != nil) || proxyReady

        let ctx = AIPredictController.TriggerContext(
            aiCandidateEnabled: aiCandidateEnabledPref,
            effectiveChinese: session.effectiveChinese,
            composing: session.composing,
            secure: secure || session.secure,
            voice: showingVoice || session.voice,
            drawerOpen: drawerOpen,
            candidateExpanded: candidateExpanded,
            isTrackpadActive: grid.isTrackpadActive,
            isCursorAtEnd: session.isCursorAtEnd,
            raw: session.raw,
            selectedPrefix: session.selected,
            topLocal: Array(session.candidates.prefix(3).map(\.text)),
            contextBefore: currentContextBeforeForAIPredict(),
            generation: session.generation,
            canTransport: canTransport
        )
        let routeConfig = directRoute?.config
        let routeHostID = directRoute?.tokenID ?? ""
        aiPredict.schedule(
            context: ctx,
            transport: { [weak self] request, done in
                guard let self else {
                    done(nil)
                    return nil
                }
                if let routeConfig {
                    let task = IMECompute().predictIMECandidate(
                        routeConfig,
                        rawPinyin: request.rawPinyin,
                        selectedPrefix: request.selectedPrefix,
                        topLocal: request.topLocal,
                        contextBefore: request.contextBefore,
                        hostID: routeHostID
                    ) { result in
                        done(result?.candidates.first?.text)
                    }
                    return { task?.cancel() }
                }
                return self.sendAIProxyPredict(request: request, completion: done)
            },
            onSuggestion: { [weak self] text, gen, raw in
                guard let self,
                      self.visible, !self.secure, !self.session.secure,
                      !self.showingVoice, !self.drawerOpen,
                      !self.candidateExpanded, !self.grid.isTrackpadActive,
                      self.session.composing,
                      self.session.generation == gen,
                      self.session.raw == raw,
                      !self.topStrip.candidateBar.isUserInteractingOrScrolled else {
                    return
                }
                if self.session.injectAICandidate(text, generation: gen, raw: raw) {
                    self.topStrip.candidateBar.show(
                        self.session,
                        limit: self.lastLimitHit,
                        expanded: self.candidateExpanded,
                        showInlinePreedit: self.shouldShowInlinePreedit
                    )
                }
            }
        )
    }

    @objc private func handleProxyResponseNotification() {
        guard visible, (proxyRequestID != nil || aiProxyRequestID != nil) else { return }
        storeQueue.async { [weak self] in
            let state = IMEStore.load(HostVoiceBridgeSpec.proxyStateAccount)
            DispatchQueue.main.async { [weak self] in
                guard let self, self.visible, let state else { return }
                let respID = state["id"] as? String
                if let aiID = self.aiProxyRequestID, respID == aiID {
                    let kind = state["type"] as? String ?? ""
                    guard kind == "result" else { return }
                    let cb = self.aiProxyCompletion
                    self.aiProxyTimer?.invalidate(); self.aiProxyTimer = nil
                    self.aiProxyRequestID = nil
                    self.aiProxyCompletion = nil
                    self.storeQueue.async {
                        try? IMEStore.save(nil, account: HostVoiceBridgeSpec.proxyStateAccount)
                    }
                    if state["ok"] as? Bool == true,
                       let cands = state["candidates"] as? [[String: Any]],
                       let first = (cands.first?["text"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines),
                       !first.isEmpty {
                        cb?(first)
                    } else {
                        cb?(nil)
                    }
                    return
                }
                guard let activeID = self.proxyRequestID, respID == activeID else { return }
                let seq = state["seq"] as? Int ?? 0
                guard seq >= self.lastProxySeq else { return }
                self.lastProxySeq = seq
                let kind = state["type"] as? String ?? ""
                if kind == "ack" || kind == "event" {
                    self.proxyAcked = true
                    self.proxyPingTimer?.invalidate()
                    self.proxyPingTimer = nil
                    if self.textPolishActive {
                        self.scheduleProxyWaitTimeout(id: activeID, expectedGeneration: self.generation)
                    }
                    if kind == "ack" { return }
                    let phaseName = state["phase"] as? String ?? ""
                    let raw = (state["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                    let model = (state["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                    if let draft = state["draft"] as? String, !draft.isEmpty {
                        if draft.hasPrefix(self.proxyLastDraft) {
                            let delta = String(draft.dropFirst(self.proxyLastDraft.count))
                            self.proxyLastDraft = draft
                            if !delta.isEmpty {
                                self.proxyOnEvent?(.delta(delta))
                            }
                        } else {
                            self.proxyLastDraft = draft
                            self.proxyOnEvent?(.delta(draft))
                        }
                    } else if !phaseName.isEmpty {
                        self.proxyOnEvent?(.phase(name: phaseName, rawText: raw, aiModel: model))
                    }
                    return
                }
                if kind == "result" {
                    let oldPath = self.proxyAudioPath
                    let fallback = self.proxyFallback
                    let onDone = self.proxyOnDone
                    let acked = self.proxyAcked
                    self.proxyPingTimer?.invalidate(); self.proxyPingTimer = nil
                    self.proxyRequestID = nil
                    self.proxyAudioPath = nil
                    self.proxyFallback = nil
                    self.proxyOnEvent = nil
                    self.proxyOnDone = nil
                    self.proxyAcked = false
                    self.clearPersistedProcessingTask()
                    self.storeQueue.async {
                        IMEStore.removeTempProxyAudio(oldPath)
                        try? IMEStore.save(nil, account: HostVoiceBridgeSpec.proxyStateAccount)
                    }
                    if state["ok"] as? Bool == true {
                        let text = state["text"] as? String ?? ""
                        let raw = (state["rawText"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                        let model = (state["aiModel"] as? String).flatMap { $0.isEmpty ? nil : $0 }
                        let polished = state["polished"] as? Bool ?? false
                        var telemetry = IMEStreamTelemetry.parse(from: state)
                        if let nested = state["telemetry"] as? [String: Any] {
                            telemetry.merge(IMEStreamTelemetry.parse(from: nested))
                        }
                        onDone?(IMEStreamResult(text: text, rawText: raw, aiModel: model, polished: polished, rawJSON: state, telemetry: telemetry))
                    } else {
                        let err = state["error"] as? String ?? ""
                        if (!acked || err == "host_offline" || err == "session_closed" || err == "send_failed"), let fallback {
                            fallback()
                        } else {
                            onDone?(nil)
                        }
                    }
                }
            }
        }
    }

    private func polishFromDrawer() {
        if !hasFullAccess {
            drawerPanel.showBanner("请先开启键盘完全访问权限")
            return
        }
        if hosts.isEmpty || (host == nil && !isHostProxyFresh()) {
            drawerPanel.showBanner("当前未连接电脑")
            return
        }
        if !canUseAIPolish {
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

    private static let isBetaChannel: Bool = MypelessBundleIdentity.isBeta()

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

    private func isRouteCacheFresh(revision: Int) -> Bool {
        guard !forceNextRouteRefresh, host != nil, !routes.isEmpty else { return false }
        guard revision == lastVerifiedConfigRevision else { return false }
        if hostVoiceArmed { return true }
        guard lastVerifiedRoutesAt > 0 else { return false }
        return (ProcessInfo.processInfo.systemUptime - lastVerifiedRoutesAt) < Self.routeFreshnessWindowSeconds
    }

    private func saveWarmRouteCache() {
        guard hasFullAccess, !routes.isEmpty else { return }
        Self.warmRouteCache = WarmRouteCache(
            host: host,
            hosts: hosts,
            routes: routes,
            choice: choice,
            pinnedChoiceID: pinnedChoiceID,
            activeHostID: activeHostID,
            hostSelectionMode: hostSelectionMode,
            configRevision: lastVerifiedConfigRevision,
            verifiedAt: lastVerifiedRoutesAt
        )
        let snapshot: [String: Any] = [
            "configRevision": lastVerifiedConfigRevision,
            "verifiedAtWallTime": Date().timeIntervalSince1970,
            "routes": routes.map { $0.snapshotDictionary() }
        ]
        sharedDefaults.set(snapshot, forKey: persistedRouteSnapshotKey)
    }

    private func restorePersistedRouteSnapshot(
        hosts loadedHosts: [[String: Any]],
        revision loadedRevision: Int
    ) -> (routes: [IMEEndpoint], revisionMatches: Bool, ageSeconds: TimeInterval)? {
        guard let snap = sharedDefaults.object(forKey: persistedRouteSnapshotKey) as? [String: Any],
              let rawRoutes = snap["routes"] as? [[String: Any]], !rawRoutes.isEmpty else {
            return nil
        }
        let savedRev = snap["configRevision"] as? Int ?? -1
        let savedWall = snap["verifiedAtWallTime"] as? Double ?? 0
        let age = savedWall > 0 ? max(0, Date().timeIntervalSince1970 - savedWall) : .greatestFiniteMagnitude
        // Discard snapshots older than 24h to avoid presenting very stale LAN IPs.
        guard age < 86400 else { return nil }
        let restored = rawRoutes.compactMap { IMEEndpoint.fromSnapshot($0, hosts: loadedHosts) }
        guard !restored.isEmpty else { return nil }
        return (restored, savedRev == loadedRevision, age)
    }

    private func clearMarkedTextBeforeDisappear() {
        guard inlineTracker.markedActive else { return }
        executeProxyActions([.clearMarkedText])
        inlineTracker.reset()
    }

    private func persistActiveProcessingTaskIfNeeded() {
        let started = processingStartedAt > 0 ? processingStartedAt : Date().timeIntervalSince1970
        if let pid = proxyRequestID {
            var payload: [String: Any] = [
                "kind": "proxy",
                "id": pid,
                "isTextPolish": textPolishActive,
                "startedAt": started,
                "time": Date().timeIntervalSince1970
            ]
            if let origin { payload["origin"] = origin }
            if let src = pendingTextPolishSource { payload["sourceText"] = src }
            if let rawSrc = pendingTextPolishRawText { payload["rawSourceText"] = rawSrc }
            if !pendingTextPolishStyle.rawValue.isEmpty { payload["polishStyle"] = pendingTextPolishStyle.rawValue }
            sharedDefaults.set(payload, forKey: persistedProcessingTaskKey)
        } else if let sid = hostBridgeSessionID {
            var payload: [String: Any] = [
                "kind": "hostVoice",
                "id": sid,
                "isTextPolish": false,
                "startedAt": started,
                "time": Date().timeIntervalSince1970
            ]
            if let origin { payload["origin"] = origin }
            sharedDefaults.set(payload, forKey: persistedProcessingTaskKey)
        }
    }

    private func clearPersistedProcessingTask() {
        sharedDefaults.removeObject(forKey: persistedProcessingTaskKey)
    }

    private func scheduleProxyWaitTimeout(id: String, expectedGeneration: Int) {
        proxyPingTimer?.invalidate()
        let elapsed = processingStartedAt > 0 ? max(0, Date().timeIntervalSince1970 - processingStartedAt) : 0
        let remaining = max(5.0, 45.0 - elapsed)
        proxyPingTimer = Timer.scheduledTimer(withTimeInterval: remaining, repeats: false) { [weak self] _ in
            guard let self, self.generation == expectedGeneration, self.proxyRequestID == id, self.phase == .processing else { return }
            self.cancelActiveProxyRequest()
            self.clearPersistedProcessingTask()
            self.fail("转写超时，请检查电脑连接")
        }
    }

    private func resumePreservedProcessingIfNeeded() {
        showingVoice = !textPolishActive
        let now = Date().timeIntervalSince1970
        let elapsed = processingStartedAt > 0 ? max(0, now - processingStartedAt) : 0
        let remaining = max(5.0, 45.0 - elapsed)
        if let pid = proxyRequestID {
            if proxyAcked || textPolishActive {
                scheduleProxyWaitTimeout(id: pid, expectedGeneration: generation)
            }
            handleProxyResponseNotification()
        } else if let sid = hostBridgeSessionID {
            let current = generation
            hostProcessingTimeout?.invalidate()
            hostProcessingTimeout = Timer.scheduledTimer(withTimeInterval: remaining, repeats: false) { [weak self] _ in
                guard let self, self.generation == current, self.hostBridgeSessionID == sid, self.phase == .processing else { return }
                self.hostBridgeSessionID = nil
                self.clearPersistedProcessingTask()
                self.fail("转写超时，请检查电脑连接")
            }
            handleHostVoiceStateNotification()
        }
    }

    private func restorePersistedProcessingTaskIfNeeded() {
        guard hasFullAccess, !secure, phase == .idle, pending == nil else { return }
        guard let saved = sharedDefaults.object(forKey: persistedProcessingTaskKey) as? [String: Any],
              let kind = saved["kind"] as? String,
              let id = saved["id"] as? String, !id.isEmpty,
              let stamp = saved["time"] as? Double else {
            return
        }
        let age = Date().timeIntervalSince1970 - stamp
        guard age >= 0 && age <= Self.persistedProcessingMaxAgeSeconds else {
            clearPersistedProcessingTask()
            return
        }
        let isTextPolish = saved["isTextPolish"] as? Bool ?? false
        let savedOrigin = saved["origin"] as? String
        let savedSourceText = saved["sourceText"] as? String
        let savedRawSourceText = saved["rawSourceText"] as? String
        let savedPolishStyle = PolishStyle.from(rawValue: saved["polishStyle"] as? String ?? "")
        let startedAt = saved["startedAt"] as? Double ?? stamp
        generation += 1
        let current = generation
        origin = savedOrigin
        textPolishActive = isTextPolish
        pendingTextPolishSource = savedSourceText
        pendingTextPolishRawText = savedRawSourceText
        pendingTextPolishStyle = savedPolishStyle
        processingStartedAt = startedAt
        phase = .processing
        showingVoice = !isTextPolish
        inlineTracker.reset()
        voicePopQueue.reset()
        let nowUptime = ProcessInfo.processInfo.systemUptime
        if isTextPolish {
            voicePopQueue.enterPolishing(aiModel: nil, now: nowUptime)
        } else {
            voicePopQueue.enterTranscribing(rawText: nil, now: nowUptime)
        }
        if kind == "proxy" {
            proxyRequestID = id
            proxyAudioPath = nil
            proxyAcked = true
            lastProxySeq = -1
            proxyLastDraft = ""
            proxyFallback = nil
            proxyOnEvent = { [weak self] event in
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
                        self.textPolishPreview += chunk
                        self.updateTextPolishStrip()
                    } else {
                        self.voicePopQueue.appendPolishDelta(chunk, now: now)
                        self.driveVoicePopStep()
                        self.render()
                    }
                }
            }
            proxyOnDone = { [weak self] result in
                guard let self, self.generation == current else { return }
                self.invalidateVoiceTimers()
                self.clearPersistedProcessingTask()
                self.phase = .idle
                guard self.hasFullAccess, !self.secure else { self.reject(); return }
                guard let result, !result.text.isEmpty else {
                    self.fail("请检查电脑连接")
                    return
                }
                if isTextPolish {
                    self.completeTextPolish(result, context: savedOrigin)
                } else {
                    let raw = result.rawText ?? (self.voicePopQueue.rawText.isEmpty ? nil : self.voicePopQueue.rawText)
                    let model = result.aiModel ?? (self.voicePopQueue.aiModel.isEmpty ? nil : self.voicePopQueue.aiModel)
                    self.deliver(result.text, context: savedOrigin, rawText: raw, aiModel: model, polished: result.polished)
                }
            }
            scheduleProxyWaitTimeout(id: id, expectedGeneration: current)
            handleProxyResponseNotification()
        } else if kind == "hostVoice" {
            hostBridgeSessionID = id
            lastHostBridgeSeq = -1
            let remaining = max(5.0, 45.0 - max(0, Date().timeIntervalSince1970 - startedAt))
            hostProcessingTimeout?.invalidate()
            hostProcessingTimeout = Timer.scheduledTimer(withTimeInterval: remaining, repeats: false) { [weak self] _ in
                guard let self, self.generation == current, self.hostBridgeSessionID == id, self.phase == .processing else { return }
                self.hostBridgeSessionID = nil
                self.clearPersistedProcessingTask()
                self.fail("转写超时，请检查电脑连接")
            }
            handleHostVoiceStateNotification()
        } else {
            clearPersistedProcessingTask()
            phase = .idle
            showingVoice = false
        }
    }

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
                if !endpoints.isEmpty {
                    self.lastVerifiedRoutesAt = ProcessInfo.processInfo.systemUptime
                    self.lastVerifiedConfigRevision = self.lastConfigRevision
                    self.forceNextRouteRefresh = false
                    self.saveWarmRouteCache()
                }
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
            let interval = self.host == nil ? 1.0 : Self.routeFreshnessWindowSeconds
            self.retry = Timer.scheduledTimer(withTimeInterval: interval, repeats: false) { [weak self] _ in
                guard let self, self.visible else { return }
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

    // Base pack downloads (44 MiB) are intentionally excluded from the .appex extension process
    // to stay well under iOS Keyboard Extension Jetsam memory limits. The Host App owns syncing
    // into the App Group container; this extension only runs zero-network refreshPacks().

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
        let canCheck = !secure && phase == .idle && hasFullAccess && canUseAIPolish &&
            pending == nil && !session.composing
        guard canCheck else {
            topStrip.setPolishVisible(false, animated: visible)
            return
        }
        let hasContext: Bool
        if let cached = cachedPolishHasContext {
            hasContext = cached
        } else {
            hasContext = hasFastPolishContext()
            cachedPolishHasContext = hasContext
        }
        topStrip.setPolishVisible(hasContext, animated: visible)
    }

    private func prepareForTextPolish() -> Bool {
        guard visible, view.window != nil, !secure, !session.composing, queued.isEmpty else { return false }
        guard sameDocument else {
            resetTyping(newField: true, clearProxyMarkedText: false)
            return false
        }
        cancelTyping()
        aiPredict.cancel()
        cancelAIProxyRequest()
        _ = session.send(.reset)
        topStrip.englishSuggestions.cancel()
        if candidateExpanded { setCandidateExpanded(false, animated: false) }
        if drawerOpen { setDrawerOpen(false) }
        rememberDocument()
        return true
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
        if isHostProxyFresh(), let proxy = hostProxyState {
            if t.sttLabel.isEmpty && !proxy.sttLabel.isEmpty { t.sttLabel = proxy.sttLabel }
            if t.aiConfigured == nil && proxy.aiConfiguredKnown { t.aiConfigured = proxy.aiConfigured }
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
        fireLightFeedback(intensity: 0.5)
        render()
    }

    private func redoVoice() {
        guard phase == .recording, !secure, hasFullAccess, !hosts.isEmpty else { return }
        triggerSoftVoiceHaptic()
        generation += 1
        expiry?.invalidate()
        invalidateVoiceTimers()
        cancelActiveProxyRequest()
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
        showingVoice = pending != nil || (!textPolishActive && (showingVoice || phase != .idle))
        if showingVoice {
            if candidateExpanded { setCandidateExpanded(false, animated: false) }
            grid.suspend()
        }
        grid.isHidden = showingVoice || drawerOpen || candidateExpanded
        voiceDeck.isHidden = !showingVoice || drawerOpen
        drawerPanel.isHidden = !drawerOpen
        candidateGrid.isHidden = !candidateExpanded || showingVoice || drawerOpen
        if textPolishActive && pending == nil {
            syncTopStripMode()
            updatePolish()
            return
        }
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
        let guideTitle = needsVoiceArm ? "开启麦克风" : "打开主 App"
        let guideA11y = !hasFullAccess ? "打开主 App，键盘需完全访问"
            : hosts.isEmpty ? "打开主 App 配对电脑"
            : needsVoiceArm ? "前往 Mypeless 开启麦克风"
            : "打开主 App 录音"

        let proxyFresh = isHostProxyFresh()
        let deckState = VoiceDeckView.State(
            phase: deckPhase,
            stageMode: recoveryInfo.stageMode,
            hasFullAccess: hasFullAccess,
            hasHosts: !hosts.isEmpty,
            hostCount: hosts.count,
            hostName: label,
            isConnected: route != nil || proxyFresh,
            isDiscovering: discovery != nil,
            isLocalRoute: route?.local ?? false,
            isHostProxy: proxyFresh,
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
        if needsVoiceArm && phase == .idle { return "需开启麦克风" }
        if needsGuide { return "需要设置" }
        if recording {
            let elapsed = max(0, Int(Date().timeIntervalSince(started)))
            let clock = String(format: "%02d:%02d", elapsed / 60, elapsed % 60)
            let prefix = host == nil ? "离线录音 · " : "正在听 · "
            return prefix + clock
        }
        if phase == .opening { return "开启中…" }
        if phase == .processing {
            if buffered != nil { return "等待连接" }
            if voicePopQueue.stage == .transcribing { return "语音转写中…" }
            if voicePopQueue.stage == .polishing {
                return VoicePopQueue.formatPolishingStatus(voicePopQueue.aiModel, maxCols: voicePopQueue.canSkipPolish ? 16 : 22)
            }
            return "正在处理"
        }
        let proxyFresh = isHostProxyFresh()
        if proxyFresh {
            if canUseAIPolish { return "宿主通道 · AI" }
            return (hostProxyState?.aiConfiguredKnown == true) ? "宿主通道 · 无AI" : "宿主通道"
        }
        guard let route else { return discovery != nil ? "探测中…" : "离线" }
        return route.ai == nil ? "直连 · AI未知" : route.ai == true ? "直连 · AI" : "直连 · 无AI"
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
                        ? "点下方按钮将打开 Mypeless 开启麦克风并自动返回，之后即可直接语音输入。"
                        : "当前麦克风暂不可用，可轻点下方按钮前往 Mypeless 开启麦克风。"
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
        if phase == .processing && voicePopQueue.stage == .polishing && !voicePopQueue.polishedDraft.isEmpty {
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
                st = "离线录音中 · 恢复连接后自动转写"
            } else if resolvedMode == .liveCaption {
                st = inlineTracker.inlineEligible ? "实时出字 · 同步写入输入框" : "实时转写中"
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
                stageStatus: message ?? "正在开启麦克风…", stageWarning: false, stageSpark: false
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
        let idleStatus = "就绪 · 轻点下方开始说话"
        return DeckStageContent(
            stageMode: .spectrum, recoveryHeader: nil,
            transcriptText: "", transcriptTone: .placeholder,
            stageStatus: idleStatus, stageWarning: false, stageSpark: false
        )
    }

    private static func isClock(_ message: String) -> Bool {
        ["正在听 · ", "离线录音 · ", "缓存中 · ", "录音中 · "].contains(where: message.hasPrefix) || (message.count == 5 && message.dropFirst(2).first == ":")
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
        fireLightFeedback(intensity: 0.30)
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

    private func armRevertToRaw(
        finalText: String,
        rawText: String?,
        aiModel: String?,
        polished: Bool,
        appliedStyle: PolishStyle = .natural,
        allowSameText: Bool = false
    ) {
        dismissRevertToRaw(syncStrip: false)
        let now = ProcessInfo.processInfo.systemUptime
        guard let state = RevertToRawState.make(
            finalText: finalText,
            rawText: rawText,
            polished: polished,
            aiModel: aiModel,
            documentID: textDocumentProxy.documentIdentifier,
            now: now,
            allowSameText: allowSameText,
            appliedStyleRaw: appliedStyle.rawValue
        ) else { return }
        revertToRawState = state
        topStrip.setRevertToRawVisible(true, appliedStyle: appliedStyle, sameText: state.isSameText)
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
        if state.isSameText {
            dismissRevertToRaw(syncStrip: false)
            updatePolish()
            syncTopStripMode()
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
        cancelActiveProxyRequest()
        clearPersistedProcessingTask()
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
            let skipNotif = HostVoiceBridgeSpec.skipPolishNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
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
        cancelActiveProxyRequest()
        clearPersistedProcessingTask()
        submission?.cancel(); submission = nil
        buffered = nil
        if phase != .idle { closeCapture() }
        phase = .idle
        liveText = ""
        textPolishActive = false
        textPolishPreview = ""
        pendingTextPolishSource = nil
        pendingTextPolishRawText = nil
        pendingTextPolishStyle = .natural
        processingStartedAt = 0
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
        fireLightFeedback()
        reject()
    }

    @objc private func reject() {
        generation += 1
        expiry?.invalidate()
        invalidateVoiceTimers()
        cancelActiveProxyRequest()
        clearPersistedProcessingTask()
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
        pendingTextPolishSource = nil
        pendingTextPolishRawText = nil
        pendingTextPolishStyle = .natural
        processingStartedAt = 0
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

    private func updateTextPolishStrip() {
        topStrip.updateTextPolishing(status: pendingTextPolishStyle.label + "润色中…", preview: textPolishPreview)
    }

    private func handleCancelTextPolish() {
        guard textPolishActive || polishNoticeTimer != nil else { return }
        cancelTextPolish(clearProxy: true)
        syncTopStripMode()
        updatePolish()
    }

    private func cancelTextPolish(clearProxy: Bool) {
        polishNoticeTimer?.invalidate()
        polishNoticeTimer = nil
        topStrip.polishingMotionSuspended = !visible
        guard textPolishActive else { return }
        generation += 1
        submission?.cancel()
        submission = nil
        if clearProxy { cancelActiveProxyRequest() }
        clearPersistedProcessingTask()
        invalidateVoiceTimers()
        textPolishActive = false
        textPolishPreview = ""
        pendingTextPolishSource = nil
        pendingTextPolishRawText = nil
        pendingTextPolishStyle = .natural
        processingStartedAt = 0
        phase = .idle
        showingVoice = false
        voicePopQueue.reset()
        cachedPolishHasContext = nil
    }

    private func showPolishNotice(_ message: String) {
        cancelTextPolish(clearProxy: true)
        guard visible else { return }
        topStrip.polishingMotionSuspended = true
        topStrip.updateTextPolishing(status: message, preview: nil)
        polishNoticeTimer = Timer.scheduledTimer(withTimeInterval: 1.8, repeats: false) { [weak self] _ in
            self?.handleCancelTextPolish()
        }
        syncTopStripMode()
    }

    private func completeTextPolish(_ result: IMEStreamResult, context: String?) {
        let source = pendingTextPolishSource
        let raw = pendingTextPolishRawText ?? source
        let style = pendingTextPolishStyle
        cancelTextPolish(clearProxy: true)
        let proxy = textDocumentProxy
        let hasSelection = proxy.selectedText?.isEmpty == false
        // A previous result may span multiple lines or cover only the suffix of a line.
        let current = hasSelection ? proxy.selectedText : proxy.documentContextBeforeInput
        guard let context, context == fingerprint, let source, !source.isEmpty,
              hasSelection ? current == source : current?.hasSuffix(source) == true else {
            pending = result.text
            pendingMeta = (raw, result.aiModel, raw != nil && result.text != raw)
            render()
            return
        }
        if hasSelection || result.text != source {
            selfEditUntil = ProcessInfo.processInfo.systemUptime + 0.25
            if !hasSelection {
                for _ in source { proxy.deleteBackward() }
            }
            proxy.insertText(result.text)
        }
        let original = raw ?? source
        armRevertToRaw(finalText: result.text, rawText: original, aiModel: result.aiModel,
                       polished: result.text != original, appliedStyle: style, allowSameText: true)
        topStrip.englishSuggestions.cancel()
        rememberDocument()
        grid.syncAutoCapitalization()
        syncTopStripMode()
        updatePolish()
    }

    @objc private func polish() {
        polish(style: .natural)
    }

    private func polish(style: PolishStyle) {
        topStrip.dismissPolishStylePicker()
        dismissRevertToRaw(syncStrip: false)
        guard phase == .idle, pending == nil, canUseAIPolish, hasFullAccess, prepareForTextPolish() else { return }
        generation += 1
        guard let text = polishSource, !text.isEmpty, fingerprint != nil else {
            showPolishNotice("请将光标移到文字末尾")
            return
        }
        liveText = ""
        origin = fingerprint
        inlineTracker.reset()
        voicePopQueue.reset()
        textPolishActive = true
        submit(text: text, rawSourceText: text, polishStyle: style)
    }

    private func repolishFromRevert(style: PolishStyle) {
        guard visible, !secure, phase == .idle, pending == nil, canUseAIPolish, hasFullAccess,
              let state = revertToRawState else {
            dismissRevertToRaw()
            return
        }
        guard state.resolveRevert(
            currentDocumentID: textDocumentProxy.documentIdentifier,
            beforeInput: textDocumentProxy.documentContextBeforeInput,
            hasSelection: textDocumentProxy.selectedText?.isEmpty == false,
            now: ProcessInfo.processInfo.systemUptime
        ) != nil else {
            dismissRevertToRaw()
            return
        }
        let rawText = state.rawText
        let previousFinalText = state.finalText
        dismissRevertToRaw(syncStrip: false)
        guard prepareForTextPolish() else { return }
        generation += 1
        guard fingerprint != nil else {
            showPolishNotice("请将光标移到文字末尾")
            return
        }
        liveText = ""
        origin = fingerprint
        inlineTracker.reset()
        voicePopQueue.reset()
        textPolishActive = true
        submit(text: previousFinalText, rawSourceText: rawText, polishStyle: style)
    }

    private func submit(text: String? = nil, rawSourceText: String? = nil, polishStyle: PolishStyle = .natural,
                        pcm: Data? = nil, shared: String? = nil) {
        guard hasFullAccess else { fail("请检查完全访问权限"); return }
        if shared != nil && host == nil { fail("请检查电脑连接"); return }
        generation += 1
        let current = generation, context = origin
        let isTextPolish = text != nil
        let requestText = rawSourceText ?? text
        textPolishActive = isTextPolish
        textPolishPreview = ""
        pendingTextPolishSource = text
        pendingTextPolishRawText = requestText
        pendingTextPolishStyle = polishStyle
        processingStartedAt = Date().timeIntervalSince1970
        clearPersistedProcessingTask()
        phase = .processing
        if isTextPolish {
            voicePopQueue.enterPolishing(aiModel: nil, now: ProcessInfo.processInfo.systemUptime)
            render("AI 润色中…")
        } else {
            voicePopQueue.enterTranscribing(rawText: nil, now: ProcessInfo.processInfo.systemUptime)
            driveVoicePopStep(forceInlineSync: true)
            render()
        }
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
                    self.textPolishPreview += chunk
                    self.updateTextPolishStrip()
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
            self.clearPersistedProcessingTask()
            self.invalidateVoiceTimers()
            self.phase = .idle
            self.retry?.invalidate()
            if let result, !result.telemetry.isEmpty {
                self.liveTelemetryPatch.merge(result.telemetry)
            }
            if result == nil || result?.text.isEmpty == true {
                self.forceNextRouteRefresh = true
                self.refreshRoutes()
            } else if !self.isRouteCacheFresh(revision: self.lastConfigRevision) {
                self.refreshRoutes()
            }
            guard self.hasFullAccess, !self.secure else { self.reject(); return }
            guard let result, !result.text.isEmpty else { self.fail("请检查电脑连接"); return }
            if isTextPolish {
                self.completeTextPolish(result, context: context)
            } else {
                let raw = result.rawText ?? (self.voicePopQueue.rawText.isEmpty ? nil : self.voicePopQueue.rawText)
                let model = result.aiModel ?? (self.voicePopQueue.aiModel.isEmpty ? nil : self.voicePopQueue.aiModel)
                self.finishVoiceDelivery(finalText: result.text, rawText: raw, aiModel: model, polished: result.polished)
            }
        }
        let runDirect: () -> Void = { [weak self] in
            guard let self, self.generation == current else { return }
            guard let host = self.host else {
                self.phase = .idle
                self.fail("请检查电脑连接")
                return
            }
            if let shared {
                self.submission = IMECompute().sharedStream(host, "stop", id: shared, onEvent: handleEvent, onTelemetry: handleTelemetry, done: complete)
            } else {
                self.submission = IMECompute().sendStream(host, text: requestText, audio: pcm, polishStyle: polishStyle.rawValue, onEvent: handleEvent, onTelemetry: handleTelemetry, done: complete)
            }
        }
        if shared == nil && isHostProxyFresh() {
            // Host compute proxy is confirmed fresh online: try it first (300ms ping ack),
            // falling back to direct HTTP Keep-Alive on timeout/offline.
            // When host proxy is unavailable/suspended, skip this branch entirely (0ms direct HTTP).
            cancelActiveProxyRequest()
            let pid = "kb-\(UUID().uuidString)"
            var tempURL: URL?
            if let pcm {
                tempURL = IMEStore.writeTempProxyAudio(pcm, id: pid)
                if tempURL == nil {
                    // Without App Group container, never write PCM into Shared Keychain; fall back directly.
                    runDirect()
                    return
                }
            }
            var reqPayload: [String: Any] = [
                "id": pid,
                "op": text != nil ? "polish" : "dictate",
                "scene": "auto",
                "appName": "Mypeless Keyboard",
                "deviceName": mypelessDeviceName(),
                "time": Date().timeIntervalSince1970
            ]
            if let requestText { reqPayload["text"] = requestText }
            if !polishStyle.rawValue.isEmpty { reqPayload["polishStyle"] = polishStyle.rawValue }
            if let tempURL { reqPayload["audioPath"] = tempURL.path; reqPayload["format"] = "pcm16" }
            proxyRequestID = pid
            proxyAudioPath = tempURL?.path
            proxyAcked = false
            lastProxySeq = -1
            proxyLastDraft = ""
            proxyOnEvent = handleEvent
            proxyOnDone = complete
            proxyFallback = { [weak self] in
                guard let self, self.generation == current else { return }
                runDirect()
            }
            let reqNotif = HostVoiceBridgeSpec.proxyRequestNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
            storeQueue.async {
                try? IMEStore.save(reqPayload, account: HostVoiceBridgeSpec.proxyRequestAccount)
                CFNotificationCenterPostNotification(
                    CFNotificationCenterGetDarwinNotifyCenter(),
                    CFNotificationName(reqNotif),
                    nil, nil, true
                )
            }
            proxyPingTimer = Timer.scheduledTimer(withTimeInterval: HostVoiceBridgeSpec.pingTimeoutSeconds, repeats: false) { [weak self] _ in
                guard let self, self.generation == current, self.proxyRequestID == pid, !self.proxyAcked else { return }
                let fb = self.proxyFallback
                self.cancelActiveProxyRequest()
                fb?()
            }
            return
        }
        runDirect()
    }

    private func fail(_ reason: String) {
        if textPolishActive {
            forceNextRouteRefresh = true
            showPolishNotice(reason.contains("超时") ? "润色超时，请重试" : reason)
            return
        }
        if voiceTapAtUptime > 0 {
            let elapsedMs = Int((ProcessInfo.processInfo.systemUptime - voiceTapAtUptime) * 1000)
            NSLog("[MypelessMicTiming] scenario=fromIME event=rollback elapsed=%dms", elapsedMs)
            voiceTapAtUptime = 0
            voiceLiveLogged = false
        }
        UINotificationFeedbackGenerator().notificationOccurred(.error)
        invalidateVoiceTimers()
        clearPersistedProcessingTask()
        if reason.contains("连接") || reason.contains("离线") || reason.contains("超时") {
            forceNextRouteRefresh = true
        }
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
        if let activeHostID,
           let matched = hosts.first(where: { $0["computeToken"].flatMap { $0 as? String }.map { IMEStore.matchesHostID($0, id: activeHostID) } ?? false }) {
            return matched
        }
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
                self.feedbackMessage = "请轻点下方按钮，或切换到 Mypeless 开启麦克风"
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
        // Optimistic UI + haptic immediately on tap (0ms feedback, rollback in fail() if start fails).
        triggerSoftVoiceHaptic()
        voiceTapAtUptime = ProcessInfo.processInfo.systemUptime
        voiceLiveLogged = false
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
        render("正在开启麦克风…")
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
            self.render("正在听 · 00:00")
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
        let pingNotif = HostVoiceBridgeSpec.pingNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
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

        let startNotif = HostVoiceBridgeSpec.startNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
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
                self.promptVoiceArm(autoOpen: true, reason: "正在打开 Mypeless 开启麦克风，马上返回…")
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
            self.fallbackToPriority3VoiceArm(reason: "正在打开 Mypeless 开启麦克风，马上返回…")
        }
    }

    private func fallbackToPriority3VoiceArm(reason: String) {
        promptVoiceArm(autoOpen: true, reason: reason)
    }

    private func degrade(_ reason: String = "键盘录音不可用") {
        if phase == .idle { closeCapture(); return }
        if phase == .opening {
            fallbackToPriority3VoiceArm(reason: "正在打开 Mypeless 开启麦克风，马上返回…")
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
                fallbackToPriority3VoiceArm(reason: "正在打开 Mypeless 开启麦克风，马上返回…")
            } else {
                degrade(err.contains("NotAllowed") ? "麦克风权限被拒，请在设置中允许" : "麦克风暂不可用，请重试")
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
            render(host == nil ? "离线录音 · 00:00" : "正在听 · 00:00")
        }
        audio.append(bytes.prefix(60 * 32000 - audio.count))
        updateWave(rms)
        if audio.count >= 60 * 32000 { stopAtLimit() }
    }

    private func stopHostVoiceRecording(sessionID: String) {
        clock?.invalidate(); clock = nil
        hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
        processingStartedAt = Date().timeIntervalSince1970
        phase = .processing
        voicePopQueue.enterTranscribing(rawText: nil, now: ProcessInfo.processInfo.systemUptime)
        driveVoicePopStep(forceInlineSync: true)
        render()

        let cmd: [String: Any] = [
            "action": "stop",
            "sessionId": sessionID,
            "time": Date().timeIntervalSince1970
        ]
        let stopNotif = HostVoiceBridgeSpec.stopNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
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
            promptVoiceArm(autoOpen: false, reason: "语音服务已休眠，点一下重新开启")
            return
        }
        guard stateSid == sid else { return }
        let seq = state["seq"] as? Int ?? 0
        guard seq >= lastHostBridgeSeq else { return }
        lastHostBridgeSeq = seq
        if statePhase == "recording", !voiceLiveLogged, voiceTapAtUptime > 0 {
            voiceLiveLogged = true
            let elapsedMs = Int((ProcessInfo.processInfo.systemUptime - voiceTapAtUptime) * 1000)
            NSLog("[MypelessMicTiming] scenario=fromIME event=micLive elapsed=%dms", elapsedMs)
        }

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
                render("正在听 · 00:00")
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
            clearPersistedProcessingTask()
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
            clearPersistedProcessingTask()
            if err == "not_armed" || err == "disarmed" {
                hostVoiceArmed = false
                topStrip.setVoiceArmed(false)
                if phase == .opening && !triedLocalCaptureInAttempt {
                    beginLocalCapture()
                    return
                }
                promptVoiceArm(autoOpen: false, reason: "语音服务已休眠，点一下重新开启")
            } else {
                fail(err.isEmpty ? "语音处理失败，请重试" : err)
            }
        case "cancelled":
            hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
            hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
            clock?.invalidate(); clock = nil
            hostBridgeSessionID = nil
            clearPersistedProcessingTask()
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
                promptVoiceArm(autoOpen: false, reason: "开启超时，点一下重新开启")
            }
        } else if sharedID != nil && Date().timeIntervalSince(lastChunk) > 9 {
            dictate()
        } else if hostBridgeSessionID != nil && Date().timeIntervalSince(lastChunk) > 10 {
            hostVoiceArmed = false
            topStrip.setVoiceArmed(false)
            promptVoiceArm(autoOpen: false, reason: "语音服务已中断，点一下重新开启")
        } else if web != nil && Date().timeIntervalSince(lastChunk) > 6 {
            degrade("录音已中断")
        } else if elapsed >= 60 { stopAtLimit() }
        else {
            if sharedID != nil || web != nil {
                requestPreview()
            }
            let prefix = host == nil ? "离线录音 · " : "正在听 · "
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

    private func closeCapture(cancelHostSession: Bool = true) {
        clock?.invalidate(); clock = nil
        hostPingTimer?.invalidate(); hostPingTimer = nil
        awaitingHostPing = false
        localCaptureWatchdog?.invalidate(); localCaptureWatchdog = nil
        hostStartAckTimer?.invalidate(); hostStartAckTimer = nil
        hostProcessingTimeout?.invalidate(); hostProcessingTimeout = nil
        if cancelHostSession {
            if let sharedID, let host { IMECompute().shared(host, "cancel", id: sharedID) }
            sharedID = nil
            if let sid = hostBridgeSessionID {
                hostBridgeSessionID = nil
                let cmd: [String: Any] = [
                    "action": "cancel",
                    "sessionId": sid,
                    "time": Date().timeIntervalSince1970
                ]
                let cancelNotif = HostVoiceBridgeSpec.cancelNotification(bundleID: Bundle.main.bundleIdentifier) as CFString
                storeQueue.async {
                    try? IMEStore.save(cmd, account: HostVoiceBridgeSpec.commandAccount)
                    CFNotificationCenterPostNotification(
                        CFNotificationCenterGetDarwinNotifyCenter(),
                        CFNotificationName(cancelNotif),
                        nil, nil, true
                    )
                }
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
    static let imeConfigUpdated = Notification.Name("mypeless.ime.config.updated")
    static let imeProxyResponse = Notification.Name("mypeless.ime.proxy.response")
    static let imeProxyStateUpdated = Notification.Name("mypeless.ime.proxy.state.updated")
    static let imeBasePacksUpdated = Notification.Name("mypeless.ime.basepacks.updated")
}
