#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import SwiftUI

// MARK: - Accent Color Mapping

extension WatchFaceAccent {
    var color: Color {
        let c = rgb
        return Color(red: c.red, green: c.green, blue: c.blue)
    }

    var dimmedColor: Color {
        color.opacity(0.45)
    }
}

// MARK: - Responsive Metrics

struct WatchFaceMetrics {
    let size: CGSize

    var isCompact: Bool { size.width <= 170 }
    var isLarge: Bool { size.width >= 196 }

    var horizontalPadding: CGFloat {
        isCompact ? 5 : (isLarge ? 8 : 6)
    }

    var circleSpacing: CGFloat {
        isCompact ? 4 : (isLarge ? 7 : 5)
    }

    var circularDiameter: CGFloat {
        let usableWidth = max(120, size.width - horizontalPadding * 2 - circleSpacing * 2)
        let raw = floor(usableWidth / 3.0)
        return min(58, max(44, raw))
    }

    var modularTimeSize: CGFloat {
        isCompact ? 33 : (isLarge ? 41 : 37)
    }

    var ultraTimeSize: CGFloat {
        isCompact ? 42 : (isLarge ? 54 : 48)
    }

    var minimalTimeSize: CGFloat {
        isCompact ? 46 : (isLarge ? 58 : 52)
    }
}

// MARK: - Middle Modular Complication Card

struct MiddleComplicationCard: View {
    let slot: MiddleComplicationSlot
    @ObservedObject var viewModel: WatchViewModel
    let date: Date
    let isLuminanceReduced: Bool
    let isCompact: Bool

    private var accent: Color {
        isLuminanceReduced ? viewModel.faceConfig.accent.dimmedColor : viewModel.faceConfig.accent.color
    }

    var body: some View {
        Group {
            switch slot {
            case .macAndRecent:
                macAndRecentContent
            case .todayActivity:
                todayActivityContent
            case .weekCalendar:
                weekCalendarContent
            case .timerQuick:
                timerQuickContent
            }
        }
        .padding(.horizontal, isCompact ? 8 : 10)
        .padding(.vertical, isCompact ? 6 : 7)
        .frame(maxWidth: .infinity, minHeight: isCompact ? 52 : 58, maxHeight: isCompact ? 60 : 70, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .fill(Color.white.opacity(isLuminanceReduced ? 0.04 : 0.11))
        )
        .overlay(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(Color.white.opacity(isLuminanceReduced ? 0.06 : 0.09), lineWidth: 0.6)
        )
    }

    // MARK: 1. Mac & Recent Dictation

