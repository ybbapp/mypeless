# 手机麦克风与实时听写的架构评估

初稿写于 2026-12-12，2026-12-16 按 v0.2.4（`7121ac4`）复核。

| 用户想做什么 | 当前进度 | 建议 |
| --- | --- | --- |
| 用手机给 Mypeless 听写 | 已支持应用内 WebRTC 手机麦 | 复用已有配对和连接流程 |
| 在 Zoom、OBS 等应用里选择手机麦 | 尚未提供系统输入设备 | 先用 BlackHole 2ch 验证音频桥接 |
| 边说边看识别结果 | 悬浮胶囊已支持实时字幕 | 保留预览，完成后一次写入 |
| 在目标输入框内实时修改草稿 | 待评估 | 有明确需求时再验证 InputMethodKit |

## 让其他 Mac 应用也能用手机麦

[手机麦模块](../internal/phonemic/) 已能接收音频。[移动端](../internal/mobileapp/) 会优先尝试上次连接的局域网地址，直连失败时可回退到云端信令。信令负责帮助两端建立连接。要让其他应用也能选到这路声音，Mac 还需要一个系统可见的音频输入设备。

### 建议先验证虚拟声卡

```mermaid
flowchart LR
    Phone[手机内置麦或外接麦] -->|WebRTC| Mac[Mac 接收音频]
    Mac -->|已有路径| App[Mypeless 听写]
    Mac -->|拟新增| Bridge[Go 音频桥接]
    Bridge -->|写入输出端| Device[BlackHole 2ch]
    Device -->|从输入端采集| Other[Zoom / OBS 等应用]
```

先让测试用户单独安装 BlackHole 2ch。桥接模块通过 `purego` 调用 Core Audio，按设备要求转换采样率和声道，再把音频写入虚拟声卡。桌面端继续使用 `CGO_ENABLED=0` 构建。保留应用内直连，让只用 Mypeless 听写的人无需安装驱动。

如果独立设备名或一体化安装成为必要条件，再评估自研 Core Audio HAL 插件。它需要单独处理安装、签名、公证和系统音频服务的稳定性。AudioDriverKit 还涉及额外授权。

### 连接方式与重连

| 方案 | 音频路径 | 取舍 |
| --- | --- | --- |
| HTTPS 信令与 WebRTC | 优先在局域网内直连 | 可复用现有连接逻辑，需要处理网络隔离和地址变化 |
| `cloudflared` 隧道传送 WebSocket 音频 | 经公网隧道中转 | Mac 需要维护隧道，音频依赖公网带宽 |
| Tailscale Serve | 经用户的 Tailscale 网络传输 | 适合两端已经加入同一网络的用户 |

早期 iPhone 测试曾在约 254 ms 内建连。这是一次建连耗时，不能用来估算听到声音的延迟。ICE 的 `prflx` 表示发现候选地址的方式，单凭它无法判断音频是否经过公网中继。排查时应查看最终选中的候选对及实际网络路径。

若为浏览器增加免登录的一键重连，可用固定设备 ID 查找配对记录，另用可撤销的凭据验证身份。Mac 端凭据通过 `domain.SecretStore` 存入钥匙串。换机或取消配对后，旧凭据应失效。

### 原型验收

- 在另一款录音应用中选择 BlackHole，测量端到端延迟、长时间录音的漂移和断线后的恢复时间。确认停止桥接后不再输出音频。
- [macOS 采集逻辑](../internal/audio/capture_darwin.go) 将 BlackHole 识别为虚拟设备。分别测试自动选麦和手动选麦，避免重复采集或音频回路。
- 在 iPhone Safari 中显示屏幕常亮请求的状态。低电量、锁屏或切换应用后检查音轨，返回前台时重新申请 Wake Lock，必要时提示重连。
- 分别用 USB-C、Lightning 和蓝牙麦克风录音，确认实际输入源。浏览器能列出的设备和可关闭的降噪、回声消除及自动增益选项取决于系统与硬件。

## 实时听写与最终写入

### 已实现的流程

1. [听写控制器](../internal/pipeline/dictation.go) 默认通过引擎无关的 [PauseChunker](../internal/pipeline/pause_chunker.go) 在停顿气口异步分段识别以压低尾段延迟。开启 `LiveStreaming` 后，[流式会话](../internal/pipeline/stream.go) 对实现 `StreamingSTTEngine` 的引擎（如 [Apple Speech](../internal/stt/apple_speech_darwin.go) 与 [sglang-omni](../internal/stt/omni_stream.go)）走原生流式预览，其余引擎自动复用 `PauseChunker` 输出增量预览。详见[推理引擎总览](inference-engines.md)。
2. [悬浮胶囊](../internal/ui/overlay/) 显示滚动字幕。识别引擎可以修正前文，用户也可以按 `Esc` 取消。临时结果留在胶囊里，目标输入框保留原文。
3. 录音结束后取得最终文本，按设置进行 AI 润色，再一次写入。用户可按空格跳过润色。如果焦点变化导致写入失败，可手动复制或补插。

不支持流式识别的引擎仍可在录音结束后处理完整音频。[听写测试](../internal/pipeline/dictation_test.go) 覆盖了临时结果更新、流式失败后回退到整段识别，以及用户取消后不再回退等情况。

### 如果需要在输入框内显示草稿

模拟退格键回删草稿容易误删原文。例如用户说话时移动了光标，或者编辑器自动补全了括号，程序记录的草稿位置就可能失效。反复修改还会干扰撤销历史。终端、富文本编辑器和包含 emoji 的选区尤其需要验证。

若确实需要在输入框内预览，可单独验证 `InputMethodKit` 的预编辑文本（marked text）。输入法可以更新尚未确认的文字，完成后再提交。代价是用户需要安装并启用输入法，还要逐类验证目标应用的兼容性。对于不支持预编辑的控件，保留胶囊预览。
