import UIKit

// Outer narrow-edge snapper for the embedded keyboard body area, deferring
// to topStrip (candidate bar / English suggestions / toolbar) and one-handed rail buttons.
private final class EmbeddedBodyContainerView: UIView {
    weak var edgeSnapGrid: KeyboardGrid?
    weak var stripView: UIView?

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard !isHidden, alpha > 0.01, isUserInteractionEnabled else { return nil }
        if let hit = super.hitTest(point, with: event), hit !== self {
            return hit
        }
        guard let grid = edgeSnapGrid, !grid.isHidden, grid.alpha > 0.01 else { return nil }
        let ptInGrid = convert(point, to: grid)
        if ptInGrid.y < 0, let strip = stripView, !strip.isHidden, strip.alpha > 0.01 {
            let ptInStrip = convert(point, to: strip)
            if strip.hitTest(ptInStrip, with: event) != nil {
                return nil
            }
        }
        return grid.edgeSnapHitTest(ptInGrid, allowTop: true)
    }
}

// Hosts the native Mypeless keyboard (TopStripView + DrawerPanelView + CandidateGridPanel +
// KeyboardGrid + OneHandedRail + KeyPopupView) docked flush to the bottom of the host UIWindow,
// reusing the exact shared PinyinWorker, ExternalPackLoader, UserLexiconStore, and KeyboardLayoutSpec.
final class EmbeddedKeyboardHostView: UIView, UIGestureRecognizerDelegate {
    private let oneHandedDefaultsKey = "mypeless.ime.oneHandedMode"
    private let topEdgeSwipeZoneHeight: CGFloat = 28
    private let swipeDismissMinDistance: CGFloat = 36
    private let blurView = UIVisualEffectView(effect: UIBlurEffect(style: .systemChromeMaterial))
    private let topHairline = UIView()
    private let contentStack = UIView()
    private let topStrip = TopStripView()
    private let bodyContainer = EmbeddedBodyContainerView()

    private let drawerPanel = DrawerPanelView()
    private let candidateGrid = CandidateGridPanel()
    private let keyboardGrid = KeyboardGrid()
    private let oneHandedRail = UIView()
    private let oneHandedRestoreButton = UIButton(type: .system)
    private let oneHandedFlipButton = UIButton(type: .system)
    private let popupOverlay = KeyPopupView()

    private let worker = PinyinWorker(packBundle: PinyinWorker.resolveAppexBundle())
    private let packLoader = ExternalPackLoader()
    private let aiPredict = AIPredictController()
    private let lexiconQueue = DispatchQueue(label: "mypeless.embedded.lexicon", qos: .utility)
    private let lightFeedback = UIImpactFeedbackGenerator(style: .light)
    private var lexiconStore: UserLexiconStore?
    private var supplementaryLexicon = SupplementaryLexicon.empty
    private var backgroundObserver: NSObjectProtocol?
    private var aiRouteTask: IMERouteTask?
    private var aiRoute: IMEEndpoint?
    private var aiRouteCheckedAt: TimeInterval = 0

    private var session = PinyinSession()
    private var heightPreset: KeyboardHeightPreset = .standard
    private var oneHandedMode: OneHandedMode = .off
    private var isDark = false
    private var mirrorMode = false
    private var secureField = false
    private var contextBefore = ""
    private var returnKeyTitle = "换行"
    private var returnKeyIsAction = false
    private var directEnglishBuffer = ""
    private var drawerOpen = false
    private var expandedCandidates = false
    private var hitLimit = false
    private var decodeTask: Task<Void, Never>?
    private var activeDecodeID = 0
    private var decodeWatchdog: DispatchWorkItem?
    private var queuedEvents = [PinyinSession.Event]()
    private var lastReportedHeight: CGFloat = -1

    var onMetricsChanged: ((_ visible: Bool, _ contentHeight: CGFloat) -> Void)?
    var onEvent: ((_ payload: [String: Any]) -> Void)?

    private var sharedDefaults: UserDefaults {
        if let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let suite = UserDefaults(suiteName: group) {
            return suite
        }
        return .standard
    }

