import UIKit

// Lightweight two-slot pooled keycap magnification popup.
// Draws strictly within the keyboard extension's own bounds (top strip provides 36-44pt headroom).
final class KeyPopupView: UIView {
    private final class BubbleView: UIView {
        let shapeLayer = CAShapeLayer()
        let label = UILabel()
        var ownerID: ObjectIdentifier?
        var dismissWork: DispatchWorkItem?

        override init(frame: CGRect) {
            super.init(frame: frame)
            isUserInteractionEnabled = false
            isHidden = true
            layer.addSublayer(shapeLayer)
            shapeLayer.shadowColor = UIColor.black.cgColor
            shapeLayer.shadowOffset = CGSize(width: 0, height: 4)
            shapeLayer.shadowRadius = 10
            shapeLayer.lineWidth = 0.5

            label.textAlignment = .center
            label.textColor = .label
            label.adjustsFontSizeToFitWidth = true
            label.minimumScaleFactor = 0.55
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
            let fill = (dark ? Palette.rgb(0x2d3748, alpha: 0.96) : Palette.rgb(0xffffff, alpha: 0.98))
                .resolvedColor(with: traitCollection)
            let stroke = (dark ? UIColor.white.withAlphaComponent(0.16) : Palette.rgb(0x0f172a).withAlphaComponent(0.08))
            shapeLayer.fillColor = fill.cgColor
            shapeLayer.strokeColor = stroke.cgColor
            shapeLayer.shadowOpacity = dark ? 0.30 : 0.16
        }

        func configure(text: String, keyFrame: CGRect, containerWidth: CGFloat) {
            let keyW = max(16, keyFrame.width)
            let keyH = max(24, keyFrame.height)
            let baseInsetX: CGFloat = keyW < 32 ? 1.8 : 2.8
            let baseInsetY: CGFloat = keyH < 51
                ? max(2.4, min(3.6, keyH * 0.07))
                : max(4.2, min(6.2, keyH / 11.8))
            let baseRect = keyFrame.insetBy(dx: baseInsetX, dy: baseInsetY)

            let headW = max(keyW * 1.38, 44)
            let lift = min(40, max(24, keyH * 0.78))
            let headTop = max(2, baseRect.minY - lift)
            let headBottom = max(headTop + 34, baseRect.minY + 4)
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
            let compact = headH < 40
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            shapeLayer.frame = bounds
            shapeLayer.path = path.cgPath
            shapeLayer.shadowPath = path.cgPath
            CATransaction.commit()

            if label.text != text {
                label.text = text
            }
            let targetSize: CGFloat = compact ? 26 : 32
            if label.font.pointSize != targetSize {
                label.font = .systemFont(ofSize: targetSize, weight: .regular)
            }
            label.frame = h.insetBy(dx: 4, dy: 2)
            isHidden = false
        }

        private static func makeBubblePath(head: CGRect, base: CGRect) -> UIBezierPath {
            let hr: CGFloat = min(10, head.height / 2, head.width / 2)
            let br: CGFloat = min(8.0, base.height / 2, base.width / 2)
            let neckTop = head.maxY
            let neckBottom = min(base.maxY - br, max(neckTop + 4, base.minY + 10))
            let neckMid = (neckTop + neckBottom) / 2

            let p = UIBezierPath()
            // Top-left corner of head
            p.move(to: CGPoint(x: head.minX + hr, y: head.minY))
            p.addLine(to: CGPoint(x: head.maxX - hr, y: head.minY))
            p.addArc(withCenter: CGPoint(x: head.maxX - hr, y: head.minY + hr),
                     radius: hr, startAngle: -.pi / 2, endAngle: 0, clockwise: true)
            // Right edge down to neck
            p.addLine(to: CGPoint(x: head.maxX, y: max(head.minY + hr, neckTop - hr)))
            p.addCurve(to: CGPoint(x: base.maxX, y: neckBottom),
                       controlPoint1: CGPoint(x: head.maxX, y: neckMid),
                       controlPoint2: CGPoint(x: base.maxX, y: neckMid))
            // Base right down to bottom-right
            p.addLine(to: CGPoint(x: base.maxX, y: base.maxY - br))
            p.addArc(withCenter: CGPoint(x: base.maxX - br, y: base.maxY - br),
                     radius: br, startAngle: 0, endAngle: .pi / 2, clockwise: true)
            // Base bottom
            p.addLine(to: CGPoint(x: base.minX + br, y: base.maxY))
            p.addArc(withCenter: CGPoint(x: base.minX + br, y: base.maxY - br),
                     radius: br, startAngle: .pi / 2, endAngle: .pi, clockwise: true)
            // Base left up to neck
            p.addLine(to: CGPoint(x: base.minX, y: neckBottom))
            p.addCurve(to: CGPoint(x: head.minX, y: max(head.minY + hr, neckTop - hr)),
                       controlPoint1: CGPoint(x: base.minX, y: neckMid),
                       controlPoint2: CGPoint(x: head.minX, y: neckMid))
            // Left edge up to top-left
            p.addLine(to: CGPoint(x: head.minX, y: head.minY + hr))
            p.addArc(withCenter: CGPoint(x: head.minX + hr, y: head.minY + hr),
                     radius: hr, startAngle: .pi, endAngle: -.pi / 2, clockwise: true)
            p.close()
            return p
        }
    }

    private let pool = [BubbleView(), BubbleView()]

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        clipsToBounds = false
        for bubble in pool { addSubview(bubble) }
    }

    required init?(coder: NSCoder) { fatalError() }

    func show(for id: ObjectIdentifier, text: String, keyFrame: CGRect) {
        guard bounds.width > 0 else { return }
        let bubble = pool.first { $0.ownerID == id }
            ?? pool.first { $0.isHidden }
            ?? pool[0]
        bubble.dismissWork?.cancel()
        bubble.dismissWork = nil
        bubble.ownerID = id
        bubble.configure(text: text, keyFrame: keyFrame, containerWidth: bounds.width)
        bringSubviewToFront(bubble)
    }

    func dismiss(for id: ObjectIdentifier, dwell: Bool = true) {
        guard let bubble = pool.first(where: { $0.ownerID == id }) else { return }
        bubble.dismissWork?.cancel()
        bubble.dismissWork = nil
        if !dwell {
            bubble.isHidden = true
            bubble.ownerID = nil
            return
        }
        let work = DispatchWorkItem { [weak bubble] in
            guard let bubble, bubble.ownerID == id else { return }
            bubble.isHidden = true
            bubble.ownerID = nil
            bubble.dismissWork = nil
        }
        bubble.dismissWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.04, execute: work)
    }

    func dismissAll() {
        for bubble in pool {
            bubble.dismissWork?.cancel()
            bubble.dismissWork = nil
            bubble.isHidden = true
            bubble.ownerID = nil
        }
    }
}
