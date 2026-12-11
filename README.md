# Mypeless

Mypeless is a local-first voice input and AI assistant for macOS 13 and later.
It is built in pure Go with MyGo native UI, with zero cgo and zero WebViews.

Mypeless 是一款适用于 macOS 13 及以上版本的本地优先语音输入和 AI 助手。
应用使用纯 Go 和 MyGo 原生界面，零 cgo、零 WebView。

## Features / 功能

| English | 简体中文 |
| --- | --- |
| Hold a global push-to-talk shortcut to dictate. The default is Fn, and bindings are configurable. | 按住全局快捷键听写，默认使用 Fn，也可以修改绑定。 |
| The floating Capsule shows a live waveform and recording, transcription, and output status. | 悬浮胶囊实时显示波形、录音、转写和输出状态。 |
| Six speech engines: on-device Apple Speech, OpenAI-compatible Whisper, Deepgram, AssemblyAI, Alibaba Cloud, and Volcengine. | 六种语音引擎：Apple Speech 离线识别、OpenAI 兼容 Whisper、Deepgram、AssemblyAI、阿里云和火山引擎。 |
| An OpenAI-compatible model can polish or translate dictation, with reusable scenes and per-app style rules. | OpenAI 兼容模型可润色和翻译听写内容，支持复用场景和按应用设置风格。 |
| Keep a local, searchable dictation history. | 支持可搜索的本地听写历史。 |
| The menu bar opens or hides the main window, controls recording, and opens history, or settings. Onboarding guides you through the macOS permissions. | 菜单栏可显示或隐藏主窗口、控制录音，以及打开历史或设置。首次使用有 macOS 权限引导。 |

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

## Build and package / 构建与打包

Run from the repository root on macOS with Go 1.27.3.
请在 macOS 上安装 Go 1.27.3，并在仓库根目录运行。

```sh
CGO_ENABLED=0 go test -count=1 ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go tool mygo build
```

MyGo produces an ad-hoc-signed `Mypeless.app` and a disk image under
`build/darwin-<arch>/`. Open the DMG and drag the app to Applications.
For a local build that also verifies the signature, disk image, bundle
metadata, and binary linkage, run `./scripts/package-macos.sh`.

MyGo 将使用临时签名（ad-hoc signing）的 `Mypeless.app` 和磁盘映像写入
`build/darwin-<arch>/`。打开 DMG 后可将应用拖入「应用程序」。
执行 `./scripts/package-macos.sh` 可在本机打包后一起检查签名、磁盘映像、
应用元数据和二进制链接。

See [AGENTS.md](AGENTS.md) for contributor guidance and
[CHANGELOG.md](CHANGELOG.md) for release notes. Mypeless adapts English and
Simplified Chinese UI text from OpenTypeless. See [LICENSE](LICENSE) for
the MIT license and attribution.