    override init(frame: CGRect) {
        super.init(frame: frame)
        self.isMultipleTouchEnabled = true
        self.isExclusiveTouch = false
        bodyContainer.isMultipleTouchEnabled = true
        bodyContainer.isExclusiveTouch = false
        clipsToBounds = false
        backgroundColor = .clear

        oneHandedMode = OneHandedMode(rawValue: sharedDefaults.integer(forKey: oneHandedDefaultsKey)) ?? .off

        blurView.layer.cornerRadius = 0
        blurView.clipsToBounds = true
        addSubview(blurView)

        topHairline.backgroundColor = Palette.divider
        topHairline.alpha = 0.35
        topHairline.isUserInteractionEnabled = false
        addSubview(topHairline)

        contentStack.isMultipleTouchEnabled = true
        contentStack.isExclusiveTouch = false
        contentStack.backgroundColor = .clear
        contentStack.clipsToBounds = false
        addSubview(contentStack)

        topStrip.embeddedMode = true
        topStrip.onToggleDrawer = { [weak self] in self?.toggleDrawer() }
        topStrip.onStartVoice = { [weak self] in self?.emitEvent(["action": "voiceStart"]) }
        topStrip.onReturnFromSuggestions = { [weak self] in self?.returnToIdleToolbar() }
        topStrip.candidateBar.send = { [weak self] event in self?.handleSessionEvent(event) }
        topStrip.candidateBar.onToggleExpand = { [weak self] in self?.toggleExpandedCandidates() }
        topStrip.candidateBar.onPreeditCursorTap = { [weak self] displayOffset in
            self?.handlePreeditCursorTap(displayOffset)
        }
        topStrip.englishSuggestions.offlineSuggest = { [weak self] word in
            guard let self else { return [] }
            return await self.worker.suggestEnglish(word)
        }
        topStrip.englishSuggestions.lexiconLookup = { [weak self] word in
            guard let self else { return .empty }
            return self.supplementaryLexicon.match(word, secure: self.secureField)
        }
        topStrip.englishSuggestions.pick = { [weak self] word, prefix in
            self?.applyEnglishSuggestion(word, prefix: prefix)
        }
        topStrip.englishSuggestions.onAvailabilityChanged = { [weak self] _ in
            self?.syncTopStripMode()
        }
        contentStack.addSubview(topStrip)

        bodyContainer.backgroundColor = .clear
        bodyContainer.clipsToBounds = false
        bodyContainer.edgeSnapGrid = keyboardGrid
        bodyContainer.stripView = topStrip
        contentStack.addSubview(bodyContainer)

        keyboardGrid.embeddedMode = true
        keyboardGrid.embeddedShowsGlobe = true
        keyboardGrid.popupOverlay = popupOverlay
        keyboardGrid.send = { [weak self] event in self?.handleSessionEvent(event) }
        keyboardGrid.onEmbeddedGlobeTap = { [weak self] in
            self?.emitEvent(["action": "switchSystem"])
        }
        keyboardGrid.embeddedContextBefore = { [weak self] in
            self?.effectiveEnglishContext()
        }
        keyboardGrid.embeddedReturnKeyDisplay = { [weak self] in
            guard let self else {
                return InputFieldProfile.ReturnKeyDisplay(title: "换行", isAction: false)
            }
            return InputFieldProfile.ReturnKeyDisplay(title: self.returnKeyTitle, isAction: self.returnKeyIsAction)
        }
        keyboardGrid.onDoubleSpacePeriod = { [weak self] in
            guard let self else { return }
            self.directEnglishBuffer = ""
            self.topStrip.englishSuggestions.cancel()
            self.emitEvent(["action": "delete"])
            self.emitEvent(["action": "commit", "text": ". "])
        }
        keyboardGrid.onTrackpadChanged = { [weak self] active in
            guard let self else { return }
            if active {
                if self.expandedCandidates { self.setExpandedCandidates(false) }
                if self.drawerOpen { self.setDrawerOpen(false) }
            } else {
                self.refreshEnglishSuggestions()
            }
            if self.session.composing {
                self.emitPreedit(self.session.preedit, cursor: self.session.fullDisplayCursorOffset())
                self.refreshCandidates()
            }
            self.syncTopStripMode()
        }
        keyboardGrid.onMoveCursor = { [weak self] delta in
            guard let self else { return false }
            if self.session.composing && self.session.enabled && !self.secureField {
                guard self.session.moveCursor(delta: delta) else { return false }
                self.emitPreedit(self.session.preedit, cursor: self.session.fullDisplayCursorOffset())
                self.refreshCandidates()
                return true
            }
            self.directEnglishBuffer = ""
            self.topStrip.englishSuggestions.cancel()
            self.emitEvent(["action": "moveCursor", "delta": delta])
            return true
        }
        bodyContainer.addSubview(keyboardGrid)

        setupOneHandedRail()
        bodyContainer.addSubview(oneHandedRail)

        candidateGrid.isHidden = true
        candidateGrid.onPick = { [weak self] index in
            self?.handleSessionEvent(.pickCandidate(index))
        }
        candidateGrid.onDelete = { [weak self] in
            self?.handleSessionEvent(.delete)
        }
        candidateGrid.onCollapse = { [weak self] in
            self?.setExpandedCandidates(false)
        }
        bodyContainer.addSubview(candidateGrid)

        drawerPanel.isHidden = true
        drawerPanel.embeddedMode = true
        drawerPanel.onPaste = { [weak self] in self?.pasteFromDrawer() }
        drawerPanel.onPickPhrase = { [weak self] text in self?.insertCommonPhrase(text) }
        drawerPanel.onCycleOneHanded = { [weak self] in self?.cycleOneHandedMode() }
        drawerPanel.onToggleNumpad = { [weak self] in self?.toggleNumpadFromDrawer() }
        drawerPanel.onDismissKeyboard = { [weak self] in self?.dismissKeyboardFromDrawer() }
        drawerPanel.onPageChanged = { [weak self] _ in self?.syncTopStripMode() }
        bodyContainer.addSubview(drawerPanel)

        lightFeedback.prepare()

        popupOverlay.isUserInteractionEnabled = false
        addSubview(popupOverlay)

        let dismissSwipe = UIPanGestureRecognizer(target: self, action: #selector(handleTopEdgeDismissPan(_:)))
        dismissSwipe.maximumNumberOfTouches = 1
        dismissSwipe.cancelsTouchesInView = false
        dismissSwipe.delaysTouchesBegan = false
        dismissSwipe.delaysTouchesEnded = false
        dismissSwipe.delegate = self
        addGestureRecognizer(dismissSwipe)

        backgroundObserver = NotificationCenter.default.addObserver(
            forName: UIApplication.didEnterBackgroundNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.aiPredict.handleBackgroundOrSecure()
            self?.flushUserLexiconAsync()
        }
        lexiconQueue.async { [weak self] in
            let store = UserLexiconStore()
            DispatchQueue.main.async {
                self?.lexiconStore = store
            }
        }
        Task.detached(priority: .userInitiated) { [worker, packLoader] in
            await worker.prewarmBundledPacks()
            await packLoader.refreshPacks(shared: true, into: worker)
        }
        triggerBasePackSync(allowCloudFallback: true)
    }

    func triggerBasePackSync(
        hostConfig: [String: Any]? = nil,
        allowCloudFallback: Bool = true,
        force: Bool = false,
        completion: (() -> Void)? = nil
    ) {
        Task.detached(priority: .utility) { [worker, packLoader] in
            let resolved = hostConfig ?? IMEStore.load()
            _ = await packLoader.syncBasePacks(
                hostConfig: resolved,
                allowCloudFallback: allowCloudFallback,
                shared: true,
                force: force,
                into: worker
            )
            _ = await packLoader.syncUserDomains(hostConfig: resolved, into: worker)
            await packLoader.syncRecommendedDomains(hostConfig: resolved, into: worker)
            completion?()
        }
    }

    func triggerUserDomainsSync(hostConfig: [String: Any]? = nil, completion: (() -> Void)? = nil) {
        Task.detached(priority: .utility) { [worker, packLoader] in
            let resolved = hostConfig ?? IMEStore.load()
            _ = await packLoader.syncUserDomains(hostConfig: resolved, into: worker)
            completion?()
        }
    }

    func refreshExternalPacks() {
        Task.detached(priority: .utility) { [worker, packLoader] in
            await packLoader.refreshPacks(shared: true, into: worker)
        }
    }

    func isDictSyncing() async -> Bool {
        await packLoader.isSyncing()
    }

    private func isAICandidateEnabled() -> Bool {
        if sharedDefaults.object(forKey: "aiCandidateEnabled") != nil {
            return sharedDefaults.bool(forKey: "aiCandidateEnabled")
        }
        return true
    }

    private func refreshAIRouteIfNeeded(force: Bool = false) {
        let now = ProcessInfo.processInfo.systemUptime
        guard force || aiRoute == nil || (now - aiRouteCheckedAt) >= 30 else { return }
        aiRouteCheckedAt = now
        aiRouteTask?.cancel()
        aiRouteTask = nil
        guard let config = IMEStore.load() else {
            aiRoute = nil
            return
        }
        let deviceID = config["deviceID"] as? String
        let hosts: [[String: Any]] = (config["hosts"] as? [[String: Any]] ?? [config]).map {
            var item = $0
            if let deviceID { item["deviceID"] = deviceID }
            return item
        }
        guard !hosts.isEmpty else {
            aiRoute = nil
            return
        }
        let activeID = (config["activeHostID"] as? String)?.lowercased()
        aiRouteTask = IMECompute().discover(hosts) { [weak self] found in
            guard let self else { return }
            self.aiRouteTask = nil
            let ranked = IMEEndpoint.rankEndpoints(found, activeHostID: activeID)
            self.aiRoute = ranked.first
        }
    }

    private func scheduleAIPredictIfNeeded() {
        guard !isHidden, !secureField else {
            aiPredict.handleBackgroundOrSecure()
            return
        }
        guard let route = aiRoute, route.aiPredictSupported else {
            aiPredict.cancel()
            return
        }
        let ctx = AIPredictController.TriggerContext(
            aiCandidateEnabled: isAICandidateEnabled(),
            effectiveChinese: session.effectiveChinese,
            composing: session.composing,
            secure: secureField,
            voice: false,
            drawerOpen: drawerOpen,
            candidateExpanded: expandedCandidates,
            isTrackpadActive: keyboardGrid.isTrackpadActive,
            isCursorAtEnd: session.isCursorAtEnd,
            raw: session.raw,
            selectedPrefix: session.selected,
            topLocal: Array(session.candidates.prefix(3).map(\.text)),
            contextBefore: contextBefore,
            generation: session.generation,
            canTransport: true
        )
        let routeConfig = route.config
        let hostID = route.tokenID
        aiPredict.schedule(
            context: ctx,
            transport: { request, done in
                let task = IMECompute().predictIMECandidate(
                    routeConfig,
                    rawPinyin: request.rawPinyin,
                    selectedPrefix: request.selectedPrefix,
                    topLocal: request.topLocal,
                    contextBefore: request.contextBefore,
                    hostID: hostID
                ) { result in
                    done(result?.candidates.first?.text)
                }
                return { task?.cancel() }
            },
            onSuggestion: { [weak self] text, gen, raw in
                guard let self,
                      !self.isHidden, !self.secureField, !self.drawerOpen,
                      !self.expandedCandidates, !self.keyboardGrid.isTrackpadActive,
                      self.session.composing, self.session.generation == gen, self.session.raw == raw,
                      !self.topStrip.candidateBar.isUserInteractingOrScrolled else {
                    return
                }
                if self.session.injectAICandidate(text, generation: gen, raw: raw) {
                    self.refreshCandidates()
                }
            }
        )
    }

    deinit {
        if let backgroundObserver {
            NotificationCenter.default.removeObserver(backgroundObserver)
        }
    }

    func setSupplementaryLexicon(_ items: [LexiconItem]) {
        let built = SupplementaryLexicon(items: items)
        supplementaryLexicon = built
        Task.detached(priority: .utility) { [worker] in
            await worker.setLexicon(built)
        }
        if drawerOpen {
            drawerPanel.updatePhrases(built.commonPhrases(secure: secureField))
            refreshDrawerCardState()
        }
        if !secureField && !session.effectiveChinese && !isHidden {
            refreshEnglishSuggestions(force: true)
        }
    }

    private func flushUserLexiconAsync() {
        guard let store = lexiconStore else { return }
        lexiconQueue.async {
            store.flush()
        }
    }

    private func cancelDecodeWatchdog() {
        decodeWatchdog?.cancel()
        decodeWatchdog = nil
    }

    private func armDecodeWatchdogIfNeeded() {
        guard decodeTask != nil, !queuedEvents.isEmpty, decodeWatchdog == nil else { return }
        let expectedDecodeID = activeDecodeID
        let item = DispatchWorkItem { [weak self] in
            guard let self else { return }
            self.decodeWatchdog = nil
            guard self.activeDecodeID == expectedDecodeID,
                  self.decodeTask != nil, !self.queuedEvents.isEmpty else { return }
            // Safety valve (60ms): never stall subsequent typing behind an in-flight decode.
            self.decodeTask?.cancel()
            self.decodeTask = nil
            let pending = self.queuedEvents
            self.queuedEvents.removeAll()
            for ev in pending {
                self.handleSessionEvent(ev)
            }
        }
        decodeWatchdog = item
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.06, execute: item)
    }

