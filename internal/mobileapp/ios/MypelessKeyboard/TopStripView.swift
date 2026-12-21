import UIKit

// Unified 44pt (36pt landscape) Top Strip state machine.
// Strict mutually exclusive modes, zero height jitter across all non-secure states.
final class TopStripView: UIView {
    enum Mode: Equatable {
        case hidden
        case trackpad
        case voice
        case drawer
        case candidateExpanded
        case composing
        case association
        case englishSuggestions
        case clipboard
        case autofill
        case idle
    }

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
    }

    // Precision Squircle elevated button used across idle and drawer top strip.
    private final class ElevatedPillButton: UIButton {
        var normalFill: UIColor = Palette.surface { didSet { updateVisuals() } }
        var pressedFill: UIColor = Palette.pressed { didSet { updateVisuals() } }
        var defaultBorderColor: UIColor = Palette.border { didSet { updateBorder() } }
        var activeBorderColor: UIColor? { didSet { updateBorder() } }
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

        private func updateVisuals() {
            let dark = traitCollection.userInterfaceStyle == .dark
            backgroundColor = isHighlighted ? pressedFill : normalFill
            layer.shadowColor = (dark ? UIColor.black : Palette.rgb(0x0f172a)).cgColor
            layer.shadowOpacity = dark ? 0.14 : 0.07
        }

        private func updateBorder() {
            let border = activeBorderColor ?? defaultBorderColor
            layer.borderColor = border.resolvedColor(with: traitCollection).cgColor
        }
    }

    private final class CapsuleSegmentButton: UIButton {
        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                backgroundColor = isHighlighted ? Palette.capsulePressed : .clear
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
        private var lastSymbolName = ""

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
            lastSymbolName = ""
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
            if lastCompact != compact || lastSymbolName != symbolName {
                lastCompact = compact
                lastSymbolName = symbolName
                titleLabel.font = .systemFont(ofSize: compact ? 12 : 13, weight: .medium)
                secondaryLabel.font = .systemFont(ofSize: compact ? 11.5 : 12.5, weight: .medium)
                let iconCfg = UIImage.SymbolConfiguration(pointSize: compact ? 11.5 : 12.5, weight: .medium)
                iconView.image = UIImage(systemName: symbolName, withConfiguration: iconCfg)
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
            let chromeW = leadPad + iconSize + iconGap + trailPad + secondaryChromeW + hairline + closeW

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
            iconView.frame = CGRect(x: leadPad, y: (capH - iconSize) / 2, width: iconSize, height: iconSize)
            let labelX = leadPad + iconSize + iconGap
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
    var onExitVoice: (() -> Void)?
    var onToggleVoiceHosts: (() -> Void)?
    var onPasteClipboard: (() -> Void)?
    var onPasteClipboardLink: (() -> Void)?
    var onDismissClipboard: (() -> Void)?
    var onSwitchForAutofill: (() -> Void)?
    var onDismissAutofill: (() -> Void)?
    var onReturnFromSuggestions: (() -> Void)?

    let candidateBar = CandidateBar()
    let englishSuggestions = EnglishSuggestions()

    private(set) var mode: Mode = .idle

    // Trackpad hint container
    private let trackpadLabel = UILabel()

    // Idle & Clipboard container
    private let idleContainer = UIView()
    private let drawerButton = ElevatedPillButton(type: .custom)
    private let drawerIconView = UIImageView()
    private let statusDot = UIView()
    private let polishButton = ElevatedPillButton(type: .custom)
    private let polishIconView = UIImageView()
    private let voiceButton = ElevatedPillButton(type: .custom)
    private let voiceIconView = UIImageView()
    private let voiceTitleLabel = UILabel()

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
    private var drawerHostsActive = false

    // Center capsules (sit centered inside idleContainer, mutually exclusive)
    private let clipCapsule = CenterCapsuleView()
    private let autofillCapsule = CenterCapsuleView()
    private var clipDisplay: ClipboardDisplay = .none
    private var autofillPrompt: InputFieldProfile.AutofillPrompt?

    // English suggestions wrapper (adds left [⊞] button)
    private let englishContainer = UIView()
    private let englishBackButton = UIButton(type: .system)
    private let englishBackDivider = UIView()

    // Voice mode strip
    private let voiceContainer = UIView()
    private let voiceBackButton = UIButton(type: .system)
    private let voiceDot = UIView()
    private let voiceStatusLabel = UILabel()
    private let voiceHostButton = UIButton(type: .system)

    private let bottomHairline = UIView()
    private var polishVisible = false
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

        addSubview(candidateBar)
        candidateBar.isHidden = true
        candidateBar.onBackToToolbar = { [weak self] in self?.onReturnFromSuggestions?() }

        bottomHairline.isUserInteractionEnabled = false
        bottomHairline.backgroundColor = Palette.border
        bottomHairline.isHidden = true
        addSubview(bottomHairline)

        applyMode(.idle, animated: false)
    }

    required init?(coder: NSCoder) { fatalError() }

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

        drawerButton.accessibilityLabel = "快捷功能与主机切换"
        drawerButton.addAction(UIAction { [weak self] _ in self?.onToggleDrawer?() }, for: .touchUpInside)
        idleContainer.addSubview(drawerButton)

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

        polishButton.accessibilityLabel = "AI 润色"
        polishButton.normalFill = Palette.indigoSoft
        polishButton.pressedFill = Palette.indigoSoftPressed
        polishButton.defaultBorderColor = Palette.indigoSoftBorder
        polishButton.isHidden = true
        polishButton.alpha = 0
        polishButton.addAction(UIAction { [weak self] _ in self?.onPolish?() }, for: .touchUpInside)
        idleContainer.addSubview(polishButton)

        polishIconView.contentMode = .center
        polishIconView.isUserInteractionEnabled = false
        polishButton.addSubview(polishIconView)

        voiceButton.accessibilityLabel = "开始语音输入"
        voiceButton.normalFill = Palette.mintSoft
        voiceButton.pressedFill = Palette.mintSoftPressed
        voiceButton.defaultBorderColor = Palette.mintSoftBorder
        voiceButton.addAction(UIAction { [weak self] _ in self?.onStartVoice?() }, for: .touchUpInside)
        idleContainer.addSubview(voiceButton)

        voiceIconView.contentMode = .center
        voiceIconView.isUserInteractionEnabled = false
        voiceButton.addSubview(voiceIconView)

        voiceTitleLabel.text = "语音输入"
        voiceTitleLabel.font = .systemFont(ofSize: 13.5, weight: .semibold)
        voiceTitleLabel.textColor = Palette.mintText
        voiceTitleLabel.isUserInteractionEnabled = false
        voiceButton.addSubview(voiceTitleLabel)

        // Clipboard capsule (pure native UIButton capsule, never UIPasteControl)
        clipCapsule.onPrimaryTap = { [weak self] in
            guard let self else { return }
            switch self.clipDisplay {
            case .linkExtract, .pureLink:
                self.onPasteClipboardLink?()
            case .hint, .preview:
                self.onPasteClipboard?()
            case .none:
                break
            }
        }
        clipCapsule.onSecondaryTap = { [weak self] in self?.onPasteClipboard?() }
        clipCapsule.onDismissTap = { [weak self] in self?.onDismissClipboard?() }
        idleContainer.addSubview(clipCapsule)

        // Autofill quick-switch capsule
        autofillCapsule.onPrimaryTap = { [weak self] in self?.onSwitchForAutofill?() }
        autofillCapsule.onDismissTap = { [weak self] in self?.onDismissAutofill?() }
        idleContainer.addSubview(autofillCapsule)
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
    }

    private func setupEnglishContainer() {
        englishContainer.isHidden = true
        addSubview(englishContainer)

        englishBackButton.accessibilityLabel = "返回工具栏"
        englishBackButton.addAction(UIAction { [weak self] _ in self?.onReturnFromSuggestions?() }, for: .touchUpInside)
        englishContainer.addSubview(englishBackButton)

        englishBackDivider.isUserInteractionEnabled = false
        englishBackDivider.backgroundColor = Palette.divider
        englishContainer.addSubview(englishBackDivider)

        englishContainer.addSubview(englishSuggestions)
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
    }

    private func updateStatusDotAppearance() {
        let dark = traitCollection.userInterfaceStyle == .dark
        statusDot.layer.borderColor = UIColor.white.withAlphaComponent(dark ? 0.30 : 0.85).cgColor
        statusDot.layer.shadowColor = (statusDot.backgroundColor ?? DotTone.offline.color).cgColor
        statusDot.layer.shadowOpacity = dark ? 0.55 : 0.25
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateStatusDotAppearance()
            lastGlyphKey = nil
            setNeedsLayout()
        }
    }

    func setStatusDot(_ tone: DotTone) {
        statusDot.backgroundColor = tone.color
        updateStatusDotAppearance()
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
        voiceButton.isEnabled = enabled
        voiceButton.alpha = enabled ? 1 : 0.38
    }

    func setPolishVisible(_ visible: Bool, animated: Bool = true) {
        guard polishVisible != visible else { return }
        polishVisible = visible
        if visible {
            polishButton.isHidden = false
        }
        setNeedsLayout()
        if animated && !UIAccessibility.isReduceMotionEnabled {
            UIView.animate(withDuration: 0.16, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                self.polishButton.alpha = visible ? 1 : 0
                self.layoutIfNeeded()
            } completion: { _ in
                if !self.polishVisible { self.polishButton.isHidden = true }
            }
        } else {
            polishButton.alpha = visible ? 1 : 0
            polishButton.isHidden = !visible
        }
    }

    func setClipboard(_ display: ClipboardDisplay) {
        guard clipDisplay != display else { return }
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
            clipCapsule.isHidden = mode != .clipboard
        }
        setNeedsLayout()
    }

    func setAutofill(_ prompt: InputFieldProfile.AutofillPrompt?) {
        guard autofillPrompt != prompt else { return }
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
            autofillCapsule.isHidden = mode != .autofill
        } else {
            autofillCapsule.clear()
        }
        setNeedsLayout()
    }

    func updateVoiceBar(dotColor: UIColor, status: String, statusColor: UIColor,
                        hostTitle: String, showHostButton: Bool) {
        voiceDot.backgroundColor = dotColor
        voiceStatusLabel.text = status
        voiceStatusLabel.textColor = statusColor
        voiceHostButton.setTitle(hostTitle + " ▾", for: .normal)
        voiceHostButton.isHidden = !showHostButton
        setNeedsLayout()
    }

    func setMode(_ next: Mode, animated: Bool = true) {
        guard mode != next else { return }
        mode = next
        applyMode(next, animated: animated)
    }

    private func applyMode(_ next: Mode, animated: Bool) {
        let showTrackpad = next == .trackpad
        let showVoice = next == .voice
        let showDrawer = next == .drawer
        let showCandidate = next == .composing || next == .candidateExpanded || next == .association
        let showEnglish = next == .englishSuggestions
        let showIdle = next == .idle || next == .clipboard || next == .autofill

        // Keep canvas airy & seamless when idle/drawer/capsule; only show subtle hairline for scrolling bars & expanded grid.
        bottomHairline.isHidden = !(showCandidate || showEnglish)

        let targets: [(UIView, Bool)] = [
            (trackpadLabel, showTrackpad),
            (voiceContainer, showVoice),
            (drawerContainer, showDrawer),
            (candidateBar, showCandidate),
            (englishContainer, showEnglish),
            (idleContainer, showIdle)
        ]

        if next == .hidden {
            isHidden = true
            return
        }
        isHidden = false
        clipCapsule.isHidden = next != .clipboard || clipDisplay == .none
        autofillCapsule.isHidden = next != .autofill || autofillPrompt == nil

        setNeedsLayout()
        if animated && !UIAccessibility.isReduceMotionEnabled {
            for (v, visible) in targets where visible && v.isHidden {
                v.alpha = 0
                v.isHidden = false
            }
            UIView.animate(withDuration: 0.14, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                for (v, visible) in targets {
                    v.alpha = visible ? 1 : 0
                }
                self.layoutIfNeeded()
            } completion: { _ in
                for (v, visible) in targets where !visible {
                    v.isHidden = true
                }
            }
        } else {
            for (v, visible) in targets {
                v.isHidden = !visible
                v.alpha = visible ? 1 : 0
            }
        }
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
        polishIconView.image = MypelessGlyphs.spark(size: compact ? 15 : 17, color: indigoIcon)
        voiceIconView.image = MypelessGlyphs.waveform(size: compact ? 15 : 17, color: mintIcon)
        voiceTitleLabel.font = .systemFont(ofSize: compact ? 12 : 13.5, weight: .semibold)

        drawerCollapseIcon.image = MypelessGlyphs.chevronUp(size: compact ? 15 : 17, color: primary)
        drawerHostIcon.image = MypelessGlyphs.host(size: compact ? 14 : 16, color: drawerHostsActive ? indigoIcon : primary)
        drawerHostLabel.font = .systemFont(ofSize: compact ? 12 : 13, weight: .medium)
        drawerHostChevron.image = MypelessGlyphs.chevronDownSmall(size: compact ? 10 : 11, color: drawerHostsActive ? indigoIcon : secondary)
        drawerSettingsIcon.image = MypelessGlyphs.settings(size: compact ? 15.5 : 17.5, color: primary)

        englishBackButton.setImage(MypelessGlyphs.brandMark(size: compact ? 16 : 18, dark: dark), for: .normal)
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let w = bounds.width
        let h = bounds.height
        guard w > 0, h > 0 else { return }

        let compact = h < 40
        updateGlyphsIfNeeded(compact: compact)

        let hairline = 1 / max(traitCollection.displayScale, 2)
        bottomHairline.frame = CGRect(x: 6, y: h - hairline, width: max(0, w - 12), height: hairline)

        trackpadLabel.frame = bounds
        candidateBar.frame = bounds
        idleContainer.frame = bounds
        drawerContainer.frame = bounds
        englishContainer.frame = bounds
        voiceContainer.frame = bounds

        // Common Squircle button metrics (34-36pt portrait; 30pt landscape)
        let padX: CGFloat = 10
        let btnSize: CGFloat = compact ? min(30, h - 4) : min(36, h - 10)
        let btnY = (h - btnSize) / 2
        let iconSquircleRadius: CGFloat = compact ? 9 : 10
        let pillSquircleRadius: CGFloat = compact ? 9.5 : 11

        // 1. Idle & Clipboard/Autofill strip
        drawerButton.squircleRadius = iconSquircleRadius
        drawerButton.frame = CGRect(x: padX, y: btnY, width: btnSize, height: btnSize)
        drawerIconView.frame = drawerButton.bounds
        let dotSize: CGFloat = 6.5
        statusDot.layer.cornerRadius = dotSize / 2
        statusDot.frame = CGRect(x: btnSize - dotSize + 1.0, y: -1.0, width: dotSize, height: dotSize)

        let hasCenterCapsule = !clipCapsule.isHidden || !autofillCapsule.isHidden
        let rightEdge = w - padX
        polishButton.squircleRadius = iconSquircleRadius
        polishButton.frame = CGRect(x: rightEdge - btnSize, y: btnY, width: btnSize, height: btnSize)
        polishIconView.frame = polishButton.bounds

        let voiceRightEdge = polishVisible ? (polishButton.frame.minX - 8) : rightEdge
        let maxVoiceSpace = voiceRightEdge - (drawerButton.frame.maxX + 10)
        let titleText = voiceTitleLabel.text ?? "语音输入"
        let titleW = ceil((titleText as NSString).size(withAttributes: [.font: voiceTitleLabel.font as Any]).width)
        let leadPad: CGFloat = compact ? 10 : 12
        let iconW: CGFloat = compact ? 16 : 18
        let iconGap: CGFloat = 5
        let trailPad: CGFloat = compact ? 11 : 13
        let pillNaturalW = leadPad + iconW + iconGap + titleW + trailPad

        let shouldBeCompact = hasCenterCapsule || maxVoiceSpace < pillNaturalW
        let voiceW = shouldBeCompact ? btnSize : pillNaturalW
        voiceButton.squircleRadius = shouldBeCompact ? iconSquircleRadius : pillSquircleRadius
        voiceButton.frame = CGRect(x: voiceRightEdge - voiceW, y: btnY, width: voiceW, height: btnSize)
        if shouldBeCompact {
            voiceTitleLabel.isHidden = true
            voiceIconView.frame = voiceButton.bounds
        } else {
            voiceTitleLabel.isHidden = false
            voiceIconView.frame = CGRect(x: leadPad, y: 0, width: iconW, height: btnSize)
            voiceTitleLabel.frame = CGRect(x: leadPad + iconW + iconGap, y: 0, width: titleW + 2, height: btnSize)
        }

        // Center capsules (clipboard or autofill) between drawerButton and compact voiceButton
        let leftBound = drawerButton.frame.maxX + 8
        let rightBound = voiceButton.frame.minX - 8
        if !clipCapsule.isHidden {
            clipCapsule.layout(leftBound: leftBound, rightBound: rightBound, stripHeight: h, hairline: hairline)
        }
        if !autofillCapsule.isHidden {
            autofillCapsule.layout(leftBound: leftBound, rightBound: rightBound, stripHeight: h, hairline: hairline)
        }

        // 2. Drawer header strip: [⌃]  [💻 Host · 在线 ● ▾]  [⚙]
        drawerCollapseButton.squircleRadius = iconSquircleRadius
        drawerCollapseButton.frame = CGRect(x: padX, y: btnY, width: btnSize, height: btnSize)
        drawerCollapseIcon.frame = drawerCollapseButton.bounds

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

        // 3. English suggestions container layout
        let backW: CGFloat = 36
        englishBackButton.frame = CGRect(x: 4, y: 0, width: backW, height: h)
        let divH: CGFloat = compact ? 15 : 18
        englishBackDivider.frame = CGRect(x: backW + 4, y: (h - divH) / 2, width: hairline, height: divH)
        englishSuggestions.frame = CGRect(x: backW + 6, y: 0, width: max(0, w - backW - 6), height: h)

        // 4. Voice bar layout
        let vPad: CGFloat = 6
        let vBtnH = min(32, h - 6)
        let vBtnY = (h - vBtnH) / 2
        voiceBackButton.frame = CGRect(x: vPad, y: vBtnY, width: 68, height: vBtnH)
        let hostW: CGFloat = voiceHostButton.isHidden ? 0 : min(118, max(72, w * 0.28))
        if !voiceHostButton.isHidden {
            voiceHostButton.frame = CGRect(x: w - vPad - hostW, y: vBtnY, width: hostW, height: vBtnH)
        }
        let midLeft = voiceBackButton.frame.maxX + 8
        let midRight = (voiceHostButton.isHidden ? w - vPad : voiceHostButton.frame.minX - 8)
        let midW = max(40, midRight - midLeft)
        let textW = min(midW - 14, ceil(((voiceStatusLabel.text ?? "") as NSString).size(withAttributes: [.font: voiceStatusLabel.font as Any]).width) + 4)
        let totalMidW = textW + 13
        let midStart = midLeft + max(0, (midW - totalMidW) / 2)
        voiceDot.frame = CGRect(x: midStart, y: (h - 7) / 2, width: 7, height: 7)
        voiceStatusLabel.frame = CGRect(x: midStart + 13, y: 0, width: max(20, midRight - (midStart + 13)), height: h)
    }
}
