# Mypeless

Mypeless is a local-first voice input and AI assistant for macOS 13 and later.
It is built in pure Go with MyGo native UI, with zero cgo and zero WebViews.

Mypeless 是一款适用于 macOS 13 及以上版本的本地优先语音输入和 AI 助手。
应用使用纯 Go 和 MyGo 原生界面，零 cgo、零 WebView。

## Features / 功能

| English | 简体中文 |
| --- | --- |
| macOS Dictation-aligned global shortcuts (double-press `Control` / `Fn` / `⌘`, or custom hold/toggle) with optional auto-send after a short silence pause. | 对齐 macOS 系统听写的全局快捷键（连按两下 `Control` / `Fn` / `⌘` 或自定义按住/点按），支持说完停顿自动发送上屏。 |
| Transparent floating Capsule shows live 3-line rolling subtitles, waveform, AI streaming polish, `Space` to skip polish, and manual copy/re-insert recovery if focus changes. | 透明毛玻璃悬浮胶囊实时显示 3 行滚动字幕、波形与 AI 流式润色状态，支持 `Space` 跳过润色，焦点切换导致写入失败时可一键复制或补插。 |
| Six speech engines: live streaming on-device Apple Speech, plus multilingual OpenAI-compatible Whisper, Deepgram, AssemblyAI, Alibaba Cloud, and Volcengine. | 六种语音引擎：Apple Speech 实时流式离线识别，以及支持自动多语言/中英混说的 OpenAI 兼容 Whisper、Deepgram、AssemblyAI、阿里云和火山引擎。 |
| Optional OpenAI-compatible AI polishing with zero-latency local fast-path for clean short phrases. | 可选 OpenAI 兼容模型润色，干净短句自动走零延迟本地快速通道直出。 |
| Pure-LAN WebRTC phone microphone, Mac remote & desktop preview: scan QR (click to enlarge) on the same Wi-Fi (audio, input, and HEVC/H.264 video never leave your LAN) for wireless trackpad, dictation control, live app switcher, media/volume keys, fallback virtual keyboard, on-demand Mac screen streaming with auto quality & iPhone PiP, OLED pure-black mode, and live captions. | 纯局域网 WebRTC 手机麦、Mac 遥控器与远程桌面：同一 Wi-Fi 扫码即连（支持点击放大二维码，音频、操控与 HEVC/H.264 画面绝不出内网），集成无线触控板、语音听写控制、快捷切 App、媒体/音量键、兜底原生虚拟键盘、按需远程看桌面（全自动画质与 iPhone 画中画 PiP）、OLED 纯黑省电与实时字幕。 |
| Local, searchable dictation history, minimalist 3-tab settings, dynamic menu bar icon toggle, and macOS permission onboarding. | 本地可搜索听写历史、3 标签极简设置、菜单栏图标显隐开关与 macOS 权限引导。 |

[iPhone 临时安装指南](docs/iphone-install.md) · 免费个人签名最多有效 7 天，可让 Agent 帮忙安装和续签。

## Setup and privacy / 设置与隐私

Follow the onboarding prompts for Microphone, Accessibility, and Input
Monitoring. Apple Speech also needs Speech Recognition permission and an
on-device model for the selected language. If macOS asks you to relaunch after
granting Input Monitoring, quit Mypeless from the menu bar and open it again.
Enable selected-text context in Settings to use your selection as context for polishing.

按引导授予麦克风、辅助功能和输入监控权限。Apple Speech 另外需要语音识别权限，
所选语言也需要支持设备端模型。如果 macOS 要求在授权输入监控后重新启动，请从菜单栏
退出 Mypeless 再打开。如需将选区用作润色上下文，请在设置中开启选中文本上下文。

Mypeless starts with on-device Apple Speech. If you configure remote providers,
Mypeless sends audio to the chosen speech provider and sends relevant text to
the chosen AI provider for polishing or translation. Polishing can include
selected text when that option is enabled. Dictation history stores transcripts
and processed output, not separate copies of raw selections. Settings, scenes,
and dictation history use SQLite. Provider keys stay in the macOS Keychain.

