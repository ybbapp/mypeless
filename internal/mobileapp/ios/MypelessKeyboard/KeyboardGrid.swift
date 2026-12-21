import UIKit

private enum KeyPage: Equatable {
    case letters
    case numbers
    case symbols
    case numpad(InputFieldProfile.NumpadAccessory)

    var rows: [String] {
        switch self {
        case .letters: return ["qwertyuiop", "asdfghjkl", "zxcvbnm"]
        case .numbers: return ["1234567890", "-/:;()$&@\"", ".,?!'"]
        case .symbols: return ["[]{}#%^*+=", "_\\|~<>€£¥•", "，。！？、“”：（）"]
        case .numpad: return ["123", "456", "789"]
        }
    }

    var isNumpad: Bool {
        if case .numpad = self { return true }
        return false
    }
}

private enum KeyStroke: Equatable {
    case type(String), shift, page(KeyPage), phoneSymbols, delete, globe, language, space, enter

    var showsPopup: Bool {
        if case .type = self { return true }
        return false
    }

    var isRolloverEligible: Bool {
        switch self {
        case .type, .space: return true
        default: return false
        }
    }
}

// Pure drawing cell (non-interactive; touches are handled by KeyboardGrid's multi-touch engine).
private final class KeyCellView: UIView {
    var stroke: KeyStroke = .space
    let face = UIView()
    let titleLabel = UILabel()
    let iconView = UIImageView()

    var fill: UIColor = .clear { didSet { updateFill() } }
    var pressedFill: UIColor = .clear { didSet { updateFill() } }
    var isPressed = false { didSet { if oldValue != isPressed { updateFill() } } }
    var isEnabledCell = true { didSet { updateFill(); alpha = isEnabledCell ? 1 : 0.45 } }
    var normalIcon: UIImage? { didSet { updateIcon() } }
    var pressedIcon: UIImage? { didSet { updateIcon() } }

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        isAccessibilityElement = true
        accessibilityTraits = .keyboardKey

        face.isUserInteractionEnabled = false
        face.layer.cornerRadius = 5.5
        face.layer.cornerCurve = .continuous
        face.layer.shadowColor = UIColor.black.cgColor
        face.layer.shadowOffset = CGSize(width: 0, height: 1)
        face.layer.shadowRadius = 0
        addSubview(face)

        titleLabel.isUserInteractionEnabled = false
        titleLabel.textAlignment = .center
        titleLabel.textColor = .label
        titleLabel.adjustsFontSizeToFitWidth = true
        titleLabel.minimumScaleFactor = 0.65
        addSubview(titleLabel)

        iconView.isUserInteractionEnabled = false
        iconView.contentMode = .center
        iconView.tintColor = .label
        addSubview(iconView)

        updateShadow()
    }

    required init?(coder: NSCoder) { fatalError() }

    func resetContent() {
        isPressed = false
        isEnabledCell = true
        isAccessibilityElement = true
        titleLabel.attributedText = nil
        titleLabel.text = nil
        titleLabel.textColor = .label
        titleLabel.isHidden = false
        normalIcon = nil
        pressedIcon = nil
        iconView.image = nil
        iconView.tintColor = .label
        iconView.isHidden = true
    }

    func setDimmed(_ dimmed: Bool) {
        face.alpha = dimmed ? 0.25 : 1
        titleLabel.alpha = dimmed ? 0 : 1
        iconView.alpha = dimmed ? 0 : 1
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let dx: CGFloat = bounds.width < 32 ? 1.8 : 2.8
        let dy: CGFloat = bounds.height < 44 ? 2.5 : 4.0
        let radius: CGFloat = bounds.height < 44 ? 4.5 : 5.5
        face.frame = bounds.insetBy(dx: dx, dy: dy)
        face.layer.cornerRadius = radius
        face.layer.shadowPath = UIBezierPath(roundedRect: face.bounds, cornerRadius: radius).cgPath
        titleLabel.frame = face.frame.insetBy(dx: 2, dy: 0)
        iconView.frame = face.frame
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateShadow()
        }
    }

    private func updateFill() {
        face.backgroundColor = (isPressed && isEnabledCell) ? pressedFill : fill
        updateIcon()
    }

    private func updateIcon() {
        let img = (isPressed && pressedIcon != nil) ? pressedIcon : normalIcon
        iconView.image = img
        iconView.isHidden = img == nil
        titleLabel.isHidden = img != nil
    }

    private func updateShadow() {
        face.layer.shadowOpacity = traitCollection.userInterfaceStyle == .dark ? 0.42 : 0.24
    }
}

