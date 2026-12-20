import UIKit

// Quick utility drawer covering the keyboard body area when [⊞·] is tapped.
// Houses low-frequency actions (paste via UIPasteControl, AI polish, dismiss, settings)
// and paired host switching without cluttering the daily typing strip.
final class DrawerPanelView: UIView {
    struct HostRow {
        let index: Int?
        let title: String
        let detail: String
        let dotColor: UIColor
        let selected: Bool
    }

    var onSelectHost: ((Int?) -> Void)?
    var onPolish: (() -> Void)?
    var onDismissKeyboard: (() -> Void)?
    var onOpenSettings: (() -> Void)?

    private let actionsRow = UIStackView()
    private let pasteSlot = UIView()
    private var pasteControl: UIPasteControl?
    private let pasteFallbackButton = UIButton(type: .system)
    private let polishButton = UIButton(type: .system)
    private let hideButton = UIButton(type: .system)
    private let settingsButton = UIButton(type: .system)

    private let bannerLabel = UILabel()
    private let hostScroll = UIScrollView()
    private var hostButtons = [UIView]()
    private weak var pasteTarget: UIPasteConfigurationSupporting?
    private var bannerWork: DispatchWorkItem?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = Palette.canvas

        actionsRow.axis = .horizontal
        actionsRow.distribution = .fillEqually
        actionsRow.spacing = 6
        addSubview(actionsRow)

        pasteSlot.backgroundColor = Palette.surface
        pasteSlot.layer.cornerRadius = 11
        pasteSlot.layer.cornerCurve = .continuous
        pasteSlot.clipsToBounds = true
        configureActionButton(pasteFallbackButton, symbol: "doc.on.clipboard", title: "粘贴", tint: Palette.secondary)
        pasteFallbackButton.addAction(UIAction { [weak self] _ in
            self?.showBanner("开启完全访问后即可一键粘贴")
        }, for: .touchUpInside)
        pasteSlot.addSubview(pasteFallbackButton)
        actionsRow.addArrangedSubview(pasteSlot)

        configureActionButton(polishButton, symbol: "sparkles", title: "AI 润色", tint: Palette.indigo)
        polishButton.addAction(UIAction { [weak self] _ in self?.onPolish?() }, for: .touchUpInside)
        actionsRow.addArrangedSubview(polishButton)

        configureActionButton(hideButton, symbol: "keyboard.chevron.compact.down", title: "收起", tint: Palette.primary)
        hideButton.addAction(UIAction { [weak self] _ in self?.onDismissKeyboard?() }, for: .touchUpInside)
        actionsRow.addArrangedSubview(hideButton)

        configureActionButton(settingsButton, symbol: "gearshape", title: "设置", tint: Palette.primary)
        settingsButton.addAction(UIAction { [weak self] _ in self?.onOpenSettings?() }, for: .touchUpInside)
        actionsRow.addArrangedSubview(settingsButton)

        bannerLabel.font = .systemFont(ofSize: 12.5, weight: .medium)
        bannerLabel.textColor = Palette.warning
        bannerLabel.textAlignment = .center
        bannerLabel.backgroundColor = Palette.amber.withAlphaComponent(0.14)
        bannerLabel.layer.cornerRadius = 8
        bannerLabel.layer.cornerCurve = .continuous
        bannerLabel.clipsToBounds = true
        bannerLabel.isHidden = true
        addSubview(bannerLabel)

        hostScroll.backgroundColor = Palette.surface
        hostScroll.layer.cornerRadius = 12
        hostScroll.layer.cornerCurve = .continuous
        hostScroll.alwaysBounceVertical = true
        hostScroll.scrollsToTop = false
        hostScroll.disableKeyboardScrollEdgeEffects()
        addSubview(hostScroll)
    }

    required init?(coder: NSCoder) { fatalError() }

    private func configureActionButton(_ button: UIButton, symbol: String, title: String, tint: UIColor) {
        let cfg = UIImage.SymbolConfiguration(pointSize: 13.5, weight: .medium)
        button.setImage(UIImage(systemName: symbol, withConfiguration: cfg), for: .normal)
        button.setTitle(" " + title, for: .normal)
        button.titleLabel?.font = .systemFont(ofSize: 12.5, weight: .semibold)
        button.titleLabel?.adjustsFontSizeToFitWidth = true
        button.titleLabel?.minimumScaleFactor = 0.78
        button.tintColor = tint
        button.setTitleColor(Palette.primary, for: .normal)
        button.backgroundColor = Palette.surface
        button.layer.cornerRadius = 11
        button.layer.cornerCurve = .continuous
    }

    func attachPasteTarget(_ target: UIPasteConfigurationSupporting) {
        pasteTarget = target
        if pasteControl == nil {
            let cfg = UIPasteControl.Configuration()
            cfg.cornerStyle = .medium
            cfg.displayMode = .iconAndLabel
            cfg.baseBackgroundColor = Palette.surface
            cfg.baseForegroundColor = Palette.primary
            let control = UIPasteControl(configuration: cfg)
            control.target = target
            pasteSlot.addSubview(control)
            pasteControl = control
        } else {
            pasteControl?.target = target
        }
        setNeedsLayout()
    }

    func setHasFullAccess(_ fullAccess: Bool) {
        pasteControl?.isHidden = !fullAccess
        pasteFallbackButton.isHidden = fullAccess
    }

    func showBanner(_ message: String) {
        bannerWork?.cancel()
        bannerLabel.text = "  " + message + "  "
        bannerLabel.isHidden = false
        setNeedsLayout()
        let work = DispatchWorkItem { [weak self] in
            self?.bannerLabel.isHidden = true
            self?.setNeedsLayout()
        }
        bannerWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 2.5, execute: work)
    }

    func clearBanner() {
        bannerWork?.cancel()
        bannerWork = nil
        bannerLabel.isHidden = true
    }

    func updateHosts(_ rows: [HostRow], emptyHint: String? = nil) {
        hostButtons.forEach { $0.removeFromSuperview() }
        hostButtons.removeAll()

        let rowH: CGFloat = 42
        let hairline = 1 / max(traitCollection.displayScale, 2)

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
        hostScroll.contentSize = CGSize(width: max(0, hostScroll.bounds.width), height: CGFloat(rows.count) * rowH + hairline)
        setNeedsLayout()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let w = bounds.width
        let h = bounds.height
        guard w > 0, h > 0 else { return }

        let pad: CGFloat = 8
        let actionH: CGFloat = min(40, max(34, h * 0.22))
        actionsRow.frame = CGRect(x: pad, y: 6, width: w - pad * 2, height: actionH)
        pasteFallbackButton.frame = pasteSlot.bounds
        pasteControl?.frame = pasteSlot.bounds

        var scrollTop = actionsRow.frame.maxY + 8
        if !bannerLabel.isHidden {
            bannerLabel.frame = CGRect(x: pad, y: scrollTop, width: w - pad * 2, height: 26)
            scrollTop = bannerLabel.frame.maxY + 6
        }

        hostScroll.frame = CGRect(x: pad, y: scrollTop, width: w - pad * 2, height: max(40, h - scrollTop - 6))
        let sw = hostScroll.bounds.width
        let hairline = 1 / max(traitCollection.displayScale, 2)

        if hostButtons.count == 1, hostButtons[0].viewWithTag(9003) == nil {
            hostButtons[0].frame = hostScroll.bounds.insetBy(dx: 12, dy: 8)
            hostScroll.contentSize = hostScroll.bounds.size
            return
        }

        let rowH: CGFloat = 42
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
}
