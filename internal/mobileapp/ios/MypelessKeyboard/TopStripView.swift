import UIKit

// Unified 44pt (36pt landscape) Top Strip state machine.
// Strict mutually exclusive modes, zero height jitter across all non-secure states.
final class TopStripView: UIView {
    typealias Mode = TopStripMode

    enum DotTone {
        case ready, discovering, offline
        var color: UIColor {
            switch self {
            case .ready: return Palette.mint
            case .discovering: return Palette.amber
            case .offline: return Palette.rgb(0x94a3b8)
            }
        }
    }

    enum ClipboardDisplay: Equatable {
        case none
        case hint(label: String)
        case preview(snippet: String)
        case linkExtract(preferredTitles: [String], compactTitles: [String], secondaryTitle: String, accessibilityLabel: String)
        case pureLink(summary: String)
        case synced(originName: String, preview: String)
    }

    // Precision Squircle elevated button used across idle and drawer top strip.
    private final class ElevatedPillButton: UIButton {
        var normalFill: UIColor = Palette.surface { didSet { updateVisuals() } }
        var pressedFill: UIColor = Palette.pressed { didSet { updateVisuals() } }
        var defaultBorderColor: UIColor = Palette.border { didSet { updateBorder() } }
        var activeBorderColor: UIColor? { didSet { updateBorder() } }
        var chromeAlpha: CGFloat = 1.0 {
            didSet {
                if oldValue != chromeAlpha {
                    updateVisuals()
                    updateBorder()
                }
            }
        }
        var squircleRadius: CGFloat = 10 {
            didSet {
                if oldValue != squircleRadius { setNeedsLayout() }
            }
        }

        override init(frame: CGRect) {
            super.init(frame: frame)
            layer.cornerCurve = .continuous
            layer.shadowColor = Palette.rgb(0x0f172a).cgColor
            layer.shadowOffset = CGSize(width: 0, height: 1)
            layer.shadowRadius = 2.0
            layer.borderWidth = 0.5
            updateVisuals()
            updateBorder()
        }

