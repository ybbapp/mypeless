import UIKit

// Lightweight four-slot pooled keycap magnification popup.
// Draws strictly within the keyboard extension's own bounds (top strip provides 36-44pt headroom).
final class KeyPopupView: UIView {
    static let poolSize = 4
    static let enterDuration: TimeInterval = 0.045
    static let dwellDuration: TimeInterval = 0.045
    static let fadeOutDuration: TimeInterval = 0.065
    static let rolloverDwellDuration: TimeInterval = 0.015

    private final class BubbleView: UIView {
        let shapeLayer = CAShapeLayer()
        let topSheenLayer = CALayer()
        let label = UILabel()
        var ownerID: ObjectIdentifier?
        var dismissWork: DispatchWorkItem?
        var dismissGeneration: UInt64 = 0

        override init(frame: CGRect) {
            super.init(frame: frame)
            isUserInteractionEnabled = false
            isHidden = true
            layer.addSublayer(shapeLayer)
            shapeLayer.shadowColor = UIColor.black.cgColor
            shapeLayer.shadowOffset = CGSize(width: 0, height: 5)
            shapeLayer.shadowRadius = 11
            shapeLayer.lineWidth = 0.75

            topSheenLayer.cornerRadius = 0.5
            layer.addSublayer(topSheenLayer)

            label.textAlignment = .center
            label.textColor = .label
            label.adjustsFontSizeToFitWidth = true
            label.minimumScaleFactor = 0.62
            label.isUserInteractionEnabled = false
            addSubview(label)
            updateColors()
        }

        required init?(coder: NSCoder) { fatalError() }

        override func traitCollectionDidChange(_ previous: UITraitCollection?) {
            super.traitCollectionDidChange(previous)
            if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
                updateColors()
            }
        }

        func updateColors() {
            let dark = traitCollection.userInterfaceStyle == .dark
            let fill = (dark ? Palette.rgb(0x283344, alpha: 0.94) : Palette.rgb(0xffffff, alpha: 0.98))
                .resolvedColor(with: traitCollection)
            let stroke = (dark ? UIColor.white.withAlphaComponent(0.20) : Palette.rgb(0x0f172a).withAlphaComponent(0.09))
            shapeLayer.fillColor = fill.cgColor
            shapeLayer.strokeColor = stroke.cgColor
            shapeLayer.shadowOpacity = dark ? 0.36 : 0.17
            topSheenLayer.backgroundColor = (dark
                ? UIColor.white.withAlphaComponent(0.26)
                : UIColor.white.withAlphaComponent(0.70)).cgColor
        }

        func cancelPendingDismiss() {
            dismissWork?.cancel()
            dismissWork = nil
            dismissGeneration &+= 1
        }

        func configure(text: String, keyFrame: CGRect, containerWidth: CGFloat) {
            layer.removeAllAnimations()
            alpha = 1
            transform = .identity

            let keyW = max(16, keyFrame.width)
            let keyH = max(24, keyFrame.height)
            let baseInsetX: CGFloat = keyW < 32 ? 1.8 : 2.8
            let baseInsetY: CGFloat = keyH < 51
                ? max(2.4, min(3.6, keyH * 0.07))
                : max(4.2, min(6.2, keyH / 11.8))
            let baseRect = keyFrame.insetBy(dx: baseInsetX, dy: baseInsetY)

            let headW = max(keyW * 1.40, 46)
            let lift = min(44, max(28, keyH * 0.84))
            let headTop = max(1, baseRect.minY - lift)
            let headBottom = max(headTop + 38, baseRect.minY + 6)
            let headH = headBottom - headTop

            let headX: CGFloat
            if keyFrame.minX < 10 {
                headX = max(2, baseRect.minX)
            } else if containerWidth - keyFrame.maxX < 10 {
                headX = min(containerWidth - 2 - headW, baseRect.maxX - headW)
            } else {
                headX = min(max(2, keyFrame.midX - headW / 2), max(2, containerWidth - 2 - headW))
            }
            let headRect = CGRect(x: headX, y: headTop, width: headW, height: headH)
            let unionRect = headRect.union(baseRect)
            frame = unionRect

            let h = headRect.offsetBy(dx: -unionRect.minX, dy: -unionRect.minY)
            let b = baseRect.offsetBy(dx: -unionRect.minX, dy: -unionRect.minY)

            let path = Self.makeBubblePath(head: h, base: b)
            let sheenInset = min(10, h.width * 0.22)
            let hairline = 1 / max(traitCollection.displayScale, 2)
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            shapeLayer.frame = bounds
            shapeLayer.path = path.cgPath
            shapeLayer.shadowPath = path.cgPath
            topSheenLayer.frame = CGRect(
                x: h.minX + sheenInset,
                y: h.minY + 0.75,
                width: max(0, h.width - sheenInset * 2),
                height: hairline
            )
            CATransaction.commit()

            if label.text != text {
                label.text = text
            }
            // Keep top-row font size harmonious with lower rows instead of abruptly shrinking 32->26.
            let targetSize: CGFloat = headH < 39 ? 29 : (headH < 43 ? 30.5 : 32)
            if label.font.pointSize != targetSize {
                label.font = .systemFont(ofSize: targetSize, weight: .regular)
            }
            label.frame = h.insetBy(dx: 3, dy: 1)
            isHidden = false
        }

        func animateEnter(reduceMotion: Bool) {
            guard !reduceMotion else {
                transform = .identity
                alpha = 1
                return
            }
            transform = CGAffineTransform(scaleX: 0.90, y: 0.90).translatedBy(x: 0, y: 5)
            alpha = 0.86
            UIView.animate(
                withDuration: KeyPopupView.enterDuration,
                delay: 0,
                options: [.beginFromCurrentState, .curveEaseOut, .allowUserInteraction]
            ) {
                self.transform = .identity
                self.alpha = 1
            }
        }

