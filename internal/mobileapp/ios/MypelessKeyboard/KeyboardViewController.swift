import CryptoKit
import UIKit
import WebKit

enum Palette {
    static func rgb(_ value: Int) -> UIColor {
        UIColor(red: CGFloat(value >> 16) / 255, green: CGFloat((value >> 8) & 255) / 255,
                blue: CGFloat(value & 255) / 255, alpha: 1)
    }

    static func adaptive(_ light: Int, _ dark: Int) -> UIColor {
        UIColor { trait in rgb(trait.userInterfaceStyle == .dark ? dark : light) }
    }

    static let canvas = adaptive(0xe5e8ee, 0x16191f)
    static let surface = adaptive(0xffffff, 0x22262e)
    static let pressed = adaptive(0xdbe1ea, 0x2e333e)
    static let primary = adaptive(0x0f172a, 0xf2f4f8)
    static let secondary = adaptive(0x5c677d, 0x9aa3b2)
    static let border = UIColor { trait in
        trait.userInterfaceStyle == .dark ? rgb(0xffffff).withAlphaComponent(0.09) : rgb(0x0f172a).withAlphaComponent(0.07)
    }
    static let divider = UIColor { trait in
        trait.userInterfaceStyle == .dark ? rgb(0xffffff).withAlphaComponent(0.14) : rgb(0x0f172a).withAlphaComponent(0.12)
    }
    static let candidatePressed = UIColor { trait in
        trait.userInterfaceStyle == .dark ? rgb(0xffffff).withAlphaComponent(0.16) : rgb(0x0f172a).withAlphaComponent(0.09)
    }
    static let candidatePrimary = UIColor { trait in
        trait.userInterfaceStyle == .dark ? rgb(0xffffff).withAlphaComponent(0.09) : rgb(0xffffff).withAlphaComponent(0.76)
    }
    static let micFill = adaptive(0xebf9f3, 0x1c2e2b)
    static let micPressed = adaptive(0xd4f2e5, 0x243d38)
    static let placeholder = adaptive(0x6e7b91, 0x8e98a8)
    static let warning = adaptive(0xb45309, 0xfdba74)
    static let mint = rgb(0x34d399), coral = rgb(0xfb7185), indigo = rgb(0x818cf8), amber = rgb(0xfbbf24)
}

private class Key: UIButton {
    var isTool = false
    var normalFill: UIColor = Palette.surface { didSet { if isTool && !isHighlighted { backgroundColor = normalFill } } }
    var pressedFill: UIColor = Palette.pressed
    override var isHighlighted: Bool {
        didSet {
            if isTool { backgroundColor = isHighlighted ? pressedFill : normalFill }
            guard !UIAccessibility.isReduceMotionEnabled else { transform = .identity; return }
            UIView.animate(withDuration: isHighlighted ? 0.10 : 0.22, delay: 0,
                           usingSpringWithDamping: 0.76, initialSpringVelocity: 0,
                           options: [.beginFromCurrentState, .allowUserInteraction]) {
                self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.95, y: 0.95) : .identity
            }
        }
    }
}

// The stack resizes the key as actions appear. A backing gradient always
// follows the final bounds and stays behind the symbol and title.
private final class VoiceKey: Key {
    override class var layerClass: AnyClass { CAGradientLayer.self }
    var gradient: CAGradientLayer { layer as! CAGradientLayer }
}

// A keyboard extension must not let the preview become first responder, or it
// steals the host field and can summon a nested keyboard.
private final class TranscriptView: UITextView {
    override var canBecomeFirstResponder: Bool { false }
    @discardableResult override func becomeFirstResponder() -> Bool { false }
}

// Actor isolation serializes page-cache access, even when a keystroke cancels a query.
private actor PinyinWorker {
    private lazy var base: MPYFile? = Bundle.main.url(forResource: "base-zh", withExtension: "pack").flatMap {
        try? MPYFile(url: $0, personal: false, bundled: true)
    }
    private var personal: MPYFile?
    private var edit: Int?

    func release(before revision: Int) {
        if let edit, edit < revision { personal = nil }
    }

    func query(_ session: PinyinSession, edit: Int, shared: Bool) throws -> [PinyinCandidate] {
        try Task.checkCancellation()
        if self.edit != edit || !shared {
            personal = nil
            self.edit = edit
            if shared { personal = try? IMEPackStore().snapshot() }
        }
        try Task.checkCancellation()
        let decoder = PinyinDecoder(base: base, personal: personal)
        if session.raw.isEmpty {
            return session.previous.isEmpty ? [] : try decoder.next(session.previous, generation: session.generation)
        }
        return try decoder.decode(session.raw, previous: session.previous, generation: session.generation)
    }
}

