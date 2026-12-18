#if canImport(MypelessWatchCore)
import MypelessWatchCore
#endif
import SwiftUI

struct SettingsView: View {
    @ObservedObject var viewModel: WatchViewModel

    var body: some View {
        NavigationStack {
            List {
                Section {
                    Toggle("抬腕自动录音", isOn: $viewModel.store.autoRecordOnRaise)
                }

                Section("局域网发现") {
                    if viewModel.bonjour.discovered.isEmpty {
                        HStack(spacing: 6) {
                            if viewModel.bonjour.isSearching {
                                ProgressView()
                            }
                            Text(viewModel.bonjour.isSearching ? "正在查找…" : "未发现 Mac")
                                .foregroundStyle(.secondary)
                        }
                    } else {
                        ForEach(viewModel.bonjour.discovered) { mac in
                            Button {
                                viewModel.selectDiscoveredMac(mac)
                            } label: {
                                HStack {
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(mac.name)
                                            .font(.body)
                                            .lineLimit(1)
                                            .truncationMode(.tail)
                                        Text("\(mac.host):\(mac.port)")
                                            .font(.caption2)
                                            .foregroundStyle(.secondary)
                                            .lineLimit(1)
                                    }
                                    Spacer()
                                    if viewModel.manualHost == mac.host && viewModel.manualPortText == String(mac.port) {
                                        Image(systemName: "checkmark")
                                            .foregroundStyle(.green)
                                    }
                                }
                            }
                        }
                    }
                }

                Section("手动添加 Mac") {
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

                let manualDevices = viewModel.store.devices.filter { $0.source == .manual }
                if !manualDevices.isEmpty {
                    Section("手动添加的电脑") {
                        ForEach(manualDevices) { device in
                            Text(device.shortDisplayName)
                                .lineLimit(1)
                                .truncationMode(.tail)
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
                viewModel.bonjour.start()
            }
        }
    }
}