    required init?(coder: NSCoder) { fatalError() }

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

    private func setOneHandedMode(_ mode: OneHandedMode) {
        guard oneHandedMode != mode else { return }
        oneHandedMode = mode
        sharedDefaults.set(mode.rawValue, forKey: oneHandedDefaultsKey)
        if drawerOpen {
            refreshDrawerCardState()
        }
        setNeedsLayout()
    }

    private func cycleOneHandedMode() {
        setOneHandedMode(oneHandedMode.next)
        refreshDrawerCardState()
        setDrawerOpen(false)
    }

    private func toggleDrawer() {
        setDrawerOpen(!drawerOpen)
    }

    private func setDrawerOpen(_ open: Bool) {
        guard drawerOpen != open else { return }
        drawerOpen = open
        if open {
            if expandedCandidates {
                expandedCandidates = false
                candidateGrid.stopDeleting()
                candidateGrid.isHidden = true
                topStrip.candidateBar.setExpanded(false, animated: false)
            }
            keyboardGrid.suspend()
            drawerPanel.clearBanner()
            drawerPanel.showPage(.grid, notify: false)
            drawerPanel.updatePhrases(supplementaryLexicon.commonPhrases(secure: secureField))
            refreshDrawerCardState()
            drawerPanel.isHidden = false
            keyboardGrid.isHidden = true
            oneHandedRail.isHidden = true
        } else {
            drawerPanel.clearBanner()
            drawerPanel.isHidden = true
            keyboardGrid.isHidden = expandedCandidates
        }
        setNeedsLayout()
        syncTopStripMode()
    }