// Kept as a real UIButton so system long-press input mode switcher keeps working via handleInputModeList(from:with:).
private final class GlobeKeyButton: UIButton {
    let face = UIView()
    var fill: UIColor = .clear { didSet { updateFill() } }
    var pressedFill: UIColor = .clear { didSet { updateFill() } }

    override init(frame: CGRect) {
        super.init(frame: frame)
        face.isUserInteractionEnabled = false
        face.layer.cornerRadius = 5.5
        face.layer.cornerCurve = .continuous
        face.layer.shadowColor = UIColor.black.cgColor
        face.layer.shadowOffset = CGSize(width: 0, height: 1)
        face.layer.shadowRadius = 0
        insertSubview(face, at: 0)
        tintColor = .label
        let config = UIImage.SymbolConfiguration(pointSize: 17, weight: .regular)
        setImage(UIImage(systemName: "globe", withConfiguration: config), for: .normal)
        accessibilityLabel = "切换键盘"
        updateShadow()
    }

    required init?(coder: NSCoder) { fatalError() }

    func setDimmed(_ dimmed: Bool) {
        face.alpha = dimmed ? 0.25 : 1
        imageView?.alpha = dimmed ? 0 : 1
    }

    override var isHighlighted: Bool {
        didSet { updateFill() }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let dx: CGFloat = bounds.width < 32 ? 1.8 : 2.8
        let dy: CGFloat = bounds.height < 44 ? 2.5 : 4.0
        let radius: CGFloat = bounds.height < 44 ? 4.5 : 5.5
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

    private func updateFill() {
        face.backgroundColor = isHighlighted ? pressedFill : fill
    }

    private func updateShadow() {
        face.layer.shadowOpacity = traitCollection.userInterfaceStyle == .dark ? 0.42 : 0.24
    }
}

final class KeyboardGrid: UIView {
    weak var controller: UIInputViewController?
    weak var popupOverlay: KeyPopupView?
    var send: ((PinyinSession.Event) -> Void)?
    var onCharacterTyped: (() -> Void)?
    var onTrackpadChanged: ((Bool) -> Void)?
    var onMoveCursor: ((Int) -> Bool)?

    private var chinese = true
    private var secure = false
    private var composing = false
    private var page = KeyPage.letters
    private enum Shift { case off, once, locked }
    private var shift = Shift.off
    private var lastShift: TimeInterval = 0
    private var globe = false

    // Pooled views to avoid view tree destruction on page/language changes
    private var cellPool = [KeyCellView]()
    private var rows = [[KeyCellView]]()
    private let globeButton = GlobeKeyButton()
    private var globeWired = false

    // Multi-touch tracking state
    private final class TouchTrack {
        let id: ObjectIdentifier
        var cell: KeyCellView?
        var stroke: KeyStroke
        let startPoint: CGPoint
        var committed = false
        var isTrackpad = false
        var deleteHoldTimer: Timer?
        var deleteRepeatTimer: Timer?
        var deleteCount = 0
        var deleteFiredDuringHold = false
        var spaceHoldTimer: Timer?

        init(id: ObjectIdentifier, cell: KeyCellView, stroke: KeyStroke, startPoint: CGPoint) {
            self.id = id
            self.cell = cell
            self.stroke = stroke
            self.startPoint = startPoint
        }

        func cancelTimers() {
            deleteHoldTimer?.invalidate(); deleteHoldTimer = nil
            deleteRepeatTimer?.invalidate(); deleteRepeatTimer = nil
            spaceHoldTimer?.invalidate(); spaceHoldTimer = nil
        }
    }

    private var activeTouches = [ObjectIdentifier: TouchTrack]()

    // Trackpad state
    private(set) var isTrackpadActive = false
    private var trackpadTouchID: ObjectIdentifier?
    private var trackpadLastX: CGFloat = 0
    private var trackpadAccumulator: CGFloat = 0
    private var trackpadVelocitySamples = [(time: TimeInterval, x: CGFloat)]()
    private var trackpadLastHaptic: TimeInterval = 0
    private var trackpadEdgeTimer: Timer?
    private var trackpadEdgeDir: Int = 0

    // Pre-warmed haptics
    private let lightImpact = UIImpactFeedbackGenerator(style: .light)
    private let mediumImpact = UIImpactFeedbackGenerator(style: .medium)
    private let selectionFeedback = UISelectionFeedbackGenerator()

    private var proxy: UITextDocumentProxy? { controller?.textDocumentProxy }

    private static let modifier = Palette.adaptive(0xc5cbd6, 0x33373f)
    private static let modifierPressed = Palette.adaptive(0xffffff, 0x4b515c)
    private static let normal = Palette.adaptive(0xffffff, 0x545861)
    private static let normalPressed = Palette.adaptive(0xd4dae3, 0x6f7480)
    private static let action = UIColor.systemBlue
    private static let actionPressed = Palette.adaptive(0x0060df, 0x0a74e8)

