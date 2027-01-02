# Changelog

## Unreleased

## [0.3.230] - 2027-01-02

- 桌面端手机自动更新新增免 Xcode 无头 iOS 自签引擎（保留既有 Xcode Pro 路径零破坏）：通过按需下载并经 Ed25519 验签的轻量 Rust Sidecar（`mypeless-ios-helper`，独立通道 `ios-helper-v1`）支持在未安装 Xcode 的 macOS 与 Windows 上直接登录 Apple ID（含 2FA）、自动裁剪为宿主与键盘组件并保留共享钥匙串配置，实现 USB / Wi-Fi 自动重签与 7 天续期。
- Windows 主机端新增手机自动更新与免 Xcode 绑定卡片，支持检测 Apple 设备连接服务并在缺失时一键引导安装。
- 桌面端内置纯 Go 二进制 plist 与 CMS 描述文件解析，移除免 Xcode 路径对 `plutil` / `security` 等外部系统工具的依赖。

## [0.3.229] - 2027-01-02

- 修复桌面端手机自动更新在 7 天免费签名过期或没有可用描述文件时卡在候选发现的问题；兼容历史 `personal.<hex>` 个人安装 Bundle ID，避免额外占用免费账号的 3 个 App ID 名额。

## [0.3.228] - 2027-01-01

- 修复 iPad 横屏、分屏和缩放桌面模式下右侧边缘滚动缺失的问题。
- 修复桌面内置 `mobiledeploy` 在默认 CommandLineTools 环境下的部署问题：自动探测 `Xcode.app` 的 `DEVELOPER_DIR`，正确判定已配对空闲设备在线，并为旧版 `devicectl` 安装回执提供兜底核验。

## [0.3.227] - 2027-01-01

- 修复 iOS 未签名 IPA 清洗将词库内容和 ARM64 十六进制常量误判为设备 UDID 的问题。

## [0.3.226] - 2027-01-01

- 修复 iOS 未签名 IPA 清洗时读取 Apple 描述文件标识符前缀的问题。

## [0.3.225] - 2027-01-01

- 桌面端新增独立移动部署模块 `internal/mobiledeploy`，支持清洗并发布 GitHub 未签名 iOS IPA、用本机证书自动重签并按 Provisioning Profile 裁剪扩展、在锁屏保护下自动续签 7 天有效期，以及通过 `devicectl` / `adb` 定时静默安装到托管设备。
- iOS 和 Android 支持从系统分享菜单发送内容，分别通过 `MypelessShare.appex` 和 `ACTION_SEND` / `ACTION_SEND_MULTIPLE` 接收分享，电脑端通过 `share-focus-v1` 严格按焦点投递。
- macOS 新增纯 purego 显示器控制 `internal/displayctrl`，支持定向开关、仅剩一块屏幕时调暗以防锁死、原生 / DDC / 软件亮度、锁定 ColorSync ICC 描述文件、HiDPI 分辨率变更 15 秒自动回滚，以及 BetterDisplay 风格的精简卡片和托盘恢复入口。
- 修复 macOS 自动多麦在尝试唤醒非默认的连续互通 iPhone 麦克风时，按下快捷键会阻塞 2–10 秒的问题。

## [0.3.224] - 2027-01-01

- iOS 和 Android 键盘将按键热区延伸到键间空隙和键盘边缘，减少漏按。
- 多指快速交替打字时，键盘按手指按下的顺序输入字符。

## [0.3.223] - 2027-01-01

- iOS 和 Android 键盘支持在顶部栏内直接润色文本，使用分段按钮切换润色风格。
- 修复 iOS 键盘润色控件与锚点重叠的问题。

## [0.3.222] - 2027-01-01

- **万象 366 MiB `.gram` 纯 Go 多核读取与统计校准蒸馏（`lm-zh.pack`）**：实现纯 Go 多核 Darts-clone 读取器与统计校准蒸馏管线，产出 62.00 MiB `MLM1 v1` 零格式破坏升级包（140K unigrams / 6.29M bigrams / 2.57M trigrams），经典 20 句零回归。
- **本机环回快速 LLM 自动发现与私有 `✦` AI 整句候选**：新增仅限 `loopback` 的本地 oMLX / Ollama 自动发现（`Qwen3.5-2B-4bit` 实测 164ms p50 / 209ms p95，默认 `enable_thinking: false` 与防御性 `<think>` 清理），即使在 Codex 主引擎配置下也能驱动局域网私有 `✦` AI 整句候选。
- **全平台 4 路并发流式词库同步**：桌面端（Go）、iOS（`TaskGroup`）与 Android（4 线程池）全面升级为 `base-zh` + `base-en` + `assoc-zh` + `lm-zh` 4 路并发流式词库同步。
- **iOS Swift 3-gram LM 热路径提速 >4× 与跨平台原生基准测试**：优化 iOS `LanguageModelPack` 与 `PinyinDecoder` 热路径（增量解码 p95 从 `2.96ms` 降至 `0.70ms`，60/60 句与 Kotlin 100.00% 完全一致），并新增跨平台原生基准脚本 `scripts/bench-ime-lm.sh`。

## [0.3.221] - 2027-01-01

- **离线零拷贝 `mmap` 3-gram 语法语言模型（`MLM1` / `lm-zh.pack`）**：通过向后兼容的 `optional_packs` 清单分发 ~42.8 MiB 语法模型包，iOS / Android 双端落地 Viterbi 2/3-gram 回退打分，iOS `.appex` O(1) 头部校验打开且零脏内存占用。
- **Mac 外部词库导入与局域网领域词库实时同步**：支持导入搜狗 `.scel`、RIME `.dict.yaml`、`.txt`/人名表生成 `MPY1` 用户领域词库包，新增局域网 `/api/compute/ime/domains/*` 同步接口，Mac 新学热词与用户词包变更通过防抖 `ime-updated` 推送即时下发手机。
- **移动端统一拼音词库状态卡片与强制同步 UI**：展示词库层级（`tier`）、O(1) 词条总数、语言模型 / 个人词库 / 领域词包状态徽章与零术语提示，支持一键「立即同步」强制拉取最新词库。
- **局域网私有 `✦` AI 整句候选**：新增 `POST /api/compute/ime/predict` 与 Compute Proxy 链路（跳过 Codex 与慢推理模型），内置 250ms 防抖、1200ms 超时与 3 次熔断保护，双端候选栏 #2 位防闪烁 + 120ms 防误触保护并自动写入本地 `UserLexiconStore` 学习。
- **解耦词库发布流水线与桌面端 24 小时自动刷新**：提供 `make ime-publish-packs`（`ime-packs-latest` + `--latest` 桥接）独立发布词库资产，桌面端支持 24 小时周期自动刷新最新词库包。

## [0.3.220] - 2027-01-01

- **修复终端多模态图片粘贴剪贴板竞态并新增文件 URL 快速路径**：为终端/Herdr 图片粘贴增加剪贴板保持屏障（`900ms`/`1200ms`）与 `public.file-url` + `public.png` 快速路径，消除 `No image or video found in the clipboard` 与多图连续粘贴错位问题，并加固 `PasteFile` 终端粘贴链路。
- **新增独立离线设备更新队列**：在 `scripts/offline-updater/` 提供按新加坡时间非节假日夜间窗口（20:00–10:00 SGT）调度的离线设备更新队列，支持 `release`/`dev` 渠道及带校验的 `hc`/`ssh` 推送脚本。

## [0.3.219] - 2027-01-01

- **修复 iOS 独立键盘润色按钮对齐与比例**：修复 `[✦]` AI 润色按钮在 `idleContainer` 中重复叠加 `topY`（+6pt）导致的垂直下坠错位与底边溢出，抽取 `TopStripButtonGeometry` 并新增三按钮同坐标系对齐不变量守卫单测，同时微调星标光学比例与圆角。
- **修复双端润色无变化时的操作条与手势状态**：修复 iOS/Android 独立键盘显式文本润色返回与原文相同文本时润色方向操作条被隐藏的问题（改为展示「已润色」+ `[精简 | 结构化 | 丰富]` 一键原地换方向重润），并加固 `[✦]` 长按与轻点手势状态切换。

## [0.3.218] - 2027-01-01

- **双端修复 OOV 词首音节召回**：修复不在词库的词或人名（如 `zhongyuge`）首音节单字被双音节前缀覆盖的问题，完整召回全部同音单字并支持逐字拼出后自动学习。
- **根治 iOS 独立键盘截屏返回空白框与半截拼音断续**：已提交外部大词库改 O(1) header 轻量校验、禁 `.appex` 内下载大包、新增 `didReceiveMemoryWarning` 与生命周期几何自检；截屏返回同文档 30s 快照无缝恢复，不匹配则显式清僵尸下划线。
- **修复 iOS 照片选择弹框遮挡与音频恢复**：修复 iPhone 上照片选择弹框贴底压住语音底栏的问题，统一相册/相机关闭自动恢复音频引擎，并补充后端 `ErrNoSpeech` 结构化日志。
- **手机独立键盘新增 AI 润色方向选择**：iOS / Android 键盘 `[✦]` 轻点默认自然润色，长按顶条原地选择精简 / 结构化 / 丰富，润色后 6 秒内支持复用原稿一键换方向重润（指令仅进 `userPrompt` 尾部，保留 LLM KV Cache）。

## [0.3.217] - 2026-12-31

