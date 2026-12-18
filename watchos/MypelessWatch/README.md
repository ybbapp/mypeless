# MypelessWatch（Phase-0 抬腕听写原型）

独立 watchOS 仿表盘原型，局域网直连 Mac 上的 Mypeless（端口 `19421`），验证抬腕自动开麦、1.5 秒无声防误触取消、垂腕自动发送上屏与 Double Tap 备用触发。

## 配对步骤

1. 在 Mac 上运行包含本分支改动的 **Mypeless Beta**，确认系统设置里已开启「辅助功能」且未关闭「手机远程控制」。
   - Mypeless 启动后会自动监听 `:19421` 并通过 Bonjour 广播 `_mypeless._tcp`。
2. 打开 Watch 应用，左滑或轻点底部状态进入「设置」。
3. 在「局域网 Mac」列表中选择你的 Mac（或手动填 Mac 局域网 IP 与端口 `19421`）。
4. 填入 Mac Mypeless 手机麦克风页面中的 **配对码**（支持 32 位十六进制配对码、完整邀请链接 `https://.../m#<配对码>` 或 64 位 Bearer Token）。
5. 点「连接测试」，显示「已连上 <Mac 名>」即可返回表盘使用。
6. 在手表「设置 → 通用 → 返回时钟」中将本应用设为「1 小时」，减少抬腕切回系统表盘。

## Mac 侧接口

- `GET /api/compute/ping`：返回 `hostName`、`remoteEnabled`、`injectEnabled` 等状态。
- `POST /api/compute/dictate?format=pcm16&inject=1&deviceName=Apple%20Watch&appName=Mypeless%20Watch`：上传 16kHz 单声道 PCM16 LE 音频，识别润色后直接上屏到 Mac 当前光标。鉴权沿用 `Authorization: Bearer sha256("mypeless-compute-v1:<配对码>")`。

## 构建与单测

```sh
# 纯逻辑单测
swift test --package-path watchos/MypelessWatch

# watchOS Simulator 编译验证
xcodebuild -project watchos/MypelessWatch/MypelessWatch.xcodeproj \
  -scheme MypelessWatch -sdk watchsimulator \
  -destination 'generic/platform=watchOS Simulator' \
  -derivedDataPath /tmp/mypeless-watch-sim build

# watchOS 真机无签名编译验证
xcodebuild -project watchos/MypelessWatch/MypelessWatch.xcodeproj \
  -scheme MypelessWatch -sdk watchos \
  -destination 'generic/platform=watchOS' \
  -derivedDataPath /tmp/mypeless-watch-device \
  CODE_SIGNING_ALLOWED=NO build
```

## 真机安装（需用户确认目标设备且 Mac 解锁后手动执行）

```sh
# 1. 查看已配对的手表设备 ID
xcrun devicectl list devices

# 2. 使用团队签名构建真机包（Team: ZV93A4LLPW, Bundle ID: dev.ybbapp.mypeless.watch）
xcodebuild -project watchos/MypelessWatch/MypelessWatch.xcodeproj \
  -scheme MypelessWatch -sdk watchos \
  -destination 'id=<WATCH_DEVICE_ID>' \
  -derivedDataPath /tmp/mypeless-watch-device \
  -allowProvisioningUpdates build

# 3. 安装到实体手表
xcrun devicectl device install app --device <WATCH_DEVICE_ID> \
  /tmp/mypeless-watch-device/Build/Products/Debug-watchos/MypelessWatch.app
```