    private var macAndRecentContent: some View {
        let device = viewModel.selectedDevice
        let probeState = viewModel.selectedDeviceProbeState
        let stats = viewModel.stats(at: date)

        return Button {
            viewModel.openSwitcher()
        } label: {
            VStack(alignment: .leading, spacing: isCompact ? 3 : 4) {
                HStack(spacing: 4) {
                    Circle()
                        .fill(statusDotColor(for: probeState, hasDevice: device != nil).opacity(isLuminanceReduced ? 0.4 : 1.0))
                        .frame(width: 6, height: 6)

                    Text(device?.shortDisplayName ?? "未连接 Mac")
                        .font(.system(size: isCompact ? 12 : 13, weight: .semibold, design: .rounded))
                        .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.55 : 0.96))
                        .lineLimit(1)
                        .truncationMode(.tail)

                    Spacer(minLength: 2)

                    if let latency = probeState.latencyMs, probeState.isOnlineAndReady {
                        Text("\(latency)ms")
                            .font(.system(size: 10, weight: .medium, design: .rounded))
                            .monospacedDigit()
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.28 : 0.58))
                            .lineLimit(1)
                    } else if probeState.needsPermission {
                        Text(probeState.permissionShortText)
                            .font(.system(size: 10, weight: .medium))
                            .foregroundStyle(Color.orange.opacity(isLuminanceReduced ? 0.45 : 0.95))
                            .lineLimit(1)
                    } else if let offlineReason = probeState.offlineReason {
                        Text(offlineReason)
                            .font(.system(size: 10, weight: .medium))
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.25 : 0.5))
                            .lineLimit(1)
                    }

                    Text("AI")
                        .font(.system(size: 9, weight: .bold, design: .rounded))
                        .foregroundStyle(accent)
                        .padding(.horizontal, 4)
                        .padding(.vertical, 1)
                        .background(
                            Capsule(style: .continuous)
                                .fill(accent.opacity(isLuminanceReduced ? 0.12 : 0.2))
                        )
                }

                HStack(spacing: 4) {
                    if !stats.lastText.isEmpty {
                        Text(WatchDailyStats.previewText(stats.lastText, maxLength: isCompact ? 14 : 18))
                            .font(.system(size: isCompact ? 11 : 12, weight: .regular))
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.32 : 0.72))
                            .lineLimit(1)
                            .truncationMode(.tail)

                        Spacer(minLength: 2)

                        if let lastAt = stats.lastAt {
                            Text(Self.shortClockString(from: lastAt))
                                .font(.system(size: 10, weight: .regular, design: .rounded))
                                .monospacedDigit()
                                .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.22 : 0.45))
                        }
                    } else {
                        Text(device == nil ? "轻点从 iPhone 同步" : (viewModel.store.autoRecordOnRaise ? "抬腕即可语音上屏" : "轻点时间开始听写"))
                            .font(.system(size: isCompact ? 11 : 12, weight: .regular))
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.28 : 0.58))
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(isLuminanceReduced)
        .accessibilityLabel("切换目标 Mac")
    }

    // MARK: 2. Today Activity Mini Bar Chart

    private var todayActivityContent: some View {
        let stats = viewModel.stats(at: date)
        let segments = stats.twelveSegmentActivity()
        let maxValue = max(1, segments.max() ?? 1)

        return VStack(alignment: .leading, spacing: isCompact ? 4 : 5) {
            HStack(alignment: .firstTextBaseline, spacing: 4) {
                HStack(spacing: 3) {
                    Image(systemName: "waveform")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(accent)
                    Text("\(stats.count) 次")
                        .font(.system(size: isCompact ? 12 : 13, weight: .semibold, design: .rounded))
                        .monospacedDigit()
                        .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.55 : 0.96))
                }

                Spacer(minLength: 4)

                Text("\(stats.chars) 字")
                    .font(.system(size: 10, weight: .medium, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.3 : 0.6))
            }

            HStack(alignment: .bottom, spacing: isCompact ? 3 : 4) {
                ForEach(Array(segments.enumerated()), id: \.offset) { _, value in
                    GeometryReader { geo in
                        let height = geo.size.height
                        let ratio = value > 0 ? max(0.22, CGFloat(value) / CGFloat(maxValue)) : 0.12
                        ZStack(alignment: .bottom) {
                            Capsule(style: .continuous)
                                .fill(Color.white.opacity(isLuminanceReduced ? 0.05 : 0.1))
                                .frame(height: height)
                            Capsule(style: .continuous)
                                .fill(value > 0 ? accent : Color.white.opacity(isLuminanceReduced ? 0.08 : 0.16))
                                .frame(height: max(3, height * ratio))
                        }
                    }
                }
            }
            .frame(height: isCompact ? 20 : 24)
        }
    }

    // MARK: 3. Week Calendar + Lunar Date

    private var weekCalendarContent: some View {
        let weekDays = WatchLunarCalendar.currentWeekDays(for: date)
        let lunar = WatchLunarCalendar.lunarDateString(for: date)
        let monthTitle = Self.monthFormatter.string(from: date)

        return VStack(alignment: .leading, spacing: isCompact ? 3 : 4) {
            HStack {
                Text(monthTitle)
                    .font(.system(size: 11, weight: .semibold, design: .rounded))
                    .foregroundStyle(accent)
                Spacer()
                Text(lunar)
                    .font(.system(size: 11, weight: .medium, design: .rounded))
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.42 : 0.78))
                    .lineLimit(1)
            }

            HStack(spacing: 0) {
                ForEach(weekDays) { item in
                    VStack(spacing: 1) {
                        Text(item.weekdaySymbol)
                            .font(.system(size: 8.5, weight: .medium))
                            .foregroundStyle(item.isToday ? accent : .white.opacity(isLuminanceReduced ? 0.25 : 0.48))

                        Text("\(item.dayNumber)")
                            .font(.system(size: isCompact ? 10 : 11, weight: item.isToday ? .bold : .medium, design: .rounded))
                            .monospacedDigit()
                            .foregroundStyle(
                                item.isToday
                                    ? (isLuminanceReduced ? accent : Color.black)
                                    : .white.opacity(isLuminanceReduced ? 0.45 : 0.88)
                            )
                            .frame(width: isCompact ? 16 : 18, height: isCompact ? 16 : 18)
                            .background(
                                Circle()
                                    .fill(item.isToday ? (isLuminanceReduced ? accent.opacity(0.22) : accent) : Color.clear)
                            )
                    }
                    .frame(maxWidth: .infinity)
                }
            }
        }
    }

    // MARK: 4. Focus / Pomodoro Timer Quick Card

    private var timerQuickContent: some View {
        let timer = viewModel.countdownTimer
        return Group {
            if timer.isActive {
                VStack(alignment: .leading, spacing: isCompact ? 3 : 4) {
                    HStack(spacing: 4) {
                        Image(systemName: timer.state == .paused ? "pause.circle.fill" : "timer")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(timer.state == .paused ? Color.orange : accent)

                        Text(timer.formattedRemaining(at: date))
                            .font(.system(size: isCompact ? 18 : 20, weight: .bold, design: .rounded))
                            .monospacedDigit()
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.6 : 0.98))

                        Spacer(minLength: 2)

                        if !isLuminanceReduced {
                            Button {
                                viewModel.toggleTimerPauseResume()
                            } label: {
                                Image(systemName: timer.state == .running ? "pause.fill" : "play.fill")
                                    .font(.system(size: 10, weight: .bold))
                                    .foregroundStyle(.black)
                                    .frame(width: 22, height: 22)
                                    .background(Circle().fill(accent))
                            }
                            .buttonStyle(.plain)

                            Button {
                                viewModel.resetTimer()
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 9, weight: .bold))
                                    .foregroundStyle(.white.opacity(0.75))
                                    .frame(width: 20, height: 20)
                                    .background(Circle().fill(Color.white.opacity(0.16)))
                            }
                            .buttonStyle(.plain)
                        }
                    }

                    GeometryReader { geo in
                        let progress = CGFloat(timer.progress(at: date))
                        ZStack(alignment: .leading) {
                            Capsule(style: .continuous)
                                .fill(Color.white.opacity(isLuminanceReduced ? 0.08 : 0.14))
                            Capsule(style: .continuous)
                                .fill(timer.state == .paused ? Color.orange.opacity(0.8) : accent)
                                .frame(width: max(4, geo.size.width * progress))
                        }
                    }
                    .frame(height: 5)
                }
            } else {
                VStack(alignment: .leading, spacing: isCompact ? 4 : 5) {
                    HStack(spacing: 4) {
                        Image(systemName: timer.state == .finished ? "checkmark.circle.fill" : "timer")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(accent)
                        Text(timer.state == .finished ? "专注完成" : "专注倒计时")
                            .font(.system(size: 11, weight: .semibold, design: .rounded))
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.5 : 0.88))
                        Spacer()
                        if timer.state == .finished && !isLuminanceReduced {
                            Button {
                                viewModel.resetTimer()
                            } label: {
                                Text("清除")
                                    .font(.system(size: 10, weight: .medium))
                                    .foregroundStyle(.white.opacity(0.55))
                            }
                            .buttonStyle(.plain)
                        }
                    }

                    HStack(spacing: isCompact ? 4 : 6) {
                        timerPresetButton(minutes: 5)
                        timerPresetButton(minutes: 15)
                        timerPresetButton(minutes: 25)
                    }
                }
            }
        }
    }

    private func timerPresetButton(minutes: Int) -> some View {
        Button {
            viewModel.startTimer(minutes: minutes)
        } label: {
            Text("\(minutes)m")
                .font(.system(size: isCompact ? 11 : 12, weight: .semibold, design: .rounded))
                .monospacedDigit()
                .foregroundStyle(isLuminanceReduced ? .white.opacity(0.4) : accent)
                .frame(maxWidth: .infinity)
                .padding(.vertical, isCompact ? 4 : 5)
                .background(
                    Capsule(style: .continuous)
                        .fill(accent.opacity(isLuminanceReduced ? 0.08 : 0.18))
                )
        }
        .buttonStyle(.plain)
        .disabled(isLuminanceReduced)
    }

    private func statusDotColor(for state: DeviceProbeState, hasDevice: Bool) -> Color {
        guard hasDevice else { return .white.opacity(0.35) }
        switch state.status {
        case .online(_, _, let remoteEnabled, let injectEnabled, _):
            return (remoteEnabled && injectEnabled) ? .green : .orange
        case .offline:
            return .gray
        case .unknown, .probing:
            return .white.opacity(0.45)
        }
    }

    private static let monthFormatter: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "zh_Hans")
        f.dateFormat = "M月"
        return f
    }()

    private static let clockFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f
    }()

    private static func shortClockString(from date: Date) -> String {
        clockFormatter.string(from: date)
    }
}