    private func refreshDrawerCardState() {
        drawerPanel.updateCardState(
            oneHandedMode: oneHandedMode,
            numpadActive: keyboardGrid.isNumpadPage,
            hasFullAccess: true,
            hasClipboardLink: false,
            phraseCount: supplementaryLexicon.commonPhrases(secure: secureField).count
        )
    }

    private func toggleNumpadFromDrawer() {
        keyboardGrid.toggleNumpad()
        setDrawerOpen(false)
    }

    private func dismissKeyboardFromDrawer() {
        setDrawerOpen(false)
        emitEvent(["action": "hide"])
    }

    private func pasteFromDrawer() {
        guard !secureField else { return }
        guard let raw = UIPasteboard.general.string else {
            lightFeedback.impactOccurred(intensity: 0.45)
            drawerPanel.showBanner("剪贴板暂无可粘贴文字")
            return
        }
        let safeText = Self.capUTF8(raw, maxBytes: 64 * 1024)
        guard !safeText.isEmpty else {
            lightFeedback.impactOccurred(intensity: 0.45)
            drawerPanel.showBanner("剪贴板暂无可粘贴文字")
            return
        }
        insertDrawerText(safeText)
    }

    private func insertCommonPhrase(_ text: String) {
        guard !secureField, !text.isEmpty else { return }
        insertDrawerText(text)
    }

    private func insertDrawerText(_ text: String) {
        if drawerOpen { setDrawerOpen(false) }
        if expandedCandidates { setExpandedCandidates(false) }
        if session.composing {
            _ = session.send(.reset)
            emitPreedit("")
        }
        if !session.effectiveChinese {
            updateDirectEnglishBuffer(committed: text)
        } else {
            directEnglishBuffer = ""
        }
        emitEvent(["action": "commit", "text": text])
        lightFeedback.impactOccurred(intensity: 0.5)
        refreshCandidates()
        if !session.enabled {
            refreshEnglishSuggestions()
        }
        syncTopStripMode()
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

    private func returnToIdleToolbar() {
        guard !session.composing else { return }
        decodeTask?.cancel()
        decodeTask = nil
        cancelDecodeWatchdog()
        _ = session.send(.reset)
        topStrip.candidateBar.show(session, limit: false, expanded: false, showInlinePreedit: shouldShowInlinePreedit)
        topStrip.englishSuggestions.cancel()
        syncTopStripMode()
    }

    private func effectiveEnglishContext() -> String? {
        if mirrorMode {
            return contextBefore
        }
        return directEnglishBuffer.isEmpty ? nil : directEnglishBuffer
    }

    private func updateDirectEnglishBuffer(committed text: String) {
        guard !mirrorMode else {
            directEnglishBuffer = ""
            return
        }
        for ch in text {
            if ch.isASCII && ch.isLetter {
                directEnglishBuffer.append(ch)
                if directEnglishBuffer.count > 32 {
                    directEnglishBuffer = String(directEnglishBuffer.suffix(32))
                }
            } else {
                directEnglishBuffer = ""
            }
        }
    }

    private func applyEnglishSuggestion(_ word: String, prefix: String?) {
        let deleteCount = prefix?.count ?? 0
        for _ in 0..<deleteCount {
            emitEvent(["action": "delete"])
        }
        emitEvent(["action": "commit", "text": word + " "])
        directEnglishBuffer = ""
        topStrip.englishSuggestions.cancel()
        syncTopStripMode()
    }

    private func refreshEnglishSuggestions(force: Bool = false) {
        let enabled = !session.effectiveChinese && !secureField && !expandedCandidates && !drawerOpen
        if !enabled {
            topStrip.englishSuggestions.cancel()
            syncTopStripMode()
            return
        }
        topStrip.englishSuggestions.update(beforeInput: effectiveEnglishContext(), enabled: true, allowSpelling: true, force: force)
        syncTopStripMode()
    }

    private func syncTopStripMode() {
        if secureField {
            topStrip.setMode(.hidden, animated: false)
            return
        }
        if keyboardGrid.isTrackpadActive {
            if session.enabled && session.composing {
                topStrip.setMode(.composing)
            } else {
                topStrip.setMode(.trackpad)
            }
            return
        }
        if drawerOpen {
            topStrip.setMode(.drawer)
            return
        }
        if expandedCandidates {
            topStrip.setMode(.candidateExpanded)
            return
        }
        if session.enabled && session.composing {
            topStrip.setMode(.composing)
            return
        }
        if session.enabled && (!session.displayCandidates.isEmpty || (decodeTask != nil && !session.previous.isEmpty)) {
            topStrip.setMode(.association)
            return
        }
        if !session.enabled && topStrip.englishSuggestions.hasSuggestions {
            topStrip.setMode(.englishSuggestions)
            return
        }
        topStrip.setMode(.idle)
    }

    func configure(
        dark: Bool,
        heightPreset rawPreset: String?,
        secure: Bool,
        mirrorMode: Bool,
        contextBefore: String,
        returnKeyTitle: String = "换行",
        returnKeyIsAction: Bool = false
    ) {
        self.isDark = dark
        self.heightPreset = KeyboardHeightPreset.parse(rawPreset)
        self.mirrorMode = mirrorMode
        self.contextBefore = contextBefore
        let trimmedReturnTitle = returnKeyTitle.trimmingCharacters(in: .whitespacesAndNewlines)
        self.returnKeyTitle = trimmedReturnTitle.isEmpty ? "换行" : trimmedReturnTitle
        self.returnKeyIsAction = returnKeyIsAction
        overrideUserInterfaceStyle = dark ? .dark : .light
        topHairline.alpha = dark ? 0.30 : 0.40

        let savedOneHanded = OneHandedMode(rawValue: sharedDefaults.integer(forKey: oneHandedDefaultsKey)) ?? .off
        if savedOneHanded != oneHandedMode {
            oneHandedMode = savedOneHanded
        }

        if self.secureField != secure {
            self.secureField = secure
            session.setSecure(secure)
            if secure {
                aiPredict.handleBackgroundOrSecure()
                if drawerOpen {
                    drawerOpen = false
                    drawerPanel.clearBanner()
                    drawerPanel.isHidden = true
                    keyboardGrid.isHidden = false
                }
                expandedCandidates = false
                candidateGrid.isHidden = true
                topStrip.candidateBar.setExpanded(false, animated: false)
                directEnglishBuffer = ""
                topStrip.englishSuggestions.cancel()
                emitPreedit("")
            }
        } else if !session.composing && mirrorMode && !secure {
            if session.effectiveChinese {
                let tail = ContextAssociationSpec.extractHanTail(from: contextBefore, maxChars: 4)
                if session.setContextPrevious(tail) && !tail.isEmpty {
                    scheduleDecode(expanded: false)
                }
            } else {
                refreshEnglishSuggestions()
            }
        }

        topStrip.setVoiceEnabled(!secure)
        keyboardGrid.show(session)
        keyboardGrid.refresh()
        refreshCandidates()
        syncTopStripMode()
        setNeedsLayout()

        Task.detached(priority: .utility) { [worker, packLoader] in
            await packLoader.refreshPacks(shared: true, into: worker)
        }
    }

    func prepareHapticsForShow() {
        keyboardGrid.prepareHaptics()
        lightFeedback.prepare()
    }

    func resetForShow() {
        drawerOpen = false
        drawerPanel.clearBanner()
        drawerPanel.isHidden = true
        expandedCandidates = false
        candidateGrid.isHidden = true
        keyboardGrid.isHidden = false
        topStrip.candidateBar.setExpanded(false, animated: false)
        hitLimit = false
        directEnglishBuffer = ""
        topStrip.englishSuggestions.cancel()
        decodeTask?.cancel()
        decodeTask = nil
        cancelDecodeWatchdog()
        aiPredict.cancel()
        refreshAIRouteIfNeeded()
        queuedEvents.removeAll()
        _ = session.send(.reset)
        keyboardGrid.reset(preferredLayout: .letters)
        keyboardGrid.prepareHaptics()
        lightFeedback.prepare()
        keyboardGrid.show(session)
        topStrip.setVoiceEnabled(!secureField)
        refreshCandidates()
        syncTopStripMode()
        emitPreedit("")
        setNeedsLayout()
    }

    func suspendForHide() {
        decodeTask?.cancel()
        decodeTask = nil
        cancelDecodeWatchdog()
        aiPredict.handleBackgroundOrSecure()
        aiRouteTask?.cancel()
        aiRouteTask = nil
        queuedEvents.removeAll()
        directEnglishBuffer = ""
        topStrip.englishSuggestions.cancel()
        keyboardGrid.suspend()
        candidateGrid.stopDeleting()
        drawerOpen = false
        drawerPanel.clearBanner()
        drawerPanel.isHidden = true
        expandedCandidates = false
        candidateGrid.isHidden = true
        keyboardGrid.isHidden = false
        topStrip.candidateBar.setExpanded(false, animated: false)
        hitLimit = false
        _ = session.send(.reset)
        lastReportedHeight = -1
        flushUserLexiconAsync()
    }

    private static func isPadLandscapeContainer(_ size: CGSize) -> Bool {
        size.width > size.height && min(size.width, size.height) >= 560 && size.width >= 900
    }

    static func preferredContentHeight(heightPreset rawPreset: String?, secure: Bool, in containerSize: CGSize) -> CGFloat {
        let isPadLandscape = isPadLandscapeContainer(containerSize)
        let isCompact = !isPadLandscape && containerSize.width > containerSize.height && containerSize.height < 500
        return KeyboardHeightPreset.parse(rawPreset)
            .metrics(isCompactHeight: isCompact, isSecure: secure, isPadLandscape: isPadLandscape)
            .totalHeight
    }

    func preferredContentHeight(in containerSize: CGSize) -> CGFloat {
        let isPadLandscape = Self.isPadLandscapeContainer(containerSize)
        let isCompact = !isPadLandscape && containerSize.width > containerSize.height && containerSize.height < 500
        return heightPreset.metrics(isCompactHeight: isCompact, isSecure: secureField, isPadLandscape: isPadLandscape).totalHeight
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        guard gestureRecognizer is UIPanGestureRecognizer else { return true }
        if let view = touch.view, view === keyboardGrid || view.isDescendant(of: keyboardGrid) { return false }
        return (0...topEdgeSwipeZoneHeight).contains(touch.location(in: self).y)
    }

    override func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        guard let pan = gestureRecognizer as? UIPanGestureRecognizer else {
            return super.gestureRecognizerShouldBegin(gestureRecognizer)
        }
        let loc = pan.location(in: self)
        guard loc.y <= topEdgeSwipeZoneHeight else { return false }
        let vel = pan.velocity(in: self)
        return vel.y > 0 && abs(vel.y) > abs(vel.x) * 1.2
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer) -> Bool {
        true
    }

