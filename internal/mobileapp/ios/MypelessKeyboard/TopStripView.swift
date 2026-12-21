import UIKit

// Unified 44pt (36pt landscape) Top Strip state machine.
// Strict mutually exclusive modes, zero height jitter across all non-secure states.
final class TopStripView: UIView {
    enum Mode: Equatable {
        case hidden
        case trackpad
        case voice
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

    private final class CapsuleSegmentButton: UIButton {
        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                backgroundColor = isHighlighted ? Palette.pressed : .clear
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
            backgroundColor = Palette.surface
            layer.cornerRadius = 16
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

            let capH: CGFloat = min(32, stripHeight - 6)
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
            layer.cornerRadius = capH / 2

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
    private let drawerButton = UIButton(type: .system)
    private let statusDot = UIView()
    private let polishButton = UIButton(type: .system)
    private let voiceButton = UIButton(type: .system)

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
    private var drawerOpen = false
    private var polishVisible = false

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        setupTrackpad()
        setupIdleAndClipboard()
        setupEnglishContainer()
        setupVoiceBar()

        addSubview(candidateBar)
        candidateBar.isHidden = true
        candidateBar.onBackToToolbar = { [weak self] in self?.onReturnFromSuggestions?() }

        bottomHairline.isUserInteractionEnabled = false
        bottomHairline.backgroundColor = Palette.border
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

        let gridCfg = UIImage.SymbolConfiguration(pointSize: 16, weight: .medium)
        drawerButton.setImage(UIImage(systemName: "square.grid.2x2", withConfiguration: gridCfg), for: .normal)
        drawerButton.tintColor = Palette.secondary
        drawerButton.layer.cornerRadius = 10
        drawerButton.layer.cornerCurve = .continuous
        drawerButton.accessibilityLabel = "快捷功能与主机切换"
        drawerButton.addAction(UIAction { [weak self] _ in self?.onToggleDrawer?() }, for: .touchUpInside)
        idleContainer.addSubview(drawerButton)

        statusDot.isUserInteractionEnabled = false
        statusDot.layer.cornerRadius = 2.5
        statusDot.backgroundColor = DotTone.offline.color
        drawerButton.addSubview(statusDot)

        let sparkleCfg = UIImage.SymbolConfiguration(pointSize: 15.5, weight: .medium)
        polishButton.setImage(UIImage(systemName: "sparkles", withConfiguration: sparkleCfg), for: .normal)
        polishButton.tintColor = Palette.indigo
        polishButton.layer.cornerRadius = 10
        polishButton.layer.cornerCurve = .continuous
        polishButton.accessibilityLabel = "AI 润色"
        polishButton.isHidden = true
        polishButton.alpha = 0
        polishButton.addAction(UIAction { [weak self] _ in self?.onPolish?() }, for: .touchUpInside)
        idleContainer.addSubview(polishButton)

        let micCfg = UIImage.SymbolConfiguration(pointSize: 15.5, weight: .medium)
        voiceButton.setImage(UIImage(systemName: "mic.fill", withConfiguration: micCfg), for: .normal)
        voiceButton.tintColor = Palette.adaptive(0x047857, 0x34d399)
        voiceButton.backgroundColor = Palette.micFill
        voiceButton.layer.cornerRadius = 17
        voiceButton.layer.cornerCurve = .continuous
        voiceButton.accessibilityLabel = "开始语音输入"
        voiceButton.addAction(UIAction { [weak self] _ in self?.onStartVoice?() }, for: .touchUpInside)
        idleContainer.addSubview(voiceButton)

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

        // Autofill quick-switch capsule (same Slate capsule visual language)
        autofillCapsule.onPrimaryTap = { [weak self] in self?.onSwitchForAutofill?() }
        autofillCapsule.onDismissTap = { [weak self] in self?.onDismissAutofill?() }
        idleContainer.addSubview(autofillCapsule)
    }

