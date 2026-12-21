import UIKit

// Custom row-justified flow layout:
// Portrait 5 columns (44pt rows -> 20-25 candidates visible),
// Landscape 8 columns (38pt rows -> 30+ candidates visible).
// Packs each row by visual word width (1, 2, 3, or full-row span) and stretches
// completed rows cleanly to 100% width with no ragged right edge.
private final class RowJustifiedCandidateLayout: UICollectionViewLayout {
    var items = [String]()
    var isCompact = false
    var columns: Int { isCompact ? 8 : 5 }
    var rowHeight: CGFloat { isCompact ? 38 : 44 }

    private var cachedAttributes = [UICollectionViewLayoutAttributes]()
    private var contentHeight: CGFloat = 0
    private var lastWidth: CGFloat = 0

    override var collectionViewContentSize: CGSize {
        CGSize(width: collectionView?.bounds.width ?? 0, height: contentHeight)
    }

    override func prepare() {
        super.prepare()
        guard let collectionView else { return }
        let width = collectionView.bounds.width
        guard width > 0 else { return }
        lastWidth = width
        cachedAttributes.removeAll(keepingCapacity: true)

        let cols = max(1, columns)
        let colW = width / CGFloat(cols)
        let font = UIFont.systemFont(ofSize: isCompact ? 15.5 : 17, weight: .regular)
        let attrs: [NSAttributedString.Key: Any] = [.font: font]

        func spanFor(_ text: String) -> Int {
            let count = text.count
            let measured = ceil((text as NSString).size(withAttributes: attrs).width) + 14
            if count <= 2 && measured <= colW { return 1 }
            if count <= 4 && measured <= colW * 2 { return min(2, cols) }
            if count <= 7 && measured <= colW * 3 { return min(3, cols) }
            let needed = Int(ceil(measured / colW))
            return min(cols, max(1, needed))
        }

        var row = [(index: Int, span: Int)]()
        var usedCols = 0
        var y: CGFloat = 0

        func flushRow(justify: Bool) {
            guard !row.isEmpty else { return }
            let totalSpan = row.reduce(0) { $0 + $1.span }
            var x: CGFloat = 0
            for (pos, entry) in row.enumerated() {
                let w: CGFloat
                if justify && totalSpan > 0 {
                    if pos == row.count - 1 {
                        w = max(0, width - x)
                    } else {
                        w = floor(width * CGFloat(entry.span) / CGFloat(totalSpan))
                    }
                } else {
                    w = colW * CGFloat(entry.span)
                }
                let attr = UICollectionViewLayoutAttributes(forCellWith: IndexPath(item: entry.index, section: 0))
                attr.frame = CGRect(x: x, y: y, width: w, height: rowHeight)
                cachedAttributes.append(attr)
                x += w
            }
            y += rowHeight
            row.removeAll(keepingCapacity: true)
            usedCols = 0
        }

        for (i, text) in items.enumerated() {
            let span = spanFor(text)
            if usedCols > 0 && usedCols + span > cols {
                flushRow(justify: true)
            }
            row.append((i, span))
            usedCols += span
            if usedCols >= cols {
                flushRow(justify: true)
            }
        }
        flushRow(justify: usedCols >= max(3, cols - 1))
        contentHeight = max(y, collectionView.bounds.height)
    }

    override func layoutAttributesForElements(in rect: CGRect) -> [UICollectionViewLayoutAttributes]? {
        cachedAttributes.filter { $0.frame.intersects(rect) }
    }

    override func layoutAttributesForItem(at indexPath: IndexPath) -> UICollectionViewLayoutAttributes? {
        guard cachedAttributes.indices.contains(indexPath.item) else { return nil }
        return cachedAttributes[indexPath.item]
    }

    override func shouldInvalidateLayout(forBoundsChange newBounds: CGRect) -> Bool {
        abs(newBounds.width - lastWidth) > 0.5
    }
}

private final class CandidateGridCell: UICollectionViewCell {
    static let reuseID = "CandidateGridCell"
    private let pill = UIView()
    private let label = UILabel()
    private let rightLine = UIView()
    private let bottomLine = UIView()
    private var isPrimary = false