        required init?(coder: NSCoder) { fatalError() }

        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                updateVisuals()
            }
        }

        override func layoutSubviews() {
            super.layoutSubviews()
            let r = min(squircleRadius, min(bounds.height / 2, bounds.width / 2))
            if layer.cornerRadius != r {
                layer.cornerRadius = r
            }
            layer.shadowPath = UIBezierPath(roundedRect: bounds, cornerRadius: r).cgPath
        }

        override func traitCollectionDidChange(_ previous: UITraitCollection?) {
            super.traitCollectionDidChange(previous)
            if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
                updateVisuals()
                updateBorder()
            }
        }

        var hitOutset: UIEdgeInsets = .zero

        override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
            if hitOutset == .zero { return super.point(inside: point, with: event) }
            return bounds.inset(by: hitOutset).contains(point)
        }

        private func updateVisuals() {
            let dark = traitCollection.userInterfaceStyle == .dark
            let base = isHighlighted ? pressedFill : normalFill
            backgroundColor = chromeAlpha >= 0.999 ? base : base.withAlphaComponent(base.resolvedColor(with: traitCollection).cgColor.alpha * chromeAlpha)
            layer.shadowColor = (dark ? UIColor.black : Palette.rgb(0x0f172a)).cgColor
            layer.shadowOpacity = Float((dark ? 0.14 : 0.07) * Double(chromeAlpha))
        }

        private func updateBorder() {
            let border = activeBorderColor ?? defaultBorderColor
            let resolved = border.resolvedColor(with: traitCollection)
            layer.borderColor = chromeAlpha >= 0.999 ? resolved.cgColor : resolved.withAlphaComponent(resolved.cgColor.alpha * chromeAlpha).cgColor
        }
    }

    private final class CapsuleSegmentButton: UIButton {
        var restingFill: UIColor = .clear {
            didSet { if !isHighlighted { backgroundColor = restingFill } }
        }

        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                backgroundColor = isHighlighted ? Palette.capsulePressed : restingFill
            }
        }
    }

    private final class CenterCapsuleView: UIView {
        var onPrimaryTap: (() -> Void)?
        var onSecondaryTap: (() -> Void)?
        var onDismissTap: (() -> Void)?

        private let primaryButton = CapsuleSegmentButton(type: .custom)
        private let iconView = UIImageView()
        private let titleLabel = UILabel()
        private let secondaryDivider = UIView()
        private let secondaryButton = CapsuleSegmentButton(type: .custom)
        private let secondaryLabel = UILabel()
        private let divider = UIView()
        private let closeButton = CapsuleSegmentButton(type: .custom)
        private let closeIconView = UIImageView()

        private var symbolName = ""
        private var preferredTitles: [String] = []
        private var compactTitles: [String] = []
        private var secondaryTitle: String?
        private var lastCompact: Bool?
        private var lastSymbolName: String?

        override init(frame: CGRect) {
            super.init(frame: frame)
            isHidden = true
            clipsToBounds = true
            backgroundColor = Palette.capsuleSurface
            layer.cornerRadius = 17
            layer.cornerCurve = .continuous
            layer.borderWidth = 0.5
            layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor

            primaryButton.backgroundColor = .clear
            primaryButton.accessibilityTraits = .button
            primaryButton.addAction(UIAction { [weak self] _ in self?.onPrimaryTap?() }, for: .touchUpInside)
            addSubview(primaryButton)

            iconView.contentMode = .scaleAspectFit
            iconView.isUserInteractionEnabled = false
            primaryButton.addSubview(iconView)

            titleLabel.font = .systemFont(ofSize: 13, weight: .medium)
            titleLabel.textColor = Palette.primary
            titleLabel.lineBreakMode = .byTruncatingTail
            titleLabel.isUserInteractionEnabled = false
            primaryButton.addSubview(titleLabel)

            secondaryDivider.backgroundColor = Palette.divider
            secondaryDivider.isUserInteractionEnabled = false
            secondaryDivider.isHidden = true
            addSubview(secondaryDivider)

            secondaryButton.backgroundColor = .clear
            secondaryButton.accessibilityTraits = .button
            secondaryButton.isHidden = true
            secondaryButton.addAction(UIAction { [weak self] _ in self?.onSecondaryTap?() }, for: .touchUpInside)
            addSubview(secondaryButton)

            secondaryLabel.font = .systemFont(ofSize: 12.5, weight: .medium)
            secondaryLabel.textColor = Palette.secondary
            secondaryLabel.textAlignment = .center
            secondaryLabel.lineBreakMode = .byClipping
            secondaryLabel.isUserInteractionEnabled = false
            secondaryButton.addSubview(secondaryLabel)

            divider.backgroundColor = Palette.divider
            divider.isUserInteractionEnabled = false
            addSubview(divider)

            closeButton.backgroundColor = .clear
            closeButton.accessibilityTraits = .button
            closeButton.addAction(UIAction { [weak self] _ in self?.onDismissTap?() }, for: .touchUpInside)
            addSubview(closeButton)

            closeIconView.tintColor = Palette.secondary
            closeIconView.contentMode = .center
            closeIconView.isUserInteractionEnabled = false
            closeButton.addSubview(closeIconView)
        }

        required init?(coder: NSCoder) { fatalError() }

        func configure(symbolName: String,
                       iconTint: UIColor,
                       preferredTitles: [String],
                       compactTitles: [String],
                       secondaryTitle: String? = nil,
                       accessibilityLabel: String,
                       secondaryAccessibilityLabel: String? = nil,
                       closeAccessibilityLabel: String) {
            self.symbolName = symbolName
            self.preferredTitles = preferredTitles
            self.compactTitles = compactTitles
            self.secondaryTitle = secondaryTitle
            iconView.tintColor = iconTint
            primaryButton.accessibilityLabel = accessibilityLabel
            secondaryButton.accessibilityLabel = secondaryAccessibilityLabel
            closeButton.accessibilityLabel = closeAccessibilityLabel
            lastSymbolName = nil
            setNeedsLayout()
        }

        func clear() {
            symbolName = ""
            preferredTitles = []
            compactTitles = []
            secondaryTitle = nil
            titleLabel.text = nil
            secondaryLabel.text = nil
            primaryButton.accessibilityLabel = nil
            secondaryButton.accessibilityLabel = nil
            secondaryButton.isHidden = true
            secondaryDivider.isHidden = true
            isHidden = true
        }

        override func traitCollectionDidChange(_ previous: UITraitCollection?) {
            super.traitCollectionDidChange(previous)
            if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
                layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
            }
        }

        func layout(leftBound: CGFloat, rightBound: CGFloat, stripHeight: CGFloat, hairline: CGFloat) {
            let maxW = max(0, rightBound - leftBound)
            guard maxW >= 84, let firstPreferred = preferredTitles.first, !firstPreferred.isEmpty else {
                frame = .zero
                return
            }

            let compact = stripHeight < 40
            let hasIcon = !symbolName.isEmpty
            iconView.isHidden = !hasIcon
            if lastCompact != compact || lastSymbolName != symbolName {
                lastCompact = compact
                lastSymbolName = symbolName
                titleLabel.font = .systemFont(ofSize: compact ? 12 : 13, weight: .medium)
                secondaryLabel.font = .systemFont(ofSize: compact ? 11.5 : 12.5, weight: .medium)
                if hasIcon {
                    let iconCfg = UIImage.SymbolConfiguration(pointSize: compact ? 11.5 : 12.5, weight: .medium)
                    iconView.image = UIImage(systemName: symbolName, withConfiguration: iconCfg)
                } else {
                    iconView.image = nil
                }
                let closeCfg = UIImage.SymbolConfiguration(pointSize: compact ? 10 : 10.5, weight: .semibold)
                closeIconView.image = UIImage(systemName: "xmark", withConfiguration: closeCfg)
            }

            let hasSecondary = !(secondaryTitle?.isEmpty ?? true)
            secondaryButton.isHidden = !hasSecondary
            secondaryDivider.isHidden = !hasSecondary

            let capH: CGFloat = min(36, stripHeight - 8)
            let capY = (stripHeight - capH) / 2
            let closeW: CGFloat = compact ? 28 : 30
            let leadPad: CGFloat = hasSecondary ? (compact ? 9 : 10) : (compact ? 10 : 11)
            let iconSize: CGFloat = compact ? 13 : 14
            let iconGap: CGFloat = hasSecondary ? 4.5 : 5
            let iconAreaW: CGFloat = hasIcon ? (iconSize + iconGap) : 0
            let trailPad: CGFloat = hasSecondary ? (compact ? 7 : 8) : (compact ? 8 : 9)

            var secW: CGFloat = 0
            if hasSecondary, let secText = secondaryTitle {
                if secondaryLabel.text != secText {
                    secondaryLabel.text = secText
                }
                let secFont = secondaryLabel.font as Any
                let secTextW = ceil((secText as NSString).size(withAttributes: [.font: secFont]).width)
                let secPad: CGFloat = compact ? 8 : 9
                secW = max(compact ? 38 : 42, secTextW + secPad * 2)
            }

            let secondaryChromeW: CGFloat = hasSecondary ? (hairline + secW) : 0
            let chromeW = leadPad + iconAreaW + trailPad + secondaryChromeW + hairline + closeW

            let font = titleLabel.font as Any
            func measure(_ text: String) -> CGFloat {
                ceil((text as NSString).size(withAttributes: [.font: font]).width)
            }

            let candidates: [String]
            if compact {
                candidates = compactTitles.isEmpty ? preferredTitles : compactTitles
            } else {
                candidates = preferredTitles + compactTitles.filter { !preferredTitles.contains($0) }
            }

            var shownTitle = candidates.last ?? firstPreferred
            var shownTextW = measure(shownTitle)
            for candidate in candidates where !candidate.isEmpty {
                let w = measure(candidate)
                if chromeW + w <= maxW {
                    shownTitle = candidate
                    shownTextW = w
                    break
                }
            }

            if titleLabel.text != shownTitle {
                titleLabel.text = shownTitle
            }

            let naturalW = chromeW + shownTextW
            let desiredW = min(maxW, max(min(maxW, 100), naturalW))
            let capX = leftBound + max(0, (maxW - desiredW) / 2)

            frame = CGRect(x: capX, y: capY, width: desiredW, height: capH)
            layer.cornerRadius = compact ? 9.5 : 11

            let mainW = max(0, desiredW - closeW - hairline - secondaryChromeW)
            primaryButton.frame = CGRect(x: 0, y: 0, width: mainW, height: capH)
            if hasIcon {
                iconView.frame = CGRect(x: leadPad, y: (capH - iconSize) / 2, width: iconSize, height: iconSize)
            } else {
                iconView.frame = .zero
            }
            let labelX = leadPad + iconAreaW
            titleLabel.frame = CGRect(x: labelX, y: 0, width: max(0, mainW - labelX - trailPad), height: capH)

            let divH = max(8, capH - 14)
            let divY = (capH - divH) / 2
            var cursorX = mainW

            if hasSecondary {
                secondaryDivider.frame = CGRect(x: cursorX, y: divY, width: hairline, height: divH)
                cursorX += hairline
                secondaryButton.frame = CGRect(x: cursorX, y: 0, width: secW, height: capH)
                secondaryLabel.frame = secondaryButton.bounds
                cursorX += secW
            }

            divider.frame = CGRect(x: cursorX, y: divY, width: hairline, height: divH)
            cursorX += hairline
            closeButton.frame = CGRect(x: cursorX, y: 0, width: closeW, height: capH)
            closeIconView.frame = CGRect(x: -1, y: 0, width: closeW, height: capH)
        }
    }

    var onToggleDrawer: (() -> Void)?
    var onToggleDrawerHosts: (() -> Void)?
    var onOpenSettings: (() -> Void)?
    var onStartVoice: (() -> Void)?
    var onPolish: (() -> Void)?
    var onCancelTextPolish: (() -> Void)?
    var onPolishWithStyle: ((PolishStyle) -> Void)?
    var onRepolishWithStyle: ((PolishStyle) -> Void)?
    var onExitVoice: (() -> Void)?
    var onToggleVoiceHosts: (() -> Void)?
    var onSkipPolish: (() -> Void)?
    var onRevertToRaw: (() -> Void)?
    var onDismissRevertToRaw: (() -> Void)?
    var onPasteClipboard: (() -> Void)?
    var onPasteClipboardLink: (() -> Void)?
    var onDismissClipboard: (() -> Void)?
    var onPasteSyncedClipboard: (() -> Void)?
    var onDismissSyncedClipboard: (() -> Void)?
    var onSwitchForAutofill: (() -> Void)?
    var onDismissAutofill: (() -> Void)?
    var onReturnFromSuggestions: (() -> Void)?

    let candidateBar = CandidateBar()
    let englishSuggestions = EnglishSuggestions()

    private var stateMachine = TopStripStateMachine()
    var mode: Mode { stateMachine.mode }
    var embeddedMode: Bool = false {
        didSet {
            guard oldValue != embeddedMode else { return }
            applyEmbeddedMode()
        }
    }
    var contentTopInset: CGFloat = 0 {
        didSet {
            if oldValue != contentTopInset { setNeedsLayout() }
        }
    }

    // Trackpad hint container
    private let trackpadLabel = UILabel()

    // Idle & Clipboard container
    private let idleContainer = UIView()
    private let polishButton = ElevatedPillButton(type: .custom)
    private let polishIconView = UIImageView()

    // Single persistent left brand/status anchor (promoted above mode containers, 0pt jump)
    private let drawerButton = ElevatedPillButton(type: .custom)
    private let drawerIconView = UIImageView()
    private let statusDot = UIView()
    private let drawerAnchorDivider = UIView()
    private var currentDotTone: DotTone = .offline

    // Single persistent morphing right voice/compute pill (promoted above mode containers, 0pt jump)
    private let voiceLeadingDivider = UIView()
    private let voiceButton = ElevatedPillButton(type: .custom)
    private let voiceIconView = UIImageView()
    private let voiceTitleLabel = UILabel()
    private let voiceArmedDot = UIView()
    private var voiceArmed = false
    private var voiceEnabled = true
    private var morphAnimator: UIViewPropertyAnimator?
    private var morphGeneration: Int = 0
    private var voiceTitleAnimToken: Int = 0

    // Drawer header container (zero height jump, reuses 44pt/36pt strip)
    private let drawerContainer = UIView()
    private let drawerCollapseButton = ElevatedPillButton(type: .custom)
    private let drawerCollapseIcon = UIImageView()
    private let drawerHostPill = ElevatedPillButton(type: .custom)
    private let drawerHostIcon = UIImageView()
    private let drawerHostLabel = UILabel()
    private let drawerHostDot = UIView()
    private let drawerHostChevron = UIImageView()
    private let drawerSettingsButton = ElevatedPillButton(type: .custom)
    private let drawerSettingsIcon = UIImageView()
    private let drawerTitleLabel = UILabel()
    private var drawerHostsActive = false

    // Center capsules (sit centered inside idleContainer, mutually exclusive)
    private let clipCapsule = CenterCapsuleView()
    private let autofillCapsule = CenterCapsuleView()
    private let revertCapsule = CenterCapsuleView()
    private var clipDisplay: ClipboardDisplay = .none
    private var autofillPrompt: InputFieldProfile.AutofillPrompt?
    private var revertToRawVisible = false
    private var revertSameText = false
    private var lastAppliedPolishStyle: PolishStyle = .natural

    // Standalone compact inline AI polish direction picker & post-polish multi-action bar (never shown in embeddedMode)
    private let polishStyleBar = UIView()
    private var polishStyleButtons = [(style: PolishStyle, button: CapsuleSegmentButton)]()
    private let pickerSpark = UIImageView()
    private let textPolishingContainer = UIView()
    private let polishingTrack = UIView()
    private let polishingSpark = UIImageView()
    private let polishingLabel = UILabel()
    private let shimmer = CAGradientLayer()
    private let cancelPolishButton = ElevatedPillButton(type: .custom)
    private let polishStyleCloseButton = ElevatedPillButton(type: .custom)
    private let polishStyleCloseIcon = UIImageView()
    private var polishStylePickerVisible = false
    private var suppressNextPolishTap = false

    private let revertActionBar = UIView()
    private let revertActionRawButton = ElevatedPillButton(type: .custom)
    private var revertStyleButtons = [(style: PolishStyle, button: CapsuleSegmentButton)]()
    private let revertActionCloseButton = ElevatedPillButton(type: .custom)
    private let revertActionCloseIcon = UIImageView()

    // English suggestions wrapper (left anchor is owned persistently by TopStripView)
    private let englishContainer = UIView()

    // Voice mode strip
    private let voiceContainer = UIView()
    private let voiceBackButton = UIButton(type: .system)
    private let voiceDot = UIView()
    private let voiceStatusLabel = UILabel()
    private let voiceHostButton = UIButton(type: .system)
    private let voiceSkipPolishButton = ElevatedPillButton(type: .custom)
    private var voiceShowSparkLead = false

    private let bottomHairline = UIView()
    private var polishVisible: Bool { stateMachine.polishVisible }
    private var lastGlyphKey: String?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        setupTrackpad()
        setupIdleAndClipboard()
        setupDrawerBar()
        setupEnglishContainer()
        setupVoiceBar()
        setupTextPolishing()

        addSubview(candidateBar)
        candidateBar.isHidden = true

        setupPersistentAnchors()

        bottomHairline.isUserInteractionEnabled = false
        bottomHairline.backgroundColor = Palette.border
        bottomHairline.isHidden = true
        addSubview(bottomHairline)

        applyMode(.idle, animated: false)
    }

    required init?(coder: NSCoder) { fatalError() }

    private func setupTextPolishing() {
        textPolishingContainer.isHidden = true
        addSubview(textPolishingContainer)
        textPolishingContainer.addSubview(polishingTrack)
        polishingTrack.backgroundColor = Palette.indigoSoft
        polishingTrack.layer.cornerCurve = .continuous
        polishingTrack.layer.borderWidth = 0.5
        polishingTrack.clipsToBounds = true
        shimmer.colors = [UIColor.clear.cgColor, UIColor.systemIndigo.withAlphaComponent(0.22).cgColor,
                          UIColor.white.withAlphaComponent(0.55).cgColor, UIColor.clear.cgColor]
        shimmer.startPoint = CGPoint(x: 0, y: 0.5)
        shimmer.endPoint = CGPoint(x: 1, y: 0.5)
        polishingTrack.layer.addSublayer(shimmer)
        polishingSpark.contentMode = .center
        polishingTrack.addSubview(polishingSpark)
        polishingLabel.font = .systemFont(ofSize: 13, weight: .medium)
        polishingLabel.lineBreakMode = .byTruncatingHead
        polishingTrack.addSubview(polishingLabel)
        cancelPolishButton.accessibilityLabel = "取消文本润色"
        cancelPolishButton.tintColor = Palette.secondary
        let config = UIImage.SymbolConfiguration(pointSize: 11, weight: .semibold)
        cancelPolishButton.setImage(UIImage(systemName: "xmark", withConfiguration: config), for: .normal)
        cancelPolishButton.addAction(UIAction { [weak self] _ in self?.onCancelTextPolish?() }, for: .touchUpInside)
        textPolishingContainer.addSubview(cancelPolishButton)
        updatePolishStyleBarAppearance()
        NotificationCenter.default.addObserver(self, selector: #selector(updatePolishingMotion),
                                               name: UIAccessibility.reduceMotionStatusDidChangeNotification, object: nil)
    }

    func updateTextPolishing(status: String, preview: String?) {
        let tail = String((preview ?? "").suffix(100)).replacingOccurrences(of: "\n", with: " ")
        polishingLabel.text = tail.isEmpty ? status : tail
        polishingLabel.textColor = tail.isEmpty ? Palette.indigoIcon : Palette.primary
    }

    private var sweepWidth: CGFloat = 0
    var polishingMotionSuspended = false { didSet { updatePolishingMotion() } }

    @objc private func updatePolishingMotion() {
        let width = polishingTrack.bounds.width
        guard mode == .textPolishing, window != nil, !polishingMotionSuspended,
              !UIAccessibility.isReduceMotionEnabled, width > 0 else {
            shimmer.isHidden = true
            shimmer.removeAnimation(forKey: "sweep")
            polishingSpark.layer.removeAnimation(forKey: "pulse")
            return
        }
        guard sweepWidth != width || shimmer.animation(forKey: "sweep") == nil else { return }
        sweepWidth = width
        shimmer.isHidden = false
        let sweep = CABasicAnimation(keyPath: "transform.translation.x")
        sweep.fromValue = -width
        sweep.toValue = width
        sweep.duration = 1.4
        sweep.repeatCount = .infinity
        sweep.timingFunction = CAMediaTimingFunction(name: .easeInEaseOut)
        shimmer.add(sweep, forKey: "sweep")
        let pulse = CABasicAnimation(keyPath: "transform.scale")
        pulse.fromValue = 1
        pulse.toValue = 1.13
        pulse.duration = 1.1
        pulse.autoreverses = true
        pulse.repeatCount = .infinity
        pulse.timingFunction = CAMediaTimingFunction(name: .easeInEaseOut)
        polishingSpark.layer.add(pulse, forKey: "pulse")
    }

    private func setupTrackpad() {
        trackpadLabel.text = "← 滑动移动光标 →"
        trackpadLabel.textAlignment = .center
        trackpadLabel.font = .systemFont(ofSize: 13, weight: .medium)
        trackpadLabel.textColor = Palette.secondary
        trackpadLabel.isHidden = true
        addSubview(trackpadLabel)
    }

    private func setupIdleAndClipboard() {
        addSubview(idleContainer)

        polishButton.accessibilityLabel = "AI 润色"
        polishButton.normalFill = Palette.indigoSoft
        polishButton.pressedFill = Palette.indigoSoftPressed
        polishButton.defaultBorderColor = Palette.indigoSoftBorder
        polishButton.hitOutset = UIEdgeInsets(top: -5, left: -4, bottom: -5, right: -6)
        polishButton.isHidden = true
        polishButton.alpha = 0
        polishButton.transform = CGAffineTransform(scaleX: 0.84, y: 0.84)
        polishButton.addAction(UIAction { [weak self] _ in
            self?.suppressNextPolishTap = false
        }, for: .touchDown)
        polishButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            if self.suppressNextPolishTap {
                self.suppressNextPolishTap = false
                return
            }
            guard !self.polishStylePickerVisible else { return }
            self.onPolish?()
        }, for: .touchUpInside)
        let polishLongPress = UILongPressGestureRecognizer(target: self, action: #selector(handlePolishLongPress(_:)))
        polishLongPress.minimumPressDuration = 0.26
        polishLongPress.cancelsTouchesInView = true
        polishButton.addGestureRecognizer(polishLongPress)
        idleContainer.addSubview(polishButton)

        polishIconView.contentMode = .center
        polishIconView.isUserInteractionEnabled = false
        polishButton.addSubview(polishIconView)

        // Clipboard capsule (pure native UIButton capsule, zero system paste control)
        clipCapsule.onPrimaryTap = { [weak self] in
            guard let self else { return }
            switch self.clipDisplay {
            case .synced:
                self.onPasteSyncedClipboard?()
            case .linkExtract, .pureLink:
                self.onPasteClipboardLink?()
            case .hint, .preview:
                self.onPasteClipboard?()
            case .none:
                break
            }
        }
        clipCapsule.onSecondaryTap = { [weak self] in self?.onPasteClipboard?() }
        clipCapsule.onDismissTap = { [weak self] in
            guard let self else { return }
            if case .synced = self.clipDisplay {
                self.onDismissSyncedClipboard?()
            } else {
                self.onDismissClipboard?()
            }
        }
        idleContainer.addSubview(clipCapsule)

        // Autofill quick-switch capsule
        autofillCapsule.onPrimaryTap = { [weak self] in self?.onSwitchForAutofill?() }
        autofillCapsule.onDismissTap = { [weak self] in self?.onDismissAutofill?() }
        idleContainer.addSubview(autofillCapsule)

        // Post-polish "✦ 已润色 · 用原稿" micro-pill (used in embeddedMode; standalone uses revertActionBar)
        revertCapsule.onPrimaryTap = { [weak self] in self?.onRevertToRaw?() }
        revertCapsule.onDismissTap = { [weak self] in self?.onDismissRevertToRaw?() }
        idleContainer.addSubview(revertCapsule)

        setupPolishStyleBar()
        setupRevertActionBar()
    }

    private func setupPolishStyleBar() {
        polishStyleBar.isHidden = true
        polishStyleBar.backgroundColor = Palette.segmentedTrackFill
        polishStyleBar.layer.cornerCurve = .continuous
        idleContainer.addSubview(polishStyleBar)

        polishStyleButtons.removeAll()
        for style in PolishStyle.allCases {
            let btn = CapsuleSegmentButton(type: .custom)
            btn.setTitle(style.label, for: .normal)
            btn.titleLabel?.font = .systemFont(ofSize: 12.5, weight: style == .natural ? .semibold : .medium)
            btn.setTitleColor(style == .natural ? Palette.indigoIcon : Palette.primary, for: .normal)
            btn.layer.cornerRadius = 8
            btn.layer.cornerCurve = .continuous
            btn.accessibilityLabel = style.accessibilityLabel
            btn.addAction(UIAction { [weak self] _ in
                guard let self else { return }
                self.dismissPolishStylePicker()
                if let handler = self.onPolishWithStyle {
                    handler(style)
                } else {
                    self.onPolish?()
                }
            }, for: .touchUpInside)
            polishStyleBar.addSubview(btn)
            polishStyleButtons.append((style, btn))
        }

        pickerSpark.contentMode = .center
        polishStyleBar.addSubview(pickerSpark)

        polishStyleCloseButton.accessibilityLabel = "取消润色方向选择"
        polishStyleCloseButton.addAction(UIAction { [weak self] _ in
            self?.dismissPolishStylePicker()
        }, for: .touchUpInside)
        polishStyleCloseButton.isHidden = true
        idleContainer.addSubview(polishStyleCloseButton)

        polishStyleCloseIcon.tintColor = Palette.secondary
        polishStyleCloseIcon.contentMode = .center
        polishStyleCloseIcon.isUserInteractionEnabled = false
        polishStyleCloseIcon.image = UIImage(systemName: "xmark", withConfiguration: UIImage.SymbolConfiguration(pointSize: 10.5, weight: .semibold))
        polishStyleCloseButton.addSubview(polishStyleCloseIcon)
    }

    private func setupRevertActionBar() {
        revertActionBar.isHidden = true
        revertActionBar.backgroundColor = Palette.segmentedTrackFill
        revertActionBar.layer.cornerCurve = .continuous
        idleContainer.addSubview(revertActionBar)

        revertActionRawButton.isHidden = true
        revertActionRawButton.titleLabel?.font = .systemFont(ofSize: 12, weight: .semibold)
        revertActionRawButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            if self.revertSameText {
                self.onDismissRevertToRaw?()
            } else {
                self.onRevertToRaw?()
            }
        }, for: .touchUpInside)
        idleContainer.addSubview(revertActionRawButton)

        revertStyleButtons.removeAll()
        let extraStyles: [PolishStyle] = [.concise, .structured, .rich]
        for style in extraStyles {
            let btn = CapsuleSegmentButton(type: .custom)
            btn.setTitle(style.label, for: .normal)
            btn.titleLabel?.font = .systemFont(ofSize: 12.5, weight: .medium)
            btn.setTitleColor(Palette.primary, for: .normal)
            btn.layer.cornerRadius = 8
            btn.layer.cornerCurve = .continuous
            btn.layer.borderWidth = 0
            btn.accessibilityLabel = "按\(style.label)重新润色"
            btn.addAction(UIAction { [weak self] _ in
                self?.onRepolishWithStyle?(style)
            }, for: .touchUpInside)
            revertActionBar.addSubview(btn)
            revertStyleButtons.append((style, btn))
        }

        revertActionCloseButton.accessibilityLabel = "关闭润色操作条"
        revertActionCloseButton.addAction(UIAction { [weak self] _ in
            self?.onDismissRevertToRaw?()
        }, for: .touchUpInside)
        revertActionCloseButton.isHidden = true
        idleContainer.addSubview(revertActionCloseButton)

        revertActionCloseIcon.tintColor = Palette.secondary
        revertActionCloseIcon.contentMode = .center
        revertActionCloseIcon.isUserInteractionEnabled = false
        revertActionCloseIcon.image = UIImage(systemName: "xmark", withConfiguration: UIImage.SymbolConfiguration(pointSize: 10.5, weight: .semibold))
        revertActionCloseButton.addSubview(revertActionCloseIcon)
    }

    @objc private func handlePolishLongPress(_ gesture: UILongPressGestureRecognizer) {
        guard gesture.state == .began else { return }
        guard !embeddedMode, polishVisible else { return }
        guard mode == .idle || mode == .clipboard || mode == .autofill else { return }
        suppressNextPolishTap = true
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        polishStylePickerVisible = true
        syncStandaloneFullStripAnchorVisibility(for: mode)
        setNeedsLayout()
    }

    func dismissPolishStylePicker() {
        suppressNextPolishTap = false
        guard polishStylePickerVisible else { return }
        polishStylePickerVisible = false
        polishStyleBar.isHidden = true
        syncStandaloneFullStripAnchorVisibility(for: mode)
        setNeedsLayout()
    }

    private var isStandaloneOverlayBarActive: Bool {
        mode.standaloneOverlay(embedded: embeddedMode, picker: polishStylePickerVisible, revert: revertToRawVisible)
    }

    private var lastOverlayActive = false

    private func syncStandaloneFullStripAnchorVisibility(for current: Mode) {
        syncAuxiliaryVisibility(for: current)
        let overlay = isStandaloneOverlayBarActive
        if lastOverlayActive != overlay {
            lastOverlayActive = overlay
            morphAnimator?.stopAnimation(true)
            morphAnimator = nil
            morphGeneration &+= 1
        }
        let anchor = effectiveAnchorState(for: current)
        drawerButton.isHidden = !anchor.showLeft
        drawerButton.isUserInteractionEnabled = anchor.showLeft
        drawerAnchorDivider.isHidden = !(anchor.showLeft && anchor.leftFlat)
        voiceButton.isHidden = !anchor.showRight
        voiceButton.isUserInteractionEnabled = anchor.showRight
        voiceLeadingDivider.isHidden = !(anchor.showRight && anchor.rightCircular)
        if anchor.showLeft && !anchor.leftFlat {
            drawerButton.alpha = 1
            drawerButton.transform = .identity
            voiceButton.alpha = voiceEnabled ? 1 : 0.38
            voiceButton.transform = .identity
            voiceTitleLabel.isHidden = shouldVoiceBeCompactForIdle()
            voiceTitleLabel.alpha = voiceTitleLabel.isHidden ? 0 : 1
        }
        polishButton.isHidden = overlay || !polishVisible
        polishButton.isUserInteractionEnabled = !overlay
        if !polishButton.isHidden {
            polishButton.layer.removeAllAnimations()
            polishButton.alpha = 1
            polishButton.transform = .identity
        }
    }

    private func updatePolishStyleBarAppearance() {
        let border = Palette.indigoSoftBorder.resolvedColor(with: traitCollection).cgColor
        polishingTrack.layer.borderColor = border
        let color = Palette.indigoIcon.resolvedColor(with: traitCollection)
        pickerSpark.image = MypelessGlyphs.spark(size: 15, color: color)
        polishingSpark.image = MypelessGlyphs.spark(size: 16, color: color)
        shimmer.opacity = traitCollection.userInterfaceStyle == .dark ? 0.28 : 0.45
        let tint = revertSameText ? Palette.secondary : Palette.primary
        let config = UIImage.SymbolConfiguration(pointSize: revertSameText ? 10.5 : 11, weight: .semibold)
        revertActionRawButton.setImage(UIImage(systemName: revertSameText ? "checkmark" : "arrow.uturn.backward", withConfiguration: config), for: .normal)
        revertActionRawButton.tintColor = tint
        revertActionRawButton.setTitle(revertSameText ? " 已最优" : " 原稿", for: .normal)
        revertActionRawButton.setTitleColor(tint, for: .normal)
        revertActionRawButton.normalFill = revertSameText ? Palette.segmentedTrackFill : Palette.surface
        revertActionRawButton.defaultBorderColor = revertSameText ? .clear : Palette.border
        revertActionRawButton.accessibilityLabel = revertSameText ? "润色结果与原文相同，轻点关闭" : "已润色，轻点换用原稿"

        func styleSegment(_ button: CapsuleSegmentButton, selected: Bool, normal: UIColor) {
            button.restingFill = selected ? Palette.segmentedSelectedFill : .clear
            button.layer.borderWidth = selected ? 0.5 : 0
            button.layer.borderColor = border
            button.layer.shadowOpacity = selected ? 0.09 : 0
            button.layer.shadowRadius = 2
            button.layer.shadowOffset = CGSize(width: 0, height: 1)
            button.setTitleColor(selected ? Palette.indigoIcon : normal, for: .normal)
            button.titleLabel?.font = .systemFont(ofSize: 12.5, weight: selected ? .semibold : .medium)
        }
        for (style, button) in polishStyleButtons {
            styleSegment(button, selected: style == .natural, normal: Palette.primary)
        }
        for (style, button) in revertStyleButtons {
            styleSegment(button, selected: style == lastAppliedPolishStyle, normal: Palette.primary.withAlphaComponent(0.85))
        }
    }

    private func setupDrawerBar() {
        drawerContainer.isHidden = true
        addSubview(drawerContainer)

        drawerCollapseButton.accessibilityLabel = "收起功能面板"
        drawerCollapseButton.addAction(UIAction { [weak self] _ in self?.onToggleDrawer?() }, for: .touchUpInside)
        drawerContainer.addSubview(drawerCollapseButton)

        drawerCollapseIcon.contentMode = .center
        drawerCollapseIcon.isUserInteractionEnabled = false
        drawerCollapseButton.addSubview(drawerCollapseIcon)

        drawerHostPill.accessibilityLabel = "切换算力电脑"
        drawerHostPill.addAction(UIAction { [weak self] _ in self?.onToggleDrawerHosts?() }, for: .touchUpInside)
        drawerContainer.addSubview(drawerHostPill)

        drawerHostIcon.contentMode = .center
        drawerHostIcon.isUserInteractionEnabled = false
        drawerHostPill.addSubview(drawerHostIcon)

        drawerHostLabel.text = "未配对电脑"
        drawerHostLabel.font = .systemFont(ofSize: 13, weight: .medium)
        drawerHostLabel.textColor = Palette.primary
        drawerHostLabel.lineBreakMode = .byTruncatingTail
        drawerHostLabel.isUserInteractionEnabled = false
        drawerHostPill.addSubview(drawerHostLabel)

        drawerHostDot.isUserInteractionEnabled = false
        drawerHostDot.layer.cornerRadius = 3.5
        drawerHostDot.backgroundColor = DotTone.offline.color
        drawerHostPill.addSubview(drawerHostDot)

        drawerHostChevron.contentMode = .center
        drawerHostChevron.isUserInteractionEnabled = false
        drawerHostPill.addSubview(drawerHostChevron)

        drawerSettingsButton.accessibilityLabel = "打开设置"
        drawerSettingsButton.addAction(UIAction { [weak self] _ in self?.onOpenSettings?() }, for: .touchUpInside)
        drawerContainer.addSubview(drawerSettingsButton)

        drawerSettingsIcon.contentMode = .center
        drawerSettingsIcon.isUserInteractionEnabled = false
        drawerSettingsButton.addSubview(drawerSettingsIcon)

        drawerTitleLabel.text = "键盘工具"
        drawerTitleLabel.font = .systemFont(ofSize: 13.5, weight: .semibold)
        drawerTitleLabel.textColor = Palette.secondary
        drawerTitleLabel.textAlignment = .center
        drawerTitleLabel.isUserInteractionEnabled = false
        drawerTitleLabel.isHidden = true
        drawerContainer.addSubview(drawerTitleLabel)
    }

    private func setupEnglishContainer() {
        englishContainer.isHidden = true
        addSubview(englishContainer)
        englishContainer.addSubview(englishSuggestions)
    }

    private func setupPersistentAnchors() {
        // Left persistent brand + compute status dot anchor
        drawerButton.accessibilityLabel = "快捷功能与主机切换"
        drawerButton.hitOutset = UIEdgeInsets(top: -4, left: -6, bottom: -4, right: -4)
        drawerButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            if self.mode == .association || self.mode == .englishSuggestions {
                self.onReturnFromSuggestions?()
            } else {
                self.onToggleDrawer?()
            }
        }, for: .touchUpInside)
        addSubview(drawerButton)

        drawerIconView.contentMode = .center
        drawerIconView.isUserInteractionEnabled = false
        drawerButton.addSubview(drawerIconView)

        statusDot.isUserInteractionEnabled = false
        statusDot.layer.cornerRadius = 3.25
        statusDot.layer.borderWidth = 0.5
        statusDot.layer.shadowOffset = .zero
        statusDot.layer.shadowRadius = 2.5
        statusDot.backgroundColor = DotTone.offline.color
        updateStatusDotAppearance()
        drawerButton.addSubview(statusDot)

        drawerAnchorDivider.isUserInteractionEnabled = false
        drawerAnchorDivider.backgroundColor = Palette.divider
        drawerAnchorDivider.alpha = 0
        drawerAnchorDivider.isHidden = true
        addSubview(drawerAnchorDivider)

        // Right persistent morphing voice/compute pill
        voiceLeadingDivider.isUserInteractionEnabled = false
        voiceLeadingDivider.backgroundColor = Palette.divider
        voiceLeadingDivider.alpha = 0
        voiceLeadingDivider.isHidden = true
        addSubview(voiceLeadingDivider)

        voiceButton.accessibilityLabel = "开始语音输入"
        voiceButton.normalFill = Palette.mintSoft
        voiceButton.pressedFill = Palette.mintSoftPressed
        voiceButton.defaultBorderColor = Palette.mintSoftBorder
        voiceButton.hitOutset = UIEdgeInsets(top: -6, left: -6, bottom: -6, right: -8)
        voiceButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            if self.mode == .association || self.mode == .englishSuggestions {
                UIDevice.current.playInputClick()
            }
            self.onStartVoice?()
        }, for: .touchUpInside)
        addSubview(voiceButton)

        voiceIconView.contentMode = .center
        voiceIconView.isUserInteractionEnabled = false
        voiceButton.addSubview(voiceIconView)

        voiceTitleLabel.text = "语音输入"
        voiceTitleLabel.font = .systemFont(ofSize: 13.5, weight: .semibold)
        voiceTitleLabel.textColor = Palette.mintText
        voiceTitleLabel.isUserInteractionEnabled = false
        voiceButton.addSubview(voiceTitleLabel)

        voiceArmedDot.isUserInteractionEnabled = false
        voiceArmedDot.backgroundColor = Palette.mint
        voiceArmedDot.layer.cornerRadius = 3
        voiceArmedDot.layer.borderWidth = 0.5
        voiceArmedDot.layer.shadowColor = Palette.mint.cgColor
        voiceArmedDot.layer.shadowOffset = .zero
        voiceArmedDot.layer.shadowRadius = 3.0
        voiceArmedDot.isHidden = true
        voiceButton.addSubview(voiceArmedDot)
    }

    private func setupVoiceBar() {
        voiceContainer.isHidden = true
        addSubview(voiceContainer)

        let backCfg = UIImage.SymbolConfiguration(pointSize: 14, weight: .semibold)
        voiceBackButton.setImage(UIImage(systemName: "keyboard", withConfiguration: backCfg), for: .normal)
        voiceBackButton.setTitle(" 键盘", for: .normal)
        voiceBackButton.titleLabel?.font = .systemFont(ofSize: 13.5, weight: .medium)
        voiceBackButton.tintColor = Palette.primary
        voiceBackButton.setTitleColor(Palette.primary, for: .normal)
        voiceBackButton.backgroundColor = Palette.surface
        voiceBackButton.layer.cornerRadius = 11
        voiceBackButton.layer.cornerCurve = .continuous
        voiceBackButton.accessibilityLabel = "返回键盘"
        voiceBackButton.addAction(UIAction { [weak self] _ in self?.onExitVoice?() }, for: .touchUpInside)
        voiceContainer.addSubview(voiceBackButton)

        voiceDot.layer.cornerRadius = 3.5
        voiceDot.backgroundColor = Palette.mint
        voiceContainer.addSubview(voiceDot)

        voiceStatusLabel.font = .monospacedDigitSystemFont(ofSize: 13, weight: .semibold)
        voiceStatusLabel.textColor = Palette.primary
        voiceStatusLabel.textAlignment = .center
        voiceStatusLabel.lineBreakMode = .byTruncatingTail
        voiceContainer.addSubview(voiceStatusLabel)

        voiceHostButton.titleLabel?.font = .systemFont(ofSize: 12.5, weight: .semibold)
        voiceHostButton.setTitleColor(Palette.secondary, for: .normal)
        voiceHostButton.tintColor = Palette.secondary
        voiceHostButton.backgroundColor = Palette.surface
        voiceHostButton.layer.cornerRadius = 11
        voiceHostButton.layer.cornerCurve = .continuous
        voiceHostButton.titleLabel?.lineBreakMode = .byTruncatingTail
        voiceHostButton.addAction(UIAction { [weak self] _ in self?.onToggleVoiceHosts?() }, for: .touchUpInside)
        voiceContainer.addSubview(voiceHostButton)

        voiceSkipPolishButton.setTitle("跳过润色", for: .normal)
        voiceSkipPolishButton.titleLabel?.font = .systemFont(ofSize: 12.5, weight: .semibold)
        voiceSkipPolishButton.setTitleColor(Palette.indigoIcon, for: .normal)
        voiceSkipPolishButton.normalFill = Palette.indigoSoft
        voiceSkipPolishButton.pressedFill = Palette.indigoSoftPressed
        voiceSkipPolishButton.defaultBorderColor = Palette.indigoSoftBorder
        voiceSkipPolishButton.squircleRadius = 11
        voiceSkipPolishButton.accessibilityLabel = "跳过润色，立即使用识别原稿"
        voiceSkipPolishButton.isHidden = true
        voiceSkipPolishButton.hitOutset = UIEdgeInsets(top: -4, left: -4, bottom: -4, right: -4)
        voiceSkipPolishButton.addAction(UIAction { [weak self] _ in self?.onSkipPolish?() }, for: .touchUpInside)
        voiceContainer.addSubview(voiceSkipPolishButton)
    }

    private func updateStatusDotAppearance() {
        let dark = traitCollection.userInterfaceStyle == .dark
        statusDot.layer.borderColor = UIColor.white.withAlphaComponent(dark ? 0.30 : 0.85).cgColor
        statusDot.layer.shadowColor = (statusDot.backgroundColor ?? DotTone.offline.color).cgColor
        statusDot.layer.shadowOpacity = dark ? 0.55 : 0.25

        let ringColor = UIColor.white.withAlphaComponent(dark ? 0.36 : 0.90).cgColor
        voiceArmedDot.layer.borderColor = ringColor
        voiceArmedDot.layer.shadowOpacity = dark ? 0.65 : 0.35
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        updatePolishingMotion()
        if window != nil {
            updateVoiceArmedAnimation()
        }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateStatusDotAppearance()
            updatePolishStyleBarAppearance()
            lastGlyphKey = nil
            setNeedsLayout()
        }
    }

    private func applyEmbeddedMode() {
        if embeddedMode && polishStylePickerVisible {
            polishStylePickerVisible = false
            suppressNextPolishTap = false
            polishStyleBar.isHidden = true
        }
        statusDot.isHidden = embeddedMode
        drawerHostPill.isHidden = embeddedMode
        drawerSettingsButton.isHidden = embeddedMode
        drawerTitleLabel.isHidden = !embeddedMode
        let defaultDrawerLabel = embeddedMode ? "快捷功能" : "快捷功能与主机切换"
        drawerButton.accessibilityLabel = (mode == .association || mode == .englishSuggestions)
            ? "返回工具栏"
            : defaultDrawerLabel
        lastGlyphKey = nil
        syncStandaloneFullStripAnchorVisibility(for: mode)
        setNeedsLayout()
    }

    func setStatusDot(_ tone: DotTone) {
        let changed = currentDotTone != tone
        currentDotTone = tone
        let targetColor = tone.color
        if embeddedMode {
            statusDot.backgroundColor = targetColor
            statusDot.isHidden = true
            return
        }
        let canAnimate = changed && window != nil && !UIAccessibility.isReduceMotionEnabled
        if canAnimate {
            UIView.animate(withDuration: 0.22, delay: 0, options: [.beginFromCurrentState, .curveEaseInOut]) {
                self.statusDot.backgroundColor = targetColor
                self.updateStatusDotAppearance()
            }
            let pulseKey = "mypeless.statusDotPulse"
            statusDot.layer.removeAnimation(forKey: pulseKey)
            let baseScale = (mode == .association || mode == .englishSuggestions) ? 0.85 : 1.0
            let pulse = CAKeyframeAnimation(keyPath: "transform.scale")
            pulse.values = [baseScale, baseScale * 1.28, baseScale]
            pulse.keyTimes = [0, 0.45, 1.0]
            pulse.duration = 0.32
            pulse.timingFunction = CAMediaTimingFunction(name: .easeOut)
            statusDot.layer.add(pulse, forKey: pulseKey)
        } else {
            statusDot.backgroundColor = targetColor
            updateStatusDotAppearance()
        }
    }

    func updateDrawerHost(title: String, dotTone: DotTone, hostsActive: Bool) {
        let activeChanged = drawerHostsActive != hostsActive
        drawerHostsActive = hostsActive
        drawerHostLabel.text = title
        drawerHostDot.backgroundColor = dotTone.color
        drawerHostPill.activeBorderColor = hostsActive ? Palette.indigoAccent.withAlphaComponent(0.72) : nil
        drawerHostPill.normalFill = hostsActive ? Palette.indigoSoft : Palette.surface
        drawerHostPill.pressedFill = hostsActive ? Palette.indigoSoftPressed : Palette.pressed
        drawerHostPill.accessibilityLabel = title + "，轻点切换算力电脑"
        if activeChanged {
            lastGlyphKey = nil
            let rotate = {
                self.drawerHostChevron.transform = hostsActive ? CGAffineTransform(rotationAngle: .pi) : .identity
            }
            if !UIAccessibility.isReduceMotionEnabled {
                UIView.animate(withDuration: 0.16, delay: 0, options: [.beginFromCurrentState, .curveEaseOut], animations: rotate)
            } else {
                rotate()
            }
        }
        setNeedsLayout()
    }

    func setVoiceEnabled(_ enabled: Bool) {
        voiceEnabled = enabled
        voiceButton.isEnabled = enabled
        let targetAlpha: CGFloat = (mode == .idle || mode == .clipboard || mode == .autofill || mode == .association || mode == .englishSuggestions)
            ? (enabled ? 1 : 0.38)
            : 0
        voiceButton.alpha = targetAlpha
    }

    func setVoiceArmed(_ armed: Bool) {
        let changed = voiceArmed != armed
        voiceArmed = armed
        let label = armed ? "开始语音输入（后台已就绪，免跳转）" : "开始语音输入"
        voiceButton.accessibilityLabel = label
        let borderAccent: UIColor? = armed ? Palette.mint.withAlphaComponent(0.68) : nil
        voiceButton.activeBorderColor = borderAccent
        voiceArmedDot.isHidden = !armed
        updateVoiceArmedAnimation()
        if changed {
            setNeedsLayout()
        }
    }

    private func updateVoiceArmedAnimation() {
        let key = "mypeless.voiceArmedPulse"
        voiceArmedDot.layer.removeAnimation(forKey: key)
        guard voiceArmed, window != nil, !UIAccessibility.isReduceMotionEnabled else {
            voiceArmedDot.layer.opacity = 1
            return
        }
        let pulse = CABasicAnimation(keyPath: "opacity")
        pulse.fromValue = 1.0
        pulse.toValue = 0.36
        pulse.duration = 1.45
        pulse.autoreverses = true
        pulse.repeatCount = .infinity
        pulse.timingFunction = CAMediaTimingFunction(name: .easeInEaseOut)
        pulse.isRemovedOnCompletion = false
        voiceArmedDot.layer.add(pulse, forKey: key)
    }

    func setPolishVisible(_ visible: Bool, animated: Bool = true) {
        if !visible && polishStylePickerVisible {
            polishStylePickerVisible = false
            suppressNextPolishTap = false
            polishStyleBar.isHidden = true
            syncStandaloneFullStripAnchorVisibility(for: mode)
        }
        if stateMachine.polishVisible == visible {
            if isStandaloneOverlayBarActive {
                return
            }
            if stateMachine.needsPolishReconcile(isHidden: polishButton.isHidden, alpha: polishButton.alpha) {
                polishButton.layer.removeAllAnimations()
                polishButton.isHidden = !visible
                polishButton.alpha = visible ? 1 : 0
                polishButton.transform = visible ? .identity : CGAffineTransform(scaleX: 0.84, y: 0.84)
                setNeedsLayout()
            }
            return
        }
        let tx = stateMachine.beginPolishTransition(
            visible: visible,
            animated: animated && !UIAccessibility.isReduceMotionEnabled && !isStandaloneOverlayBarActive
        )
        if isStandaloneOverlayBarActive {
            polishButton.isHidden = true
            return
        }
        if visible {
            polishButton.isHidden = false
            if polishButton.alpha < 0.05 {
                polishButton.transform = CGAffineTransform(scaleX: 0.84, y: 0.84)
            }
        }
        setNeedsLayout()
        if tx.animated {
            UIView.animate(
                withDuration: 0.24,
                delay: 0,
                usingSpringWithDamping: 0.86,
                initialSpringVelocity: 0,
                options: [.beginFromCurrentState, .allowUserInteraction]
            ) {
                self.polishButton.alpha = visible ? 1 : 0
                self.polishButton.transform = visible ? .identity : CGAffineTransform(scaleX: 0.84, y: 0.84)
                self.layoutIfNeeded()
            } completion: { _ in
                if self.stateMachine.finishPolishAnimation(generation: tx.generation) {
                    self.polishButton.isHidden = true
                }
            }
        } else {
            polishButton.layer.removeAllAnimations()
            polishButton.alpha = visible ? 1 : 0
            polishButton.transform = visible ? .identity : CGAffineTransform(scaleX: 0.84, y: 0.84)
            polishButton.isHidden = !visible
        }
    }

    func setClipboard(_ display: ClipboardDisplay) {
        if clipDisplay == display {
            let shouldShow = mode == .clipboard && clipDisplay != .none
            if clipCapsule.isHidden == shouldShow || (shouldShow && clipCapsule.alpha < 0.99) {
                clipCapsule.layer.removeAllAnimations()
                clipCapsule.isHidden = !shouldShow
                clipCapsule.alpha = 1
                setNeedsLayout()
            }
            return
        }
        clipDisplay = display
        switch display {
        case .none:
            clipCapsule.clear()
        case .hint(let label):
            clipCapsule.configure(
                symbolName: "doc.on.clipboard",
                iconTint: Palette.secondary,
                preferredTitles: [label],
                compactTitles: [label],
                accessibilityLabel: label,
                closeAccessibilityLabel: "忽略剪贴板提示"
            )
            clipCapsule.alpha = 1
            clipCapsule.isHidden = mode != .clipboard
        case .preview(let snippet):
            let title = "粘贴“\(snippet)”"
            clipCapsule.configure(
                symbolName: "doc.on.clipboard",
                iconTint: Palette.secondary,
                preferredTitles: [title],
                compactTitles: [title],
                accessibilityLabel: "粘贴：" + snippet,
                closeAccessibilityLabel: "忽略剪贴板提示"
            )
            clipCapsule.alpha = 1
            clipCapsule.isHidden = mode != .clipboard
        case .linkExtract(let preferredTitles, let compactTitles, let secondaryTitle, let accessibilityLabel):
            clipCapsule.configure(
                symbolName: "link",
                iconTint: Palette.indigo,
                preferredTitles: preferredTitles,
                compactTitles: compactTitles,
                secondaryTitle: secondaryTitle,
                accessibilityLabel: accessibilityLabel,
                secondaryAccessibilityLabel: "粘贴剪贴板原文",
                closeAccessibilityLabel: "忽略剪贴板提示"
            )
            clipCapsule.alpha = 1
            clipCapsule.isHidden = mode != .clipboard
        case .pureLink(let summary):
            clipCapsule.configure(
                symbolName: "link",
                iconTint: Palette.indigo,
                preferredTitles: [summary],
                compactTitles: [summary],
                accessibilityLabel: "粘贴链接：" + summary,
                closeAccessibilityLabel: "忽略剪贴板提示"
            )
            clipCapsule.alpha = 1
            clipCapsule.isHidden = mode != .clipboard
        case .synced(let originName, let preview):
            let formatted = SyncedClipboardCapsuleSpec.format(originName: originName, preview: preview)
            clipCapsule.configure(
                symbolName: "",
                iconTint: Palette.mintIcon,
                preferredTitles: formatted.preferredTitles,
                compactTitles: formatted.compactTitles,
                accessibilityLabel: formatted.accessibilityLabel,
                closeAccessibilityLabel: "关闭同步剪贴板提示"
            )
            clipCapsule.alpha = 1
            clipCapsule.isHidden = mode != .clipboard
        }
        setNeedsLayout()
    }

    func setAutofill(_ prompt: InputFieldProfile.AutofillPrompt?) {
        if autofillPrompt == prompt {
            let shouldShow = mode == .autofill && autofillPrompt != nil
            if autofillCapsule.isHidden == shouldShow || (shouldShow && autofillCapsule.alpha < 0.99) {
                autofillCapsule.layer.removeAllAnimations()
                autofillCapsule.isHidden = !shouldShow
                autofillCapsule.alpha = 1
                setNeedsLayout()
            }
            return
        }
        autofillPrompt = prompt
        if let prompt {
            autofillCapsule.configure(
                symbolName: prompt.symbolName,
                iconTint: Palette.adaptive(0x4f46e5, 0x818cf8),
                preferredTitles: [prompt.fullTitle],
                compactTitles: [prompt.compactTitle],
                accessibilityLabel: prompt.accessibilityLabel,
                closeAccessibilityLabel: "忽略自动填充提示"
            )
            autofillCapsule.alpha = 1
            autofillCapsule.isHidden = mode != .autofill
        } else {
            autofillCapsule.clear()
        }
        setNeedsLayout()
    }

    func setRevertToRawVisible(_ visible: Bool, appliedStyle: PolishStyle = .natural, sameText: Bool = false) {
        let styleChanged = lastAppliedPolishStyle != appliedStyle
        let sameChanged = revertSameText != sameText
        lastAppliedPolishStyle = appliedStyle
        revertSameText = sameText
        if revertToRawVisible == visible && !styleChanged && !sameChanged {
            let showLegacy = embeddedMode && mode == .idle && revertToRawVisible
            let showActionBar = !embeddedMode && mode == .idle && revertToRawVisible && !polishStylePickerVisible
            if revertCapsule.isHidden == showLegacy || revertActionBar.isHidden == showActionBar {
                syncStandaloneFullStripAnchorVisibility(for: mode)
                setNeedsLayout()
            }
            return
        }
        revertToRawVisible = visible
        if visible {
            updatePolishStyleBarAppearance()
            if sameText {
                revertCapsule.configure(
                    symbolName: "sparkles",
                    iconTint: Palette.indigoIcon,
                    preferredTitles: ["已润色"],
                    compactTitles: ["已润色"],
                    accessibilityLabel: "润色结果与原文相同，轻点关闭",
                    closeAccessibilityLabel: "关闭润色提示"
                )
            } else {
                revertCapsule.configure(
                    symbolName: "sparkles",
                    iconTint: Palette.indigoIcon,
                    preferredTitles: ["已润色 · 用原稿", "用原稿"],
                    compactTitles: ["用原稿"],
                    accessibilityLabel: "已润色，轻点换用原稿",
                    closeAccessibilityLabel: "关闭换用原稿提示"
                )
            }
            revertCapsule.alpha = 1
            revertActionBar.alpha = 1
            revertCapsule.isHidden = !(embeddedMode && mode == .idle)
            revertActionBar.isHidden = !(!embeddedMode && mode == .idle && !polishStylePickerVisible)
        } else {
            revertCapsule.clear()
            revertActionBar.isHidden = true
        }
        syncStandaloneFullStripAnchorVisibility(for: mode)
        setNeedsLayout()
    }

    func updateVoiceBar(dotColor: UIColor, status: String, statusColor: UIColor,
                        hostTitle: String, showHostButton: Bool,
                        showSkipPolish: Bool = false, showSparkLead: Bool = false) {
        voiceShowSparkLead = showSparkLead
        voiceDot.backgroundColor = dotColor
        voiceDot.isHidden = showSparkLead
        if showSparkLead && status.hasPrefix("✦") {
            let attr = NSMutableAttributedString(string: status, attributes: [
                .font: voiceStatusLabel.font as Any,
                .foregroundColor: statusColor
            ])
            attr.addAttribute(.foregroundColor, value: Palette.indigoAccent, range: NSRange(location: 0, length: 1))
            voiceStatusLabel.attributedText = attr
        } else {
            voiceStatusLabel.attributedText = nil
            voiceStatusLabel.text = status
            voiceStatusLabel.textColor = statusColor
        }
        voiceHostButton.setTitle(hostTitle + " ▾", for: .normal)
        voiceHostButton.isHidden = !showHostButton || showSkipPolish
        voiceSkipPolishButton.isHidden = !showSkipPolish
        setNeedsLayout()
    }

    private func slotViews() -> [(TopStripSlot, UIView)] {
        [
            (.trackpad, trackpadLabel),
            (.textPolishing, textPolishingContainer),
            (.voice, voiceContainer),
            (.drawer, drawerContainer),
            (.candidate, candidateBar),
            (.english, englishContainer),
            (.idle, idleContainer)
        ]
    }

    func setMode(_ next: Mode, animated: Bool = true) {
        if mode == next {
            reconcileVisibility()
            return
        }
        applyMode(next, animated: animated)
    }

    func reconcileVisibility() {
        var observations = [TopStripSlot: TopStripSlotObservation]()
        let slots = slotViews()
        for (slot, view) in slots {
            observations[slot] = TopStripSlotObservation(isHidden: view.isHidden, alpha: view.alpha)
        }
        if let healed = stateMachine.reconcileIfNeeded(stripHidden: isHidden, observations: observations) {
            applyTransition(healed, slots: slots)
        } else if isStandaloneOverlayBarActive {
            syncStandaloneFullStripAnchorVisibility(for: mode)
        } else {
            syncAuxiliaryVisibility(for: mode)
        }
        if !isStandaloneOverlayBarActive && stateMachine.needsPolishReconcile(isHidden: polishButton.isHidden, alpha: polishButton.alpha) {
            polishButton.layer.removeAllAnimations()
            polishButton.isHidden = !stateMachine.polishVisible
            polishButton.alpha = stateMachine.polishVisible ? 1 : 0
            setNeedsLayout()
        }
        let anchor = effectiveAnchorState(for: mode)
        if !isStandaloneOverlayBarActive && morphAnimator == nil && anchor.showRight && !anchor.rightCircular && !shouldVoiceBeCompactForIdle() {
            if voiceTitleLabel.isHidden || voiceTitleLabel.alpha < 0.99 {
                voiceTitleAnimToken &+= 1
                voiceTitleLabel.layer.removeAllAnimations()
                voiceTitleLabel.isHidden = false
                voiceTitleLabel.alpha = 1
                setNeedsLayout()
            }
        }
    }

    private func syncAuxiliaryVisibility(for current: Mode) {
        let showCandidate = current == .composing || current == .candidateExpanded || current == .association
        let showEnglish = current == .englishSuggestions
        bottomHairline.isHidden = !(showCandidate || showEnglish)

        let showStylePicker = !embeddedMode && polishStylePickerVisible &&
            (current == .idle || current == .clipboard || current == .autofill)
        polishStyleCloseButton.isHidden = !showStylePicker
        polishStyleBar.isHidden = !showStylePicker

        let showClip = !showStylePicker && current == .clipboard && clipDisplay != .none
        if clipCapsule.isHidden == showClip || (showClip && clipCapsule.alpha < 0.99) {
            clipCapsule.isHidden = !showClip
            clipCapsule.alpha = 1
        }
        let showAutofill = !showStylePicker && current == .autofill && autofillPrompt != nil
        if autofillCapsule.isHidden == showAutofill || (showAutofill && autofillCapsule.alpha < 0.99) {
            autofillCapsule.isHidden = !showAutofill
            autofillCapsule.alpha = 1
        }
        let showLegacyRevert = embeddedMode && current == .idle && revertToRawVisible
        if revertCapsule.isHidden == showLegacyRevert || (showLegacyRevert && revertCapsule.alpha < 0.99) {
            revertCapsule.isHidden = !showLegacyRevert
            revertCapsule.alpha = 1
        }
        let showActionRevert = !embeddedMode && !showStylePicker && current == .idle && revertToRawVisible
        revertActionRawButton.isHidden = !showActionRevert
        revertActionCloseButton.isHidden = !showActionRevert
        revertActionBar.isHidden = !showActionRevert
    }

    private func effectiveAnchorState(for m: Mode) -> (showLeft: Bool, leftFlat: Bool, showRight: Bool, rightCircular: Bool, isComposing: Bool) {
        m.effectiveAnchorState(overlay: isStandaloneOverlayBarActive)
    }

    private func applyMode(_ next: Mode, animated: Bool) {
        let prev = stateMachine.mode
        // Switching directly within candidate bar modes (e.g. .composing <-> .candidateExpanded)
        // stays crisp for chips/preedit, while anchor morphs animate smoothly across all states.
        let bothCandidate = TopStripStateMachine.visibleSlots(for: prev).contains(.candidate) &&
            TopStripStateMachine.visibleSlots(for: next).contains(.candidate)
        let suppressContainerFade = (next == .composing && prev == .candidateExpanded) ||
            (next == .candidateExpanded && prev == .composing) ||
            (bothCandidate && prev == .association)
        let allowMotion = animated && !UIAccessibility.isReduceMotionEnabled
        let tx = stateMachine.transition(
            to: next,
            animated: allowMotion && !suppressContainerFade && next != .composing && next != .candidateExpanded
        )
        applyTransition(tx, slots: slotViews(), morphAnimated: allowMotion, previousMode: prev)
    }

    private func animateButtonChrome(_ button: ElevatedPillButton, to targetAlpha: CGFloat, duration: TimeInterval) {
        let dark = traitCollection.userInterfaceStyle == .dark
        let targetShadow: Float = Float((dark ? 0.14 : 0.07) * Double(targetAlpha))
        let baseBorder = (button.activeBorderColor ?? button.defaultBorderColor).resolvedColor(with: traitCollection)
        let targetBorder = baseBorder.withAlphaComponent(baseBorder.cgColor.alpha * targetAlpha).cgColor
        let borderAnim = CABasicAnimation(keyPath: "borderColor")
        borderAnim.fromValue = button.layer.presentation()?.borderColor ?? button.layer.borderColor
        borderAnim.toValue = targetBorder
        borderAnim.duration = duration
        borderAnim.timingFunction = CAMediaTimingFunction(name: .easeOut)
        let shadowAnim = CABasicAnimation(keyPath: "shadowOpacity")
        shadowAnim.fromValue = button.layer.presentation()?.shadowOpacity ?? button.layer.shadowOpacity
        shadowAnim.toValue = targetShadow
        shadowAnim.duration = duration
        shadowAnim.timingFunction = CAMediaTimingFunction(name: .easeOut)
        button.layer.add(borderAnim, forKey: "mypeless.chromeBorder")
        button.layer.add(shadowAnim, forKey: "mypeless.chromeShadow")
    }

    private func applyTransition(
        _ tx: TopStripModeTransition,
        slots: [(TopStripSlot, UIView)],
        morphAnimated: Bool = false,
        previousMode: Mode? = nil
    ) {
        let targetMode = mode
        updatePolishingMotion()
        if targetMode != .idle && targetMode != .clipboard && targetMode != .autofill {
            polishStylePickerVisible = false
            suppressNextPolishTap = false
        }
        let targetAnchor = effectiveAnchorState(for: targetMode)
        let defaultDrawerLabel = embeddedMode ? "快捷功能" : "快捷功能与主机切换"
        drawerButton.accessibilityLabel = (targetMode == .association || targetMode == .englishSuggestions)
            ? "返回工具栏"
            : defaultDrawerLabel

        morphAnimator?.stopAnimation(true)
        morphAnimator = nil
        morphGeneration &+= 1
        if isStandaloneOverlayBarActive || lastOverlayActive {
            syncStandaloneFullStripAnchorVisibility(for: targetMode)
        } else {
            syncAuxiliaryVisibility(for: targetMode)
        }
        let mGen = morphGeneration
        voiceTitleAnimToken &+= 1
        let titleToken = voiceTitleAnimToken

        if tx.isStripHidden {
            for (_, v) in slots {
                v.layer.removeAllAnimations()
                v.isUserInteractionEnabled = false
            }
            for v in [drawerButton, drawerAnchorDivider, voiceButton, voiceLeadingDivider] {
                v.layer.removeAllAnimations()
                v.isHidden = true
                v.isUserInteractionEnabled = false
            }
            voiceTitleLabel.layer.removeAllAnimations()
            isHidden = true
            bottomHairline.isHidden = true
            return
        }
        isHidden = false

        setNeedsLayout()
        if tx.animated {
            for (slot, v) in slots {
                let visible = tx.visibleSlots.contains(slot)
                v.isUserInteractionEnabled = visible
                if visible && v.isHidden {
                    v.alpha = 0
                    v.isHidden = false
                }
            }
            let gen = tx.generation
            UIView.animate(withDuration: 0.14, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                for (slot, v) in slots {
                    v.alpha = tx.visibleSlots.contains(slot) ? 1 : 0
                }
            } completion: { _ in
                guard let toHide = self.stateMachine.finishModeAnimation(generation: gen) else { return }
                for (slot, v) in slots where toHide.contains(slot) {
                    v.isHidden = true
                }
            }
        } else {
            UIView.performWithoutAnimation {
                for (slot, v) in slots {
                    v.layer.removeAllAnimations()
                    let visible = tx.visibleSlots.contains(slot)
                    v.isUserInteractionEnabled = visible
                    v.isHidden = !visible
                    v.alpha = visible ? 1 : 0
                }
            }
        }

        // Smooth single-anchor morphing for left drawerButton (+ statusDot) and right voiceButton.
        // Strictly decoupled from CandidateBar chip/preedit updates (which remain performWithoutAnimation).
        let shouldMorph = !isStandaloneOverlayBarActive && targetMode != .textPolishing && morphAnimated && previousMode != nil && previousMode != targetMode &&
            (effectiveAnchorState(for: previousMode!).showLeft || targetAnchor.showLeft ||
             effectiveAnchorState(for: previousMode!).showRight || targetAnchor.showRight ||
             targetAnchor.isComposing || effectiveAnchorState(for: previousMode!).isComposing)

        let applyAnchorVisuals = {
            let leftVisible = targetAnchor.showLeft
            self.drawerButton.alpha = leftVisible ? 1.0 : 0.0
            self.drawerButton.transform = leftVisible ? .identity : CGAffineTransform(scaleX: 0.80, y: 0.80)
            self.drawerButton.chromeAlpha = targetAnchor.leftFlat ? 0.0 : 1.0
            self.drawerIconView.transform = targetAnchor.leftFlat ? CGAffineTransform(scaleX: 0.90, y: 0.90) : .identity
            self.statusDot.transform = targetAnchor.leftFlat ? CGAffineTransform(scaleX: 0.85, y: 0.85) : .identity
            self.drawerAnchorDivider.alpha = (leftVisible && targetAnchor.leftFlat) ? 1.0 : 0.0

            let rightVisible = targetAnchor.showRight
            self.voiceButton.alpha = rightVisible ? (self.voiceEnabled ? 1.0 : 0.38) : 0.0
            self.voiceButton.transform = rightVisible ? .identity : CGAffineTransform(scaleX: 0.78, y: 0.78)
            self.voiceIconView.transform = targetAnchor.rightCircular ? CGAffineTransform(scaleX: 0.94, y: 0.94) : .identity
            self.voiceLeadingDivider.alpha = (rightVisible && targetAnchor.rightCircular) ? 1.0 : 0.0
        }

        let voiceShowTitle = targetAnchor.showRight && !targetAnchor.rightCircular && !self.shouldVoiceBeCompactForIdle()
        let prevAnchor = previousMode.map { effectiveAnchorState(for: $0) }
        let enteringOrLeavingComposing = targetAnchor.isComposing || (prevAnchor?.isComposing == true)

        if shouldMorph {
            if targetAnchor.showLeft && drawerButton.isHidden {
                drawerButton.alpha = 0
                drawerButton.transform = CGAffineTransform(scaleX: 0.80, y: 0.80)
                drawerButton.isHidden = false
            }
            if targetAnchor.showLeft && targetAnchor.leftFlat && drawerAnchorDivider.isHidden {
                drawerAnchorDivider.alpha = 0
                drawerAnchorDivider.isHidden = false
            }
            if targetAnchor.showRight && voiceButton.isHidden {
                voiceButton.alpha = 0
                voiceButton.transform = CGAffineTransform(scaleX: 0.78, y: 0.78)
                voiceButton.isHidden = false
            }
            if targetAnchor.showRight && targetAnchor.rightCircular && voiceLeadingDivider.isHidden {
                voiceLeadingDivider.alpha = 0
                voiceLeadingDivider.isHidden = false
            }
            drawerButton.isUserInteractionEnabled = targetAnchor.showLeft
            voiceButton.isUserInteractionEnabled = targetAnchor.showRight

            // Fade pill text faster than width morph so text never clips/squishes.
            voiceTitleLabel.layer.removeAllAnimations()
            if !voiceShowTitle && !voiceTitleLabel.isHidden {
                UIView.animate(withDuration: 0.10, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                    self.voiceTitleLabel.alpha = 0
                } completion: { [weak self] _ in
                    guard let self, self.voiceTitleAnimToken == titleToken else { return }
                    self.voiceTitleLabel.isHidden = true
                    self.voiceTitleLabel.alpha = 0
                }
            } else if voiceShowTitle {
                voiceTitleLabel.isHidden = false
            }

            let duration: TimeInterval = enteringOrLeavingComposing ? 0.18 : 0.24
            let damping: CGFloat = targetAnchor.rightCircular ? 0.88 : 0.86
            let targetChromeAlpha: CGFloat = targetAnchor.leftFlat ? 0.0 : 1.0
            if targetAnchor.showLeft {
                animateButtonChrome(drawerButton, to: targetChromeAlpha, duration: duration)
            }
            let animator = UIViewPropertyAnimator(duration: duration, dampingRatio: damping) {
                self.layoutIfNeeded()
                applyAnchorVisuals()
                if voiceShowTitle {
                    self.voiceTitleLabel.alpha = 1
                }
            }
            if targetAnchor.isComposing && prevAnchor?.isComposing != true {
                candidateBar.setExpandButtonMorphProgress(visible: true, animated: true)
            } else if !targetAnchor.isComposing && prevAnchor?.isComposing == true {
                candidateBar.setExpandButtonMorphProgress(visible: false, animated: false)
            } else if targetAnchor.isComposing {
                candidateBar.setExpandButtonMorphProgress(visible: true, animated: false)
            }
            animator.addCompletion { [weak self] _ in
                guard let self, self.morphGeneration == mGen else { return }
                self.morphAnimator = nil
                let finalAnchor = self.effectiveAnchorState(for: self.mode)
                self.drawerButton.isHidden = !finalAnchor.showLeft
                self.drawerAnchorDivider.isHidden = !(finalAnchor.showLeft && finalAnchor.leftFlat)
                self.voiceButton.isHidden = !finalAnchor.showRight
                self.voiceLeadingDivider.isHidden = !(finalAnchor.showRight && finalAnchor.rightCircular)
                if !voiceShowTitle {
                    self.voiceTitleLabel.isHidden = true
                    self.voiceTitleLabel.alpha = 0
                } else if self.voiceTitleAnimToken == titleToken {
                    self.voiceTitleLabel.isHidden = false
                    self.voiceTitleLabel.alpha = 1
                }
            }
            morphAnimator = animator
            animator.startAnimation()
        } else {
            UIView.performWithoutAnimation {
                self.layoutIfNeeded()
                self.drawerButton.layer.removeAllAnimations()
                self.voiceButton.layer.removeAllAnimations()
                self.drawerAnchorDivider.layer.removeAllAnimations()
                self.voiceLeadingDivider.layer.removeAllAnimations()
                self.voiceTitleLabel.layer.removeAllAnimations()
                self.drawerButton.isHidden = !targetAnchor.showLeft
                self.drawerButton.isUserInteractionEnabled = targetAnchor.showLeft
                self.drawerAnchorDivider.isHidden = !(targetAnchor.showLeft && targetAnchor.leftFlat)
                self.voiceButton.isHidden = !targetAnchor.showRight
                self.voiceButton.isUserInteractionEnabled = targetAnchor.showRight
                self.voiceLeadingDivider.isHidden = !(targetAnchor.showRight && targetAnchor.rightCircular)
                self.voiceTitleLabel.isHidden = !voiceShowTitle
                self.voiceTitleLabel.alpha = voiceShowTitle ? 1 : 0
                applyAnchorVisuals()
                self.candidateBar.setExpandButtonMorphProgress(visible: targetAnchor.isComposing, animated: false)
            }
        }
    }

    private func shouldVoiceBeCompactForIdle() -> Bool {
        let w = bounds.width
        let totalH = bounds.height
        let baseGeom = TopStripButtonGeometry.compute(
            stripWidth: w,
            totalHeight: totalH,
            topInset: contentTopInset,
            isIdleFamily: true,
            polishVisible: polishVisible
        )
        guard w > 0, baseGeom.stripHeight > 0 else { return false }
        let compact = baseGeom.compact
        let hasCenterCapsule = !clipCapsule.isHidden || !autofillCapsule.isHidden || !revertCapsule.isHidden
        let titleText = voiceTitleLabel.text ?? "语音输入"
        let titleW = ceil((titleText as NSString).size(withAttributes: [.font: voiceTitleLabel.font as Any]).width)
        let leadPad: CGFloat = compact ? 10 : 12
        let iconW: CGFloat = compact ? 16 : 18
        let iconGap: CGFloat = 5
        let trailPad: CGFloat = compact ? 11 : 13
        let pillNaturalW = leadPad + iconW + iconGap + titleW + trailPad
        return hasCenterCapsule || baseGeom.maxVoiceSpace < pillNaturalW
    }

    private func updateGlyphsIfNeeded(compact: Bool) {
        let dark = traitCollection.userInterfaceStyle == .dark
        let key = "\(compact ? "c" : "r")-\(dark ? "d" : "l")-\(drawerHostsActive ? "1" : "0")"
        guard lastGlyphKey != key else { return }
        lastGlyphKey = key

        let primary = Palette.primary.resolvedColor(with: traitCollection)
        let secondary = Palette.secondary.resolvedColor(with: traitCollection)
        let mintIcon = Palette.mintIcon.resolvedColor(with: traitCollection)
        let indigoIcon = Palette.indigoIcon.resolvedColor(with: traitCollection)

        drawerIconView.image = MypelessGlyphs.brandMark(size: compact ? 18 : 21, dark: dark)
        polishIconView.image = MypelessGlyphs.spark(size: compact ? 16 : 18.5, color: indigoIcon)
        voiceIconView.image = MypelessGlyphs.waveform(size: compact ? 15 : 17, color: mintIcon)
        voiceTitleLabel.font = .systemFont(ofSize: compact ? 12 : 13.5, weight: .semibold)

        drawerCollapseIcon.image = MypelessGlyphs.chevronUp(size: compact ? 15 : 17, color: primary)
        drawerHostIcon.image = MypelessGlyphs.host(size: compact ? 14 : 16, color: drawerHostsActive ? indigoIcon : primary)
        drawerHostLabel.font = .systemFont(ofSize: compact ? 12 : 13, weight: .medium)
        drawerHostChevron.image = MypelessGlyphs.chevronDownSmall(size: compact ? 10 : 11, color: drawerHostsActive ? indigoIcon : secondary)
        drawerSettingsIcon.image = MypelessGlyphs.settings(size: compact ? 15.5 : 17.5, color: primary)
    }

    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        if super.point(inside: point, with: event) { return true }
        guard !isHidden, isUserInteractionEnabled, alpha > 0.01 else { return false }
        if mode == .composing || mode == .candidateExpanded {
            let ptInBar = convert(point, to: candidateBar)
            if candidateBar.hitTestExpandButton(at: ptInBar, with: event) != nil {
                return true
            }
        }
        return false
    }

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard !isHidden, isUserInteractionEnabled, alpha > 0.01 else { return nil }
        // Zero-dead-zone routing: in composing & expanded modes, any touch landing in the
        // top-right expand/collapse zone (including the top inset band above the bar and
        // screen-edge tolerance) routes straight to candidateBar's expand button before
        // scrollClipView or any sibling can intercept it.
        if mode == .composing || mode == .candidateExpanded {
            let ptInBar = convert(point, to: candidateBar)
            if let hit = candidateBar.hitTestExpandButton(at: ptInBar, with: event) {
                return hit
            }
        }
        return super.hitTest(point, with: event)
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let w = bounds.width
        let totalH = bounds.height
        let isIdleFamily = mode == .idle || mode == .clipboard || mode == .autofill
        let baseGeom = TopStripButtonGeometry.compute(
            stripWidth: w,
            totalHeight: totalH,
            topInset: contentTopInset,
            isIdleFamily: isIdleFamily,
            polishVisible: polishVisible
        )
        let topY = baseGeom.contentOriginY
        let h = baseGeom.stripHeight
        guard w > 0, h > 0 else { return }

        let compact = baseGeom.compact
        updateGlyphsIfNeeded(compact: compact)

        let hairline = 1 / max(traitCollection.displayScale, 2)
        bottomHairline.frame = CGRect(x: 6, y: totalH - hairline, width: max(0, w - 12), height: hairline)

        // Common Squircle button metrics (single source of truth via TopStripButtonGeometry)
        let padX = TopStripButtonGeometry.horizontalPadding
        let btnSize = baseGeom.btnSize
        let btnY = (h - btnSize) / 2
        let iconSquircleRadius = baseGeom.iconSquircleRadius
        let pillSquircleRadius = baseGeom.pillSquircleRadius
        let divH = baseGeom.dividerHeight

        // Reserve identical left/right anchor slots in .association & .englishSuggestions (0pt jump!)
        let isSuggestionMode = mode == .association || mode == .englishSuggestions
        let leftAnchorReservedW: CGFloat = isSuggestionMode ? (padX + btnSize + 6 + hairline + 4) : 0
        let rightVoiceReservedW: CGFloat = isSuggestionMode ? (padX + btnSize + 6 + hairline) : 0

        let contentRect = CGRect(x: 0, y: topY, width: w, height: h)
        trackpadLabel.frame = contentRect
        if isSuggestionMode {
            let midW = max(0, w - leftAnchorReservedW - rightVoiceReservedW)
            candidateBar.frame = CGRect(x: leftAnchorReservedW, y: topY, width: midW, height: h)
            englishContainer.frame = CGRect(x: leftAnchorReservedW, y: topY, width: midW, height: h)
        } else {
            candidateBar.frame = contentRect
            englishContainer.frame = contentRect
        }
        idleContainer.frame = contentRect
        drawerContainer.frame = contentRect
        voiceContainer.frame = contentRect
        textPolishingContainer.frame = contentRect

        // Persistent Right Morphing Voice Pill metrics (computed before placing so all anchors share TopStripButtonGeometry)
        let hasCenterCapsule = !clipCapsule.isHidden || !autofillCapsule.isHidden || !revertCapsule.isHidden
        let titleText = voiceTitleLabel.text ?? "语音输入"
        let titleW = ceil((titleText as NSString).size(withAttributes: [.font: voiceTitleLabel.font as Any]).width)
        let leadPad: CGFloat = compact ? 10 : 12
        let iconW: CGFloat = compact ? 16 : 18
        let iconGap: CGFloat = 5
        let trailPad: CGFloat = compact ? 11 : 13
        let pillNaturalW = leadPad + iconW + iconGap + titleW + trailPad

        let shouldBeCompact = !isIdleFamily || hasCenterCapsule || baseGeom.maxVoiceSpace < pillNaturalW
        let voiceW = shouldBeCompact ? btnSize : pillNaturalW
        let geom = TopStripButtonGeometry.compute(
            stripWidth: w,
            totalHeight: totalH,
            topInset: contentTopInset,
            isIdleFamily: isIdleFamily,
            polishVisible: polishVisible,
            voiceWidth: voiceW
        )

        // Persistent Left Anchor (brandMark + statusDot), 0pt center jump across .idle / .association / .englishSuggestions
        drawerButton.squircleRadius = iconSquircleRadius
        drawerButton.bounds = CGRect(origin: .zero, size: geom.drawerFrame.size)
        drawerButton.center = CGPoint(x: geom.drawerFrame.midX, y: geom.drawerFrame.midY)
        drawerIconView.bounds = CGRect(x: 0, y: 0, width: btnSize, height: btnSize)
        drawerIconView.center = CGPoint(x: btnSize / 2, y: btnSize / 2)
        let dotSize: CGFloat = 6.5
        statusDot.isHidden = embeddedMode
        statusDot.layer.cornerRadius = dotSize / 2
        statusDot.bounds = CGRect(x: 0, y: 0, width: dotSize, height: dotSize)
        statusDot.center = CGPoint(x: btnSize - dotSize / 2 + 1.0, y: dotSize / 2 - 1.0)
        drawerAnchorDivider.frame = CGRect(x: padX + btnSize + 6, y: topY + (h - divH) / 2, width: hairline, height: divH)

        // AI Polish button lives inside idleContainer (local coordinate space [0, h] — never double-add topY!)
        polishButton.squircleRadius = pillSquircleRadius
        polishButton.bounds = CGRect(origin: .zero, size: geom.polishFrameInIdleContainer.size)
        polishButton.center = CGPoint(x: geom.polishFrameInIdleContainer.midX, y: geom.polishFrameInIdleContainer.midY)
        polishIconView.bounds = CGRect(x: 0, y: 0, width: btnSize, height: btnSize)
        polishIconView.center = CGPoint(x: btnSize / 2, y: btnSize / 2)

        // Persistent Right Morphing Voice Pill: anchored strictly to voiceRightEdge (0pt jump!)
        let targetVoiceRadius: CGFloat
        if isSuggestionMode || mode == .composing || mode == .candidateExpanded {
            targetVoiceRadius = btnSize / 2
        } else {
            targetVoiceRadius = shouldBeCompact ? iconSquircleRadius : pillSquircleRadius
        }
        voiceButton.squircleRadius = targetVoiceRadius
        voiceButton.bounds = CGRect(origin: .zero, size: geom.voiceFrame.size)
        voiceButton.center = CGPoint(x: geom.voiceFrame.midX, y: geom.voiceFrame.midY)
        if shouldBeCompact {
            voiceIconView.bounds = CGRect(x: 0, y: 0, width: btnSize, height: btnSize)
            voiceIconView.center = CGPoint(x: btnSize / 2, y: btnSize / 2)
            voiceTitleLabel.frame = CGRect(x: leadPad + iconW + iconGap, y: 0, width: titleW + 2, height: btnSize)
        } else {
            voiceTitleLabel.isHidden = false
            if morphAnimator == nil && voiceTitleLabel.alpha < 0.99 {
                voiceTitleLabel.layer.removeAllAnimations()
                voiceTitleLabel.alpha = 1
            }
            voiceIconView.bounds = CGRect(x: 0, y: 0, width: iconW, height: btnSize)
            voiceIconView.center = CGPoint(x: leadPad + iconW / 2, y: btnSize / 2)
            voiceTitleLabel.frame = CGRect(x: leadPad + iconW + iconGap, y: 0, width: titleW + 2, height: btnSize)
        }
        let armedDotSize: CGFloat = 6.0
        voiceArmedDot.layer.cornerRadius = armedDotSize / 2
        voiceArmedDot.frame = CGRect(x: voiceW - armedDotSize + 0.5, y: -0.5, width: armedDotSize, height: armedDotSize)
        voiceLeadingDivider.frame = CGRect(x: geom.voiceFrame.minX - 6 - hairline, y: topY + (h - divH) / 2, width: hairline, height: divH)

        // Ensure persistent anchors stay on top of mode containers
        bringSubviewToFront(drawerAnchorDivider)
        bringSubviewToFront(drawerButton)
        bringSubviewToFront(voiceLeadingDivider)
        bringSubviewToFront(voiceButton)

        // Center capsules (clipboard or autofill) between drawerButton and compact voiceButton
        let leftBound = geom.centerCapsuleLeftBound
        let rightBound = geom.centerCapsuleRightBound
        if !clipCapsule.isHidden {
            clipCapsule.layout(leftBound: leftBound, rightBound: rightBound, stripHeight: h, hairline: hairline)
        }
        if !autofillCapsule.isHidden {
            autofillCapsule.layout(leftBound: leftBound, rightBound: rightBound, stripHeight: h, hairline: hairline)
        }
        if !revertCapsule.isHidden {
            revertCapsule.layout(leftBound: leftBound, rightBound: rightBound, stripHeight: h, hairline: hairline)
        }

        func layoutBar(_ kind: TopStripPolishBarGeometry.Kind, track: UIView, close: ElevatedPillButton,
                       buttons: [(style: PolishStyle, button: CapsuleSegmentButton)]) -> TopStripPolishBarGeometry {
            let frames = TopStripPolishBarGeometry(kind: kind, width: w, height: h, btnSize: btnSize)
            track.frame = frames.track
            track.layer.cornerRadius = pillSquircleRadius
            close.frame = frames.close
            close.squircleRadius = iconSquircleRadius
            for (item, frame) in zip(buttons, frames.segments) {
                item.button.frame = frame
                item.button.layer.cornerRadius = max(7, pillSquircleRadius - 3)
            }
            return frames
        }
        if !polishStyleBar.isHidden {
            let frames = layoutBar(.picker, track: polishStyleBar, close: polishStyleCloseButton, buttons: polishStyleButtons)
            pickerSpark.frame = frames.spark
            polishStyleCloseIcon.frame = polishStyleCloseButton.bounds
        }
        if !revertActionBar.isHidden {
            let frames = layoutBar(.revert, track: revertActionBar, close: revertActionCloseButton, buttons: revertStyleButtons)
            revertActionRawButton.frame = frames.raw
            revertActionRawButton.squircleRadius = pillSquircleRadius
            revertActionCloseIcon.frame = revertActionCloseButton.bounds
        }
        if !textPolishingContainer.isHidden {
            let frames = layoutBar(.processing, track: polishingTrack, close: cancelPolishButton, buttons: [])
            polishingSpark.frame = frames.spark
            polishingLabel.frame = frames.label
            shimmer.frame = polishingTrack.bounds
            updatePolishingMotion()
        }

        // 2. Drawer header strip: [⌃]  [💻 Host · 在线 ● ▾]  [⚙]
        //    In embeddedMode:     [⌃]       键盘工具
        drawerCollapseButton.squircleRadius = iconSquircleRadius
        drawerCollapseButton.frame = CGRect(x: padX, y: btnY, width: btnSize, height: btnSize)
        drawerCollapseIcon.frame = drawerCollapseButton.bounds

        if embeddedMode {
            drawerHostPill.isHidden = true
            drawerSettingsButton.isHidden = true
            drawerTitleLabel.isHidden = false
            drawerTitleLabel.font = .systemFont(ofSize: compact ? 12.5 : 13.5, weight: .semibold)
            let sidePad = padX + btnSize + 8
            drawerTitleLabel.frame = CGRect(x: sidePad, y: 0, width: max(0, w - sidePad * 2), height: h)
        } else {
            drawerTitleLabel.isHidden = true
            drawerSettingsButton.isHidden = false
            drawerSettingsButton.squircleRadius = iconSquircleRadius
            drawerSettingsButton.frame = CGRect(x: w - padX - btnSize, y: btnY, width: btnSize, height: btnSize)
            drawerSettingsIcon.frame = drawerSettingsButton.bounds

            let hostLeftBound = drawerCollapseButton.frame.maxX + 10
            let hostRightBound = drawerSettingsButton.frame.minX - 10
            let hostMaxW = max(0, hostRightBound - hostLeftBound)
            if hostMaxW >= 96 {
                let hLead: CGFloat = compact ? 10 : 12
                let hIcon: CGFloat = compact ? 14 : 16
                let hGap: CGFloat = 6
                let hDot: CGFloat = 6.5
                let hDotGap: CGFloat = 7
                let hChevGap: CGFloat = 5
                let hChev: CGFloat = compact ? 10 : 11
                let hTrail: CGFloat = compact ? 9 : 11
                let hChrome = hLead + hIcon + hGap + hDotGap + hDot + hChevGap + hChev + hTrail
                let hostText = drawerHostLabel.text ?? ""
                let hostTextW = ceil((hostText as NSString).size(withAttributes: [.font: drawerHostLabel.font as Any]).width)
                let pillW = min(hostMaxW, max(min(hostMaxW, 130), hChrome + hostTextW))
                let pillX = hostLeftBound + max(0, (hostMaxW - pillW) / 2)
                drawerHostPill.isHidden = false
                drawerHostPill.squircleRadius = pillSquircleRadius
                drawerHostPill.frame = CGRect(x: pillX, y: btnY, width: pillW, height: btnSize)
                drawerHostIcon.frame = CGRect(x: hLead, y: (btnSize - hIcon) / 2, width: hIcon, height: hIcon)
                drawerHostChevron.bounds = CGRect(x: 0, y: 0, width: hChev, height: hChev)
                drawerHostChevron.center = CGPoint(x: pillW - hTrail - hChev / 2, y: btnSize / 2)
                let dotX = pillW - hTrail - hChev - hChevGap - hDot
                drawerHostDot.frame = CGRect(x: dotX, y: (btnSize - hDot) / 2, width: hDot, height: hDot)
                drawerHostDot.layer.cornerRadius = hDot / 2
                let lblX = hLead + hIcon + hGap
                let lblW = max(0, dotX - hDotGap - lblX)
                drawerHostLabel.frame = CGRect(x: lblX, y: 0, width: lblW, height: btnSize)
            } else {
                drawerHostPill.isHidden = true
            }
        }

        // 3. English suggestions container layout (shares persistent left/right anchors)
        englishSuggestions.frame = CGRect(x: 0, y: 0, width: englishContainer.bounds.width, height: h)

        // 4. Voice bar layout
        let vPad: CGFloat = 6
        let vBtnH = min(32, h - 6)
        let vBtnY = (h - vBtnH) / 2
        voiceBackButton.frame = CGRect(x: vPad, y: vBtnY, width: 68, height: vBtnH)
        let rightButtonW: CGFloat
        if !voiceSkipPolishButton.isHidden {
            let skipText = voiceSkipPolishButton.title(for: .normal) ?? "跳过润色"
            let skipFont = voiceSkipPolishButton.titleLabel?.font ?? .systemFont(ofSize: 12.5, weight: .semibold)
            let measured = ceil((skipText as NSString).size(withAttributes: [.font: skipFont]).width) + 18
            rightButtonW = min(90, max(66, measured))
            voiceSkipPolishButton.squircleRadius = compact ? 9.5 : 11
            voiceSkipPolishButton.frame = CGRect(x: w - vPad - rightButtonW, y: vBtnY, width: rightButtonW, height: vBtnH)
        } else if !voiceHostButton.isHidden {
            rightButtonW = min(118, max(72, w * 0.28))
            voiceHostButton.frame = CGRect(x: w - vPad - rightButtonW, y: vBtnY, width: rightButtonW, height: vBtnH)
        } else {
            rightButtonW = 0
        }
        let midLeft = voiceBackButton.frame.maxX + 8
        let midRight = rightButtonW > 0 ? (w - vPad - rightButtonW - 8) : (w - vPad)
        let midW = max(40, midRight - midLeft)
        let statusStr = voiceStatusLabel.attributedText?.string ?? voiceStatusLabel.text ?? ""
        let dotSpace: CGFloat = voiceShowSparkLead ? 0 : 13
        let textW = min(midW - dotSpace, ceil((statusStr as NSString).size(withAttributes: [.font: voiceStatusLabel.font as Any]).width) + 4)
        let totalMidW = textW + dotSpace
        let midStart = midLeft + max(0, (midW - totalMidW) / 2)
        if voiceShowSparkLead {
            voiceDot.isHidden = true
            voiceStatusLabel.frame = CGRect(x: midStart, y: 0, width: max(20, midRight - midStart), height: h)
        } else {
            voiceDot.isHidden = false
            voiceDot.frame = CGRect(x: midStart, y: (h - 7) / 2, width: 7, height: 7)
            voiceStatusLabel.frame = CGRect(x: midStart + 13, y: 0, width: max(20, midRight - (midStart + 13)), height: h)
        }
    }
}
