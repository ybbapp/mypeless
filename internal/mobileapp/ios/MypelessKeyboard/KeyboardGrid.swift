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
    var fill: UIColor = .clear { didSet { updateFill() } }
    var pressedFill: UIColor = .clear { didSet { updateFill() } }

    init(_ stroke: Stroke) {
        self.stroke = stroke
        super.init(frame: .zero)
        face.isUserInteractionEnabled = false
        face.layer.cornerRadius = 5.5
        face.layer.cornerCurve = .continuous
        face.layer.shadowColor = UIColor.black.cgColor
        face.layer.shadowOffset = CGSize(width: 0, height: 1)
        face.layer.shadowRadius = 0
        updateShadow()
        insertSubview(face, at: 0)
        titleLabel?.adjustsFontSizeToFitWidth = true
        titleLabel?.minimumScaleFactor = 0.65
        tintColor = .label
        setTitleColor(.label, for: .normal)
    }

    required init?(coder: NSCoder) { fatalError() }

    override func layoutSubviews() {
        super.layoutSubviews()
        let dx: CGFloat = bounds.width < 32 ? 1.8 : 2.8
        let dy: CGFloat = bounds.height < 40 ? 2.5 : 4.2
        let radius: CGFloat = bounds.height < 40 ? 4.5 : 5.5
        face.frame = bounds.insetBy(dx: dx, dy: dy)
        face.layer.cornerRadius = radius
        face.layer.shadowPath = UIBezierPath(roundedRect: face.bounds, cornerRadius: radius).cgPath
        sendSubviewToBack(face)
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateShadow()
        }
    }

    override var isHighlighted: Bool {
        didSet { updateFill() }
    }

    private func updateFill() {
        face.backgroundColor = isHighlighted && isEnabled ? pressedFill : fill
    }

    private func updateShadow() {
        face.layer.shadowOpacity = traitCollection.userInterfaceStyle == .dark ? 0.42 : 0.24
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
        let composingChanged = composing != session.composing
        chinese = session.enabled
        secure = session.secure
        composing = session.composing
        if changed {
            shift = .off
            rebuild()
        }
        if changed || composingChanged {
            updateReturnKey()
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
        updateReturnKey()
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

    private static let modifier = Palette.adaptive(0xc5cbd6, 0x33373f)
    private static let modifierPressed = Palette.adaptive(0xffffff, 0x4b515c)
    private static let normal = Palette.adaptive(0xffffff, 0x545861)
    private static let normalPressed = Palette.adaptive(0xd4dae3, 0x6f7480)
    private static let action = UIColor.systemBlue
    private static let actionPressed = Palette.adaptive(0x0060df, 0x0a74e8)

    private func updateReturnKey() {
        guard let key = rows.last?.last else { return }
        if composing {
            key.setTitle("确认", for: .normal)
            key.titleLabel?.font = .systemFont(ofSize: 15.5, weight: .medium)
            key.fill = Self.modifier
            key.pressedFill = Self.modifierPressed
            key.setTitleColor(.label, for: .normal)
            return
        }
        let title: String
        switch proxy?.returnKeyType ?? .default {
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
        let isAction = title != "换行"
        key.setTitle(title, for: .normal)
        key.titleLabel?.font = .systemFont(ofSize: 15.5, weight: isAction ? .medium : .regular)
        key.fill = isAction ? Self.action : Self.modifier
        key.pressedFill = isAction ? Self.actionPressed : Self.modifierPressed
        key.setTitleColor(isAction ? .white : .label, for: .normal)
    }

    private static func languageTitle(chinese: Bool) -> NSAttributedString {
        let primary = chinese ? "中" : "英"
        let secondary = chinese ? "/英" : "/中"
        let result = NSMutableAttributedString(string: primary, attributes: [
            .font: UIFont.systemFont(ofSize: 15, weight: .semibold),
            .foregroundColor: UIColor.label
        ])
        result.append(NSAttributedString(string: secondary, attributes: [
            .font: UIFont.systemFont(ofSize: 11.5, weight: .regular),
            .foregroundColor: Palette.secondary.withAlphaComponent(0.78)
        ]))
        return result
    }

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
        updateReturnKey()
        setNeedsLayout()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        let strip: CGFloat = secure ? 0 : (bounds.height < 185 ? 39 : 50)
        bar.isHidden = !chinese || secure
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
        key.pressedFill = Self.modifierPressed
        key.titleLabel?.font = .systemFont(ofSize: 15.5, weight: .regular)
        switch stroke {
        case .type("'") where page == .letters:
            key.setTitle("'", for: .normal)
            key.titleLabel?.font = .systemFont(ofSize: 22, weight: .medium)
            key.accessibilityLabel = "分词符"
        case .type(let text):
            key.fill = Self.normal
            key.pressedFill = Self.normalPressed
            key.setTitle(text, for: .normal)
            key.titleLabel?.font = .systemFont(ofSize: page == .letters ? 22.5 : 20.5, weight: .regular)
        case .page(let target):
            key.setTitle(target == .letters ? "ABC" : target == .numbers ? "123" : "#+=", for: .normal)
            key.titleLabel?.font = .systemFont(ofSize: 15, weight: .medium)
        case .language:
            key.setAttributedTitle(Self.languageTitle(chinese: chinese), for: .normal)
            key.accessibilityLabel = chinese ? "切换英文" : "切换中文"
            key.isEnabled = !secure
            key.alpha = secure ? 0.45 : 1
        case .space:
            key.fill = Self.normal
            key.pressedFill = Self.normalPressed
            key.setTitle(chinese ? "空格" : "space", for: .normal)
            key.accessibilityLabel = "空格"
        case .globe:
            key.accessibilityLabel = "切换键盘"
            let config = UIImage.SymbolConfiguration(pointSize: 17, weight: .regular)
            key.setImage(UIImage(systemName: "globe", withConfiguration: config), for: .normal)
            key.addAction(UIAction { [weak self] _ in self?.send?(.reset) }, for: .touchDown)
            key.addTarget(controller, action: #selector(UIInputViewController.handleInputModeList(from:with:)), for: .allTouchEvents)
            return key
        case .delete:
            key.accessibilityLabel = "退格"
            let config = UIImage.SymbolConfiguration(pointSize: 17.5, weight: .regular)
            key.setImage(UIImage(systemName: "delete.left", withConfiguration: config), for: .normal)
            key.setImage(UIImage(systemName: "delete.left.fill", withConfiguration: config), for: .highlighted)
            key.addGestureRecognizer(UILongPressGestureRecognizer(target: self, action: #selector(hold(_:))))
        case .shift, .enter: break
        }
        key.addAction(UIAction { [weak self] _ in self?.press(stroke) }, for: .touchUpInside)
        return key
    }

    private func updateCase() {
        guard page == .letters else { return }
        let shiftConfig = UIImage.SymbolConfiguration(pointSize: 17, weight: .regular)
        for key in rows.joined() {
            switch key.stroke {
            case .type(let letter) where letter != "'":
                key.setTitle(shift == .off ? letter : letter.uppercased(), for: .normal)
            case .shift:
                let symbol = shift == .locked ? "capslock.fill" : shift == .once ? "shift.fill" : "shift"
                key.setImage(UIImage(systemName: symbol, withConfiguration: shiftConfig), for: .normal)
                key.accessibilityLabel = shift == .locked ? "大写锁定" : "切换大小写"
                key.fill = shift == .off ? Self.modifier : Self.normal
                key.pressedFill = shift == .off ? Self.modifierPressed : Self.normalPressed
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
            let wasLetters = page == .letters
            let wasChinese = chinese
            page = .letters
            send?(.toggle)
            if wasChinese == chinese && !wasLetters { rebuild() }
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
