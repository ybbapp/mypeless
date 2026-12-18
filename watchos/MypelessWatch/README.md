# MypelessWatch

作为 iOS **Mypeless Remote** 的 Companion Watch App 随 IPA 打包（`Payload/<App>.app/Watch/MypelessWatch.app`），同时启用 `WKRunsIndependentlyOfCompanionApp`：首次通过 iPhone WatchConnectivity 同步设备后，离机也能直接连接局域网内的 Mac（端口 `19421`）。

- 默认 Companion Bundle ID：`com.ybbapp.mypeless.remote`（Beta：`com.ybbapp.mypeless.remote.beta`）
- 默认 Watch Bundle ID：`com.ybbapp.mypeless.remote.watchkitapp`（Beta：`com.ybbapp.mypeless.remote.beta.watchkitapp`）
- Team ID：`ZV93A4LLPW`

## 配对与使用

1. 在 Mac 上运行 Mypeless（已开启「辅助功能」和「手机远程控制」），应用会自动监听 `:19421` 并通过 Bonjour 广播 `_mypeless._tcp`。
2. 打开 iPhone 上的 Mypeless Remote 完成 Mac 配对后，Watch App 会自动同步设备列表；也可在手表「设置」中直接选择局域网 Mac 或填入 IP、端口 `19421` 与配对码。
3. 在手表「设置 → 通用 → 返回时钟」中将本应用设为「1 小时」，减少抬腕切回系统表盘。

## Mac 侧接口

- `GET /api/compute/ping`：返回 `hostName`、`remoteEnabled`、`injectEnabled` 等状态。
- `POST /api/compute/dictate?format=pcm16&inject=1&deviceName=Apple%20Watch&appName=Mypeless%20Watch`：上传 16kHz 单声道 PCM16 LE 音频，识别润色后直接上屏到 Mac 当前光标。鉴权沿用 `Authorization: Bearer sha256("mypeless-compute-v1:<配对码>")`。

## 单测与无签名编译

```sh
# 纯逻辑单测
swift test --package-path watchos/MypelessWatch

# watchOS Simulator 编译
xcodebuild -project watchos/MypelessWatch/MypelessWatch.xcodeproj \
  -scheme MypelessWatch -destination 'generic/platform=watchOS Simulator' \
  -configuration Debug CODE_SIGNING_ALLOWED=NO build

# watchOS 真机架构无签名编译
xcodebuild -project watchos/MypelessWatch/MypelessWatch.xcodeproj \
  -scheme MypelessWatch -destination 'generic/platform=watchOS' \
  -configuration Release CODE_SIGNING_ALLOWED=NO build
```

## 随 iOS 打包与安装（需 Mac 解锁）

`scripts/install-ios.sh` 默认嵌入 `MypelessWatch.app`，按 `Watch -> Keyboard .appex -> Host iOS .app` 由内向外使用同一签名证书重签，并同步 iOS 版本号。涉及 Xcode 自动更新 Provisioning Profile 前会检测 `IOConsoleLocked`，锁屏时直接报错退出。

```sh
# 打包并安装 iOS + Keyboard + Watch（stable；Beta 加 CHANNEL=beta）
./scripts/install-ios.sh

# 仅打包 IPA（跳过安装）
./scripts/install-ios.sh --build-only

# 首次缺少 Watch Provisioning Profile 时自动生成（需 Mac 已解锁）
ALLOW_PROVISIONING_UPDATES=1 ./scripts/install-ios.sh --build-only

# 临时跳过 Watch 只编 iOS + Keyboard
INCLUDE_WATCH=0 ./scripts/install-ios.sh --build-only
```