    override init(frame: CGRect) {
        super.init(frame: frame)
        isMultipleTouchEnabled = true
        isExclusiveTouch = false
        globeButton.fill = Self.modifier
        globeButton.pressedFill = Self.modifierPressed
        globeButton.isHidden = true
        addSubview(globeButton)
    }

    required init?(coder: NSCoder) { fatalError() }

    func prepareHaptics() {
        lightImpact.prepare()
        mediumImpact.prepare()
        selectionFeedback.prepare()
    }

    var isLettersPage: Bool { page == .letters }
    var isNumpadPage: Bool { page.isNumpad }

    func show(_ session: PinyinSession) {
        let changed = chinese != session.enabled || secure != session.secure
        let composingChanged = composing != session.composing
        chinese = session.enabled
        secure = session.secure
        composing = session.composing
        if changed {
            shift = .off
            configureLayout()
        }
        if changed || composingChanged {
            updateReturnKey()
        }
    }

    func applyPreferredLayout(_ layout: InputFieldProfile.PreferredLayout) {
        let target: KeyPage
        switch layout {
        case .letters: target = .letters
        case .numbers: target = .numbers
        case .numpad(let accessory): target = .numpad(accessory)
        }
        guard page != target || rows.isEmpty else { return }
        cancelAllTouches()
        lastShift = 0
        shift = .off
        page = target
        configureLayout()
    }

    func suspend() {
        cancelAllTouches()
    }

    func syncGlobe() {
        if let controller, globe != controller.needsInputModeSwitchKey {
            refresh()
        }
    }

