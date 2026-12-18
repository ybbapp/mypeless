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

    var body: some View {
        ZStack {
            Color.black.ignoresSafeArea()

            switch viewModel.phase {
            case .idle:
                standbyFace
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

    private var standbyFace: some View {
        TimelineView(.periodic(from: .now, by: 1)) { context in
            VStack(spacing: 0) {
                Text(Self.dateFormatter.string(from: context.date))
                    .font(.system(size: 13, weight: .medium, design: .rounded))
                    .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.35 : 0.6))
                    .padding(.top, 10)

                Spacer()

                Button {
                    viewModel.primaryActionTapped()
                } label: {
                    Text(Self.timeFormatter.string(from: context.date))
                        .font(.system(size: 52, weight: .semibold, design: .rounded))
                        .monospacedDigit()
                        .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.55 : 0.96))
                        .minimumScaleFactor(0.7)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .handGestureShortcut(.primaryAction)
                .accessibilityLabel("开始听写")

                Spacer()

                Button {
                    viewModel.openSwitcher()
                } label: {
                    HStack(spacing: 5) {
                        if let dotColor = viewModel.capsuleDotColor {
                            Circle()
                                .fill(dotColor.opacity(isLuminanceReduced ? 0.35 : 1.0))
                                .frame(width: 6, height: 6)
                        }
                        Text(viewModel.capsuleText)
                            .font(.system(size: 12, weight: .regular))
                            .foregroundStyle(.white.opacity(isLuminanceReduced ? 0.24 : 0.68))
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 6)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isLuminanceReduced)
                .padding(.bottom, 6)
                .accessibilityLabel(viewModel.capsuleText)
            }
            .padding(.horizontal, 8)
        }
    }

    private var listeningFace: some View {
        TimelineView(.periodic(from: .now, by: 1)) { context in
            VStack(spacing: 0) {
                Text(Self.timeFormatter.string(from: context.date))
                    .font(.system(size: 13, weight: .medium, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(.white.opacity(0.55))
                    .padding(.top, 8)

                Spacer()

                Button {
                    viewModel.primaryActionTapped()
                } label: {
                    VStack(spacing: 12) {
                        WaveformView(bars: viewModel.waveform.bars)
                            .frame(height: 44)

                        VStack(spacing: 3) {
                            Text(Self.elapsedString(viewModel.elapsedSeconds))
                                .font(.system(size: 16, weight: .semibold, design: .rounded))
                                .monospacedDigit()
                                .foregroundStyle(.white)
                            Text("正在聆听")
                                .font(.system(size: 12, weight: .regular))
                                .foregroundStyle(.white.opacity(0.68))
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
                .tint(.white)
            Text("正在上屏")
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(.white.opacity(0.82))
        }
    }

    private var succeededFace: some View {
        Button {
            viewModel.primaryActionTapped()
        } label: {
            VStack(spacing: 10) {
                Image(systemName: "checkmark.circle.fill")
                    .font(.system(size: 40, weight: .medium))
                    .foregroundStyle(Color.green)
                Text("已上屏")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(.white)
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

    private static let timeFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.dateFormat = "HH:mm"
        return formatter
    }()

    private static let dateFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_Hans")
        formatter.dateFormat = "M月d日 EEE"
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

    var body: some View {
        HStack(alignment: .center, spacing: 5) {
            ForEach(Array(bars.enumerated()), id: \.offset) { _, level in
                Capsule(style: .continuous)
                    .fill(Color.white.opacity(0.92))
                    .frame(width: 4, height: max(8, CGFloat(level) * 42))
                    .animation(.easeOut(duration: 0.12), value: level)
            }
        }
    }
}