- **移除 App 内置输入多余语音按钮**：移除 App 内置输入栏及 iPad 全屏内置键盘态的多余语音按钮，精简输入区域操作路径。
- **双端内置键盘对齐独立系统键盘**：iOS 与 Android 内置键盘全面复用 `TopStripView`/`TopStrip`（`embeddedMode` 隐藏重复主机状态点，保留左工具抽屉按钮、右薄荷绿「语音输入」胶囊与触控板提示条）及工作台抽屉（剪贴板/常用语/单手模式/数字键盘/收起键盘），点击语音胶囊通过 `voiceStart` 一键进入原生语音输入。

## [0.3.216] - 2026-12-31

- **Mac 远控 ASCII 直注绕过中文输入法**：`typeRemoteText` 对普通可打印 ASCII 切为 `virtualKey=0 + CGEventKeyboardSetUnicodeString`，避免被 Mac 中文/搜狗/微信输入法拦截，同时严格保留锁屏、安全密码输入框与修饰键组合的硬件虚拟键码路径。
- **移除移动端重复小号拼音行**：彻底移除 iOS/Android 内置键盘候选栏上方与 Go 输入栏重复的小号拼音行（及系统键盘常规宿主下的冗余小字），释放候选栏满高，并将拼音串内移光标实时竖线承接到 Go 大号蓝色拼音条中。

## [0.3.215] - 2026-12-31

- **移动端瘦身种子词库**：移动端安装包默认内置 ~2.8 MiB 离线兜底种子词库（全单字 + ~2.2 万高频词 + 7.5K 英词 + 4.5K 联想），显著瘦身 Android APK 与 iOS IPA。
- **PC 局域网与云端完整大词库分发**：PC 端自动维护完整 415K 词库并通过局域网 HTTP（`/api/compute/ime/packs/*`，支持 Bearer 鉴权 + `Range` 断点续传 + `ETag`）秒级同步给手机；GitHub Release 同步提供完整词库资产供 Mac 与手机在非计费 Wi-Fi 下按需兜底。
- **双端流式校验与原子热切**：iOS 与 Android 新增 64 KiB 流式 SHA-256 校验、`Range` 断点续传与安全 `mmap` 原子热切（iOS 兼容 App Group 免完全访问与个人签名双容器，损坏自动回退种子包）。

## [0.3.214] - 2026-12-31

- **双端拼音预编辑串内移光标与局部修改**：支持 iOS 与 Android 在拼音预编辑串内移动光标与局部编辑——长按空格触控板可串内逐字移光标，紧凑拼音条显示蓝色竖线光标并支持点击定位。
- **宿主输入框原子同步与防误清**：分别通过 iOS `setMarkedText` 与 Android `beginBatchEdit + setComposingText + setSelection` 原子同步预编辑串与光标位置，并防止串内点击误清预编辑状态。

## [0.3.213] - 2026-12-31

- **双端键盘零静默吞键与底部/边缘窄带吸附**：消除 iOS 底部切换键静默丢键及 Android 键盘缝隙死区，补齐底部与边缘窄带吸附，确保贴边和缝隙点击可靠落键。
- **Android 内置键盘多指触控修复与字符键滑动迟滞锁定**：修复 Android 内置键盘多指并发触控丢键问题，并引入字符键滑动迟滞锁定，抑制快速连打时的键位抖动。
- **中文分词符热区保护与拇指 Y 偏 + 拼音缝隙加权优化**：保护中文分词符热区避免误触，同时引入拇指 Y 轴偏移补偿与拼音下一键缝隙加权，提升双端打字命中精准度。

## [0.3.212] - 2026-12-31

- **波形美化、内嵌停顿翡翠绿珠与移动端视觉 AGC**：升级胶囊语音波形渲染并内嵌停顿翡翠绿珠反馈，同时为 iOS / Android 端增加视觉自动增益控制（AGC）。
- **iOS 键盘 `mmap` 零拷贝、双端无锁 COW 词库与清脆点击手感**：iOS `MPYFile` 切换为 `mmap` 只读映射，Android `PinyinPack` 改为零拷贝映射；双端落地无锁 COW 异步 `UserLexiconStore`（Android 补齐隐藏/销毁自动落盘）、去队头阻塞异步解码、80ms 点击余韵与分层线性触感反馈。
- **双端同构拼音 1 字母强容错与 `n/l` 模糊音**：iOS / Android 同步支持断点 QWERTY 邻键纠错、词中与多键修复、`n/l` 模糊音匹配及前缀缓存加速。
- **基础词库扩容至 41.5 万词与个人词库 512 KiB**：`base-zh` 扩展至 41.5 万词并补充 1,200 现代高频词底表；个人词库上限扩至 2,000 词 / 512 KiB，双端包校验与传输队列缓冲同步对齐。

## [0.3.211] - 2026-12-31

- **iPhone 舒适自适应缩放与高清流保障**：移动端远控默认启用零黑边舒适阅读自适应缩放，并保障高分屏 Retina 3200 高清流清晰度。
- **个人词库内联/无引号标签注释解析与脏词无损自愈**：完善词库 Markdown 对内联与无引号标签注释的解析，并支持历史被污染词条的无损自愈。
- **Android 独立输入法全面屏手势安全下巴**：为竖屏全面屏手势导航模式下的 Android 独立输入法增加 48dp 底部安全下巴，防止误触系统手势条。
- **iOS 独立与内置键盘弹起首帧闪跳修复**：消除 iOS 独立系统键盘与 App 内置键盘弹起时的首帧尺寸变化与闪跳。

## [0.3.210] - 2026-12-30

- **修复移动端「满屏」未填满与缩放状态丢失**：满屏自适应上限放开至 8× 并向上取整、同步 `Draw` 真实可视区，16:9 / 21:9 / 32:9 四边严格零黑边；切键盘与切其他 App 回到前台时完整记住并自动还原缩放状态。
- **规范移动端弹窗与安全区定位**：将「传图/文件」重构为底部 ActionSheet（不再隐藏 App/TouchBar 闪跳）；修复 iOS `PhotoPicker` 安全区与软键盘偏移、`hostDropdown` 顶距与最大宽度（360pt）、画质菜单右上贴按钮及 HUD 安全区留白。
- **对齐 iOS App 内置键盘与独立系统键盘**：字母键统一改为 `.regular` 清爽字重；内置键盘关闭 `showInlinePreedit` 消除双重拼音行并恢复 46pt 满高候选条、对齐蓝色主动作键与全屏深色主题，并收口与上方输入栏的衔接缝。

## [0.3.209] - 2026-12-30

- **移动端远控放大体验三项打磨**：① 放大跟随鼠标改为「安全区推屏」（首次进入居中，中央 50% 舒适区移鼠标背景纹丝不动，推近四边 25% 按需平推、跳出视野自动拉回），消除晃头感；② 倍数按钮默认改为「满屏 / Fit」（按当前可视区与桌面分辨率自动铺满零黑边，旋转/切屏自动重算），再点才循环自定义固定档位；③ 移除左上角遮挡 Mac 菜单栏的悬浮还原胶囊，直接复用 4 套布局既有「缩放」按钮在放大态切为「还原」一键回 1×。

## [0.3.208] - 2026-12-30

- **修复手机切前后台或重进远控看屏黑屏超时（`stream_timeout`）**：在主机端 `screenTrack` 持久化 RTP 序列号与单调 90kHz 时间戳时钟，避免同一 WebRTC 连接/SSRC 下多次 `stop → start` 触发 SRTP 重放保护窗口与 ROC 失步静默丢包。

## [0.3.207] - 2026-12-30

- **手机远控满屏本地视口放大与鼠标居中跟随**：以本地视口放大和鼠标居中自动跟随完全替代悬浮放大镜，放大态下视口随光标平滑居中，交互更直接连贯。
- **修复 Android 高通机型远控绿屏与 1080p60 丢帧花屏**：协商标准 YUV420 格式并补充 UV 回退诊断；丢帧时触发 PLI 门控，解码器先 drain 输出再送入输入，并采用 NV12 UV 批量拷贝。
- **文档整理**：新增 `docs/inference-engines.md` 推理引擎台账，并清理过期 `oMLX` 引用。

## [0.3.206] - 2026-12-30

- **停顿自动分段与「出稿方式」精简**：默认开启停顿分段提速；设置收拢为单一「出稿方式：说完快出｜边说边写」，配套迷你动效与胶囊预识微点柔扫；Codex Harness 录音启动即静默预热，并打通手机端算力与字幕同步。
- **专业词多标签智能打标与场景加权**：支持多标签按需打标与自动学习打标，识别热词按当前场景权重排序取 Top-100。
- **macOS 26+ 系统 ANE 常驻双模引擎**：Apple Speech 升级为常驻 `SpeechAnalyzer` ANE 守护进程，录音开始即静默预热，降低首字延迟。
- **修复手机遥控麦波形平底与电平并发隐患**：波形 RMS 映射改为感知 dBFS 曲线，并串行化双麦电平发送。

## [0.3.205] - 2026-12-30