    func refresh() {
        guard let controller else { return }
        if !globeWired {
            globeWired = true
            globeButton.addAction(UIAction { [weak self] _ in
                self?.cancelAllTouches()
                self?.send?(.reset)
            }, for: .touchDown)
            globeButton.addTarget(controller, action: #selector(UIInputViewController.handleInputModeList(from:with:)), for: .allTouchEvents)
        }
        if rows.isEmpty || globe != controller.needsInputModeSwitchKey {
            globe = controller.needsInputModeSwitchKey
            configureLayout()
        }
        updateReturnKey()
    }

    func reset(preferredLayout: InputFieldProfile.PreferredLayout = .letters) {
        cancelAllTouches()
        lastShift = 0
        shift = .off
        switch preferredLayout {
        case .letters: page = .letters
        case .numbers: page = .numbers
        case .numpad(let accessory): page = .numpad(accessory)
        }
        configureLayout()
        refresh()
    }

    func stopDeleting() {
        for track in activeTouches.values {
            track.deleteHoldTimer?.invalidate(); track.deleteHoldTimer = nil
            track.deleteRepeatTimer?.invalidate(); track.deleteRepeatTimer = nil
        }
    }

    // MARK: - Pooled Layout Construction (zero view destruction)

    private func borrowCell(at index: Int) -> KeyCellView {
        while cellPool.count <= index {
            let cell = KeyCellView()
            insertSubview(cell, belowSubview: globeButton)
            cellPool.append(cell)
        }
        let cell = cellPool[index]
        cell.isHidden = false
        cell.resetContent()
        return cell
    }

    private func configureLayout() {
        stopDeleting()
        var layout = page.rows.map { $0.map { KeyStroke.type(String($0)) } }
        switch page {
        case .numpad(let accessory):
            var bottom = [KeyStroke]()
            if globe { bottom.append(.globe) }
            bottom.append(.page(.letters))
            switch accessory {
            case .letters: break
            case .decimal: bottom.append(.type("."))
            case .phoneSymbols: bottom.append(.phoneSymbols)
            }
            bottom += [.type("0"), .delete, .enter]
            layout.append(bottom)
        case .letters, .numbers, .symbols:
            layout[2].insert(page == .letters ? (chinese ? .type("'") : .shift) : .page(page == .numbers ? .symbols : .numbers), at: 0)
            layout[2].append(.delete)
            var bottom: [KeyStroke] = [.page(page == .letters ? .numbers : .letters)]
            if globe { bottom.append(.globe) }
            bottom += [.language, .space, .enter]
            layout.append(bottom)
        }

        var poolIndex = 0
        rows = layout.map { rowStrokes in
            rowStrokes.map { stroke in
                let cell = borrowCell(at: poolIndex)
                poolIndex += 1
                configureCell(cell, stroke: stroke)
                return cell
            }
        }
        for i in poolIndex..<cellPool.count {
            cellPool[i].isHidden = true
            cellPool[i].isPressed = false
        }
        globeButton.isHidden = !globe
        updateCase()
        updateReturnKey()
        setNeedsLayout()
    }

    private func configureCell(_ cell: KeyCellView, stroke: KeyStroke) {
        cell.stroke = stroke
        cell.fill = Self.modifier
        cell.pressedFill = Self.modifierPressed
        cell.titleLabel.font = .systemFont(ofSize: 15.5, weight: .regular)
        cell.titleLabel.textColor = .label
        cell.isHidden = (stroke == .globe) // Globe slot is rendered by real globeButton

        switch stroke {
        case .type("'") where page == .letters:
            cell.titleLabel.text = "'"
            cell.titleLabel.font = .systemFont(ofSize: 22, weight: .medium)
            cell.accessibilityLabel = "分词符"
        case .type(let text):
            cell.fill = Self.normal
            cell.pressedFill = Self.normalPressed
            cell.titleLabel.text = text
            if page.isNumpad {
                let compact = bounds.height > 0 && bounds.height < 185
                cell.titleLabel.font = text == "."
                    ? .systemFont(ofSize: compact ? 22 : 26, weight: .medium)
                    : .systemFont(ofSize: compact ? 21 : 25, weight: .regular)
            } else {
                cell.titleLabel.font = .systemFont(ofSize: page == .letters ? 22.5 : 20.5, weight: .regular)
            }
            cell.accessibilityLabel = text == "." ? "小数点" : text
        case .page(let target):
            let title: String
            switch target {
            case .letters: title = "ABC"
            case .numbers, .numpad: title = "123"
            case .symbols: title = "#+="
            }
            cell.titleLabel.text = title
            cell.titleLabel.font = .systemFont(ofSize: 15, weight: .medium)
            cell.accessibilityLabel = target == .letters ? "切换字母键盘" : title
        case .phoneSymbols:
            cell.titleLabel.text = "+*#"
            cell.titleLabel.font = .systemFont(ofSize: 15, weight: .medium)
            cell.accessibilityLabel = "电话符号"
        case .language:
            cell.titleLabel.attributedText = Self.languageTitle(chinese: chinese)
            cell.accessibilityLabel = chinese ? "切换英文" : "切换中文"
            cell.isEnabledCell = !secure
        case .space:
            cell.fill = Self.normal
            cell.pressedFill = Self.normalPressed
            cell.titleLabel.text = chinese ? "空格" : "space"
            cell.accessibilityLabel = "空格"
        case .globe:
            cell.isAccessibilityElement = false
        case .delete:
            cell.accessibilityLabel = "退格"
            let cfg = UIImage.SymbolConfiguration(pointSize: 17.5, weight: .regular)
            cell.normalIcon = UIImage(systemName: "delete.left", withConfiguration: cfg)
            cell.pressedIcon = UIImage(systemName: "delete.left.fill", withConfiguration: cfg)
        case .shift, .enter:
            break
        }
    }

    private func updateCase() {
        guard page == .letters else { return }
        let shiftConfig = UIImage.SymbolConfiguration(pointSize: 17, weight: .regular)
        for row in rows {
            for cell in row {
                switch cell.stroke {
                case .type(let letter) where letter != "'":
                    let shown = shift == .off ? letter : letter.uppercased()
                    cell.titleLabel.text = shown
                    cell.accessibilityLabel = shown
                case .shift:
                    let symbol = shift == .locked ? "capslock.fill" : shift == .once ? "shift.fill" : "shift"
                    cell.normalIcon = UIImage(systemName: symbol, withConfiguration: shiftConfig)
                    cell.pressedIcon = nil
                    cell.accessibilityLabel = shift == .locked ? "大写锁定" : "切换大小写"
                    cell.fill = shift == .off ? Self.modifier : Self.normal
                    cell.pressedFill = shift == .off ? Self.modifierPressed : Self.normalPressed
                default: break
                }
            }
        }
    }

    private func updateReturnKey() {
        guard let key = rows.last?.last else { return }
        if composing {
            key.titleLabel.text = "确认"
            key.titleLabel.font = .systemFont(ofSize: 15.5, weight: .medium)
            key.fill = Self.modifier
            key.pressedFill = Self.modifierPressed
            key.titleLabel.textColor = .label
            key.accessibilityLabel = "确认"
            return
        }
        let display = InputFieldProfile.returnKeyDisplay(for: proxy?.returnKeyType ?? .default)
        key.titleLabel.text = display.title
        key.titleLabel.font = .systemFont(ofSize: 15.5, weight: display.isAction ? .medium : .regular)
        key.fill = display.isAction ? Self.action : Self.modifier
        key.pressedFill = display.isAction ? Self.actionPressed : Self.modifierPressed
        key.titleLabel.textColor = display.isAction ? .white : .label
        key.accessibilityLabel = display.title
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

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        let height = bounds.height
        guard width > 0, height > 0, !rows.isEmpty else { return }

        let rowH = height / 4
        if case .numpad = page {
            layoutNumpad(width: width, height: height, rowH: rowH)
            return
        }

        for (index, row) in rows.enumerated() {
            let inset = (index == 1 && page == .letters) ? width * 0.05 : 0
            var x = inset
            for cell in row {
                let w: CGFloat
                switch cell.stroke {
                case .enter: w = width * 0.24
                case .language: w = width * 0.14
                case .space: w = width * (globe ? 0.36 : 0.44)
                case .type("'") where page == .letters: w = width * 0.15
                case .globe: w = width * 0.12
                case .page where index == 3: w = width * (globe ? 0.14 : 0.18)
                case .shift, .page, .delete, .phoneSymbols: w = width * 0.15
                default:
                    w = index == 2
                        ? width * 0.7 / CGFloat(max(1, row.count - 2))
                        : (width - 2 * inset) / CGFloat(max(1, row.count))
                }
                let frame = CGRect(x: x, y: CGFloat(index) * rowH, width: w, height: rowH)
                cell.frame = frame
                if cell.stroke == .globe {
                    globeButton.frame = frame
                }
                x += w
            }
        }
    }

    private func layoutNumpad(width: CGFloat, height: CGFloat, rowH: CGFloat) {
        let colW = width / 3
        let compact = height < 185
        let digitFont = UIFont.systemFont(ofSize: compact ? 21 : 25, weight: .regular)
        let dotFont = UIFont.systemFont(ofSize: compact ? 22 : 26, weight: .medium)

        for index in 0..<min(3, rows.count) {
            let row = rows[index]
            let y = CGFloat(index) * rowH
            for (col, cell) in row.enumerated() {
                let x = CGFloat(col) * colW
                let w = (col == row.count - 1) ? max(0, width - x) : colW
                cell.frame = CGRect(x: x, y: y, width: w, height: rowH)
                cell.titleLabel.font = digitFont
            }
        }

        guard rows.count >= 4 else { return }
        let bottom = rows[3]
        let y = 3 * rowH
        // Bottom row aligns "0" directly under columns 2/5/8 (center third: [colW .. 2*colW]).
        // Left third holds ABC (+ globe / decimal / +*# as needed); right third holds ⌫ + Return.
        guard let zeroIdx = bottom.firstIndex(where: { $0.stroke == .type("0") }) else { return }
        let leftCells = Array(bottom[..<zeroIdx])
        let zeroCell = bottom[zeroIdx]
        let rightCells = Array(bottom[(zeroIdx + 1)...])

        // Left third [0 .. colW]
        var x: CGFloat = 0
        if leftCells.count == 1 {
            leftCells[0].frame = CGRect(x: 0, y: y, width: colW, height: rowH)
        } else if leftCells.count == 2 {
            let firstW: CGFloat = leftCells[0].stroke == .globe ? colW * 0.44 : colW * 0.47
            leftCells[0].frame = CGRect(x: 0, y: y, width: firstW, height: rowH)
            leftCells[1].frame = CGRect(x: firstW, y: y, width: colW - firstW, height: rowH)
        } else if leftCells.count >= 3 {
            let eachW = colW / CGFloat(leftCells.count)
            for (i, cell) in leftCells.enumerated() {
                let w = (i == leftCells.count - 1) ? (colW - x) : eachW
                cell.frame = CGRect(x: x, y: y, width: w, height: rowH)
                x += w
            }
        }
        for cell in leftCells {
            if cell.stroke == .globe {
                globeButton.frame = cell.frame
            } else if cell.stroke == .type(".") {
                cell.titleLabel.font = dotFont
            }
        }

        // Center third [colW .. 2*colW]
        zeroCell.frame = CGRect(x: colW, y: y, width: colW, height: rowH)
        zeroCell.titleLabel.font = digitFont

        // Right third [2*colW .. width]: ⌫ (46%) + Return (54%)
        let rightStart = colW * 2
        let rightTotal = max(0, width - rightStart)
        if rightCells.count == 2 {
            let delW = rightTotal * 0.46
            rightCells[0].frame = CGRect(x: rightStart, y: y, width: delW, height: rowH)
            rightCells[1].frame = CGRect(x: rightStart + delW, y: y, width: max(0, rightTotal - delW), height: rowH)
        } else if let only = rightCells.first {
            only.frame = CGRect(x: rightStart, y: y, width: rightTotal, height: rowH)
        }
    }

    // MARK: - Zero Dead-Zone Hit Testing

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard !isHidden, alpha > 0.01, isUserInteractionEnabled else { return nil }
        if !globeButton.isHidden && globeButton.frame.contains(point) {
            return globeButton
        }
        return bounds.contains(point) ? self : nil
    }

