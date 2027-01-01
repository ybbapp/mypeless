import UIKit

// Pure drawing cell (non-interactive; touches are handled by KeyboardGrid's multi-touch engine).
private final class KeyCellView: UIView {
    var stroke: KeyStroke = .space
    let face = UIView()
    private let topHighlight = CALayer()
    let titleLabel = UILabel()
    let secondaryLabel = UILabel()
    let iconView = UIImageView()
    let spaceIndicator = UIView()
    private let spaceLeftDot = UIView()
    private let spaceCenterDash = UIView()
    private let spaceRightDot = UIView()

    var fill: UIColor = .clear { didSet { updateFill(animated: false) } }
    var pressedFill: UIColor = .clear { didSet { updateFill(animated: false) } }
    var isLetterCap = false { didSet { if oldValue != isLetterCap { updateSurfaceDetails() } } }
    var isNumpadCap = false
    private var pressedCount = KeyPressCount()
    func setPressed(_ pressed: Bool) {
        pressedCount.change(pressed)
        isPressed = pressedCount.count > 0
        if !isPressed { isCompoundSwipedUp = false }
    }

    private(set) var isPressed = false { didSet { if oldValue != isPressed { updatePressedVisual(pressed: isPressed) } } }
    var isEnabledCell = true { didSet { updateFill(animated: false); alpha = isEnabledCell ? 1 : 0.45 } }
    var normalIcon: UIImage? { didSet { updateIcon() } }
    var pressedIcon: UIImage? { didSet { updateIcon() } }
    var isCompoundKey = false { didSet { updateCompoundStyle(); setNeedsLayout() } }
    var isCompoundSwipedUp = false { didSet { if oldValue != isCompoundSwipedUp { updateCompoundStyle() } } }
    var showsSpaceIndicator = false { didSet { spaceIndicator.isHidden = !showsSpaceIndicator; setNeedsLayout() } }
    private var baseShadowOpacity: Float = 0.12
    private var releaseGeneration: UInt64 = 0

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        isAccessibilityElement = true
        accessibilityTraits = .keyboardKey

        face.isUserInteractionEnabled = false
        face.layer.cornerRadius = 8
        face.layer.cornerCurve = .continuous
        face.layer.shadowColor = Palette.rgb(0x0f172a).cgColor
        face.layer.shadowOffset = CGSize(width: 0, height: 1)
        face.layer.shadowRadius = 0.85
        face.layer.addSublayer(topHighlight)
        addSubview(face)

        secondaryLabel.isUserInteractionEnabled = false
        secondaryLabel.textAlignment = .center
        secondaryLabel.textColor = Palette.secondary.withAlphaComponent(0.76)
        secondaryLabel.isHidden = true
        addSubview(secondaryLabel)

        titleLabel.isUserInteractionEnabled = false
        titleLabel.textAlignment = .center
        titleLabel.textColor = Palette.primary
        titleLabel.adjustsFontSizeToFitWidth = true
        titleLabel.minimumScaleFactor = 0.65
        addSubview(titleLabel)

        iconView.isUserInteractionEnabled = false
        iconView.contentMode = .center
        iconView.tintColor = Palette.primary
        addSubview(iconView)

        // Restrained 3-segment Mypeless micro-waveform mark ("· — ·") on spacebar
        spaceIndicator.isUserInteractionEnabled = false
        spaceIndicator.backgroundColor = .clear
        spaceIndicator.isHidden = true
        for seg in [spaceLeftDot, spaceCenterDash, spaceRightDot] {
            seg.isUserInteractionEnabled = false
            seg.backgroundColor = Palette.secondary.withAlphaComponent(0.32)
            spaceIndicator.addSubview(seg)
        }
        addSubview(spaceIndicator)

        updateSurfaceDetails()
    }

    required init?(coder: NSCoder) { fatalError() }

    func resetContent() {
        releaseGeneration &+= 1
        resetVisualTransformAndAnimations()
        isLetterCap = false
        isNumpadCap = false
        isEnabledCell = true
        isAccessibilityElement = true
        isCompoundKey = false
        isCompoundSwipedUp = false
        showsSpaceIndicator = false
        titleLabel.attributedText = nil
        titleLabel.text = nil
        titleLabel.textColor = Palette.primary
        titleLabel.isHidden = false
        secondaryLabel.text = nil
        secondaryLabel.isHidden = true
        normalIcon = nil
        pressedIcon = nil
        iconView.image = nil
        iconView.tintColor = Palette.primary
        iconView.isHidden = true
    }

    private func resetVisualTransformAndAnimations() {
        face.layer.removeAllAnimations()
        titleLabel.layer.removeAllAnimations()
        secondaryLabel.layer.removeAllAnimations()
        iconView.layer.removeAllAnimations()
        spaceIndicator.layer.removeAllAnimations()
        face.transform = .identity
        titleLabel.transform = .identity
        secondaryLabel.transform = .identity
        iconView.transform = .identity
        spaceIndicator.transform = .identity
        face.layer.shadowOpacity = baseShadowOpacity
    }

    func setDimmed(_ dimmed: Bool) {
        face.alpha = dimmed ? 0.25 : 1
        titleLabel.alpha = dimmed ? 0 : 1
        secondaryLabel.alpha = dimmed ? 0 : 1
        iconView.alpha = dimmed ? 0 : 1
        spaceIndicator.alpha = dimmed ? 0 : 1
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            defer { CATransaction.commit() }

            let savedFace = face.transform
            let savedTitle = titleLabel.transform
            let savedSecondary = secondaryLabel.transform
            let savedIcon = iconView.transform
            let savedSpace = spaceIndicator.transform
            face.transform = .identity
            titleLabel.transform = .identity
            secondaryLabel.transform = .identity
            iconView.transform = .identity
            spaceIndicator.transform = .identity

            let compact = bounds.height < 51
            let radius: CGFloat = compact ? 6.5 : (bounds.height >= 64 ? 9.0 : 8.5)
            face.frame = KeyPage.face(in: bounds)
            face.layer.cornerRadius = radius
            face.layer.shadowPath = UIBezierPath(roundedRect: face.bounds, cornerRadius: radius).cgPath

            let hairline = 1 / max(traitCollection.displayScale, 2)
            let hlInset = max(4, radius * 0.6)
            topHighlight.frame = CGRect(x: hlInset, y: 0, width: max(0, face.bounds.width - hlInset * 2), height: hairline)

            if isCompoundKey {
                let f = face.frame
                let topH = floor(f.height * 0.44)
                secondaryLabel.font = .systemFont(ofSize: compact ? 11 : 12.5, weight: .medium)
                titleLabel.font = .systemFont(ofSize: compact ? 16.5 : 19.5, weight: .medium)
                secondaryLabel.frame = CGRect(x: f.minX + 1, y: f.minY + (compact ? 1 : 2), width: f.width - 2, height: topH)
                titleLabel.frame = CGRect(x: f.minX + 1, y: f.minY + topH - (compact ? 4 : 5), width: f.width - 2, height: f.height - topH + (compact ? 2 : 3))
            } else {
                titleLabel.frame = face.frame.insetBy(dx: 2, dy: 0)
            }
            iconView.frame = face.frame

            if showsSpaceIndicator {
                let dotSize: CGFloat = compact ? 2.2 : 2.5
                let dashW: CGFloat = compact ? 13 : 16
                let gap: CGFloat = compact ? 3.5 : 4.2
                let totalW = dotSize * 2 + dashW + gap * 2
                spaceIndicator.frame = CGRect(
                    x: face.frame.midX - totalW / 2,
                    y: face.frame.midY - dotSize / 2,
                    width: totalW,
                    height: dotSize
                )
                spaceLeftDot.frame = CGRect(x: 0, y: 0, width: dotSize, height: dotSize)
                spaceLeftDot.layer.cornerRadius = dotSize / 2
                spaceCenterDash.frame = CGRect(x: dotSize + gap, y: 0, width: dashW, height: dotSize)
                spaceCenterDash.layer.cornerRadius = dotSize / 2
                spaceRightDot.frame = CGRect(x: dotSize + gap + dashW + gap, y: 0, width: dotSize, height: dotSize)
                spaceRightDot.layer.cornerRadius = dotSize / 2
            }

            face.transform = savedFace
            titleLabel.transform = savedTitle
            secondaryLabel.transform = savedSecondary
            iconView.transform = savedIcon
            spaceIndicator.transform = savedSpace
        }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateSurfaceDetails()
        }
    }

    private func applyCapTransform(_ transform: CGAffineTransform) {
        face.transform = transform
        titleLabel.transform = transform
        secondaryLabel.transform = transform
        iconView.transform = transform
        spaceIndicator.transform = transform
    }

    private func updatePressedVisual(pressed: Bool) {
        releaseGeneration &+= 1
        guard isEnabledCell else {
            updateFill(animated: false)
            return
        }
        let targetColor = pressed ? pressedFill : fill
        let pressScale: CGFloat = isNumpadCap ? 0.96 : 0.97
        let targetTransform = pressed
            ? CGAffineTransform(translationX: 0, y: 0.8).scaledBy(x: pressScale, y: pressScale)
            : .identity
        let targetShadow: Float = pressed ? (baseShadowOpacity * 0.4) : baseShadowOpacity

        if pressed || UIAccessibility.isReduceMotionEnabled {
            // Immediate 0ms press feedback, cancelling any in-flight release animation so rapid re-taps never stick.
            face.layer.removeAllAnimations()
            titleLabel.layer.removeAllAnimations()
            secondaryLabel.layer.removeAllAnimations()
            iconView.layer.removeAllAnimations()
            spaceIndicator.layer.removeAllAnimations()
            face.backgroundColor = targetColor
            applyCapTransform(targetTransform)
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            face.layer.shadowOpacity = targetShadow
            CATransaction.commit()
            updateIcon()
            return
        }

        // Smooth 80ms easeOut release tail; immediately interrupted if pressed again.
        let prevShadow = face.layer.presentation()?.shadowOpacity ?? face.layer.shadowOpacity
        updateIcon()
        UIView.animate(
            withDuration: 0.080,
            delay: 0,
            options: [.beginFromCurrentState, .curveEaseOut, .allowUserInteraction]
        ) {
            self.face.backgroundColor = targetColor
            self.applyCapTransform(.identity)
        }
        let shadowAnim = CABasicAnimation(keyPath: "shadowOpacity")
        shadowAnim.fromValue = prevShadow
        shadowAnim.toValue = targetShadow
        shadowAnim.duration = 0.080
        shadowAnim.timingFunction = CAMediaTimingFunction(name: .easeOut)
        face.layer.shadowOpacity = targetShadow
        face.layer.add(shadowAnim, forKey: "releaseShadow")
    }

    private func updateFill(animated: Bool) {
        if !animated {
            face.layer.removeAnimation(forKey: "backgroundColor")
            face.backgroundColor = (isPressed && isEnabledCell) ? pressedFill : fill
        }
        updateIcon()
    }

    private func updateIcon() {
        let img = (isPressed && pressedIcon != nil) ? pressedIcon : normalIcon
        iconView.image = img
        iconView.isHidden = img == nil
        titleLabel.isHidden = img != nil || showsSpaceIndicator
    }

    private func updateCompoundStyle() {
        secondaryLabel.isHidden = !isCompoundKey
        guard isCompoundKey else { return }
        if isCompoundSwipedUp {
            secondaryLabel.textColor = Palette.primary
            titleLabel.textColor = Palette.secondary.withAlphaComponent(0.5)
        } else {
            secondaryLabel.textColor = Palette.secondary.withAlphaComponent(0.76)
            titleLabel.textColor = Palette.primary
        }
    }

    private func updateSurfaceDetails() {
        let dark = traitCollection.userInterfaceStyle == .dark
        baseShadowOpacity = dark ? 0.18 : 0.12
        face.layer.shadowColor = (dark ? UIColor.black : Palette.rgb(0x0f172a)).cgColor
        face.layer.shadowOpacity = (isPressed && isEnabledCell) ? (baseShadowOpacity * 0.4) : baseShadowOpacity
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        topHighlight.isHidden = !(dark && isLetterCap)
        topHighlight.backgroundColor = UIColor.white.withAlphaComponent(0.10).cgColor
        CATransaction.commit()
    }
}