    override init(frame: CGRect) {
        super.init(frame: frame)
        pill.layer.cornerRadius = 8
        pill.layer.cornerCurve = .continuous
        contentView.addSubview(pill)

        label.textAlignment = .center
        label.textColor = Palette.primary
        label.adjustsFontSizeToFitWidth = true
        label.minimumScaleFactor = 0.78
        label.lineBreakMode = .byTruncatingTail
        contentView.addSubview(label)

        rightLine.backgroundColor = Palette.border
        bottomLine.backgroundColor = Palette.border
        contentView.addSubview(rightLine)
        contentView.addSubview(bottomLine)
    }

    required init?(coder: NSCoder) { fatalError() }

    override var isHighlighted: Bool {
        didSet { updateFill() }
    }

    func configure(text: String, primary: Bool, compact: Bool) {
        isPrimary = primary
        label.text = text
        let size: CGFloat = compact ? 15.5 : 17
        label.font = .systemFont(ofSize: size, weight: primary ? .semibold : .regular)
        accessibilityLabel = text
        isAccessibilityElement = true
        accessibilityTraits = .button
        updateFill()
    }

    private func updateFill() {
        if isHighlighted {
            pill.backgroundColor = Palette.candidatePressed
        } else if isPrimary {
            pill.backgroundColor = Palette.candidatePrimary
        } else {
            pill.backgroundColor = .clear
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let hairline = 1 / max(traitCollection.displayScale, 2)
        pill.frame = contentView.bounds.insetBy(dx: 4, dy: 5)
        label.frame = contentView.bounds.insetBy(dx: 6, dy: 2)
        rightLine.frame = CGRect(x: contentView.bounds.width - hairline, y: 0, width: hairline, height: contentView.bounds.height)
        bottomLine.frame = CGRect(x: 0, y: contentView.bounds.height - hairline, width: contentView.bounds.width, height: hairline)
    }
}

// Expanded candidate grid covering the keyboard body area with zero height jump.
final class CandidateGridPanel: UIView, UICollectionViewDataSource, UICollectionViewDelegate {
    var onPick: ((Int) -> Void)?
    var onDelete: (() -> Void)?
    var onCollapse: (() -> Void)?

    private let layout = RowJustifiedCandidateLayout()
    private let collectionView: UICollectionView
    private let sideBar = UIView()
    private let sideDivider = UIView()
    private let midDivider = UIView()
    private let deleteButton = UIButton(type: .system)
    private let collapseButton = UIButton(type: .system)
    private let selectionFeedback = UISelectionFeedbackGenerator()
    private let lightImpact = UIImpactFeedbackGenerator(style: .light)

    private var candidates = [PinyinCandidate]()
    private var isComposing = false
    private var deleteHoldTimer: Timer?
    private var deleteRepeatTimer: Timer?
    private var deleteRepeatCount = 0
    private var deleteFiredDuringHold = false

