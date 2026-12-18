#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import SwiftUI

struct DeviceSwitcherView: View {
    @ObservedObject var viewModel: WatchViewModel
    @State private var showManualInput = false

    var body: some View {
        NavigationStack {
            List {
                if viewModel.switcherDevices.isEmpty {
                    emptyStateSection
                } else {
                    deviceListSection
                    footerSection
                }
            }
            .navigationTitle("电脑")
        }
    }

    private var emptyStateSection: some View {
        Group {
            Section {
                Text("在 iPhone 打开 Mypeless Remote，配对过的电脑会自动出现在这里。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .padding(.vertical, 2)

                Button {
                    viewModel.refreshAll()
                } label: {
                    HStack {
                        Text("立即同步")
                        Spacer()
                        if viewModel.connectivity.isSyncing {
                            ProgressView()
                        }
                    }
                }
                .disabled(viewModel.connectivity.isSyncing)

                if let hint = viewModel.syncHintText {
                    Text(hint)
                        .font(.caption2)
                        .foregroundStyle(.orange)
                }
            }

            Section {
                Button {
                    withAnimation(.easeInOut(duration: 0.2)) {
                        showManualInput.toggle()
                    }
                } label: {
                    HStack {
                        Text("手动输入")
                        Spacer()
                        Image(systemName: showManualInput ? "chevron.down" : "chevron.right")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(.secondary)
                    }
                }

                if showManualInput {
                    TextField("Mac 地址", text: $viewModel.manualHost)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    TextField("端口（19421）", text: $viewModel.manualPortText)
                    TextField("配对码或链接", text: $viewModel.manualPairingInput)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    Button {
                        viewModel.saveAndTestManualDevice()
                    } label: {
                        HStack {
                            Text("连接并保存")
                            Spacer()
                            if viewModel.isTestingConnection {
                                ProgressView()
                            }
                        }
                    }
                    .disabled(viewModel.isTestingConnection)

                    if let feedback = viewModel.connectionFeedback {
                        Text(feedback)
                            .font(.caption2)
                            .foregroundStyle(viewModel.connectionSucceeded ? .green : .orange)
                    }
                }

                Button {
                    viewModel.openSettingsFromSwitcher()
                } label: {
                    Text("更多设置")
                        .foregroundStyle(.secondary)
                }
            }
        }
    }

    private var deviceListSection: some View {
        Section {
            ForEach(viewModel.switcherDevices) { device in
                let state = viewModel.probeEngine.state(for: device.id)
                let isSelected = device.id == viewModel.store.lastSelectedDeviceID
                Button {
                    viewModel.selectDeviceFromSwitcher(device)
                } label: {
                    HStack(spacing: 8) {
                        Circle()
                            .fill(dotColor(for: state))
                            .frame(width: 7, height: 7)

                        Text(device.shortDisplayName)
                            .font(.body)
                            .foregroundStyle(.primary)
                            .lineLimit(1)
                            .truncationMode(.tail)

                        Spacer(minLength: 4)

                        if isSelected {
                            Image(systemName: "checkmark")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.green)
                        } else if let trailing = trailingLabel(for: state) {
                            Text(trailing)
                                .font(.caption2)
                                .monospacedDigit()
                                .foregroundStyle(trailingColor(for: state))
                                .lineLimit(1)
                        }
                    }
                }
            }
        }
    }

    private var footerSection: some View {
        Section {
            Button {
                viewModel.refreshAll()
            } label: {
                HStack {
                    Text("刷新")
                        .foregroundStyle(.secondary)
                    Spacer()
                    if viewModel.probeEngine.isProbing || viewModel.connectivity.isSyncing {
                        ProgressView()
                    }
                }
            }

            Button {
                viewModel.openSettingsFromSwitcher()
            } label: {
                Text("更多设置")
                    .foregroundStyle(.secondary)
            }
        }
    }

    private func dotColor(for state: DeviceProbeState) -> Color {
        switch state.status {
        case .online(_, _, let remoteEnabled, let injectEnabled, _):
            return (remoteEnabled && injectEnabled) ? .green : .orange
        case .offline:
            return .gray
        case .unknown, .probing:
            return .white.opacity(0.35)
        }
    }

    private func trailingLabel(for state: DeviceProbeState) -> String? {
        switch state.status {
        case .online(let latencyMs, _, let remoteEnabled, let injectEnabled, _):
            if remoteEnabled && injectEnabled {
                return "\(latencyMs) ms"
            }
            return state.permissionShortText
        case .offline(let reason):
            return reason
        case .unknown, .probing:
            return nil
        }
    }

    private func trailingColor(for state: DeviceProbeState) -> Color {
        switch state.status {
        case .online(_, _, let remoteEnabled, let injectEnabled, _):
            return (remoteEnabled && injectEnabled) ? .secondary : .orange
        case .offline:
            return .secondary
        case .unknown, .probing:
            return .secondary
        }
    }
}