Mypeless 默认使用设备端 Apple Speech。配置远程服务后，应用会把音频发送给所选
语音服务，并把润色或翻译所需的文本发送给所选 AI 服务。开启选中文本上下文后，
润色请求可能包含选区。捕获的选区不会作为独立内容写入听写历史。
设置、场景和听写历史存放在本地 SQLite，服务密钥保存在 macOS 钥匙串。

SQLite 默认位置 / Default SQLite path

```text
~/Library/Application Support/Mypeless/mypeless.db
```

Set `MYPELESS_DB_PATH` to override the database path for development or testing.
开发或测试时可以用 `MYPELESS_DB_PATH` 指定其他路径。

## CLI and AI diagnostics / 命令行与 AI 排查

Open **Settings → AI Config → Local Agent CLI** to ask your own agent
to check settings, copy instructions or copy a redacted report. The macOS app includes the CLI.
Keep Mypeless open to check its live permissions, microphones and shortcuts.

在 **设置 → AI 配置 → 本地 Agent CLI** 点击「让 AI 检查配置」，也可以把「复制排查指令」
得到的内容发给自己的 AI。如果 AI 无法操作本机，可用「复制脱敏报告」。macOS 应用自带 CLI，
保持应用运行就能检查实际权限、麦克风和快捷键监听。

```sh
mypeless=/Applications/Mypeless.app/Contents/MacOS/Mypeless
"$mypeless" doctor --json
"$mypeless" schema --json
"$mypeless" config set stt.language=zh-CN autoStopOnSilence=true --dry-run
```

Local checks omit secrets and dictation history. Only explicit service tests
contact speech or AI providers and may incur charges. See the [CLI guide](docs/cli.md).

本地检查不输出密钥或听写历史。只有显式的服务测试会发起语音或 AI 服务请求，可能产生费用。
详见[命令行使用指南](docs/cli.md)。

## Build and package / 构建与打包

Run from the repository root on macOS with Go 1.27.3.
请在 macOS 上安装 Go 1.27.3，并在仓库根目录运行。

```sh
CGO_ENABLED=0 go test -count=1 ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go build ./...
./scripts/package-macos.sh
```

`./scripts/package-macos.sh` builds and signs `Mypeless.app` and a `.zip`
archive (plus the auto-update `.tar.gz` and manifest when updater signing is
configured) under `build/darwin-<arch>/` using a valid Apple codesigning
certificate (resolved in order: `CODESIGN_IDENTITY`, gitignored `.codesign.local`,
`~/.config/mypeless/codesign.env`, then Keychain auto-detection for
`Developer ID Application` → `Apple Development` → `Mac Developer`),
and verifies code signing, non-ad-hoc status, entitlements,
bundle metadata, and binary linkage. Set `BUILD_DMG=1` to also build a `.dmg`.
Ad-hoc signing is disabled by default so local upgrades preserve macOS TCC
permissions (set `ALLOW_ADHOC_SIGN=1` only for throwaway CI builds).

For public distribution without macOS Gatekeeper warnings, sign with a
`Developer ID Application` certificate and notarize:

1. Store your notarization credentials in the macOS Keychain (never commit
   Apple IDs, passwords, or signing identities to git):
   ```sh
   xcrun notarytool store-credentials "mypeless-notary" \
     --apple-id "<apple-id>" --team-id "<team-id>" --password "<app-specific-password>"
   ```
2. Configure `.codesign.local` (gitignored) or `~/.config/mypeless/codesign.env`:
   ```sh
   CODESIGN_IDENTITY="<Developer ID Application SHA-1 or name>"
   NOTARY_PROFILE="mypeless-notary"
   ```