    @objc private func handleTopEdgeDismissPan(_ pan: UIPanGestureRecognizer) {
        guard pan.state == .changed || pan.state == .ended else { return }
        let t = pan.translation(in: self)
        if t.y >= swipeDismissMinDistance && t.y > abs(t.x) * 1.3 {
            pan.isEnabled = false
            pan.isEnabled = true
            emitEvent(["action": "hide"])
        }
    }

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard !isHidden, alpha > 0.01, isUserInteractionEnabled else { return nil }
        let hit = super.hitTest(point, with: event)
        if hit == nil || hit === self || hit === blurView || hit === contentStack || hit === bodyContainer {
            if !expandedCandidates, !drawerOpen, !keyboardGrid.isHidden, keyboardGrid.alpha > 0.01 {
                let ptInGrid = convert(point, to: keyboardGrid)
                if ptInGrid.y < 0, !topStrip.isHidden, topStrip.alpha > 0.01 {
                    let ptInStrip = convert(point, to: topStrip)
                    if topStrip.hitTest(ptInStrip, with: event) != nil {
                        return hit
                    }
                }
                if let snapped = keyboardGrid.edgeSnapHitTest(ptInGrid, allowTop: true) {
                    return snapped
                }
            }
        }
        return hit
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let safeBottom = safeAreaInsets.bottom
        let containerSize = window?.bounds.size ?? bounds.size
        let isPadLandscape = Self.isPadLandscapeContainer(containerSize)
        let isCompact = !isPadLandscape && bounds.width > bounds.height && containerSize.height < 500
        let metrics = heightPreset.metrics(isCompactHeight: isCompact, isSecure: secureField, isPadLandscape: isPadLandscape)

        blurView.frame = bounds
        topHairline.frame = CGRect(x: 0, y: 0, width: bounds.width, height: 1.0 / UIScreen.main.scale)

        let contentHeight = max(0, bounds.height - safeBottom)
        contentStack.frame = CGRect(x: 0, y: 0, width: bounds.width, height: contentHeight)

