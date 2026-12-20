import UIKit

private enum Page {
    case letters, numbers, symbols

    var rows: [String] {
        switch self {
        case .letters: return ["qwertyuiop", "asdfghjkl", "zxcvbnm"]
        case .numbers: return ["1234567890", "-/:;()$&@\"", ".,?!'"]
        case .symbols: return ["[]{}#%^*+=", "_\\|~<>€£¥•", "，。！？、“”：（）"]
        }
    }
}

private enum Stroke: Equatable {
    case type(String), shift, page(Page), delete, globe, language, space, enter
}

// The button fills its whole cell. Only the visible keycap is inset.
private final class Keycap: UIButton {
    let stroke: Stroke
    let face = UIView()
    var fill: UIColor = .clear { didSet { face.backgroundColor = fill } }

    init(_ stroke: Stroke) {
        self.stroke = stroke
        super.init(frame: .zero)
        face.isUserInteractionEnabled = false
        face.layer.cornerRadius = 6
        face.layer.cornerCurve = .continuous
        face.layer.shadowOffset = CGSize(width: 0, height: 1)
        face.layer.shadowOpacity = 0.28
        face.layer.shadowRadius = 0.4
        insertSubview(face, at: 0)
        titleLabel?.adjustsFontSizeToFitWidth = true
        titleLabel?.minimumScaleFactor = 0.65
        tintColor = .label
        setTitleColor(.label, for: .normal)
    }

    required init?(coder: NSCoder) { fatalError() }

    override func layoutSubviews() {
        super.layoutSubviews()
        face.frame = bounds.insetBy(dx: bounds.width < 27 ? 1.5 : 2.8, dy: bounds.height < 44 ? 2 : 4)
        sendSubviewToBack(face)
    }

    override var isHighlighted: Bool {
        didSet { face.backgroundColor = isHighlighted ? .systemGray2 : fill }
    }
}

final class KeyboardGrid: UIView {
    weak var controller: UIInputViewController?
    var send: ((PinyinSession.Event) -> Void)?
    private var chinese = true
    private var secure = false
    private var composing = false
    private let bar = CandidateBar()

    func show(_ session: PinyinSession, limit: Bool = false) {
        let changed = chinese != session.enabled || secure != session.secure
        chinese = session.enabled
        secure = session.secure
        composing = session.composing
        if changed {
            shift = .off
            rebuild()
        }
        bar.show(session, limit: limit)
        if chinese || secure || session.voice { suggestions.cancel() }
        setNeedsLayout()
    }

    func suspend() {
        stopDeleting()
        suggestions.cancel()
    }
    private var page = Page.letters
    private enum Shift { case off, once, locked }
    private var shift = Shift.off
    private var lastShift: TimeInterval = 0
    private var globe = false
    private var rows = [[Keycap]]()
    private var repeatTimer: Timer?
    private let feedback = UISelectionFeedbackGenerator()
    private let suggestions = EnglishSuggestions()
    private var proxy: UITextDocumentProxy? { controller?.textDocumentProxy }

    func syncGlobe() {
        if let controller, globe != controller.needsInputModeSwitchKey { refresh() }
    }

    func refresh() {
        guard let controller, let proxy else { return }
        if rows.isEmpty || globe != controller.needsInputModeSwitchKey {
            globe = controller.needsInputModeSwitchKey
            rebuild()
        }
        let title: String
        switch proxy.returnKeyType ?? .default {
        case .send: title = "发送"
        case .search, .google, .yahoo: title = "搜索"
        case .go: title = "前往"
        case .next: title = "下一项"
        case .done: title = "完成"
        case .join: title = "加入"
        case .route: title = "路线"
        case .continue: title = "继续"
        case .emergencyCall: title = "紧急呼叫"
        default: title = "换行"
        }
        if let key = rows.last?.last {
            key.setTitle(title, for: .normal)
            key.fill = title == "换行" ? Self.modifier : .systemBlue
            key.setTitleColor(title == "换行" ? .label : .white, for: .normal)
        }
        if !chinese && !secure { suggestions.update(proxy, enabled: page == .letters) }
    }

    func reset() {
        stopDeleting()
        lastShift = 0
        shift = .off
        page = .letters
        rebuild()
        refresh()
    }

    private static let modifier = Palette.adaptive(0xb3bdcc, 0x343941)
    private static let normal = Palette.adaptive(0xffffff, 0x555a63)