        func hideImmediately() {
            cancelPendingDismiss()
            layer.removeAllAnimations()
            alpha = 1
            transform = .identity
            isHidden = true
            ownerID = nil
        }

        private static func makeBubblePath(head: CGRect, base: CGRect) -> UIBezierPath {
            let hr: CGFloat = min(10.5, head.height / 2, head.width / 2)
            let br: CGFloat = min(8.0, base.height / 2, base.width / 2)
            let neckTop = head.maxY
            let neckBottom = min(base.maxY - br, max(neckTop + 4, base.minY + 10))
            let neckMid = (neckTop + neckBottom) / 2

            let p = UIBezierPath()
            p.move(to: CGPoint(x: head.minX + hr, y: head.minY))
            p.addLine(to: CGPoint(x: head.maxX - hr, y: head.minY))
            p.addArc(withCenter: CGPoint(x: head.maxX - hr, y: head.minY + hr),
                     radius: hr, startAngle: -.pi / 2, endAngle: 0, clockwise: true)
            p.addLine(to: CGPoint(x: head.maxX, y: max(head.minY + hr, neckTop - hr)))
            p.addCurve(to: CGPoint(x: base.maxX, y: neckBottom),
                       controlPoint1: CGPoint(x: head.maxX, y: neckMid),
                       controlPoint2: CGPoint(x: base.maxX, y: neckMid))
            p.addLine(to: CGPoint(x: base.maxX, y: base.maxY - br))
            p.addArc(withCenter: CGPoint(x: base.maxX - br, y: base.maxY - br),
                     radius: br, startAngle: 0, endAngle: .pi / 2, clockwise: true)
            p.addLine(to: CGPoint(x: base.minX + br, y: base.maxY))
            p.addArc(withCenter: CGPoint(x: base.minX + br, y: base.maxY - br),
                     radius: br, startAngle: .pi / 2, endAngle: .pi, clockwise: true)
            p.addLine(to: CGPoint(x: base.minX, y: neckBottom))
            p.addCurve(to: CGPoint(x: head.minX, y: max(head.minY + hr, neckTop - hr)),
                       controlPoint1: CGPoint(x: base.minX, y: neckMid),
                       controlPoint2: CGPoint(x: head.minX, y: neckMid))
            p.addLine(to: CGPoint(x: head.minX, y: head.minY + hr))
            p.addArc(withCenter: CGPoint(x: head.minX + hr, y: head.minY + hr),
                     radius: hr, startAngle: .pi, endAngle: -.pi / 2, clockwise: true)
            p.close()
            return p
        }
    }

    private let pool: [BubbleView] = (0..<poolSize).map { _ in BubbleView() }
    private var lruCursor = 0

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        clipsToBounds = false
        for bubble in pool { addSubview(bubble) }
    }

    required init?(coder: NSCoder) { fatalError() }

    private func claimBubble(for id: ObjectIdentifier) -> (bubble: BubbleView, isReuseSameOwner: Bool) {
        if let existing = pool.first(where: { $0.ownerID == id }) {
            return (existing, true)
        }
        if let free = pool.first(where: { $0.isHidden }) {
            return (free, false)
        }
        let victim = pool[lruCursor % pool.count]
        lruCursor &+= 1
        return (victim, false)
    }

    func show(for id: ObjectIdentifier, text: String, keyFrame: CGRect) {
        guard bounds.width > 0 else { return }
        let claimed = claimBubble(for: id)
        let bubble = claimed.bubble
        let wasVisibleForSameOwner = claimed.isReuseSameOwner && !bubble.isHidden && bubble.dismissWork == nil
        bubble.cancelPendingDismiss()
        bubble.ownerID = id
        bubble.configure(text: text, keyFrame: keyFrame, containerWidth: bounds.width)
        bringSubviewToFront(bubble)
        if !wasVisibleForSameOwner {
            bubble.animateEnter(reduceMotion: UIAccessibility.isReduceMotionEnabled)
        }
    }

    func dismiss(for id: ObjectIdentifier, dwell: Bool = true, rollover: Bool = false) {
        guard let bubble = pool.first(where: { $0.ownerID == id }) else { return }
        bubble.cancelPendingDismiss()
        let token = bubble.dismissGeneration

        if !dwell && !rollover {
            bubble.hideImmediately()
            return
        }

        let delay = rollover ? Self.rolloverDwellDuration : Self.dwellDuration
        let work = DispatchWorkItem { [weak bubble] in
            guard let bubble, bubble.ownerID == id, bubble.dismissGeneration == token else { return }
            bubble.dismissWork = nil
            if UIAccessibility.isReduceMotionEnabled {
                bubble.hideImmediately()
                return
            }
            UIView.animate(
                withDuration: Self.fadeOutDuration,
                delay: 0,
                options: [.beginFromCurrentState, .curveEaseOut, .allowUserInteraction],
                animations: {
                    bubble.alpha = 0
                    bubble.transform = CGAffineTransform(scaleX: 0.96, y: 0.96).translatedBy(x: 0, y: 3)
                },
                completion: { _ in
                    guard bubble.ownerID == id, bubble.dismissGeneration == token else { return }
                    bubble.hideImmediately()
                }
            )
        }
        bubble.dismissWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: work)
    }

    func dismissAll() {
        for bubble in pool {
            bubble.hideImmediately()
        }
    }
}
