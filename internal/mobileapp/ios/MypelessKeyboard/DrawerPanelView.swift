import UIKit

// 2x4 Card Grid Drawer + inline Compute Host selector + inline UILexicon Common Phrases list.
// Fits strictly within the fixed keyboard body area (216pt portrait / 160pt landscape, zero height jump).
final class DrawerPanelView: UIView {
    enum Page: Equatable {
        case grid
        case hosts
        case phrases
    }

    struct HostRow {
        let index: Int?
        let title: String
        let detail: String
        let dotColor: UIColor
        let selected: Bool
    }

    private final class DrawerCardButton: UIButton {
        let iconView = UIImageView()
        let titleLbl = UILabel()
        let badgeDot = UIView()
        var isAccentActive = false { didSet { updateVisuals() } }
        var baseIconTint: UIColor = Palette.primary { didSet { updateVisuals() } }

        override init(frame: CGRect) {
            super.init(frame: frame)
            layer.cornerCurve = .continuous
            layer.shadowColor = UIColor.black.cgColor
            layer.shadowOffset = CGSize(width: 0, height: 1)
            layer.shadowRadius = 2.5
            layer.borderWidth = 0.5

            iconView.contentMode = .scaleAspectFit
            iconView.isUserInteractionEnabled = false
            addSubview(iconView)

            titleLbl.textAlignment = .center
            titleLbl.lineBreakMode = .byTruncatingTail
            titleLbl.adjustsFontSizeToFitWidth = true
            titleLbl.minimumScaleFactor = 0.82
            titleLbl.isUserInteractionEnabled = false
            addSubview(titleLbl)

            badgeDot.isUserInteractionEnabled = false
            badgeDot.layer.cornerRadius = 3.5
            badgeDot.isHidden = true
            addSubview(badgeDot)

            updateVisuals()
        }

