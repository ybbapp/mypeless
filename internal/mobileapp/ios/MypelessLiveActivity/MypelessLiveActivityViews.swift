import SwiftUI
import WidgetKit

#if canImport(ActivityKit)
@available(iOS 16.2, *)
struct MypelessLiveActivityViews {
    static func accentColor(for phase: MypelessLivePhase) -> Color {
        switch phase {
        case .armed:
            return Color(red: 0.24, green: 0.82, blue: 0.74)
        case .listening:
            return Color(red: 0.22, green: 0.84, blue: 0.46)
        case .transcribing:
            return Color(red: 0.34, green: 0.65, blue: 0.99)
        case .polishing:
            return Color(red: 0.40, green: 0.68, blue: 1.00)
        case .desktop:
            return Color(red: 0.48, green: 0.50, blue: 0.98)
        }
    }

    @ViewBuilder
    static func phaseIcon(_ phase: MypelessLivePhase, size: CGFloat) -> some View {
        let color = accentColor(for: phase)
        let image = Image(systemName: phase.symbolName)
            .font(.system(size: size, weight: .semibold))
            .foregroundStyle(color)
        if #available(iOS 17.0, *), phase == .listening {
            image.symbolEffect(.variableColor.iterative)
        } else {
            image
        }
    }

    @ViewBuilder
    static func phaseBadge(_ phase: MypelessLivePhase, size: CGFloat = 28) -> some View {
        let color = accentColor(for: phase)
        ZStack {
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .fill(color.opacity(0.18))
            phaseIcon(phase, size: size * 0.48)
        }
        .frame(width: size, height: size)
    }

    @ViewBuilder
    static func countdownLabel(until: Date) -> some View {
        let now = Date()
        if until > now {
            Text(timerInterval: now...until, countsDown: true)
                .font(.system(size: 13, weight: .medium, design: .rounded).monospacedDigit())
                .foregroundStyle(.white.opacity(0.88))
                .multilineTextAlignment(.trailing)
                .frame(minWidth: 40, alignment: .trailing)
        }
    }

    @ViewBuilder
    static func actionButtons(attributes: MypelessActivityAttributes, state: MypelessActivityAttributes.ContentState) -> some View {
        HStack(spacing: 8) {
            Link(destination: attributes.stopMicURL) {
                HStack(spacing: 5) {
                    Image(systemName: "mic.slash.fill")
                        .font(.system(size: 12, weight: .semibold))
                    Text("停止麦")
                        .font(.system(size: 12.5, weight: .semibold))
                        .lineLimit(1)
                }
                .foregroundStyle(state.phase.isVoiceActive ? Color(red: 1.0, green: 0.42, blue: 0.46) : Color.white.opacity(0.55))
                .frame(maxWidth: .infinity)
                .frame(height: 32)
                .background(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(state.phase.isVoiceActive ? Color(red: 1.0, green: 0.34, blue: 0.38).opacity(0.18) : Color.white.opacity(0.08))
                )
            }

            Link(destination: attributes.openDesktopURL) {
                HStack(spacing: 5) {
                    Image(systemName: "display")
                        .font(.system(size: 12, weight: .semibold))
                    Text("远程桌面")
                        .font(.system(size: 12.5, weight: .semibold))
                        .lineLimit(1)
                }
                .foregroundStyle(state.isDesktopActive ? Color(red: 0.72, green: 0.74, blue: 1.0) : Color.white.opacity(0.92))
                .frame(maxWidth: .infinity)
                .frame(height: 32)
                .background(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(state.isDesktopActive ? Color(red: 0.42, green: 0.44, blue: 0.96).opacity(0.28) : Color.white.opacity(0.12))
                )
            }
        }
    }
}

@available(iOS 16.2, *)
struct LockScreenLiveActivityView: View {
    let context: ActivityViewContext<MypelessActivityAttributes>

    var body: some View {
        let state = context.state
        let host = MypelessActivityAttributes.sanitizeHostName(state.hostName)
        let accent = MypelessLiveActivityViews.accentColor(for: state.phase)

        VStack(spacing: 10) {
            HStack(spacing: 10) {
                MypelessLiveActivityViews.phaseBadge(state.phase, size: 30)

                VStack(alignment: .leading, spacing: 1) {
                    Text(state.phase.title)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(.white)
                        .lineLimit(1)

                    HStack(spacing: 5) {
                        Text(host)
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(.white.opacity(0.68))
                            .lineLimit(1)
                        if state.isDesktopActive && state.phase != .desktop {
                            Image(systemName: "display")
                                .font(.system(size: 10, weight: .semibold))
                                .foregroundStyle(Color(red: 0.62, green: 0.64, blue: 1.0))
                        }
                    }
                }

                Spacer(minLength: 6)

                if state.phase == .armed, let until = state.armedUntil {
                    MypelessLiveActivityViews.countdownLabel(until: until)
                } else {
                    Circle()
                        .fill(accent)
                        .frame(width: 7, height: 7)
                        .padding(.trailing, 2)
                }
            }

            MypelessLiveActivityViews.actionButtons(attributes: context.attributes, state: state)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
        .activityBackgroundTint(Color(red: 0.06, green: 0.08, blue: 0.11).opacity(0.92))
        .activitySystemActionForegroundColor(.white)
    }
}
#endif