    private func setupEnglishContainer() {
        englishContainer.isHidden = true
        addSubview(englishContainer)

        let gridCfg = UIImage.SymbolConfiguration(pointSize: 15, weight: .medium)
        englishBackButton.setImage(UIImage(systemName: "square.grid.2x2", withConfiguration: gridCfg), for: .normal)
        englishBackButton.tintColor = Palette.secondary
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

    func setDrawerOpen(_ open: Bool) {
        guard drawerOpen != open else { return }
        drawerOpen = open
        let symbol = open ? "keyboard" : "square.grid.2x2"
        let cfg = UIImage.SymbolConfiguration(pointSize: 16, weight: .medium)
        drawerButton.setImage(UIImage(systemName: symbol, withConfiguration: cfg), for: .normal)
        drawerButton.tintColor = open ? Palette.indigo : Palette.secondary
        drawerButton.backgroundColor = open ? Palette.indigo.withAlphaComponent(0.12) : .clear
        statusDot.isHidden = open
    }

    func setStatusDot(_ tone: DotTone) {
        statusDot.backgroundColor = tone.color
    }

    func setVoiceEnabled(_ enabled: Bool) {
        voiceButton.isEnabled = enabled
        voiceButton.alpha = enabled ? 1 : 0.38
    }

    func setPolishVisible(_ visible: Bool, animated: Bool = true) {
        guard polishVisible != visible else { return }
        polishVisible = visible
        let work = {
            self.polishButton.alpha = visible ? 1 : 0
        }
        if visible {
            polishButton.isHidden = false
        }
        if animated && !UIAccessibility.isReduceMotionEnabled {
            UIView.animate(withDuration: 0.15, delay: 0, options: [.beginFromCurrentState, .curveEaseOut], animations: work) { _ in
                if !self.polishVisible { self.polishButton.isHidden = true }
            }
        } else {
            work()
            polishButton.isHidden = !visible
        }
        setNeedsLayout()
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
        let showCandidate = next == .composing || next == .candidateExpanded || next == .association
        let showEnglish = next == .englishSuggestions
        let showIdle = next == .idle || next == .clipboard || next == .autofill

        let targets: [(UIView, Bool)] = [
            (trackpadLabel, showTrackpad),
            (voiceContainer, showVoice),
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

        if animated && !UIAccessibility.isReduceMotionEnabled {
            for (v, visible) in targets where visible && v.isHidden {
                v.alpha = 0
                v.isHidden = false
            }
            UIView.animate(withDuration: 0.12, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                for (v, visible) in targets {
                    v.alpha = visible ? 1 : 0
                }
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
        setNeedsLayout()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let w = bounds.width
        let h = bounds.height
        guard w > 0, h > 0 else { return }

        let hairline = 1 / max(traitCollection.displayScale, 2)
        bottomHairline.frame = CGRect(x: 6, y: h - hairline, width: max(0, w - 12), height: hairline)

        trackpadLabel.frame = bounds
        candidateBar.frame = bounds
        idleContainer.frame = bounds
        englishContainer.frame = bounds
        voiceContainer.frame = bounds

        // Idle & Clipboard layout
        let padX: CGFloat = 6
        let btnH: CGFloat = min(34, h - 4)
        let btnY = (h - btnH) / 2
        drawerButton.frame = CGRect(x: padX, y: btnY, width: 36, height: btnH)
        statusDot.frame = CGRect(x: drawerButton.bounds.width - 9, y: 5, width: 5, height: 5)

        let voiceW: CGFloat = 38
        voiceButton.frame = CGRect(x: w - padX - voiceW, y: btnY, width: voiceW, height: btnH)
        voiceButton.layer.cornerRadius = btnH / 2

        let polishW: CGFloat = 34
        polishButton.frame = CGRect(x: voiceButton.frame.minX - 6 - polishW, y: btnY, width: polishW, height: btnH)

        // Center capsules (clipboard or autofill) between drawerButton and right controls
        let leftBound = drawerButton.frame.maxX + 8
        let rightBound = (polishVisible ? polishButton.frame.minX : voiceButton.frame.minX) - 8
        if !clipCapsule.isHidden {
            clipCapsule.layout(leftBound: leftBound, rightBound: rightBound, stripHeight: h, hairline: hairline)
        }
        if !autofillCapsule.isHidden {
            autofillCapsule.layout(leftBound: leftBound, rightBound: rightBound, stripHeight: h, hairline: hairline)
        }

        // English suggestions container layout
        let backW: CGFloat = 36
        englishBackButton.frame = CGRect(x: 4, y: 0, width: backW, height: h)
        let divH: CGFloat = h < 40 ? 15 : 18
        englishBackDivider.frame = CGRect(x: backW + 4, y: (h - divH) / 2, width: hairline, height: divH)
        englishSuggestions.frame = CGRect(x: backW + 6, y: 0, width: max(0, w - backW - 6), height: h)

        // Voice bar layout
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
