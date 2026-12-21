#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import SwiftUI

struct RootWatchView: View {
    @ObservedObject var viewModel: WatchViewModel
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.isLuminanceReduced) private var isLuminanceReduced

    var body: some View {
        ZStack {
            Color.black.ignoresSafeArea()
            WatchFaceView(viewModel: viewModel)
        }
        .sheet(isPresented: $viewModel.isSwitcherPresented, onDismiss: {
            viewModel.handleSwitcherDismissed()
        }) {
            DeviceSwitcherView(viewModel: viewModel)
        }
        .sheet(isPresented: $viewModel.isSettingsPresented) {
            SettingsView(viewModel: viewModel)
        }
        .sheet(isPresented: $viewModel.isFaceCustomizerPresented) {
            WatchFaceCustomizerView(viewModel: viewModel)
        }
        .onAppear {
            viewModel.handleAppearance()
            viewModel.handleWristStateChanged(scenePhase: scenePhase, isLuminanceReduced: isLuminanceReduced)
        }
        .onChange(of: scenePhase) { _, newPhase in
            viewModel.handleWristStateChanged(scenePhase: newPhase, isLuminanceReduced: isLuminanceReduced)
        }
        .onChange(of: isLuminanceReduced) { _, newReduced in
            viewModel.handleWristStateChanged(scenePhase: scenePhase, isLuminanceReduced: newReduced)
        }
    }
}

struct WatchFaceView: View {
    @ObservedObject var viewModel: WatchViewModel
    @Environment(\.isLuminanceReduced) private var isLuminanceReduced

    private var accentColor: Color {
        isLuminanceReduced ? viewModel.faceConfig.accent.dimmedColor : viewModel.faceConfig.accent.color
    }

    var body: some View {
        ZStack {
            Color.black.ignoresSafeArea()

            switch viewModel.phase {
            case .idle:
                standbyTimelineFace
                    .transition(.opacity.combined(with: .scale(scale: 0.96)))
            case .probing, .recording:
                listeningFace
                    .transition(.opacity.combined(with: .scale(scale: 0.98)))
            case .sending:
                sendingFace
                    .transition(.opacity)
            case .succeeded:
                succeededFace
                    .transition(.opacity.combined(with: .scale(scale: 0.92)))
            case .failed(let message, _):
                failedFace(message: message)
                    .transition(.opacity.combined(with: .scale(scale: 0.95)))
            }
        }
        .animation(.easeInOut(duration: 0.22), value: phaseAnimationKey)
    }

    private var phaseAnimationKey: Int {
        switch viewModel.phase {
        case .idle: return 0
        case .probing, .recording: return 1
        case .sending: return 2
        case .succeeded: return 3
        case .failed: return 4
        }
    }

    // MARK: - Standby Watch Face (AOD Power-Aware Timeline)

    @ViewBuilder
    private var standbyTimelineFace: some View {
        if isLuminanceReduced {
            TimelineView(.everyMinute) { context in
                standbyFaceContent(date: context.date)
            }
        } else {
            TimelineView(.periodic(from: .now, by: 1)) { context in
                standbyFaceContent(date: context.date)
            }
        }
    }

    private func standbyFaceContent(date: Date) -> some View {
        GeometryReader { geo in
            let metrics = WatchFaceMetrics(size: geo.size)
            ZStack {
                switch viewModel.faceConfig.style {
                case .modular:
                    modularFace(date: date, metrics: metrics)
                case .ultra:
                    ultraFace(date: date, metrics: metrics)
                case .minimal:
                    minimalFace(date: date, metrics: metrics)
                }
            }
            .frame(width: geo.size.width, height: geo.size.height)
            .contentShape(Rectangle())
            .simultaneousGesture(
                LongPressGesture(minimumDuration: 0.55)
                    .onEnded { _ in
                        guard !isLuminanceReduced else { return }
                        viewModel.openFaceCustomizer()
                    }
            )
        }
    }

    // MARK: Style 1 - Modular Professional (.modular)

