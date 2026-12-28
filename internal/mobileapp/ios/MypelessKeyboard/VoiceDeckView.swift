import UIKit

// MARK: - 21-Bar Liquid Audio Spectrum Visualizer

final class LiquidSpectrumView: UIView {
    enum VisualMode: Equatable {
        case idle
        case recording
        case processing
    }

    static let barCount = 21

    private final class DisplayLinkProxy: NSObject {
        weak var owner: LiquidSpectrumView?
        init(_ owner: LiquidSpectrumView) { self.owner = owner }
        @objc func step(_ link: CADisplayLink) {
            owner?.tick(link)
        }
    }

    private let gradientLayer = CAGradientLayer()
    private let barsMaskLayer = CAShapeLayer()
    private var displayLink: CADisplayLink?
    private var displayLinkProxy: DisplayLinkProxy?

    private var mode: VisualMode = .idle
    private var phase: CGFloat = 0
    private var smoothedRMS: CGFloat = 0
    private var targetRMS: CGFloat = 0
    private var barHeights: [CGFloat] = Array(repeating: 0.14, count: LiquidSpectrumView.barCount)
    private var lastFrameTimestamp: CFTimeInterval = 0
    private var lastPaletteKey = ""

    private static let envelope: [CGFloat] = {
        let mid = CGFloat(barCount - 1) / 2.0
        return (0..<barCount).map { i in
            let norm = (CGFloat(i) - mid) / max(1, mid)
            // Center-symmetric bell curve with gentle outer shoulders
            return CGFloat(exp(-Double(norm * norm) * 2.15))
        }
    }()

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        backgroundColor = .clear
        isOpaque = false

        gradientLayer.startPoint = CGPoint(x: 0, y: 0.5)
        gradientLayer.endPoint = CGPoint(x: 1, y: 0.5)
        gradientLayer.mask = barsMaskLayer
        layer.addSublayer(gradientLayer)
        applyGradientColors(force: true)
    }

    required init?(coder: NSCoder) { fatalError() }

    deinit {
        stopDisplayLink()
    }

    override var isHidden: Bool {
        didSet {
            syncDisplayLink()
        }
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        syncDisplayLink()
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            applyGradientColors(force: true)
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        gradientLayer.frame = bounds
        barsMaskLayer.frame = bounds
        CATransaction.commit()
        rebuildBarsPath()
    }

    func setMode(_ next: VisualMode) {
        let changed = mode != next
        mode = next
        if next != .recording {
            targetRMS = 0
        }
        applyGradientColors(force: changed)
        syncDisplayLink()
        if UIAccessibility.isReduceMotionEnabled || displayLink == nil {
            updateStaticBars()
            rebuildBarsPath()
        }
    }

    func feedRMS(_ rms: Double) {
        guard rms.isFinite else { return }
        // Perceptual curve boosts soft speech while keeping loud peaks velvety
        let linear = max(0.0, min(1.0, rms * 8.5))
        let curved = CGFloat(pow(linear, 0.72))
        targetRMS = max(targetRMS * 0.45, curved)
        if UIAccessibility.isReduceMotionEnabled {
            smoothedRMS = smoothedRMS * 0.55 + targetRMS * 0.45
            updateStaticBars()
            rebuildBarsPath()
        }
    }

    func resetLevels() {
        targetRMS = 0
        smoothedRMS = 0
        for i in 0..<Self.barCount {
            barHeights[i] = 0.14
        }
        rebuildBarsPath()
    }

    private func syncDisplayLink() {
        let shouldRun = window != nil && !isHidden && !UIAccessibility.isReduceMotionEnabled
        if shouldRun {
            guard displayLink == nil else { return }
            let proxy = DisplayLinkProxy(self)
            let link = CADisplayLink(target: proxy, selector: #selector(DisplayLinkProxy.step(_:)))
            if #available(iOS 15.0, *) {
                link.preferredFrameRateRange = CAFrameRateRange(minimum: 24, maximum: 60, preferred: 45)
            }
            link.add(to: .main, forMode: .common)
            displayLinkProxy = proxy
            displayLink = link
            lastFrameTimestamp = 0
        } else {
            stopDisplayLink()
            updateStaticBars()
            rebuildBarsPath()
        }
    }

    private func stopDisplayLink() {
        displayLink?.invalidate()
        displayLink = nil
        displayLinkProxy = nil
        lastFrameTimestamp = 0
    }

    private func applyGradientColors(force: Bool) {
        let dark = traitCollection.userInterfaceStyle == .dark
        let key = "\(mode)-\(dark ? "d" : "l")"
        guard force || key != lastPaletteKey else { return }
        lastPaletteKey = key

        let colors: [CGColor]
        switch mode {
        case .idle:
            if dark {
                colors = [
                    Palette.rgb(0x2dd4bf, alpha: 0.46).cgColor,
                    Palette.rgb(0x34d399, alpha: 0.86).cgColor,
                    Palette.rgb(0x5eead4, alpha: 0.96).cgColor,
                    Palette.rgb(0x34d399, alpha: 0.86).cgColor,
                    Palette.rgb(0x2dd4bf, alpha: 0.46).cgColor
                ]
            } else {
                colors = [
                    Palette.rgb(0x0d9488, alpha: 0.40).cgColor,
                    Palette.rgb(0x10b981, alpha: 0.82).cgColor,
                    Palette.rgb(0x14b8a6, alpha: 0.92).cgColor,
                    Palette.rgb(0x10b981, alpha: 0.82).cgColor,
                    Palette.rgb(0x0d9488, alpha: 0.40).cgColor
                ]
            }
        case .recording:
            colors = [
                Palette.rgb(0xfb7185, alpha: 0.82).cgColor,
                Palette.rgb(0xf43f5e, alpha: 0.96).cgColor,
                Palette.rgb(0xfb923c, alpha: 1.0).cgColor,
                Palette.rgb(0xf43f5e, alpha: 0.96).cgColor,
                Palette.rgb(0xfb7185, alpha: 0.82).cgColor
            ]
        case .processing:
            if dark {
                colors = [
                    Palette.rgb(0x6366f1, alpha: 0.65).cgColor,
                    Palette.rgb(0x818cf8, alpha: 0.95).cgColor,
                    Palette.rgb(0x38bdf8, alpha: 1.0).cgColor,
                    Palette.rgb(0x818cf8, alpha: 0.95).cgColor,
                    Palette.rgb(0x6366f1, alpha: 0.65).cgColor
                ]
            } else {
                colors = [
                    Palette.rgb(0x4f46e5, alpha: 0.62).cgColor,
                    Palette.rgb(0x6366f1, alpha: 0.94).cgColor,
                    Palette.rgb(0x0284c7, alpha: 0.96).cgColor,
                    Palette.rgb(0x6366f1, alpha: 0.94).cgColor,
                    Palette.rgb(0x4f46e5, alpha: 0.62).cgColor
                ]
            }
        }
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        gradientLayer.colors = colors
        gradientLayer.locations = [0.0, 0.25, 0.5, 0.75, 1.0]
        CATransaction.commit()
    }

    private func tick(_ link: CADisplayLink) {
        let dt: CGFloat
        if lastFrameTimestamp > 0 {
            dt = CGFloat(min(0.05, max(0.004, link.timestamp - lastFrameTimestamp)))
        } else {
            dt = 1.0 / 60.0
        }
        lastFrameTimestamp = link.timestamp

        switch mode {
        case .idle:
            phase += dt * 1.85
            smoothedRMS *= 0.85
        case .recording:
            phase += dt * 5.8
            let alpha: CGFloat = targetRMS > smoothedRMS ? 0.44 : 0.16
            smoothedRMS += (targetRMS - smoothedRMS) * alpha
            targetRMS *= 0.88
        case .processing:
            phase += dt * 4.4
            smoothedRMS *= 0.85
        }

        let mid = CGFloat(Self.barCount - 1) / 2.0
        for i in 0..<Self.barCount {
            let env = Self.envelope[i]
            let dist = abs(CGFloat(i) - mid)
            let desired: CGFloat
            switch mode {
            case .idle:
                let wave = 0.5 + 0.5 * sin(phase - dist * 0.42)
                desired = 0.11 + env * (0.11 + 0.14 * wave)
            case .recording:
                let energy = max(0.12, min(1.0, smoothedRMS))
                let rippleA = 0.5 + 0.5 * sin(phase * 1.15 - dist * 0.68)
                let rippleB = 0.5 + 0.5 * cos(phase * 1.75 + dist * 0.46)
                let modulation = 0.58 + 0.28 * rippleA + 0.14 * rippleB
                let baseFloor: CGFloat = 0.12 + 0.08 * env
                desired = min(1.0, baseFloor + env * energy * 0.88 * modulation)
            case .processing:
                let shimmer = 0.5 + 0.5 * sin(phase - CGFloat(i) * 0.45)
                let harmonic = 0.5 + 0.5 * cos(phase * 0.7 + dist * 0.35)
                desired = 0.14 + (0.20 + 0.48 * shimmer * (0.55 + 0.45 * env)) * (0.72 + 0.28 * harmonic)
            }
            let rate: CGFloat = desired > barHeights[i] ? 0.42 : 0.22
            barHeights[i] += (desired - barHeights[i]) * rate
        }
        rebuildBarsPath()
    }

    private func updateStaticBars() {
        for i in 0..<Self.barCount {
            let env = Self.envelope[i]
            switch mode {
            case .idle:
                barHeights[i] = 0.14 + env * 0.18
            case .recording:
                let energy = max(0.22, min(1.0, smoothedRMS))
                barHeights[i] = min(1.0, 0.14 + env * energy * 0.84)
            case .processing:
                barHeights[i] = 0.20 + env * 0.42
            }
        }
    }

    private func rebuildBarsPath() {
        let w = bounds.width
        let h = bounds.height
        guard w > 8, h > 6 else { return }

        let count = Self.barCount
        let maxSpan = min(w, 246)
        let pitch = maxSpan / CGFloat(count)
        let barW = min(4.2, max(2.2, pitch * 0.44))
        let totalW = CGFloat(count - 1) * pitch + barW
        let startX = (w - totalW) / 2.0
        let maxBarH = max(6, h - 2)
        let minBarH = max(barW, min(5.0, maxBarH * 0.18))

        let path = CGMutablePath()
        for i in 0..<count {
            let ratio = max(0, min(1, barHeights[i]))
            let bh = minBarH + (maxBarH - minBarH) * ratio
            let x = startX + CGFloat(i) * pitch
            let y = (h - bh) / 2.0
            let rect = CGRect(x: x, y: y, width: barW, height: bh)
            path.addRoundedRect(in: rect, cornerWidth: barW / 2.0, cornerHeight: barW / 2.0)
        }
        barsMaskLayer.path = path
    }
}

