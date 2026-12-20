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
        case hint(label: String)
        case preview(snippet: String)
    }

    private final class CapsuleSegmentButton: UIButton {
        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                backgroundColor = isHighlighted ? Palette.pressed : .clear
            }
        }
    }

    var onToggleDrawer: (() -> Void)?
    var onStartVoice: (() -> Void)?
    var onPolish: (() -> Void)?
    var onExitVoice: (() -> Void)?
    var onToggleVoiceHosts: (() -> Void)?
    var onPasteClipboard: (() -> Void)?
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
    private let clipPasteButton = CapsuleSegmentButton(type: .custom)
    private let clipIconView = UIImageView()
    private let clipTitleLabel = UILabel()
    private let clipDivider = UIView()
    private let clipCloseButton = CapsuleSegmentButton(type: .custom)
    private let clipCloseIconView = UIImageView()
    private var clipDisplay: ClipboardDisplay = .none
    private var clipLastCompact: Bool?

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

        // Clipboard capsule area (pure native UIButton capsule, never UIPasteControl)
        clipContainer.isHidden = true
        clipContainer.clipsToBounds = true
        clipContainer.backgroundColor = Palette.surface
        clipContainer.layer.cornerRadius = 16
        clipContainer.layer.cornerCurve = .continuous
        clipContainer.layer.borderWidth = 0.5
        clipContainer.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
        idleContainer.addSubview(clipContainer)

        clipPasteButton.backgroundColor = .clear
        clipPasteButton.accessibilityTraits = .button
        clipPasteButton.addAction(UIAction { [weak self] _ in self?.onPasteClipboard?() }, for: .touchUpInside)
        clipContainer.addSubview(clipPasteButton)

        let clipIconCfg = UIImage.SymbolConfiguration(pointSize: 12.5, weight: .medium)
        clipIconView.image = UIImage(systemName: "doc.on.clipboard", withConfiguration: clipIconCfg)
        clipIconView.tintColor = Palette.secondary
        clipIconView.contentMode = .scaleAspectFit
        clipIconView.isUserInteractionEnabled = false
        clipPasteButton.addSubview(clipIconView)

        clipTitleLabel.font = .systemFont(ofSize: 13, weight: .medium)
        clipTitleLabel.textColor = Palette.primary
        clipTitleLabel.lineBreakMode = .byTruncatingTail
        clipTitleLabel.isUserInteractionEnabled = false
        clipPasteButton.addSubview(clipTitleLabel)

        clipDivider.backgroundColor = Palette.divider
        clipDivider.isUserInteractionEnabled = false
        clipContainer.addSubview(clipDivider)

        clipCloseButton.backgroundColor = .clear
        clipCloseButton.accessibilityLabel = "忽略剪贴板提示"
        clipCloseButton.accessibilityTraits = .button
        clipCloseButton.addAction(UIAction { [weak self] _ in self?.onDismissClipboard?() }, for: .touchUpInside)
        clipContainer.addSubview(clipCloseButton)

        let closeCfg = UIImage.SymbolConfiguration(pointSize: 10.5, weight: .semibold)
        clipCloseIconView.image = UIImage(systemName: "xmark", withConfiguration: closeCfg)
        clipCloseIconView.tintColor = Palette.secondary
        clipCloseIconView.contentMode = .center
        clipCloseIconView.isUserInteractionEnabled = false
        clipCloseButton.addSubview(clipCloseIconView)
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
            clipTitleLabel.text = nil
            clipPasteButton.accessibilityLabel = nil
            clipContainer.isHidden = true
        case .hint(let label):
            clipTitleLabel.text = label
            clipPasteButton.accessibilityLabel = label
            clipContainer.isHidden = mode != .clipboard
        case .preview(let snippet):
            clipTitleLabel.text = "粘贴“\(snippet)”"
            clipPasteButton.accessibilityLabel = "粘贴：" + snippet
            clipContainer.isHidden = mode != .clipboard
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

        // Clipboard capsule centered between drawerButton and right controls
        if !clipContainer.isHidden {
            let leftBound = drawerButton.frame.maxX + 8
            let rightBound = (polishVisible ? polishButton.frame.minX : voiceButton.frame.minX) - 8
            let maxW = max(0, rightBound - leftBound)
            if maxW < 84 || clipDisplay == .none {
                clipContainer.frame = .zero
            } else {
                let compact = h < 40
                if clipLastCompact != compact {
                    clipLastCompact = compact
                    clipTitleLabel.font = .systemFont(ofSize: compact ? 12 : 13, weight: .medium)
                    let iconCfg = UIImage.SymbolConfiguration(pointSize: compact ? 11.5 : 12.5, weight: .medium)
                    clipIconView.image = UIImage(systemName: "doc.on.clipboard", withConfiguration: iconCfg)
                    let closeCfg = UIImage.SymbolConfiguration(pointSize: compact ? 10 : 10.5, weight: .semibold)
                    clipCloseIconView.image = UIImage(systemName: "xmark", withConfiguration: closeCfg)
                }

                let capH: CGFloat = min(32, h - 6)
                let capY = (h - capH) / 2
                let closeW: CGFloat = compact ? 28 : 30
                let leadPad: CGFloat = compact ? 10 : 11
                let iconSize: CGFloat = compact ? 13 : 14
                let iconGap: CGFloat = 5
                let trailPad: CGFloat = compact ? 8 : 9

                let titleText = clipTitleLabel.text ?? ""
                let textW = ceil((titleText as NSString).size(withAttributes: [.font: clipTitleLabel.font as Any]).width)
                let naturalW = leadPad + iconSize + iconGap + textW + trailPad + hairline + closeW
                let desiredW = min(maxW, max(min(maxW, 104), naturalW))
                let capX = leftBound + max(0, (maxW - desiredW) / 2)

                clipContainer.frame = CGRect(x: capX, y: capY, width: desiredW, height: capH)
                clipContainer.layer.cornerRadius = capH / 2

                let pasteW = max(0, desiredW - closeW - hairline)
                clipPasteButton.frame = CGRect(x: 0, y: 0, width: pasteW, height: capH)
                clipIconView.frame = CGRect(x: leadPad, y: (capH - iconSize) / 2, width: iconSize, height: iconSize)
                let labelX = leadPad + iconSize + iconGap
                clipTitleLabel.frame = CGRect(x: labelX, y: 0, width: max(0, pasteW - labelX - trailPad), height: capH)

                let divH = max(8, capH - 14)
                clipDivider.frame = CGRect(x: pasteW, y: (capH - divH) / 2, width: hairline, height: divH)
                clipCloseButton.frame = CGRect(x: pasteW + hairline, y: 0, width: closeW, height: capH)
                clipCloseIconView.frame = CGRect(x: -1, y: 0, width: closeW, height: capH)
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
