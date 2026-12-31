import UIKit

// Deduplicated 2x3 Wide Workbench Drawer + inline Compute Host selector + inline UILexicon Common Phrases list.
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

    private enum BadgeTone {
        case slate
        case teal
        case indigo
        case blue
        case muted

        var badgeFill: UIColor {
            switch self {
            case .slate: return Palette.slateBadge
            case .teal: return Palette.mintSoft
            case .indigo: return Palette.indigoSoft
            case .blue: return Palette.blueSoft
            case .muted: return Palette.slateBadge
            }
        }

        var iconColor: UIColor {
            switch self {
            case .slate: return Palette.primary
            case .teal: return Palette.mintIcon
            case .indigo: return Palette.indigoIcon
            case .blue: return Palette.blueAccent
            case .muted: return Palette.secondary
            }
        }
    }

    private final class DrawerCardButton: UIButton {
        let iconBadge = UIView()
        let iconView = UIImageView()
        let titleLbl = UILabel()
        let subtitleLbl = UILabel()

        var badgeTone: BadgeTone = .slate { didSet { updateVisuals() } }
        var isAccentActive = false { didSet { updateVisuals() } }

        override init(frame: CGRect) {
            super.init(frame: frame)
            layer.cornerCurve = .continuous
            layer.shadowColor = Palette.rgb(0x0f172a).cgColor
            layer.shadowOffset = CGSize(width: 0, height: 1)
            layer.shadowRadius = 2.5
            layer.borderWidth = 0.5

            iconBadge.isUserInteractionEnabled = false
            iconBadge.layer.cornerCurve = .continuous
            addSubview(iconBadge)

            iconView.contentMode = .center
            iconView.isUserInteractionEnabled = false
            iconBadge.addSubview(iconView)

            titleLbl.textAlignment = .center
            titleLbl.lineBreakMode = .byTruncatingTail
            titleLbl.adjustsFontSizeToFitWidth = true
            titleLbl.minimumScaleFactor = 0.85
            titleLbl.isUserInteractionEnabled = false
            addSubview(titleLbl)

            subtitleLbl.textAlignment = .center
            subtitleLbl.lineBreakMode = .byTruncatingTail
            subtitleLbl.adjustsFontSizeToFitWidth = true
            subtitleLbl.minimumScaleFactor = 0.85
            subtitleLbl.isUserInteractionEnabled = false
            addSubview(subtitleLbl)

            updateVisuals()
        }

        required init?(coder: NSCoder) { fatalError() }

        override var isHighlighted: Bool {
            didSet {
                guard oldValue != isHighlighted else { return }
                updateVisuals()
                guard !UIAccessibility.isReduceMotionEnabled else { transform = .identity; return }
                UIView.animate(
                    withDuration: isHighlighted ? 0.09 : 0.22,
                    delay: 0,
                    usingSpringWithDamping: 0.74,
                    initialSpringVelocity: 0.2,
                    options: [.beginFromCurrentState, .allowUserInteraction]
                ) {
                    self.transform = self.isHighlighted ? CGAffineTransform(scaleX: 0.96, y: 0.96) : .identity
                }
            }
        }

        override func layoutSubviews() {
            super.layoutSubviews()
            let w = bounds.width
            let h = bounds.height
            let compact = h < 78
            let radius: CGFloat = compact ? 12 : 14
            layer.cornerRadius = radius
            layer.shadowPath = UIBezierPath(roundedRect: bounds, cornerRadius: radius).cgPath

            let badgeSize: CGFloat = compact ? 28 : 34
            let badgeRadius: CGFloat = compact ? 8.5 : 10
            iconBadge.layer.cornerRadius = badgeRadius

            let titleH: CGFloat = compact ? 15 : 16
            let subH: CGFloat = compact ? 0 : 14
            let badgeToTitleGap: CGFloat = compact ? 5 : 6
            let titleToSubGap: CGFloat = compact ? 0 : 2
            let totalH = badgeSize + badgeToTitleGap + titleH + (compact ? 0 : (titleToSubGap + subH))
            let topY = max(4, floor((h - totalH) / 2))

            iconBadge.frame = CGRect(x: floor((w - badgeSize) / 2), y: topY, width: badgeSize, height: badgeSize)
            iconView.frame = iconBadge.bounds

            titleLbl.font = .systemFont(ofSize: compact ? 11.5 : 12.5, weight: .semibold)
            titleLbl.frame = CGRect(x: 6, y: iconBadge.frame.maxY + badgeToTitleGap, width: max(0, w - 12), height: titleH)

            subtitleLbl.isHidden = compact
            if !compact {
                subtitleLbl.font = .systemFont(ofSize: 10.5, weight: .regular)
                subtitleLbl.frame = CGRect(x: 6, y: titleLbl.frame.maxY + titleToSubGap, width: max(0, w - 12), height: subH)
            }
        }

        override func traitCollectionDidChange(_ previous: UITraitCollection?) {
            super.traitCollectionDidChange(previous)
            if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
                updateVisuals()
            }
        }

        private func updateVisuals() {
            let dark = traitCollection.userInterfaceStyle == .dark
            backgroundColor = isHighlighted ? Palette.cardPressed : Palette.cardSurface
            layer.shadowColor = (dark ? UIColor.black : Palette.rgb(0x0f172a)).cgColor
            layer.shadowOpacity = dark ? 0.14 : 0.06
            let border = isAccentActive ? Palette.blueAccent.withAlphaComponent(0.60) : Palette.cardBorder
            layer.borderColor = border.resolvedColor(with: traitCollection).cgColor

            let effectiveTone: BadgeTone = isAccentActive ? .blue : badgeTone
            iconBadge.backgroundColor = effectiveTone.badgeFill
            titleLbl.textColor = isAccentActive ? Palette.blueAccent : Palette.primary
            subtitleLbl.textColor = isAccentActive ? Palette.blueAccent.withAlphaComponent(0.85) : Palette.secondary
        }
    }

    var onPolish: (() -> Void)?
    var onPaste: (() -> Void)?
    var onPickPhrase: ((String) -> Void)?
    var onSelectHost: ((Int?) -> Void)?
    var onCycleOneHanded: (() -> Void)?
    var onToggleNumpad: (() -> Void)?
    var onDismissKeyboard: (() -> Void)?
    var onOpenSettings: (() -> Void)?
    var onPageChanged: ((Page) -> Void)?

    var embeddedMode: Bool = false {
        didSet {
            guard oldValue != embeddedMode else { return }
            applyEmbeddedMode()
        }
    }

    private(set) var page: Page = .grid

    // Page 1: 2x3 Wide Workbench Cards (zero duplicate voice/host buttons)
    private let gridContainer = UIView()
    private let clipboardCard = DrawerCardButton(type: .custom)
    private let phrasesCard = DrawerCardButton(type: .custom)
    private let polishCard = DrawerCardButton(type: .custom)
    private let oneHandedCard = DrawerCardButton(type: .custom)
    private let numpadCard = DrawerCardButton(type: .custom)
    private let hideCard = DrawerCardButton(type: .custom)

    private var orderedCards: [DrawerCardButton] {
        DrawerWorkbenchSpec.cards.map { id in
            switch id {
            case .clipboard: return clipboardCard
            case .phrases: return phrasesCard
            case .polish: return polishCard
            case .oneHanded: return oneHandedCard
            case .numpad: return numpadCard
            case .hideKeyboard: return hideCard
            }
        }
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

    // Card dynamic state
    private var currentOneHandedMode: OneHandedMode = .off
    private var currentNumpadActive = false
    private var currentHasFullAccess = false
    private var currentHasClipboardLink = false

    // Floating feedback toast
    private let bannerLabel = UILabel()
    private var bannerWork: DispatchWorkItem?
    private var lastIconSignature: String?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        setupGrid()
        setupSubPages()
        setupBanner()
        showPage(.grid, notify: false)
    }

    required init?(coder: NSCoder) { fatalError() }

    private func setupGrid() {
        addSubview(gridContainer)

        configureCard(clipboardCard, title: "剪贴板", subtitle: "点击直贴", tone: .slate) { [weak self] in
            self?.onPaste?()
        }
        configureCard(phrasesCard, title: "常用语", subtitle: "系统文本替换", tone: .teal) { [weak self] in
            self?.showPage(.phrases)
        }
        configureCard(polishCard, title: "AI 润色", subtitle: "润色当前句", tone: .indigo) { [weak self] in
            self?.onPolish?()
        }
        configureCard(oneHandedCard, title: "单手模式", subtitle: "全宽", tone: .slate) { [weak self] in
            self?.onCycleOneHanded?()
        }
        configureCard(numpadCard, title: "数字键盘", subtitle: "3×4 大键", tone: .slate) { [weak self] in
            self?.onToggleNumpad?()
        }
        configureCard(hideCard, title: "收起键盘", subtitle: "隐藏键盘", tone: .slate) { [weak self] in
            self?.onDismissKeyboard?()
        }
    }

    private func configureCard(
        _ card: DrawerCardButton,
        title: String,
        subtitle: String,
        tone: BadgeTone,
        action: @escaping () -> Void
    ) {
        card.titleLbl.text = title
        card.subtitleLbl.text = subtitle
        card.badgeTone = tone
        card.accessibilityLabel = "\(title)，\(subtitle)"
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
        subBackButton.accessibilityLabel = "返回功能台"
        subBackButton.addAction(UIAction { [weak self] _ in self?.showPage(.grid) }, for: .touchUpInside)
        subContainer.addSubview(subBackButton)

        subTitleLabel.font = .systemFont(ofSize: 13, weight: .semibold)
        subTitleLabel.textColor = Palette.secondary
        subTitleLabel.textAlignment = .center
        subContainer.addSubview(subTitleLabel)

        hostScroll.backgroundColor = Palette.surface
        hostScroll.layer.cornerRadius = 14
        hostScroll.layer.cornerCurve = .continuous
        hostScroll.layer.borderWidth = 0.5
        hostScroll.layer.borderColor = Palette.cardBorder.resolvedColor(with: traitCollection).cgColor
        hostScroll.alwaysBounceVertical = true
        hostScroll.scrollsToTop = false
        hostScroll.disableKeyboardScrollEdgeEffects()
        subContainer.addSubview(hostScroll)

        phrasesScroll.backgroundColor = Palette.surface
        phrasesScroll.layer.cornerRadius = 14
        phrasesScroll.layer.cornerCurve = .continuous
        phrasesScroll.layer.borderWidth = 0.5
        phrasesScroll.layer.borderColor = Palette.cardBorder.resolvedColor(with: traitCollection).cgColor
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
        bannerLabel.backgroundColor = Palette.bannerSurface
        bannerLabel.layer.cornerRadius = 10
        bannerLabel.layer.cornerCurve = .continuous
        bannerLabel.layer.borderWidth = 0.5
        bannerLabel.layer.borderColor = Palette.amber.withAlphaComponent(0.55).cgColor
        bannerLabel.clipsToBounds = true
        bannerLabel.isHidden = true
        addSubview(bannerLabel)
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            let border = Palette.cardBorder.resolvedColor(with: traitCollection).cgColor
            hostScroll.layer.borderColor = border
            phrasesScroll.layer.borderColor = border
            lastIconSignature = nil
            setNeedsLayout()
        }
    }

    private func updateCardGlyphsIfNeeded(compact: Bool) {
        let dark = traitCollection.userInterfaceStyle == .dark
        let sig = "\(compact ? "c" : "r")-\(dark ? "d" : "l")-\(currentOneHandedMode.rawValue)-\(currentNumpadActive ? 1 : 0)-\(currentHasFullAccess ? 1 : 0)-\(currentHasClipboardLink ? 1 : 0)"
        guard lastIconSignature != sig else { return }
        lastIconSignature = sig

        let iconSize: CGFloat = compact ? 16 : 19
        let clipTone: BadgeTone = !currentHasFullAccess ? .muted : (currentHasClipboardLink ? .indigo : .slate)
        let clipColor = clipTone.iconColor.resolvedColor(with: traitCollection)
        let tealColor = BadgeTone.teal.iconColor.resolvedColor(with: traitCollection)
        let indigoColor = BadgeTone.indigo.iconColor.resolvedColor(with: traitCollection)
        let slateColor = BadgeTone.slate.iconColor.resolvedColor(with: traitCollection)
        let blueColor = BadgeTone.blue.iconColor.resolvedColor(with: traitCollection)

        clipboardCard.iconView.image = MypelessGlyphs.clipboard(size: iconSize, color: clipColor, hasLink: currentHasClipboardLink)
        phrasesCard.iconView.image = MypelessGlyphs.phrases(size: iconSize, color: tealColor)
        polishCard.iconView.image = MypelessGlyphs.spark(size: iconSize, color: indigoColor)
        oneHandedCard.iconView.image = MypelessGlyphs.oneHanded(
            size: iconSize,
            color: currentOneHandedMode != .off ? blueColor : slateColor,
            mode: currentOneHandedMode
        )
        numpadCard.iconView.image = MypelessGlyphs.numpad(
            size: iconSize,
            color: currentNumpadActive ? blueColor : slateColor
        )
        hideCard.iconView.image = MypelessGlyphs.hideKeyboard(size: iconSize, color: slateColor)
    }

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

    private func applyEmbeddedMode() {
        polishCard.isHidden = embeddedMode
        lastIconSignature = nil
        setNeedsLayout()
    }

    func updateCardState(
        oneHandedMode: OneHandedMode,
        numpadActive: Bool,
        hasFullAccess: Bool,
        hasClipboardLink: Bool,
        phraseCount: Int
    ) {
        currentOneHandedMode = oneHandedMode
        currentNumpadActive = numpadActive
        let effectiveFullAccess = embeddedMode ? true : hasFullAccess
        currentHasFullAccess = effectiveFullAccess
        currentHasClipboardLink = hasClipboardLink

        let clipSub = DrawerWorkbenchSpec.clipboardSubtitle(hasFullAccess: effectiveFullAccess, hasLink: hasClipboardLink)
        clipboardCard.subtitleLbl.text = clipSub
        clipboardCard.badgeTone = !effectiveFullAccess ? .muted : (hasClipboardLink ? .indigo : .slate)
        clipboardCard.accessibilityLabel = "剪贴板，\(clipSub)"

        let phraseSub = DrawerWorkbenchSpec.phrasesSubtitle(count: phraseCount)
        phrasesCard.subtitleLbl.text = phraseSub
        phrasesCard.accessibilityLabel = "常用语，\(phraseSub)"

        let oneHandSub = oneHandedMode.drawerSubtitle
        oneHandedCard.titleLbl.text = "单手模式"
        oneHandedCard.subtitleLbl.text = oneHandSub
        oneHandedCard.isAccentActive = oneHandedMode != .off
        oneHandedCard.accessibilityLabel = "单手模式，\(oneHandSub)"

        let numpadSub = DrawerWorkbenchSpec.numpadSubtitle(active: numpadActive)
        numpadCard.titleLbl.text = "数字键盘"
        numpadCard.subtitleLbl.text = numpadSub
        numpadCard.isAccentActive = numpadActive
        numpadCard.accessibilityLabel = "数字键盘，\(numpadSub)"

        lastIconSignature = nil
        setNeedsLayout()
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
            check.tintColor = Palette.mintIcon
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
        let phraseSub = DrawerWorkbenchSpec.phrasesSubtitle(count: phrases.count)
        phrasesCard.subtitleLbl.text = phraseSub
        phrasesCard.accessibilityLabel = "常用语，\(phraseSub)"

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
            shortcutBadge.backgroundColor = Palette.slateBadge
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

        let compact = h < 205
        updateCardGlyphsIfNeeded(compact: compact)

        gridContainer.frame = bounds
        subContainer.frame = bounds

        // 1. Wide Workbench Card Grid layout
        let rows = DrawerWorkbenchSpec.rows
        let padX: CGFloat = 10
        let padTop: CGFloat = compact ? 4 : 6
        let padBottom: CGFloat = compact ? 6 : 8
        let gapX: CGFloat = compact ? 8 : 9
        let gapY: CGFloat = compact ? 6 : 8
        let cardH = max(28, (h - padTop - padBottom - gapY * CGFloat(rows - 1)) / CGFloat(rows))

        if embeddedMode {
            // Symmetric 2 + 3 workbench (hides AI polish which has no standalone backend in embedded mode):
            // Row 0: [剪贴板] [常用语]
            // Row 1: [单手模式] [数字键盘] [收起键盘]
            polishCard.isHidden = true
            let topCards = [clipboardCard, phrasesCard]
            let topW = max(24, (w - padX * 2 - gapX) / 2)
            for (col, card) in topCards.enumerated() {
                card.isHidden = false
                let x = padX + CGFloat(col) * (topW + gapX)
                card.frame = CGRect(x: x, y: padTop, width: topW, height: cardH)
            }
            let bottomCards = [oneHandedCard, numpadCard, hideCard]
            let bottomW = max(24, (w - padX * 2 - gapX * 2) / 3)
            let row1Y = padTop + cardH + gapY
            for (col, card) in bottomCards.enumerated() {
                card.isHidden = false
                let x = padX + CGFloat(col) * (bottomW + gapX)
                card.frame = CGRect(x: x, y: row1Y, width: bottomW, height: cardH)
            }
        } else {
            polishCard.isHidden = false
            let cols = DrawerWorkbenchSpec.columns
            let cardW = max(24, (w - padX * 2 - gapX * CGFloat(cols - 1)) / CGFloat(cols))
            for (i, card) in orderedCards.enumerated() {
                let row = i / cols
                let col = i % cols
                let x = padX + CGFloat(col) * (cardW + gapX)
                let y = padTop + CGFloat(row) * (cardH + gapY)
                card.frame = CGRect(x: x, y: y, width: cardW, height: cardH)
            }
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
