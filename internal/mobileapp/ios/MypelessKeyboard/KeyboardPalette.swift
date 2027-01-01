import UIKit

enum Palette {
    static func rgb(_ value: Int, alpha: CGFloat = 1) -> UIColor {
        UIColor(red: CGFloat(value >> 16) / 255, green: CGFloat((value >> 8) & 255) / 255,
                blue: CGFloat(value & 255) / 255, alpha: alpha)
    }

    static func adaptive(_ light: Int, _ dark: Int) -> UIColor {
        UIColor { trait in rgb(trait.userInterfaceStyle == .dark ? dark : light) }
    }

    static func adaptiveColor(light: UIColor, dark: UIColor) -> UIColor {
        UIColor { trait in trait.userInterfaceStyle == .dark ? dark : light }
    }

    // Native Liquid Glass translucent palette (aligned with iOS 26 system keyboard chrome)
    static let canvas: UIColor = .clear
    static let surface = adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.88),
        dark: UIColor.white.withAlphaComponent(0.14)
    )
    static let pressed = adaptiveColor(
        light: UIColor(red: 0.86, green: 0.90, blue: 0.95, alpha: 0.92),
        dark: UIColor.white.withAlphaComponent(0.26)
    )
    static let cardSurface = adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.86),
        dark: UIColor.white.withAlphaComponent(0.13)
    )
    static let cardPressed = adaptiveColor(
        light: UIColor(red: 0.86, green: 0.90, blue: 0.95, alpha: 0.92),
        dark: UIColor.white.withAlphaComponent(0.24)
    )
    static let cardBorder = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.08),
        dark: UIColor.white.withAlphaComponent(0.12)
    )
    static let capsuleSurface = adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.90),
        dark: UIColor.white.withAlphaComponent(0.16)
    )
    static let capsulePressed = adaptiveColor(
        light: UIColor(red: 0.86, green: 0.90, blue: 0.95, alpha: 0.94),
        dark: UIColor.white.withAlphaComponent(0.28)
    )
    static let bannerSurface = adaptiveColor(
        light: UIColor.white.withAlphaComponent(0.94),
        dark: UIColor(red: 0.10, green: 0.13, blue: 0.19, alpha: 0.88)
    )

    static let primary = adaptive(0x0f172a, 0xf8fafc)
    static let secondary = adaptiveColor(
        light: rgb(0x475569),
        dark: UIColor.white.withAlphaComponent(0.72)
    )
    static let border = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.08),
        dark: UIColor.white.withAlphaComponent(0.14)
    )
    static let divider = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.12),
        dark: UIColor.white.withAlphaComponent(0.16)
    )
    static let candidatePressed = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.10),
        dark: UIColor.white.withAlphaComponent(0.28)
    )
    static let candidatePrimary = capsuleSurface

    // Mypeless Mint Wave signature tokens (Voice CTA & Teal accents)
    static let mintSoft = adaptiveColor(
        light: UIColor(red: 0.86, green: 0.96, blue: 0.93, alpha: 0.88),
        dark: UIColor(red: 0.08, green: 0.24, blue: 0.21, alpha: 0.72)
    )
    static let mintSoftPressed = adaptiveColor(
        light: UIColor(red: 0.78, green: 0.93, blue: 0.89, alpha: 0.96),
        dark: UIColor(red: 0.11, green: 0.31, blue: 0.27, alpha: 0.86)
    )
    static let mintSoftBorder = adaptiveColor(
        light: rgb(0x0d9488, alpha: 0.28),
        dark: rgb(0x2dd4bf, alpha: 0.38)
    )
    static let mintIcon = adaptive(0x0f766e, 0x5eead4)
    static let mintText = adaptive(0x0f766e, 0xecfefa)

    // Mypeless Indigo signature tokens (AI Polish & Active Host switcher)
    static let segmentedTrackFill = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.065),
        dark: UIColor(white: 1, alpha: 0.09)
    )
    static let segmentedSelectedFill = adaptive(0xffffff, 0x2a3348)
    static let indigoSoft = adaptiveColor(
        light: UIColor(red: 0.92, green: 0.94, blue: 1.0, alpha: 0.88),
        dark: UIColor(red: 0.14, green: 0.17, blue: 0.32, alpha: 0.72)
    )
    static let indigoSoftPressed = adaptiveColor(
        light: UIColor(red: 0.85, green: 0.89, blue: 0.99, alpha: 0.96),
        dark: UIColor(red: 0.19, green: 0.23, blue: 0.42, alpha: 0.86)
    )
    static let indigoSoftBorder = adaptiveColor(
        light: rgb(0x4f46e5, alpha: 0.24),
        dark: rgb(0x818cf8, alpha: 0.38)
    )
    static let indigoIcon = adaptive(0x4338ca, 0xa5b4fc)
    static let indigoAccent = adaptive(0x4f46e5, 0x818cf8)

    // Precision Slate & Blue utility badge tokens
    static let slateBadge = adaptiveColor(
        light: UIColor(red: 0.06, green: 0.09, blue: 0.16, alpha: 0.06),
        dark: UIColor.white.withAlphaComponent(0.10)
    )
    static let blueSoft = adaptiveColor(
        light: UIColor(red: 0.90, green: 0.94, blue: 1.0, alpha: 0.88),
        dark: UIColor(red: 0.14, green: 0.26, blue: 0.48, alpha: 0.68)
    )
    static let blueAccent = adaptive(0x2563eb, 0x3b82f6)

    static let micFill = mintSoft
    static let micPressed = mintSoftPressed
    static let placeholder = secondary
    static let warning = adaptive(0xb45309, 0xfdba74)
    static let mint = rgb(0x34d399), coral = rgb(0xfb7185), indigo = rgb(0x818cf8), amber = rgb(0xfbbf24)
}