// Kept as a real UIButton so system long-press input mode switcher keeps working via handleInputModeList(from:with:).
private final class GlobeKeyButton: UIButton {
    let face = UIView()
    var fill: UIColor = .clear { didSet { updateFill(pressed: isHighlighted, immediate: true) } }
    var pressedFill: UIColor = .clear { didSet { updateFill(pressed: isHighlighted, immediate: true) } }
    private var baseShadowOpacity: Float = 0.12

    override init(frame: CGRect) {
        super.init(frame: frame)
        face.isUserInteractionEnabled = false
        face.layer.cornerRadius = 8
        face.layer.cornerCurve = .continuous
        face.layer.shadowColor = UIColor.black.cgColor
        face.layer.shadowOffset = CGSize(width: 0, height: 1)
        face.layer.shadowRadius = 0.75
        insertSubview(face, at: 0)
        tintColor = Palette.primary
        let config = UIImage.SymbolConfiguration(pointSize: 16.5, weight: .medium)
        setImage(UIImage(systemName: "globe", withConfiguration: config), for: .normal)
        accessibilityLabel = "切换键盘"
        updateShadow()
    }

    required init?(coder: NSCoder) { fatalError() }

    func setDimmed(_ dimmed: Bool) {
        face.alpha = dimmed ? 0.25 : 1
        imageView?.alpha = dimmed ? 0 : 1
    }

    override var isHighlighted: Bool {
        didSet {
            if oldValue != isHighlighted {
                updateFill(pressed: isHighlighted, immediate: isHighlighted)
            }
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            defer { CATransaction.commit() }

            let savedFace = face.transform
            let savedImage = imageView?.transform ?? .identity
            face.transform = .identity
            imageView?.transform = .identity

            let compact = bounds.height < 51
            let dx: CGFloat = bounds.width < 32 ? 1.8 : 2.8
            let dy: CGFloat = compact
                ? max(2.4, min(3.6, bounds.height * 0.07))
                : max(4.2, min(6.2, bounds.height / 11.8))
            let radius: CGFloat = compact ? 6.5 : (bounds.height >= 64 ? 9.0 : 8.5)
            face.frame = bounds.insetBy(dx: dx, dy: dy)
            face.layer.cornerRadius = radius
            face.layer.shadowPath = UIBezierPath(roundedRect: face.bounds, cornerRadius: radius).cgPath
            sendSubviewToBack(face)

            face.transform = savedFace
            imageView?.transform = savedImage
        }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateShadow()
        }
    }

    private func updateFill(pressed: Bool, immediate: Bool) {
        let targetColor = pressed ? pressedFill : fill
        let targetTransform = pressed
            ? CGAffineTransform(translationX: 0, y: 0.8).scaledBy(x: 0.97, y: 0.97)
            : .identity
        let targetShadow: Float = pressed ? (baseShadowOpacity * 0.4) : baseShadowOpacity

        if immediate || UIAccessibility.isReduceMotionEnabled {
            face.layer.removeAllAnimations()
            imageView?.layer.removeAllAnimations()
            face.backgroundColor = targetColor
            face.transform = targetTransform
            imageView?.transform = targetTransform
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            face.layer.shadowOpacity = targetShadow
            CATransaction.commit()
            return
        }

        let prevShadow = face.layer.presentation()?.shadowOpacity ?? face.layer.shadowOpacity
        UIView.animate(
            withDuration: 0.080,
            delay: 0,
            options: [.beginFromCurrentState, .curveEaseOut, .allowUserInteraction]
        ) {
            self.face.backgroundColor = targetColor
            self.face.transform = .identity
            self.imageView?.transform = .identity
        }
        let shadowAnim = CABasicAnimation(keyPath: "shadowOpacity")
        shadowAnim.fromValue = prevShadow
        shadowAnim.toValue = targetShadow
        shadowAnim.duration = 0.080
        shadowAnim.timingFunction = CAMediaTimingFunction(name: .easeOut)
        face.layer.shadowOpacity = targetShadow
        face.layer.add(shadowAnim, forKey: "releaseShadow")
    }

    private func updateShadow() {
        let dark = traitCollection.userInterfaceStyle == .dark
        baseShadowOpacity = dark ? 0.18 : 0.12
        face.layer.shadowColor = (dark ? UIColor.black : Palette.rgb(0x0f172a)).cgColor
        face.layer.shadowOpacity = isHighlighted ? (baseShadowOpacity * 0.4) : baseShadowOpacity
    }
}