// MARK: - Voice Deck View (Dashboard Card + 21-Bar Stage + Telemetry Bar + Thumb Dock)

final class VoiceDeckView: UIView {
    enum DeckPhase: Equatable {
        case idle
        case opening
        case recording
        case transcribing
        case polishing
        case recovery
    }

    enum RecoveryTone: Equatable {
        case placeholder
        case live
        case preview
        case final
        case feedback
    }

    struct State: Equatable {
        var phase: DeckPhase = .idle
        var stageMode: VoiceDeckStageMode = .spectrum
        var hasFullAccess: Bool = false
        var hasHosts: Bool = false
        var hostCount: Int = 0
        var hostName: String? = nil
        var isConnected: Bool = false
        var isDiscovering: Bool = false
        var isLocalRoute: Bool = false
        var isHostProxy: Bool = false
        var latencyMs: Int = 0
        var telemetry: VoiceDeckRouteTelemetry = VoiceDeckRouteTelemetry()
        var hostVoiceArmed: Bool = false
        var sharedMicActive: Bool = false
        var showBgMicGuide: Bool = false
        var elapsedSeconds: Int = 0
        var stageStatusText: String = "就绪 · 轻点下方开始说话"
        var stageStatusIsWarning: Bool = false
        var stageStatusSparkAccent: Bool = false
        var showSkipPolish: Bool = false
        var recoveryHeader: String? = nil
        var transcriptText: String = ""
        var transcriptTone: RecoveryTone = .placeholder
        var needsGuideAction: Bool = false
        var guideSymbolName: String = "waveform.circle.fill"
        var guideTitle: String = "激活后台语音"
        var guideAccessibilityLabel: String = "激活后台语音"
        var guideIsMint: Bool = true
        var interruptedReadyToSend: Bool = false
        var canInsertPending: Bool = true
        var returnKeyDisplay: InputFieldProfile.ReturnKeyDisplay = .init(title: "换行", isAction: false)
        var attention: Bool = false
    }

    // Prevents the keyboard extension preview from stealing first responder from the host field.
    private final class DeckTranscriptView: UITextView {
        override var canBecomeFirstResponder: Bool { false }
        @discardableResult override func becomeFirstResponder() -> Bool { false }
    }

    private class DeckButton: UIButton {
        var normalFill: UIColor = Palette.surface {
            didSet { if !isHighlighted { backgroundColor = normalFill } }
        }
        var pressedFill: UIColor = Palette.pressed
        var borderTone: UIColor = Palette.border {
            didSet { updateBorderColor() }
        }
        var customRadius: CGFloat = 14 {
            didSet { if oldValue != customRadius { setNeedsLayout() } }
        }
        var usesSpringScale = true
        var hitOutset: UIEdgeInsets = .zero

        override init(frame: CGRect) {
            super.init(frame: frame)
            layer.cornerCurve = .continuous
            layer.borderWidth = 0.5
            backgroundColor = normalFill
            updateBorderColor()
        }