    private func cell(at point: CGPoint) -> KeyCellView? {
        guard !rows.isEmpty, bounds.height > 0, bounds.width > 0 else { return nil }
        let rowH = bounds.height / 4
        let clampedY = min(max(0, point.y), bounds.height - 0.5)
        let rowIndex = min(rows.count - 1, max(0, Int(clampedY / rowH)))
        let row = rows[rowIndex]
        guard !row.isEmpty else { return nil }

        let x = min(max(0, point.x), bounds.width)
        // Row 1 ('a'...'l'): outer 5% margins belong completely to 'a' and 'l' (zero dead zone).
        if rowIndex == 1 && page == .letters {
            if let first = row.first, x < first.frame.minX { return first }
            if let last = row.last, x >= last.frame.maxX { return last }
        }

        // Row 2 letter/modifier boundary tolerance: expand outer letters ('z', 'm') by 3pt into adjacent modifiers.
        if rowIndex == 2 && !page.isNumpad && row.count >= 4 {
            let leftMod = row[0]
            let firstLetter = row[1]
            if case .type(let s) = firstLetter.stroke, s != "'",
               x >= leftMod.frame.maxX - 3 && x < firstLetter.frame.maxX {
                return firstLetter
            }
            let lastLetter = row[row.count - 2]
            let rightMod = row[row.count - 1]
            if case .type = lastLetter.stroke,
               x >= lastLetter.frame.minX && x <= rightMod.frame.minX + 3 {
                return lastLetter
            }
        }

        for cell in row {
            if x >= cell.frame.minX && x <= cell.frame.maxX {
                if cell.stroke == .globe { return nil }
                return cell.isEnabledCell ? cell : nil
            }
        }
        // Clamp to nearest valid key in the row
        if let nearest = row.filter({ $0.stroke != .globe && $0.isEnabledCell })
            .min(by: { abs($0.frame.midX - x) < abs($1.frame.midX - x) }) {
            return nearest
        }
        return nil
    }

