import UIKit

// Original Mypeless Precision Slate x Mint Wave vector icon engine.
// Renders Retina-sharp CoreGraphics glyphs with zero bundled image assets and lightweight caching.
enum MypelessGlyphs {
    private static let cache: NSCache<NSString, UIImage> = {
        let store = NSCache<NSString, UIImage>()
        store.countLimit = 128
        return store
    }()

    // MARK: - 1. Mypeless Dual-Tone Brand Mark (derived from icon/app.png)

    static func brandMark(size: CGFloat, dark: Bool) -> UIImage {
        let key = cacheKey("brand", size: size, extra: dark ? "d" : "l")
        if let cached = cache.object(forKey: key) { return cached }

        let frontColor = dark ? Palette.rgb(0xf1f5f9) : Palette.rgb(0x1e293b)
        let backColor = dark ? Palette.rgb(0x94a3b8) : Palette.rgb(0x64748b)
        let mintColor = dark ? Palette.rgb(0x2dd4bf) : Palette.rgb(0x0d9488)

        let image = render(size: size) { ctx, s in
            let p1 = CGPoint(x: s * 0.25, y: s * 0.24)
            let leftFoot = CGPoint(x: s * 0.11, y: s * 0.78)
            let valley = CGPoint(x: s * 0.43, y: s * 0.74)
            let p2 = CGPoint(x: s * 0.57, y: s * 0.24)
            let rightFoot = CGPoint(x: s * 0.73, y: s * 0.77)

            let pillarWidth = max(1.9, s * 0.125)
            let waveWidth = max(1.4, s * 0.088)

            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            // Back slanted legs of the geometric "M"
            ctx.setStrokeColor(backColor.cgColor)
            ctx.setLineWidth(pillarWidth)
            ctx.beginPath()
            ctx.move(to: p1)
            ctx.addLine(to: valley)
            ctx.move(to: p2)
            ctx.addLine(to: rightFoot)
            ctx.strokePath()

            // Mypeless Mint soundwave ribbon weaving across the valley and lifting right
            ctx.setStrokeColor(mintColor.cgColor)
            ctx.setLineWidth(waveWidth)
            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.20, y: s * 0.48))
            ctx.addCurve(
                to: CGPoint(x: s * 0.52, y: s * 0.57),
                control1: CGPoint(x: s * 0.31, y: s * 0.28),
                control2: CGPoint(x: s * 0.42, y: s * 0.43)
            )
            ctx.addCurve(
                to: CGPoint(x: s * 0.82, y: s * 0.50),
                control1: CGPoint(x: s * 0.63, y: s * 0.74),
                control2: CGPoint(x: s * 0.74, y: s * 0.68)
            )
            ctx.strokePath()

            // Front slanted pillars crossing cleanly over the ribbon
            ctx.setStrokeColor(frontColor.cgColor)
            ctx.setLineWidth(pillarWidth)
            ctx.beginPath()
            ctx.move(to: leftFoot)
            ctx.addLine(to: p1)
            ctx.move(to: valley)
            ctx.addLine(to: p2)
            ctx.strokePath()

