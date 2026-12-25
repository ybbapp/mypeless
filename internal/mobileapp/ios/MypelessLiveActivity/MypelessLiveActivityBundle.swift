import SwiftUI
import WidgetKit

#if canImport(ActivityKit)
@available(iOS 16.2, *)
struct MypelessLiveActivityWidget: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: MypelessActivityAttributes.self) { context in
            LockScreenLiveActivityView(context: context)
        } dynamicIsland: { context in
            let state = context.state
            let accent = MypelessLiveActivityViews.accentColor(for: state.phase)
            let fullHost = MypelessActivityAttributes.sanitizeHostName(state.hostName)
            let shortHost = MypelessActivityAttributes.compactHostName(state.hostName)

            return DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    MypelessLiveActivityViews.phaseBadge(state.phase, size: 30)
                        .padding(.leading, 4)
                        .padding(.top, 2)
                }

                DynamicIslandExpandedRegion(.trailing) {
                    VStack(alignment: .trailing, spacing: 2) {
                        if state.phase == .armed, let until = state.armedUntil {
                            MypelessLiveActivityViews.countdownLabel(until: until)
                        } else if state.isDesktopActive && state.phase != .desktop {
                            Image(systemName: "display")
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(Color(red: 0.62, green: 0.64, blue: 1.0))
                        } else {
                            Circle()
                                .fill(accent)
                                .frame(width: 7, height: 7)
                        }
                    }
                    .padding(.trailing, 6)
                    .padding(.top, 6)
                }

                DynamicIslandExpandedRegion(.center) {
                    VStack(alignment: .leading, spacing: 1) {
                        Text(state.phase.title)
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(.white)
                            .lineLimit(1)
                        Text(fullHost)
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(.white.opacity(0.68))
                            .lineLimit(1)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 2)
                }

                DynamicIslandExpandedRegion(.bottom) {
                    MypelessLiveActivityViews.actionButtons(attributes: context.attributes, state: state)
                        .padding(.horizontal, 4)
                        .padding(.top, 6)
                        .padding(.bottom, 2)
                }
            } compactLeading: {
                MypelessLiveActivityViews.phaseIcon(state.phase, size: 13)
                    .padding(.leading, 2)
            } compactTrailing: {
                Text(shortHost)
                    .font(.system(size: 12, weight: .semibold, design: .rounded))
                    .foregroundStyle(state.phase == .listening ? accent : .white.opacity(0.9))
                    .lineLimit(1)
                    .minimumScaleFactor(0.8)
                    .padding(.trailing, 2)
            } minimal: {
                MypelessLiveActivityViews.phaseIcon(state.phase, size: 12)
            }
            .widgetURL(context.attributes.openDesktopURL)
            .keylineTint(accent)
        }
    }
}

@main
struct MypelessLiveActivityBundle: WidgetBundle {
    @WidgetBundleBuilder
    var body: some Widget {
        if #available(iOS 16.2, *) {
            MypelessLiveActivityWidget()
        }
    }
}
#endif