        required init?(coder: NSCoder) { fatalError() }

        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                updateVisuals()
                guard !UIAccessibility.isReduceMotionEnabled else { transform = .identity; return }
                UIView.animate(withDuration: isHighlighted ? 0.09 : 0.18, delay: 0,
                               options: [.beginFromCurrentState, .allowUserInteraction, .curveEaseOut]) {
                    self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.96, y: 0.96) : .identity
                }
            }
        }

        override func layoutSubviews() {
            super.layoutSubviews()
            let w = bounds.width
            let h = bounds.height
            let compact = h < 76
            let radius: CGFloat = compact ? 11 : 14
            layer.cornerRadius = radius
            layer.shadowPath = UIBezierPath(roundedRect: bounds, cornerRadius: radius).cgPath

            let iconSize: CGFloat = compact ? 20 : 24
            let gap: CGFloat = compact ? 4 : 7
            let labelH: CGFloat = compact ? 15 : 17
            let totalH = iconSize + gap + labelH
            let topY = max(4, floor((h - totalH) / 2))

            iconView.frame = CGRect(x: (w - iconSize) / 2, y: topY, width: iconSize, height: iconSize)
            titleLbl.font = .systemFont(ofSize: compact ? 11 : 12, weight: .medium)
            titleLbl.frame = CGRect(x: 4, y: topY + iconSize + gap, width: max(0, w - 8), height: labelH)

            let dotSize: CGFloat = 7
            badgeDot.layer.cornerRadius = dotSize / 2
            badgeDot.frame = CGRect(x: w - dotSize - 8, y: 8, width: dotSize, height: dotSize)
        }

        override func traitCollectionDidChange(_ previous: UITraitCollection?) {
            super.traitCollectionDidChange(previous)
            if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
                updateVisuals()
            }
        }

        private func updateVisuals() {
            let dark = traitCollection.userInterfaceStyle == .dark
            backgroundColor = isHighlighted ? Palette.pressed : Palette.surface
            layer.shadowOpacity = dark ? 0.24 : 0.06
            let border = isAccentActive ? Palette.indigo.withAlphaComponent(0.65) : Palette.border
            layer.borderColor = border.resolvedColor(with: traitCollection).cgColor
            iconView.tintColor = isAccentActive ? Palette.indigo : baseIconTint
            titleLbl.textColor = isAccentActive ? Palette.indigo : Palette.primary
        }
    }

    var onStartVoice: (() -> Void)?
    var onPolish: (() -> Void)?
    var onPaste: (() -> Void)?
    var onPickPhrase: ((String) -> Void)?
    var onSelectHost: ((Int?) -> Void)?
    var onCycleOneHanded: (() -> Void)?
    var onToggleNumpad: (() -> Void)?
    var onDismissKeyboard: (() -> Void)?
    var onOpenSettings: (() -> Void)?
    var onPageChanged: ((Page) -> Void)?

    private(set) var page: Page = .grid

    // Page 1: 2x4 Card Grid
    private let gridContainer = UIView()
    private let voiceCard = DrawerCardButton(type: .custom)
    private let polishCard = DrawerCardButton(type: .custom)
    private let clipboardCard = DrawerCardButton(type: .custom)
    private let phrasesCard = DrawerCardButton(type: .custom)
    private let hostsCard = DrawerCardButton(type: .custom)
    private let oneHandedCard = DrawerCardButton(type: .custom)
    private let numpadCard = DrawerCardButton(type: .custom)
    private let hideCard = DrawerCardButton(type: .custom)
    private var cards: [DrawerCardButton] {
        [voiceCard, polishCard, clipboardCard, phrasesCard,
         hostsCard, oneHandedCard, numpadCard, hideCard]
    }

    // Sub-page shared header (Hosts & Common Phrases)
    private let subContainer = UIView()
    private let subBackButton = UIButton(type: .system)
    private let subTitleLabel = UILabel()

    // Page 2: Compute Hosts list
    private let hostScroll = UIScrollView()
    private var hostButtons = [UIView]()

    // Page 3: Common Phrases (UILexicon Text Replacements)
    private let phrasesScroll = UIScrollView()
    private var phraseRows = [UIView]()
    private let phrasesEmptyLabel = UILabel()
    private var currentPhrases = [LexiconPhrase]()

    // Floating feedback toast
    private let bannerLabel = UILabel()
    private var bannerWork: DispatchWorkItem?
    private var lastCompact: Bool?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = Palette.canvas
        setupGrid()
        setupSubPages()
        setupBanner()
        showPage(.grid, notify: false)
    }

    required init?(coder: NSCoder) { fatalError() }

    private func setupGrid() {
        addSubview(gridContainer)

        configureCard(voiceCard, title: "语音转文字", tint: Palette.adaptive(0x059669, 0x34d399)) { [weak self] in
            self?.onStartVoice?()
        }
        configureCard(polishCard, title: "AI 润色", tint: Palette.indigo) { [weak self] in
            self?.onPolish?()
        }
        configureCard(clipboardCard, title: "剪贴板", tint: Palette.primary) { [weak self] in
            self?.onPaste?()
        }
        configureCard(phrasesCard, title: "常用语", tint: Palette.primary) { [weak self] in
            self?.showPage(.phrases)
        }
        configureCard(hostsCard, title: "切换电脑", tint: Palette.primary) { [weak self] in
            self?.showPage(.hosts)
        }
        configureCard(oneHandedCard, title: "单手模式", tint: Palette.primary) { [weak self] in
            self?.onCycleOneHanded?()
        }
        configureCard(numpadCard, title: "数字键盘", tint: Palette.primary) { [weak self] in
            self?.onToggleNumpad?()
        }
        configureCard(hideCard, title: "收起键盘", tint: Palette.primary) { [weak self] in
            self?.onDismissKeyboard?()
        }
    }

    private func configureCard(_ card: DrawerCardButton, title: String, tint: UIColor, action: @escaping () -> Void) {
        card.titleLbl.text = title
        card.accessibilityLabel = title
        card.baseIconTint = tint
        card.addAction(UIAction { _ in action() }, for: .touchUpInside)
        gridContainer.addSubview(card)
    }

    private func setupSubPages() {
        subContainer.isHidden = true
        addSubview(subContainer)

        let backCfg = UIImage.SymbolConfiguration(pointSize: 13, weight: .semibold)
        subBackButton.setImage(UIImage(systemName: "chevron.left", withConfiguration: backCfg), for: .normal)
        subBackButton.setTitle(" 返回", for: .normal)
        subBackButton.titleLabel?.font = .systemFont(ofSize: 13.5, weight: .medium)
        subBackButton.tintColor = Palette.primary
        subBackButton.setTitleColor(Palette.primary, for: .normal)
        subBackButton.contentHorizontalAlignment = .leading
        subBackButton.accessibilityLabel = "返回功能网格"
        subBackButton.addAction(UIAction { [weak self] _ in self?.showPage(.grid) }, for: .touchUpInside)
        subContainer.addSubview(subBackButton)

        subTitleLabel.font = .systemFont(ofSize: 13, weight: .semibold)
        subTitleLabel.textColor = Palette.secondary
        subTitleLabel.textAlignment = .center
        subContainer.addSubview(subTitleLabel)

        hostScroll.backgroundColor = Palette.surface
        hostScroll.layer.cornerRadius = 14
        hostScroll.layer.cornerCurve = .continuous
        hostScroll.alwaysBounceVertical = true
        hostScroll.scrollsToTop = false
        hostScroll.disableKeyboardScrollEdgeEffects()
        subContainer.addSubview(hostScroll)

        phrasesScroll.backgroundColor = Palette.surface
        phrasesScroll.layer.cornerRadius = 14
        phrasesScroll.layer.cornerCurve = .continuous
        phrasesScroll.alwaysBounceVertical = true
        phrasesScroll.scrollsToTop = false
        phrasesScroll.disableKeyboardScrollEdgeEffects()
        subContainer.addSubview(phrasesScroll)

        phrasesEmptyLabel.text = "暂无系统常用语\n可在系统「设置 › 通用 › 键盘 › 文本替换」中添加"
        phrasesEmptyLabel.font = .systemFont(ofSize: 13, weight: .medium)
        phrasesEmptyLabel.textColor = Palette.secondary
        phrasesEmptyLabel.textAlignment = .center
        phrasesEmptyLabel.numberOfLines = 3
        phrasesEmptyLabel.isHidden = true
        phrasesScroll.addSubview(phrasesEmptyLabel)
    }

    private func setupBanner() {
        bannerLabel.font = .systemFont(ofSize: 12.5, weight: .medium)
        bannerLabel.textColor = Palette.warning
        bannerLabel.textAlignment = .center
        bannerLabel.numberOfLines = 2
        bannerLabel.adjustsFontSizeToFitWidth = true
        bannerLabel.minimumScaleFactor = 0.85
        bannerLabel.backgroundColor = Palette.surface
        bannerLabel.layer.cornerRadius = 10
        bannerLabel.layer.cornerCurve = .continuous
        bannerLabel.layer.borderWidth = 0.5
        bannerLabel.layer.borderColor = Palette.amber.withAlphaComponent(0.55).cgColor
        bannerLabel.clipsToBounds = true
        bannerLabel.isHidden = true
        addSubview(bannerLabel)
    }

    private func updateCardSymbols(compact: Bool, oneHandedMode: OneHandedMode) {
        let cfg = UIImage.SymbolConfiguration(pointSize: compact ? 18 : 21, weight: .medium)
        voiceCard.iconView.image = UIImage(systemName: "mic.fill", withConfiguration: cfg)
        polishCard.iconView.image = UIImage(systemName: "sparkles", withConfiguration: cfg)
        clipboardCard.iconView.image = UIImage(systemName: "doc.on.clipboard", withConfiguration: cfg)
        phrasesCard.iconView.image = UIImage(systemName: "text.quote", withConfiguration: cfg)
        hostsCard.iconView.image = UIImage(systemName: "desktopcomputer", withConfiguration: cfg)
        let handSymbol: String
        switch oneHandedMode {
        case .left: handSymbol = "keyboard.onehanded.left"
        case .right: handSymbol = "keyboard.onehanded.right"
        case .off: handSymbol = "keyboard.onehanded.left"
        }
        oneHandedCard.iconView.image = UIImage(systemName: handSymbol, withConfiguration: cfg)
        numpadCard.iconView.image = UIImage(systemName: "number.square", withConfiguration: cfg)
        hideCard.iconView.image = UIImage(systemName: "keyboard.chevron.compact.down", withConfiguration: cfg)
    }

    private var currentOneHandedMode: OneHandedMode = .off

    func showPage(_ next: Page, notify: Bool = true) {
        let changed = page != next
        page = next
        gridContainer.isHidden = next != .grid
        subContainer.isHidden = next == .grid
        hostScroll.isHidden = next != .hosts
        phrasesScroll.isHidden = next != .phrases
        switch next {
        case .grid:
            break
        case .hosts:
            subTitleLabel.text = "选择算力电脑"
        case .phrases:
            subTitleLabel.text = currentPhrases.isEmpty ? "系统常用语" : "系统常用语 (\(currentPhrases.count))"
        }
        setNeedsLayout()
        if changed && notify {
            onPageChanged?(next)
        }
    }

    func updateCardState(
        oneHandedMode: OneHandedMode,
        numpadActive: Bool,
        hostDotColor: UIColor,
        hasFullAccess: Bool
    ) {
        currentOneHandedMode = oneHandedMode
        oneHandedCard.titleLbl.text = oneHandedMode.shortLabel
        oneHandedCard.accessibilityLabel = oneHandedMode.shortLabel
        oneHandedCard.isAccentActive = oneHandedMode != .off

        numpadCard.isAccentActive = numpadActive
        numpadCard.titleLbl.text = numpadActive ? "字母键盘" : "数字键盘"
        numpadCard.accessibilityLabel = numpadActive ? "切换字母键盘" : "切换数字键盘"

        hostsCard.badgeDot.backgroundColor = hostDotColor
        hostsCard.badgeDot.isHidden = false

        clipboardCard.baseIconTint = hasFullAccess ? Palette.primary : Palette.secondary

        let compact = bounds.height > 0 && bounds.height < 185
        updateCardSymbols(compact: compact, oneHandedMode: oneHandedMode)
    }

    func showBanner(_ message: String) {
        bannerWork?.cancel()
        bannerLabel.text = "  " + message + "  "
        bannerLabel.isHidden = false
        bringSubviewToFront(bannerLabel)
        setNeedsLayout()
        let work = DispatchWorkItem { [weak self] in
            self?.bannerLabel.isHidden = true
            self?.setNeedsLayout()
        }
        bannerWork = work
        let duration: TimeInterval = message.count > 18 ? 3.5 : 2.5
        DispatchQueue.main.asyncAfter(deadline: .now() + duration, execute: work)
    }

    func clearBanner() {
        bannerWork?.cancel()
        bannerWork = nil
        bannerLabel.isHidden = true
    }

    func updateHosts(_ rows: [HostRow], emptyHint: String? = nil) {
        hostButtons.forEach { $0.removeFromSuperview() }
        hostButtons.removeAll()

        if rows.isEmpty {
            let button = UIButton(type: .system)
            button.setTitle(emptyHint ?? "尚未配对电脑，轻点打开主 App 设置", for: .normal)
            button.titleLabel?.font = .systemFont(ofSize: 13.5, weight: .medium)
            button.setTitleColor(Palette.secondary, for: .normal)
            button.titleLabel?.numberOfLines = 2
            button.titleLabel?.textAlignment = .center
            button.addAction(UIAction { [weak self] _ in self?.onOpenSettings?() }, for: .touchUpInside)
            hostScroll.addSubview(button)
            hostButtons.append(button)
            setNeedsLayout()
            return
        }

        for (i, row) in rows.enumerated() {
            let button = UIButton(type: .system)
            button.tag = i
            button.accessibilityLabel = row.title + "，" + row.detail
            if row.selected { button.accessibilityTraits.insert(.selected) }

            if i > 0 {
                let sep = UIView()
                sep.tag = 9001
                sep.backgroundColor = Palette.border
                sep.isUserInteractionEnabled = false
                button.addSubview(sep)
            }

            let dot = UIView()
            dot.tag = 9002
            dot.layer.cornerRadius = 3.5
            dot.backgroundColor = row.dotColor
            dot.isUserInteractionEnabled = false
            button.addSubview(dot)

            let title = UILabel()
            title.tag = 9003
            title.text = row.title
            title.font = .systemFont(ofSize: 14, weight: .semibold)
            title.textColor = Palette.primary
            title.lineBreakMode = .byTruncatingTail
            title.isUserInteractionEnabled = false
            button.addSubview(title)

            let detail = UILabel()
            detail.tag = 9004
            detail.text = row.detail
            detail.font = .systemFont(ofSize: 12, weight: .regular)
            detail.textColor = Palette.secondary
            detail.textAlignment = .right
            detail.lineBreakMode = .byTruncatingTail
            detail.isUserInteractionEnabled = false
            button.addSubview(detail)

            let check = UIImageView(image: UIImage(systemName: "checkmark",
                                                   withConfiguration: UIImage.SymbolConfiguration(pointSize: 13, weight: .bold)))
            check.tag = 9005
            check.tintColor = Palette.rgb(0x059669)
            check.alpha = row.selected ? 1 : 0
            check.contentMode = .scaleAspectFit
            check.isUserInteractionEnabled = false
            button.addSubview(check)

            let targetIndex = row.index
            button.addAction(UIAction { [weak self] _ in
                self?.onSelectHost?(targetIndex)
            }, for: .touchUpInside)

            hostScroll.addSubview(button)
            hostButtons.append(button)
        }
        setNeedsLayout()
    }

    func updatePhrases(_ phrases: [LexiconPhrase]) {
        currentPhrases = phrases
        phraseRows.forEach { $0.removeFromSuperview() }
        phraseRows.removeAll()
        if page == .phrases {
            subTitleLabel.text = phrases.isEmpty ? "系统常用语" : "系统常用语 (\(phrases.count))"
        }
        phrasesEmptyLabel.isHidden = !phrases.isEmpty
        guard !phrases.isEmpty else {
            setNeedsLayout()
            return
        }

        for (i, item) in phrases.enumerated() {
            let button = UIButton(type: .system)
            button.accessibilityLabel = item.text + "，快捷词 " + item.shortcut

            if i > 0 {
                let sep = UIView()
                sep.tag = 9101
                sep.backgroundColor = Palette.border
                sep.isUserInteractionEnabled = false
                button.addSubview(sep)
            }

            let phraseLabel = UILabel()
            phraseLabel.tag = 9102
            phraseLabel.text = item.text
            phraseLabel.font = .systemFont(ofSize: 14, weight: .medium)
            phraseLabel.textColor = Palette.primary
            phraseLabel.lineBreakMode = .byTruncatingTail
            phraseLabel.isUserInteractionEnabled = false
            button.addSubview(phraseLabel)

            let shortcutBadge = UILabel()
            shortcutBadge.tag = 9103
            shortcutBadge.text = item.shortcut
            shortcutBadge.font = .systemFont(ofSize: 11.5, weight: .medium)
            shortcutBadge.textColor = Palette.secondary
            shortcutBadge.textAlignment = .center
            shortcutBadge.backgroundColor = Palette.canvas
            shortcutBadge.layer.cornerRadius = 6
            shortcutBadge.layer.cornerCurve = .continuous
            shortcutBadge.clipsToBounds = true
            shortcutBadge.isUserInteractionEnabled = false
            button.addSubview(shortcutBadge)

            let textToInsert = item.text
            button.addAction(UIAction { [weak self] _ in
                self?.onPickPhrase?(textToInsert)
            }, for: .touchUpInside)

            phrasesScroll.addSubview(button)
            phraseRows.append(button)
        }
        setNeedsLayout()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let w = bounds.width
        let h = bounds.height
        guard w > 0, h > 0 else { return }

        let compact = h < 185
        if lastCompact != compact {
            lastCompact = compact
            updateCardSymbols(compact: compact, oneHandedMode: currentOneHandedMode)
        }

        gridContainer.frame = bounds
        subContainer.frame = bounds

        // 1. 2x4 Card Grid layout
        let padX: CGFloat = 10
        let padTop: CGFloat = compact ? 4 : 6
        let padBottom: CGFloat = compact ? 6 : 8
        let gapX: CGFloat = compact ? 7 : 8
        let gapY: CGFloat = compact ? 6 : 8
        let cardW = max(20, (w - padX * 2 - gapX * 3) / 4)
        let cardH = max(24, (h - padTop - padBottom - gapY) / 2)

        for (i, card) in cards.enumerated() {
            let row = i / 4
            let col = i % 4
            let x = padX + CGFloat(col) * (cardW + gapX)
            let y = padTop + CGFloat(row) * (cardH + gapY)
            card.frame = CGRect(x: x, y: y, width: cardW, height: cardH)
        }

        // 2. Sub-page layout (Hosts & Common Phrases)
        let headerH: CGFloat = compact ? 26 : 30
        subBackButton.frame = CGRect(x: padX, y: 0, width: 72, height: headerH)
        subTitleLabel.frame = CGRect(x: 84, y: 0, width: max(40, w - 168), height: headerH)

        let listFrame = CGRect(x: padX, y: headerH + 4, width: max(40, w - padX * 2), height: max(40, h - headerH - 10))
        hostScroll.frame = listFrame
        phrasesScroll.frame = listFrame

        let hairline = 1 / max(traitCollection.displayScale, 2)
        layoutHostRows(in: listFrame.width, hairline: hairline, compact: compact)
        layoutPhraseRows(in: listFrame.width, height: listFrame.height, hairline: hairline, compact: compact)

        // 3. Banner overlay
        if !bannerLabel.isHidden {
            let bannerW = max(120, w - padX * 2)
            let fit = bannerLabel.sizeThatFits(CGSize(width: max(0, bannerW - 16), height: 48))
            let bannerH = max(28, min(42, ceil(fit.height) + 10))
            bannerLabel.frame = CGRect(x: padX, y: 4, width: bannerW, height: bannerH)
        }
    }

    private func layoutHostRows(in sw: CGFloat, hairline: CGFloat, compact: Bool) {
        if hostButtons.count == 1, hostButtons[0].viewWithTag(9003) == nil {
            hostButtons[0].frame = hostScroll.bounds.insetBy(dx: 12, dy: 8)
            hostScroll.contentSize = hostScroll.bounds.size
            return
        }
        let rowH: CGFloat = compact ? 38 : 42
        for (i, rowView) in hostButtons.enumerated() {
            rowView.frame = CGRect(x: 0, y: CGFloat(i) * rowH, width: sw, height: rowH)
            rowView.viewWithTag(9001)?.frame = CGRect(x: 12, y: 0, width: max(0, sw - 24), height: hairline)
            rowView.viewWithTag(9002)?.frame = CGRect(x: 14, y: (rowH - 7) / 2, width: 7, height: 7)
            let checkW: CGFloat = 18
            rowView.viewWithTag(9005)?.frame = CGRect(x: sw - 14 - checkW, y: (rowH - 18) / 2, width: checkW, height: 18)
            let detailW = min(sw * 0.45, 160)
            rowView.viewWithTag(9004)?.frame = CGRect(x: sw - 14 - checkW - 8 - detailW, y: 0, width: detailW, height: rowH)
            let titleX: CGFloat = 29
            let titleW = max(40, (sw - 14 - checkW - 8 - detailW) - titleX - 8)
            rowView.viewWithTag(9003)?.frame = CGRect(x: titleX, y: 0, width: titleW, height: rowH)
        }
        hostScroll.contentSize = CGSize(width: sw, height: CGFloat(hostButtons.count) * rowH)
    }

    private func layoutPhraseRows(in sw: CGFloat, height sh: CGFloat, hairline: CGFloat, compact: Bool) {
        if phraseRows.isEmpty {
            phrasesEmptyLabel.frame = CGRect(x: 16, y: 8, width: max(0, sw - 32), height: max(20, sh - 16))
            phrasesScroll.contentSize = CGSize(width: sw, height: sh)
            return
        }
        let rowH: CGFloat = compact ? 38 : 42
        for (i, rowView) in phraseRows.enumerated() {
            rowView.frame = CGRect(x: 0, y: CGFloat(i) * rowH, width: sw, height: rowH)
            rowView.viewWithTag(9101)?.frame = CGRect(x: 12, y: 0, width: max(0, sw - 24), height: hairline)
            var badgeW: CGFloat = 44
            if let badge = rowView.viewWithTag(9103) as? UILabel {
                let textW = ceil(((badge.text ?? "") as NSString).size(withAttributes: [.font: badge.font as Any]).width)
                badgeW = min(92, max(34, textW + 14))
                let badgeH: CGFloat = 22
                badge.frame = CGRect(x: sw - 12 - badgeW, y: (rowH - badgeH) / 2, width: badgeW, height: badgeH)
            }
            let textW = max(40, sw - 14 - 12 - badgeW - 10)
            rowView.viewWithTag(9102)?.frame = CGRect(x: 14, y: 0, width: textW, height: rowH)
        }
        phrasesScroll.contentSize = CGSize(width: sw, height: CGFloat(phraseRows.count) * rowH)
    }
}