    // MARK: - Whole-Surface Multi-Touch Engine (Rollover + 0ms Feedback + Trackpad)

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        guard !isTrackpadActive else { return }
        for touch in touches {
            let point = touch.location(in: self)
            guard let target = cell(at: point) else { continue }
            let id = ObjectIdentifier(touch)

            // Rollover: if another finger is holding a character or space key, commit it immediately!
            for other in activeTouches.values where !other.committed && !other.isTrackpad {
                if other.stroke.isRolloverEligible, let otherCell = other.cell {
                    other.cancelTimers()
                    other.committed = true
                    otherCell.isPressed = false
                    popupOverlay?.dismiss(for: other.id, dwell: false)
                    commit(other.stroke)
                }
            }

            let track = TouchTrack(id: id, cell: target, stroke: target.stroke, startPoint: point)
            activeTouches[id] = track

            // 0ms sound + haptic feedback on touch down
            playKeyFeedback(for: target.stroke)
            target.isPressed = true
            showPopupIfNeeded(for: id, cell: target)

            if target.stroke == .delete {
                armDeleteRepeat(for: track)
            } else if target.stroke == .space && !composing {
                armSpaceTrackpad(for: track)
            }
        }
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent?) {
        for touch in touches {
            let id = ObjectIdentifier(touch)
            guard let track = activeTouches[id] else { continue }
            let point = touch.location(in: self)

            if track.isTrackpad && trackpadTouchID == id {
                handleTrackpadMove(to: point)
                continue
            }

            if track.committed { continue }

            // Cancel spacebar trackpad hold if user slides finger > 12pt before 340ms
            if track.spaceHoldTimer != nil {
                let dist = hypot(point.x - track.startPoint.x, point.y - track.startPoint.y)
                if dist > 12 {
                    track.spaceHoldTimer?.invalidate()
                    track.spaceHoldTimer = nil
                } else {
                    continue
                }
            }

            // Backspace stays locked onto delete once pressed
            if track.stroke == .delete {
                if point.y < -36 {
                    track.cancelTimers()
                    track.cell?.isPressed = false
                    track.cell = nil
                }
                continue
            }

            // Dragging far into top strip cancels accidental tap
            if point.y < -36 {
                track.cell?.isPressed = false
                track.cell = nil
                popupOverlay?.dismiss(for: id, dwell: false)
                continue
            }

            // Dynamic slide-to-retarget adjacent key (never silently drops slight thumb drift)
            if let nextCell = cell(at: point), nextCell !== track.cell {
                track.cell?.isPressed = false
                track.cell = nextCell
                track.stroke = nextCell.stroke
                nextCell.isPressed = true
                if nextCell.stroke.showsPopup {
                    showPopupIfNeeded(for: id, cell: nextCell)
                } else {
                    popupOverlay?.dismiss(for: id, dwell: false)
                }
            }
        }
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        for touch in touches {
            let id = ObjectIdentifier(touch)
            guard let track = activeTouches.removeValue(forKey: id) else { continue }
            track.cancelTimers()

            if track.isTrackpad && trackpadTouchID == id {
                endTrackpad()
                continue
            }

            let finalCell = track.cell
            finalCell?.isPressed = false

            if !track.committed, let stroke = finalCell?.stroke {
                if stroke == .delete && track.deleteFiredDuringHold {
                    popupOverlay?.dismiss(for: id, dwell: false)
                } else {
                    commit(stroke)
                    popupOverlay?.dismiss(for: id, dwell: stroke.showsPopup)
                }
            } else {
                popupOverlay?.dismiss(for: id, dwell: false)
            }
        }
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        for touch in touches {
            let id = ObjectIdentifier(touch)
            guard let track = activeTouches.removeValue(forKey: id) else { continue }
            track.cancelTimers()
            if track.isTrackpad && trackpadTouchID == id {
                endTrackpad()
            }
            track.cell?.isPressed = false
            popupOverlay?.dismiss(for: id, dwell: false)
        }
    }