    private func rebuild() {
        stopDeleting()
        rows.joined().forEach { $0.removeFromSuperview() }
        if suggestions.superview == nil {
            addSubview(bar)
            bar.send = { [weak self] event in self?.send?(event) }
            addSubview(suggestions)
            suggestions.pick = { [weak self] word, prefix in
                guard let self, !self.chinese, let proxy = self.proxy, proxy.isSecureTextEntry != true else { return }
                if let prefix {
                    guard EnglishSuggestions.prefix(proxy) == prefix else { self.refresh(); return }
                    for _ in prefix { proxy.deleteBackward() }
                }
                self.press(.type(word))
            }
        }
        var layout = page.rows.map { $0.map { Stroke.type(String($0)) } }
        layout[2].insert(page == .letters ? (chinese ? .type("'") : .shift) : .page(page == .numbers ? .symbols : .numbers), at: 0)
        layout[2].append(.delete)
        var bottom: [Stroke] = [.page(page == .letters ? .numbers : .letters)]
        if globe { bottom.append(.globe) }
        bottom += [.language, .space, .enter]
        layout.append(bottom)
        rows = layout.map { $0.map(makeKey) }
        updateCase()
        setNeedsLayout()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        let strip: CGFloat = secure ? 0 : composing ? 50 : 34
        bar.isHidden = !chinese
        bar.frame = CGRect(x: 0, y: 0, width: width, height: strip)
        suggestions.isHidden = chinese || secure
        suggestions.frame = CGRect(x: 0, y: 0, width: width, height: strip)
        let height = (bounds.height - strip) / 4
        for (index, row) in rows.enumerated() {
            let inset = index == 1 && page == .letters ? width * 0.05 : 0
            var x = inset
            for key in row {
                let w: CGFloat
                switch key.stroke {
                case .enter: w = width * 0.24
                case .language: w = width * 0.14
                case .space: w = width * (globe ? 0.36 : 0.44)
                case .type("'") where page == .letters: w = width * 0.15
                case .globe: w = width * 0.12
                case .page where index == 3: w = width * (globe ? 0.14 : 0.18)
                case .shift, .page, .delete: w = width * 0.15
                default: w = index == 2 ? width * 0.7 / CGFloat(row.count - 2) : (width - 2 * inset) / CGFloat(row.count)
                }
                key.frame = CGRect(x: x, y: strip + CGFloat(index) * height, width: w, height: height)
                x += w
            }
        }
    }

    private func makeKey(_ stroke: Stroke) -> Keycap {
        let key = Keycap(stroke)
        addSubview(key)
        key.fill = Self.modifier
        key.titleLabel?.font = .systemFont(ofSize: 16)
        switch stroke {
        case .type(let text):
            key.fill = Self.normal
            key.setTitle(text, for: .normal)
            key.titleLabel?.font = .systemFont(ofSize: page == .letters ? 23 : 21)
        case .page(let target):
            key.setTitle(target == .letters ? "ABC" : target == .numbers ? "123" : "#+=", for: .normal)
        case .language:
            key.setTitle(chinese ? "中 / 英" : "英 / 中", for: .normal)
            key.accessibilityLabel = chinese ? "切换英文" : "切换中文"
            key.isEnabled = !secure
        case .space:
            key.fill = Self.normal
            key.setTitle("空格", for: .normal)
        case .globe:
            key.accessibilityLabel = "切换键盘"
            key.setImage(UIImage(systemName: "globe"), for: .normal)
            key.addAction(UIAction { [weak self] _ in self?.send?(.reset) }, for: .touchDown)
            key.addTarget(controller, action: #selector(UIInputViewController.handleInputModeList(from:with:)), for: .allTouchEvents)
            return key
        case .delete:
            key.accessibilityLabel = "退格"
            key.setImage(UIImage(systemName: "delete.left"), for: .normal)
            key.addGestureRecognizer(UILongPressGestureRecognizer(target: self, action: #selector(hold(_:))))
        case .shift, .enter: break
        }
        key.addAction(UIAction { [weak self] _ in self?.press(stroke) }, for: .touchUpInside)
        return key
    }

    private func updateCase() {
        guard page == .letters else { return }
        for key in rows.joined() {
            switch key.stroke {
            case .type(let letter):
                key.setTitle(shift == .off ? letter : letter.uppercased(), for: .normal)
            case .shift:
                let symbol = shift == .locked ? "capslock.fill" : shift == .once ? "shift.fill" : "shift"
                key.setImage(UIImage(systemName: symbol), for: .normal)
                key.accessibilityLabel = shift == .locked ? "大写锁定" : "切换大小写"
                key.fill = shift == .off ? Self.modifier : Self.normal
            default: break
            }
        }
    }

    private func press(_ stroke: Stroke) {
        guard proxy != nil else { return }
        feedback.selectionChanged()
        if stroke != .shift { lastShift = 0 }
        switch stroke {
        case .shift:
            let now = ProcessInfo.processInfo.systemUptime
            shift = shift == .once && now - lastShift < 0.35 ? .locked : shift == .off ? .once : .off
            lastShift = now
            updateCase()
            return
        case .language:
            page = .letters
            send?(.toggle)
            rebuild()
        case .page(let target):
            send?(.numbers)
            page = target
            rebuild()
        case .type(let text):
            send?(.type(shift != .off && text.count == 1 ? text.uppercased() : text))
            if shift == .once { shift = .off; updateCase() }
        case .space, .enter:
            send?(stroke == .space ? .space : .enter)
            if page != .letters { page = .letters; rebuild() }
        case .delete: send?(.delete)
        case .globe: return
        }
        refresh()
    }

    func stopDeleting() {
        repeatTimer?.invalidate()
        repeatTimer = nil
    }

    @objc private func hold(_ gesture: UILongPressGestureRecognizer) {
        switch gesture.state {
        case .began:
            stopDeleting()
            press(.delete)
            repeatTimer = Timer.scheduledTimer(withTimeInterval: 0.085, repeats: true) { [weak self] timer in
                guard let self, self.window != nil else { timer.invalidate(); return }
                self.press(.delete)
            }
        case .ended, .cancelled, .failed: stopDeleting()
        default: break
        }
    }
}