    private func modularFace(date: Date, metrics: WatchFaceMetrics) -> some View {
        let lunar = WatchLunarCalendar.lunarDateString(for: date)
        let weekday = Self.shortWeekdayFormatter.string(from: date)
        let dayMonth = Self.compactDateFormatter.string(from: date)

        return VStack(spacing: metrics.isCompact ? 5 : 7) {
            // Top Header: Left Date + Lunar, Right Crisp Digital Time
            Button {
                viewModel.primaryActionTapped()
            } label: {
                HStack(alignment: .center, spacing: 4) {
                    VStack(alignment: .leading, spacing: 1) {
                        HStack(spacing: 3) {
                            Text(weekday)
                                .font(.system(size: metrics.isCompact ? 11 : 12, weight: .bold, design: .rounded))
                                .foregroundStyle(accentColor)
                            Text(dayMonth)
                                .font(.system(size: metrics.isCompact ? 11 : 12, weight: .semibold, design: .rounded))
                                .monospacedDigit()
                                .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.45 : 0.88))
                        }
                        .lineLimit(1)
                        .minimumScaleFactor(0.8)

                        Text(lunar)
                            .font(.system(size: metrics.isCompact ? 10 : 11, weight: .medium, design: .rounded))
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.3 : 0.58))
                            .lineLimit(1)
                    }

                    Spacer(minLength: 2)

