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
    private let top = UIStackView(), ring = UIView()
    private let enter = Key(), delete = Key()
    private let dot = UIView(), name = UILabel(), status = UILabel(), hint = UILabel()
    private let voice = Key(), guide = Key(), globe = Key(), polishKey = Key()
    private let insert = Key(), discard = Key(), spinner = UIActivityIndicatorView(style: .medium)
    private let gradient = CAGradientLayer(), halo = UIView()
    private let wave = UIStackView()
    private var heights: [NSLayoutConstraint] = []

    private func key(_ button: Key, _ symbol: String, _ label: String, _ action: Selector) {
        button.setImage(UIImage(systemName: symbol), for: .normal)
        button.accessibilityLabel = label
        button.isTool = true
        button.tintColor = button === polishKey ? Palette.indigo : Palette.primary
        button.backgroundColor = Palette.surface
        button.layer.cornerRadius = 12
        button.addTarget(self, action: action, for: .touchUpInside)
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = Palette.canvas
        let height = view.heightAnchor.constraint(equalToConstant: 248)
        height.priority = .defaultHigh
        height.isActive = true
        [dot, name, status, insert, discard].forEach { top.addArrangedSubview($0) }
        top.alignment = .center
        top.spacing = 7
        top.backgroundColor = Palette.surface
        top.layer.cornerRadius = 19
        top.isLayoutMarginsRelativeArrangement = true
        top.directionalLayoutMargins = .init(top: 0, leading: 12, bottom: 0, trailing: 10)
        dot.layer.cornerRadius = 3.5
        name.textColor = Palette.primary
        name.font = .systemFont(ofSize: 13, weight: .semibold)
        name.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        status.font = .monospacedDigitSystemFont(ofSize: 13, weight: .medium)
        status.textAlignment = .right
        status.textColor = Palette.secondary
        insert.setTitle("   插入   ", for: .normal)
        insert.titleLabel?.font = .boldSystemFont(ofSize: 14)
        insert.backgroundColor = Palette.mint
        insert.setTitleColor(Palette.rgb(0x042f2e), for: .normal)
        insert.layer.cornerRadius = 14
        insert.addTarget(self, action: #selector(accept), for: .touchUpInside)
        discard.setImage(UIImage(systemName: "xmark.circle.fill"), for: .normal)
        discard.tintColor = Palette.secondary
        discard.accessibilityLabel = "放弃"
        discard.addTarget(self, action: #selector(reject), for: .touchUpInside)

        let stage = UIView()
        for item in [halo, ring, voice, spinner, hint, wave, guide] {
            item.translatesAutoresizingMaskIntoConstraints = false
            stage.addSubview(item)
        }
        halo.layer.cornerRadius = 48
        ring.layer.cornerRadius = 42
        ring.layer.borderWidth = 1
        voice.layer.cornerRadius = 39
        voice.layer.shadowRadius = 12
        voice.layer.shadowOffset = CGSize(width: 0, height: 3)
        gradient.frame = CGRect(x: 0, y: 0, width: 78, height: 78)
        gradient.cornerRadius = 39
        gradient.endPoint = CGPoint(x: 0.8, y: 1)
        gradient.startPoint = CGPoint(x: 0.2, y: 0)
        voice.layer.shadowPath = UIBezierPath(ovalIn: gradient.frame).cgPath
        voice.layer.insertSublayer(gradient, at: 0)
        voice.tintColor = .white
        voice.addTarget(self, action: #selector(dictate), for: .touchUpInside)
        spinner.color = .white
        spinner.isUserInteractionEnabled = false
        hint.font = .systemFont(ofSize: 13, weight: .medium)
        hint.textColor = Palette.secondary
        guide.backgroundColor = Palette.surface
        guide.setTitleColor(Palette.primary, for: .normal)
        guide.titleLabel?.font = .systemFont(ofSize: 15, weight: .semibold)
        guide.layer.cornerRadius = 16
        guide.titleLabel?.numberOfLines = 2
        guide.titleLabel?.textAlignment = .center
        guide.addTarget(self, action: #selector(openApp), for: .touchUpInside)
        wave.alignment = .center
        wave.spacing = 4
        for _ in 0..<5 {
            let bar = UIView()
            bar.backgroundColor = Palette.coral
            bar.layer.cornerRadius = 2
            wave.addArrangedSubview(bar)
            bar.widthAnchor.constraint(equalToConstant: 4).isActive = true
            let h = bar.heightAnchor.constraint(equalToConstant: 5)
            h.isActive = true
            heights.append(h)
        }
        key(globe, "globe", "切换键盘", #selector(nextKeyboard))
        key(polishKey, "sparkles", "AI 润色", #selector(polish))
        polishKey.setTitle(" 润色", for: .normal)
        polishKey.setTitleColor(Palette.primary, for: .normal)
        polishKey.titleLabel?.font = .systemFont(ofSize: 14, weight: .medium)
        key(enter, "return", "换行", #selector(newline))
        key(delete, "delete.left", "退格", #selector(erase))
        delete.addGestureRecognizer(UILongPressGestureRecognizer(target: self, action: #selector(holdDelete(_:))))
        let tools = UIStackView(arrangedSubviews: [globe, polishKey, enter, delete])
        tools.distribution = .fillEqually
        tools.spacing = 8
        let panel = UIStackView(arrangedSubviews: [top, stage, tools])
        panel.axis = .vertical
        panel.spacing = 10
        panel.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(panel)
        let safe = view.safeAreaLayoutGuide
        NSLayoutConstraint.activate([
            panel.leadingAnchor.constraint(equalTo: safe.leadingAnchor, constant: 12),
            panel.trailingAnchor.constraint(equalTo: safe.trailingAnchor, constant: -12),
            panel.topAnchor.constraint(equalTo: safe.topAnchor, constant: 8),
            panel.bottomAnchor.constraint(equalTo: safe.bottomAnchor, constant: -8),
            top.heightAnchor.constraint(equalToConstant: 38), tools.heightAnchor.constraint(equalToConstant: 44),
            dot.widthAnchor.constraint(equalToConstant: 7), dot.heightAnchor.constraint(equalToConstant: 7),
            insert.heightAnchor.constraint(equalToConstant: 28),
            ring.centerXAnchor.constraint(equalTo: voice.centerXAnchor), ring.centerYAnchor.constraint(equalTo: voice.centerYAnchor),
            ring.widthAnchor.constraint(equalToConstant: 84), ring.heightAnchor.constraint(equalToConstant: 84),
            voice.widthAnchor.constraint(equalToConstant: 78), voice.heightAnchor.constraint(equalToConstant: 78),
            voice.centerXAnchor.constraint(equalTo: stage.centerXAnchor),
            voice.centerYAnchor.constraint(equalTo: stage.centerYAnchor, constant: -12),
            halo.centerXAnchor.constraint(equalTo: voice.centerXAnchor), halo.centerYAnchor.constraint(equalTo: voice.centerYAnchor),
            halo.widthAnchor.constraint(equalToConstant: 96), halo.heightAnchor.constraint(equalToConstant: 96),
            spinner.centerXAnchor.constraint(equalTo: voice.centerXAnchor), spinner.centerYAnchor.constraint(equalTo: voice.centerYAnchor),
            hint.centerXAnchor.constraint(equalTo: stage.centerXAnchor), hint.topAnchor.constraint(equalTo: voice.bottomAnchor, constant: 10),
            wave.leadingAnchor.constraint(equalTo: voice.trailingAnchor, constant: 22), wave.centerYAnchor.constraint(equalTo: voice.centerYAnchor),
            guide.centerXAnchor.constraint(equalTo: stage.centerXAnchor), guide.centerYAnchor.constraint(equalTo: stage.centerYAnchor),
            guide.widthAnchor.constraint(equalTo: stage.widthAnchor, multiplier: 0.94), guide.heightAnchor.constraint(equalToConstant: 64)
        ])
        NotificationCenter.default.addObserver(self, selector: #selector(updatePulse),
                                               name: UIAccessibility.reduceMotionStatusDidChangeNotification, object: nil)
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
        updatePulse()
        super.viewWillDisappear(animated)
    }

    private func render(_ message: String? = nil) {
        let recording = phase == .recording, waiting = phase == .processing || phase == .opening
        let needsGuide = !hasFullAccess || host == nil || (fallback && phase == .idle)
        globe.isHidden = !needsInputModeSwitchKey
        name.lineBreakMode = recording || pending != nil || phase == .processing ? .byTruncatingHead : .byTruncatingTail
        name.text = pending ?? ((recording || phase == .processing) && !liveText.isEmpty ? liveText : nil) ?? (host?["hostName"] as? String ?? "Mypeless")
        insert.isHidden = pending == nil
        discard.isHidden = pending == nil
        status.isHidden = pending != nil
        status.text = message ?? (needsGuide ? "需要设置" : "就绪")
        guide.isHidden = !needsGuide
        guide.setImage(UIImage(systemName: fallback ? "mic.fill" : hasFullAccess ? "desktopcomputer" : "lock.fill"), for: .normal)
        guide.setTitle("  " + (!hasFullAccess ? "打开主 App 录音 · 键盘需完全访问" : host == nil ? "打开主 App 选择 Mac" : "打开主 App 录音"), for: .normal)
        voice.isHidden = needsGuide
        halo.isHidden = needsGuide
        ring.isHidden = needsGuide
        hint.isHidden = needsGuide
        wave.isHidden = !recording
        if !recording { heights.forEach { $0.constant = 5 } }
        polishKey.isEnabled = phase == .idle && hasFullAccess && host != nil && pending == nil
        polishKey.alpha = polishKey.isEnabled ? 1 : 0.45
        voice.isEnabled = recording || (!waiting && pending == nil)
        guide.isEnabled = pending == nil
        refreshLayers()
        dot.backgroundColor = needsGuide || (phase == .idle && message != nil) ? Palette.amber : accent
        let config = UIImage.SymbolConfiguration(pointSize: recording ? 22 : 28, weight: .semibold)
        voice.setImage(waiting ? nil : UIImage(systemName: recording ? "stop.fill" : "mic.fill", withConfiguration: config), for: .normal)
        if waiting { spinner.startAnimating() } else { spinner.stopAnimating() }
        updatePulse()
        if waiting { hint.text = message }
        else if recording { hint.text = pending == nil ? "轻点完成并上屏" : "轻点结束录音" }
        else { hint.text = pending == nil ? "轻点开始语音" : "请在上方插入或放弃文本" }
        voice.accessibilityLabel = hint.text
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
        if isViewLoaded { refreshLayers() }
    }

    private func refreshLayers() {
        let dark = traitCollection.userInterfaceStyle == .dark
        let guideColor = fallback ? Palette.mint : Palette.amber
        guide.tintColor = guideColor
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        defer { CATransaction.commit() }
        for item in [top, guide, globe, polishKey, enter, delete] {
            var border = Palette.border
            if item === guide { border = guideColor.withAlphaComponent(0.55) }
            if item === polishKey && polishKey.isEnabled { border = Palette.indigo.withAlphaComponent(0.36) }
            item.layer.borderWidth = 0.5
            item.layer.borderColor = border.resolvedColor(with: traitCollection).cgColor
            item.layer.shadowColor = Palette.rgb(0x0f172a).cgColor
            item.layer.shadowOpacity = dark ? 0 : 0.08
            item.layer.shadowOffset = CGSize(width: 0, height: 2)
            item.layer.shadowRadius = 3
        }
        let end: Int, opacity: CGFloat
        switch phase {
        case .idle: (end, opacity) = (0x059669, 0.16)
        case .recording: (end, opacity) = (0xe11d48, 0.18)
        case .opening, .processing: (end, opacity) = (0x4f46e5, 0.22)
        }
        halo.backgroundColor = accent.withAlphaComponent(opacity)
        ring.layer.borderColor = accent.withAlphaComponent(0.55).cgColor
        voice.layer.shadowColor = accent.cgColor
        voice.layer.shadowOpacity = dark ? 0.30 : 0.20
        gradient.colors = [accent.cgColor, Palette.rgb(end).cgColor]
    }

    @objc private func updatePulse() {
        guard phase != .idle, !halo.isHidden, !UIAccessibility.isReduceMotionEnabled else {
            halo.layer.removeAnimation(forKey: "pulse")
            return
        }
        if halo.layer.animation(forKey: "pulse") == nil {
            let pulse = CABasicAnimation(keyPath: "opacity")
            pulse.fromValue = 0.35
            pulse.toValue = 1
            pulse.duration = 0.8
            pulse.autoreverses = true
            pulse.repeatCount = .infinity
            halo.layer.add(pulse, forKey: "pulse")
        }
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
            UIImpactFeedbackGenerator(style: .light).impactOccurred()
            render()
        } else { name.text = text }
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
            status.text = (sharedID == nil ? "" : "共享音频 · ") + String(format: "%02d:%02d", elapsed / 60, elapsed % 60)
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
        for (i, h) in heights.enumerated() {
            let target = 5 + min(1, rms * 9) * [10, 23, 34, 20, 12][i]
            h.constant += (target - h.constant) * 0.38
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