            // Signature mint pulse dot at the rising wave tip
            let dotR = max(1.25, s * 0.072)
            let dotCenter = CGPoint(x: s * 0.89, y: s * 0.37)
            ctx.setFillColor(mintColor.cgColor)
            ctx.fillEllipse(in: CGRect(
                x: dotCenter.x - dotR,
                y: dotCenter.y - dotR,
                width: dotR * 2,
                height: dotR * 2
            ))
        }
        cache.setObject(image, forKey: key)
        return image
    }

    // MARK: - 2. Mypeless 5-Bar Sculptural Waveform Pulse

    static func waveform(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("wave", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let ratios = DrawerWorkbenchSpec.waveformBarRatios
        let image = render(size: size) { ctx, s in
            let maxH = s * 0.74
            let barW = max(1.65, s * 0.115)
            let startX = s * 0.16
            let endX = s * 0.84
            let step = ratios.count > 1 ? (endX - startX) / CGFloat(ratios.count - 1) : 0

            ctx.setFillColor(resolved.cgColor)
            for (i, ratio) in ratios.enumerated() {
                let h = max(barW, maxH * ratio)
                let cx = startX + CGFloat(i) * step
                let rect = CGRect(x: cx - barW / 2, y: (s - h) / 2, width: barW, height: h)
                let path = UIBezierPath(roundedRect: rect, cornerRadius: barW / 2)
                ctx.addPath(path.cgPath)
            }
            ctx.fillPath()
        }
        cache.setObject(image, forKey: key)
        return image
    }

    // MARK: - 3. Mypeless Geometric 4-Point Prism Spark

    static func spark(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("spark", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            ctx.setFillColor(resolved.cgColor)

            // Main sharp concave 4-point star
            addAstroid(to: ctx, center: CGPoint(x: s * 0.43, y: s * 0.55), radius: s * 0.36)
            // Companion upper-right micro star
            addAstroid(to: ctx, center: CGPoint(x: s * 0.80, y: s * 0.22), radius: s * 0.145)
            ctx.fillPath()
        }
        cache.setObject(image, forKey: key)
        return image
    }

    // MARK: - 4. Unified 1.65pt Rounded-Cap Geometric Wireframe Set

    static func clipboard(size: CGFloat, color: UIColor, hasLink: Bool = false) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("clip", size: size, color: resolved, extra: hasLink ? "1" : "0")
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            let lw = strokeWidth(for: s)
            ctx.setStrokeColor(resolved.cgColor)
            ctx.setLineWidth(lw)
            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            // Top clip pill
            let clipRect = CGRect(x: s * 0.35, y: s * 0.11, width: s * 0.30, height: s * 0.15)
            let clipPath = UIBezierPath(roundedRect: clipRect, cornerRadius: s * 0.065)
            ctx.addPath(clipPath.cgPath)
            ctx.strokePath()

            // Board outline cleanly meeting the sides of the clip
            let boardLeft = s * 0.19
            let boardRight = s * 0.81
            let boardTop = s * 0.19
            let boardBottom = s * 0.89
            let r = s * 0.11
            let board = UIBezierPath()
            board.move(to: CGPoint(x: clipRect.maxX + s * 0.015, y: boardTop))
            board.addLine(to: CGPoint(x: boardRight - r, y: boardTop))
            board.addArc(withCenter: CGPoint(x: boardRight - r, y: boardTop + r),
                         radius: r, startAngle: -.pi / 2, endAngle: 0, clockwise: true)
            board.addLine(to: CGPoint(x: boardRight, y: boardBottom - r))
            board.addArc(withCenter: CGPoint(x: boardRight - r, y: boardBottom - r),
                         radius: r, startAngle: 0, endAngle: .pi / 2, clockwise: true)
            board.addLine(to: CGPoint(x: boardLeft + r, y: boardBottom))
            board.addArc(withCenter: CGPoint(x: boardLeft + r, y: boardBottom - r),
                         radius: r, startAngle: .pi / 2, endAngle: .pi, clockwise: true)
            board.addLine(to: CGPoint(x: boardLeft, y: boardTop + r))
            board.addArc(withCenter: CGPoint(x: boardLeft + r, y: boardTop + r),
                         radius: r, startAngle: .pi, endAngle: -.pi / 2, clockwise: true)
            board.addLine(to: CGPoint(x: clipRect.minX - s * 0.015, y: boardTop))
            ctx.addPath(board.cgPath)
            ctx.strokePath()

            // Subtle content lines
            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.33, y: s * 0.47))
            ctx.addLine(to: CGPoint(x: s * 0.67, y: s * 0.47))
            ctx.move(to: CGPoint(x: s * 0.33, y: s * 0.64))
            ctx.addLine(to: CGPoint(x: hasLink ? s * 0.50 : s * 0.57, y: s * 0.64))
            ctx.strokePath()

            // Miniature link emblem at bottom-right when share link is detected
            if hasLink {
                ctx.saveGState()
                let badgeCenter = CGPoint(x: s * 0.74, y: s * 0.75)
                let clearR = s * 0.21
                ctx.setBlendMode(.clear)
                ctx.fillEllipse(in: CGRect(
                    x: badgeCenter.x - clearR,
                    y: badgeCenter.y - clearR,
                    width: clearR * 2,
                    height: clearR * 2
                ))
                ctx.restoreGState()

                ctx.saveGState()
                ctx.translateBy(x: badgeCenter.x, y: badgeCenter.y)
                ctx.rotate(by: -.pi / 4)
                ctx.setStrokeColor(resolved.cgColor)
                ctx.setLineWidth(max(1.35, lw * 0.85))
                ctx.setLineCap(.round)
                let linkW = s * 0.16
                let linkH = s * 0.11
                let leftLoop = UIBezierPath(
                    roundedRect: CGRect(x: -linkW - s * 0.015, y: -linkH / 2, width: linkW, height: linkH),
                    cornerRadius: linkH / 2
                )
                let rightLoop = UIBezierPath(
                    roundedRect: CGRect(x: s * 0.015, y: -linkH / 2, width: linkW, height: linkH),
                    cornerRadius: linkH / 2
                )
                ctx.addPath(leftLoop.cgPath)
                ctx.addPath(rightLoop.cgPath)
                ctx.move(to: CGPoint(x: -s * 0.055, y: 0))
                ctx.addLine(to: CGPoint(x: s * 0.055, y: 0))
                ctx.strokePath()
                ctx.restoreGState()
            }
        }
        cache.setObject(image, forKey: key)
        return image
    }

    static func phrases(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("phrases", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            let lw = strokeWidth(for: s)
            ctx.setStrokeColor(resolved.cgColor)
            ctx.setLineWidth(lw)
            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            // Back offset card (top-right edge)
            let r = s * 0.11
            let back = UIBezierPath()
            back.move(to: CGPoint(x: s * 0.30, y: s * 0.16))
            back.addLine(to: CGPoint(x: s * 0.84 - r, y: s * 0.16))
            back.addArc(withCenter: CGPoint(x: s * 0.84 - r, y: s * 0.16 + r),
                        radius: r, startAngle: -.pi / 2, endAngle: 0, clockwise: true)
            back.addLine(to: CGPoint(x: s * 0.84, y: s * 0.66))
            ctx.addPath(back.cgPath)
            ctx.strokePath()

            // Front rounded card
            let frontRect = CGRect(x: s * 0.14, y: s * 0.29, width: s * 0.57, height: s * 0.56)
            let front = UIBezierPath(roundedRect: frontRect, cornerRadius: s * 0.11)
            ctx.addPath(front.cgPath)
            ctx.strokePath()

            // Minimal geometric quotation / phrase ticks inside front card
            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.28, y: s * 0.49))
            ctx.addLine(to: CGPoint(x: s * 0.57, y: s * 0.49))
            ctx.move(to: CGPoint(x: s * 0.28, y: s * 0.65))
            ctx.addLine(to: CGPoint(x: s * 0.47, y: s * 0.65))
            ctx.strokePath()
        }
        cache.setObject(image, forKey: key)
        return image
    }

    static func oneHanded(size: CGFloat, color: UIColor, mode: OneHandedMode) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("onehand", size: size, color: resolved, extra: "\(mode.rawValue)")
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            let lw = strokeWidth(for: s)
            ctx.setStrokeColor(resolved.cgColor)
            ctx.setLineWidth(lw)
            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            // Minimal phone outline
            let phoneRect = CGRect(x: s * 0.22, y: s * 0.10, width: s * 0.56, height: s * 0.80)
            let phone = UIBezierPath(roundedRect: phoneRect, cornerRadius: s * 0.12)
            ctx.addPath(phone.cgPath)
            ctx.strokePath()

            // Top speaker bar
            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.44, y: s * 0.19))
            ctx.addLine(to: CGPoint(x: s * 0.56, y: s * 0.19))
            ctx.strokePath()

            // Keyboard zone shifts dynamically with .left / .right / .off
            let padY = s * 0.54
            let padH = s * 0.26
            let padRect: CGRect
            switch mode {
            case .left:
                padRect = CGRect(x: s * 0.29, y: padY, width: s * 0.30, height: padH)
            case .right:
                padRect = CGRect(x: s * 0.41, y: padY, width: s * 0.30, height: padH)
            case .off:
                padRect = CGRect(x: s * 0.29, y: padY, width: s * 0.42, height: padH)
            }
            ctx.setFillColor(resolved.withAlphaComponent(0.22).cgColor)
            let padPath = UIBezierPath(roundedRect: padRect, cornerRadius: s * 0.055)
            ctx.addPath(padPath.cgPath)
            ctx.fillPath()

            ctx.setLineWidth(max(1.25, lw * 0.8))
            ctx.addPath(padPath.cgPath)
            ctx.strokePath()

            // Subtle directional cue chevron inside the free side when docked
            if mode == .left {
                ctx.beginPath()
                ctx.move(to: CGPoint(x: s * 0.65, y: s * 0.62))
                ctx.addLine(to: CGPoint(x: s * 0.69, y: s * 0.67))
                ctx.addLine(to: CGPoint(x: s * 0.65, y: s * 0.72))
                ctx.strokePath()
            } else if mode == .right {
                ctx.beginPath()
                ctx.move(to: CGPoint(x: s * 0.35, y: s * 0.62))
                ctx.addLine(to: CGPoint(x: s * 0.31, y: s * 0.67))
                ctx.addLine(to: CGPoint(x: s * 0.35, y: s * 0.72))
                ctx.strokePath()
            }
        }
        cache.setObject(image, forKey: key)
        return image
    }

    static func numpad(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("numpad", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            ctx.setFillColor(resolved.cgColor)

            // Precision 3x3 rounded square matrix
            let cell = max(2.4, s * 0.145)
            let corner = cell * 0.32
            let cols: [CGFloat] = [0.24, 0.50, 0.76]
            let rows: [CGFloat] = [0.19, 0.41, 0.63]
            for ry in rows {
                for cx in cols {
                    let rect = CGRect(x: s * cx - cell / 2, y: s * ry - cell / 2, width: cell, height: cell)
                    ctx.addPath(UIBezierPath(roundedRect: rect, cornerRadius: corner).cgPath)
                }
            }

            // Bottom "0" short capsule
            let capW = s * 0.30
            let capH = max(2.3, s * 0.13)
            let capRect = CGRect(x: (s - capW) / 2, y: s * 0.84 - capH / 2, width: capW, height: capH)
            ctx.addPath(UIBezierPath(roundedRect: capRect, cornerRadius: capH / 2).cgPath)
            ctx.fillPath()
        }
        cache.setObject(image, forKey: key)
        return image
    }

    static func hideKeyboard(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("hidekb", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            let lw = strokeWidth(for: s)
            ctx.setStrokeColor(resolved.cgColor)
            ctx.setLineWidth(lw)
            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            // Keyboard frame
            let frameRect = CGRect(x: s * 0.12, y: s * 0.15, width: s * 0.76, height: s * 0.46)
            ctx.addPath(UIBezierPath(roundedRect: frameRect, cornerRadius: s * 0.10).cgPath)
            ctx.strokePath()

            // Minimal key ticks + space bar inside
            ctx.beginPath()
            for x in [0.29, 0.50, 0.71] as [CGFloat] {
                ctx.move(to: CGPoint(x: s * (x - 0.03), y: s * 0.31))
                ctx.addLine(to: CGPoint(x: s * (x + 0.03), y: s * 0.31))
            }
            ctx.move(to: CGPoint(x: s * 0.34, y: s * 0.46))
            ctx.addLine(to: CGPoint(x: s * 0.66, y: s * 0.46))
            ctx.strokePath()

            // Downward dismiss chevron
            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.36, y: s * 0.74))
            ctx.addLine(to: CGPoint(x: s * 0.50, y: s * 0.87))
            ctx.addLine(to: CGPoint(x: s * 0.64, y: s * 0.74))
            ctx.strokePath()
        }
        cache.setObject(image, forKey: key)
        return image
    }

    static func host(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("host", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            let lw = strokeWidth(for: s)
            ctx.setStrokeColor(resolved.cgColor)
            ctx.setLineWidth(lw)
            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            // Slim rounded monitor frame
            let screenRect = CGRect(x: s * 0.12, y: s * 0.16, width: s * 0.76, height: s * 0.51)
            ctx.addPath(UIBezierPath(roundedRect: screenRect, cornerRadius: s * 0.10).cgPath)
            ctx.strokePath()

            // Stem & slim base
            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.50, y: s * 0.67))
            ctx.addLine(to: CGPoint(x: s * 0.50, y: s * 0.84))
            ctx.move(to: CGPoint(x: s * 0.33, y: s * 0.84))
            ctx.addLine(to: CGPoint(x: s * 0.67, y: s * 0.84))
            ctx.strokePath()
        }
        cache.setObject(image, forKey: key)
        return image
    }

    static func settings(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("settings", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            let lw = strokeWidth(for: s)
            ctx.setStrokeColor(resolved.cgColor)
            ctx.setLineWidth(lw)
            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            let knobR = s * 0.115

            // Top slider track + right knob
            let topY = s * 0.33
            let topX = s * 0.66
            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.14, y: topY))
            ctx.addLine(to: CGPoint(x: topX - knobR, y: topY))
            ctx.move(to: CGPoint(x: topX + knobR, y: topY))
            ctx.addLine(to: CGPoint(x: s * 0.86, y: topY))
            ctx.strokePath()
            ctx.strokeEllipse(in: CGRect(x: topX - knobR, y: topY - knobR, width: knobR * 2, height: knobR * 2))

            // Bottom slider track + left knob
            let botY = s * 0.67
            let botX = s * 0.34
            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.14, y: botY))
            ctx.addLine(to: CGPoint(x: botX - knobR, y: botY))
            ctx.move(to: CGPoint(x: botX + knobR, y: botY))
            ctx.addLine(to: CGPoint(x: s * 0.86, y: botY))
            ctx.strokePath()
            ctx.strokeEllipse(in: CGRect(x: botX - knobR, y: botY - knobR, width: knobR * 2, height: knobR * 2))
        }
        cache.setObject(image, forKey: key)
        return image
    }

    static func chevronUp(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("chevup", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            ctx.setStrokeColor(resolved.cgColor)
            ctx.setLineWidth(max(1.65, strokeWidth(for: s) * 1.08))
            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.23, y: s * 0.62))
            ctx.addLine(to: CGPoint(x: s * 0.50, y: s * 0.35))
            ctx.addLine(to: CGPoint(x: s * 0.77, y: s * 0.62))
            ctx.strokePath()
        }
        cache.setObject(image, forKey: key)
        return image
    }

    static func chevronDownSmall(size: CGFloat, color: UIColor) -> UIImage {
        let resolved = color.resolvedColor(with: UITraitCollection.current)
        let key = cacheKey("chevdown", size: size, color: resolved)
        if let cached = cache.object(forKey: key) { return cached }

        let image = render(size: size) { ctx, s in
            ctx.setStrokeColor(resolved.cgColor)
            ctx.setLineWidth(max(1.35, min(1.65, s * 0.14)))
            ctx.setLineCap(.round)
            ctx.setLineJoin(.round)

            ctx.beginPath()
            ctx.move(to: CGPoint(x: s * 0.22, y: s * 0.36))
            ctx.addLine(to: CGPoint(x: s * 0.50, y: s * 0.65))
            ctx.addLine(to: CGPoint(x: s * 0.78, y: s * 0.36))
            ctx.strokePath()
        }
        cache.setObject(image, forKey: key)
        return image
    }

    // MARK: - Helpers

    private static func strokeWidth(for size: CGFloat) -> CGFloat {
        size < 16 ? 1.45 : 1.65
    }

    private static func addAstroid(to ctx: CGContext, center c: CGPoint, radius r: CGFloat) {
        ctx.move(to: CGPoint(x: c.x, y: c.y - r))
        ctx.addQuadCurve(to: CGPoint(x: c.x + r, y: c.y), control: c)
        ctx.addQuadCurve(to: CGPoint(x: c.x, y: c.y + r), control: c)
        ctx.addQuadCurve(to: CGPoint(x: c.x - r, y: c.y), control: c)
        ctx.addQuadCurve(to: CGPoint(x: c.x, y: c.y - r), control: c)
        ctx.closePath()
    }

    private static func render(size: CGFloat, draw: (CGContext, CGFloat) -> Void) -> UIImage {
        let s = max(8, size)
        let format = UIGraphicsImageRendererFormat.default()
        format.opaque = false
        let renderer = UIGraphicsImageRenderer(size: CGSize(width: s, height: s), format: format)
        return renderer.image { context in
            draw(context.cgContext, s)
        }.withRenderingMode(.alwaysOriginal)
    }

    private static func cacheKey(_ name: String, size: CGFloat, color: UIColor? = nil, extra: String = "") -> NSString {
        let sz = Int((size * 10).rounded())
        var colorTag = ""
        if let color {
            var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
            color.getRed(&r, green: &g, blue: &b, alpha: &a)
            colorTag = String(format: "%02x%02x%02x%02x",
                              Int((r * 255).rounded()),
                              Int((g * 255).rounded()),
                              Int((b * 255).rounded()),
                              Int((a * 255).rounded()))
        }
        return "\(name):\(sz):\(colorTag):\(extra)" as NSString
    }
}