    override init(frame: CGRect) {
        collectionView = UICollectionView(frame: .zero, collectionViewLayout: layout)
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false

        collectionView.backgroundColor = .clear
        collectionView.alwaysBounceVertical = true
        collectionView.showsVerticalScrollIndicator = true
        collectionView.scrollsToTop = false
        collectionView.delaysContentTouches = false
        collectionView.disableKeyboardScrollEdgeEffects()
        collectionView.dataSource = self
        collectionView.delegate = self
        collectionView.register(CandidateGridCell.self, forCellWithReuseIdentifier: CandidateGridCell.reuseID)
        addSubview(collectionView)

        sideBar.backgroundColor = .clear
        addSubview(sideBar)

        sideDivider.backgroundColor = Palette.divider
        sideBar.addSubview(sideDivider)
        midDivider.backgroundColor = Palette.divider
        sideBar.addSubview(midDivider)

        let delCfg = UIImage.SymbolConfiguration(pointSize: 18, weight: .regular)
        deleteButton.setImage(UIImage(systemName: "delete.left", withConfiguration: delCfg), for: .normal)
        deleteButton.setImage(UIImage(systemName: "delete.left.fill", withConfiguration: delCfg), for: .highlighted)
        deleteButton.tintColor = Palette.primary
        deleteButton.accessibilityLabel = "退格"
        deleteButton.addTarget(self, action: #selector(deleteDown), for: .touchDown)
        deleteButton.addTarget(self, action: #selector(deleteUpInside), for: .touchUpInside)
        deleteButton.addTarget(self, action: #selector(deleteCancel), for: [.touchUpOutside, .touchCancel, .touchDragExit])
        sideBar.addSubview(deleteButton)

        let backCfg = UIImage.SymbolConfiguration(pointSize: 18, weight: .regular)
        collapseButton.setImage(UIImage(systemName: "keyboard", withConfiguration: backCfg), for: .normal)
        collapseButton.tintColor = Palette.primary
        collapseButton.accessibilityLabel = "返回键盘"
        collapseButton.addAction(UIAction { [weak self] _ in
            UIDevice.current.playInputClick()
            self?.onCollapse?()
        }, for: .touchUpInside)
        sideBar.addSubview(collapseButton)
    }

    required init?(coder: NSCoder) { fatalError() }

    func update(candidates: [PinyinCandidate], composing: Bool, preserveOffset: Bool) {
        let savedOffset = collectionView.contentOffset
        self.candidates = candidates
        self.isComposing = composing
        layout.items = candidates.map { $0.text }
        layout.invalidateLayout()
        collectionView.reloadData()
        if preserveOffset {
            collectionView.layoutIfNeeded()
            let maxY = max(0, collectionView.contentSize.height - collectionView.bounds.height)
            let clamped = CGPoint(x: 0, y: min(max(0, savedOffset.y), maxY))
            collectionView.setContentOffset(clamped, animated: false)
        } else {
            collectionView.setContentOffset(.zero, animated: false)
        }
    }

    func stopDeleting() {
        deleteHoldTimer?.invalidate()
        deleteHoldTimer = nil
        deleteRepeatTimer?.invalidate()
        deleteRepeatTimer = nil
        deleteRepeatCount = 0
        deleteFiredDuringHold = false
    }

    @objc private func deleteDown() {
        stopDeleting()
        UIDevice.current.playInputClick()
        lightImpact.impactOccurred(intensity: 0.55)
        lightImpact.prepare()
        deleteHoldTimer = Timer.scheduledTimer(withTimeInterval: 0.38, repeats: false) { [weak self] _ in
            guard let self, self.window != nil else { return }
            self.deleteFiredDuringHold = true
            self.fireRepeatDelete()
        }
    }

    private func fireRepeatDelete() {
        deleteRepeatCount += 1
        UIDevice.current.playInputClick()
        onDelete?()
        let interval: TimeInterval = deleteRepeatCount >= 9 ? 0.040 : 0.085
        deleteRepeatTimer?.invalidate()
        deleteRepeatTimer = Timer.scheduledTimer(withTimeInterval: interval, repeats: false) { [weak self] _ in
            guard let self, self.window != nil else { return }
            self.fireRepeatDelete()
        }
    }

    @objc private func deleteUpInside() {
        let fired = deleteFiredDuringHold
        stopDeleting()
        if !fired {
            onDelete?()
        }
    }

    @objc private func deleteCancel() {
        stopDeleting()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let w = bounds.width
        let h = bounds.height
        guard w > 0, h > 0 else { return }

        let compact = h < 205
        if layout.isCompact != compact {
            layout.isCompact = compact
            layout.invalidateLayout()
        }

        let sideW: CGFloat = 52
        let hairline = 1 / max(traitCollection.displayScale, 2)
        collectionView.frame = CGRect(x: 0, y: 0, width: max(0, w - sideW), height: h)
        sideBar.frame = CGRect(x: max(0, w - sideW), y: 0, width: sideW, height: h)
        sideDivider.frame = CGRect(x: 0, y: 0, width: hairline, height: h)
        let halfH = h / 2
        deleteButton.frame = CGRect(x: hairline, y: 0, width: sideW - hairline, height: halfH)
        midDivider.frame = CGRect(x: 8, y: halfH - hairline / 2, width: sideW - 16, height: hairline)
        collapseButton.frame = CGRect(x: hairline, y: halfH, width: sideW - hairline, height: h - halfH)
    }

    // MARK: - UICollectionViewDataSource / Delegate

    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int {
        candidates.count
    }

    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        let cell = collectionView.dequeueReusableCell(withReuseIdentifier: CandidateGridCell.reuseID, for: indexPath) as! CandidateGridCell
        let item = candidates[indexPath.item]
        cell.configure(text: item.text, primary: isComposing && indexPath.item == 0, compact: layout.isCompact)
        return cell
    }

    func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        collectionView.deselectItem(at: indexPath, animated: false)
        selectionFeedback.selectionChanged()
        onPick?(indexPath.item)
    }
}