        let stripTopInset: CGFloat = secureField ? 0 : metrics.topInset
        let fullStripH: CGFloat = secureField ? 0 : (metrics.topInset + metrics.stripHeight)
        topStrip.contentTopInset = stripTopInset
        topStrip.frame = CGRect(x: 0, y: 0, width: bounds.width, height: fullStripH)
        topStrip.isHidden = fullStripH <= 0

        let bodyY = fullStripH
        let bodyH = max(0, contentHeight - bodyY)
        bodyContainer.frame = CGRect(x: 0, y: bodyY, width: bounds.width, height: bodyH)
        candidateGrid.frame = bodyContainer.bounds
        drawerPanel.frame = bodyContainer.bounds

        let effectiveOneHanded: OneHandedMode = (isCompact || isPadLandscape || expandedCandidates || drawerOpen) ? .off : oneHandedMode
        if effectiveOneHanded == .off {
            oneHandedRail.isHidden = true
            keyboardGrid.snapLeftEdge = true
            keyboardGrid.snapRightEdge = true
            keyboardGrid.frame = bodyContainer.bounds
        } else {
            let frames = KeyboardLayoutSpec.oneHandedFrames(
                containerWidth: bodyContainer.bounds.width,
                containerHeight: bodyContainer.bounds.height,
                mode: effectiveOneHanded,
                isCompactHeight: isCompact
            )
            keyboardGrid.frame = frames.grid
            let hasRail = frames.rail.map { $0.width >= 28 } ?? false
            keyboardGrid.snapLeftEdge = !(hasRail && effectiveOneHanded == .right)
            keyboardGrid.snapRightEdge = !(hasRail && effectiveOneHanded == .left)
            if let rail = frames.rail, rail.width >= 28 {
                oneHandedRail.frame = rail
                oneHandedRail.isHidden = false
                let cfg = UIImage.SymbolConfiguration(pointSize: 16, weight: .semibold)
                let arrowName = effectiveOneHanded == .left ? "chevron.right" : "chevron.left"
                oneHandedFlipButton.setImage(UIImage(systemName: arrowName, withConfiguration: cfg), for: .normal)
                let btnSize: CGFloat = min(36, max(28, rail.width - 10))
                let cx = rail.width / 2
                let cy = rail.height / 2
                oneHandedRestoreButton.frame = CGRect(x: cx - btnSize / 2, y: cy - btnSize - 6, width: btnSize, height: btnSize)
                oneHandedFlipButton.frame = CGRect(x: cx - btnSize / 2, y: cy + 6, width: btnSize, height: btnSize)
                oneHandedRestoreButton.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
                oneHandedFlipButton.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
            } else {
                oneHandedRail.isHidden = true
            }
        }

        popupOverlay.frame = bounds