// MARK: - Circular Complication Gauge (8 Native Slots)

struct CircularComplicationView: View {
    let slot: CircularComplicationSlot
    @ObservedObject var viewModel: WatchViewModel
    let date: Date
    let diameter: CGFloat
    let isLuminanceReduced: Bool

    private var accent: Color {
        isLuminanceReduced ? viewModel.faceConfig.accent.dimmedColor : viewModel.faceConfig.accent.color
    }

    private var isSmallCircle: Bool {
        diameter <= 48
    }

    var body: some View {
        Group {
            switch slot {
            case .battery:
                batteryGauge
            case .mic:
                micComplication
            case .mac:
                macComplication
            case .todayCount:
                todayCountGauge
            case .timer:
                timerComplication
            case .calendar:
                calendarGauge
            case .seconds:
                secondsComplication
            case .worldClock:
                worldClockGauge
            }
        }
        .frame(width: diameter, height: diameter)
    }

    // 1. Battery Ring Gauge
    private var batteryGauge: some View {
        let percent = viewModel.batteryPercent
        let fraction = Double(percent ?? 0) / 100.0
        let ringColor: Color = {
            if isLuminanceReduced { return .white.opacity(0.35) }
            if viewModel.isBatteryCharging { return .green }
            guard let percent else { return .white.opacity(0.35) }
            if percent <= 15 { return .red }
            if percent <= 30 { return .orange }
            return .green
        }()

        return Gauge(value: fraction, in: 0...1) {
            Image(systemName: viewModel.isBatteryCharging ? "bolt.fill" : "battery.100")
        } currentValueLabel: {
            VStack(spacing: -1) {
                if viewModel.isBatteryCharging {
                    Image(systemName: "bolt.fill")
                        .font(.system(size: isSmallCircle ? 8 : 9, weight: .bold))
                        .foregroundStyle(ringColor)
                }
                Text(percent.map { "\($0)" } ?? "--")
                    .font(.system(size: isSmallCircle ? 12 : 14, weight: .bold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.5 : 0.96))
                    .minimumScaleFactor(0.7)
                    .lineLimit(1)
            }
        }
        .gaugeStyle(.accessoryCircularCapacity)
        .tint(ringColor)
        .accessibilityLabel(percent.map { "电量 \($0)%" } ?? "电量未知")
    }

