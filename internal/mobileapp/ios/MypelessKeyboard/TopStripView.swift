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
        case pasteControl(tag: String?)
        case preview(snippet: String)
    }

    var onToggleDrawer: (() -> Void)?
    var onStartVoice: (() -> Void)?
    var onPolish: (() -> Void)?
    var onExitVoice: (() -> Void)?
    var onToggleVoiceHosts: (() -> Void)?
    var onPastePreview: (() -> Void)?
    var onDismissClipboard: (() -> Void)?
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

    // Clipboard capsule container (sits centered inside idleContainer)
    private let clipContainer = UIView()
    private var pasteControl: UIPasteControl?
    private let clipTagLabel = UILabel()
    private let clipPreviewButton = UIButton(type: .system)
    private let clipCloseButton = UIButton(type: .system)
    private var clipDisplay: ClipboardDisplay = .none
    private weak var pasteTarget: UIPasteConfigurationSupporting?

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

        // Clipboard capsule area
        clipContainer.isHidden = true
        clipContainer.backgroundColor = Palette.surface
        clipContainer.layer.cornerRadius = 16
        clipContainer.layer.cornerCurve = .continuous
        clipContainer.layer.borderWidth = 0.5
        clipContainer.layer.borderColor = Palette.border.cgColor
        idleContainer.addSubview(clipContainer)

        clipTagLabel.font = .systemFont(ofSize: 12, weight: .medium)
        clipTagLabel.textColor = Palette.secondary
        clipTagLabel.isUserInteractionEnabled = false
        clipTagLabel.isHidden = true
        clipContainer.addSubview(clipTagLabel)

        clipPreviewButton.tintColor = Palette.primary
        clipPreviewButton.setTitleColor(Palette.primary, for: .normal)
        clipPreviewButton.titleLabel?.font = .systemFont(ofSize: 13, weight: .medium)
        clipPreviewButton.titleLabel?.lineBreakMode = .byTruncatingTail
        clipPreviewButton.contentHorizontalAlignment = .leading
        clipPreviewButton.setImage(UIImage(systemName: "doc.on.clipboard",
                                           withConfiguration: UIImage.SymbolConfiguration(pointSize: 12.5, weight: .medium)),
                                   for: .normal)
        clipPreviewButton.isHidden = true
        clipPreviewButton.addAction(UIAction { [weak self] _ in self?.onPastePreview?() }, for: .touchUpInside)
        clipContainer.addSubview(clipPreviewButton)

        let closeCfg = UIImage.SymbolConfiguration(pointSize: 11, weight: .semibold)
        clipCloseButton.setImage(UIImage(systemName: "xmark", withConfiguration: closeCfg), for: .normal)
        clipCloseButton.tintColor = Palette.secondary
        clipCloseButton.accessibilityLabel = "忽略剪贴板提示"
        clipCloseButton.addAction(UIAction { [weak self] _ in self?.onDismissClipboard?() }, for: .touchUpInside)
        clipContainer.addSubview(clipCloseButton)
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

    func attachPasteTarget(_ target: UIPasteConfigurationSupporting) {
        pasteTarget = target
        ensurePasteControl()
    }

    private func ensurePasteControl() {
        guard pasteControl == nil else {
            pasteControl?.target = pasteTarget
            return
        }
        let cfg = UIPasteControl.Configuration()
        cfg.cornerStyle = .capsule
        cfg.displayMode = .iconAndLabel
        cfg.baseBackgroundColor = Palette.surface
        cfg.baseForegroundColor = Palette.primary
        let control = UIPasteControl(configuration: cfg)
        control.target = pasteTarget
        clipContainer.insertSubview(control, at: 0)
        pasteControl = control
        setNeedsLayout()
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
            clipContainer.isHidden = true
            pasteControl?.isHidden = true
            clipTagLabel.isHidden = true
            clipPreviewButton.isHidden = true
        case .pasteControl(let tag):
            ensurePasteControl()
            clipContainer.isHidden = false
            pasteControl?.isHidden = false
            clipPreviewButton.isHidden = true
            if let tag, !tag.isEmpty {
                clipTagLabel.text = "· " + tag
                clipTagLabel.isHidden = false
            } else {
                clipTagLabel.text = nil
                clipTagLabel.isHidden = true
            }
        case .preview(let snippet):
            clipContainer.isHidden = false
            pasteControl?.isHidden = true
            clipTagLabel.isHidden = true
            clipPreviewButton.isHidden = false
            clipPreviewButton.setTitle(" " + snippet, for: .normal)
            clipPreviewButton.accessibilityLabel = "粘贴：" + snippet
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
        let showIdle = next == .idle || next == .clipboard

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
        clipContainer.isHidden = next != .clipboard || clipDisplay == .none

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

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            clipContainer.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
        }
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

        // Clipboard capsule centered between drawerButton and right edge
        if !clipContainer.isHidden {
            let leftBound = drawerButton.frame.maxX + 8
            let rightBound = (polishVisible ? polishButton.frame.minX : voiceButton.frame.minX) - 8
            let maxW = max(100, rightBound - leftBound)
            let capH: CGFloat = min(32, h - 6)
            let capY = (h - capH) / 2
            let closeW: CGFloat = 26

            var desiredW: CGFloat = min(maxW, 190)
            switch clipDisplay {
            case .pasteControl(let tag):
                let pasteSize = pasteControl?.sizeThatFits(CGSize(width: maxW - closeW, height: capH)) ?? CGSize(width: 96, height: capH)
                let pW = min(max(86, ceil(pasteSize.width) + 4), maxW - closeW - 6)
                let tagW: CGFloat = (tag?.isEmpty == false) ? ceil((("· " + tag!) as NSString).size(withAttributes: [.font: clipTagLabel.font as Any]).width) + 8 : 0
                desiredW = min(maxW, pW + tagW + closeW + 6)
                let capX = leftBound + max(0, (maxW - desiredW) / 2)
                clipContainer.frame = CGRect(x: capX, y: capY, width: desiredW, height: capH)
                clipContainer.layer.cornerRadius = capH / 2
                pasteControl?.frame = CGRect(x: 2, y: 0, width: min(pW, desiredW - closeW - 4), height: capH)
                if tagW > 0 {
                    clipTagLabel.frame = CGRect(x: (pasteControl?.frame.maxX ?? 4) + 2, y: 0, width: max(0, desiredW - (pasteControl?.frame.maxX ?? 4) - closeW - 4), height: capH)
                }
                clipCloseButton.frame = CGRect(x: desiredW - closeW - 2, y: (capH - 24) / 2, width: 24, height: 24)
            case .preview(let snippet):
                let textW = ceil(((" " + snippet) as NSString).size(withAttributes: [.font: clipPreviewButton.titleLabel?.font as Any]).width) + 34
                desiredW = min(maxW, max(120, textW + closeW + 10))
                let capX = leftBound + max(0, (maxW - desiredW) / 2)
                clipContainer.frame = CGRect(x: capX, y: capY, width: desiredW, height: capH)
                clipContainer.layer.cornerRadius = capH / 2
                clipPreviewButton.frame = CGRect(x: 10, y: 0, width: max(40, desiredW - closeW - 14), height: capH)
                clipCloseButton.frame = CGRect(x: desiredW - closeW - 2, y: (capH - 24) / 2, width: 24, height: 24)
            case .none:
                break
            }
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