        if abs(contentHeight - lastReportedHeight) > 0.5 && !isHidden {
            lastReportedHeight = contentHeight
            onMetricsChanged?(true, contentHeight)
        }
    }

    private func emitEvent(_ payload: [String: Any]) {
        onEvent?(payload)
    }

    private func emitPreedit(_ text: String, cursor: Int = -1) {
        let resolvedCursor = text.isEmpty ? -1 : cursor
        emitEvent(["action": "preedit", "text": text, "cursor": resolvedCursor])
    }

    private func toggleExpandedCandidates() {
        setExpandedCandidates(!expandedCandidates)
    }

    private func setExpandedCandidates(_ expanded: Bool) {
        let allow = expanded && !session.displayCandidates.isEmpty && !secureField
        guard expandedCandidates != allow else { return }
        expandedCandidates = allow
        if allow && drawerOpen {
            drawerOpen = false
            drawerPanel.clearBanner()
            drawerPanel.isHidden = true
        }
        keyboardGrid.isHidden = allow || drawerOpen
        candidateGrid.isHidden = !allow
        topStrip.candidateBar.setExpanded(allow, animated: false)
        if allow {
            keyboardGrid.suspend()
            topStrip.englishSuggestions.cancel()
            scheduleDecode(expanded: true)
        } else {
            candidateGrid.stopDeleting()
        }
        refreshCandidates()
        syncTopStripMode()
        setNeedsLayout()
    }

    private func handleSessionEvent(_ event: PinyinSession.Event) {
        // Letters never head-of-line block on `queuedEvents` or an in-flight decode.
        // Only space/punctuation/mode-switch waits briefly (<= 60ms watchdog) when composing with no fresh candidates yet.
        let isComposingKeyEvent: Bool
        switch event {
        case .type(let s): isComposingKeyEvent = (s == "'" || s.first?.isLetter == true)
        case .delete: isComposingKeyEvent = true
        default: isComposingKeyEvent = false
        }
        if isComposingKeyEvent {
            if !queuedEvents.isEmpty {
                decodeTask?.cancel()
                decodeTask = nil
                cancelDecodeWatchdog()
                let pending = queuedEvents
                queuedEvents.removeAll()
                for pendingEvent in pending {
                    handleSessionEvent(pendingEvent)
                }
            }
        } else if decodeTask != nil && session.composing && session.candidates.isEmpty {
            let shouldWait: Bool
            switch event {
            case .space, .toggle, .numbers: shouldWait = true
            case .type: shouldWait = true
            default: shouldWait = false
            }
            if shouldWait {
                queuedEvents.append(event)
                armDecodeWatchdogIfNeeded()
                return
            }
        }
        hitLimit = false
        aiPredict.cancel()
        let actions = session.send(event)
        let committed = session.lastCommit

        for action in actions {
            switch action {
            case .insert(let text):
                if text == "\n" {
                    directEnglishBuffer = ""
                    emitEvent(["action": "enter"])
                } else if text == " " {
                    directEnglishBuffer = ""
                    emitEvent(["action": "space"])
                } else {
                    if !session.effectiveChinese {
                        updateDirectEnglishBuffer(committed: text)
                    } else {
                        directEnglishBuffer = ""
                    }
                    emitEvent(["action": "commit", "text": text])
                }
            case .delete:
                if !directEnglishBuffer.isEmpty {
                    directEnglishBuffer.removeLast()
                }
                emitEvent(["action": "delete"])
            case .limit:
                hitLimit = true
            }
        }

        if let committed, !secureField, let store = lexiconStore {
            let secureFlag = secureField
            lexiconQueue.async {
                store.recordCommit(
                    text: committed.text,
                    pinyin: committed.keys,
                    prevContext: committed.previous,
                    secure: secureFlag
                )
            }
        }

        if !session.composing {
            if expandedCandidates && session.candidates.isEmpty {
                expandedCandidates = false
                keyboardGrid.isHidden = false
                candidateGrid.isHidden = true
                setNeedsLayout()
            }
            emitPreedit("")
        } else {
            emitPreedit(session.preedit, cursor: session.fullDisplayCursorOffset())
        }

        keyboardGrid.show(session)
        refreshCandidates()

        if session.enabled && (session.composing || !session.previous.isEmpty) {
            topStrip.englishSuggestions.cancel()
            scheduleDecode(expanded: expandedCandidates)
        } else {
            decodeTask?.cancel()
            decodeTask = nil
            cancelDecodeWatchdog()
            refreshEnglishSuggestions()
        }
        syncTopStripMode()
    }

    private func scheduleDecode(expanded: Bool) {
        decodeTask?.cancel()
        cancelDecodeWatchdog()
        activeDecodeID &+= 1
        let decodeID = activeDecodeID
        let snapshot = session
        let generation = snapshot.generation
        let raw = snapshot.raw
        let previous = snapshot.previous
        let composing = snapshot.composing
        let secure = secureField
        let limit = expanded ? 100 : 32
        let store = lexiconStore

        decodeTask = Task.detached(priority: .userInitiated) { [weak self, worker] in
            do {
                let extra = (!composing && !previous.isEmpty && !secure)
                    ? (store?.associations(after: previous, limit: 6) ?? [])
                    : []
                var results = try await worker.query(snapshot, limit: limit, extraAssociations: extra)
                if composing && !raw.isEmpty, let store, !secure {
                    results = UserLexiconBridge.apply(
                        store: store,
                        raw: raw,
                        candidates: results,
                        generation: generation,
                        secure: secure
                    )
                }
                guard !Task.isCancelled else { return }
                let finalResults = results
                await MainActor.run { [weak self] in
                    guard let self else { return }
                    if self.activeDecodeID == decodeID {
                        self.decodeTask = nil
                        self.cancelDecodeWatchdog()
                    }
                    guard self.session.generation == generation else { return }
                    self.session.receive(finalResults, generation: generation)
                    self.refreshCandidates()
                    self.syncTopStripMode()
                    if !expanded {
                        self.scheduleAIPredictIfNeeded()
                    }
                    let pending = self.queuedEvents
                    self.queuedEvents.removeAll()
                    for ev in pending {
                        self.handleSessionEvent(ev)
                    }
                }
            } catch {
                guard !Task.isCancelled else { return }
                await MainActor.run { [weak self] in
                    guard let self else { return }
                    if self.activeDecodeID == decodeID {
                        self.decodeTask = nil
                        self.cancelDecodeWatchdog()
                        let pending = self.queuedEvents
                        self.queuedEvents.removeAll()
                        for ev in pending {
                            self.handleSessionEvent(ev)
                        }
                    }
                }
            }
        }
        if !queuedEvents.isEmpty {
            armDecodeWatchdogIfNeeded()
        }
    }

    private var shouldShowInlinePreedit: Bool {
        false
    }

    private func handlePreeditCursorTap(_ displayOffset: Int) {
        guard session.enabled, session.composing else { return }
        let target = session.rawOffset(forFullDisplayOffset: displayOffset)
        if session.setCursor(target) {
            emitPreedit(session.preedit, cursor: session.fullDisplayCursorOffset())
            refreshCandidates()
        }
    }

    private func refreshCandidates() {
        topStrip.candidateBar.show(
            session,
            limit: hitLimit,
            expanded: expandedCandidates,
            showInlinePreedit: shouldShowInlinePreedit
        )
        if expandedCandidates {
            candidateGrid.update(candidates: session.displayCandidates, composing: session.composing, preserveOffset: false)
        }
    }
}

final class EmbeddedKeyboardManager {
    private let basePackLoader = ExternalPackLoader()
    private var container: EmbeddedKeyboardHostView?
    private weak var hostWindow: UIWindow?
    private var heightConstraint: NSLayoutConstraint?
    private var isVisible = false
    private var dark = false
    private var heightPreset = "standard"
    private var secure = false
    private var mirrorMode = false
    private var contextBefore = ""
    private var returnKeyTitle = "换行"
    private var returnKeyIsAction = false
    private var supplementaryItems: [LexiconItem]?
    private var orientationObserver: NSObjectProtocol?

    init() {
        orientationObserver = NotificationCenter.default.addObserver(
            forName: UIDevice.orientationDidChangeNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            self?.updateFrameIfVisible()
        }
    }

    deinit {
        if let orientationObserver {
            NotificationCenter.default.removeObserver(orientationObserver)
        }
    }

    func ownsTouch(_ touch: UITouch) -> Bool {
        guard isVisible, let container, !container.isHidden else { return false }
        if let view = touch.view, view.isDescendant(of: container) {
            return true
        }
        let point = touch.location(in: container)
        return container.bounds.contains(point)
    }

    func show(args: [String: Any]) {
        DispatchQueue.main.async { [weak self] in
            self?.showOnMain(args: args)
        }
    }

    func update(args: [String: Any]) {
        DispatchQueue.main.async { [weak self] in
            self?.updateOnMain(args: args)
        }
    }

    func hide() {
        DispatchQueue.main.async { [weak self] in
            self?.hideOnMain()
        }
    }

    func isDictSyncing() async -> Bool {
        let activeView: EmbeddedKeyboardHostView? = await MainActor.run { self.container }
        if let activeView {
            return await activeView.isDictSyncing()
        }
        return await basePackLoader.isSyncing()
    }

    func refreshExternalPacks() {
        DispatchQueue.main.async { [weak self] in
            self?.container?.refreshExternalPacks()
        }
    }

    func syncBasePacks(
        hostConfig: [String: Any]? = nil,
        allowCloudFallback: Bool = true,
        force: Bool = false,
        onComplete: (() -> Void)? = nil
    ) {
        DispatchQueue.main.async { [weak self] in
            guard let self else {
                onComplete?()
                return
            }
            if let view = self.container {
                view.triggerBasePackSync(
                    hostConfig: hostConfig,
                    allowCloudFallback: allowCloudFallback,
                    force: force,
                    completion: onComplete
                )
                return
            }
            let loader = self.basePackLoader
            Task.detached(priority: .utility) {
                let resolved = hostConfig ?? IMEStore.load()
                _ = await loader.syncBasePacks(
                    hostConfig: resolved,
                    allowCloudFallback: allowCloudFallback,
                    shared: true,
                    force: force,
                    into: nil
                )
                _ = await loader.syncUserDomains(hostConfig: resolved, into: nil)
                onComplete?()
            }
        }
    }