final class KeyboardViewController: UIInputViewController, WKScriptMessageHandler, WKNavigationDelegate, WKUIDelegate {
    private enum Phase { case idle, opening, recording, processing }
    private var phase = Phase.idle
    private var host: [String: Any]?
    private var hosts = [[String: Any]]()
    private var routes = [IMEEndpoint]()
    private var choice: Int?
    private var route: IMEEndpoint? { routes.first { choice == nil || $0.index == choice } }
    private var discovery: IMERouteTask?
    private var submission: IMERouteTask?
    private var retry: Timer?
    private var expiry: Timer?
    private var buffered: Data?
    private var reachedLimit = false
    private let chevron = UIImageView()
    private var picker: UIScrollView? {
        didSet { chevron.image = UIImage(systemName: picker == nil ? "chevron.down" : "chevron.up") }
    }
    private var pending: String?
    private var fallback = false
    private var generation = 0
    private var origin: String?
    private var liveText = ""
    private var sharedID: String?
    private var previewTask: IMERouteTask?
    private var previewBytes = 0
    private var lastPreview = Date()
    private var web: WKWebView?
    private var audio = Data()
    private var clock: Timer?
    private var started = Date()
    private var lastChunk = Date()
    private var visible = false
    private var previewSignature = ""
    private var previewNeedsBottom = false
    private var attention = false
    private let header = UIStackView(), identity = UIStackView()
    private let previewCard = UIView(), preview = TranscriptView()
    private let actions = UIStackView(), body = UIView(), grid = KeyboardGrid()
    private let microphone = Key(), hideKey = Key(), back = Key()
    private let voicePanel = UIStackView()
    private let worker = PinyinWorker()
    private var session = PinyinSession()
    private var decoding: Task<Void, Never>?
    private var edit = 0
    private var document: UUID?
    private var cursor: String?
    private var hadAccess = false
    private var queued = [PinyinSession.Event]()
    private var showingVoice = false
    private var feedbackMessage: String?
    private var keyboardHeight: NSLayoutConstraint!
    private var toolbarHeight: NSLayoutConstraint!
    private let discard = Key(), insert = Key()
    private let dot = UIView(), name = UILabel(), status = UILabel()
    private let statusPill = UIView()
    private let voice = VoiceKey(), guide = Key(), polishKey = Key()
    private let spinner = UIActivityIndicatorView(style: .medium)
    private var gradient: CAGradientLayer { voice.gradient }
    private let wave = UIStackView()
    private var heights: [NSLayoutConstraint] = []
    private var previewWidth: CGFloat = 0