    // 2. One-Tap Mic Complication
    private var micComplication: some View {
        let autoOn = viewModel.store.autoRecordOnRaise
        return Button {
            viewModel.primaryActionTapped()
        } label: {
            ZStack {
                Circle()
                    .fill(accent.opacity(isLuminanceReduced ? 0.06 : 0.16))
                Circle()
                    .strokeBorder(
                        accent.opacity(isLuminanceReduced ? 0.25 : (autoOn ? 0.85 : 0.5)),
                        lineWidth: isLuminanceReduced ? 1.5 : 2.5
                    )
                VStack(spacing: 1) {
                    Image(systemName: "mic.fill")
                        .font(.system(size: isSmallCircle ? 13 : 15, weight: .semibold))
                        .foregroundStyle(isLuminanceReduced ? .white.opacity(0.45) : accent)
                    Text(autoOn ? "抬腕" : "手动")
                        .font(.system(size: isSmallCircle ? 7.5 : 8.5, weight: .semibold, design: .rounded))
                        .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.3 : 0.72))
                        .lineLimit(1)
                }
            }
            .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .disabled(isLuminanceReduced)
        .accessibilityLabel("开始语音听写")
    }

    // 3. Mac Status & Latency Gauge
    private var macComplication: some View {
        let device = viewModel.selectedDevice
        let state = viewModel.selectedDeviceProbeState
        let ringColor: Color = {
            if isLuminanceReduced { return .white.opacity(0.3) }
            guard device != nil else { return .white.opacity(0.3) }
            switch state.status {
            case .online(_, _, let remoteEnabled, let injectEnabled, _):
                return (remoteEnabled && injectEnabled) ? .green : .orange
            case .offline:
                return .gray
            case .unknown, .probing:
                return .white.opacity(0.45)
            }
        }()
        let progress: Double = {
            guard device != nil else { return 0.1 }
            switch state.status {
            case .online(let latency, _, let remoteEnabled, let injectEnabled, _):
                guard remoteEnabled && injectEnabled else { return 0.45 }
                // Lower latency fills more of the quality arc.
                return max(0.35, min(1.0, 1.0 - Double(min(latency, 180)) / 240.0))
            case .offline:
                return 0.12
            case .unknown, .probing:
                return 0.3
            }
        }()
        let bottomText: String = {
            guard device != nil else { return "配对" }
            switch state.status {
            case .online(let latency, _, let remoteEnabled, let injectEnabled, _):
                if remoteEnabled && injectEnabled {
                    return "\(min(latency, 999))ms"
                }
                return "权限"
            case .offline:
                return "离线"
            case .unknown, .probing:
                return "…"
            }
        }()

        return Button {
            viewModel.openSwitcher()
        } label: {
            Gauge(value: progress, in: 0...1) {
                Image(systemName: "laptopcomputer")
            } currentValueLabel: {
                VStack(spacing: 1) {
                    Image(systemName: "laptopcomputer")
                        .font(.system(size: isSmallCircle ? 9 : 10, weight: .semibold))
                        .foregroundStyle(ringColor)
                    Text(bottomText)
                        .font(.system(size: isSmallCircle ? 9 : 10, weight: .semibold, design: .rounded))
                        .monospacedDigit()
                        .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.45 : 0.92))
                        .minimumScaleFactor(0.7)
                        .lineLimit(1)
                }
            }
            .gaugeStyle(.accessoryCircularCapacity)
            .tint(ringColor)
            .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .disabled(isLuminanceReduced)
        .accessibilityLabel("切换目标电脑")
    }

    // 4. Today Dictation Count Gauge
    private var todayCountGauge: some View {
        let stats = viewModel.stats(at: date)
        return Gauge(value: stats.goalProgress(dailyGoal: 20), in: 0...1) {
            Image(systemName: "waveform")
        } currentValueLabel: {
            VStack(spacing: -1) {
                Text("\(stats.count)")
                    .font(.system(size: isSmallCircle ? 13 : 15, weight: .bold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.5 : 0.96))
                    .minimumScaleFactor(0.7)
                    .lineLimit(1)
                Text("今日")
                    .font(.system(size: isSmallCircle ? 7 : 8, weight: .medium))
                    .foregroundStyle(accent.opacity(isLuminanceReduced ? 0.5 : 0.9))
            }
        }
        .gaugeStyle(.accessoryCircularCapacity)
        .tint(accent)
        .accessibilityLabel("今日听写 \(stats.count) 次")
    }

    // 5. Mini Countdown Timer Gauge
    private var timerComplication: some View {
        let timer = viewModel.countdownTimer
        let ringTint: Color = {
            if isLuminanceReduced { return .white.opacity(0.32) }
            if timer.state == .paused { return .orange }
            return accent
        }()

        return Button {
            viewModel.toggleTimerPauseResume()
        } label: {
            Gauge(value: timer.isActive ? timer.progress(at: date) : 0, in: 0...1) {
                Image(systemName: "timer")
            } currentValueLabel: {
                VStack(spacing: 0) {
                    if timer.isActive {
                        Text(timer.compactRemaining(at: date))
                            .font(.system(size: isSmallCircle ? 10.5 : 12, weight: .bold, design: .rounded))
                            .monospacedDigit()
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.5 : 0.96))
                            .minimumScaleFactor(0.7)
                            .lineLimit(1)
                        Text(timer.state == .paused ? "暂停" : "计时")
                            .font(.system(size: 7, weight: .medium))
                            .foregroundStyle(ringTint)
                    } else {
                        Image(systemName: "timer")
                            .font(.system(size: isSmallCircle ? 11 : 12, weight: .semibold))
                            .foregroundStyle(ringTint)
                        Text("5m")
                            .font(.system(size: isSmallCircle ? 8.5 : 9.5, weight: .semibold, design: .rounded))
                            .monospacedDigit()
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.4 : 0.85))
                    }
                }
            }
            .gaugeStyle(.accessoryCircularCapacity)
            .tint(ringTint)
            .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .disabled(isLuminanceReduced)
        .accessibilityLabel(timer.isActive ? "暂停或继续倒计时" : "开始 5 分钟倒计时")
    }

    // 6. Calendar Date Gauge
    private var calendarGauge: some View {
        let dayNum = Calendar.current.component(.day, from: date)
        let weekday = Self.shortWeekdayFormatter.string(from: date)
        let progress = WatchLunarCalendar.monthProgress(for: date)

        return Gauge(value: progress, in: 0...1) {
            Image(systemName: "calendar")
        } currentValueLabel: {
            VStack(spacing: -1) {
                Text(weekday)
                    .font(.system(size: isSmallCircle ? 7.5 : 8.5, weight: .semibold))
                    .foregroundStyle(accent)
                    .lineLimit(1)
                Text("\(dayNum)")
                    .font(.system(size: isSmallCircle ? 13 : 15, weight: .bold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.5 : 0.96))
            }
        }
        .gaugeStyle(.accessoryCircularCapacity)
        .tint(accent)
        .accessibilityLabel("\(weekday) \(dayNum) 日")
    }

    // 7. Live Seconds Ring Complication
    private var secondsComplication: some View {
        let second = Calendar.current.component(.second, from: date)
        let fraction = Double(second) / 60.0

        return ZStack {
            Circle()
                .stroke(Color.white.opacity(isLuminanceReduced ? 0.08 : 0.15), lineWidth: 3.5)

            if !isLuminanceReduced {
                Circle()
                    .trim(from: 0, to: max(0.02, fraction))
                    .stroke(accent, style: StrokeStyle(lineWidth: 3.5, lineCap: .round))
                    .rotationEffect(.degrees(-90))
            }

            VStack(spacing: -1) {
                Text(isLuminanceReduced ? "--" : String(format: "%02d", second))
                    .font(.system(size: isSmallCircle ? 13 : 15, weight: .bold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.38 : 0.96))
                Text("SEC")
                    .font(.system(size: 7, weight: .semibold, design: .rounded))
                    .foregroundStyle(accent.opacity(isLuminanceReduced ? 0.35 : 0.85))
            }
        }
        .padding(2)
        .accessibilityLabel(isLuminanceReduced ? "秒表" : "\(second) 秒")
    }

    // 8. World Clock Gauge
    private var worldClockGauge: some View {
        let city = viewModel.faceConfig.worldClockCity
        let timeStr = city.formattedTime(at: date)
        let progress = city.dayProgress(at: date)

        return Gauge(value: progress, in: 0...1) {
            Image(systemName: "globe")
        } currentValueLabel: {
            VStack(spacing: 0) {
                Text(city.code)
                    .font(.system(size: isSmallCircle ? 7.5 : 8.5, weight: .bold, design: .rounded))
                    .foregroundStyle(accent)
                    .lineLimit(1)
                Text(timeStr)
                    .font(.system(size: isSmallCircle ? 9.5 : 10.5, weight: .semibold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.48 : 0.96))
                    .minimumScaleFactor(0.75)
                    .lineLimit(1)
            }
        }
        .gaugeStyle(.accessoryCircularCapacity)
        .tint(accent.opacity(0.85))
        .accessibilityLabel("\(city.displayName) \(timeStr)")
    }

    private static let shortWeekdayFormatter: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "zh_Hans")
        f.dateFormat = "EEE"
        return f
    }()
}