    func syncUserDomains(hostConfig: [String: Any]? = nil, onComplete: (() -> Void)? = nil) {
        DispatchQueue.main.async { [weak self] in
            guard let self else {
                onComplete?()
                return
            }
            if let view = self.container {
                view.triggerUserDomainsSync(hostConfig: hostConfig, completion: onComplete)
                return
            }
            let loader = self.basePackLoader
            Task.detached(priority: .utility) {
                let resolved = hostConfig ?? IMEStore.load()
                _ = await loader.syncUserDomains(hostConfig: resolved, into: nil)
                onComplete?()
            }
        }
    }

    private func applyArgs(_ args: [String: Any]) {
        if let v = args["dark"] as? Bool { dark = v }
        if let v = args["heightPreset"] as? String { heightPreset = v }
        if let v = args["secure"] as? Bool { secure = v }
        if let v = args["mirrorMode"] as? Bool { mirrorMode = v }
        if let v = args["contextBefore"] as? String { contextBefore = v }
        if let v = args["returnKeyTitle"] as? String { returnKeyTitle = v }
        if let v = args["returnKeyIsAction"] as? Bool { returnKeyIsAction = v }
        if let rawItems = args["supplementaryLexicon"] as? [[String: String]] {
            supplementaryItems = rawItems.compactMap { entry in
                guard let userInput = entry["userInput"], let documentText = entry["documentText"] else { return nil }
                return LexiconItem(userInput: userInput, documentText: documentText)
            }
        }
    }

    private func ensureContainer(in window: UIWindow) -> EmbeddedKeyboardHostView {
        if let existing = container, hostWindow === window, existing.superview === window {
            return existing
        }
        container?.removeFromSuperview()
        let initContentH = EmbeddedKeyboardHostView.preferredContentHeight(
            heightPreset: heightPreset,
            secure: secure,
            in: window.bounds.size
        )
        let initH = initContentH + window.safeAreaInsets.bottom
        let initFrame = CGRect(
            x: 0,
            y: max(0, window.bounds.height - initH),
            width: window.bounds.width,
            height: initH
        )
        let view = EmbeddedKeyboardHostView(frame: initFrame)
        view.isHidden = true
        view.translatesAutoresizingMaskIntoConstraints = false
        view.onMetricsChanged = { visible, contentHeight in
            PluginHost.emit("remoteinput", "builtinKeyboardMetrics", [
                "visible": visible,
                "height": Double(contentHeight)
            ])
        }
        view.onEvent = { payload in
            PluginHost.emit("remoteinput", "builtinKeyboardEvent", payload)
        }
        window.addSubview(view)
        let hConstraint = view.heightAnchor.constraint(equalToConstant: initH)
        NSLayoutConstraint.activate([
            view.leadingAnchor.constraint(equalTo: window.leadingAnchor),
            view.trailingAnchor.constraint(equalTo: window.trailingAnchor),
            view.bottomAnchor.constraint(equalTo: window.bottomAnchor),
            hConstraint
        ])
        self.container = view
        self.hostWindow = window
        self.heightConstraint = hConstraint
        return view
    }

    private func showOnMain(args: [String: Any]) {
        applyArgs(args)
        guard let window = PluginHost.window else { return }
        let view = ensureContainer(in: window)
        let wasVisible = isVisible
        isVisible = true
        window.bringSubviewToFront(view)
        view.configure(
            dark: dark,
            heightPreset: heightPreset,
            secure: secure,
            mirrorMode: mirrorMode,
            contextBefore: contextBefore,
            returnKeyTitle: returnKeyTitle,
            returnKeyIsAction: returnKeyIsAction
        )
        if !wasVisible {
            view.resetForShow()
            view.triggerBasePackSync(allowCloudFallback: true)
        } else {
            view.prepareHapticsForShow()
        }
        if let items = supplementaryItems {
            view.setSupplementaryLexicon(items)
            supplementaryItems = nil
        }
        let contentH = view.preferredContentHeight(in: window.bounds.size)
        let totalH = contentH + window.safeAreaInsets.bottom
        if !wasVisible {
            UIView.performWithoutAnimation {
                heightConstraint?.constant = totalH
                view.transform = .identity
                view.isHidden = false
                window.layoutIfNeeded()
                view.layoutIfNeeded()
                view.transform = CGAffineTransform(translationX: 0, y: 24)
                view.alpha = 0
            }
            UIView.animate(withDuration: 0.16, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                view.transform = .identity
                view.alpha = 1
            }
        } else {
            UIView.performWithoutAnimation {
                heightConstraint?.constant = totalH
                view.isHidden = false
                window.layoutIfNeeded()
                view.layoutIfNeeded()
            }
        }
        PluginHost.emit("remoteinput", "builtinKeyboardMetrics", [
            "visible": true,
            "height": Double(contentH)
        ])
    }

    private func updateOnMain(args: [String: Any]) {
        applyArgs(args)
        guard isVisible, PluginHost.window != nil, let view = container else { return }
        view.configure(
            dark: dark,
            heightPreset: heightPreset,
            secure: secure,
            mirrorMode: mirrorMode,
            contextBefore: contextBefore,
            returnKeyTitle: returnKeyTitle,
            returnKeyIsAction: returnKeyIsAction
        )
        updateFrameIfVisible()
    }

    private func updateFrameIfVisible() {
        guard isVisible, let window = PluginHost.window, let view = container else { return }
        let contentH = view.preferredContentHeight(in: window.bounds.size)
        let totalH = contentH + window.safeAreaInsets.bottom
        if abs((heightConstraint?.constant ?? 0) - totalH) > 0.5 {
            heightConstraint?.constant = totalH
            window.layoutIfNeeded()
            PluginHost.emit("remoteinput", "builtinKeyboardMetrics", [
                "visible": true,
                "height": Double(contentH)
            ])
        }
    }

    private func hideOnMain() {
        guard isVisible || container?.isHidden == false else { return }
        isVisible = false
        container?.suspendForHide()
        container?.isHidden = true
        PluginHost.emit("remoteinput", "builtinKeyboardMetrics", [
            "visible": false,
            "height": 0.0
        ])
    }
}