final class KeyboardGrid: UIView {
    weak var controller: UIInputViewController?
    weak var popupOverlay: KeyPopupView?
    var embeddedMode = false
    var embeddedShowsGlobe = false
    var onEmbeddedGlobeTap: (() -> Void)?
    var embeddedContextBefore: (() -> String?)?
    var embeddedReturnKeyDisplay: (() -> InputFieldProfile.ReturnKeyDisplay)?
    var send: ((PinyinSession.Event) -> Void)?
    var onCharacterTyped: (() -> Void)?
    var onDoubleSpacePeriod: (() -> Void)?
    var onTrackpadChanged: ((Bool) -> Void)?
    var onMoveCursor: ((Int) -> Bool)?

    var allowsEnglishAutoText = true
    var snapLeftEdge = true
    var snapRightEdge = true

    private var chinese = true
    private var secure = false
    private var composing = false
    private var nextPinyinMask: UInt32 = 0
    private var regions = [[KeyRegion]]()
    private var layoutVersion: UInt64 = 0
    private var page = KeyPage.letters
    private var shift = KeyboardShift.off
    private var autoShiftActive = false
    private var lastShift: TimeInterval = 0
    private var lastEnglishSpaceTime: TimeInterval = 0
    private var lastLetterKeyTime: TimeInterval = 0
    private var globe = false

    // Pooled views to avoid view tree destruction on page/language changes
    private var cellPool = [KeyCellView]()
    private var rows = [[KeyCellView]]()
    private let globeButton = GlobeKeyButton()
    private var globeWired = false

    // Multi-touch tracking state
    private final class TouchTrack {
        var id: ObjectIdentifier
        var state: KeyPressState
        var downSeq: UInt64 { state.downSeq }
        var initialCell: KeyCellView
        var initialStroke: KeyStroke { snapshot.frozenKey }
        var snapshot: KeyDownSnapshot { state.snapshot }
        var initialFrame = CGRect.zero
        var cell: KeyCellView?
        var stroke: KeyStroke { state.replacement ?? initialStroke }
        var startPoint = CGPoint.zero
        var committed: Bool { state.committed }
        var cancelledByDragOut = false
        var isTrackpad = false
        var compoundSwipedUp = false
        var deleteCount = 0
        private var holdTimer: Timer?
        private(set) var holdArmed = false

        // One timer per pooled finger, parked between holds. Never create a timer per repeat.
        func prepareTimer(in grid: KeyboardGrid) {
            let timer = Timer(fire: .distantFuture, interval: 86400, repeats: true) { [weak grid, weak self] _ in
                guard let grid, let self, self.holdArmed, grid.window != nil,
                      grid.activeTouches[self.id] === self else { return }
                if self.initialStroke == .delete {
                    grid.fireDeleteRepeat(for: self)
                } else if self.initialStroke == .space && !self.committed {
                    grid.beginTrackpad(for: self)
                }
            }
            RunLoop.main.add(timer, forMode: .default)
            holdTimer = timer
        }

        func armHold(after interval: TimeInterval) {
            holdArmed = true
            holdTimer?.fireDate = Date(timeIntervalSinceNow: interval)
        }

        deinit { holdTimer?.invalidate() }

        init(id: ObjectIdentifier, cell: KeyCellView, snapshot: KeyDownSnapshot) {
            self.id = id
            initialCell = cell
            state = KeyPressState(seq: 0, snapshot: snapshot)
        }

        func begin(id: ObjectIdentifier, seq: UInt64, target: KeyCellView, down: KeyDownSnapshot, point: CGPoint) {
            self.id = id
            state = KeyPressState(seq: seq, snapshot: down)
            initialCell = target
            initialFrame = target.frame
            cell = target
            startPoint = point
            cancelledByDragOut = false
            isTrackpad = false
            compoundSwipedUp = false
            deleteCount = 0
            target.setPressed(true)
        }

        func releaseCell() {
            cell?.setPressed(false)
            cell = nil
        }

        func cancelTimers() {
            guard holdArmed else { return }
            holdArmed = false
            holdTimer?.fireDate = .distantFuture
        }
    }

    private static let touchCapacity = 12
    private var activeTouches = [ObjectIdentifier: TouchTrack]()
    private var spareTracks = [TouchTrack]()
    private var beganScratch = [UITouch]()
    private var rolloverScratch = [TouchTrack]()
    private var endedScratch = [(UITouch, TouchTrack)]()
    private var nextTouchSeq: UInt64 = 0

    // Trackpad state
    private(set) var isTrackpadActive = false
    private var trackpadTouchID: ObjectIdentifier?
    private var trackpadLastX: CGFloat = 0
    private var trackpadAccumulator: CGFloat = 0
    private var trackpadVelocitySamples = [(time: TimeInterval, x: CGFloat)]()
    private var trackpadLastHaptic: TimeInterval = 0
    private var trackpadEdgeTimer: Timer?
    private var trackpadEdgeDir: Int = 0

    // Pre-warmed tiered Taptic haptics
    private let letterImpact = UIImpactFeedbackGenerator(style: .light)
    private let modifierImpact = UIImpactFeedbackGenerator(style: .light)
    private let actionImpact = UIImpactFeedbackGenerator(style: .rigid)
    private let mediumImpact = UIImpactFeedbackGenerator(style: .medium)
    private let selectionFeedback = UISelectionFeedbackGenerator()
    private var lastHapticPrepare: TimeInterval = 0

    private var proxy: UITextDocumentProxy? { controller?.textDocumentProxy }