// MARK: - Modular Ultra Perimeter Tick Ring

struct UltraBezelTicksView: View {
    let date: Date
    let accent: Color
    let isLuminanceReduced: Bool

    var body: some View {
        Canvas { context, size in
            let inset: CGFloat = 3.5
            let rect = CGRect(
                x: inset,
                y: inset,
                width: max(10, size.width - inset * 2),
                height: max(10, size.height - inset * 2)
            )
            let cornerRadius = min(rect.width, rect.height) * 0.24
            let center = CGPoint(x: rect.midX, y: rect.midY)
            let currentSecond = Calendar.current.component(.second, from: date)

            let totalTicks = 60
            for index in 0..<totalTicks {
                let angle = (Double(index) / Double(totalTicks)) * 2.0 * .pi - .pi / 2.0
                let dir = CGPoint(x: cos(angle), y: sin(angle))
                let outer = perimeterPoint(in: rect, cornerRadius: cornerRadius, from: center, direction: dir)
                let isMajor = index % 5 == 0
                let isActiveSecond = !isLuminanceReduced && index == currentSecond
                let tickLength: CGFloat = isActiveSecond ? 6.0 : (isMajor ? 5.0 : 2.8)
                let inner = CGPoint(
                    x: outer.x - dir.x * tickLength,
                    y: outer.y - dir.y * tickLength
                )

                var path = Path()
                path.move(to: outer)
                path.addLine(to: inner)

                let color: Color
                let lineWidth: CGFloat
                if isActiveSecond {
                    color = accent
                    lineWidth = 2.0
                } else if isMajor {
                    color = accent.opacity(isLuminanceReduced ? 0.16 : 0.42)
                    lineWidth = 1.3
                } else {
                    color = Color.white.opacity(isLuminanceReduced ? 0.06 : 0.16)
                    lineWidth = 0.85
                }
                context.stroke(path, with: .color(color), style: StrokeStyle(lineWidth: lineWidth, lineCap: .round))
            }
        }
        .allowsHitTesting(false)
    }

