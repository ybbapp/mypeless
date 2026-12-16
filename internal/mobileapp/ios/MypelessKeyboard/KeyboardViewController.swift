import CryptoKit
import UIKit
import WebKit

private enum Palette {
    static func rgb(_ value: Int) -> UIColor {
        UIColor(red: CGFloat(value >> 16) / 255, green: CGFloat((value >> 8) & 255) / 255,
                blue: CGFloat(value & 255) / 255, alpha: 1)
    }

    static func adaptive(_ light: Int, _ dark: Int) -> UIColor {
        UIColor { trait in rgb(trait.userInterfaceStyle == .dark ? dark : light) }
    }

    static let canvas = adaptive(0xf4f6f9, 0x0b0f14)
    static let surface = adaptive(0xffffff, 0x141a22)
    static let pressed = adaptive(0xe8edf4, 0x1c2430)
    static let primary = adaptive(0x0f172a, 0xf1f5f9)
    static let secondary = adaptive(0x64748b, 0x94a3b8)
    static let border = UIColor { trait in
        trait.userInterfaceStyle == .dark ? rgb(0xf8fafc).withAlphaComponent(0.10) : rgb(0x0f172a).withAlphaComponent(0.08)
    }
    static let placeholder = adaptive(0x334155, 0xcbd5e1)
    static let warning = adaptive(0x9a3412, 0xfdba74)
    static let mint = rgb(0x34d399), coral = rgb(0xfb7185), indigo = rgb(0x818cf8), amber = rgb(0xfbbf24)
}

private final class Key: UIButton {
    var isTool = false
    override var isHighlighted: Bool {
        didSet {
            if isTool { backgroundColor = isHighlighted ? Palette.pressed : Palette.surface }
            guard !UIAccessibility.isReduceMotionEnabled else { transform = .identity; return }
            UIView.animate(withDuration: isHighlighted ? 0.10 : 0.24, delay: 0,
                           usingSpringWithDamping: 0.72, initialSpringVelocity: 0,
                           options: [.beginFromCurrentState, .allowUserInteraction]) {
                self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.95, y: 0.95) : .identity
            }
        }
    }
}

// A keyboard extension must not let the preview become first responder, or it
// steals the host field and can summon a nested keyboard.
private final class TranscriptView: UITextView {
    override var canBecomeFirstResponder: Bool { false }
    @discardableResult override func becomeFirstResponder() -> Bool { false }
}

final class KeyboardViewController: UIInputViewController, WKScriptMessageHandler, WKNavigationDelegate, WKUIDelegate {
    private enum Phase { case idle, opening, recording, processing }
    private var phase = Phase.idle
    private var host: [String: Any]?
    private var pending: String?
    private var fallback = false
    private var generation = 0
    private var origin: String?
    private var documentID: UUID?
    private var originalAfter: String?
    private var liveText = ""
    private var detached = false
    private var sharedID: String?
    private var previewTask: URLSessionDataTask?
    private var previewBytes = 0
    private var lastPreview = Date()
    private var web: WKWebView?
    private var audio = Data()
    private var clock: Timer?
    private var repeatDelete: Timer?
    private var started = Date()
    private var lastChunk = Date()
    private var visible = false
    private var finalText = ""
    private var previewSignature = ""
    private var previewNeedsBottom = false
    private var attention = false
    private let header = UIStackView(), identity = UIStackView()
    private let previewCard = UIView(), preview = TranscriptView()
    private let actions = UIStackView(), tools = UIStackView()
    private let enter = Key(), delete = Key(), discard = Key(), insert = Key()
    private let dot = UIView(), name = UILabel(), status = UILabel()
    private let statusPill = UIView()
    private let voice = Key(), guide = Key(), globe = Key(), polishKey = Key()
    private let spinner = UIActivityIndicatorView(style: .medium)
    private let gradient = CAGradientLayer()
    private let wave = UIStackView()
    private var heights: [NSLayoutConstraint] = []
    private var previewWidth: CGFloat = 0