    // Native Liquid Glass translucent keycap palette:
    // Dark:  white/20% letter caps (+ white/10% top sheen), white/10% modifiers, translucent blue return
    //        pressed: white/42% letter caps, white/28% modifiers
    // Light: white/92% letter caps, cool-slate/9% modifiers, crisp blue return
    //        pressed: rgb(213,223,236)@0.96 letter caps, rgb(188,199,216)@0.94 modifiers (never flashes white)
    private static let modifier = Palette.adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.09),
        dark: UIColor.white.withAlphaComponent(0.10)
    )
    private static let modifierPressed = Palette.adaptiveColor(
        light: Palette.rgb(0xbcc7d8, alpha: 0.94),
        dark: UIColor.white.withAlphaComponent(0.28)
    )
    private static let normal = Palette.adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.92),
        dark: UIColor.white.withAlphaComponent(0.20)
    )
    private static let normalPressed = Palette.adaptiveColor(
        light: Palette.rgb(0xd5dfec, alpha: 0.96),
        dark: UIColor.white.withAlphaComponent(0.42)
    )
    private static let action = Palette.adaptiveColor(
        light: Palette.rgb(0x2563eb, alpha: 0.94),
        dark: Palette.rgb(0x3b82f6, alpha: 0.92)
    )
    private static let actionPressed = Palette.adaptiveColor(
        light: Palette.rgb(0x1d4ed8, alpha: 0.96),
        dark: Palette.rgb(0x2563eb, alpha: 0.96)
    )

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        activeTouches.reserveCapacity(Self.touchCapacity)
        beganScratch.reserveCapacity(Self.touchCapacity)
        endedScratch.reserveCapacity(Self.touchCapacity)
        rolloverScratch.reserveCapacity(Self.touchCapacity)
        spareTracks.reserveCapacity(Self.touchCapacity)
        isMultipleTouchEnabled = true
        isExclusiveTouch = false
        globeButton.fill = Self.modifier
        globeButton.pressedFill = Self.modifierPressed
        globeButton.isHidden = true
        addSubview(globeButton)
    }

    required init?(coder: NSCoder) { fatalError() }

    func prepareHaptics() {
        letterImpact.prepare()
        modifierImpact.prepare()
        actionImpact.prepare()
        mediumImpact.prepare()
        selectionFeedback.prepare()
        lastHapticPrepare = ProcessInfo.processInfo.systemUptime
    }

    var isLettersPage: Bool { page == .letters }
    var isNumpadPage: Bool { page.isNumpad }

    func show(_ session: PinyinSession) {
        let changed = chinese != session.enabled || secure != session.secure
        let composingChanged = composing != session.composing
        chinese = session.enabled
        secure = session.secure
        composing = session.composing
        nextPinyinMask = chinese && !secure ? PinyinHitBiasSpec.continuationMask(for: session.raw) : 0
        if changed {
            shift = .off
            autoShiftActive = false
            lastEnglishSpaceTime = 0
            configureLayout()
            syncAutoCapitalization()
        } else if composingChanged && page == .letters && chinese {
            let wasShifted = shift != .off
            if composing && wasShifted {
                shift = .off
                autoShiftActive = false
            }
            updateRow2LeftKey()
            if wasShifted && shift == .off {
                updateCase()
            }
        }
        if changed || composingChanged {
            updateReturnKey()
        }
    }

    func toggleNumpad() {
        cancelAllTouches()
        lastShift = 0
        lastEnglishSpaceTime = 0
        shift = .off
        autoShiftActive = false
        if page.isNumpad {
            page = .letters
        } else {
            page = .numpad(.letters)
        }
        configureLayout()
        if page == .letters {
            syncAutoCapitalization()
        }
    }

    func applyPreferredLayout(_ layout: InputFieldProfile.PreferredLayout) {
        let target: KeyPage
        switch layout {
        case .letters: target = .letters
        case .numbers: target = .numbers
        case .numpad(let accessory): target = .numpad(accessory)
        }
        guard page != target || rows.isEmpty else { return }
        cancelAllTouches()
        lastShift = 0
        lastEnglishSpaceTime = 0
        shift = .off
        autoShiftActive = false
        page = target
        configureLayout()
        syncAutoCapitalization()
    }

    func suspend() {
        cancelAllTouches()
    }

    func syncGlobe() {
        if let controller, globe != controller.needsInputModeSwitchKey {
            refresh()
        }
    }

    func refresh() {
        if let controller {
            if !globeWired {
                globeWired = true
                globeButton.addAction(UIAction { [weak self] _ in
                    self?.cancelAllTouches()
                    self?.send?(.reset)
                }, for: .touchDown)
                globeButton.addTarget(controller, action: #selector(UIInputViewController.handleInputModeList(from:with:)), for: .allTouchEvents)
            }
            if rows.isEmpty || globe != controller.needsInputModeSwitchKey {
                globe = controller.needsInputModeSwitchKey
                configureLayout()
            }
            updateReturnKey()
            syncAutoCapitalization()
            return
        }
        guard embeddedMode else { return }
        if !globeWired {
            globeWired = true
            globeButton.accessibilityLabel = "切换到系统键盘"
            globeButton.addAction(UIAction { [weak self] _ in
                self?.cancelAllTouches()
                self?.send?(.reset)
                self?.onEmbeddedGlobeTap?()
            }, for: .touchUpInside)
        }
        if rows.isEmpty || globe != embeddedShowsGlobe {
            globe = embeddedShowsGlobe
            configureLayout()
        }
        updateReturnKey()
        syncAutoCapitalization()
    }

    func reset(preferredLayout: InputFieldProfile.PreferredLayout = .letters) {
        cancelAllTouches()
        lastShift = 0
        lastEnglishSpaceTime = 0
        shift = .off
        autoShiftActive = false
        switch preferredLayout {
        case .letters: page = .letters
        case .numbers: page = .numbers
        case .numpad(let accessory): page = .numpad(accessory)
        }
        configureLayout()
        refresh()
    }

    func syncAutoCapitalization() {
        guard page == .letters, !chinese, !secure else { return }
        guard shift != .locked else { return }
        let allowed = allowsEnglishAutoText && (proxy?.autocapitalizationType != UITextAutocapitalizationType.none)
        guard allowed else {
            if shift == .once && autoShiftActive {
                shift = .off
                autoShiftActive = false
                updateCase()
            }
            return
        }
        let beforeInput = proxy?.documentContextBeforeInput ?? embeddedContextBefore?()
        let shouldCap = KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: beforeInput)
        if shouldCap && shift == .off {
            shift = .once
            autoShiftActive = true
            updateCase()
        } else if !shouldCap && shift == .once && autoShiftActive {
            shift = .off
            autoShiftActive = false
            updateCase()
        }
    }

    func stopDeleting() {
        for track in activeTouches.values where track.initialStroke == .delete {
            track.cancelTimers()
        }
    }

    // MARK: - Pooled Layout Construction (zero view destruction)

    private func borrowCell(at index: Int) -> KeyCellView {
        while cellPool.count <= index {
            let cell = KeyCellView()
            insertSubview(cell, belowSubview: globeButton)
            cellPool.append(cell)
        }
        let cell = cellPool[index]
        cell.isHidden = false
        cell.resetContent()
        return cell
    }

    private func makeTrack(id: ObjectIdentifier, cell: KeyCellView, snapshot: KeyDownSnapshot) -> TouchTrack {
        let track = TouchTrack(id: id, cell: cell, snapshot: snapshot)
        track.prepareTimer(in: self)
        return track
    }

    private func configureLayout() {
        stopDeleting()
        layoutVersion &+= 1
        regions.removeAll(keepingCapacity: true)
        let layout = page.strokes(chinese: chinese, composing: composing, secure: secure, globe: globe)
        var poolIndex = 0
        rows = layout.map { rowStrokes in
            rowStrokes.map { stroke in
                let cell = borrowCell(at: poolIndex)
                poolIndex += 1
                configureCell(cell, stroke: stroke)
                return cell
            }
        }
        if spareTracks.isEmpty && activeTouches.isEmpty, let first = cellPool.first {
            let seed = KeyDownSnapshot(layoutVersion: layoutVersion, page: page, frozenKey: first.stroke,
                uppercase: false, chinese: chinese, mask: 0, gap: false)
            for _ in 0..<Self.touchCapacity {
                spareTracks.append(makeTrack(id: ObjectIdentifier(first), cell: first, snapshot: seed))
            }
        }
        for i in poolIndex..<cellPool.count {
            cellPool[i].isHidden = true
        }
        globeButton.isHidden = !globe
        updateCase()
        updateReturnKey()
        setNeedsLayout()
    }

    private func updateRow2LeftKey() {
        guard page == .letters, rows.count >= 3, let cell = rows[2].first else { return }
        let target: KeyStroke = (chinese && composing) ? .type("'") : .shift
        guard cell.stroke != target else { return }
        layoutVersion &+= 1
        if !regions.isEmpty { regions[2][0].key = target }
        cell.resetContent()
        configureCell(cell, stroke: target)
        // Update only this single bottom-left key; never call full-keyboard updateCase().
        if target == .shift {
            let compact = bounds.height > 0 && bounds.height < 205
            let shiftConfig = UIImage.SymbolConfiguration(pointSize: compact ? 15.5 : 17, weight: .medium)
            let symbol = shift == .locked ? "capslock.fill" : shift == .once ? "shift.fill" : "shift"
            cell.normalIcon = UIImage(systemName: symbol, withConfiguration: shiftConfig)
            cell.pressedIcon = nil
            cell.accessibilityLabel = shift == .locked ? "大写锁定" : "切换大小写"
            cell.fill = shift == .off ? Self.modifier : Self.normal
            cell.pressedFill = shift == .off ? Self.modifierPressed : Self.normalPressed
            cell.isLetterCap = shift != .off
        }
    }

    private static func letterFont(compact: Bool, extraTall: Bool, uppercase: Bool) -> UIFont {
        let size: CGFloat
        if uppercase {
            size = compact ? 18.0 : (extraTall ? 21.5 : 20.0)
        } else {
            size = compact ? 19.5 : (extraTall ? 23.5 : 22.0)
        }
        return .systemFont(ofSize: size, weight: .regular)
    }

    private func configureCell(_ cell: KeyCellView, stroke: KeyStroke) {
        cell.stroke = stroke
        cell.fill = Self.modifier
        cell.pressedFill = Self.modifierPressed
        cell.titleLabel.font = .systemFont(ofSize: 15.5, weight: .medium)
        cell.titleLabel.textColor = Palette.primary
        cell.isHidden = (stroke == .globe) // Globe slot is rendered by real globeButton

        let compact = bounds.height > 0 && bounds.height < 205
        let extraTall = bounds.height >= 275
        switch stroke {
        case .type("'") where page == .letters:
            cell.titleLabel.text = "'"
            cell.titleLabel.font = .systemFont(ofSize: compact ? 20 : 22, weight: .semibold)
            cell.accessibilityLabel = "分词符"
        case .type(let text):
            cell.fill = Self.normal
            cell.pressedFill = Self.normalPressed
            cell.isLetterCap = true
            cell.isNumpadCap = page.isNumpad
            cell.titleLabel.text = text
            if page.isNumpad {
                cell.titleLabel.font = text == "."
                    ? .systemFont(ofSize: compact ? 22 : (extraTall ? 27 : 26), weight: .semibold)
                    : .systemFont(ofSize: compact ? 21 : (extraTall ? 26.5 : 25), weight: .medium)
            } else if page == .letters {
                cell.titleLabel.font = Self.letterFont(compact: compact, extraTall: extraTall, uppercase: shift != .off)
            } else {
                let symSize: CGFloat = compact ? 18 : (extraTall ? 21 : 20)
                cell.titleLabel.font = .systemFont(ofSize: symSize, weight: .medium)
            }
            cell.accessibilityLabel = text == "." ? "小数点" : text
        case .compoundPunctuation:
            cell.fill = Self.modifier
            cell.pressedFill = Self.modifierPressed
            cell.isLetterCap = false
            cell.isCompoundKey = true
            let primary = KeyboardLayoutSpec.compoundPrimary(chinese: chinese)
            let secondary = KeyboardLayoutSpec.compoundSecondary(chinese: chinese)
            cell.titleLabel.text = primary
            cell.secondaryLabel.text = secondary
            cell.accessibilityLabel = chinese ? "逗号，上滑句号" : "逗号，上滑英文句点"
        case .page(let target):
            let title: String
            switch target {
            case .letters: title = "ABC"
            case .numbers, .numpad: title = "123"
            case .symbols: title = "#+="
            }
            cell.titleLabel.text = title
            cell.titleLabel.font = .systemFont(ofSize: 15, weight: .semibold)
            cell.accessibilityLabel = target == .letters ? "切换字母键盘" : title
        case .phoneSymbols:
            cell.titleLabel.text = "+*#"
            cell.titleLabel.font = .systemFont(ofSize: 15, weight: .semibold)
            cell.accessibilityLabel = "电话符号"
        case .language:
            cell.fill = Self.modifier
            cell.pressedFill = Self.modifierPressed
            cell.isLetterCap = false
            cell.titleLabel.attributedText = Self.languageTitle(chinese: chinese)
            cell.accessibilityLabel = chinese ? "切换英文" : "切换中文"
        case .space:
            cell.fill = Self.normal
            cell.pressedFill = Self.normalPressed
            cell.isLetterCap = true
            cell.titleLabel.text = nil
            cell.showsSpaceIndicator = true
            cell.accessibilityLabel = "空格"
        case .globe:
            cell.isAccessibilityElement = false
        case .delete:
            cell.accessibilityLabel = "退格"
            let cfg = UIImage.SymbolConfiguration(pointSize: compact ? 16 : 17.5, weight: .medium)
            cell.normalIcon = UIImage(systemName: "delete.left", withConfiguration: cfg)
            cell.pressedIcon = UIImage(systemName: "delete.left.fill", withConfiguration: cfg)
        case .shift, .enter:
            break
        }
    }

    private func updateCase() {
        layoutVersion &+= 1
        guard page == .letters else { return }
        let compact = bounds.height > 0 && bounds.height < 205
        let extraTall = bounds.height >= 275
        let letterFont = Self.letterFont(compact: compact, extraTall: extraTall, uppercase: shift != .off)
        let shiftConfig = UIImage.SymbolConfiguration(pointSize: compact ? 15.5 : 17, weight: .medium)
        for row in rows {
            for cell in row {
                switch cell.stroke {
                case .type(let letter) where letter != "'":
                    let shown = shift == .off ? letter : letter.uppercased()
                    cell.titleLabel.text = shown
                    cell.titleLabel.font = letterFont
                    cell.accessibilityLabel = shown
                case .shift:
                    let symbol = shift == .locked ? "capslock.fill" : shift == .once ? "shift.fill" : "shift"
                    cell.normalIcon = UIImage(systemName: symbol, withConfiguration: shiftConfig)
                    cell.pressedIcon = nil
                    cell.accessibilityLabel = shift == .locked ? "大写锁定" : "切换大小写"
                    cell.fill = shift == .off ? Self.modifier : Self.normal
                    cell.pressedFill = shift == .off ? Self.modifierPressed : Self.normalPressed
                    cell.isLetterCap = shift != .off
                default: break
                }
            }
        }
    }

    private func updateReturnKey() {
        guard let key = rows.last?.last else { return }
        if composing {
            key.titleLabel.text = "确认"
            key.titleLabel.font = .systemFont(ofSize: 15.5, weight: .semibold)
            key.fill = Self.modifier
            key.pressedFill = Self.modifierPressed
            key.titleLabel.textColor = Palette.primary
            key.accessibilityLabel = "确认"
            return
        }
        let display = embeddedReturnKeyDisplay?() ?? InputFieldProfile.returnKeyDisplay(for: proxy?.returnKeyType ?? .default)
        key.titleLabel.text = display.title
        key.titleLabel.font = .systemFont(ofSize: 15.5, weight: display.isAction ? .semibold : .medium)
        key.fill = display.isAction ? Self.action : Self.modifier
        key.pressedFill = display.isAction ? Self.actionPressed : Self.modifierPressed
        key.titleLabel.textColor = display.isAction ? .white : Palette.primary
        key.accessibilityLabel = display.title
    }

    private static func languageTitle(chinese: Bool) -> NSAttributedString {
        let primary = chinese ? "中" : "英"
        let secondary = chinese ? "英" : "中"
        let result = NSMutableAttributedString(string: primary, attributes: [
            .font: UIFont.systemFont(ofSize: 15.5, weight: .semibold),
            .foregroundColor: Palette.primary,
            .baselineOffset: 1.5
        ])
        result.append(NSAttributedString(string: "/", attributes: [
            .font: UIFont.systemFont(ofSize: 10.5, weight: .regular),
            .foregroundColor: Palette.secondary.withAlphaComponent(0.45)
        ]))
        result.append(NSAttributedString(string: secondary, attributes: [
            .font: UIFont.systemFont(ofSize: 11.5, weight: .medium),
            .foregroundColor: Palette.secondary.withAlphaComponent(0.75),
            .baselineOffset: -1.5
        ]))
        return result
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        let height = bounds.height
        guard width > 0, height > 0, !rows.isEmpty else { return }

        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            defer { CATransaction.commit() }

            let compact = height < 205
            let tall = height >= 275
            let letters = Self.letterFont(compact: compact, extraTall: tall, uppercase: shift != .off)
            let symbols = UIFont.systemFont(ofSize: compact ? 18 : (tall ? 21 : 20), weight: .medium)
            let digits = UIFont.systemFont(ofSize: compact ? 21 : (tall ? 26.5 : 25), weight: .medium)
            let dot = UIFont.systemFont(ofSize: compact ? 22 : (tall ? 27 : 26), weight: .semibold)
            regions = page.geometry(rows.map { $0.map { $0.stroke } }, size: bounds.size, globe: globe, secure: secure)
            for (index, row) in rows.enumerated() {
                for (col, cell) in row.enumerated() {
                    cell.frame = regions[index][col].frame
                    if case .type(let text) = cell.stroke {
                        if page.isNumpad {
                            cell.titleLabel.font = text == "." ? dot : digits
                        } else if page != .letters || text != "'" {
                            cell.titleLabel.font = page == .letters ? letters : symbols
                        }
                    }
                    if cell.stroke == .globe { globeButton.frame = cell.frame }
                }
            }
        }
    }

    func edgeSnapHitTest(_ point: CGPoint, allowTop: Bool) -> UIView? {
        guard !isHidden, alpha > 0.01, isUserInteractionEnabled,
              bounds.width > 0, bounds.height > 0 else { return nil }
        guard KeyboardEdgeSnapSpec.shouldSnapToGrid(
            pointInGrid: point,
            gridBounds: bounds,
            snapLeft: snapLeftEdge,
            snapRight: snapRightEdge,
            allowTop: allowTop
        ) else { return nil }
        let clamped = KeyboardEdgeSnapSpec.clampedPoint(in: bounds, point: point)
        if !globeButton.isHidden && globeButton.frame.contains(clamped) {
            return globeButton
        }
        return self
    }

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard !isHidden, alpha > 0.01, isUserInteractionEnabled else { return nil }
        if regions.isEmpty && !rows.isEmpty { layoutIfNeeded() }
        if !globeButton.isHidden && globeButton.frame.contains(point) {
            return globeButton
        }
        if bounds.contains(point) {
            return self
        }
        // Top-edge snap is delegated to parent containers so candidate bar / strip always wins.
        return edgeSnapHitTest(point, allowTop: false)
    }

    private func cell(at point: CGPoint) -> KeyCellView? {
        guard !rows.isEmpty, bounds.height > 0, bounds.width > 0 else { return nil }
        if regions.isEmpty { layoutIfNeeded() }
        // The pressed transform shifts and shrinks the visible face. Resting rectangles
        // come from the same geometry used in KeyCellView.layoutSubviews.
        let hit = page.hit(point, in: regions, mask: nextPinyinMask) { row, col in
            let cell = rows[row][col]
            guard cell.isPressed else { return regions[row][col].face }
            return cell.face.frame.offsetBy(dx: cell.frame.minX, dy: cell.frame.minY)
        }
        guard let hit else { return nil }
        return rows[hit.row][hit.col]
    }

    private func upperRow2LetterCell(nearX x: CGFloat) -> KeyCellView? {
        guard page == .letters, rows.count >= 3 else { return nil }
        let clampedX = min(max(0, x), bounds.width)
        let row2 = rows[2]
        guard let directlyAbove = row2.first(where: { clampedX >= $0.frame.minX && clampedX <= $0.frame.maxX }) else {
            return nil
        }
        if case .type(let s) = directlyAbove.stroke, s != "'", directlyAbove.isEnabledCell {
            return directlyAbove
        }
        return nil
    }

    private func isProtectedBottomSwitch(_ stroke: KeyStroke) -> Bool {
        switch stroke {
        case .language:
            return true
        case .page(.numbers), .page(.symbols), .phoneSymbols:
            return page == .letters
        default:
            return false
        }
    }

    private static func isCharacterStroke(_ stroke: KeyStroke) -> Bool {
        if case .type = stroke { return true }
        return false
    }

    // MARK: - Whole-Surface Multi-Touch Engine (Rollover + 0ms Feedback + Swipe-Up Punctuation + Trackpad)

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        guard !isTrackpadActive else { return }
        let now = ProcessInfo.processInfo.systemUptime
        beganScratch.removeAll(keepingCapacity: true)
        beganScratch.append(contentsOf: touches)
        defer { beganScratch.removeAll(keepingCapacity: true) }
        func order(_ touch: UITouch) -> KeyDownOrder {
            let point = touch.location(in: self)
            return KeyDownOrder(time: touch.timestamp, shift: cell(at: point)?.stroke == .shift, point: point)
        }
        orderTouches(&beganScratch) { order($0) < order($1) }
        // Freeze the entire UIKit batch before any synchronous callback can reuse a cell.
        var onceAvailable = shift == .once && !activeTouches.values.contains {
            !$0.committed && $0.cell != nil && $0.stroke.showsPopup
        }
        for touch in beganScratch {
            let point = touch.location(in: self)
            guard var target = cell(at: point) else { continue }

            // Zero silent drop: taps inside the switch key's visual face ALWAYS fire immediately.
            // Only composing-state taps in the empty gap strictly above 中/英 or 123 within 70ms
            // of a letter tap redirect upward to the Row 2 letter directly above (if any).
            if isProtectedBottomSwitch(target.stroke) {
                let elapsed = lastLetterKeyTime > 0 ? (now - lastLetterKeyTime) : .greatestFiniteMagnitude
                let localPoint = convert(point, to: target)
                if TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
                    pointInKey: localPoint,
                    faceFrame: target.face.frame,
                    elapsedSinceLastLetter: elapsed,
                    composing: composing
                ), let upperCell = upperRow2LetterCell(nearX: point.x) {
                    target = upperCell
                }
            }

            let id = ObjectIdentifier(touch)
            let key = target.stroke
            var chord = false
            for held in activeTouches.values where held.cell != nil {
                if held.state.holdShift(for: key, on: page) { chord = true }
            }
            let down = KeyDownSnapshot(layoutVersion: layoutVersion, page: page, frozenKey: key,
                uppercase: chord || shift == .locked || onceAvailable, chinese: chinese, mask: nextPinyinMask,
                gap: !target.face.frame.contains(convert(point, to: target)))
            if key.showsPopup { onceAvailable = false }
            nextTouchSeq &+= 1
            let track = spareTracks.popLast() ?? makeTrack(id: id, cell: target, snapshot: down)
            track.begin(id: id, seq: nextTouchSeq, target: target, down: down, point: point)
            activeTouches[id] = track
            if case .type(let text) = track.state.frozenStroke {
                showPopupIfNeeded(for: id, cell: target, overrideText: text)
            }
            playKeyFeedback(for: key)
        }

        for touch in beganScratch {
            let id = ObjectIdentifier(touch)
            guard let track = activeTouches[id] else { continue }
            if track.snapshot.stopsDelete { stopDeleting() }
            rolloverScratch.removeAll(keepingCapacity: true)
            for other in activeTouches.values where other.cell != nil && !other.isTrackpad &&
                other.state.rollsOver(before: track.downSeq) {
                rolloverScratch.append(other)
            }
            orderTouches(&rolloverScratch) { $0.downSeq < $1.downSeq }
            for other in rolloverScratch where activeTouches[other.id] === other && !other.committed {
                other.cancelTimers()
                popupOverlay?.dismiss(for: other.id, dwell: false, rollover: other.stroke.showsPopup)
                dispatch(other)
            }
            guard activeTouches[id] === track else { continue }
            let down = track.snapshot
            if down.shouldRecalibrate(page: page, mask: nextPinyinMask),
               let next = cell(at: track.startPoint), next !== track.cell,
               case .type(let text) = next.stroke, text != "'" {
                retarget(track, to: next)
            }
            if track.stroke == .delete {
                dispatch(track)
                if activeTouches[id] === track { track.armHold(after: 0.38) }
            } else if track.stroke == .space {
                track.armHold(after: 0.34)
            }
        }
    }

    private func retarget(_ track: TouchTrack, to next: KeyCellView) {
        track.releaseCell()
        track.cell = next
        track.state.replacement = next.stroke
        next.setPressed(true)
        if case .type(let text) = track.snapshot.output(track.stroke) {
            showPopupIfNeeded(for: track.id, cell: next, overrideText: text)
        }
    }

    private func dispatch(_ track: TouchTrack) {
        let stroke = track.state.settle(swiped: track.compoundSwipedUp)
        if track.state.usedAsChord {
            lastShift = 0
            autoShiftActive = false
            shift = shift.released(chord: true, doubleTap: false)
            updateCase()
            return
        }
        if let stroke { commit(stroke) }
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent?) {
        collectActive(touches)
        defer { endedScratch.removeAll(keepingCapacity: true) }
        for (touch, _) in endedScratch {
            let id = ObjectIdentifier(touch)
            guard let track = activeTouches[id] else { continue }
            let point = touch.location(in: self)

            if track.isTrackpad && trackpadTouchID == id {
                handleTrackpadMove(to: point)
                continue
            }

            if track.initialStroke == .delete {
                if !track.cancelledByDragOut && (point.y < -24 || !track.initialFrame.insetBy(dx: -18, dy: -18).contains(point)) {
                    track.cancelTimers()
                    track.releaseCell()
                    track.cancelledByDragOut = true
                }
                continue
            }

            if track.committed || track.cancelledByDragOut { continue }

            // Compound punctuation key: upward swipe switches preview & commit from ","/"，" to "."/"。"
            if track.stroke == .compoundPunctuation, let compCell = track.cell {
                let dy = point.y - track.startPoint.y
                let dx = abs(point.x - track.startPoint.x)
                if point.y < -58 || dx > max(56, compCell.bounds.width * 1.45) {
                    track.releaseCell()
                    track.cancelledByDragOut = true
                    popupOverlay?.dismiss(for: id, dwell: false)
                    continue
                }
                let resolved = KeyboardLayoutSpec.resolveCompoundPunctuation(
                    chinese: track.snapshot.chinese,
                    dy: dy,
                    currentlySwiped: track.compoundSwipedUp
                )
                if resolved.swipedUp != track.compoundSwipedUp {
                    track.compoundSwipedUp = resolved.swipedUp
                    compCell.isCompoundSwipedUp = resolved.swipedUp
                    selectionFeedback.selectionChanged()
                    selectionFeedback.prepare()
                    showPopupIfNeeded(for: id, cell: compCell, overrideText: resolved.text)
                }
                continue
            }

            if track.initialStroke == .space && track.holdArmed {
                let dist = hypot(point.x - track.startPoint.x, point.y - track.startPoint.y)
                if dist > 12 {
                    track.cancelTimers()
                } else {
                    continue
                }
            }

            // Character keys: allow gentle micro-slide onto an adjacent character key,
            // cancel completely on drag-out past cancel threshold.
            // If thumb briefly rolls onto a non-character key (e.g. bottom row z/x/c/v/b/n/m -> Space/123/中英),
            // lock the last valid character cell instead of swallowing the tap!
            if Self.isCharacterStroke(track.initialStroke) {
                if TypingMistouchSpec.shouldCancelCharacterByDragOut(
                    startPoint: track.startPoint,
                    currentPoint: point,
                    keyWidth: track.initialFrame.width,
                    gridBounds: bounds
                ) {
                    track.releaseCell()
                    track.cancelledByDragOut = true
                    popupOverlay?.dismiss(for: id, dwell: false)
                    continue
                }
                if track.snapshot.layoutVersion == layoutVersion, let nextCell = cell(at: point), Self.isCharacterStroke(nextCell.stroke) {
                    if let currentCell = track.cell, nextCell !== currentCell {
                        let curCenter = CGPoint(x: currentCell.frame.midX, y: currentCell.frame.midY)
                        let nextCenter = CGPoint(x: nextCell.frame.midX, y: nextCell.frame.midY)
                        if TypingMistouchSpec.shouldRetargetCharacterKey(
                            startPoint: track.startPoint,
                            currentPoint: point,
                            currentKeyCenter: curCenter,
                            candidateKeyCenter: nextCenter,
                            keyWidth: track.initialFrame.width,
                            isOnInitialKey: currentCell === track.initialCell
                        ) {
                            retarget(track, to: nextCell)
                        }
                    }
                }
                continue
            }

            // Non-character keys (中/英, 123, Space, Shift, Enter): dragging outside the key cancels it cleanly.
            let slopRect = track.initialFrame.insetBy(dx: -20, dy: -20)
            let inside = point.y >= -24 && slopRect.contains(point)
            if inside {
                if track.cell !== track.initialCell {
                    track.cell = track.initialCell
                    track.initialCell.setPressed(true)
                }
            } else {
                track.releaseCell()
                popupOverlay?.dismiss(for: id, dwell: false)
            }
        }
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        finish(touches, cancelled: false)
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        finish(touches, cancelled: true)
    }

    private func collectActive(_ touches: Set<UITouch>) {
        endedScratch.removeAll(keepingCapacity: true)
        for touch in touches {
            if let track = activeTouches[ObjectIdentifier(touch)] { endedScratch.append((touch, track)) }
        }
        orderTouches(&endedScratch) { $0.1.downSeq < $1.1.downSeq }
    }

    private func finish(_ touches: Set<UITouch>, cancelled: Bool) {
        collectActive(touches)
        for (_, track) in endedScratch {
            let id = track.id
            guard activeTouches.removeValue(forKey: id) === track else { continue }
            track.cancelTimers()
            let fire = !cancelled && !track.committed && !track.isTrackpad && track.cell != nil
            track.releaseCell()
            if track.isTrackpad && trackpadTouchID == id { endTrackpad() }
            if fire { dispatch(track) }
            popupOverlay?.dismiss(for: id, dwell: fire && track.stroke.showsPopup)
            spareTracks.append(track)
        }
        endedScratch.removeAll(keepingCapacity: true)
    }

    private func cancelAllTouches() {
        if isTrackpadActive { endTrackpad() }
        for track in activeTouches.values {
            track.cancelTimers()
            track.releaseCell()
            spareTracks.append(track)
        }
        activeTouches.removeAll(keepingCapacity: true)
        popupOverlay?.dismissAll()
    }

    private func playKeyFeedback(for stroke: KeyStroke) {
        UIDevice.current.playInputClick()
        switch stroke {
        case .delete, .enter:
            actionImpact.impactOccurred(intensity: 0.48)
        case .space, .shift, .page, .phoneSymbols, .language, .globe:
            modifierImpact.impactOccurred(intensity: 0.78)
        case .type, .compoundPunctuation:
            letterImpact.impactOccurred(intensity: 0.65)
        }
        // Decouple prepare() from rapid continuous taps to avoid redundant Taptic XPC chatter.
        let now = ProcessInfo.processInfo.systemUptime
        if now - lastHapticPrepare >= 0.45 {
            lastHapticPrepare = now
            DispatchQueue.main.async { [weak self] in
                self?.letterImpact.prepare()
                self?.modifierImpact.prepare()
                self?.actionImpact.prepare()
            }
        }
    }

    private func showPopupIfNeeded(for id: ObjectIdentifier, cell: KeyCellView, overrideText: String? = nil) {
        guard !page.isNumpad, cell.stroke.showsPopup, let overlay = popupOverlay else { return }
        guard let text = overrideText ?? cell.titleLabel.text, !text.isEmpty else { return }
        let frameInOverlay = convert(cell.frame, to: overlay)
        overlay.show(for: id, text: text, keyFrame: frameInOverlay)
    }

    // MARK: - Two-Stage Backspace Repeat (380ms hold -> 85ms x8 -> 40ms)

    private func fireDeleteRepeat(for track: TouchTrack) {
        guard window != nil, activeTouches[track.id] === track else { return }
        track.deleteCount += 1
        UIDevice.current.playInputClick()
        if track.deleteCount <= 8 || track.deleteCount % 2 == 0 {
            actionImpact.impactOccurred(intensity: 0.40)
        }
        commit(.delete)
        let interval: TimeInterval = track.deleteCount >= 9 ? 0.040 : 0.085
        if track.holdArmed && activeTouches[track.id] === track { track.armHold(after: interval) }
    }

    // MARK: - Spacebar Trackpad (340ms hold, idle or composing)

    private func beginTrackpad(for track: TouchTrack) {
        track.cancelTimers()
        track.isTrackpad = true
        track.releaseCell()
        lastEnglishSpaceTime = 0
        isTrackpadActive = true
        trackpadTouchID = track.id
        trackpadLastX = track.startPoint.x
        trackpadAccumulator = 0
        trackpadVelocitySamples.removeAll(keepingCapacity: true)
        trackpadVelocitySamples.append((ProcessInfo.processInfo.systemUptime, track.startPoint.x))
        trackpadEdgeDir = 0
        trackpadEdgeTimer?.invalidate()
        trackpadEdgeTimer = nil

        rolloverScratch.removeAll(keepingCapacity: true)
        for other in activeTouches.values where other !== track { rolloverScratch.append(other) }
        for other in rolloverScratch {
            let otherID = other.id
            other.cancelTimers()
            other.releaseCell()
            spareTracks.append(other)
            popupOverlay?.dismiss(for: otherID, dwell: false)
            activeTouches.removeValue(forKey: otherID)
        }

        mediumImpact.impactOccurred(intensity: 0.72)
        mediumImpact.prepare()
        selectionFeedback.prepare()
        setTrackpadDimmed(true)
        onTrackpadChanged?(true)
    }

    private func handleTrackpadMove(to point: CGPoint) {
        let now = ProcessInfo.processInfo.systemUptime
        let dx = point.x - trackpadLastX
        trackpadLastX = point.x

        trackpadVelocitySamples.append((now, point.x))
        trackpadVelocitySamples.removeAll { now - $0.time > 0.05 }
        var vx: CGFloat = 0
        if let oldest = trackpadVelocitySamples.first, now - oldest.time > 0.008 {
            vx = abs(point.x - oldest.x) / CGFloat(now - oldest.time)
        }

        let step: CGFloat
        if composing {
            step = 14.0
        } else {
            let baseStep: CGFloat = bounds.height < 205 ? 11.0 : 9.0
            let accel = max(0, vx - 350) / 140
            step = min(baseStep, max(5.0, baseStep - accel))
        }

        trackpadAccumulator += dx
        while abs(trackpadAccumulator) >= step {
            let dir = trackpadAccumulator > 0 ? 1 : -1
            stepCursor(dir)
            trackpadAccumulator -= CGFloat(dir) * step
        }

        let edgeMargin: CGFloat = 20
        if point.x <= edgeMargin && (dx <= 0 || trackpadEdgeDir == -1) {
            startEdgeScroll(dir: -1)
        } else if point.x >= bounds.width - edgeMargin && (dx >= 0 || trackpadEdgeDir == 1) {
            startEdgeScroll(dir: 1)
        } else {
            stopEdgeScroll()
        }
    }

    private func stepCursor(_ dir: Int) {
        let moved = onMoveCursor?(dir) ?? false
        if moved {
            let now = ProcessInfo.processInfo.systemUptime
            if now - trackpadLastHaptic >= 0.028 {
                trackpadLastHaptic = now
                selectionFeedback.selectionChanged()
                selectionFeedback.prepare()
            }
        }
    }

    private func startEdgeScroll(dir: Int) {
        guard trackpadEdgeDir != dir || trackpadEdgeTimer == nil else { return }
        trackpadEdgeDir = dir
        trackpadEdgeTimer?.invalidate()
        trackpadEdgeTimer = Timer.scheduledTimer(withTimeInterval: 0.11, repeats: true) { [weak self] timer in
            guard let self, self.isTrackpadActive, self.window != nil else { timer.invalidate(); return }
            self.stepCursor(dir)
        }
    }

    private func stopEdgeScroll() {
        trackpadEdgeDir = 0
        trackpadEdgeTimer?.invalidate()
        trackpadEdgeTimer = nil
    }

    private func endTrackpad() {
        stopEdgeScroll()
        isTrackpadActive = false
        trackpadTouchID = nil
        trackpadAccumulator = 0
        trackpadVelocitySamples.removeAll()
        setTrackpadDimmed(false)
        onTrackpadChanged?(false)
        syncAutoCapitalization()
    }

    private func setTrackpadDimmed(_ dimmed: Bool) {
        let apply = {
            for cell in self.cellPool where !cell.isHidden {
                cell.setDimmed(dimmed)
            }
            self.globeButton.setDimmed(dimmed)
        }
        if UIAccessibility.isReduceMotionEnabled {
            apply()
        } else {
            UIView.animate(withDuration: 0.14, delay: 0, options: [.beginFromCurrentState, .curveEaseOut], animations: apply)
        }
    }

    // MARK: - Key Commit

    private func commit(_ stroke: KeyStroke) {
        guard proxy != nil || embeddedMode else { return }
        if stroke != .shift { lastShift = 0 }
        if stroke != .space { lastEnglishSpaceTime = 0 }

        switch stroke {
        case .shift:
            let now = ProcessInfo.processInfo.systemUptime
            shift = shift.released(chord: false, doubleTap: !autoShiftActive && now - lastShift < 0.35)
            autoShiftActive = false
            lastShift = now
            updateCase()
            return
        case .language:
            let wasLetters = page == .letters
            let wasChinese = chinese
            page = .letters
            send?(.toggle)
            if wasChinese == chinese && !wasLetters { configureLayout() }
        case .page(let target):
            send?(.numbers)
            page = target
            configureLayout()
        case .phoneSymbols:
            send?(.numbers)
            page = .symbols
            configureLayout()
        case .compoundPunctuation:
            preconditionFailure("Compound punctuation is resolved from the DOWN snapshot")
        case .type(let text):
            onCharacterTyped?()
            let isLetter = page == .letters && text.count == 1 && text.first?.isLetter == true
            if isLetter {
                lastLetterKeyTime = ProcessInfo.processInfo.systemUptime
            }
            send?(.type(text))
            if shift == .once { shift = .off; autoShiftActive = false; updateCase() }
            // Avoid synchronous documentContextBeforeInput XPC after typing letters/digits
            // since mid-word characters never trigger sentence-start auto-capitalization.
            let isWordChar = text.count == 1 && (text.first?.isLetter == true || text.first?.isNumber == true)
            if !isWordChar {
                syncAutoCapitalization()
            }
        case .space:
            onCharacterTyped?()
            var cachedBeforeForAutoCap: String?
            var didReadBefore = false
            if !chinese && !composing && !secure && allowsEnglishAutoText {
                let now = ProcessInfo.processInfo.systemUptime
                let elapsed = lastEnglishSpaceTime > 0 ? (now - lastEnglishSpaceTime) : .greatestFiniteMagnitude
                if elapsed <= KeyboardLayoutSpec.doubleSpaceThreshold {
                    didReadBefore = true
                    cachedBeforeForAutoCap = proxy?.documentContextBeforeInput ?? embeddedContextBefore?()
                    if KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: cachedBeforeForAutoCap, elapsed: elapsed) {
                        lastEnglishSpaceTime = 0
                        onDoubleSpacePeriod?()
                        if page == .numbers || page == .symbols { page = .letters; configureLayout() }
                        if shift != .locked {
                            shift = .once
                            autoShiftActive = true
                            updateCase()
                        }
                        updateReturnKey()
                        return
                    }
                }
                lastEnglishSpaceTime = now
            }
            send?(.space)
            if page == .numbers || page == .symbols { page = .letters; configureLayout() }
            if didReadBefore {
                if !chinese && !secure && allowsEnglishAutoText && shift != .locked &&
                    proxy?.autocapitalizationType != UITextAutocapitalizationType.none {
                    let shouldCap = KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: (cachedBeforeForAutoCap ?? "") + " ")
                    if shouldCap && shift == .off {
                        shift = .once; autoShiftActive = true; updateCase()
                    } else if !shouldCap && shift == .once && autoShiftActive {
                        shift = .off; autoShiftActive = false; updateCase()
                    }
                }
            } else {
                syncAutoCapitalization()
            }
        case .enter:
            onCharacterTyped?()
            send?(.enter)
            if page == .numbers || page == .symbols { page = .letters; configureLayout() }
            if !chinese && !secure && allowsEnglishAutoText && shift != .locked &&
                proxy?.autocapitalizationType != UITextAutocapitalizationType.none {
                if shift == .off {
                    shift = .once
                    autoShiftActive = true
                    updateCase()
                }
            } else {
                syncAutoCapitalization()
            }
        case .delete:
            send?(.delete)
            syncAutoCapitalization()
        case .globe:
            return
        }
        updateReturnKey()
    }
}