    private func perimeterPoint(
        in rect: CGRect,
        cornerRadius: CGFloat,
        from center: CGPoint,
        direction: CGPoint
    ) -> CGPoint {
        let halfW = rect.width / 2.0
        let halfH = rect.height / 2.0
        let tx = abs(direction.x) > 0.0001 ? halfW / abs(direction.x) : .greatestFiniteMagnitude
        let ty = abs(direction.y) > 0.0001 ? halfH / abs(direction.y) : .greatestFiniteMagnitude
        let t = min(tx, ty)
        var x = center.x + direction.x * t
        var y = center.y + direction.y * t

        // Clamp corners onto the rounded rectangle arc.
        let innerMinX = rect.minX + cornerRadius
        let innerMaxX = rect.maxX - cornerRadius
        let innerMinY = rect.minY + cornerRadius
        let innerMaxY = rect.maxY - cornerRadius

        let cx = min(max(x, innerMinX), innerMaxX)
        let cy = min(max(y, innerMinY), innerMaxY)
        if x != cx && y != cy {
            let dx = x - cx
            let dy = y - cy
            let dist = hypot(dx, dy)
            if dist > 0.0001 {
                x = cx + (dx / dist) * cornerRadius
                y = cy + (dy / dist) * cornerRadius
            }
        }
        return CGPoint(x: x, y: y)
    }
}