- **Mac 端界面与信息架构全面打磨**：侧边栏精简为 4 项（首页 / 词库与规则 / 语音与模型 / 系统与设备），历史记录与 AI 助手从首页直达全宽二级页；消除 7 处重复配置、4 个错位项与 3 处命名冲突；升级 AI 助手守护总览与最近改动摘要、历史记录筛选/日期分组/原文词级对比与一键记为纠错；解除 UI 100 词截断，开放全量热词归属分类与 203 条纠错映射管理。
- **鼠标摇晃截屏连拍与防误触倒计时**：摇晃进入 6 秒防误触倒计时，截完第 1/2 张自动递进续期至 10 秒 / 15 秒并保留当前语音内容与缩略图继续连截；支持右键、Esc 与胶囊顶部状态条随时退出且不打断录音。
- **移动端远控画面本地视口缩放与放大镜解耦**：双指捏合与放大态滑动仅作用于手机本地画面（不再穿透触发 Mac 放大镜或远端滚轮）；开启放大镜时框内按下锁定精细比例拖拽；4 套布局统一保留独立「缩放」与「2.2×」按钮，并在缩放或偏移后于左上角浮现一键「还原」胶囊。

## [0.3.204] - 2026-12-30

- **社交回复（`social_reply`）清晰度与结构优化**：内置提示词、默认种子与多语言描述重定优先级为「通顺、通畅、简洁 > 自然社交口吻 > 明确分点允许结构化」。
- **Live Canvas 终稿跨段接缝扫描**：`final=true` 改为「尾段优先、兼顾全文接缝」，并在存在精确跨段重复时注入只读诊断提示（不误伤正常中文叠词，完整保留 `final=false` 保护）。
- **`styleExamples` 质量守卫**：过滤失败/跳过、超长无标点粘连、口吃重复及低信噪比历史样本，阻断不良风格正反馈放大。
- **修复 iOS 键盘顶栏语音胶囊文字空白 Bug**：修复 `TopStripView` 在模式切换与快速动画竞争下 `voiceTitleLabel.alpha` 卡死为 `0` 导致「语音输入」文字消失的问题。

## [0.3.203] - 2026-12-30