    private func toolKey(_ button: Key, _ symbol: String, _ title: String? = nil,
                         _ label: String, _ action: Selector) {
        button.setImage(UIImage(systemName: symbol), for: .normal)
        if let title {
            button.setTitle(" " + title, for: .normal)
            button.setTitleColor(Palette.primary, for: .normal)
            button.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        }
        button.accessibilityLabel = label
        button.isTool = true
        button.tintColor = button === polishKey ? Palette.indigo : Palette.primary
        button.backgroundColor = Palette.surface
        button.layer.cornerRadius = 14
        button.addTarget(self, action: action, for: .touchUpInside)
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = Palette.canvas
        // 280pt stays inside the requested band. Content is pinned to the safe area so a
        // Home Indicator inset cannot cover the keys. Priority 999 yields to a required
        // system height in landscape, where the preview row compresses first.
        let height = view.heightAnchor.constraint(equalToConstant: 280)
        height.priority = UILayoutPriority(rawValue: 999)
        height.isActive = true

        dot.layer.cornerRadius = 4
        identity.axis = .horizontal
        identity.alignment = .center
        identity.spacing = 7
        identity.addArrangedSubview(dot)
        identity.addArrangedSubview(name)
        name.textColor = Palette.primary
        name.font = .systemFont(ofSize: 13, weight: .semibold)
        name.lineBreakMode = .byTruncatingTail
        name.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        status.font = .monospacedDigitSystemFont(ofSize: 12, weight: .semibold)
        status.textAlignment = .center
        status.textColor = Palette.secondary
        status.lineBreakMode = .byTruncatingTail
        status.setContentCompressionResistancePriority(.defaultHigh, for: .horizontal)
        statusPill.backgroundColor = accent.withAlphaComponent(0.14)
        statusPill.layer.cornerRadius = 10
        statusPill.addSubview(status)
        status.translatesAutoresizingMaskIntoConstraints = false
        let spacer = UIView()
        spacer.setContentHuggingPriority(.defaultLow, for: .horizontal)
        spacer.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        header.axis = .horizontal
        header.alignment = .center
        header.spacing = 8
        header.backgroundColor = Palette.surface
        header.layer.cornerRadius = 17
        header.isLayoutMarginsRelativeArrangement = true
        header.directionalLayoutMargins = .init(top: 0, leading: 10, bottom: 0, trailing: 8)
        header.addArrangedSubview(identity)
        header.addArrangedSubview(spacer)
        header.addArrangedSubview(statusPill)

        previewCard.backgroundColor = Palette.surface
        previewCard.layer.cornerRadius = 18
        previewCard.clipsToBounds = true
        previewCard.setContentHuggingPriority(.defaultLow, for: .vertical)
        previewCard.setContentCompressionResistancePriority(UILayoutPriority(rawValue: 1), for: .vertical)
        preview.translatesAutoresizingMaskIntoConstraints = false
        preview.isEditable = false
        preview.isSelectable = false
        preview.backgroundColor = .clear
        preview.textContainerInset = UIEdgeInsets(top: 10, left: 12, bottom: 12, right: 10)
        preview.textContainer.lineFragmentPadding = 0
        preview.textContainer.widthTracksTextView = true
        preview.contentInsetAdjustmentBehavior = .never
        preview.insetsLayoutMarginsFromSafeArea = false
        preview.setContentHuggingPriority(UILayoutPriority(rawValue: 1), for: .vertical)
        preview.setContentCompressionResistancePriority(UILayoutPriority(rawValue: 1), for: .vertical)
        preview.font = .systemFont(ofSize: 16, weight: .regular)
        preview.textColor = Palette.primary
        preview.tintColor = Palette.indigo
        preview.alwaysBounceVertical = true
        preview.showsVerticalScrollIndicator = true
        preview.indicatorStyle = .default
        preview.keyboardDismissMode = .none
        preview.dataDetectorTypes = []
        preview.isScrollEnabled = true
        preview.accessibilityLabel = "语音输入内容"
        previewCard.addSubview(preview)

        insert.setImage(UIImage(systemName: "checkmark",
                                withConfiguration: UIImage.SymbolConfiguration(pointSize: 14, weight: .bold)),
                        for: .normal)
        insert.setTitle(" 插入", for: .normal)
        insert.titleLabel?.font = .systemFont(ofSize: 16, weight: .semibold)
        insert.backgroundColor = Palette.mint
        insert.setTitleColor(Palette.rgb(0x042f2e), for: .normal)
        insert.tintColor = Palette.rgb(0x042f2e)
        insert.layer.cornerRadius = 17
        insert.addTarget(self, action: #selector(accept), for: .touchUpInside)
        discard.setImage(UIImage(systemName: "xmark",
                                withConfiguration: UIImage.SymbolConfiguration(pointSize: 13, weight: .semibold)),
                        for: .normal)
        discard.setTitle(" 放弃", for: .normal)
        discard.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        discard.setTitleColor(Palette.secondary, for: .normal)
        discard.tintColor = Palette.secondary
        discard.backgroundColor = Palette.surface
        discard.layer.cornerRadius = 17
        discard.isTool = true
        discard.accessibilityLabel = "放弃"
        discard.addTarget(self, action: #selector(reject), for: .touchUpInside)

        voice.layer.cornerRadius = 17
        voice.layer.shadowRadius = 14
        voice.layer.shadowOffset = CGSize(width: 0, height: 4)
        gradient.cornerRadius = 17
        gradient.masksToBounds = true
        gradient.endPoint = CGPoint(x: 0.8, y: 1)
        gradient.startPoint = CGPoint(x: 0.2, y: 0)
        voice.layer.insertSublayer(gradient, at: 0)
        voice.tintColor = .white
        voice.setTitleColor(.white, for: .normal)
        voice.titleLabel?.font = .systemFont(ofSize: 16, weight: .semibold)
        voice.clipsToBounds = false
        voice.addTarget(self, action: #selector(dictate), for: .touchUpInside)
        spinner.translatesAutoresizingMaskIntoConstraints = false
        spinner.color = .white
        spinner.isUserInteractionEnabled = false
        voice.addSubview(spinner)
        wave.translatesAutoresizingMaskIntoConstraints = false
        wave.isUserInteractionEnabled = false
        wave.alignment = .center
        wave.spacing = 3
        for _ in 0..<5 {
            let bar = UIView()
            bar.isUserInteractionEnabled = false
            bar.backgroundColor = UIColor.white.withAlphaComponent(0.94)
            bar.layer.cornerRadius = 1.5
            wave.addArrangedSubview(bar)
            bar.widthAnchor.constraint(equalToConstant: 3).isActive = true
            let h = bar.heightAnchor.constraint(equalToConstant: 5)
            h.isActive = true
            heights.append(h)
        }
        voice.addSubview(wave)

        guide.backgroundColor = Palette.surface
        guide.setTitleColor(Palette.primary, for: .normal)
        guide.titleLabel?.font = .systemFont(ofSize: 15, weight: .semibold)
        guide.layer.cornerRadius = 17
        guide.titleLabel?.numberOfLines = 2
        guide.titleLabel?.textAlignment = .center
        guide.addTarget(self, action: #selector(openApp), for: .touchUpInside)

        toolKey(globe, "globe", nil, "切换键盘", #selector(nextKeyboard))
        toolKey(polishKey, "sparkles", "润色", "AI 润色", #selector(polish))
        toolKey(enter, "return", "换行", "换行", #selector(newline))
        toolKey(delete, "delete.left", "退格", "退格", #selector(erase))
        delete.addGestureRecognizer(UILongPressGestureRecognizer(target: self, action: #selector(holdDelete(_:))))

        actions.axis = .horizontal
        actions.alignment = .fill
        actions.spacing = 8
        actions.addArrangedSubview(discard)
        actions.addArrangedSubview(guide)
        actions.addArrangedSubview(voice)
        actions.addArrangedSubview(insert)
        tools.axis = .horizontal
        tools.distribution = .fillEqually
        tools.spacing = 8
        [globe, polishKey, enter, delete].forEach { tools.addArrangedSubview($0) }

        let panel = UIStackView(arrangedSubviews: [header, previewCard, actions, tools])
        panel.axis = .vertical
        panel.spacing = 6
        panel.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(panel)
        let safe = view.safeAreaLayoutGuide
        let previewMinimum = previewCard.heightAnchor.constraint(greaterThanOrEqualToConstant: 88)
        previewMinimum.priority = UILayoutPriority(rawValue: 250)
        NSLayoutConstraint.activate([
            panel.leadingAnchor.constraint(equalTo: safe.leadingAnchor, constant: 10),
            panel.trailingAnchor.constraint(equalTo: safe.trailingAnchor, constant: -10),
            panel.topAnchor.constraint(equalTo: safe.topAnchor, constant: 6),
            panel.bottomAnchor.constraint(equalTo: safe.bottomAnchor, constant: -6),
            header.heightAnchor.constraint(equalToConstant: 32),
            actions.heightAnchor.constraint(equalToConstant: 54),
            tools.heightAnchor.constraint(equalToConstant: 48),
            previewMinimum,
            dot.widthAnchor.constraint(equalToConstant: 8),
            dot.heightAnchor.constraint(equalToConstant: 8),
            discard.widthAnchor.constraint(equalToConstant: 72),
            statusPill.widthAnchor.constraint(lessThanOrEqualTo: header.widthAnchor, multiplier: 0.62),
            status.leadingAnchor.constraint(equalTo: statusPill.leadingAnchor, constant: 9),
            status.trailingAnchor.constraint(equalTo: statusPill.trailingAnchor, constant: -9),
            status.topAnchor.constraint(equalTo: statusPill.topAnchor, constant: 4),
            status.bottomAnchor.constraint(equalTo: statusPill.bottomAnchor, constant: -4),
            preview.leadingAnchor.constraint(equalTo: previewCard.leadingAnchor, constant: 2),
            preview.trailingAnchor.constraint(equalTo: previewCard.trailingAnchor, constant: -2),
            preview.topAnchor.constraint(equalTo: previewCard.topAnchor, constant: 1),
            preview.bottomAnchor.constraint(equalTo: previewCard.bottomAnchor, constant: -1),
            spinner.centerXAnchor.constraint(equalTo: voice.centerXAnchor),
            spinner.centerYAnchor.constraint(equalTo: voice.centerYAnchor),
            wave.trailingAnchor.constraint(equalTo: voice.trailingAnchor, constant: -8),
            wave.centerYAnchor.constraint(equalTo: voice.centerYAnchor)
        ])
        discard.setContentHuggingPriority(.required, for: .horizontal)
        discard.setContentCompressionResistancePriority(.required, for: .horizontal)
        insert.setContentHuggingPriority(.required, for: .horizontal)
        insert.setContentCompressionResistancePriority(.required, for: .horizontal)
        voice.setContentHuggingPriority(.defaultLow, for: .horizontal)
        voice.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, _, _, _, _ in
            DispatchQueue.main.async { NotificationCenter.default.post(name: .imeReady, object: nil) }
        }, IMEStore.resultNotification, nil, .deliverImmediately)
        NotificationCenter.default.addObserver(self, selector: #selector(receive), name: .imeReady, object: nil)
    }

    deinit {
        CFNotificationCenterRemoveEveryObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque())
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        host = IMEStore.load()
        if !hasFullAccess { fallback = false }
        visible = true
        render()
        DispatchQueue.main.async { [weak self] in self?.receive() }
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        globe.isHidden = !needsInputModeSwitchKey
        receive()
    }

    override func viewWillDisappear(_ animated: Bool) {
        visible = false
        generation += 1
        repeatDelete?.invalidate()
        closeCapture()
        phase = .idle
        liveText = ""
        finalText = ""
        super.viewWillDisappear(animated)
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        if preview.bounds.width > 0, preview.bounds.width != previewWidth {
            previewWidth = preview.bounds.width
            previewNeedsBottom = true
        }
        if voice.bounds.width > 0 {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            gradient.frame = voice.bounds
            gradient.cornerRadius = voice.layer.cornerRadius
            voice.layer.shadowPath = UIBezierPath(roundedRect: voice.bounds, cornerRadius: voice.layer.cornerRadius).cgPath
            CATransaction.commit()
        }
        if previewNeedsBottom {
            scrollPreviewToBottom()
        }
    }

    private func render(_ message: String? = nil) {
        let recording = phase == .recording
        let waiting = phase == .processing || phase == .opening
        let needsGuide = !hasFullAccess || host == nil || (fallback && phase == .idle)
        attention = needsGuide || (!waiting && pending == nil && phase == .idle && message != nil)
        globe.isHidden = !needsInputModeSwitchKey
        name.text = host?["hostName"] as? String ?? "Mypeless"
        status.text = pending != nil ? "待插入" : message ?? statusTitle(recording: recording, needsGuide: needsGuide)
        status.textColor = attention ? Palette.warning : Palette.secondary
        guide.setImage(UIImage(systemName: fallback ? "mic.fill" : hasFullAccess ? "desktopcomputer" : "lock.fill"), for: .normal)
        guide.setTitle("  打开主 App", for: .normal)
        guide.accessibilityLabel = !hasFullAccess ? "打开主 App，键盘需完全访问" : host == nil ? "打开主 App 选择 Mac" : "打开主 App 录音"
        guide.isHidden = !needsGuide
        voice.isHidden = needsGuide
        wave.isHidden = !recording || (web == nil && sharedID == nil)
        if !recording { heights.forEach { $0.constant = 5 } }
        polishKey.isEnabled = phase == .idle && hasFullAccess && host != nil && pending == nil
        polishKey.alpha = polishKey.isEnabled ? 1 : 0.45
        voice.isEnabled = recording || (!waiting && pending == nil)
        voice.alpha = pending == nil || recording ? 1 : 0.45
        guide.isEnabled = pending == nil
        refreshLayers()
        dot.backgroundColor = attention ? Palette.amber : accent
        insert.isHidden = pending == nil
        discard.isHidden = pending == nil
        let interrupted = recording && web == nil && sharedID == nil && !audio.isEmpty
        let symbol = UIImage(systemName: recording ? "stop.fill" : "mic.fill",
                             withConfiguration: UIImage.SymbolConfiguration(pointSize: 17, weight: .semibold))
        voice.setImage(waiting ? nil : symbol, for: .normal)
        let title = waiting ? nil : interrupted ? "发送" : recording ? "停止" : "听写"
        voice.setTitle(title.map { "  " + $0 }, for: .normal)
        voice.setTitleColor(.white, for: .normal)
        voice.titleLabel?.font = .systemFont(ofSize: 16, weight: .semibold)
        if waiting { spinner.startAnimating() } else { spinner.stopAnimating() }
        voice.accessibilityLabel = interrupted ? "发送已录部分" : waiting ? "正在处理" : recording ? "停止录音并上屏" : "开始语音输入"
        updatePreview(message, recording: recording, waiting: waiting, needsGuide: needsGuide)
    }

    private func statusTitle(recording: Bool, needsGuide: Bool) -> String {
        if needsGuide { return "需要设置" }
        if recording { return "录音中 · " + (sharedID == nil ? "本机" : "共享") }
        if phase == .opening { return "正在连接" }
        if phase == .processing { return "正在处理" }
        return "已就绪"
    }

    private func updatePreview(_ message: String?, recording: Bool, waiting: Bool, needsGuide: Bool) {
        if let pending {
            setPreview(pending, tone: .final)
            return
        }
        if !liveText.isEmpty, phase != .idle, pending == nil {
            setPreview(liveText, tone: phase == .recording ? .live : .preview)
            return
        }
        if let message, !waiting, phase == .idle {
            setPreview(message, tone: message == "就绪" || message == "已就绪" ? .placeholder : .feedback)
            return
        }
        if needsGuide {
            setPreview(!hasFullAccess ? "开启完全访问后，本键盘即可直接语音输入，并在原输入框安全预览与替换文字。"
                        : host == nil ? "请先打开主 App 并选择一台 Mac，再返回键盘开始语音输入。"
                        : "本机录音暂不可用，可点按主操作打开主 App 录音。", tone: .placeholder)
            return
        }
        if recording, liveText.isEmpty, let message, !Self.isClock(message) {
            setPreview(message, tone: .feedback)
            return
        }
        if recording {
            setPreview(liveText.isEmpty ? "正在聆听，请开始说话…" : liveText,
                       tone: liveText.isEmpty ? .placeholder : .live)
            return
        }
        if phase == .opening {
            setPreview(message ?? "正在连接 Mac…", tone: .placeholder)
            return
        }
        if phase == .processing {
            setPreview(message ?? "正在处理…", tone: .placeholder)
            return
        }
        if !finalText.isEmpty {
            setPreview(finalText, tone: .final)
            return
        }
        setPreview(message ?? "轻点下方语音按钮开始听写\n转写会实时显示在这里，长文本可上下滚动查看。",
                   tone: message == nil ? .placeholder : .feedback)
    }

    private enum PreviewTone { case placeholder, live, preview, final, feedback }

    private func setPreview(_ text: String, tone: PreviewTone) {
        let signature = "\(tone):\(text)"
        if signature == previewSignature { return }
        previewSignature = signature
        let font: UIFont
        let color: UIColor
        switch tone {
        case .placeholder:
            font = .systemFont(ofSize: 15, weight: .regular)
            color = Palette.placeholder
        case .live:
            font = .systemFont(ofSize: 16, weight: .regular)
            color = Palette.primary
        case .preview:
            font = .systemFont(ofSize: 16, weight: .regular)
            color = Palette.secondary
        case .final:
            font = .systemFont(ofSize: 16, weight: .medium)
            color = Palette.primary
        case .feedback:
            font = .systemFont(ofSize: 15, weight: .medium)
            color = Palette.warning
        }
        let paragraph = NSMutableParagraphStyle()
        paragraph.lineSpacing = 3
        paragraph.lineBreakMode = .byWordWrapping
        preview.textColor = color
        preview.attributedText = NSAttributedString(string: text, attributes: [
            .font: font,
            .foregroundColor: color,
            .paragraphStyle: paragraph
        ])
        preview.accessibilityLabel = text
        previewNeedsBottom = true
        if preview.bounds.width > 0, preview.bounds.height > 0 { scrollPreviewToBottom() }
    }

    private static func isClock(_ message: String) -> Bool {
        message.hasPrefix("共享音频") || (message.count == 5 && message.dropFirst(2).first == ":")
    }

    private func scrollPreviewToBottom() {
        let height = preview.bounds.height
        guard height > 1 else { return }
        preview.layoutIfNeeded()
        let inset = preview.adjustedContentInset
        let target = max(-inset.top, preview.contentSize.height + inset.bottom - height)
        if abs(preview.contentOffset.y - target) < 1 {
            previewNeedsBottom = false
            return
        }
        preview.setContentOffset(CGPoint(x: 0, y: target), animated: false)
        previewNeedsBottom = abs(preview.contentOffset.y - target) >= 1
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
        preview.indicatorStyle = traitCollection.userInterfaceStyle == .dark ? .white : .black
        previewSignature = ""
        refreshLayers()
        render()
    }

    private func refreshLayers() {
        let dark = traitCollection.userInterfaceStyle == .dark
        let guideColor = fallback ? Palette.mint : Palette.amber
        guide.tintColor = guideColor
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        defer { CATransaction.commit() }
        for item in [header, previewCard, statusPill, guide, discard, globe, polishKey, enter, delete] {
            var border = Palette.border
            if item === guide { border = guideColor.withAlphaComponent(0.55) }
            if item === polishKey && polishKey.isEnabled { border = Palette.indigo.withAlphaComponent(0.36) }
            if item === previewCard {
                let tone: UIColor = pending != nil ? Palette.mint : attention ? Palette.amber : phase == .idle ? Palette.border : accent
                border = phase == .idle && pending == nil && !attention ? Palette.border : tone.withAlphaComponent(0.55)
            }
            item.layer.borderWidth = item === previewCard && (pending != nil || phase != .idle || attention) ? 1 : 0.5
            item.layer.borderColor = border.resolvedColor(with: traitCollection).cgColor
            item.layer.shadowColor = Palette.rgb(0x0f172a).cgColor
            item.layer.shadowOpacity = item === previewCard ? (dark ? 0 : 0.04)
                : item === statusPill || item === header ? 0 : (dark ? 0 : 0.08)
            item.layer.shadowOffset = CGSize(width: 0, height: 2)
            item.layer.shadowRadius = item === previewCard ? 5 : 3
        }
        let end: Int
        switch phase {
        case .idle: end = 0x059669
        case .recording: end = 0xe11d48
        case .opening, .processing: end = 0x4f46e5
        }
        voice.layer.shadowColor = accent.cgColor
        voice.layer.shadowOpacity = dark ? 0.30 : 0.20
        gradient.colors = [accent.cgColor, Palette.rgb(end).cgColor]
        let statusTone = attention ? Palette.amber : accent
        statusPill.backgroundColor = statusTone.withAlphaComponent(dark ? 0.22 : 0.14)
    }

    @objc private func erase() { textDocumentProxy.deleteBackward() }
    @objc private func newline() { textDocumentProxy.insertText("\n") }
    @objc private func nextKeyboard() { advanceToNextInputMode() }
    @objc private func holdDelete(_ gesture: UILongPressGestureRecognizer) {
        switch gesture.state {
        case .began:
            erase()
            repeatDelete = Timer.scheduledTimer(withTimeInterval: 0.085, repeats: true) { [weak self] _ in self?.erase() }
        case .ended, .cancelled, .failed: repeatDelete?.invalidate()
        default: break
        }
    }

    // Only a digest crosses the process boundary. Missing context requires confirmation.
    private var fingerprint: String? {
        let proxy = textDocumentProxy
        let before = proxy.documentContextBeforeInput, after = proxy.documentContextAfterInput
        guard proxy.selectedText?.isEmpty != false, before != nil || after != nil,
              let data = try? JSONEncoder().encode([proxy.documentIdentifier.uuidString, before, after]) else { return nil }
        return Data(SHA256.hash(data: data)).base64EncodedString()
    }

    @objc private func receive() {
        guard visible, view.window != nil, phase == .idle, pending == nil,
              let item = IMEStore.take("result", within: 300), let text = item["value"] as? String else { return }
        deliver(text, context: item["context"] as? String)
    }

    private func deliver(_ text: String, context: String?) {
        pending = text
        if let context, context == fingerprint { accept() } else { render() }
    }

    @objc private func accept() {
        guard let pending, textDocumentProxy.selectedText?.isEmpty != false else { return }
        if phase == .recording { closeCapture(); phase = .idle }
        textDocumentProxy.insertText(pending)
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        reject()
    }

    @objc private func reject() {
        if phase == .recording { closeCapture(); phase = .idle }
        pending = nil
        finalText = ""
        render()
    }

    private var canReplaceLiveText: Bool {
        let proxy = textDocumentProxy
        guard !detached, proxy.documentIdentifier == documentID,
              proxy.selectedText?.isEmpty != false else { return false }
        if liveText.isEmpty { return origin != nil && origin == fingerprint }
        return proxy.documentContextAfterInput == originalAfter &&
            proxy.documentContextBeforeInput?.hasSuffix(liveText) == true
    }

    private func applyTranscript(_ text: String, final: Bool) {
        let proxy = textDocumentProxy
        guard canReplaceLiveText else {
            detached = true
            pending = text
            render()
            return
        }
        if text != liveText {
            for _ in 0..<liveText.count { proxy.deleteBackward() }
            proxy.insertText(text)
            liveText = text
        }
        if final {
            finalText = text
            UIImpactFeedbackGenerator(style: .light).impactOccurred()
            render()
        } else {
            setPreview(text, tone: .live)
        }
    }

    private func requestPreview() {
        guard previewTask == nil, let host,
              Date().timeIntervalSince(lastPreview) >= (sharedID == nil ? 1.2 : 1) else { return }
        if let id = sharedID {
            lastPreview = Date()
            previewTask = IMECompute().shared(host, "preview", id: id) { [weak self] result in
                guard let self, self.sharedID == id, self.phase == .recording else { return }
                self.previewTask = nil
                guard let result, self.hasFullAccess else { return }
                self.lastChunk = Date()
                self.updateWave(result["rms"] as? Double ?? 0)
                if let text = result["text"] as? String, !text.isEmpty { self.applyTranscript(text, final: false) }
                if result["active"] as? Bool == false { self.dictate() }
            }
            return
        }
        guard audio.count > previewBytes, let page = web else { return }
        previewBytes = audio.count
        lastPreview = Date()
        previewTask = IMECompute().send(host, audio: audio, preview: true) { [weak self, weak page] text in
            guard let self, let page, self.web === page, self.phase == .recording else { return }
            self.previewTask = nil
            if let text, self.hasFullAccess { self.applyTranscript(text, final: false) }
        }
    }

    @objc private func polish() {
        guard let text = textDocumentProxy.documentContextBeforeInput, !text.isEmpty, fingerprint != nil else {
            fail("请将光标移到文字末尾")
            return
        }
        liveText = ""
        origin = fingerprint
        submit(text: text)
    }

    private func submit(text: String? = nil, pcm: Data? = nil, shared: String? = nil) {
        guard let host, hasFullAccess else { fail("请检查完全访问权限"); return }
        let current = generation, context = origin
        let lastPending = pending
        pending = nil
        phase = .processing
        render(text == nil ? "Mac 转写中…" : "AI 润色中…")
        let complete: (String?) -> Void = { [weak self] result in
            guard let self, self.generation == current else { return }
            self.phase = .idle
            guard let result else { self.pending = lastPending; self.fail("请检查 Mac 连接"); return }
            if let text {
                guard context == self.fingerprint else { self.fail("光标已变，未替换"); return }
                for _ in text { self.textDocumentProxy.deleteBackward() }
                self.pending = result
                self.accept()
            } else { self.applyTranscript(result, final: true) }
        }
        if let shared {
            IMECompute().shared(host, "stop", id: shared) { response in
                guard let text = response?["text"] as? String, !text.isEmpty else { complete(nil); return }
                complete(text)
            }
        } else { IMECompute().send(host, text: text, audio: pcm, done: complete) }
    }

    private func fail(_ reason: String) {
        UINotificationFeedbackGenerator().notificationOccurred(.error)
        phase = .idle
        render(reason)
    }

    @objc private func openApp() {
        var route = "confirm-dictation"
        if let device = host?["deviceID"] as? String {
            do {
                try IMEStore.save(["value": device, "context": fingerprint ?? "", "time": Date().timeIntervalSince1970], account: "request")
                route = "dictate"
            } catch { route = "confirm-dictation" }
        }
        guard let url = URL(string: "mypeless-remote://" + route) else { return }
        status.text = "未跳转请手动打开主 App"
        guard let extensionContext else { openViaResponder(url); return }
        extensionContext.open(url) { [weak self] opened in
            if !opened { DispatchQueue.main.async { self?.openViaResponder(url) } }
        }
    }

    private func openViaResponder(_ url: URL) {
        var responder: UIResponder? = self
        let selector = NSSelectorFromString("openURL:options:completionHandler:")
        typealias Open = @convention(c) (AnyObject, Selector, NSURL, NSDictionary, AnyObject?) -> Void
        while let current = responder {
            if current.responds(to: selector), let method = current.method(for: selector) {
                unsafeBitCast(method, to: Open.self)(current, selector, url as NSURL, [:], nil)
                return
            }
            responder = current.next
        }
    }

    @objc private func dictate() {
        guard hasFullAccess, let host else { degrade(); return }
        if phase == .recording {
            let pcm = audio, id = sharedID
            sharedID = nil // stop consumes the session
            closeCapture()
            submit(pcm: pcm, shared: id)
            return
        }
        guard phase == .idle else { return }
        origin = fingerprint
        documentID = textDocumentProxy.documentIdentifier
        originalAfter = textDocumentProxy.documentContextAfterInput
        detached = false
        liveText = ""
        finalText = ""
        previewBytes = 0
        phase = .opening
        render("正在连接 Mac…")
        let current = generation
        IMECompute().shared(host, "start") { [weak self] result in
            let id = result?["sessionId"] as? String
            guard let self, self.generation == current, self.phase == .opening, self.hasFullAccess else {
                if let id { IMECompute().shared(host, "cancel", id: id) }
                if let self, self.generation == current { self.fail("请检查完全访问权限") }
                return
            }
            guard let shared = result?["shared"] as? Bool else { self.fail("请检查 Mac 连接"); return }
            guard shared else { self.openCapture(); return }
            guard let id, !id.isEmpty else { self.fail("请检查 Mac 连接"); return }
            self.sharedID = id
            self.started = Date()
            self.lastPreview = self.started
            self.lastChunk = self.started
            self.phase = .recording
            self.clock = Timer.scheduledTimer(withTimeInterval: 0.25, repeats: true) { [weak self] _ in self?.tick() }
            UIImpactFeedbackGenerator(style: .medium).impactOccurred()
            self.render("共享音频 · 00:00")
        }
    }

    private func openCapture() {
        IMEStore.notifyCapture(true)
        render("正在打开麦克风…")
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
        clock = Timer.scheduledTimer(withTimeInterval: 0.25, repeats: true) { [weak self] _ in self?.tick() }
    }

    private func tick() {
        let elapsed = Int(Date().timeIntervalSince(started))
        if phase == .opening {
            if elapsed >= 15 { degrade("麦克风启动超时") }
        } else if sharedID != nil && Date().timeIntervalSince(lastChunk) > 9 {
            dictate()
        } else if (sharedID == nil && Date().timeIntervalSince(lastChunk) > 6) || !hasFullAccess {
            degrade("录音流中断")
        } else if elapsed >= 60 { dictate() }
        else {
            if !detached, !liveText.isEmpty, !canReplaceLiveText {
                detached = true
                pending = liveText
                render()
            }
            requestPreview()
            status.text = (sharedID == nil ? "录音中 · " : "共享 · ") +
                String(format: "%02d:%02d", elapsed / 60, elapsed % 60)
        }
    }

    private func closeCapture() {
        clock?.invalidate()
        if let sharedID, let host { IMECompute().shared(host, "cancel", id: sharedID) }
        sharedID = nil
        previewTask?.cancel()
        previewTask = nil
        let wasCapturing = web != nil
        web?.configuration.userContentController.removeScriptMessageHandler(forName: "capture")
        web?.evaluateJavaScript("window.finish?.()")
        web?.stopLoading()
        web?.removeFromSuperview()
        web = nil
        if wasCapturing { IMEStore.notifyCapture(false) }
        audio = Data()
    }

    private func degrade(_ reason: String = "键盘录音不可用") {
        // Keep captured speech available for an explicit tap to send.
        if phase == .recording, !audio.isEmpty, hasFullAccess {
            let saved = audio
            closeCapture()
            audio = saved
            render("录音中断，轻点发送已录部分")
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
            degrade(err.contains("NotAllowed") ? "麦克风权限被拒，请在设置中允许" : "键盘录音不可用 (\(err))")
            return
        }
        guard let encoded = chunk["pcm"] as? String,
              let bytes = Data(base64Encoded: encoded), !bytes.isEmpty, bytes.count.isMultiple(of: 2),
              let rms = chunk["rms"] as? Double, rms.isFinite else { degrade(); return }
        lastChunk = Date()
        if phase == .opening {
            phase = .recording
            started = lastChunk
            lastPreview = lastChunk
            IMEStore.notifyCapture(true)
            UIImpactFeedbackGenerator(style: .medium).impactOccurred()
            render("00:00")
        }
        audio.append(bytes.prefix(60 * 32000 - audio.count))
        updateWave(rms)
        if audio.count >= 60 * 32000 { dictate() }
    }

    private func updateWave(_ rms: Double) {
        let peaks: [CGFloat] = [4, 8, 12, 7, 5]
        let level = CGFloat(min(1, max(0, rms) * 9))
        for (i, h) in heights.enumerated() {
            let current = h.constant
            h.constant = current + (3 + level * peaks[i] - current) * 0.38
        }
        UIView.animate(withDuration: 0.08, delay: 0, options: .beginFromCurrentState) { self.wave.layoutIfNeeded() }
    }

    // No external resources. WebKit may deny capture even with Full Access.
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
      let offset = 0;
      node.onaudioprocess = e => {
        if (ended) return;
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
}