    private func cancelAllTouches() {
        if isTrackpadActive { endTrackpad() }
        for track in activeTouches.values {
            track.cancelTimers()
            track.cell?.isPressed = false
        }
        activeTouches.removeAll()
        popupOverlay?.dismissAll()
    }

    private func playKeyFeedback(for stroke: KeyStroke) {
        UIDevice.current.playInputClick()
        let intensity: CGFloat = stroke.showsPopup ? 0.45 : 0.60
        lightImpact.impactOccurred(intensity: intensity)
        lightImpact.prepare()
    }

    private func showPopupIfNeeded(for id: ObjectIdentifier, cell: KeyCellView) {
        guard !page.isNumpad, cell.stroke.showsPopup, let overlay = popupOverlay,
              let text = cell.titleLabel.text, !text.isEmpty else { return }
        let frameInOverlay = convert(cell.frame, to: overlay)
        overlay.show(for: id, text: text, keyFrame: frameInOverlay)
    }

    // MARK: - Two-Stage Backspace Repeat (380ms hold -> 85ms x8 -> 40ms)

    private func armDeleteRepeat(for track: TouchTrack) {
        track.deleteHoldTimer = Timer.scheduledTimer(withTimeInterval: 0.38, repeats: false) { [weak self, weak track] _ in
            guard let self, let track, self.window != nil, self.activeTouches[track.id] === track else { return }
            track.deleteFiredDuringHold = true
            self.fireDeleteRepeat(for: track)
        }
    }

    private func fireDeleteRepeat(for track: TouchTrack) {
        guard window != nil, activeTouches[track.id] === track else { return }
        track.deleteCount += 1
        UIDevice.current.playInputClick()
        if track.deleteCount <= 8 || track.deleteCount % 2 == 0 {
            lightImpact.impactOccurred(intensity: 0.42)
            lightImpact.prepare()
        }
        commit(.delete)
        let interval: TimeInterval = track.deleteCount >= 9 ? 0.040 : 0.085
        track.deleteRepeatTimer?.invalidate()
        track.deleteRepeatTimer = Timer.scheduledTimer(withTimeInterval: interval, repeats: false) { [weak self, weak track] _ in
            guard let self, let track else { return }
            self.fireDeleteRepeat(for: track)
        }
    }

    // MARK: - Spacebar Trackpad (340ms hold when idle)

    private func armSpaceTrackpad(for track: TouchTrack) {
        track.spaceHoldTimer = Timer.scheduledTimer(withTimeInterval: 0.34, repeats: false) { [weak self, weak track] _ in
            guard let self, let track, self.window != nil,
                  !self.composing, self.activeTouches[track.id] === track, !track.committed else { return }
            self.beginTrackpad(for: track)
        }
    }

    private func beginTrackpad(for track: TouchTrack) {
        track.spaceHoldTimer = nil
        track.isTrackpad = true
        track.cell?.isPressed = false
        isTrackpadActive = true
        trackpadTouchID = track.id
        trackpadLastX = track.startPoint.x
        trackpadAccumulator = 0
        trackpadVelocitySamples = [(ProcessInfo.processInfo.systemUptime, track.startPoint.x)]
        trackpadEdgeDir = 0
        trackpadEdgeTimer?.invalidate()
        trackpadEdgeTimer = nil

        // Cancel any other lingering touches cleanly
        for (otherID, other) in activeTouches where otherID != track.id {
            other.cancelTimers()
            other.cell?.isPressed = false
            popupOverlay?.dismiss(for: otherID, dwell: false)
            activeTouches.removeValue(forKey: otherID)
        }

        mediumImpact.impactOccurred(intensity: 0.72)
        mediumImpact.prepare()
        selectionFeedback.prepare()
        setTrackpadDimmed(true)
        onTrackpadChanged?(true)
    }