- **正式版 Debug 模式长按入口与全量动态门控**：设置页长按产品 Logo 10 秒可进入或切换 Debug 模式，全量调试入口与诊断能力改为动态门控。
- **修复 Live Canvas `final=false` 吞前文 (#1822)**：避免中间流式结果误发 `replace_all` 覆盖已确认内容。
- **焦点恢复体验优化**：切回原 App 短等重取焦点 token 免弹小胶囊；恢复卡补齐「插回 X」直达操作。
- **场景生效规则预览与一键 AI 调整**：AI 维护后展示合并生效规则 Prompt、`AI 刚调整` 徽标与一键「让 AI 调整」入口。
- **Capsule 图片占位对齐 Codex**：统一多模态图片占位展示与视觉标记行为。
- **移动端设置页品牌头 Logo 与双网卡直连竞速修复**：设置页顶部展示品牌头 Logo；根治双网卡 `host/prflx` 抢跑，诊断明细展示命中候选对。
- **微信 4.1.7 输入兼容修复**：修复微信 4.x 不暴露 `AXFocusedUIElement` 时的盲贴/盲打输入路径。

## [0.3.202] - 2026-12-29

- **Qwen3-ASR 自适应静音阈值与退出保底**：引入会话级自适应静音阈值，根治安静麦克风长录音尾段截断与误重跑；收紧缩减保护阈值，并修复退出顺序与 `partial` 兜底保留。
- **跨平台 `SIGHUP` 守护**：捕获并记录 `SIGHUP` 信号，防止 GUI App 在终端断开等场景下被静默终止。
- **在线主机版本号与能力兼容微标**：主机列表拉取 `caps` 与版本号并基于 `CompareSemver` 做兼容检测，展示极简微标；补齐 DNS-SD 增量版本发现。

## [0.3.201] - 2026-12-29

- **纯鼠标本体轮廓外发光与菜单栏偏移校准**：摇晃鼠标待机态改为纯 macOS 系统光标本体轮廓外发光（移除圆点与扩散波纹），并消除 macOS 菜单栏高度限制导致的窗口偏移，实现 ±0.0pt 精确对齐。
- **精简底栏遥测文案**：移除桌面胶囊与移动端字幕底栏中易混淆的实时率 `(0.11×)` 括号显示。
- **局域网/直连吞吐 P1 优化与瓶颈诊断**：双端 WebRTC ICE UDP/SCTP 缓冲提升至 4MB，诊断包调整为 1152B 防拆包并拓展 120M 阶梯测速；HTTP 测速升级为 1GiB 4 并发流并补充链路瓶颈诊断提示。

## [0.3.200] - 2026-12-29

- **多模态拍照 / 相册附件联动 Mac 听写**：移动端新增原生拍照与相册选择面板，自动修正方向与 JPEG 归一化，并同步关联至 Mac 端语音听写多模态上下文。
- **摇晃鼠标零灰幕框选与视觉锚定**：去除全屏灰底遮罩，支持 60fps 跟随光标的光晕波纹提示、连续 3 次未消费自动静音、`[img_N]` 图文锚定与交错图片粘贴。
- **远程桌面画质与直连路由全面升级**：按终端物理分辨率自动分档并新增调试诊断测速；优先选择最快多 IP 直连路径（RFC 8445 ICE `localPreference`，保留二层直连优先级）；配置 GCC 启动 BWE 与 `NoOpPacer`，修复自适应码率锚点、24fps `rtpAssembler` 超时与大 IDR 帧平滑；修复 Android HEVC Main10 绿色花屏（禁用 Main10 并严格校验 8-bit NV12）。
- **独立左下角恢复 Dock 与胶囊体验打磨**：新增左下角恢复 Dock 并移除易误触的全局取消快捷键；优化 STT 模型显示名与麦克风名称展示；待机麦克风在非主控端 15 分钟自动释放。
- **稳定性修复**：使用 `proc_pid_rusage(RUSAGE_INFO_V4)` 精确读取 macOS `phys_footprint`；修复 Android `PluginHost.context` 编译与待机音频恢复。

## [0.3.104] - 2026-12-25

- **修复 macOS 120Hz 光标查询内存泄漏**：补齐缺失的 AutoreleasePool，消除长时间远程桌面会话下的严重内存暴涨。
- **根治 `s.remote.mu ↔ encoder.close` AB-BA 死锁**：消除编码器关闭与会话锁互等导致的设备长时间显示离线与连接堆积。
- **修复移动端回前台「离线状态粘滞」**：回前台立刻清理陈旧离线缓存并重探主机、重置长退避；`pingOne` 禁用 Keep-Alive 避免复用死连接；`watchHosts` 感知 IP 变更并即时切换。
- **有界并发多平台发布与多设备部署**：新增有界并发多平台 Release 构建与多设备并发部署脚本。

## [0.3.103] - 2026-12-25

- **远程桌面 Tailscale 与 ICE-TCP 兜底**：支持 Tailscale / CGNAT 网段直连并补齐 WebRTC ICE-TCP 回退，改善跨网与复杂网络下的画面连接稳定性；修复 `screen.start` 丢失 `transport` 字段导致新客户端无法出画的问题。
- **iOS 零拷贝 120Hz、HEVC Main10 与本地独立光标**：桌面流接入 `native.Texture` 真零拷贝渲染与 HEVC Main10 自动降级，分离本地独立光标减少拖拽延迟，并完善无画面时的 OSStatus 诊断与提示。
- **macOS VideoToolbox 回调稳定性修复**：将 VideoToolbox 回调彻底解耦为独立 Go worker，修复回调重入导致的闪退与双重锁死锁；同步加固 Android 解码端（超长帧卡死恢复、起始码与 Main10 探测）。
- **灵动岛安全区适配与独立 Live Activity 实时活动**：新增 `MypelessLiveActivity.appex` 扩展与灵动岛全量布局适配，语音与连接状态可在锁屏/灵动岛实时展示。
- **手机关闭桌面自动恢复竖屏**：远程桌面退出后自动解除横屏锁定并防止物理横握回弹，保持日常单手操作体验。
- **键盘连续快打手感与开麦提速**：优化 iOS / Android 键盘连续快速点击响应与开麦反馈，减少漏键与重复震动。
- **浏览器 Host 场景规则**：支持按浏览器站点 Host 匹配独立 Prompt 与规则，并实时校验输入格式。
- **语音摇晃圈选视觉上下文与异步 OCR**：支持摇晃鼠标触发光效圈选抓图，结合 Vision ANE 异步 OCR 与多模态带图理解提升语音编辑准确率。
- **Android 自动检查更新**：新增 Android 应用内自动检查更新与签名更新清单支持。

## [0.3.102]

- **修复 `sglang-omni` 与插件供应商实时字幕预览与静音 502**：共享麦/后台麦实时预览 STT 改为统一走控制器路由，修复 `sglang-omni` 与供应商插件下实时字幕预览消失及开头静音 502 问题。
- **扩展 Mac NDJSON 阶段协议与跳过润色**：输出 `transcribing` / `rawText` / `polishing` / `aiModel` / `polished` 阶段事件，支持跳过润色时即时取消 LLM 请求。
- **iOS 与 Android 手机键盘方案 B 内联语音流**：说话与润色期间通过原生内联 `markedText` / `composingText` 平滑逐字跳入目标输入框；语音顶栏对齐电脑胶囊，展示阶段色点、正式模型徽标、0ms 一键跳过润色、6 秒「已润色 · 用原稿」微条与切框/选区冲突清爽恢复条。

## [0.3.101]

- **Apple Watch WebSocket 实时流式推送**：手表开麦后实时流式推送 PCM，驱动完整桌面声浪、流式字幕、Live Canvas 与打字机纸页，并支持去重与降级兜底。
- **输入法候选栏与整句 DP 容错打磨**：候选条防闪动，支持左右滑动和大热区展开按钮；补齐光标上下文联想、半选连输、快打防误触，以及 iOS / Android / Go 三端整句 DP 容错。
- **手机本地自学习词库与双向回流**：手机端持久化自学习个人词库，并通过 WebRTC 增量回流至电脑端个人词库。
- **抬手就说连续仰角检测优化**：改用连续仰角 `pitchDeg`，相对回落 ≥18° 保持 300ms 自然停录，减少误停与漏停。

## [0.3.100]

- **默认语音引擎升级为 `sglang-omni`**：移除 oMLX 依赖并默认启用 `sglang-omni` 流式语音识别，既有本地模型支持零下载无缝迁移。
- **声明式供应商插件与极简配置中心**：新增 13 套供应商模板，配置中心收敛为清晰的 3 个 Tab 布局，并加入本地能力清单引导。
- **多机发现与 6 位配对复用**：改进多机发现与 6 位配对码复用，并补齐桌面与移动端对应组件。
- **Luna 64k 上下文防误回收与 Agent 多轮会话历史**：上下文阈值提升至 64k 以避免过早回收，新增多轮 Agent 会话历史记录视图。
- **打字机纸页长段可编辑悬浮窗**：新增纸页风长段编辑悬浮窗，支持分轮追加、实时编辑与润色后一键提交。
- **流式增量 Finish 与 LLM 按需重放**：支持流式增量收尾和按需 LLM 重放，缩短松键等待时间。
- **iOS 键盘顶栏修复与一次激活后台语音通道**：修复顶栏异常展示，打通主 App 一次激活后台音频会话保活后键盘直发语音的通道。
- **iPhone 听筒模式与字幕防重排修复**：改进听筒按钮与抬起说话检测，修复字幕渲染重排闪烁问题。

## [0.3.009]

- **Apple Watch 抬腕听写与 Mac 桌面胶囊联动**：抬腕开麦立刻点亮桌面胶囊（Apple Watch 聆听中…），音频上传后同步展示转写、润色和上屏进度；没有输入框焦点或注入失败时自动落剪贴板并弹桌面恢复条，手表温和提示「已复制到 Mac」，历史记录准确区分 `inserted` / `copied` / `failed`。
- **Apple Watch 模块化多组件表盘**：新增「模块专业 / Ultra / 极简」3 套表盘与 5 套主题色，中部支持 4 选 1 宽组件（Mac 实时连接与最近听写卡 / 今日听写活跃柱状图 / 本周日历与农历 / 专注倒计时），底部支持 8 选 3 圆形仪表（电量环 / 一键听写 / Mac 延迟 / 今日听写计数 / 倒计时 / 日历 / 秒针弧 / 世界时钟），适配息屏常亮与捏两下手势。
- **iOS 与 Android 输入法输入框内预编辑**：启用 `setMarkedText` / `setComposingText` 下划线预编辑，输入的拼音直接显示在宿主输入框光标处，候选栏更舒展，避免双写和跨输入框残留。

## [0.3.008]

- **备选模型与故障切换升级**：备选槽位选择 Codex 时支持独立指定模型与思考强度，主模型选任意方案后均可自由配置同/跨服务商备选；修复说明文字裁切，并让 Live Canvas 冷却时同步跟随活跃备选模型。
- **iOS 键盘拉起即刻秒打**：本地随包词库抢先预热，Keychain、剪贴板、词库同步与路由探测移出主线程与 `PinyinWorker` Actor，消除刚拉起等待远程连接无法打字的问题。
- **拼音词库质量与易拼错容错大幅提升（iOS / Android / Go 三端对齐）**：修复多音字低频古音劫持（`di`/`fou`/`liao`/`hu`/`na`/`he`/`gei`）与 2 字母英文、繁体污染，融合 `libime-lm` 真实二元转移概率，新增前后鼻音、平翘舌、ü、换位、重键及漏字邻键容错（如 `yingai`→应该、`zidao`→知道、`nhiao`→你好、`womne`→我们、`shenem`→什么、`buhaoyis`→不好意思）。
- **Apple Watch 直装与版本核验**：改为 `devicectl` 直接安装嵌入的 `MypelessWatch.app` 并核验版本，修复 Watch App 安装失败问题。

## [0.3.007]

- **iOS 26 Liquid Glass 通透材质与 Android 键盘适配**：Android 键盘适配底部导航栏融色与顶部圆角衔接；App 设置页新增 4 档键盘高度调节（紧凑 / 标准默认 / 加高 / 特高）并实时同步到键盘。
- **Mac 悬浮胶囊焦点交互打磨**：说话或润色期间切换窗口后，可一键点「↩ 回到原应用」；普通听写切换窗口自动跟随插入；胶囊改为紧贴内容宽度，并精简恢复条为「已复制 · ⌘V 粘贴」+「插回原应用 / 插入当前」。
- **全端统一模型正式名与服务商显示**：统一按 `Model Name · Provider Name` 展示，空间紧凑时自动隐藏服务商。
- **Codex 语音听写瘦身与两阶段提速**：Live Canvas 精简为单 `subtitle_patch` 工具并开启 live `EarlyExit`；非自纠松键直走瘦身纯文本精排；支持静态 System Prompt Prefix 缓存、按句动态词库召回、0-turn 预热空线程池与 `direct_polish` 异步清理 Live Canvas；≤65 字已润色干净的单意句 0ms 直接提交。

## [0.3.006]

- **iOS 与 Android 键盘 v3 布局、上滑标点与 2×4 功能抽屉**：通透画布配浮起顶栏（「🎙 语音输入」白胶囊 + `✨` AI 润色圆钮，与剪贴板链接/自动填充胶囊自适应）；底行改为 `[123] [，/。] [空格] [中⇄英] [发送/确认]`，`[，/。]` 轻点逗号、上滑句号；中文未组字保留 `⇧` Shift，拼音组字中切换分词符 `'`；语言感知 `123` 页直达全角高频标点，英文补齐句首自动大写与双击空格出句号；抽屉复用顶栏并改为 2×4 大卡片（双端锁定高度零跳动）。
- **iOS 键盘接入系统词典（`UILexicon`）**：纯内存读取系统「文本替换」短语与通讯录人名（不落盘、不上传、密码框自动禁用），抽屉「常用语」支持一键上屏。
- **修复 iOS 键盘点「设置」闪退**：修复 responder 链误调 `UIWindowScene` 导致的崩溃，改为安全跳转并补齐宿主 App `mypeless-remote://keyboard-settings` 深链直达。
- **免审批自动同步个人词库**：移除 Mac 弹窗审批与 6 位校验码流程，已配对控制手机连接电脑后自动静默同步个人常用词库，设置页保留极简「立即同步 / 清除个人词库」。

## [0.3.005]

- **iOS 键盘自动填充协同与智能布局**：识别用户名、邮箱、短信验证码（`oneTimeCode`）、银行卡、手机号等输入框；顶栏居中提供一键切换胶囊，拉起系统键盘自动填充，验证码框检测到剪贴板数字时改为「粘贴验证码」直贴。数字、电话和验证码框自动切 3×4 大按键数字盘（锁定竖屏 262pt / 横屏 198pt）；邮箱、网址和用户名框临时切英文，不覆盖中文偏好。
- **Android 键盘原生 Inline Autofill 与智能布局**：启用 API 30+ `supportsInlineSuggestions` 与无障碍支持，用原生 Slate 胶囊在顶栏显示 Bitwarden、Google 密码、系统密码本和短信验证码建议。密码框出现建议时只保留安全胶囊，禁用语音、AI、剪贴板和拼音，离开后恢复高度（锁定竖屏 266dp / 横屏 208dp）；数字、电话和日期时间框自动切 3×4 数字盘，邮箱、网址和密码框临时切英文并保留中文偏好，短数字剪贴板显示「粘贴验证码」。

## [0.3.004]

- **Android 键盘高度修复**：通过 `IMELayoutSpec.kt` 与 `onMeasure`、`onEvaluateFullscreenMode`、`onComputeInsets` 锁定竖屏 266dp / 横屏 208dp，解决键盘占满全屏。
- **iOS 键盘候选行磨砂修复**：禁用 iOS 26+ Liquid Glass 自动附加在键盘 `UIScrollView` 上的 `UIScrollEdgeEffect`，并修复预编辑行 1pt 重叠。
- **CLI 对齐 Mac 完整润色流程**：新增 `dictate`、`listen`、`transcribe`，默认走运行中 Mac 应用的完整自动润色管线（含场景、Profile、词表、Codex 与 API），保留 `--no-polish` 和 `--raw`。
- **Apple Watch 图标与设置页修复**：补齐 1024×1024 不透明 `AppIcon` 与打包守卫；Watch 设置页改为读取 iPhone 同步的设备列表，移除 Bonjour 转圈查找，并双端加固 `WCSession` 同步可靠性。
- **跨端局域网「查找设备」互发现**：支持 Mac ↔ Windows DNS-SD 注册与浏览，以及 Mac/Windows ↔ iPhone/Android 双向互发现（`NWBrowser`/`NsdManager` + `/api/discovery/announce` 短时局域网报到）；Watch 只读 iPhone 同步。

## [0.3.003]

- **桌面端修复**：Canvas 支持口头自纠和回溯删除指令并清除口令本身，对齐自然标点断句；松键 `BeginFinal` 会抢占旧中间轮并给予 4.5–6 秒终稿预算；修复 `~/.mypeless/scenes/dev_agent.md` 被静默降级为 `polish` 的问题，补齐 `dev.herdr.app` 等开发工具别名；修复 `scripts/build-windows.sh` IME 资源目录并对齐 `codexrpc` 版本号。
- **移动端输入法 v2（iOS 与 Android）**：重写整面多指触摸引擎，开启 Rollover、0ms 声震与键帽气泡，移除主线程每键 SHA-256 瓶颈，Android 消除 Shift 重建视图吞键。键盘改为 44pt/44dp 单栏动态复用（总高分别压至 262pt / 266dp），支持自由滚动候选条与 5 列网格展开并移除左右翻页；新增空格长按 340ms 滑移光标与剪贴板快速粘贴胶囊（iOS 16+ 默认零弹窗 `UIPasteControl`）。
- **双语科技大词库（`ime/v2`）与动态领域包**：升级至 `base-zh.pack`（309,784 词，含科技配额）、`base-en.pack`（72,373 词，支持英文补全纠错与混输）及 `assoc-zh.pack`（360,000 条跨词 Bigram 联想）；电脑端按习惯推荐领域包清单，通过共享 Keychain 传给 iOS 扩展按需下载，Android 落盘 `noBackupFilesDir`。

## [0.3.002]

- **长语音流与完整录音重放**：修复 oMLX 重放检查点退化、90 秒滑窗丢前缀和浅拷贝竞态。Omni 换流支持静默重连，Canvas 不再吞尾。历史页新增「播放核对」和「重新识别」，保留完整无损 CAF 录音。
- **Codex Agent 与缓存**：按单轮 32000 上下文水位轮转会话，补齐早退 usage 对账、用量落库和缓存诊断日志。内置场景模板并支持 `IgnoreGlobal`，松键终稿按场景整理。修复 HUD 状态覆盖，常驻显示 `Codex · GPT-6 Luna`。
- **手机中文拼音输入法与词库同步**：离线构建 AOSP 65105 词基础词包 `base-zh.pack` 和 `readings.tsv`。桌面端通过加密 WebRTC 同步个人词库，iOS 和 Android 键盘新增中文拼音整句、联想和候选栏。
- **手机端与网页审美重塑**：统一深浅 Slate 色板与圆角层级，主语音键独占实心品牌蓝，去掉多余嵌套描边与底部冗余版本号；原生端收敛为单排顶栏并对齐双态切换高度。
- **说话手势轻引导与远程 `Cmd+Tab` 切换器**：主语音键新增「长按说话 / 单击持续说话」双行微提示与首次轻气泡（上滑渐变玫红取消，单击青绿呼吸环锁定）。长按左右滑可调用 macOS `Cmd+Tab` 系统切换器（360ms 触发、46px 步进、上滑取消，带心跳超时与断连防卡键释放及磨砂 HUD）。

## [0.3.001]

- **词库与 AI 助手**：黄牌标记可疑词，红牌拒绝误收词。重复点击有保护，自动整理会记住你的拒绝。侧栏可打开助手，独立悬浮窗显示进度，支持撤回整理和设置定时弹窗。
- **听写与润色**：实时字幕可边说边校准。打开语音缓冲窗后，可以分几次说完，回到目标应用再发送。AI 润色设置合并到一张卡片，Codex 可自动选模型、复用上下文。
- **本地识别与上屏**：新增 sglang-omni，改进音频处理和粘贴结果检查。oMLX 只停止由应用启动的进程。历史记录按本地时间显示，区分三种润色状态。
- **手机、网页与手表**：手机和网页可从顶部切换设备，语音区增加大回车键。Apple Watch 随 iOS 应用安装，可同步已配对的 Mac。
- **macOS**：首次设置可拖动应用图标授权、试用手机麦克风。安装包改用签名 ZIP。

## 0.3.0

macOS 版内置命令行，可检查听写配置并预览修改。iOS 键盘在把令牌或音频发到局域网地址之前，先确认对端持有配对密钥；可在多台已配对 Mac 间选择，并流式显示显式 AI 润色。

- **macOS 命令行 (`docs/cli.md`)**: 用 `doctor --json` 检查听写配置、权限、麦克风和服务设置，用 `config set --dry-run` 预览修改。设置中的「让 AI 检查配置」和「复制排查指令」可引导用户自己的 AI 助手排查问题。
- **局域网路由核验 (`internal/phonemic/compute.go`, `internal/mobileapp/`)**: 新增路由证明。手机在多地址或缓存 IP 上先核对证明，再发送 Bearer 令牌或音频，避免打到过期地址。键盘可发现并切换已配对的 Mac。
- **键盘显式润色与流式结果 (`internal/pipeline/remote_compute.go`, `internal/mobileapp/ios/`)**: 键盘可对当前文本做显式 AI 润色；主机按 NDJSON 推送增量。未配置模型时明确失败，不再静默返回原文。实时预览沿用词库提示。
- **主机地址刷新 (`internal/phonemic/signaling.go`)**: 信令保持期间每 5 秒刷新局域网地址，即使 WebRTC 候选未变也会更新。
- **Agent 流式日志 (`internal/agentcli/`)**: 按步骤合并思考与回复增量，避免流式输出被拆成碎片。

## 0.2.9

首次启动按权限分步引导，开场改为短暂动效并跟随系统语言；听写不再提供录音中的「立即上屏」，只在润色阶段保留「跳过润色」。iOS 键盘预览区加大，网页桌面可多档缩放，本地 Agent 配置更不容易配错或失联。

- **macOS 权限引导与开场 (`internal/ui/`)**: 首次启动按缺失权限分步引导，侧边栏持续提醒未授权项；去掉静态欢迎页，改为约 1 秒开场动效。界面默认跟随系统语言，不支持的语言回退英文。引导未完成时强制把主窗口拉到前台。
- **引导页词库与快捷键 (`internal/ui/onboarding_vocabulary.go`)**: 引导补上本地 Agent 自动整理专业名词与词库的步骤，听写快捷键直接复用设置页组件。
- **去掉录音中「立即上屏」**: 桌面、Web、Android 与 iOS 主 App 不再在录音中提供「立即上屏」，统一只保留说完、进入润色后的「跳过润色」。
- **iOS 键盘预览区 (`internal/mobileapp/ios/MypelessKeyboard/`)**: 原生键盘升级为 280pt 多行可滚动预览区，交互与多端对齐。
- **网页实时桌面缩放 (`web/stream/`)**: 支持 1–4× 多档、步进与捏合缩放；切换屏幕比例时画中画画框自适应。
- **本地 Agent CLI 与启动入口 (`internal/agentcli/`, `internal/ui/`, `internal/profile/`)**: 测试、整理与排障反馈显示在触发按钮旁；未安装的 Agent 不再出现在选择列表；多设备同步时跳过已在其他 Mac 完成的整理周期。设置里默认展开「启动时隐藏主窗口」与「显示菜单栏图标」，并在两者同时关闭时提醒可能失联。

## 0.2.8

连续语音不再中途断流，长语音的实时字幕与润色更稳，云端润色与 Agent 费用可在历史里看清明细，iOS 原生键盘重做为自适应深浅色界面，移动端设备标识更易辨认。

- **连续语音防断流 (`internal/mobileapp/`, `internal/phonemic/`, `internal/pipeline/`)**: 同一设备的 WebRTC 信令重连会保活正在进行的听写而不是重新开始；CallKit 与音频路由切换后自动恢复采集；识别结束前校验电平，避免静音误判提前收尾。
- **长语音实时字幕与润色修复 (`internal/stt/omlx_stream.go`, `internal/pipeline/live_polish.go`, `internal/llm/openai.go`)**: 修正长句（>12s）流式识别的失配回放，接缝处不再丢字或被吞；快速听写会补提尾音；过滤大模型输出中的异常括号标记。
- **API 费用估算与历史明细 (`internal/pricing/`, `internal/agentcli/usage.go`, `internal/ui/settings_usage.go`)**: 云端润色与 Agent 文档整理在历史中展示费用估算，内置离线参考价，多模型请求按部分分别合计。
- **iOS 原生 UIKit 键盘升级 (`internal/mobileapp/ios/MypelessKeyboard/`)**: 重做为自适应深浅色的原生界面，语音状态有明确视觉反馈；键盘听写优先共享主 App 正在使用的音频流，不再抢麦；输入框安全实时预览转写结果。
- **移动端设备标识优化 (`internal/mobileapp/device_name*.go`, `internal/mobileapp/android/DeviceName.kt`)**: iOS 显示可读机型名，Android 显示设备名并去掉重复机型；电脑端遇到重名设备会附加短 ID 后缀，列表更精简。

## 0.2.7

- 修复语音识别多麦竞态与听写生命周期稳定性问题，识别中断后可恢复。
- 根治悬浮胶囊与界面高频闪烁，音频电平不再带动整页重绘。
- 重构 iOS 语音键盘，支持免跳转听写与新界面。
- Android 安装包瘦身至约 9.1 MB。

## 0.2.6

- 启动时静默检查更新，更新准备就绪后在 macOS 菜单栏显示提醒。
- 首页连接手机后保留配对二维码，设置页也可直接扫码。桌面显示连接数和控制设备，控制权交接时自动切换到控制设备收音。
- 手机端输入或粘贴有效配对链接或房间码后自动连接。

## 0.2.5

Fix upgraded clients sending oMLX speech to the wrong local port. v0.2.2 保存的 oMLX 配置没有 `omlxMode`，v0.2.3 起空模式不会走托管服务，请求落到默认的 8000 端口。升级时补写模式，空模式且未填写地址时按托管服务连接。

- **Legacy oMLX mode migration (`internal/storage/sqlite.go`, `internal/domain/settings.go`, `internal/stt/omlx.go`)**: On startup, backfill `omlxMode` for oMLX settings saved before the field existed. An empty mode with no endpoint becomes `managed`; an explicit endpoint becomes `external`. Recognition uses the same rule, so upgraded clients reach the managed server instead of whatever is listening on port 8000.

## 0.2.4

Direct LAN cached-IP fast-connect with automatic cloud signaling fallback for mobile clients and macOS/Windows hosts. 客户端本地缓存每个配对 ID 的局域网 IP 列表，重连时优先局域网直连握手（无需绕行云端信令），连不上时无缝自动回退原有云端 API 查询并刷新本地 IP 缓存。

- **Direct LAN WebRTC Signaling on macOS & Windows (`internal/phonemic/lan_signal.go`, `internal/phonemic/compute.go`)**: Added authenticated `/api/lan/ws` direct signaling on the host LAN listener (running on both macOS and Windows), reusing full Ed25519 challenge-response verification, device approval, and multi-device control handoff.
- **Cached LAN IP List & Happy-Eyeballs Fast Connect (`internal/mobileapp/client.go`, `internal/mobileapp/app.go`)**: Mobile clients now persist all valid LAN IPs (`ConnectedIP` prioritized first + deduplicated `LocalIPs` + port) per paired host ID. Reconnects race cached LAN IPs directly in parallel (~20–80ms handshake) and fall back immediately on fast refusal or after a 450ms stagger window to the original cloud signaling endpoint, automatically refreshing the local IP list when the host's IP changes.

## 0.2.3

Local AI managed oMLX server & Markdown dictation profiles, Mac LAN Compute API for iOS/Android system keyboards, CallKit + proximity sensor audio routing, Apple System Microphone Modes, sculpted multiline composers with icon-first UI, fast parallel WebRTC handshake, macOS-parity 3-line rolling captions on mobile, and cross-device dictation interrupts. 托管式本地 AI（oMLX）与 Markdown 听写配置、面向手机系统输入法的 Mac 局域网算力接口、iOS 通话保活 + 距离传感器贴耳息屏/远场开放切换、苹果系统收音模式与键盘一键引导、全端不规则多行输入框与并行快速握手、移动端对齐 macOS 的三行平滑字幕以及跨端 Esc/热键打断。

- **Managed Local AI (oMLX), Settings v2, Markdown Profiles & Usage Dashboard (`internal/stt/`, `internal/profile/`, `internal/agentcli/`, `internal/ui/`)**: Integrated managed oMLX runtime with shared `~/.omlx/models`, 4-tab Settings v2, structured `~/.mypeless/` Markdown profiles with encrypted iCloud sync, local Agent CLI maintenance with diffs and cost estimation, History usage/cost dashboard, adaptive noise-floor streaming VAD (preventing low-gain CallKit/Bluetooth mics from dropping live captions), and stabilized live polish with spoken-correction capsule feedback.
- **Mac LAN Compute API & Native iOS/Android System Keyboards (`internal/phonemic/compute.go`, `internal/pipeline/remote_compute.go`, `internal/mobileapp/`)**: Added authenticated LAN HTTP compute endpoints (`/api/compute/{ping,polish,dictate}`) reusing Mac STT, personal vocabulary, scenes, and AI polish while persisting history on Mac without desktop injection; added paired Mac selector, guided keyboard onboarding (iOS direct Settings jump + Android IME settings/picker), iOS `MypelessKeyboard.appex` (shared Keychain, no paid App Groups needed), and Android `MypelessIME`.
- **iOS CallKit Keep-Alive, Continuous Proximity Sensor & Apple Microphone Modes (`internal/mobileapp/ios/RemoteInput.swift`)**: Added CallKit + Dynamic Island keep-alive with continuous proximity monitoring (auto screen-off & near-field earpiece capture when brought to ear, auto screen-on & open wide-band capture when held away), native Apple Microphone Mode picker (`AVCaptureDevice.showSystemUserInterface(.microphoneModes)`), and preserved wildcard Keychain access group across builds.
- **Sculpted Multiline Composer, Icon-First UI, Fast Handshake & Caption Parity (`web/stream/`, `internal/mobileapp/`)**: Unified Web and mobile multiline composers with bottom-right embedded `📎` attachment + `↑` send actions, icon-first toolbars, native iOS/Android file & screenshot drag-and-drop, parallel WebRTC + Trickle ICE handshake, and macOS-parity 3-line smooth rolling captions on mobile.
- **Cross-Device Dictation Interrupt (`internal/hotkey/`, `internal/pipeline/`)**: Mac `Esc` now cancels and Mac dictation hotkeys now stop/commit recordings started from the phone or capsule UI.
- **Strict oMLX Port Detection & Live Progress (`internal/stt/omlx_setup.go`, `internal/ui/omlx_panel.go`)**: Prevented non-oMLX services on port 8000 from causing false positives and added live installer/model-download progress bars.

## 0.2.2

Built-in local **oMLX** open-source speech recognition with automatic detection, official macOS installer & model downloader, multi-device remote control handoff, improved dictation polishing, and Windows/Android release packaging. 内置本机 **oMLX** 开源语音识别（自动检测、官方包一键安装配置与实测推荐模型）、多端遥控无缝接管、听写润色与词库学习优化，以及 Windows/Android 完整发布包。

- **Local oMLX Open-Source STT & Guided Setup (`internal/stt/omlx*.go`, `internal/ui/omlx_panel.go`, `scripts/install-omlx.sh`)**: Added `oMLX` as a first-class local speech provider (keeping Apple Speech as zero-dependency default while recommending oMLX for privacy, local Apple Silicon speed, and ~78% lower benchmarked CN-EN error rate). Auto-detects existing local oMLX servers, launches stopped installs, runs an official macOS DMG download/install/start/model-download flow when absent, provides a one-click AI assistant setup prompt, showcases three benchmark-verified models (`Qwen3-ASR 1.7B (4bit + 词库)`, `Qwen3-ASR 0.6B (8bit)`, `SenseVoiceSmall`), and lets users choose any other installed or custom oMLX STT model.
- **Multi-Device Remote Control Handoff & Mobile Keep-Alive (`internal/phonemic/`, `internal/mobileapp/`, `web/stream/`)**: Added host-controlled multi-sender routing with 3-second exclusive control handoff, iOS idle background keep-alive, mobile captions and file transfer, and standby input guards.
- **Dictation Polish & Vocabulary Guardrails (`internal/pipeline/`, `internal/stt/`)**: Improved app-context and revision adaptation during AI polish and hardened automatic vocabulary learning.
- **Windows NSIS Installer, Android APK & Download Portal (`scripts/build-windows.sh`, `scripts/build-android.sh`, `web/stream/`)**: Added signed Windows NSIS setup installer with auto-update manifests, Android APK build pipeline, dark/light web theme toggle, and a scannable QR download portal (`/dl`).

## 0.2.1

Automated GitHub Releases packaging & signed update pipeline, complete update archives including `mypeless-speech-helper`, and visible version displays across CLI, desktop, web, and mobile.

- **Signed Update Archives with Speech Helper (`scripts/package-macos.sh`, `scripts/sign-update-manifest.go`, `scripts/release-macos-github.sh`)**: Re-packs and re-signs `mypeless-<version>-darwin-arm64.tar.gz` and `update-darwin-arm64.json` after embedding `mypeless-speech-helper`, and automates atomic GitHub Release publishing.
- **In-App & CLI Version Visibility**: Shows version info in CLI (`--version`), macOS sidebar & Settings About card, Windows title bar, Web pairing/remote pages, and mobile app.

## 0.2.0

Multi-platform expansion, Mac-grade adaptive trackpad physics & haptics, multi-host cluster routing, personal vocabulary auto-learning, iCloud sync, system proxy support, and silent background auto-updates. 多端扩展、类 Mac 自适应触控物理与震动反馈、多主机集群划边跨屏、个人语音词库自动学习、iCloud 多设备同步、系统代理自动适配与后台静默更新。

- **Adaptive Mac-Grade Trackpad & Main-Page Update Notices (`web/stream/`)**: Replaced manual sensitivity sliders with screen-adaptive nonlinear acceleration, sub-pixel accumulation, ballistic coasting with Touch-to-Stop, haptic/visual feedback cues, and prominent main-page web update & desktop compatibility banners.
- **Background Auto-Updater & Compatibility Checks (`internal/updater/`, `internal/ui/`)**: Automatically checks and downloads signed GitHub Releases updates in the background, then surfaces one-click "Restart to update" prompts in the main window header and menu bar tray.
- **Windows Host & Multi-Host Cluster (`internal/native/*_windows.go`, `cmd/mypeless-win/`, `internal/cluster/`)**: Added cgo-free Windows remote host support, authenticated LAN Hub-Spoke cluster routing, 2D screen topology edge-crossing, clipboard sync, and a native 2D cluster panel.
- **Native iOS & Android App (`cmd/mobile/`, `internal/mobileapp/`)**: Added a MyGo native GPU UI mobile client with Taptic/system haptics, gyroscope/gravity pointing host switching, and native WebRTC control.
- **Personal Vocabulary Auto-Learning & iCloud Sync (`internal/stt/`, `internal/sync/`)**: Automatically learns mixed-language terms and `raw → processed` confusion corrections, feeds them into STT hints, AI polish prompts, and short-text fast-path output, and merges across devices via iCloud Drive.
- **OS System Proxy Support (`internal/native/sysproxy*.go`)**: Desktop clients now respect macOS System Settings and Windows WinINET proxies (HTTP/HTTPS/SOCKS5 + bypass rules) while retaining automatic direct fallback for signaling.

## v0.1.9

Redesigned Mypeless brand identity across the macOS app icon, menu bar status icon, in-app sidebar/onboarding badges, and LAN companion web page. 全新重绘 Mypeless 品牌视觉图标，覆盖 macOS 应用主图标、顶部菜单栏图标、应用内徽标与局域网手机麦页面。

- **1024×1024 macOS App Icon (`icon/app.png`)**: Replaced the generic 512×512 equalizer icon with a crisp 1024×1024 obsidian anodized macOS squircle featuring a folded platinum/titanium "M" emblem, an interlaced glacier-mint harmonic sine wave, and a sculpted `!` capsule/dot mark aligned to the wave's natural upward release. 全新绘制 1024×1024 深曜石质感 macOS 规范圆角图标，融合折面双色几何「M」、交织冰青绿正弦声波与顺势衔接波形的极简「!」麦囊光标标志。
- **Anti-Aliased Retina Menu Bar Icon (`internal/ui/tray.go`)**: Replaced the blocky pixel-drawn tray microphone with a 4×4 supersampled SDF anti-aliased 32×32 monochrome template `M!` emblem for macOS Light and Dark menu bars. 菜单栏模板图标升级为 4×4 超采样抗锯齿 32×32 单色 `M!` 标志，深浅色菜单栏下皆清晰利落。
- **Unified In-App & Web Brand Marks (`internal/ui/`, `web/stream/public/mic.html`)**: Updated the sidebar header, onboarding badges (with a shared obsidian `brandBadge` rendered in full multi-tone vector colors via `ui.Image`), and mobile web `.brand-mark` SVG to match the new `M!` wave mark. 统一更新主界面侧边栏、引导页品牌徽标（采用原色矢量渲染适配浅深双色主题）与局域网手机麦页面品牌图标。

## v0.1.8

Reliability fixes for Apple Speech continuous dictation across pauses, iPhone bookmark/Home Screen pairing URLs with dynamic Mac device titles, and automatic signaling proxy fallback. 修复 Apple Speech 长听写停顿后前文被清空、iPhone 收藏/主屏幕书签丢失房间 ID 与设备标题，以及代理失效导致局域网信令连不上的问题。

- **Apple Speech Pause-Safe Streaming & Auto-Rollover (`internal/stt/`)**: Added segment-timestamp stitching (`SFTranscription.segments`) and transparent `SFSpeechAudioBufferRecognitionRequest` rollover so pausing mid-dictation no longer wipes previously recognized text when Apple Speech starts a new segment, emits an empty callback, or ends early with `isFinal` / error `1110`. 新增基于 `SFTranscription.segments` 时间戳的流式分段拼接与静默自动续接，听写中途停顿后再继续说不再被 Apple Speech 清空前文。
- **Mobile Bookmark / Home Screen URL Preservation & Dynamic Mac Titles (`web/stream/`)**: Removed hardcoded `start_url: "/mic"` and static app names from `manifest.webmanifest`, canonicalized active pairing URLs to `/m#<id>`, and dynamically updated `document.title` and `apple-mobile-web-app-title` to `Mypeless · <Mac Name>` upon receiving `host-info` (cached per Mac in `localStorage` with a quick-reconnect "Saved Macs" list on the pairing view). 移除 `manifest.webmanifest` 中写死的 `/mic` 与固定标题，规范化链接为 `/m#<id>` 并按连上的 Mac 设备名动态更新页面与主屏幕标题（`Mypeless · <设备名>`），未配对页同时新增「已连接过的 Mac」快捷重连列表。
- **Automatic Direct Signaling Fallback (`internal/phonemic/signaling.go`)**: When dialing the signaling WebSocket fails while an environment proxy is configured, automatically retry once with a direct (no-proxy) transport so stale or broken local proxy env vars no longer block QR pairing. 当环境代理配置失效导致信令 WebSocket 建连失败时，自动直连重试一次，避免异常代理环境变量阻塞扫码配对。

## v0.1.7

Pure-LAN remote Mac desktop viewer with HEVC/H.264 auto-negotiation, automatic adaptive quality/frame-rate, and iPhone Picture-in-Picture (PiP), plus click-to-enlarge QR lightbox and macOS 14+ app-switching fix. 新增纯局域网远程播放 Mac 桌面（HEVC 优先自动回退 H.264、全自动自适应画质与跳帧、iPhone 画中画 PiP），同时新增二维码点击放大浮层并修复 macOS 14+ 后台切 App。

- **Remote Mac Desktop Streaming & iPhone PiP (`internal/screen/`, `internal/phonemic/`, `web/stream/`)**: Added pure-`purego` `ScreenCaptureKit` + `VideoToolbox` hardware encoding (`CGO_ENABLED=0`, zero cgo, zero external deps) with automatic **HEVC (H.265)** negotiation and transparent **H.264** fallback (respecting negotiated H.264 Level macroblock limits). Built a zero-config 4-tier automatic quality and frame-rate adapter (`1600p@30` → `1280p@24` → `960p@18` → `720p@12`) driven by incremental drop telemetry, RTT, and RTCP PLI without false downgrades on static screens, plus cached-frame instant IDR refresh on PiP/keyframe requests. Mobile web adds a one-tap "Desktop" toggle with compact in-page preview, standard + iOS WebKit system PiP (auto-collapsing preview to restore the full trackpad), fullscreen, automatic data-only fallback for older Mac clients, and Mac-side live "Sharing Desktop" status with one-click stop and optional on-demand Screen Recording permission. 新增纯 `purego` 的 `ScreenCaptureKit` + `VideoToolbox` 硬件编码（零 cgo、零新增依赖），自动优先协商 **HEVC（H.265）** 并透明回退 **H.264**；内置零配置 4 档全自动画质与动态跳帧控制（静屏不误降档、请求关键帧/进 PiP 立即重编缓存帧防黑屏）；手机端新增一键「桌面」预览、系统画中画 PiP（进入 PiP 自动折叠页内预览还回完整触控板）、全屏、兼容旧版 Mac 客户端的纯数据通道自动回退，以及 Mac 端「正在共享桌面」指示条、一键停止与按需录屏权限入口。
- **Click-to-Enlarge QR Code Lightbox (`internal/ui/phone_mic.go`)**: Made the LAN phone mic QR card clickable with subtle hover lift and spring-animated `320×320` centered `DialogBase` lightbox (showing Mac hostname/LAN IP, Copy Link, and live Refresh QR), auto-closing the moment the phone connects or stops waiting. 二维码卡片支持悬停微浮起与点击弹出 `320×320` 弹性居中大码浮层（含主机名/IP、复制链接与实时刷新），手机扫码连上或停止等待时自动收起。
- **macOS 14+ Background App Switching Fix (`internal/native/remote_darwin.go`, `internal/phonemic/remote.go`)**: Fixed phone app-switcher activation on macOS 14–27 by replacing deprecated `NSApplicationActivateIgnoringOtherApps` with `unhide` + `NSWorkspace.openApplicationAtURL:configuration:completionHandler:` (falling back to `AXFrontmost` + `AXRaise` for multi-instance/URL-less apps) and adding a 200ms post-switch app list refresh. 修复 macOS 14+ Cooperative Activation 下后台切 App 失效问题，改用 `NSWorkspace` 激活已有实例（辅以 `AXFrontmost`/`AXRaise` 兜底）并增加切换后 200ms 状态刷新。

## v0.1.6

Pure-LAN Mac remote control (wireless trackpad, dictation controls, app switcher, media/volume keys, and fallback virtual keyboard) built on top of the existing LAN WebRTC phone microphone. 基于纯局域网 WebRTC 手机麦新增「局域网 Mac 遥控器」（无线触控板、手机端语音听写控制、快捷切 App、媒体/音量键与兜底虚拟键盘）。

- **Wireless Trackpad & Gesture Engine (`web/stream/`, `internal/native/`)**: Added an unordered, zero-retransmit `input` DataChannel (60Hz frame coalescing) driving speed-adaptive relative cursor movement with multi-display nearest-point clamping, single-tap left click, double-tap, tap-and-drag with automatic button release on disconnect/disable, two-finger right click, smooth pixel scrolling (`CGEventCreateScrollWheelEvent2`, natural scroll toggleable), and a right-edge volume strip. 新增无序零重传 `input` 通道（60Hz 合并帧），支持速度自适应光标移动与多屏防空洞裁剪、单击/双击、轻点按住拖拽（断连或关闭开关自动松键防卡死）、双指右键、像素级平滑滚动（可切换自然滚动）及触控板右侧边缘滑动调音量。
- **High-Frequency Remote Controls & Live App Switcher**: Added a compact one-screen mobile remote workspace (`100dvh`) with live dictation controls (`start` / `stop` / `cancel` / `skip-polish` synced with `canSkipPolish` and live captions), quick blind-tap keys (`Enter`, `Backspace`, `Esc`, `⌘Z`), Spaces/Mission Control (`⌃←`/`⌃↑`/`⌃→`), pure-`purego` macOS media/volume keys (`play-pause`, `vol-up`, `vol-down`, `mute`), and a live horizontal switcher for running foreground GUI apps. 重构手机端一屏盲操遥控界面，集成语音听写主键与字幕「跳过润色」联动、高频编辑/返回键、桌面与 Mission Control 切换、纯 `purego` 系统媒体/音量键以及 Mac 当前运行中的常规 App 横向快捷切换条。
- **Fallback Native Virtual Keyboard & Sticky Modifiers**: Added a one-tap native mobile IME keyboard bar with single-shot/double-tap-locked `⌘` / `⌥` / `⌃` / `⇧` modifiers, `Tab` / `Esc` / arrow keys, Chinese IME deduplication, and clipboard-protected text injection for passwords, URLs, and symbols. 新增一键呼出手机原生输入法键盘栏，搭配单次/双击锁定修饰键与方向功能键、中文 IME 防重复上屏及剪贴板保护注入。
- **Mac Remote Guardrails & Controls (`internal/ui/`, `internal/phonemic/`)**: Added an immediate-effect "Allow LAN Phone Remote" toggle (`Settings.DisablePhoneRemote`, default enabled), connected remote status badge, Accessibility permission callout with one-click Settings link, strict command whitelists, and rate limiting (`150/s` on `input`, `60/s` on `control` with `mute-state`/`mouse-up` exempt). 在 Mac 端「局域网手机麦」卡片新增即时生效的「允许局域网手机遥控」开关、遥控状态徽标与辅助功能权限快捷提示；后端实施严格白名单、双向通道限流与非阻塞即时关停。

## v0.1.5

Major dictation, UI, and pure-LAN phone microphone release. 语音输入体验、极简界面重构与纯局域网手机麦克风重磅更新。

- **macOS Dictation-aligned Shortcuts & Auto-send on Silence**: Added double-press continuous dictation presets matching macOS System Settings (`Control`, `Fn`, `Right ⌘`, `Left ⌘`, `Either ⌘`, plus `Custom…` with `Double-press` / `Hold` / `Double-tap & hold` / `Tap toggle`), automatic end-of-speech finish after a ~1.6s pause (toggleable in Settings), instant `Space` to skip AI polish mid-flight, and `Esc` to cancel. 对齐 macOS 系统听写快捷键预设（连按两下 Control / Fn / 右 ⌘ / 左 ⌘ / 任一 ⌘ 及自定义），新增「说完停顿自动发送」开关（停顿约 1.6 秒自动上屏，无需再按键），支持 AI 润色中按 `Space` 立即跳过润色直接上屏、`Esc` 取消。
- **Live Streaming STT, Streaming AI Polish & Local Fast-path**: Added live Apple Speech streaming (`SFSpeechAudioBufferRecognitionRequest`) with 600ms tail-settle fast finish, multilingual cloud STT (`language=multi` / auto-detect) with quick language cycling, streaming AI polish with model discovery/badges, zero-latency local fast-path for clean short utterances, async clipboard restore for faster paste, and target-change recovery (always save history + persistent copy/re-insert Capsule popover). 新增 Apple Speech 实时流式识别与尾音快速收口、云端自动多语言/中英混说与语种快切、AI 润色流式输出与本地零延迟快速通道、剪贴板异步还原提速，以及切桌面导致插入失败时的历史保底与浮窗一键复制/补插。
- **Redesigned Transparent Glass Capsule & Minimalist UI**: Rebuilt the floating Capsule with true transparent background (zero border), 3-line rolling live subtitles, waveform animation, and fast-path/polish-skipped pills; streamlined navigation to 3 items (`Home`, `History`, `Settings`) and 3 minimal Settings tabs (`Speech Recognition`, `AI Polish`, `Basics & Permissions`), added a dynamic menu bar icon toggle, and removed legacy Ask Q&A, custom Dictionary/Corrections, and Scenes pages while keeping SQLite schemas backwards-compatible. 重构透明毛玻璃悬浮胶囊（彻底消除黑边，支持 3 行实时滚动字幕与快通提示）；侧边栏精简为 3 项、设置页精简为 3 个极简标签并新增菜单栏图标显隐开关；移除冗余的选区问答、自建词典与场景页（旧数据库平滑兼容）。
- **Pure-LAN WebRTC Phone Microphone (`mypeless.ybbapp.com`)**: Replaced public STUN/relay paths with LAN-only WebRTC (private IP candidate filtering, zero audio through public servers) and Keychain 256-bit secret + `IOPlatformUUID` HMAC-SHA256 signaling tokens (zero pairing-code UI, one-click QR refresh, Worker constant-time auth & 429 rate-limiting). Mobile web page supports auto-connect, Wake Lock, OLED `#000000` pure-black anti-burn-in mode with pixel shifting, fullscreen/iOS PWA standalone mode, Mac hostname/LAN IP display, and live popping captions. 新增纯局域网直连手机麦克风，采用 macOS 钥匙串 256-bit 私钥 + `IOPlatformUUID` 的 HMAC-SHA256 防撞库信令（无配对码界面、支持一键刷新二维码、Worker 恒定时间校验与 429 限流）；手机端支持进页自动连麦、屏幕常亮、OLED 纯黑防烧屏省电与像素微移、全屏/iOS PWA、主机名与内网 IP 展示及实时弹出字幕。
- **Signed Hardened Runtime Entitlements**: Added `entitlements.plist` (`com.apple.security.device.audio-input`) and optional `CODESIGN_IDENTITY` support in `scripts/package-macos.sh`. 新增 `entitlements.plist` 麦克风权限声明与可选个人证书签名支持，修复签名后 Hardened Runtime 麦克风权限问题。

## v0.1.4

Real-time microphone monitoring and iPhone Continuity microphone setup assistant. 新增麦克风实时监测能力与无麦克风时的 iPhone 连续互通引导助手。

- Add CoreAudio hardware device hot-plug monitoring (`WatchDevices`), iPhone Continuity microphone detection (`Continuity`), and a lightweight real-time `LevelMonitor` for live mic testing without recording audio. 新增 CoreAudio 设备热插拔实时监听、iPhone 连续互通麦克风自动识别与实时输入电平监测条（试音检测，不产生录音文件）。
- Show a prominent no-microphone banner on Home and a step-by-step iPhone Continuity setup assistant in Settings and Onboarding with one-click buttons to open macOS Sound Input Settings, Bluetooth Settings, and re-check microphones. 无麦克风时（如 Mac mini）在首页、设置页与引导页展示醒目提示与 4 步 iPhone 连续互通配置引导，支持一键打开系统「声音输入」「蓝牙」设置并自动识别连入的 iPhone 麦克风。
- Automatically dismiss Capsule error (`3s`) and cancelled (`1.2s`) states back to idle instead of staying permanently on screen. 修复悬浮胶囊在失败或取消状态后常驻不消失的问题，失败提示 3 秒后、取消提示 1.2 秒后自动回落空闲并隐藏。

## v0.1.3

UX improvements for shortcut recording, Apple Speech language selection, and preset dropdowns. 优化快捷键按键录制、Apple 语音识别语言选择与参数下拉预设。

- Replace manual key-name text inputs with native press-to-record `ShortcutRecorder` fields in Settings and Onboarding, plus one-click single-modifier presets (`Fn`, `Right ⌥`, `Right ⌘`) and conflict validation. 设置页与引导页升级为直接按键录制的快捷键组件，并提供 `Fn` / `右 ⌥` / `右 ⌘` 一键选择与冲突校验，无需手动输入键名。
- Replace raw STT language, translation language, model, region, resource ID, and history retention text fields with curated dropdown selectors and smart provider defaults; automatically select a concrete Apple Speech locale (`zh-CN` / `en-US`) matching the UI language. 语音识别语言、翻译目标语言、模型、区域、资源 ID 与历史保留策略改为下拉选择与自动默认值；选择 Apple 语音识别时自动设置具体语言（`zh-CN` / `en-US`）并避免无效的自动检测选项。
- Hide optional custom STT endpoint URLs behind an opt-in toggle and add quick LLM provider presets (OpenAI, DeepSeek, Groq, OpenRouter, Ollama, Custom). 可选的自定义 STT 接口地址默认折叠，并新增常用 LLM 预设提供商快捷填充。

## v0.1.2

Fixes for OpenAI-compatible LLM gateways, Apple Speech block lifetime, connection test diagnostics, and runtime file logging. 修复 OpenAI 兼容网关连接测试、Apple Speech 回调生命周期与运行时日志。

- Automatically fall back to `/v1/models` and `/v1/chat/completions` when a bare LLM base URL (without `/v1`) returns 404/405, and omit `max_tokens: 1` during LLM connection tests for compatibility with modern/reasoning models. LLM 基础地址未带 `/v1` 返回 404 时自动回退 `/v1` 路径，连接测试不再强传 `max_tokens: 1` 以兼容现代/推理模型。
- Retain Apple Speech recognition callback block until task completion instead of releasing on `startTask` return, and surface `NSError.localizedDescription`. 修复 Apple Speech 异步识别回调块过早释放的问题，并透出系统详细错误描述。
- Show concrete failure reasons in STT and LLM connection test badges, and write non-sensitive operational logs to `~/Library/Logs/Mypeless/mypeless.log`. STT/LLM 连接测试失败时展示具体错误原因，并将非敏感运行日志写入 `~/Library/Logs/Mypeless/mypeless.log`。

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
