#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import SwiftUI

struct SettingsView: View {
    @ObservedObject var viewModel: WatchViewModel
    @State private var showManualPairing = false

    private var syncedDevices: [SyncedMacDevice] {
        viewModel.store.devices.filter { $0.source == .iphoneSync }
    }

    private var manualDevices: [SyncedMacDevice] {
        viewModel.store.devices.filter { $0.source == .manual }
    }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    Toggle("抬腕自动录音", isOn: $viewModel.store.autoRecordOnRaise)
                }

                watchFaceSection

                syncedDevicesSection

                manualPairingSection

                if !manualDevices.isEmpty {
                    Section("手动添加的电脑") {
                        ForEach(manualDevices) { device in
                            deviceRow(device)
                        }
                        .onDelete { offsets in
                            for index in offsets {
                                viewModel.removeManualDevice(id: manualDevices[index].id)
                            }
                        }
                    }
                }

                Section {
                    Text("请在手表设置 → 通用 → 返回时钟中设为 1 小时。")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
            }
            .navigationTitle("设置")
            .onAppear {
                viewModel.handleSettingsAppeared()
            }
        }
    }

    private var watchFaceSection: some View {
        Section("表盘与组件") {
            Picker("表盘样式", selection: $viewModel.faceConfig.style) {
                ForEach(WatchFaceStyle.allCases) { style in
                    Text(style.displayName).tag(style)
                }
            }

            Picker("主题色", selection: $viewModel.faceConfig.accent) {
                ForEach(WatchFaceAccent.allCases) { accent in
                    HStack(spacing: 6) {
                        Circle()
                            .fill(accent.color)
                            .frame(width: 9, height: 9)
                        Text(accent.displayName)
                    }
                    .tag(accent)
                }
            }

            Picker("中部宽组件", selection: $viewModel.faceConfig.middleSlot) {
                ForEach(MiddleComplicationSlot.allCases) { slot in
                    Text(slot.displayName).tag(slot)
                }
            }

            Picker("左下圆环", selection: $viewModel.faceConfig.bottomLeft) {
                ForEach(CircularComplicationSlot.allCases) { slot in
                    Text(slot.displayName).tag(slot)
                }
            }

            Picker("中下圆环", selection: $viewModel.faceConfig.bottomCenter) {
                ForEach(CircularComplicationSlot.allCases) { slot in
                    Text(slot.displayName).tag(slot)
                }
            }

            Picker("右下圆环", selection: $viewModel.faceConfig.bottomRight) {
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

    private var syncedDevicesSection: some View {
        Section("来自 iPhone 的电脑") {
            if syncedDevices.isEmpty {
                let emptyMessage = viewModel.store.hasReceivedValidSyncSnapshot
                    ? "请先在 iPhone 配对电脑"
                    : "请在 iPhone 打开 Mypeless Remote"
                Text(emptyMessage)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .padding(.vertical, 2)

                syncNowButton

                if let feedback = viewModel.syncHintText,
                   !viewModel.connectivity.isSyncing,
                   feedback != emptyMessage {
                    Text(feedback)
                        .font(.caption2)
                        .foregroundStyle(.orange)
                }
            } else {
                ForEach(syncedDevices) { device in
                    deviceRow(device)
                }

                syncNowButton

                if let feedback = viewModel.syncHintText, !viewModel.connectivity.isSyncing {
                    Text(feedback)
                        .font(.caption2)
                        .foregroundStyle(.orange)
                }
            }
        }
    }

    private var syncNowButton: some View {
        Button {
            viewModel.syncDevicesFromPhone()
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
    }

    private var manualPairingSection: some View {
        Section {
            Button {
                withAnimation(.easeInOut(duration: 0.2)) {
                    showManualPairing.toggle()
                }
            } label: {
                HStack {
                    Text("手动配对")
                    Spacer()
                    Image(systemName: showManualPairing ? "chevron.down" : "chevron.right")
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(.secondary)
                }
            }

            if showManualPairing {
                TextField("名称（可选）", text: $viewModel.manualName)
                    .autocorrectionDisabled()
                TextField("Mac 地址", text: $viewModel.manualHost)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                TextField("端口（默认 19421）", text: $viewModel.manualPortText)
                TextField("配对码或链接", text: $viewModel.manualPairingInput)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()

                Button {
                    viewModel.saveAndTestManualDevice()
                } label: {
                    HStack {
                        Text("保存并测试")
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
        }
    }

    private func deviceRow(_ device: SyncedMacDevice) -> some View {
        let state = viewModel.probeEngine.state(for: device.id)
        let isSelected = device.id == viewModel.selectedDevice?.id
        return Button {
            viewModel.selectDevice(device)
        } label: {
            HStack(spacing: 8) {
                Circle()
                    .fill(dotColor(for: state))
                    .frame(width: 7, height: 7)

                VStack(alignment: .leading, spacing: 2) {
                    Text(device.shortDisplayName)
                        .font(.body)
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .truncationMode(.tail)

                    Text(statusText(for: state))
                        .font(.caption2)
                        .monospacedDigit()
                        .foregroundStyle(statusColor(for: state))
                        .lineLimit(1)
                }

                Spacer(minLength: 4)

                if isSelected {
                    Image(systemName: "checkmark")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.green)
                }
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

    private func statusText(for state: DeviceProbeState) -> String {
        switch state.status {
        case .online(let latencyMs, _, let remoteEnabled, let injectEnabled, _):
            if remoteEnabled && injectEnabled {
                return "在线 · \(latencyMs) ms"
            }
            return state.permissionShortText
        case .offline(let reason):
            return reason
        case .unknown, .probing:
            return "检测中…"
        }
    }

    private func statusColor(for state: DeviceProbeState) -> Color {
        switch state.status {
        case .online(_, _, let remoteEnabled, let injectEnabled, _):
            return (remoteEnabled && injectEnabled) ? .secondary : .orange
        case .offline, .unknown, .probing:
            return .secondary
        }
    }
}
