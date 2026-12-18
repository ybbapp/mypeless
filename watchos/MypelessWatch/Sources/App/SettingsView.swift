import SwiftUI

struct SettingsView: View {
    @ObservedObject var viewModel: WatchViewModel
    @State private var portText = ""

    var body: some View {
        NavigationStack {
            List {
                Section {
                    Toggle("抬腕自动录音", isOn: $viewModel.settings.autoRecordOnRaise)
                }

                Section("局域网 Mac") {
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
                                portText = String(mac.port)
                            } label: {
                                HStack {
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(mac.name)
                                            .font(.body)
                                        Text("\(mac.host):\(mac.port)")
                                            .font(.caption2)
                                            .foregroundStyle(.secondary)
                                    }
                                    Spacer()
                                    if viewModel.settings.macHost == mac.host && viewModel.settings.macPort == mac.port {
                                        Image(systemName: "checkmark")
                                            .foregroundStyle(.green)
                                    }
                                }
                            }
                        }
                    }
                }

                Section("连接配置") {
                    TextField("Mac 地址", text: $viewModel.settings.macHost)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    TextField("端口（默认 19421）", text: $portText)
                        .onChange(of: portText) { _, newValue in
                            if let parsed = Int(newValue.trimmingCharacters(in: .whitespaces)), (1...65535).contains(parsed) {
                                viewModel.settings.macPort = parsed
                            }
                        }
                    TextField("配对码或链接", text: $viewModel.settings.pairingInput)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()

                    Button {
                        viewModel.testConnection()
                    } label: {
                        HStack {
                            Text("连接测试")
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
                            .foregroundStyle(viewModel.macReachable ? .green : .orange)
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
                portText = String(viewModel.settings.macPort)
                viewModel.bonjour.start()
            }
        }
    }
}