    private func toolKey(_ button: Key, _ symbol: String, _ title: String? = nil,
                         _ label: String, _ action: Selector) {
        let config = UIImage.SymbolConfiguration(pointSize: 15, weight: .medium)
        button.setImage(UIImage(systemName: symbol, withConfiguration: config), for: .normal)
        if let title {
            button.setTitle(" " + title, for: .normal)
            button.setTitleColor(Palette.primary, for: .normal)
            button.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        }
        button.accessibilityLabel = label
        button.isTool = true
        button.tintColor = button === polishKey ? Palette.indigo : Palette.primary
        button.normalFill = Palette.surface
        button.pressedFill = Palette.pressed
        button.backgroundColor = Palette.surface
        button.layer.cornerRadius = 11
        button.layer.cornerCurve = .continuous
        button.addTarget(self, action: action, for: .touchUpInside)
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = Palette.canvas
        keyboardHeight = view.heightAnchor.constraint(equalToConstant: 304)
        keyboardHeight.priority = UILayoutPriority(999)
        keyboardHeight.isActive = true
        grid.controller = self
        grid.send = { [weak self] event in self?.handle(event) }

        dot.layer.cornerRadius = 3.5
        identity.axis = .horizontal
        identity.alignment = .center
        identity.spacing = 7
        identity.addArrangedSubview(dot)
        identity.addArrangedSubview(name)
        chevron.image = UIImage(systemName: "chevron.down")
        chevron.preferredSymbolConfiguration = .init(pointSize: 11, weight: .semibold)
        chevron.tintColor = Palette.secondary
        identity.addArrangedSubview(chevron)
        header.isAccessibilityElement = true
        header.accessibilityTraits = .button
        header.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(toggleHosts)))
        name.textColor = Palette.primary
        name.font = .systemFont(ofSize: 13, weight: .semibold)
        name.lineBreakMode = .byTruncatingTail
        name.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        name.widthAnchor.constraint(greaterThanOrEqualToConstant: 0).isActive = true
        status.font = .monospacedDigitSystemFont(ofSize: 12, weight: .semibold)
        status.textAlignment = .center
        status.textColor = Palette.secondary
        status.lineBreakMode = .byTruncatingTail
        status.setContentCompressionResistancePriority(.defaultHigh, for: .horizontal)
        statusPill.backgroundColor = accent.withAlphaComponent(0.14)
        statusPill.layer.cornerRadius = 8
        statusPill.layer.cornerCurve = .continuous
        statusPill.addSubview(status)
        status.translatesAutoresizingMaskIntoConstraints = false
        let spacer = UIView()
        spacer.widthAnchor.constraint(greaterThanOrEqualToConstant: 0).isActive = true
        spacer.setContentHuggingPriority(.defaultLow, for: .horizontal)
        spacer.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        header.axis = .horizontal
        header.alignment = .center
        header.spacing = 8
        header.backgroundColor = Palette.surface
        header.layer.cornerRadius = 11
        header.layer.cornerCurve = .continuous
        header.isLayoutMarginsRelativeArrangement = true
        header.directionalLayoutMargins = .init(top: 0, leading: 10, bottom: 0, trailing: 6)
        header.addArrangedSubview(identity)
        header.addArrangedSubview(spacer)
        header.addArrangedSubview(statusPill)

        previewCard.backgroundColor = Palette.surface
        previewCard.layer.cornerRadius = 16
        previewCard.layer.cornerCurve = .continuous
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
        insert.layer.cornerRadius = 16
        insert.layer.cornerCurve = .continuous
        insert.addTarget(self, action: #selector(accept), for: .touchUpInside)
        discard.setImage(UIImage(systemName: "xmark",
                                withConfiguration: UIImage.SymbolConfiguration(pointSize: 13, weight: .semibold)),
                        for: .normal)
        discard.setTitle(" 放弃", for: .normal)
        discard.titleLabel?.font = .systemFont(ofSize: 14, weight: .semibold)
        discard.setTitleColor(Palette.secondary, for: .normal)
        discard.tintColor = Palette.secondary
        discard.normalFill = Palette.surface
        discard.pressedFill = Palette.pressed
        discard.backgroundColor = Palette.surface
        discard.layer.cornerRadius = 16
        discard.layer.cornerCurve = .continuous
        discard.isTool = true
        discard.accessibilityLabel = "放弃"
        discard.addTarget(self, action: #selector(reject), for: .touchUpInside)

        voice.layer.cornerRadius = 16
        voice.layer.cornerCurve = .continuous
        voice.layer.shadowRadius = 14
        voice.layer.shadowOffset = CGSize(width: 0, height: 4)
        gradient.endPoint = CGPoint(x: 0.8, y: 1)
        gradient.startPoint = CGPoint(x: 0.2, y: 0)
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
        guide.layer.cornerRadius = 16
        guide.layer.cornerCurve = .continuous
        guide.titleLabel?.numberOfLines = 2
        guide.titleLabel?.textAlignment = .center
        guide.addTarget(self, action: #selector(openApp), for: .touchUpInside)

        toolKey(microphone, "mic.fill", nil, "开始语音输入", #selector(startVoice))
        microphone.tintColor = Palette.adaptive(0x047857, 0x34d399)
        microphone.normalFill = Palette.micFill
        microphone.pressedFill = Palette.micPressed
        microphone.backgroundColor = Palette.micFill
        toolKey(polishKey, "sparkles", nil, "AI 润色选中或最近文字", #selector(polish))
        toolKey(hideKey, "keyboard.chevron.compact.down", nil, "收起键盘", #selector(hideKeyboard))
        toolKey(back, "keyboard", nil, "返回打字", #selector(reject))
        let toolbar = UIStackView(arrangedSubviews: [header, polishKey, microphone, back, hideKey])
        toolbar.spacing = 6
        for button in [polishKey, microphone, back, hideKey] {
            let width = button.widthAnchor.constraint(equalToConstant: 38)
            width.priority = UILayoutPriority(999)
            width.isActive = true
        }

        actions.axis = .horizontal
        actions.alignment = .fill
        actions.spacing = 8
        actions.addArrangedSubview(discard)
        actions.addArrangedSubview(guide)
        actions.addArrangedSubview(voice)
        actions.addArrangedSubview(insert)
        voicePanel.axis = .vertical
        voicePanel.spacing = 6
        voicePanel.addArrangedSubview(previewCard)
        voicePanel.addArrangedSubview(actions)
        for child in [grid, voicePanel] {
            body.addSubview(child)
            child.translatesAutoresizingMaskIntoConstraints = false
            NSLayoutConstraint.activate([
                child.topAnchor.constraint(equalTo: body.topAnchor),
                child.bottomAnchor.constraint(equalTo: body.bottomAnchor),
                child.leadingAnchor.constraint(equalTo: body.leadingAnchor),
                child.trailingAnchor.constraint(equalTo: body.trailingAnchor)
            ])
        }
        let panel = UIStackView(arrangedSubviews: [toolbar, body])
        panel.axis = .vertical
        panel.spacing = 4
        panel.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(panel)
        let safe = view.safeAreaLayoutGuide
        let previewMinimum = previewCard.heightAnchor.constraint(greaterThanOrEqualToConstant: 88)
        previewMinimum.priority = UILayoutPriority(rawValue: 250)
        toolbarHeight = toolbar.heightAnchor.constraint(equalToConstant: 36)
        NSLayoutConstraint.activate([
            panel.leadingAnchor.constraint(equalTo: safe.leadingAnchor, constant: 4),
            panel.trailingAnchor.constraint(equalTo: safe.trailingAnchor, constant: -4),
            panel.topAnchor.constraint(equalTo: safe.topAnchor, constant: 4),
            panel.bottomAnchor.constraint(equalTo: safe.bottomAnchor, constant: -4),
            toolbarHeight,
            actions.heightAnchor.constraint(equalToConstant: 54),
            previewMinimum,
            dot.widthAnchor.constraint(equalToConstant: 7),
            dot.heightAnchor.constraint(equalToConstant: 7),
            discard.widthAnchor.constraint(equalToConstant: 72),
            statusPill.widthAnchor.constraint(lessThanOrEqualTo: header.widthAnchor, multiplier: 0.62),
            status.leadingAnchor.constraint(equalTo: statusPill.leadingAnchor, constant: 8),
            status.trailingAnchor.constraint(equalTo: statusPill.trailingAnchor, constant: -8),
            status.topAnchor.constraint(equalTo: statusPill.topAnchor, constant: 3),
            status.bottomAnchor.constraint(equalTo: statusPill.bottomAnchor, constant: -3),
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

    private func refreshRoutes() {
        guard visible, hasFullAccess, !hosts.isEmpty, discovery == nil else { return }
        discovery = IMECompute().discover(hosts) { [weak self] endpoints in
            guard let self, self.visible else { return }
            self.discovery = nil
            guard self.hasFullAccess else { self.reject(); return }
            if self.host == nil || self.phase == .idle {
                self.routes = endpoints
                self.host = self.route?.config
                if self.picker != nil { self.showHosts() }
                if self.phase == .opening, self.web == nil {
                    self.beginCapture()
                } else if self.host != nil, let pcm = self.buffered {
                    self.buffered = nil
                    self.expiry?.invalidate()
                    self.submit(pcm: pcm)
                } else { self.render() }
            }
            self.retry?.invalidate()
            self.retry = Timer.scheduledTimer(withTimeInterval: self.host == nil ? 1 : 10, repeats: false) { [weak self] _ in
                guard let self else { return }
                if self.phase == .idle || self.host == nil { self.refreshRoutes() }
            }
        }
    }

    @objc private func toggleHosts() {
        guard phase == .idle, pending == nil, !hosts.isEmpty else { return }
        grid.stopDeleting()
        if picker != nil { picker?.removeFromSuperview(); picker = nil }
        else { showHosts() }
    }

    private func showHosts() {
        picker?.removeFromSuperview()
        let list = UIScrollView(frame: body.bounds)
        list.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        list.layer.cornerRadius = 14
        list.layer.cornerCurve = .continuous
        list.backgroundColor = Palette.surface
        body.addSubview(list)
        picker = list
        let rowHeight = 40
        let hairline = 1 / max(traitCollection.displayScale, 2)
        for row in 0...hosts.count {
            let index: Int? = row == 0 ? nil : row - 1
            let button = UIButton(type: .system)
            button.frame = CGRect(x: 12, y: row * rowHeight, width: Int(list.bounds.width) - 24, height: rowHeight)
            button.autoresizingMask = [.flexibleWidth]
            button.contentHorizontalAlignment = .left
            button.titleLabel?.lineBreakMode = .byTruncatingTail
            if row > 0 {
                let sep = UIView(frame: CGRect(x: 12, y: CGFloat(row * rowHeight), width: max(0, list.bounds.width - 24), height: hairline))
                sep.autoresizingMask = [.flexibleWidth]
                sep.backgroundColor = Palette.border
                list.addSubview(sep)
            }
            var title = "自动"
            var detail = "局域网优先 · 低延迟优先"
            if let index {
                title = hosts[index]["hostName"] as? String ?? "电脑"
                if let r = routes.first(where: { $0.index == index }) {
                    detail = (r.local ? "局域网" : "远程") + " · \(r.milliseconds) ms" +
                        (r.ai == nil ? " · AI 未知" : r.ai == true ? " · AI" : " · 未配置 AI")
                } else { detail = discovery == nil ? "离线" : "探测中" }
            }
            let mark = UIImageView(image: UIImage(systemName: "checkmark"))
            mark.tintColor = Palette.rgb(0x059669)
            mark.alpha = choice == index ? 1 : 0
            mark.contentMode = .scaleAspectFit
            mark.widthAnchor.constraint(equalToConstant: 16).isActive = true
            let label = UILabel(), meta = UILabel()
            label.text = title
            label.font = .systemFont(ofSize: 14, weight: .semibold)
            label.textColor = Palette.primary
            label.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
            meta.text = detail
            meta.font = .systemFont(ofSize: 12)
            meta.textColor = Palette.secondary
            let line = UIStackView(arrangedSubviews: [mark, label, meta])
            line.isUserInteractionEnabled = false
            line.spacing = 8
            line.alignment = .center
            line.frame = button.bounds
            line.autoresizingMask = [.flexibleWidth, .flexibleHeight]
            button.addSubview(line)
            button.accessibilityLabel = title + "，" + detail
            if choice == index { button.accessibilityTraits.insert(.selected) }
            button.addAction(UIAction { [weak self] _ in
                guard let self, self.phase == .idle else { return }
                if let index, let token = self.hosts[index]["computeToken"] as? String {
                    try? IMEStore.save(["id": Data(SHA256.hash(data: Data(token.utf8))).base64EncodedString()], account: "keyboardChoice")
                } else { try? IMEStore.save(nil, account: "keyboardChoice") }
                self.choice = index
                self.fallback = false
                self.host = self.route?.config
                self.toggleHosts()
                self.render()
                self.retry?.invalidate()
                self.refreshRoutes()
            }, for: .touchUpInside)
            list.addSubview(button)
        }
        list.contentSize = CGSize(width: 0, height: rowHeight * (hosts.count + 1))
        list.flashScrollIndicators()
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        visible = true
        fallback = false
        showingVoice = false
        feedbackMessage = nil
        resetTyping()
        grid.reset()
        if session.enabled { decode() }
        choice = nil
        hosts = []
        if hasFullAccess, let config = IMEStore.load() {
            hosts = (config["hosts"] as? [[String: Any]] ?? [config]).map {
                var item = $0
                item["deviceID"] = config["deviceID"]
                return item
            }
            if let id = IMEStore.load("keyboardChoice")?["id"] as? String {
                choice = hosts.firstIndex {
                    guard let token = $0["computeToken"] as? String else { return false }
                    return Data(SHA256.hash(data: Data(token.utf8))).base64EncodedString() == id
                }
            }
        }
        refreshRoutes()
        render()
        DispatchQueue.main.async { [weak self] in self?.receive() }
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        grid.refresh()
        receive()
    }

    override func viewWillDisappear(_ animated: Bool) {
        visible = false
        resetTyping()
        grid.suspend()
        generation += 1
        discovery?.cancel()
        discovery = nil
        retry?.invalidate()
        expiry?.invalidate()
        submission?.cancel()
        submission = nil
        buffered = nil
        pending = nil
        picker?.removeFromSuperview()
        picker = nil
        grid.stopDeleting()
        closeCapture()
        phase = .idle
        liveText = ""
        host = nil
        routes = []
        choice = nil
        hosts = []
        super.viewWillDisappear(animated)
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        let compact = traitCollection.verticalSizeClass == .compact
        let height: CGFloat = compact ? 212 : 304
        let barHeight: CGFloat = compact ? 32 : 36
        if keyboardHeight.constant != height { keyboardHeight.constant = height }
        if toolbarHeight.constant != barHeight { toolbarHeight.constant = barHeight }
        if visible { grid.syncGlobe() }
        if preview.bounds.width > 0, preview.bounds.width != previewWidth {
            previewWidth = preview.bounds.width
            previewNeedsBottom = true
        }
        if previewNeedsBottom {
            scrollPreviewToBottom()
        }
    }

    override func textDidChange(_ textInput: UITextInput?) {
        super.textDidChange(textInput)
        refreshTyping()
    }

    override func selectionDidChange(_ textInput: UITextInput?) {
        super.selectionDidChange(textInput)
        refreshTyping()
    }

    private var secure: Bool { textDocumentProxy.isSecureTextEntry == true }

    private func rememberEditor() {
        hadAccess = hasFullAccess
        document = textDocumentProxy.documentIdentifier
        cursor = secure ? nil : fingerprint
    }

    private var sameEditor: Bool {
        document == textDocumentProxy.documentIdentifier && session.secure == secure &&
            hadAccess == hasFullAccess && (secure || cursor == fingerprint)
    }

    private func cancelTyping() {
        decoding?.cancel()
        decoding = nil
        queued.removeAll()
        edit += 1
        Task { [worker, edit] in await worker.release(before: edit) }
    }

    private func resetTyping() {
        cancelTyping()
        _ = session.send(.reset)
        session.setSecure(secure)
        rememberEditor()
        grid.show(session)
        microphone.isEnabled = !secure
        microphone.alpha = secure ? 0.38 : 1
        if isViewLoaded { refreshLayers() }
    }

    private func decode() {
        decoding?.cancel()
        let current = session, revision = edit, shared = hasFullAccess
        decoding = Task { [weak self, worker] in
            let values = (try? await worker.query(current, edit: revision, shared: shared)) ?? []
            guard !Task.isCancelled, let self, self.visible, self.edit == revision,
                  self.session.generation == current.generation else { return }
            self.decoding = nil
            guard self.sameEditor, self.hasFullAccess == shared else { self.resetTyping(); return }
            self.session.receive(values, generation: current.generation)
            self.grid.show(self.session)
            let pending = self.queued
            self.queued = []
            for event in pending { self.handle(event) }
        }
    }

    private func handle(_ event: PinyinSession.Event) {
        guard visible, !showingVoice else { return }
        if event == .reset { resetTyping(); return }
        if !sameEditor {
            resetTyping()
            if case .pick = event { return }
        }
        // A fast space or punctuation must use the current query, never a previous page.
        if decoding != nil && session.composing {
            var wait = !queued.isEmpty
            switch event {
            case .space, .toggle, .numbers: wait = true
            case .type(let s): wait = wait || (s != "'" && s.first?.isLetter != true)
            default: break
            }
            if wait { queued.append(event); return }
        }
        let token = session.generation, composing = session.composing
        let actions = session.send(event)
        for action in actions {
            switch action {
            case .insert(let text): textDocumentProxy.insertText(text)
            case .delete: textDocumentProxy.deleteBackward()
            case .limit: break
            }
        }
        rememberEditor()
        if token != session.generation {
            decoding?.cancel()
            decoding = nil
            if !composing && session.composing { edit += 1 }
            if session.enabled && (session.composing || !session.previous.isEmpty) { decode() }
        }
        grid.show(session, limit: actions.contains(.limit))
        grid.refresh()
        updatePolish()
    }

    private func prepareVoice() -> Bool {
        guard !secure, visible, view.window != nil else { return false }
        if !sameEditor { resetTyping(); return false }
        guard queued.isEmpty else { return false }
        let proxy = textDocumentProxy
        guard session.beginVoice(commit: { text in
            proxy.insertText(text)
            return true // UITextDocumentProxy has no acknowledgement. Never retry a write.
        }) else { return false }
        cancelTyping()
        grid.suspend()
        rememberEditor()
        return true
    }

    private func refreshTyping() {
        guard visible else { return }
        if !sameEditor {
            if showingVoice { reject() }
            resetTyping()
        }
        guard phase == .idle, !showingVoice else { return }
        grid.refresh()
        updatePolish()
        if pending != nil { render() }
    }

    private var polishSource: String? {
        let proxy = textDocumentProxy
        if let selection = proxy.selectedText, !selection.isEmpty { return selection }
        return proxy.documentContextBeforeInput?.components(separatedBy: .newlines).last
    }

    @objc private func hideKeyboard() {
        resetTyping()
        dismissKeyboard()
    }

    @objc private func startVoice() {
        guard prepareVoice() else { return }
        grid.stopDeleting()
        picker?.removeFromSuperview()
        picker = nil
        showingVoice = true
        feedbackMessage = nil
        guard hasFullAccess, !hosts.isEmpty else { render(); return }
        dictate()
    }

    private func updatePolish() {
        polishKey.isEnabled = !secure && phase == .idle && hasFullAccess && route?.ai == true && pending == nil && (session.composing || polishSource?.isEmpty == false)
        polishKey.alpha = polishKey.isEnabled ? 1 : 0.45
    }

    private func render(_ message: String? = nil) {
        showingVoice = showingVoice || phase != .idle || pending != nil
        if showingVoice { grid.suspend() }
        grid.isHidden = showingVoice
        voicePanel.isHidden = !showingVoice
        microphone.isHidden = showingVoice
        polishKey.isHidden = showingVoice
        back.isHidden = !showingVoice
        hideKey.isHidden = showingVoice
        let message = message ?? feedbackMessage
        let recording = phase == .recording
        let waiting = phase == .processing || phase == .opening
        let needsGuide = !hasFullAccess || hosts.isEmpty || (fallback && phase == .idle)
        attention = needsGuide || (!waiting && pending == nil && phase == .idle && message != nil)
        let label = (host ?? choice.map { hosts[$0] })?["hostName"] as? String
        name.text = hosts.isEmpty ? "Mypeless" : (choice == nil ? "自动" + (label.map { " · " + $0 } ?? "") : label ?? "电脑")
        chevron.isHidden = hosts.isEmpty || phase != .idle
        status.text = pending != nil ? "待插入" : message ?? statusTitle(recording: recording, needsGuide: needsGuide)
        header.accessibilityLabel = [name.text, status.text].compactMap { $0 }.joined(separator: "，")
        status.textColor = attention ? Palette.warning : Palette.secondary
        guide.setImage(UIImage(systemName: fallback ? "mic.fill" : hasFullAccess ? "desktopcomputer" : "lock.fill"), for: .normal)
        guide.setTitle("  打开主 App", for: .normal)
        guide.accessibilityLabel = !hasFullAccess ? "打开主 App，键盘需完全访问" : host == nil ? "打开主 App 选择电脑" : "打开主 App 录音"
        guide.isHidden = !needsGuide
        voice.isHidden = needsGuide
        wave.isHidden = !recording || (web == nil && sharedID == nil)
        if !recording { heights.forEach { $0.constant = 5 } }
        updatePolish()
        voice.isEnabled = recording || (!waiting && pending == nil)
        voice.alpha = pending == nil || recording ? 1 : 0.45
        guide.isEnabled = pending == nil
        refreshLayers()
        dot.backgroundColor = attention || (host == nil && phase == .idle) ? Palette.amber : accent
        insert.isHidden = pending == nil
        insert.isEnabled = textDocumentProxy.selectedText?.isEmpty != false
        discard.isHidden = pending == nil && phase == .idle
        discard.setTitle(phase == .idle ? " 放弃" : " 取消", for: .normal)
        discard.accessibilityLabel = phase == .idle ? "放弃" : "取消"
        let interrupted = recording && web == nil && sharedID == nil && !audio.isEmpty
        let send = interrupted && host != nil
        let symbol = UIImage(systemName: send ? "paperplane.fill" : recording ? "stop.fill" : "mic.fill",
                             withConfiguration: UIImage.SymbolConfiguration(pointSize: 17, weight: .semibold))
        voice.setImage(waiting ? nil : symbol, for: .normal)
        let title = waiting ? nil : send ? "发送" : recording ? "停止" : "听写"
        voice.setTitle(title.map { "  " + $0 }, for: .normal)
        voice.setTitleColor(.white, for: .normal)
        voice.titleLabel?.font = .systemFont(ofSize: 16, weight: .semibold)
        if waiting { spinner.startAnimating() } else { spinner.stopAnimating() }
        voice.accessibilityLabel = send ? "发送已录部分" : waiting ? "正在处理" : recording ? "停止录音并上屏" : "开始语音输入"
        updatePreview(message, recording: recording, waiting: waiting, needsGuide: needsGuide)
    }

    private func statusTitle(recording: Bool, needsGuide: Bool) -> String {
        if needsGuide { return "需要设置" }
        if recording { return "录音中 · " + (sharedID == nil ? "本机" : "共享") }
        if phase == .opening { return "正在连接" }
        if phase == .processing { return buffered == nil ? "正在处理" : "等待连接" }
        guard let route else { return discovery != nil ? "探测中…" : "离线 · 可缓存" }
        return route.ai == nil ? "AI 状态未知" : route.ai == true ? "已就绪 · AI" : "就绪 · 未配置 AI"
    }

    private func updatePreview(_ message: String?, recording: Bool, waiting: Bool, needsGuide: Bool) {
        if buffered != nil {
            setPreview((reachedLimit ? "已达 60 秒上限，录音已停止。" : "已停止。") + "等待连接后转写，最多等待 30 秒。", tone: .preview)
            return
        }
        if let pending {
            setPreview(textDocumentProxy.selectedText?.isEmpty == false ? "请先取消选区，再点插入。\n" + pending : pending, tone: .final)
            return
        }
        if !liveText.isEmpty, phase != .idle {
            setPreview(liveText, tone: phase == .recording ? .live : .preview)
            return
        }
        if let message, !waiting, phase == .idle {
            setPreview(message, tone: message == "就绪" || message == "已就绪" ? .placeholder : .feedback)
            return
        }
        if needsGuide {
            setPreview(!hasFullAccess ? "开启完全访问后，本键盘即可直接语音输入，并在原输入框安全预览与替换文字。"
                        : host == nil ? "请先打开主 App 并选择一台电脑，再返回键盘开始语音输入。"
                        : "本机录音暂不可用，可点按主操作打开主 App 录音。", tone: .placeholder)
            return
        }
        if recording && host == nil && web != nil {
            setPreview("正在本机缓存，最多录音 60 秒。连接后自动转写。", tone: .placeholder)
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
            setPreview(message ?? "正在连接电脑…", tone: .placeholder)
            return
        }
        if phase == .processing {
            setPreview(message ?? "正在处理…", tone: .placeholder)
            return
        }
        setPreview(message ?? "轻点「听写」开始说话",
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
        ["共享音频", "缓存中 · ", "录音中 · ", "共享 · "].contains(where: message.hasPrefix) || (message.count == 5 && message.dropFirst(2).first == ":")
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
        for item in [header, previewCard, guide, discard, microphone, polishKey, back, hideKey] {
            var border = Palette.border
            if item === guide { border = guideColor.withAlphaComponent(0.55) }
            if item === microphone && microphone.isEnabled { border = Palette.mint.withAlphaComponent(dark ? 0.28 : 0.30) }
            if item === polishKey && polishKey.isEnabled { border = Palette.indigo.withAlphaComponent(0.32) }
            if item === previewCard {
                let tone: UIColor = pending != nil ? Palette.mint : attention ? Palette.amber : phase == .idle ? Palette.border : accent
                border = phase == .idle && pending == nil && !attention ? Palette.border : tone.withAlphaComponent(0.55)
            }
            item.layer.borderWidth = item === previewCard && (pending != nil || phase != .idle || attention) ? 1 : 0.5
            item.layer.borderColor = border.resolvedColor(with: traitCollection).cgColor
            item.layer.shadowColor = Palette.rgb(0x0f172a).cgColor
            item.layer.shadowOpacity = item === previewCard ? (dark ? 0 : 0.04) : 0
            item.layer.shadowOffset = CGSize(width: 0, height: 2)
            item.layer.shadowRadius = item === previewCard ? 5 : 0
        }
        statusPill.layer.borderWidth = 0
        statusPill.layer.shadowOpacity = 0
        let end: Int
        switch phase {
        case .idle: end = 0x059669
        case .recording: end = 0xe11d48
        case .opening, .processing: end = 0x4f46e5
        }
        voice.layer.shadowColor = accent.cgColor
        voice.layer.shadowOpacity = dark ? 0.30 : 0.20
        gradient.colors = [accent.cgColor, Palette.rgb(end).cgColor]
        let statusTone = attention || (phase == .idle && host == nil) ? Palette.amber : accent
        statusPill.backgroundColor = statusTone.withAlphaComponent(dark ? 0.22 : 0.14)
    }

    // Only a digest crosses the process boundary. Missing context requires confirmation.
    private var fingerprint: String? {
        let proxy = textDocumentProxy
        let before = proxy.documentContextBeforeInput, after = proxy.documentContextAfterInput
        guard before != nil || after != nil || proxy.selectedText?.isEmpty == false,
              let data = try? JSONEncoder().encode([proxy.documentIdentifier.uuidString, before, after, proxy.selectedText]) else { return nil }
        return Data(SHA256.hash(data: data)).base64EncodedString()
    }

    @objc private func receive() {
        guard visible, !secure, !session.composing, view.window != nil, phase == .idle, pending == nil,
              let item = IMEStore.take("result", within: 300), let text = item["value"] as? String else { return }
        deliver(text, context: item["context"] as? String)
    }

    private func deliver(_ text: String, context: String?) {
        guard !secure, !session.composing else { return }
        cancelTyping()
        grid.suspend()
        picker?.removeFromSuperview()
        picker = nil
        pending = text
        if let context, context == fingerprint, textDocumentProxy.selectedText?.isEmpty != false { accept() } else { render() }
    }

    @objc private func accept() {
        guard !secure, phase == .idle, let pending, textDocumentProxy.selectedText?.isEmpty != false else { return }
        textDocumentProxy.insertText(pending)
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
        reject()
    }

    @objc private func reject() {
        generation += 1
        expiry?.invalidate()
        submission?.cancel()
        submission = nil
        buffered = nil
        if phase != .idle { closeCapture() }
        phase = .idle
        liveText = ""
        picker?.removeFromSuperview()
        picker = nil
        showingVoice = false
        feedbackMessage = nil
        fallback = false
        pending = nil
        resetTyping()
        if visible { retry?.invalidate(); refreshRoutes(); grid.refresh() }
        render()
    }

    // Keep partial speech in the panel so cancelling never edits the host.
    private func applyTranscript(_ text: String, final: Bool) {
        liveText = text
        if final { deliver(text, context: origin) }
        else { setPreview(text, tone: .live) }
    }

    private func requestPreview() {
        let current = generation
        guard previewTask == nil, let host,
              Date().timeIntervalSince(lastPreview) >= (sharedID == nil ? 1.2 : 1) else { return }
        if let id = sharedID {
            lastPreview = Date()
            previewTask = IMECompute().shared(host, "preview", id: id, done: { [weak self] result in
                guard let self, self.sharedID == id, self.phase == .recording else { return }
                self.previewTask = nil
                guard let result, self.hasFullAccess else { return }
                self.lastChunk = Date()
                self.updateWave(result["rms"] as? Double ?? 0)
                if let text = result["text"] as? String, !text.isEmpty { self.applyTranscript(text, final: false) }
                if result["active"] as? Bool == false { self.dictate() }
            })
            return
        }
        guard audio.count > previewBytes, let page = web else { return }
        previewBytes = audio.count
        lastPreview = Date()
        previewTask = IMECompute().send(host, audio: audio, preview: true) { [weak self, weak page] text in
            guard let self, self.generation == current, let page, self.web === page, self.phase == .recording else { return }
            self.previewTask = nil
            if let text, self.hasFullAccess { self.applyTranscript(text, final: false) }
        }
    }

    @objc private func polish() {
        guard phase == .idle, pending == nil, route?.ai == true, hasFullAccess, prepareVoice() else { return }
        picker?.removeFromSuperview(); picker = nil
        generation += 1
        grid.stopDeleting()
        guard let text = polishSource, !text.isEmpty, fingerprint != nil else {
            fail("请将光标移到文字末尾")
            return
        }
        liveText = ""
        origin = fingerprint
        submit(text: text)
    }

    private func submit(text: String? = nil, pcm: Data? = nil, shared: String? = nil) {
        guard let host, hasFullAccess else { fail("请检查完全访问权限"); return }
        generation += 1
        let current = generation, context = origin
        phase = .processing
        render(text == nil ? "电脑转写中…" : "AI 润色中…")
        // Show partial output only in the keyboard. Never delete host text
        // until the final response arrives and the cursor still matches.
        var draft = ""
        let delta: (String) -> Void = { [weak self] chunk in
            guard let self, self.generation == current, self.phase == .processing else { return }
            draft += chunk
            self.setPreview(draft, tone: .preview)
        }
        let complete: (String?) -> Void = { [weak self] result in
            guard let self, self.generation == current else { return }
            self.submission = nil
            self.phase = .idle
            self.retry?.invalidate()
            self.refreshRoutes()
            guard self.hasFullAccess, !self.secure else { self.reject(); return }
            guard let result else { self.fail("请检查电脑连接"); return }
            if let text {
                guard let context, context == self.fingerprint, text == self.polishSource else {
                    self.fail("光标已变，未替换")
                    return
                }
                let proxy = self.textDocumentProxy
                if proxy.selectedText?.isEmpty != false {
                    for _ in text { proxy.deleteBackward() }
                }
                proxy.insertText(result)
                self.reject()
            } else { self.applyTranscript(result, final: true) }
        }
        if let shared {
            submission = IMECompute().shared(host, "stop", id: shared, delta: delta) { response in
                guard let text = response?["text"] as? String, !text.isEmpty else { complete(nil); return }
                complete(text)
            }
        } else { submission = IMECompute().send(host, text: text, audio: pcm, delta: delta, done: complete) }
    }

    private func fail(_ reason: String) {
        UINotificationFeedbackGenerator().notificationOccurred(.error)
        phase = .idle
        showingVoice = true
        feedbackMessage = reason
        render(reason)
    }

    @objc private func openApp() {
        var route = "confirm-dictation"
        if let device = host?["deviceID"] as? String, let token = host?["computeToken"] as? String {
            do {
                try IMEStore.save(["value": device, "target": token, "context": fingerprint ?? "", "time": Date().timeIntervalSince1970], account: "request")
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
        guard !secure, hasFullAccess, !hosts.isEmpty else { reject(); return }
        if phase == .recording {
            expiry?.invalidate()
            let pcm = audio, id = sharedID
            sharedID = nil
            closeCapture()
            guard id != nil || !pcm.isEmpty else { fail("未收到声音，请重试"); return }
            if host != nil { submit(pcm: pcm, shared: id); return }
            buffered = pcm
            phase = .processing
            render("等待连接")
            let current = generation
            expiry = Timer.scheduledTimer(withTimeInterval: 30, repeats: false) { [weak self] _ in
                guard let self, self.generation == current, self.buffered != nil else { return }
                self.reject()
                self.fail("连接超时，录音已清除")
            }
            retry?.invalidate()
            refreshRoutes()
            return
        }
        guard phase == .idle, pending == nil else { return }
        picker?.removeFromSuperview(); picker = nil
        generation += 1
        origin = fingerprint
        liveText = ""
        reachedLimit = false
        previewBytes = 0
        phase = .opening
        feedbackMessage = nil
        fallback = false
        // A tap during initial discovery must still try the shared mic first.
        if host == nil, discovery != nil { render("正在寻找电脑…"); return }
        beginCapture()
    }

    private func beginCapture() {
        guard let host else { beginLocalCapture(); return }
        render("正在连接电脑…")
        let current = generation
        IMECompute().shared(host, "start", done: { [weak self] result in
            let id = result?["sessionId"] as? String
            guard let self, self.generation == current, self.phase == .opening, self.hasFullAccess else {
                if let id { IMECompute().shared(host, "cancel", id: id) }
                if let self, self.generation == current { self.fail("请检查完全访问权限") }
                return
            }
            guard result?["shared"] as? Bool == true, let id, !id.isEmpty else {
                self.beginLocalCapture()
                return
            }
            self.sharedID = id
            self.started = Date()
            self.lastPreview = self.started
            self.lastChunk = self.started
            self.phase = .recording
            self.clock = Timer.scheduledTimer(withTimeInterval: 0.25, repeats: true) { [weak self] _ in self?.tick() }
            UIImpactFeedbackGenerator(style: .medium).impactOccurred()
            self.render("共享音频 · 00:00")
        })
    }

    private func beginLocalCapture() {
        render("正在打开麦克风…")
        IMEStore.notifyCapture(true)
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
        if !hasFullAccess { reject(); closeCapture(); return }
        guard phase == .recording || phase == .opening else { return }
        if phase == .opening {
            if elapsed >= 15 { degrade("麦克风启动超时") }
        } else if sharedID != nil && Date().timeIntervalSince(lastChunk) > 9 {
            dictate()
        } else if (sharedID == nil && Date().timeIntervalSince(lastChunk) > 6) || !hasFullAccess {
            degrade("录音流中断")
        } else if elapsed >= 60 { stopAtLimit() }
        else {
            requestPreview()
            status.text = (host == nil ? "缓存中 · " : sharedID == nil ? "录音中 · " : "共享 · ") +
                String(format: "%02d:%02d", elapsed / 60, elapsed % 60)
        }
    }

    private func stopAtLimit() {
        reachedLimit = true
        dictate()
        if phase == .processing { status.text = buffered == nil ? "已达 60 秒 · 转写中" : "已达 60 秒 · 等待连接" }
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
        if phase == .idle { closeCapture(); return }
        // Keep captured speech available for an explicit tap to send.
        if phase == .recording, !audio.isEmpty, hasFullAccess {
            let saved = audio
            closeCapture()
            audio = saved
            expiry = Timer.scheduledTimer(withTimeInterval: 30, repeats: false) { [weak self] _ in self?.reject() }
            render(host == nil ? "录音中断，点停止后等待连接" : "录音中断，轻点发送已录部分")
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
        if chunk["ready"] as? Bool == true {
            if phase == .opening { web.evaluateJavaScript("window.begin()") }
            return
        }
        guard phase == .opening || phase == .recording else { return }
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
        if audio.count >= 60 * 32000 { stopAtLimit() }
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
      let offset = 0, retaining = false;
      // Skip the block straddling the tap.
      let armed = false;
      window.begin = () => { armed = true; };
      post({ready: true});
      node.onaudioprocess = e => {
        if (ended) return;
        if (!retaining) { retaining = armed; return; }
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