        required init?(coder: NSCoder) { fatalError() }

        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                backgroundColor = isHighlighted ? pressedFill : normalFill
                guard usesSpringScale, !UIAccessibility.isReduceMotionEnabled else {
                    transform = .identity
                    return
                }
                UIView.animate(
                    withDuration: isHighlighted ? 0.09 : 0.22,
                    delay: 0,
                    usingSpringWithDamping: 0.76,
                    initialSpringVelocity: 0,
                    options: [.beginFromCurrentState, .allowUserInteraction]
                ) {
                    self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.96, y: 0.96) : .identity
                }
            }
        }

        override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
            if hitOutset == .zero { return super.point(inside: point, with: event) }
            return bounds.inset(by: hitOutset).contains(point)
        }

        override func layoutSubviews() {
            super.layoutSubviews()
            let r = min(customRadius, min(bounds.width / 2, bounds.height / 2))
            if layer.cornerRadius != r {
                layer.cornerRadius = r
            }
        }

        override func traitCollectionDidChange(_ previous: UITraitCollection?) {
            super.traitCollectionDidChange(previous)
            if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
                updateBorderColor()
            }
        }

        private func updateBorderColor() {
            layer.borderColor = borderTone.resolvedColor(with: traitCollection).cgColor
        }
    }

    private final class GradientMainButton: DeckButton {
        override class var layerClass: AnyClass { CAGradientLayer.self }
        var gradientLayer: CAGradientLayer { layer as! CAGradientLayer }

        override init(frame: CGRect) {
            super.init(frame: frame)
            layer.borderWidth = 0
            gradientLayer.startPoint = CGPoint(x: 0.15, y: 0)
            gradientLayer.endPoint = CGPoint(x: 0.85, y: 1)
            layer.shadowOffset = CGSize(width: 0, height: 3)
            layer.shadowRadius = 10
        }

        required init?(coder: NSCoder) { fatalError() }

        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                alpha = isHighlighted ? 0.88 : (isEnabled ? 1.0 : 0.55)
                guard !UIAccessibility.isReduceMotionEnabled else { transform = .identity; return }
                UIView.animate(
                    withDuration: isHighlighted ? 0.09 : 0.22,
                    delay: 0,
                    usingSpringWithDamping: 0.76,
                    initialSpringVelocity: 0,
                    options: [.beginFromCurrentState, .allowUserInteraction]
                ) {
                    self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.965, y: 0.965) : .identity
                }
            }
        }
    }

    // MARK: - Callbacks

    var onTapHostPill: (() -> Void)?
    var onTapBackgroundMic: (() -> Void)?
    var onAcceptBgMicGuide: (() -> Void)?
    var onDismissBgMicGuide: (() -> Void)?
    var onPrimaryAction: (() -> Void)?
    var onOpenGuide: (() -> Void)?
    var onBackToKeyboard: (() -> Void)?
    var onCancel: (() -> Void)?
    var onRedo: (() -> Void)?
    var onReturnKey: (() -> Void)?
    var onCopyPending: (() -> Void)?
    var onInsertPending: (() -> Void)?
    var onSkipPolish: (() -> Void)?

    // MARK: - Subviews

    private let dashboardCard = UIView()

    // Row 1: Host Pill + Background Mic Pill
    private let hostPillButton = DeckButton(type: .custom)
    private let hostIconView = UIImageView()
    private let hostTitleLabel = UILabel()
    private let hostDotView = UIView()
    private let hostChevronView = UIImageView()

    private let bgMicButton = DeckButton(type: .custom)
    private let bgMicDotView = UIView()
    private let bgMicLabel = UILabel()

    // Conditional Row: First-Time Background Mic Coachmark
    private let coachmarkView = UIView()
    private let coachmarkLabel = UILabel()
    private let coachmarkEnableButton = DeckButton(type: .custom)
    private let coachmarkCloseButton = UIButton(type: .system)

    // Unified Center Stage (switches smoothly between .spectrum / .liveCaption / .recovery)
    private let stageContainer = UIView()
    private let spectrumView = LiquidSpectrumView()
    private let timerPillView = UIView()
    private let timerLabel = UILabel()
    private let stageStatusLabel = UILabel()
    private let recoveryHeaderLabel = UILabel()
    private let preview = DeckTranscriptView()

    // Card Footer: Desktop-Capsule Sync Telemetry Bar
    private let footerDivider = UIView()
    private let footerRow = UIView()
    private let sttPillView = UIView()
    private let sttIconView = UIImageView()
    private let sttLabel = UILabel()
    private let aiPillView = UIView()
    private let aiLabel = UILabel()
    private let footerSkipPolishButton = DeckButton(type: .custom)

    // Lower Dock Bar (Thumb Zone)
    private let dockBar = UIView()
    private let leftDockButton = DeckButton(type: .custom)
    private let copyDockButton = DeckButton(type: .custom)
    private let mainDockButton = GradientMainButton(type: .custom)
    private let mainSpinner = UIActivityIndicatorView(style: .medium)
    private let rightDockButton = DeckButton(type: .custom)

    // State caches
    private var state = State()
    private var lastRecoverySignature = ""
    private var previewNeedsBottom = false
    private var lastPreviewWidth: CGFloat = 0
    private var lastGlyphKey = ""

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        setupDashboardCard()
        setupDockBar()
        apply(State())
    }

    required init?(coder: NSCoder) { fatalError() }

    // MARK: - Setup

    private func setupDashboardCard() {
        dashboardCard.backgroundColor = Palette.cardSurface
        dashboardCard.layer.cornerRadius = 16
        dashboardCard.layer.cornerCurve = .continuous
        dashboardCard.layer.borderWidth = 0.5
        dashboardCard.clipsToBounds = true
        addSubview(dashboardCard)

        // Row 1 - Left: Clickable Host Capsule
        hostPillButton.customRadius = 11
        hostPillButton.normalFill = Palette.slateBadge
        hostPillButton.pressedFill = Palette.pressed
        hostPillButton.borderTone = Palette.border
        hostPillButton.hitOutset = UIEdgeInsets(top: -4, left: -4, bottom: -4, right: -4)
        hostPillButton.accessibilityLabel = "当前算力电脑，轻点切换"
        hostPillButton.addAction(UIAction { [weak self] _ in self?.onTapHostPill?() }, for: .touchUpInside)
        dashboardCard.addSubview(hostPillButton)

        hostIconView.contentMode = .scaleAspectFit
        hostIconView.isUserInteractionEnabled = false
        hostPillButton.addSubview(hostIconView)

        hostTitleLabel.font = .systemFont(ofSize: 12, weight: .semibold)
        hostTitleLabel.textColor = Palette.primary
        hostTitleLabel.lineBreakMode = .byTruncatingTail
        hostTitleLabel.isUserInteractionEnabled = false
        hostPillButton.addSubview(hostTitleLabel)

        hostDotView.isUserInteractionEnabled = false
        hostDotView.layer.cornerRadius = 3
        hostPillButton.addSubview(hostDotView)

        hostChevronView.contentMode = .scaleAspectFit
        hostChevronView.isUserInteractionEnabled = false
        hostPillButton.addSubview(hostChevronView)

        // Row 1 - Right: Background Mic Capsule (⚡ 后台麦 / ● 后台麦就绪)
        bgMicButton.customRadius = 12
        bgMicButton.hitOutset = UIEdgeInsets(top: -5, left: -5, bottom: -5, right: -5)
        bgMicButton.accessibilityLabel = "开启后台极速麦克风"
        bgMicButton.addAction(UIAction { [weak self] _ in self?.onTapBackgroundMic?() }, for: .touchUpInside)
        dashboardCard.addSubview(bgMicButton)

        bgMicDotView.isUserInteractionEnabled = false
        bgMicDotView.layer.cornerRadius = 3
        bgMicButton.addSubview(bgMicDotView)

        bgMicLabel.font = .systemFont(ofSize: 11.5, weight: .semibold)
        bgMicLabel.lineBreakMode = .byClipping
        bgMicLabel.isUserInteractionEnabled = false
        bgMicButton.addSubview(bgMicLabel)

        // Conditional Row: First-Time Coachmark
        coachmarkView.backgroundColor = Palette.indigoSoft
        coachmarkView.layer.cornerRadius = 10
        coachmarkView.layer.cornerCurve = .continuous
        coachmarkView.layer.borderWidth = 0.5
        coachmarkView.isHidden = true
        dashboardCard.addSubview(coachmarkView)

        coachmarkLabel.text = "点右上「后台麦」会拉起主 App 激活后台麦，再点左上角返回即可秒开语音"
        coachmarkLabel.font = .systemFont(ofSize: 11.5, weight: .medium)
        coachmarkLabel.textColor = Palette.primary
        coachmarkLabel.numberOfLines = 2
        coachmarkLabel.lineBreakMode = .byTruncatingTail
        coachmarkLabel.adjustsFontSizeToFitWidth = true
        coachmarkLabel.minimumScaleFactor = 0.86
        coachmarkView.addSubview(coachmarkLabel)

        coachmarkEnableButton.customRadius = 8
        coachmarkEnableButton.normalFill = Palette.indigoAccent
        coachmarkEnableButton.pressedFill = Palette.indigoIcon
        coachmarkEnableButton.borderTone = .clear
        coachmarkEnableButton.setTitle("开启", for: .normal)
        coachmarkEnableButton.setTitleColor(.white, for: .normal)
        coachmarkEnableButton.titleLabel?.font = .systemFont(ofSize: 11.5, weight: .semibold)
        coachmarkEnableButton.accessibilityLabel = "开启后台极速麦克风"
        coachmarkEnableButton.hitOutset = UIEdgeInsets(top: -4, left: -4, bottom: -4, right: -2)
        coachmarkEnableButton.addAction(UIAction { [weak self] _ in self?.onAcceptBgMicGuide?() }, for: .touchUpInside)
        coachmarkView.addSubview(coachmarkEnableButton)

        let closeCfg = UIImage.SymbolConfiguration(pointSize: 10.5, weight: .semibold)
        coachmarkCloseButton.setImage(UIImage(systemName: "xmark", withConfiguration: closeCfg), for: .normal)
        coachmarkCloseButton.tintColor = Palette.secondary
        coachmarkCloseButton.accessibilityLabel = "关闭提示"
        coachmarkCloseButton.addAction(UIAction { [weak self] _ in self?.onDismissBgMicGuide?() }, for: .touchUpInside)
        coachmarkView.addSubview(coachmarkCloseButton)

        // Unified Center Stage: full 21-bar spectrum -> compact live ribbon + scrolling subtitle -> recovery
        stageContainer.backgroundColor = .clear
        dashboardCard.addSubview(stageContainer)

        stageContainer.addSubview(spectrumView)

        timerPillView.backgroundColor = Palette.coral.withAlphaComponent(0.16)
        timerPillView.layer.cornerRadius = 7
        timerPillView.layer.cornerCurve = .continuous
        timerPillView.isHidden = true
        stageContainer.addSubview(timerPillView)

        timerLabel.font = .monospacedDigitSystemFont(ofSize: 12, weight: .bold)
        timerLabel.textColor = Palette.adaptive(0xe11d48, 0xfb7185)
        timerLabel.textAlignment = .center
        timerPillView.addSubview(timerLabel)

        stageStatusLabel.font = .systemFont(ofSize: 12.5, weight: .medium)
        stageStatusLabel.textColor = Palette.secondary
        stageStatusLabel.textAlignment = .center
        stageStatusLabel.lineBreakMode = .byTruncatingTail
        stageContainer.addSubview(stageStatusLabel)

        recoveryHeaderLabel.font = .systemFont(ofSize: 11.5, weight: .semibold)
        recoveryHeaderLabel.textColor = Palette.mintIcon
        recoveryHeaderLabel.lineBreakMode = .byTruncatingTail
        recoveryHeaderLabel.isHidden = true
        stageContainer.addSubview(recoveryHeaderLabel)

        preview.isEditable = false
        preview.isSelectable = false
        preview.backgroundColor = .clear
        preview.textContainerInset = UIEdgeInsets(top: 3, left: 4, bottom: 4, right: 4)
        preview.textContainer.lineFragmentPadding = 0
        preview.textContainer.widthTracksTextView = true
        preview.scrollsToTop = false
        preview.disableKeyboardScrollEdgeEffects()
        preview.font = .systemFont(ofSize: 15, weight: .regular)
        preview.textColor = Palette.primary
        preview.tintColor = Palette.indigo
        preview.alwaysBounceVertical = true
        preview.showsVerticalScrollIndicator = true
        preview.indicatorStyle = .default
        preview.keyboardDismissMode = .none
        preview.dataDetectorTypes = []
        preview.isScrollEnabled = true
        preview.isHidden = true
        preview.accessibilityLabel = "语音输入内容"
        stageContainer.addSubview(preview)

        // Footer Telemetry Bar (STT model pill + AI & session HUD pill + skip polish button)
        footerDivider.backgroundColor = Palette.divider
        footerDivider.isUserInteractionEnabled = false
        dashboardCard.addSubview(footerDivider)

        footerRow.backgroundColor = .clear
        dashboardCard.addSubview(footerRow)

        sttPillView.backgroundColor = Palette.slateBadge
        sttPillView.layer.cornerRadius = 8
        sttPillView.layer.cornerCurve = .continuous
        sttPillView.layer.borderWidth = 0.5
        footerRow.addSubview(sttPillView)

        sttIconView.contentMode = .scaleAspectFit
        sttIconView.isUserInteractionEnabled = false
        sttPillView.addSubview(sttIconView)

        sttLabel.font = .systemFont(ofSize: 11, weight: .medium)
        sttLabel.textColor = Palette.secondary
        sttLabel.lineBreakMode = .byTruncatingTail
        sttLabel.isUserInteractionEnabled = false
        sttPillView.addSubview(sttLabel)

        aiPillView.backgroundColor = Palette.slateBadge
        aiPillView.layer.cornerRadius = 8
        aiPillView.layer.cornerCurve = .continuous
        aiPillView.layer.borderWidth = 0.5
        footerRow.addSubview(aiPillView)

        aiLabel.font = .monospacedDigitSystemFont(ofSize: 11, weight: .medium)
        aiLabel.textColor = Palette.secondary
        aiLabel.lineBreakMode = .byTruncatingTail
        aiLabel.isUserInteractionEnabled = false
        aiPillView.addSubview(aiLabel)

        footerSkipPolishButton.customRadius = 8
        footerSkipPolishButton.normalFill = Palette.indigoAccent
        footerSkipPolishButton.pressedFill = Palette.indigoIcon
        footerSkipPolishButton.borderTone = .clear
        footerSkipPolishButton.setTitle("跳过润色", for: .normal)
        footerSkipPolishButton.setTitleColor(.white, for: .normal)
        footerSkipPolishButton.titleLabel?.font = .systemFont(ofSize: 11, weight: .semibold)
        footerSkipPolishButton.accessibilityLabel = "跳过润色，立即使用识别原稿"
        footerSkipPolishButton.hitOutset = UIEdgeInsets(top: -5, left: -4, bottom: -5, right: -4)
        footerSkipPolishButton.isHidden = true
        footerSkipPolishButton.addAction(UIAction { [weak self] _ in self?.onSkipPolish?() }, for: .touchUpInside)
        footerRow.addSubview(footerSkipPolishButton)
    }

    private func setupDockBar() {
        dockBar.backgroundColor = .clear
        addSubview(dockBar)

        leftDockButton.customRadius = 15
        leftDockButton.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        leftDockButton.titleLabel?.lineBreakMode = .byClipping
        leftDockButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            if self.state.phase == .idle && !self.state.needsGuideAction && self.state.recoveryHeader == nil {
                self.onBackToKeyboard?()
            } else {
                self.onCancel?()
            }
        }, for: .touchUpInside)
        dockBar.addSubview(leftDockButton)

        copyDockButton.customRadius = 15
        let copyCfg = UIImage.SymbolConfiguration(pointSize: 13.5, weight: .semibold)
        copyDockButton.setImage(UIImage(systemName: "doc.on.doc", withConfiguration: copyCfg), for: .normal)
        copyDockButton.setTitle(" 复制", for: .normal)
        copyDockButton.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        copyDockButton.setTitleColor(Palette.primary, for: .normal)
        copyDockButton.tintColor = Palette.primary
        copyDockButton.normalFill = Palette.surface
        copyDockButton.pressedFill = Palette.pressed
        copyDockButton.accessibilityLabel = "复制识别内容"
        copyDockButton.isHidden = true
        copyDockButton.addAction(UIAction { [weak self] _ in self?.onCopyPending?() }, for: .touchUpInside)
        dockBar.addSubview(copyDockButton)

        mainDockButton.customRadius = 15
        mainDockButton.titleLabel?.font = .systemFont(ofSize: 15.5, weight: .semibold)
        mainDockButton.setTitleColor(.white, for: .normal)
        mainDockButton.tintColor = .white
        mainDockButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            if self.state.phase == .recovery {
                self.onInsertPending?()
            } else if self.state.needsGuideAction {
                self.onOpenGuide?()
            } else {
                self.onPrimaryAction?()
            }
        }, for: .touchUpInside)
        dockBar.addSubview(mainDockButton)

        mainSpinner.color = .white
        mainSpinner.isUserInteractionEnabled = false
        mainSpinner.hidesWhenStopped = true
        mainDockButton.addSubview(mainSpinner)

        rightDockButton.customRadius = 15
        rightDockButton.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        rightDockButton.titleLabel?.lineBreakMode = .byClipping
        rightDockButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            if self.state.phase == .recording {
                self.onRedo?()
            } else if self.state.phase == .idle {
                self.onReturnKey?()
            }
        }, for: .touchUpInside)
        dockBar.addSubview(rightDockButton)
    }

    // MARK: - Public API

    func feedRMS(_ rms: Double) {
        spectrumView.feedRMS(rms)
    }

    func updateRecordingTimer(elapsedSeconds: Int) {
        guard state.phase == .recording else { return }
        if state.elapsedSeconds != elapsedSeconds {
            state.elapsedSeconds = elapsedSeconds
            timerLabel.text = String(format: "%02d:%02d", max(0, elapsedSeconds) / 60, max(0, elapsedSeconds) % 60)
            setNeedsLayout()
        }
    }

    func apply(_ next: State) {
        let prevMode = state.stageMode
        state = next
        updateVisuals()
        setNeedsLayout()
        if prevMode != next.stageMode,
           (prevMode == .spectrum && next.stageMode == .liveCaption) || (prevMode == .liveCaption && next.stageMode == .spectrum),
           window != nil, !UIAccessibility.isReduceMotionEnabled {
            UIView.animate(withDuration: 0.20, delay: 0, options: [.beginFromCurrentState, .curveEaseOut]) {
                self.layoutIfNeeded()
            }
        }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            preview.indicatorStyle = traitCollection.userInterfaceStyle == .dark ? .white : .black
            lastRecoverySignature = ""
            lastGlyphKey = ""
            updateVisuals()
            setNeedsLayout()
        }
    }

    // MARK: - Visual State Application

    private func updateVisuals() {
        let dark = traitCollection.userInterfaceStyle == .dark

        // 1. Card border & elevation
        let cardAccent: UIColor
        switch state.phase {
        case .idle:
            cardAccent = state.attention ? Palette.amber : Palette.border
        case .opening, .transcribing, .polishing:
            cardAccent = Palette.indigo
        case .recording:
            cardAccent = Palette.coral
        case .recovery:
            cardAccent = Palette.mint
        }
        let highlightedBorder = state.phase != .idle || state.attention
        dashboardCard.layer.borderWidth = highlightedBorder ? 1.0 : 0.5
        dashboardCard.layer.borderColor = (highlightedBorder ? cardAccent.withAlphaComponent(0.55) : Palette.cardBorder)
            .resolvedColor(with: traitCollection).cgColor
        dashboardCard.layer.shadowColor = Palette.rgb(0x0f172a).cgColor
        dashboardCard.layer.shadowOpacity = dark ? 0 : 0.04
        dashboardCard.layer.shadowOffset = CGSize(width: 0, height: 2)
        dashboardCard.layer.shadowRadius = 5

        // 2. Host pill appearance
        let dotColor: UIColor
        if !state.hasFullAccess || !state.hasHosts {
            dotColor = Palette.rgb(0x94a3b8)
        } else if state.isConnected {
            dotColor = Palette.mint
        } else if state.isDiscovering {
            dotColor = Palette.amber
        } else {
            dotColor = Palette.rgb(0x94a3b8)
        }
        hostDotView.backgroundColor = dotColor
        let canSwitchHost = state.hasFullAccess && state.hasHosts && state.phase == .idle
        hostPillButton.isEnabled = canSwitchHost
        hostChevronView.isHidden = !(canSwitchHost && state.hostCount > 1)
        hostPillButton.normalFill = state.isConnected ? Palette.slateBadge : Palette.surface
        hostPillButton.borderTone = Palette.border

        // 3. Background mic pill (⚡ 后台麦 / ● 后台麦就绪 / ● 共享麦在线)
        bgMicButton.isHidden = !(state.hasFullAccess && state.hasHosts)
        let isShared = state.sharedMicActive
        let isArmed = state.hostVoiceArmed
        if isShared || isArmed {
            bgMicDotView.isHidden = false
            bgMicDotView.backgroundColor = Palette.mint
            bgMicLabel.text = isShared ? "共享麦在线" : "后台麦就绪"
            bgMicLabel.textColor = Palette.mintText
            bgMicButton.normalFill = Palette.mintSoft
            bgMicButton.pressedFill = Palette.mintSoftPressed
            bgMicButton.borderTone = Palette.mintSoftBorder
            bgMicButton.accessibilityLabel = isShared ? "共享麦克风已在线" : "后台极速麦克风已就绪"
        } else {
            bgMicDotView.isHidden = true
            bgMicLabel.text = "⚡ 后台麦"
            bgMicLabel.textColor = Palette.adaptive(0xb45309, 0xfde68a)
            bgMicButton.normalFill = Palette.adaptiveColor(
                light: UIColor(red: 1.0, green: 0.96, blue: 0.88, alpha: 0.92),
                dark: UIColor(red: 0.30, green: 0.22, blue: 0.08, alpha: 0.68)
            )
            bgMicButton.pressedFill = Palette.adaptiveColor(
                light: UIColor(red: 0.99, green: 0.91, blue: 0.76, alpha: 0.96),
                dark: UIColor(red: 0.38, green: 0.28, blue: 0.11, alpha: 0.82)
            )
            bgMicButton.borderTone = Palette.adaptiveColor(
                light: Palette.rgb(0xd97706, alpha: 0.32),
                dark: Palette.rgb(0xfbbf24, alpha: 0.42)
            )
            bgMicButton.accessibilityLabel = "开启后台极速麦克风"
        }

        // 4. First-time coachmark
        let showCoachmark = state.showBgMicGuide && state.stageMode != .recovery && state.phase != .recovery
        coachmarkView.isHidden = !showCoachmark
        coachmarkView.layer.borderColor = Palette.indigoSoftBorder.resolvedColor(with: traitCollection).cgColor

        // 5. Unified center stage (.spectrum vs .liveCaption vs .recovery)
        let stageMode = state.phase == .recovery ? .recovery : state.stageMode
        let showsSpectrum = stageMode == .spectrum || stageMode == .liveCaption
        let showsPreview = stageMode == .liveCaption || stageMode == .recovery

        spectrumView.isHidden = !showsSpectrum
        stageStatusLabel.isHidden = !showsSpectrum
        preview.isHidden = !showsPreview

        if showsSpectrum {
            let spectrumMode: LiquidSpectrumView.VisualMode
            switch state.phase {
            case .recording: spectrumMode = .recording
            case .opening, .transcribing, .polishing: spectrumMode = .processing
            case .idle, .recovery: spectrumMode = .idle
            }
            spectrumView.setMode(spectrumMode)
            if state.phase == .idle {
                spectrumView.resetLevels()
            }

            let showClock = state.phase == .recording
            timerPillView.isHidden = !showClock
            if showClock {
                timerLabel.text = String(format: "%02d:%02d", max(0, state.elapsedSeconds) / 60, max(0, state.elapsedSeconds) % 60)
            }

            let statusColor = state.stageStatusIsWarning ? Palette.warning : (state.phase == .idle ? Palette.secondary : Palette.primary)
            if state.stageStatusSparkAccent && state.stageStatusText.hasPrefix("✦") {
                let attr = NSMutableAttributedString(string: state.stageStatusText, attributes: [
                    .font: stageStatusLabel.font as Any,
                    .foregroundColor: statusColor
                ])
                attr.addAttribute(.foregroundColor, value: Palette.indigoAccent, range: NSRange(location: 0, length: 1))
                stageStatusLabel.attributedText = attr
            } else {
                stageStatusLabel.attributedText = nil
                stageStatusLabel.text = state.stageStatusText
                stageStatusLabel.textColor = statusColor
            }
        } else {
            timerPillView.isHidden = true
        }

        if stageMode == .recovery, let header = state.recoveryHeader, !header.isEmpty {
            recoveryHeaderLabel.text = header
            recoveryHeaderLabel.isHidden = false
            recoveryHeaderLabel.textColor = state.canInsertPending ? Palette.mintIcon : Palette.warning
        } else {
            recoveryHeaderLabel.isHidden = true
        }

        if showsPreview {
            applyRecoveryPreviewText(state.transcriptText, tone: state.transcriptTone)
        }

        // 6. Footer telemetry pills (STT + AI HUD + skip polish)
        let sttActive = state.phase == .recording || state.phase == .transcribing
        sttPillView.backgroundColor = sttActive ? Palette.mintSoft : Palette.slateBadge
        sttPillView.layer.borderColor = (sttActive ? Palette.mintSoftBorder : Palette.border)
            .resolvedColor(with: traitCollection).cgColor
        sttLabel.textColor = sttActive ? Palette.mintText : Palette.secondary

        let aiPolishing = state.phase == .polishing
        let aiEnabled = state.telemetry.aiConfigured != false && (state.telemetry.aiConfigured == true || !state.telemetry.aiModel.isEmpty || !state.telemetry.aiModelFull.isEmpty)
        if aiPolishing {
            aiPillView.backgroundColor = Palette.indigoSoft
            aiPillView.layer.borderColor = Palette.indigoAccent.withAlphaComponent(0.65).resolvedColor(with: traitCollection).cgColor
            aiLabel.textColor = Palette.indigoIcon
        } else if aiEnabled {
            aiPillView.backgroundColor = Palette.indigoSoft.withAlphaComponent(dark ? 0.55 : 0.65)
            aiPillView.layer.borderColor = Palette.indigoSoftBorder.resolvedColor(with: traitCollection).cgColor
            aiLabel.textColor = Palette.indigoIcon
        } else {
            aiPillView.backgroundColor = Palette.slateBadge
            aiPillView.layer.borderColor = Palette.border.resolvedColor(with: traitCollection).cgColor
            aiLabel.textColor = Palette.secondary
        }
        footerSkipPolishButton.isHidden = !state.showSkipPolish

        // 7. Lower Dock Bar
        updateDockVisuals(dark: dark)
    }

    private func updateDockVisuals(dark: Bool) {
        let isRecovery = state.phase == .recovery
        let isRecording = state.phase == .recording
        let isBusy = state.phase == .opening || state.phase == .transcribing || state.phase == .polishing
        let isIdle = state.phase == .idle

        // Left slot: ⌨ 键盘 (idle) vs ✕ 取消 (recording/processing) vs ✕ 放弃 (recovery)
        let symCfg = UIImage.SymbolConfiguration(pointSize: 13.5, weight: .semibold)
        if isRecovery {
            leftDockButton.setImage(UIImage(systemName: "xmark", withConfiguration: symCfg), for: .normal)
            leftDockButton.setTitle(" 放弃", for: .normal)
            leftDockButton.setTitleColor(Palette.secondary, for: .normal)
            leftDockButton.tintColor = Palette.secondary
            leftDockButton.accessibilityLabel = "放弃"
        } else if isRecording || isBusy {
            leftDockButton.setImage(UIImage(systemName: "xmark", withConfiguration: symCfg), for: .normal)
            leftDockButton.setTitle(" 取消", for: .normal)
            leftDockButton.setTitleColor(Palette.secondary, for: .normal)
            leftDockButton.tintColor = Palette.secondary
            leftDockButton.accessibilityLabel = "取消"
        } else {
            leftDockButton.setImage(UIImage(systemName: "keyboard", withConfiguration: symCfg), for: .normal)
            leftDockButton.setTitle(" 键盘", for: .normal)
            leftDockButton.setTitleColor(Palette.primary, for: .normal)
            leftDockButton.tintColor = Palette.primary
            leftDockButton.accessibilityLabel = "返回键盘"
        }
        leftDockButton.normalFill = Palette.surface
        leftDockButton.pressedFill = Palette.pressed
        leftDockButton.borderTone = Palette.border

        // Copy button (recovery only)
        copyDockButton.isHidden = !isRecovery
        copyDockButton.isEnabled = isRecovery
        copyDockButton.borderTone = Palette.border

        // Center main gradient button
        let mainSymCfg = UIImage.SymbolConfiguration(pointSize: 15.5, weight: .semibold)
        let gradStart: UIColor
        let gradEnd: UIColor
        let shadowTone: UIColor

        if isRecovery {
            mainSpinner.stopAnimating()
            mainDockButton.setImage(UIImage(systemName: "checkmark", withConfiguration: mainSymCfg), for: .normal)
            mainDockButton.setTitle("  插入", for: .normal)
            mainDockButton.setTitleColor(Palette.rgb(0x042f2e), for: .normal)
            mainDockButton.tintColor = Palette.rgb(0x042f2e)
            mainDockButton.isEnabled = state.canInsertPending
            mainDockButton.alpha = state.canInsertPending ? 1.0 : 0.45
            mainDockButton.accessibilityLabel = "插入识别内容"
            gradStart = Palette.mint
            gradEnd = Palette.rgb(0x10b981)
            shadowTone = Palette.mint
        } else if state.needsGuideAction {
            mainSpinner.stopAnimating()
            mainDockButton.setImage(UIImage(systemName: state.guideSymbolName, withConfiguration: mainSymCfg), for: .normal)
            mainDockButton.setTitle("  " + state.guideTitle, for: .normal)
            mainDockButton.setTitleColor(.white, for: .normal)
            mainDockButton.tintColor = .white
            mainDockButton.isEnabled = true
            mainDockButton.alpha = 1.0
            mainDockButton.accessibilityLabel = state.guideAccessibilityLabel
            gradStart = state.guideIsMint ? Palette.mint : Palette.amber
            gradEnd = state.guideIsMint ? Palette.rgb(0x059669) : Palette.rgb(0xd97706)
            shadowTone = gradStart
        } else if isBusy {
            mainSpinner.startAnimating()
            mainDockButton.setImage(nil, for: .normal)
            let label = state.phase == .opening ? "      连接中" : state.phase == .polishing ? "      润色中" : "      处理中"
            mainDockButton.setTitle(label, for: .normal)
            mainDockButton.setTitleColor(.white, for: .normal)
            mainDockButton.tintColor = .white
            mainDockButton.isEnabled = false
            mainDockButton.alpha = 0.94
            mainDockButton.accessibilityLabel = "正在处理"
            gradStart = Palette.indigo
            gradEnd = Palette.rgb(0x4f46e5)
            shadowTone = Palette.indigo
        } else if isRecording {
            mainSpinner.stopAnimating()
            let send = state.interruptedReadyToSend
            mainDockButton.setImage(UIImage(systemName: send ? "paperplane.fill" : "stop.fill", withConfiguration: mainSymCfg), for: .normal)
            mainDockButton.setTitle(send ? "  发送" : "  停止", for: .normal)
            mainDockButton.setTitleColor(.white, for: .normal)
            mainDockButton.tintColor = .white
            mainDockButton.isEnabled = true
            mainDockButton.alpha = 1.0
            mainDockButton.accessibilityLabel = send ? "发送已录部分" : "停止录音并上屏"
            gradStart = Palette.coral
            gradEnd = Palette.rgb(0xe11d48)
            shadowTone = Palette.coral
        } else {
            mainSpinner.stopAnimating()
            mainDockButton.setImage(UIImage(systemName: "mic.fill", withConfiguration: mainSymCfg), for: .normal)
            mainDockButton.setTitle("  开始说话", for: .normal)
            mainDockButton.setTitleColor(.white, for: .normal)
            mainDockButton.tintColor = .white
            mainDockButton.isEnabled = true
            mainDockButton.alpha = 1.0
            mainDockButton.accessibilityLabel = "开始语音输入"
            gradStart = Palette.mint
            gradEnd = Palette.rgb(0x059669)
            shadowTone = Palette.mint
        }

        CATransaction.begin()
        CATransaction.setDisableActions(true)
        mainDockButton.gradientLayer.colors = [gradStart.cgColor, gradEnd.cgColor]
        mainDockButton.layer.shadowColor = shadowTone.cgColor
        mainDockButton.layer.shadowOpacity = dark ? 0.28 : 0.20
        CATransaction.commit()

        // Right slot: ↻ 重说 (recording) vs 发送/换行 (idle) vs hidden (recovery / busy)
        if isRecording {
            rightDockButton.isHidden = false
            rightDockButton.isEnabled = true
            rightDockButton.setImage(UIImage(systemName: "arrow.counterclockwise", withConfiguration: symCfg), for: .normal)
            rightDockButton.setTitle(" 重说", for: .normal)
            rightDockButton.setTitleColor(Palette.primary, for: .normal)
            rightDockButton.tintColor = Palette.primary
            rightDockButton.normalFill = Palette.surface
            rightDockButton.pressedFill = Palette.pressed
            rightDockButton.borderTone = Palette.border
            rightDockButton.accessibilityLabel = "清空当前草稿并重新开始说话"
        } else if isIdle {
            rightDockButton.isHidden = false
            rightDockButton.isEnabled = true
            let ret = state.returnKeyDisplay
            let iconName = ret.isAction ? "paperplane.fill" : "return"
            let retCfg = UIImage.SymbolConfiguration(pointSize: 12.5, weight: .semibold)
            rightDockButton.setImage(UIImage(systemName: iconName, withConfiguration: retCfg), for: .normal)
            rightDockButton.setTitle(" " + ret.title, for: .normal)
            if ret.isAction {
                rightDockButton.setTitleColor(Palette.blueAccent, for: .normal)
                rightDockButton.tintColor = Palette.blueAccent
                rightDockButton.normalFill = Palette.blueSoft
                rightDockButton.pressedFill = Palette.pressed
                rightDockButton.borderTone = Palette.blueAccent.withAlphaComponent(0.32)
            } else {
                rightDockButton.setTitleColor(Palette.primary, for: .normal)
                rightDockButton.tintColor = Palette.primary
                rightDockButton.normalFill = Palette.surface
                rightDockButton.pressedFill = Palette.pressed
                rightDockButton.borderTone = Palette.border
            }
            rightDockButton.accessibilityLabel = ret.title
        } else {
            rightDockButton.isHidden = true
        }
    }

    private func applyRecoveryPreviewText(_ text: String, tone: RecoveryTone) {
        let sig = "\(tone):\(text)"
        if sig == lastRecoverySignature { return }
        lastRecoverySignature = sig

        let font: UIFont
        let color: UIColor
        switch tone {
        case .placeholder:
            font = .systemFont(ofSize: 14.5, weight: .regular)
            color = Palette.placeholder
        case .live:
            font = .systemFont(ofSize: 15.5, weight: .regular)
            color = Palette.primary
        case .preview:
            font = .systemFont(ofSize: 15.5, weight: .regular)
            color = Palette.secondary
        case .final:
            font = .systemFont(ofSize: 15.5, weight: .medium)
            color = Palette.primary
        case .feedback:
            font = .systemFont(ofSize: 14.5, weight: .medium)
            color = Palette.warning
        }
        let para = NSMutableParagraphStyle()
        para.lineSpacing = 2.5
        para.lineBreakMode = .byWordWrapping
        preview.textColor = color
        preview.attributedText = NSAttributedString(string: text, attributes: [
            .font: font,
            .foregroundColor: color,
            .paragraphStyle: para
        ])
        preview.accessibilityLabel = text
        previewNeedsBottom = true
        if preview.bounds.width > 0, preview.bounds.height > 0 {
            scrollPreviewToBottom()
        }
    }

    private func scrollPreviewToBottom() {
        let h = preview.bounds.height
        guard h > 1 else { return }
        preview.layoutIfNeeded()
        let inset = preview.adjustedContentInset
        let target = max(-inset.top, preview.contentSize.height + inset.bottom - h)
        if abs(preview.contentOffset.y - target) < 1 {
            previewNeedsBottom = false
            return
        }
        preview.setContentOffset(CGPoint(x: 0, y: target), animated: false)
        previewNeedsBottom = abs(preview.contentOffset.y - target) >= 1
    }

    private func updateGlyphsIfNeeded(compact: Bool) {
        let dark = traitCollection.userInterfaceStyle == .dark
        let sttActive = state.phase == .recording || state.phase == .transcribing
        let key = "\(compact ? "c" : "r")-\(dark ? "d" : "l")-\(sttActive ? "1" : "0")"
        guard key != lastGlyphKey else { return }
        lastGlyphKey = key

        let primary = Palette.primary.resolvedColor(with: traitCollection)
        let secondary = Palette.secondary.resolvedColor(with: traitCollection)
        let sttColor = (sttActive ? Palette.mintIcon : Palette.secondary).resolvedColor(with: traitCollection)

        hostIconView.image = MypelessGlyphs.host(size: compact ? 13 : 14.5, color: primary)
        hostChevronView.image = MypelessGlyphs.chevronDownSmall(size: compact ? 9 : 10, color: secondary)
        sttIconView.image = MypelessGlyphs.waveform(size: compact ? 11.5 : 12.5, color: sttColor)
    }

    // MARK: - Deterministic Frame Layout (Zero Clipping Across All 4 Portrait & 4 Landscape Presets)

    override func layoutSubviews() {
        super.layoutSubviews()
        let w = bounds.width
        let h = bounds.height
        guard w > 0, h > 0 else { return }

        let isLandscapeCompact = h < 195
        let isPortraitCompact = !isLandscapeCompact && h < 222
        updateGlyphsIfNeeded(compact: isLandscapeCompact)

        let outerX: CGFloat = 6
        let outerTop: CGFloat = isLandscapeCompact ? 2 : 4
        let outerBottom: CGFloat = isLandscapeCompact ? 2 : 4
        let dockGap: CGFloat = isLandscapeCompact ? 4 : 6
        let dockH: CGFloat = isLandscapeCompact ? 40 : (isPortraitCompact ? 48 : 50)
        let innerW = max(0, w - outerX * 2)
        let cardH = max(72, h - outerTop - outerBottom - dockGap - dockH)

        dashboardCard.frame = CGRect(x: outerX, y: outerTop, width: innerW, height: cardH)
        dashboardCard.layer.cornerRadius = isLandscapeCompact ? 13 : 16
        dockBar.frame = CGRect(x: outerX, y: dashboardCard.frame.maxY + dockGap, width: innerW, height: dockH)

        layoutDashboardCard(width: innerW, height: cardH, landscape: isLandscapeCompact, portraitCompact: isPortraitCompact)
        layoutDockBar(width: innerW, height: dockH, landscape: isLandscapeCompact)

        if preview.bounds.width > 0, preview.bounds.width != lastPreviewWidth {
            lastPreviewWidth = preview.bounds.width
            previewNeedsBottom = true
        }
        if previewNeedsBottom && !preview.isHidden {
            scrollPreviewToBottom()
        }
    }

    private func layoutDashboardCard(width w: CGFloat, height h: CGFloat, landscape: Bool, portraitCompact: Bool) {
        let padX: CGFloat = landscape ? 8 : 10
        let padTop: CGFloat = landscape ? 5 : (portraitCompact ? 7 : 8)
        let padBottom: CGFloat = landscape ? 5 : (portraitCompact ? 7 : 8)
        let contentW = max(0, w - padX * 2)
        let hairline = 1.0 / max(traitCollection.displayScale, 2.0)

        // --- Row 1: Top Header (Host Pill + Background Mic Pill) ---
        let headerH: CGFloat = landscape ? 24 : (portraitCompact ? 26 : 28)
        let rowY = padTop

        bgMicLabel.font = .systemFont(ofSize: landscape ? 10.5 : 11.5, weight: .semibold)
        var bgMicW: CGFloat = 0
        if !bgMicButton.isHidden {
            let text = bgMicLabel.text ?? ""
            let textW = ceil((text as NSString).size(withAttributes: [.font: bgMicLabel.font as Any]).width)
            let dotSpace: CGFloat = bgMicDotView.isHidden ? 0 : 10
            let hPad: CGFloat = landscape ? 8 : 9.5
            bgMicW = min(contentW * 0.44, max(68, hPad * 2 + dotSpace + textW))
            bgMicButton.customRadius = headerH / 2
            bgMicButton.frame = CGRect(x: w - padX - bgMicW, y: rowY, width: bgMicW, height: headerH)
            if !bgMicDotView.isHidden {
                let d: CGFloat = 6
                bgMicDotView.frame = CGRect(x: hPad, y: (headerH - d) / 2, width: d, height: d)
                bgMicLabel.frame = CGRect(x: hPad + d + 4, y: 0, width: max(0, bgMicW - hPad * 2 - d - 4), height: headerH)
            } else {
                bgMicLabel.frame = CGRect(x: hPad, y: 0, width: max(0, bgMicW - hPad * 2), height: headerH)
            }
        }

        let hostMaxW = max(72, contentW - (bgMicW > 0 ? bgMicW + 6 : 0))
        hostTitleLabel.font = .systemFont(ofSize: landscape ? 11 : 12, weight: .semibold)
        let hPadL: CGFloat = landscape ? 7 : 8.5
        let hIcon: CGFloat = landscape ? 12.5 : 14
        let hGap: CGFloat = 5
        let hDot: CGFloat = 6
        let hDotGap: CGFloat = 6
        let hChev: CGFloat = hostChevronView.isHidden ? 0 : (landscape ? 9 : 10)
        let hChevGap: CGFloat = hostChevronView.isHidden ? 0 : 4
        let hPadR: CGFloat = landscape ? 7 : 8.5
        let hChrome = hPadL + hIcon + hGap + hDotGap + hDot + hChevGap + hChev + hPadR

        let availHostTextW = max(36, hostMaxW - hChrome)
        let hostColBudget = max(8, Int(availHostTextW / (landscape ? 5.8 : 6.3)))
        let hostText = VoiceDeckTelemetryFormatter.formatHostPill(
            hostName: state.hostName,
            hasFullAccess: state.hasFullAccess,
            hasHosts: state.hasHosts,
            isConnected: state.isConnected,
            isDiscovering: state.isDiscovering,
            isLocal: state.isLocalRoute,
            latencyMs: state.latencyMs,
            maxCols: hostColBudget,
            isHostProxy: state.isHostProxy
        )
        hostTitleLabel.text = hostText
        let hostTextW = ceil((hostText as NSString).size(withAttributes: [.font: hostTitleLabel.font as Any]).width)
        let hostPillW = min(hostMaxW, max(min(hostMaxW, 88), hChrome + hostTextW))
        hostPillButton.customRadius = headerH / 2
        hostPillButton.frame = CGRect(x: padX, y: rowY, width: hostPillW, height: headerH)
        hostIconView.frame = CGRect(x: hPadL, y: (headerH - hIcon) / 2, width: hIcon, height: hIcon)
        var rx = hostPillW - hPadR
        if !hostChevronView.isHidden {
            rx -= hChev
            hostChevronView.frame = CGRect(x: rx, y: (headerH - hChev) / 2, width: hChev, height: hChev)
            rx -= hChevGap
        }
        rx -= hDot
        hostDotView.frame = CGRect(x: rx, y: (headerH - hDot) / 2, width: hDot, height: hDot)
        let lblX = hPadL + hIcon + hGap
        hostTitleLabel.frame = CGRect(x: lblX, y: 0, width: max(0, rx - hDotGap - lblX), height: headerH)

        var cursorTop = rowY + headerH

        // --- Conditional Row: First-Time Coachmark ---
        if !coachmarkView.isHidden {
            let coachGap: CGFloat = landscape ? 3 : 4
            let coachH: CGFloat = landscape ? 22 : (portraitCompact ? 28 : 34)
            coachmarkView.frame = CGRect(x: padX, y: cursorTop + coachGap, width: contentW, height: coachH)
            coachmarkView.layer.cornerRadius = landscape ? 7.5 : 10

            coachmarkLabel.numberOfLines = landscape ? 1 : 2
            coachmarkLabel.font = .systemFont(ofSize: landscape ? 10.5 : 11.2, weight: .medium)

            let closeW: CGFloat = landscape ? 20 : 24
            let enableW: CGFloat = landscape ? 38 : 42
            let enableH: CGFloat = min(coachH - 6, landscape ? 18 : 22)
            coachmarkCloseButton.frame = CGRect(x: contentW - closeW - 2, y: 0, width: closeW, height: coachH)
            coachmarkEnableButton.customRadius = enableH / 2
            coachmarkEnableButton.titleLabel?.font = .systemFont(ofSize: landscape ? 10.5 : 11, weight: .semibold)
            coachmarkEnableButton.frame = CGRect(
                x: coachmarkCloseButton.frame.minX - enableW - 2,
                y: (coachH - enableH) / 2,
                width: enableW,
                height: enableH
            )
            let cPadL: CGFloat = landscape ? 7 : 9
            coachmarkLabel.frame = CGRect(
                x: cPadL,
                y: 2,
                width: max(20, coachmarkEnableButton.frame.minX - cPadL - 6),
                height: max(12, coachH - 4)
            )
            cursorTop = coachmarkView.frame.maxY
        }

        // --- Card Footer: Desktop-Capsule Sync Telemetry Row ---
        let footerH: CGFloat = landscape ? 20 : 22
        let footerDividerGap: CGFloat = landscape ? 3 : 4
        let footerY = h - padBottom - footerH
        let dividerY = footerY - footerDividerGap - hairline
        footerDivider.frame = CGRect(x: padX, y: dividerY, width: contentW, height: hairline)
        footerRow.frame = CGRect(x: padX, y: footerY, width: contentW, height: footerH)
        layoutFooterTelemetry(width: contentW, height: footerH, landscape: landscape)

        // --- Center Stage (fills remaining space cleanly between top & footer divider) ---
        let stagePadV: CGFloat = landscape ? 2 : 4
        let stageTop = cursorTop + stagePadV
        let stageBottom = max(stageTop + 16, dividerY - stagePadV)
        let stageRect = CGRect(x: padX, y: stageTop, width: contentW, height: stageBottom - stageTop)
        stageContainer.frame = stageRect

        let stageMode = state.phase == .recovery ? .recovery : state.stageMode
        switch stageMode {
        case .spectrum:
            layoutSpectrumStage(width: stageRect.width, height: stageRect.height, landscape: landscape)
        case .liveCaption:
            layoutLiveCaptionStage(width: stageRect.width, height: stageRect.height, landscape: landscape)
        case .recovery:
            layoutRecoveryStage(width: stageRect.width, height: stageRect.height, landscape: landscape)
        }
    }

    private func layoutLiveCaptionStage(width w: CGFloat, height h: CGFloat, landscape: Bool) {
        let ribbonH: CGFloat = h < 42 ? 15 : (landscape ? 17 : 20)
        let gap: CGFloat = h < 42 ? 1 : (landscape ? 2 : 4)
        let miniWaveW: CGFloat = landscape ? 62 : 74
        let miniWaveH: CGFloat = max(12, ribbonH - 2)

        spectrumView.frame = CGRect(x: 2, y: (ribbonH - miniWaveH) / 2, width: miniWaveW, height: miniWaveH)
        var cursorX = spectrumView.frame.maxX + 6

        timerLabel.font = .monospacedDigitSystemFont(ofSize: landscape ? 10 : 11, weight: .bold)
        stageStatusLabel.font = .systemFont(ofSize: landscape ? 10.5 : 11.5, weight: .medium)
        stageStatusLabel.textAlignment = .left

        if !timerPillView.isHidden {
            let clockW: CGFloat = landscape ? 38 : 42
            timerPillView.frame = CGRect(x: cursorX, y: 1, width: clockW, height: max(12, ribbonH - 2))
            timerPillView.layer.cornerRadius = timerPillView.bounds.height / 2
            timerLabel.frame = timerPillView.bounds
            cursorX = timerPillView.frame.maxX + 6
        }

        stageStatusLabel.frame = CGRect(x: cursorX, y: 0, width: max(24, w - cursorX - 2), height: ribbonH)

        let previewTop = ribbonH + gap
        preview.frame = CGRect(x: 0, y: previewTop, width: w, height: max(14, h - previewTop))
    }

    private func layoutSpectrumStage(width w: CGFloat, height h: CGFloat, landscape: Bool) {
        let statusH: CGFloat = landscape ? 15 : 18
        let gap: CGFloat = h < 42 ? 2 : (landscape ? 3 : 6)
        let maxWaveH: CGFloat = landscape ? 34 : 52
        let waveH = max(14, min(maxWaveH, h - statusH - gap))
        let totalH = waveH + gap + statusH
        let startY = max(0, (h - totalH) / 2)

        spectrumView.frame = CGRect(x: 0, y: startY, width: w, height: waveH)

        let statusY = startY + waveH + gap
        stageStatusLabel.font = .systemFont(ofSize: landscape ? 11.5 : 12.5, weight: .medium)
        timerLabel.font = .monospacedDigitSystemFont(ofSize: landscape ? 10.5 : 11.5, weight: .bold)

        let statusStr = stageStatusLabel.attributedText?.string ?? stageStatusLabel.text ?? ""
        let statusTextW = ceil((statusStr as NSString).size(withAttributes: [.font: stageStatusLabel.font as Any]).width)

        if !timerPillView.isHidden {
            let clockW: CGFloat = landscape ? 42 : 46
            let clockGap: CGFloat = 6
            let maxLabelW = max(40, w - clockW - clockGap)
            let clampedLabelW = min(maxLabelW, statusTextW + 2)
            let groupW = clockW + clockGap + clampedLabelW
            let startX = max(0, (w - groupW) / 2)
            timerPillView.frame = CGRect(x: startX, y: statusY, width: clockW, height: statusH)
            timerPillView.layer.cornerRadius = statusH / 2
            timerLabel.frame = timerPillView.bounds
            stageStatusLabel.textAlignment = .left
            stageStatusLabel.frame = CGRect(x: timerPillView.frame.maxX + clockGap, y: statusY, width: clampedLabelW, height: statusH)
        } else {
            stageStatusLabel.textAlignment = .center
            stageStatusLabel.frame = CGRect(x: 0, y: statusY, width: w, height: statusH)
        }
    }

    private func layoutRecoveryStage(width w: CGFloat, height h: CGFloat, landscape: Bool) {
        var topY: CGFloat = 0
        if !recoveryHeaderLabel.isHidden {
            let hh: CGFloat = landscape ? 15 : 17
            recoveryHeaderLabel.frame = CGRect(x: 4, y: 0, width: max(0, w - 8), height: hh)
            topY = hh + 2
        }
        preview.frame = CGRect(x: 0, y: topY, width: w, height: max(12, h - topY))
    }

    private func layoutFooterTelemetry(width w: CGFloat, height h: CGFloat, landscape: Bool) {
        let fontSize: CGFloat = landscape ? 10 : 11
        sttLabel.font = .systemFont(ofSize: fontSize, weight: .medium)
        aiLabel.font = .monospacedDigitSystemFont(ofSize: fontSize, weight: .medium)

        let gap: CGFloat = 5
        var rightCursor = w

        // Optional right-end Skip Polish button during polishing
        if !footerSkipPolishButton.isHidden {
            footerSkipPolishButton.titleLabel?.font = .systemFont(ofSize: fontSize, weight: .semibold)
            let skipW: CGFloat = landscape ? 56 : 62
            footerSkipPolishButton.customRadius = h / 2
            footerSkipPolishButton.frame = CGRect(x: rightCursor - skipW, y: 0, width: skipW, height: h)
            rightCursor = footerSkipPolishButton.frame.minX - gap
        }

        let availTotal = max(0, rightCursor)
        let sttPadL: CGFloat = landscape ? 5.5 : 6.5
        let sttIconSz: CGFloat = landscape ? 11 : 12
        let sttGap: CGFloat = 3.5
        let sttPadR: CGFloat = landscape ? 6 : 7
        let sttChrome = sttPadL + sttIconSz + sttGap + sttPadR

        let aiPadX: CGFloat = landscape ? 6 : 7.5
        let aiChrome = aiPadX * 2

        let charPx: CGFloat = landscape ? 5.4 : 5.9

        // First measure natural STT and AI HUD widths, then split fairly with width-tier adaptation.
        let fullSTT = VoiceDeckTelemetryFormatter.formatSTTPill(
            telemetry: state.telemetry,
            hasFullAccess: state.hasFullAccess,
            hasHosts: state.hasHosts,
            isConnected: state.isConnected,
            maxCols: 0
        )
        let fullAI = VoiceDeckTelemetryFormatter.formatAIHUD(
            telemetry: state.telemetry,
            isConnected: state.isConnected,
            maxCols: 0,
            includeSessionMetrics: VoiceDeckTelemetryFormatter.isDebugBuild
        )
        let fullSTTW = sttChrome + ceil((fullSTT as NSString).size(withAttributes: [.font: sttLabel.font as Any]).width)
        let fullAIW = aiChrome + ceil((fullAI.text as NSString).size(withAttributes: [.font: aiLabel.font as Any]).width)

        let sttMaxW: CGFloat
        if fullSTTW + gap + fullAIW <= availTotal {
            sttMaxW = fullSTTW
        } else {
            // Allocate ~44% to STT and remaining ~56% to AI HUD (AI carries model + session turns/tokens/cache%)
            let halfMinus = max(0, availTotal - gap)
            let wantSTT = min(fullSTTW, halfMinus * 0.44)
            sttMaxW = max(min(fullSTTW, 86), wantSTT)
        }

        let sttCols = max(6, Int((sttMaxW - sttChrome) / charPx))
        let sttText = VoiceDeckTelemetryFormatter.formatSTTPill(
            telemetry: state.telemetry,
            hasFullAccess: state.hasFullAccess,
            hasHosts: state.hasHosts,
            isConnected: state.isConnected,
            maxCols: sttCols
        )
        sttLabel.text = sttText
        let sttActualW = min(sttMaxW, sttChrome + ceil((sttText as NSString).size(withAttributes: [.font: sttLabel.font as Any]).width))

        // Reclaim any spare width left by STT for AI HUD so higher-tier session info fits!
        let remainingForAI = max(50, availTotal - sttActualW - gap)
        let aiCols = max(6, Int((remainingForAI - aiChrome) / charPx))
        let aiResult = VoiceDeckTelemetryFormatter.formatAIHUD(
            telemetry: state.telemetry,
            isConnected: state.isConnected,
            maxCols: aiCols,
            includeSessionMetrics: VoiceDeckTelemetryFormatter.isDebugBuild
        )
        if aiResult.isActive && aiResult.text.hasPrefix("✦") {
            let attr = NSMutableAttributedString(string: aiResult.text, attributes: [
                .font: aiLabel.font as Any,
                .foregroundColor: aiLabel.textColor as Any
            ])
            attr.addAttribute(.foregroundColor, value: Palette.indigoAccent, range: NSRange(location: 0, length: 1))
            aiLabel.attributedText = attr
        } else {
            aiLabel.attributedText = nil
            aiLabel.text = aiResult.text
        }
        let aiActualW = min(remainingForAI, aiChrome + ceil((aiResult.text as NSString).size(withAttributes: [.font: aiLabel.font as Any]).width))

        sttPillView.frame = CGRect(x: 0, y: 0, width: sttActualW, height: h)
        sttPillView.layer.cornerRadius = h / 2
        sttIconView.frame = CGRect(x: sttPadL, y: (h - sttIconSz) / 2, width: sttIconSz, height: sttIconSz)
        let sttLblX = sttPadL + sttIconSz + sttGap
        sttLabel.frame = CGRect(x: sttLblX, y: 0, width: max(0, sttActualW - sttLblX - sttPadR), height: h)

        let aiX = rightCursor - aiActualW
        aiPillView.frame = CGRect(x: max(sttPillView.frame.maxX + gap, aiX), y: 0, width: aiActualW, height: h)
        aiPillView.layer.cornerRadius = h / 2
        aiLabel.frame = CGRect(x: aiPadX, y: 0, width: max(0, aiActualW - aiPadX * 2), height: h)
    }

    private func layoutDockBar(width w: CGFloat, height h: CGFloat, landscape: Bool) {
        let gap: CGFloat = landscape ? 6 : 8
        let r: CGFloat = landscape ? 13 : 15
        let sideW: CGFloat = min(84, max(68, floor(w * 0.21)))

        leftDockButton.customRadius = r
        copyDockButton.customRadius = r
        mainDockButton.customRadius = r
        rightDockButton.customRadius = r

        let dockFont: CGFloat = landscape ? 13 : 14
        let mainFont: CGFloat = landscape ? 14.5 : 15.5
        leftDockButton.titleLabel?.font = .systemFont(ofSize: dockFont, weight: .semibold)
        copyDockButton.titleLabel?.font = .systemFont(ofSize: dockFont, weight: .semibold)
        rightDockButton.titleLabel?.font = .systemFont(ofSize: dockFont, weight: .semibold)
        mainDockButton.titleLabel?.font = .systemFont(ofSize: mainFont, weight: .semibold)

        if state.phase == .recovery {
            let discardW = min(74, sideW)
            let copyW = min(78, sideW + 4)
            leftDockButton.frame = CGRect(x: 0, y: 0, width: discardW, height: h)
            copyDockButton.frame = CGRect(x: discardW + gap, y: 0, width: copyW, height: h)
            let mainX = copyDockButton.frame.maxX + gap
            mainDockButton.frame = CGRect(x: mainX, y: 0, width: max(60, w - mainX), height: h)
        } else if !rightDockButton.isHidden {
            leftDockButton.frame = CGRect(x: 0, y: 0, width: sideW, height: h)
            rightDockButton.frame = CGRect(x: w - sideW, y: 0, width: sideW, height: h)
            let mainX = leftDockButton.frame.maxX + gap
            let mainW = max(80, rightDockButton.frame.minX - gap - mainX)
            mainDockButton.frame = CGRect(x: mainX, y: 0, width: mainW, height: h)
        } else {
            leftDockButton.frame = CGRect(x: 0, y: 0, width: sideW, height: h)
            let mainX = leftDockButton.frame.maxX + gap
            mainDockButton.frame = CGRect(x: mainX, y: 0, width: max(80, w - mainX), height: h)
        }

        mainDockButton.layer.shadowPath = UIBezierPath(roundedRect: mainDockButton.bounds, cornerRadius: r).cgPath
        let spinSz: CGFloat = 20
        let titleW = ceil(((mainDockButton.title(for: .normal) ?? "") as NSString)
            .size(withAttributes: [.font: mainDockButton.titleLabel?.font ?? UIFont.systemFont(ofSize: mainFont)]).width)
        let spinX = max(12, (mainDockButton.bounds.width - titleW) / 2 - 4)
        mainSpinner.frame = CGRect(x: spinX, y: (h - spinSz) / 2, width: spinSz, height: spinSz)
    }
}