3. Build, notarize, staple, and validate:
   ```sh
   RELEASE_SIGN=1 NOTARIZE=1 ./scripts/package-macos.sh
   # or: make macos-release
   ```
   `./scripts/release-macos-github.sh` accepts the configured Apple Development identity by default and publishes the signed `.zip` (uploading `.dmg` too only if present). Set `NOTARIZE=1` or `RELEASE_SIGN=1` to require Developer ID and notarization.
4. Verify Gatekeeper trust locally with `com.apple.quarantine` (simulating a
   browser download):
   ```sh
   cp build/darwin-arm64/mypeless-*-arm64.zip /tmp/test-mypeless.zip
   xattr -w com.apple.quarantine "0081;$(uuidgen);Safari;" /tmp/test-mypeless.zip
   rm -rf /tmp/test-mypeless && mkdir -p /tmp/test-mypeless
   ditto -x -k /tmp/test-mypeless.zip /tmp/test-mypeless
   xcrun stapler validate /tmp/test-mypeless/Mypeless.app
   spctl -a -vv /tmp/test-mypeless/Mypeless.app
   ```

执行 `./scripts/package-macos.sh` 会自动读取本机签名配置（优先级：`CODESIGN_IDENTITY`
环境变量 → 未入库的 `.codesign.local` → `~/.config/mypeless/codesign.env` → 钥匙串
自动匹配 Apple 签名证书：`Developer ID Application` → `Apple Development` →
`Mac Developer`）打包 `Mypeless.app` 与 `.zip` 到 `build/darwin-<arch>/`（如需 `.dmg`，
传入 `BUILD_DMG=1`），并校验非 ad-hoc 签名（默认禁止 ad-hoc 与未显式指定的自签证书，
避免本机升级后 macOS 权限重授）、权限声明、应用元数据和二进制链接。下载后解压 `.zip`，
将 `Mypeless.app` 拖入「应用程序」即可。

如需对外分发并避免 macOS Gatekeeper 拦截，必须使用 `Developer ID Application`
证书签名并完成 Apple 公证：

1. 将公证凭据存入本机钥匙串（严禁将 Apple ID、密码或签名身份写入 git）：
   ```sh
   xcrun notarytool store-credentials "mypeless-notary" \
     --apple-id "<apple-id>" --team-id "<team-id>" --password "<app-specific-password>"
   ```
2. 在 `.codesign.local`（已 gitignore）或 `~/.config/mypeless/codesign.env` 中配置：
   ```sh
   CODESIGN_IDENTITY="<Developer ID Application 证书 SHA-1 或名称>"
   NOTARY_PROFILE="mypeless-notary"
   ```
3. 执行发布签名与公证装订：
   ```sh
   RELEASE_SIGN=1 NOTARIZE=1 ./scripts/package-macos.sh
   # 或: make macos-release
   ```
   `./scripts/release-macos-github.sh` 默认支持本机配置的 Apple Development 证书，发布同签名 `.zip`（仅当存在 `.dmg` 时一并上传）。设置 `NOTARIZE=1` 或 `RELEASE_SIGN=1` 时，发布前必须通过 Developer ID 签名与公证检查。
4. 本地模拟浏览器下载 `com.apple.quarantine` 验收：
   ```sh
   cp build/darwin-arm64/mypeless-*-arm64.zip /tmp/test-mypeless.zip
   xattr -w com.apple.quarantine "0081;$(uuidgen);Safari;" /tmp/test-mypeless.zip
   rm -rf /tmp/test-mypeless && mkdir -p /tmp/test-mypeless
   ditto -x -k /tmp/test-mypeless.zip /tmp/test-mypeless
   xcrun stapler validate /tmp/test-mypeless/Mypeless.app
   spctl -a -vv /tmp/test-mypeless/Mypeless.app
   ```

See [AGENTS.md](AGENTS.md) for contributor guidance, [docs/inference-engines.md](docs/inference-engines.md) for ASR/LLM engine architecture and evaluations, and
[CHANGELOG.md](CHANGELOG.md) for release notes. Mypeless adapts English and
Simplified Chinese UI text from OpenTypeless. See [LICENSE](LICENSE) for
the MIT license and attribution.