    private func handleTrackpadMove(to point: CGPoint) {
        let now = ProcessInfo.processInfo.systemUptime
        let dx = point.x - trackpadLastX
        trackpadLastX = point.x

        // Track 50ms velocity window for subtle acceleration on fast swipes
        trackpadVelocitySamples.append((now, point.x))
        trackpadVelocitySamples.removeAll { now - $0.time > 0.05 }
        var vx: CGFloat = 0
        if let oldest = trackpadVelocitySamples.first, now - oldest.time > 0.008 {
            vx = abs(point.x - oldest.x) / CGFloat(now - oldest.time)
        }

        let baseStep: CGFloat = bounds.height < 185 ? 11.0 : 9.0
        let accel = max(0, vx - 350) / 140
        let step = min(baseStep, max(5.0, baseStep - accel))

        trackpadAccumulator += dx
        while abs(trackpadAccumulator) >= step {
            let dir = trackpadAccumulator > 0 ? 1 : -1
            stepCursor(dir)
            trackpadAccumulator -= CGFloat(dir) * step
        }

        // Edge auto-scroll when resting finger within 20pt of left/right edge
        let edgeMargin: CGFloat = 20
        if point.x <= edgeMargin && (dx <= 0 || trackpadEdgeDir == -1) {
            startEdgeScroll(dir: -1)
        } else if point.x >= bounds.width - edgeMargin && (dx >= 0 || trackpadEdgeDir == 1) {
            startEdgeScroll(dir: 1)
        } else {
            stopEdgeScroll()
        }
    }

    private func stepCursor(_ dir: Int) {
        let moved = onMoveCursor?(dir) ?? false
        if moved {
            let now = ProcessInfo.processInfo.systemUptime
            if now - trackpadLastHaptic >= 0.028 {
                trackpadLastHaptic = now
                selectionFeedback.selectionChanged()
                selectionFeedback.prepare()
            }
        }
    }

    private func startEdgeScroll(dir: Int) {
        guard trackpadEdgeDir != dir || trackpadEdgeTimer == nil else { return }
        trackpadEdgeDir = dir
        trackpadEdgeTimer?.invalidate()
        trackpadEdgeTimer = Timer.scheduledTimer(withTimeInterval: 0.11, repeats: true) { [weak self] timer in
            guard let self, self.isTrackpadActive, self.window != nil else { timer.invalidate(); return }
            self.stepCursor(dir)
        }
    }

    private func stopEdgeScroll() {
        trackpadEdgeDir = 0
        trackpadEdgeTimer?.invalidate()
        trackpadEdgeTimer = nil
    }

    private func endTrackpad() {
        stopEdgeScroll()
        isTrackpadActive = false
        trackpadTouchID = nil
        trackpadAccumulator = 0
        trackpadVelocitySamples.removeAll()
        setTrackpadDimmed(false)
        onTrackpadChanged?(false)
    }

    private func setTrackpadDimmed(_ dimmed: Bool) {
        let apply = {
            for cell in self.cellPool where !cell.isHidden {
                cell.setDimmed(dimmed)
            }
            self.globeButton.setDimmed(dimmed)
        }
        if UIAccessibility.isReduceMotionEnabled {
            apply()
        } else {
            UIView.animate(withDuration: 0.14, delay: 0, options: [.beginFromCurrentState, .curveEaseOut], animations: apply)
        }
    }

    // MARK: - Key Commit

    private func commit(_ stroke: KeyStroke) {
        guard proxy != nil else { return }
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
            if wasChinese == chinese && !wasLetters { configureLayout() }
        case .page(let target):
            send?(.numbers)
            page = target
            configureLayout()
        case .phoneSymbols:
            send?(.numbers)
            page = .symbols
            configureLayout()
        case .type(let text):
            onCharacterTyped?()
            send?(.type(shift != .off && text.count == 1 ? text.uppercased() : text))
            if shift == .once { shift = .off; updateCase() }
        case .space:
            onCharacterTyped?()
            send?(.space)
            if page == .numbers || page == .symbols { page = .letters; configureLayout() }
        case .enter:
            onCharacterTyped?()
            send?(.enter)
            if page == .numbers || page == .symbols { page = .letters; configureLayout() }
        case .delete:
            send?(.delete)
        case .globe:
            return
        }
        updateReturnKey()
    }
}
