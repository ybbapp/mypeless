# Changelog

## v0.1.1

Bug fixes for settings persistence on macOS. 修复 macOS 设置保存相关问题。

- Fall back to a per-user `LaunchAgents` plist when macOS `SMAppService` rejects ad-hoc signed bundles for Launch at Startup. 修复 ad-hoc 签名应用开启「开机自启」时 `SMAppService` 报错导致设置保存失败的问题，自动回退到用户级 `LaunchAgents`。
- Normalize friendly shortcut key names (`a`/`A`, `space`, `1`, `return`, `f1`–`f20`, arrow keys) in hotkey configuration and auto-re-enable timed-out `CGEventTap` instances. 快捷键支持常见键名与大小写自动规范化，并自动恢复超时的键盘事件监听。
- Surface the concrete error reason in the settings save error toast instead of a generic failure message, and keep default `stt.*` credential keys aligned when switching cloud STT providers. 保存失败弹窗展示具体错误原因，切换云端 STT 提供商时自动同步默认凭据 Key。

## v0.1.0

First macOS release. 首个 macOS 版本。

- Dictate into the active app with a global push-to-talk shortcut, including Fn. A floating Capsule shows waveform and progress. 支持 Fn 等全局按键听写，悬浮胶囊显示波形和进度。
- Ask about selected text and get a streamed answer. Copy, replace, or insert the result. 选区问答支持流式回答，答案可复制、替换或插入。
- Choose on-device Apple Speech, OpenAI-compatible Whisper, Deepgram, AssemblyAI, Alibaba Cloud, or Volcengine. 可选设备端 Apple Speech 或五种可配置的语音服务。
- Connect an OpenAI-compatible model for polishing and translating, with custom scenes and per-app style rules. 可连接 OpenAI 兼容模型进行润色和翻译，支持自定义场景及应用风格。
- Manage local history, vocabulary, and correction rules. Import or export dictionaries and keep provider keys in Keychain. 支持管理本地历史、词汇及纠错规则，词典可导入导出，密钥保存在钥匙串。
- Use the menu bar to control recording and open Ask, history, or settings. Includes permission onboarding, English and Simplified Chinese UI, and launch-at-login settings. 菜单栏可控制录音并打开 Ask、历史和设置，提供权限引导、中英文界面和登录时启动设置。