                    HStack(alignment: .firstTextBaseline, spacing: 1) {
                        Text(Self.timeFormatter.string(from: date))
                            .font(.system(size: metrics.modularTimeSize, weight: .semibold, design: .rounded))
                            .monospacedDigit()
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.58 : 0.98))
                            .minimumScaleFactor(0.72)
                            .lineLimit(1)

                        if !isLuminanceReduced {
                            Text(Self.secondsFormatter.string(from: date))
                                .font(.system(size: metrics.isCompact ? 11 : 12, weight: .semibold, design: .rounded))
                                .monospacedDigit()
                                .foregroundStyle(accentColor.opacity(0.9))
                        }
                    }
                }
                .padding(.horizontal, 2)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .handGestureShortcut(.primaryAction)
            .accessibilityLabel("开始听写")

            // Middle Full-Width Modular Complication Card
            MiddleComplicationCard(
                slot: viewModel.faceConfig.middleSlot,
                viewModel: viewModel,
                date: date,
                isLuminanceReduced: isLuminanceReduced,
                isCompact: metrics.isCompact
            )

            Spacer(minLength: 0)

            // Bottom 3 Native Circular Complications
            bottomCircularRow(date: date, metrics: metrics)
        }
        .padding(.horizontal, metrics.horizontalPadding)
        .padding(.top, metrics.isCompact ? 2 : 4)
        .padding(.bottom, metrics.isCompact ? 3 : 5)
    }

    // MARK: Style 2 - Modular Ultra (.ultra)

    private func ultraFace(date: Date, metrics: WatchFaceMetrics) -> some View {
        let weekday = Self.shortWeekdayFormatter.string(from: date)
        let dayMonth = Self.compactDateFormatter.string(from: date)
        let lunar = WatchLunarCalendar.lunarDateString(for: date)
        let hour = Self.hourFormatter.string(from: date)
        let minute = Self.minuteFormatter.string(from: date)
        let second = Calendar.current.component(.second, from: date)

        return ZStack {
            UltraBezelTicksView(
                date: date,
                accent: viewModel.faceConfig.accent.color,
                isLuminanceReduced: isLuminanceReduced
            )

            VStack(spacing: metrics.isCompact ? 3 : 5) {
                // Top Compact Micro Strip: Date + Lunar + Battery
                HStack(spacing: 4) {
                    HStack(spacing: 3) {
                        Text(weekday)
                            .foregroundStyle(accentColor)
                        Text("\(dayMonth) · \(lunar)")
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.38 : 0.72))
                    }
                    .font(.system(size: metrics.isCompact ? 9.5 : 10.5, weight: .semibold, design: .rounded))
                    .lineLimit(1)
                    .minimumScaleFactor(0.8)

                    Spacer(minLength: 2)

                    if let percent = viewModel.batteryPercent {
                        HStack(spacing: 2) {
                            if viewModel.isBatteryCharging {
                                Image(systemName: "bolt.fill")
                                    .font(.system(size: 8, weight: .bold))
                                    .foregroundStyle(.green.opacity(isLuminanceReduced ? 0.45 : 0.95))
                            }
                            Text("\(percent)%")
                                .font(.system(size: metrics.isCompact ? 9.5 : 10.5, weight: .semibold, design: .rounded))
                                .monospacedDigit()
                                .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.35 : 0.72))
                        }
                    }
                }
                .padding(.horizontal, 6)
                .padding(.top, metrics.isCompact ? 8 : 10)

                Spacer(minLength: 0)

                // Hero Ultra Digital Time with Accent Contrast
                Button {
                    viewModel.primaryActionTapped()
                } label: {
                    HStack(alignment: .firstTextBaseline, spacing: 1) {
                        Text(hour)
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.56 : 0.98))
                        Text(":")
                            .foregroundStyle(
                                accentColor.opacity(isLuminanceReduced ? 0.45 : (second % 2 == 0 ? 0.95 : 0.55))
                            )
                        Text(minute)
                            .foregroundStyle(accentColor.opacity(isLuminanceReduced ? 0.65 : 0.98))
                    }
                    .font(.system(size: metrics.ultraTimeSize, weight: .bold, design: .rounded))
                    .monospacedDigit()
                    .minimumScaleFactor(0.7)
                    .lineLimit(1)
                    .frame(maxWidth: .infinity)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .handGestureShortcut(.primaryAction)
                .accessibilityLabel("开始听写")

                // Subtle Mac Quick Pill
                Button {
                    viewModel.openSwitcher()
                } label: {
                    HStack(spacing: 4) {
                        if let dotColor = viewModel.capsuleDotColor {
                            Circle()
                                .fill(dotColor.opacity(isLuminanceReduced ? 0.35 : 1.0))
                                .frame(width: 5.5, height: 5.5)
                        }
                        Text(viewModel.capsuleText)
                            .font(.system(size: metrics.isCompact ? 10 : 11, weight: .medium, design: .rounded))
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.28 : 0.75))
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 2.5)
                    .background(
                        Capsule(style: .continuous)
                            .fill(Color.white.opacity(isLuminanceReduced ? 0.04 : 0.1))
                    )
                }
                .buttonStyle(.plain)
                .disabled(isLuminanceReduced)

                Spacer(minLength: 0)

                // Bottom 3 High-Density Circular Complications
                bottomCircularRow(date: date, metrics: metrics, diameterScale: 0.92)
                    .padding(.bottom, metrics.isCompact ? 6 : 8)
            }
            .padding(.horizontal, metrics.horizontalPadding + 3)
        }
    }

    // MARK: Style 3 - Minimal Large Digits (.minimal)

    private func minimalFace(date: Date, metrics: WatchFaceMetrics) -> some View {
        let lunar = WatchLunarCalendar.lunarDateString(for: date)
        let stats = viewModel.stats(at: date)

        return VStack(spacing: 0) {
            HStack(spacing: 4) {
                Text(Self.dateFormatter.string(from: date))
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.35 : 0.68))
                Text("·")
                    .foregroundStyle(accentColor.opacity(isLuminanceReduced ? 0.3 : 0.8))
                Text(lunar)
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.3 : 0.56))
            }
            .font(.system(size: metrics.isCompact ? 11.5 : 12.5, weight: .medium, design: .rounded))
            .lineLimit(1)
            .minimumScaleFactor(0.8)
            .padding(.top, 8)

            Spacer()

            Button {
                viewModel.primaryActionTapped()
            } label: {
                VStack(spacing: 2) {
                    Text(Self.timeFormatter.string(from: date))
                        .font(.system(size: metrics.minimalTimeSize, weight: .semibold, design: .rounded))
                        .monospacedDigit()
                        .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.55 : 0.98))
                        .minimumScaleFactor(0.7)
                        .lineLimit(1)

                    if !isLuminanceReduced {
                        Text(Self.secondsFormatter.string(from: date))
                            .font(.system(size: 11, weight: .semibold, design: .rounded))
                            .monospacedDigit()
                            .foregroundStyle(accentColor.opacity(0.85))
                    }
                }
                .frame(maxWidth: .infinity)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .handGestureShortcut(.primaryAction)
            .accessibilityLabel("开始听写")

            Spacer()

            // Dual Minimal Bottom Capsules: Mac Status + Battery / Today Count
            HStack(spacing: 6) {
                Button {
                    viewModel.openSwitcher()
                } label: {
                    HStack(spacing: 4) {
                        if let dotColor = viewModel.capsuleDotColor {
                            Circle()
                                .fill(dotColor.opacity(isLuminanceReduced ? 0.35 : 1.0))
                                .frame(width: 6, height: 6)
                        }
                        Text(viewModel.capsuleText)
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.28 : 0.78))
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                    .padding(.horizontal, 9)
                    .padding(.vertical, 6)
                    .background(
                        Capsule(style: .continuous)
                            .fill(Color.white.opacity(isLuminanceReduced ? 0.04 : 0.11))
                    )
                }
                .buttonStyle(.plain)
                .disabled(isLuminanceReduced)
                .accessibilityLabel(viewModel.capsuleText)

                Button {
                    viewModel.openFaceCustomizer()
                } label: {
                    HStack(spacing: 3) {
                        if let percent = viewModel.batteryPercent {
                            Image(systemName: viewModel.isBatteryCharging ? "bolt.fill" : "battery.75")
                                .font(.system(size: 9, weight: .semibold))
                                .foregroundStyle(accentColor)
                            Text("\(percent)%")
                                .font(.system(size: 11, weight: .medium, design: .rounded))
                                .monospacedDigit()
                                .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.28 : 0.78))
                        } else {
                            Image(systemName: "waveform")
                                .font(.system(size: 9, weight: .semibold))
                                .foregroundStyle(accentColor)
                            Text("\(stats.count)")
                                .font(.system(size: 11, weight: .medium, design: .rounded))
                                .monospacedDigit()
                                .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.28 : 0.78))
                        }
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 6)
                    .background(
                        Capsule(style: .continuous)
                            .fill(Color.white.opacity(isLuminanceReduced ? 0.04 : 0.11))
                    )
                }
                .buttonStyle(.plain)
                .disabled(isLuminanceReduced)
                .accessibilityLabel("自定义表盘")
            }
            .padding(.bottom, 6)
        }
        .padding(.horizontal, metrics.horizontalPadding)
    }

    // MARK: - Shared 3-Slot Circular Complication Row

    private func bottomCircularRow(
        date: Date,
        metrics: WatchFaceMetrics,
        diameterScale: CGFloat = 1.0
    ) -> some View {
        let diameter = max(42, floor(metrics.circularDiameter * diameterScale))
        return HStack(spacing: metrics.circleSpacing) {
            CircularComplicationView(
                slot: viewModel.faceConfig.bottomLeft,
                viewModel: viewModel,
                date: date,
                diameter: diameter,
                isLuminanceReduced: isLuminanceReduced
            )
            CircularComplicationView(
                slot: viewModel.faceConfig.bottomCenter,
                viewModel: viewModel,
                date: date,
                diameter: diameter,
                isLuminanceReduced: isLuminanceReduced
            )
            CircularComplicationView(
                slot: viewModel.faceConfig.bottomRight,
                viewModel: viewModel,
                date: date,
                diameter: diameter,
                isLuminanceReduced: isLuminanceReduced
            )
        }
        .frame(maxWidth: .infinity)
    }

    // MARK: - Listening / Sending / Succeeded / Failed Faces

    private var listeningFace: some View {
        TimelineView(.periodic(from: .now, by: 1)) { context in
            VStack(spacing: 0) {
                HStack(spacing: 5) {
                    if let dotColor = viewModel.capsuleDotColor {
                        Circle()
                            .fill(dotColor)
                            .frame(width: 6, height: 6)
                    }
                    Text(viewModel.selectedDevice?.shortDisplayName ?? "Mac")
                        .font(.system(size: 12, weight: .semibold, design: .rounded))
                        .foregroundStyle(.white.opacity(0.82))
                        .lineLimit(1)
                        .truncationMode(.tail)
                    Text("·")
                        .foregroundStyle(.white.opacity(0.35))
                    Text(Self.timeFormatter.string(from: context.date))
                        .font(.system(size: 12, weight: .medium, design: .rounded))
                        .monospacedDigit()
                        .foregroundStyle(.white.opacity(0.55))
                }
                .padding(.top, 8)

                Spacer()

                Button {
                    viewModel.primaryActionTapped()
                } label: {
                    VStack(spacing: 12) {
                        WaveformView(
                            bars: viewModel.waveform.bars,
                            tint: viewModel.faceConfig.accent.color
                        )
                        .frame(height: 44)

                        VStack(spacing: 3) {
                            Text(Self.elapsedString(viewModel.elapsedSeconds))
                                .font(.system(size: 16, weight: .semibold, design: .rounded))
                                .monospacedDigit()
                                .foregroundStyle(.white)
                            Text(viewModel.livePartialText.isEmpty ? "正在聆听" : viewModel.livePartialText)
                                .font(.system(size: 12, weight: .regular))
                                .foregroundStyle(.white.opacity(viewModel.livePartialText.isEmpty ? 0.68 : 0.88))
                                .lineLimit(1)
                                .truncationMode(.head)
                                .padding(.horizontal, 6)
                        }
                    }
                    .frame(maxWidth: .infinity)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .handGestureShortcut(.primaryAction)
                .accessibilityLabel("结束并上屏")

                Spacer()

                Button {
                    viewModel.cancelTapped()
                } label: {
                    Text("取消")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(.white.opacity(0.65))
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 8)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .padding(.bottom, 4)
            }
            .padding(.horizontal, 10)
        }
    }

    private var sendingFace: some View {
        VStack(spacing: 12) {
            ProgressView()
                .tint(viewModel.faceConfig.accent.color)
            Text("正在上屏")
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(.white.opacity(0.82))
        }
    }

    private var succeededFace: some View {
        let outcome = viewModel.lastDictateOutcome
        let isCopiedOnly = (outcome?.injected == false && outcome?.copied == true)
        let preview = WatchDailyStats.previewText(outcome?.finalText ?? "", maxLength: 18)

        return Button {
            viewModel.primaryActionTapped()
        } label: {
            VStack(spacing: 8) {
                Image(systemName: isCopiedOnly ? "doc.on.clipboard.fill" : "checkmark.circle.fill")
                    .font(.system(size: isCopiedOnly ? 36 : 40, weight: .medium))
                    .foregroundStyle(isCopiedOnly ? Color(red: 0.36, green: 0.82, blue: 1.0) : Color.green)

                Text(isCopiedOnly ? "已复制到 Mac" : "已上屏")
                    .font(.system(size: 15, weight: .semibold, design: .rounded))
                    .foregroundStyle(.white)

                if !preview.isEmpty {
                    Text(preview)
                        .font(.system(size: 12, weight: .regular))
                        .foregroundStyle(.white.opacity(0.72))
                        .lineLimit(1)
                        .truncationMode(.tail)
                        .padding(.horizontal, 12)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private func failedFace(message: String) -> some View {
        Button {
            if message.contains("点此切换") || !viewModel.store.hasDevices {
                viewModel.primaryActionTapped()
                viewModel.openSwitcher()
            } else {
                viewModel.primaryActionTapped()
            }
        } label: {
            VStack(spacing: 10) {
                Image(systemName: "exclamationmark.circle.fill")
                    .font(.system(size: 34, weight: .medium))
                    .foregroundStyle(Color.orange)
                Text(message)
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(.white.opacity(0.92))
                    .multilineTextAlignment(.center)
                    .padding(.horizontal, 10)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    // MARK: - Formatters

    private static let timeFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.dateFormat = "HH:mm"
        return formatter
    }()

    private static let hourFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.dateFormat = "HH"
        return formatter
    }()

    private static let minuteFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.dateFormat = "mm"
        return formatter
    }()

    private static let secondsFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.dateFormat = "ss"
        return formatter
    }()

    private static let dateFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_Hans")
        formatter.dateFormat = "M月d日 EEE"
        return formatter
    }()

    private static let compactDateFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_Hans")
        formatter.dateFormat = "M/d"
        return formatter
    }()

    private static let shortWeekdayFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_Hans")
        formatter.dateFormat = "EEE"
        return formatter
    }()

    private static func elapsedString(_ totalSeconds: Int) -> String {
        let minutes = totalSeconds / 60
        let seconds = totalSeconds % 60
        return String(format: "%02d:%02d", minutes, seconds)
    }
}

private struct WaveformView: View {
    let bars: [Float]
    let tint: Color

    var body: some View {
        HStack(alignment: .center, spacing: 5) {
            ForEach(Array(bars.enumerated()), id: \.offset) { _, level in
                Capsule(style: .continuous)
                    .fill(tint.opacity(0.92))
                    .frame(width: 4, height: max(8, CGFloat(level) * 42))
                    .animation(.easeOut(duration: 0.12), value: level)
            }
        }
    }
}