// MARK: - Quick Watch Face Customizer Sheet

struct WatchFaceCustomizerView: View {
    @ObservedObject var viewModel: WatchViewModel

    var body: some View {
        NavigationStack {
            List {
                Section("表盘样式") {
                    Picker("样式", selection: $viewModel.faceConfig.style) {
                        ForEach(WatchFaceStyle.allCases) { style in
                            Text(style.displayName).tag(style)
                        }
                    }

                    Picker("主题色", selection: $viewModel.faceConfig.accent) {
                        ForEach(WatchFaceAccent.allCases) { accent in
                            HStack(spacing: 6) {
                                Circle()
                                    .fill(accent.color)
                                    .frame(width: 10, height: 10)
                                Text(accent.displayName)
                            }
                            .tag(accent)
                        }
                    }
                }

                if viewModel.faceConfig.style == .modular {
                    Section("中部宽组件") {
                        Picker("中部组件", selection: $viewModel.faceConfig.middleSlot) {
                            ForEach(MiddleComplicationSlot.allCases) { slot in
                                Label(slot.displayName, systemImage: slot.systemImage).tag(slot)
                            }
                        }
                    }
                }

                if viewModel.faceConfig.style != .minimal {
                    Section("底部圆环组件") {
                        Picker("左下", selection: $viewModel.faceConfig.bottomLeft) {
                            ForEach(CircularComplicationSlot.allCases) { slot in
                                Text(slot.displayName).tag(slot)
                            }
                        }
                        Picker("中下", selection: $viewModel.faceConfig.bottomCenter) {
                            ForEach(CircularComplicationSlot.allCases) { slot in
                                Text(slot.displayName).tag(slot)
                            }
                        }
                        Picker("右下", selection: $viewModel.faceConfig.bottomRight) {
                            ForEach(CircularComplicationSlot.allCases) { slot in
                                Text(slot.displayName).tag(slot)
                            }
                        }

                        Picker("世界时钟", selection: $viewModel.faceConfig.worldClockCity) {
                            ForEach(WorldClockCity.allCases) { city in
                                Text(city.displayName).tag(city)
                            }
                        }
                    }
                }

                Section {
                    Button {
                        viewModel.openSettingsFromCustomizer()
                    } label: {
                        Label("更多设置", systemImage: "gearshape")
                            .foregroundStyle(.secondary)
                    }
                }
            }
            .navigationTitle("自定义表盘")
        }
    }
}
