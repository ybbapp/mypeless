# 推理引擎总览与演进记录

本文汇总 Mypeless（基线 `v0.3.206`）全部 ASR 与 LLM 推理引擎的选型红线、现役清单、退役记录、分支储备与外部方案评估结论。

## 选型红线与架构原则

| 维度 | 约束要求 |
| --- | --- |
| 构建与运行时 | 桌面端严格保持 `CGO_ENABLED=0` + `purego`；零 cgo、零 WebView、零 JS 运行时依赖。 |
| 许可证合规 | 仅接受商业/闭源分发兼容许可证（MIT / Apache-2.0 / BSD 等）；GPL / AGPL 等强传染协议（代码或权重）一票否决。 |
| 统一内存与多端红线 | Apple Silicon GPU（MLX）与 ANE（CoreML）**不双常驻大模型**，按内存与偏好互斥加载；iOS 键盘扩展严格遵守 ~50–70 MB Jetsam 内存红线。 |
| 语音能力硬指标 | 优先支持中英混说、个人词库热词偏置（`Hints()` / `contextualStrings`）与可控延迟。 |
| 进程隔离 | 无法通过 `purego` 直调的 Swift actor / MLX / Vulkan 推理引擎，统一通过受管子进程 + 本地 IPC/loopback HTTP/WS 解耦。 |

---

## 一、现役引擎（`v0.3.206`）

### 1.1 本机 ASR

| 引擎 | 代码位置 | 计算后端与模型规格 | 热词 / 语言 | 现状与备注 |
| --- | --- | --- | --- | --- |
| **`sglang-omni`**（`sglang_omni`） | `internal/stt/omni_models.go`、`omni_client.go`、`omni_managed.go`、`omni_stream.go` | Apple Silicon **MLX GPU (Metal)**；`Qwen3-ASR-1.7B-4bit`（1.61 GB，推荐 ≥12 GB RAM）、`1.7B-8bit`（2.47 GB）、`0.6B-4bit`（713 MB）、`0.6B-8bit`（1.01 GB） | 1.7B：**500 词** / 0.6B：**30 词**（上限 8000 字符）；30 语种，中英粤混说强 | 主线主力本机双模引擎；支持受管进程启停、空闲回收、自适应停顿切段与 WS 流式。 |
| **`Apple Speech`**（`apple_speech`） | `internal/stt/apple_speech.go`、`apple_speech_daemon.go`、`apple_speech_darwin.go`、`internal/stt/speechhelper/main.swift` | macOS 26+：`speechhelper` 常驻双模守护进程（`DictationTranscriber` / `SpeechAnalyzer`，系统 **ANE/GPU/CPU 黑盒调度**，helper 体积 ~357 KB，零额外下载）；旧版 macOS 回退 `SFSpeechRecognizer`（`purego`） | 最多 **100 词**（`contextualStrings[.general]`）；**单 `Locale`** | 空闲 5 分钟回收；实测中文 3.9s 块 ~122 ms / RTF 0.031x；零下载、低内存，但中英混说弱于 Qwen3-ASR。 |

### 1.2 ASR 通用调度层

- **默认：引擎无关 `PauseChunker` 停顿自动分段**（`internal/pipeline/pause_chunker.go`）：录中按 350 ms 气口异步切块识别，停说后仅识尾段以压低端到端延迟。本机引擎串行（`maxInFlight=1`，2.5–15 s，目标 5 s），云端并发（`maxInFlight=2`，5–20 s，目标 8 s），AssemblyAI 单路（12–30 s）。
- **可选：`LiveStreaming`（边说边写）**（`internal/domain/settings.go`、`internal/pipeline/stream.go`）：默认关闭；开启后，支持 `domain.StreamingSTTEngine` 的引擎走原生流式，其余引擎自动复用 `PauseChunker` 输出增量预览。

### 1.3 云端 / 兼容接口 ASR

| 枚举 | 代码位置 | 说明 |
| --- | --- | --- |
| `openai` | `internal/stt/openai.go` | OpenAI Whisper 或兼容接口（含 `localhost` loopback 端点） |
| `deepgram` | `internal/stt/deepgram.go` | Deepgram |
| `assemblyai` | `internal/stt/assemblyai.go` | AssemblyAI（轮询式） |
| `aliyun` | `internal/stt/aliyun.go` | 阿里云 |
| `volcengine` | `internal/stt/volcengine.go` | 火山引擎 |

### 1.4 LLM

| 引擎 / 通道 | 代码位置 | 关键机制 |
| --- | --- | --- |
| **Codex Harness**（`codex`） | `internal/llm/codex_client.go`、`internal/codexrpc/` | 共享常驻进程 + 暖线程复用（按 `(sha256(baseInstructions), model, effort)` 索引，`dynamicTools=[]`）；160k token / 512 轮 / 4h 空闲 / 连续慢轮自动轮转；录音期静默预热（`Warmup`），**绝不隐式回退直连 API**。 |
| **OpenAI 兼容 API** | `internal/llm/openai.go` | 支持标准 OpenAI 及任意兼容 HTTP 端点（流式/非流式）。 |
| **Anthropic API** | `internal/llm/anthropic.go` | `ProtocolAnthropic` / `provider="anthropic"`，适配 `/messages` 与流式 SSE。 |
| **路由与冷却切换** | `internal/llm/router.go`、`cooldown.go` | 仅在配置的候选链（`Candidates()`）内按优先级故障切换；失败候选进入临时冷却（默认 300 s，优先尊重上游 `retry-after`），全部冷却时按最快到期回退。 |

---

## 二、已退役引擎

| 引擎 | 历史角色 | 退役节点与原因 | 现状 |
| --- | --- | --- | --- |
| **`oMLX`**（`STTOMLX`） | 早期本地受管/外部推理服务（`v0.2.2` 引入，`v0.2.5` 迁移模式，`feat/omlx-stream` 曾提供流式预览） | 被 `sglang-omni` 取代（commit `92d4258` 退役受管 `oMLX`、迁移桌面语音至 Omni 并清理 `omlx_stream.go`） | 仅保留 `domain.STTOMLX`、`OMLXModeManaged`/`OMLXModeExternal` 与 `EffectiveOMLXMode()` 用于旧配置与历史记录兼容迁移；CLI `config set stt.provider=omlx` 已拒绝。 |

---

## 三、在研 / 分支储备

| 方案 | 所在分支 | 计算后端与模型 | 进度与边界 |
| --- | --- | --- | --- |
| **`speech.cpp`**（Windows） | `wip/win-speechcpp-agent`（`internal/stt/speechcpp_*.go`） | **Vulkan GPU**（`speech-0.20.0-windows-x64-vulkan.zip`）；`Qwen3-ASR-1.7B-Q8_0`（2.18 GB，建议 ≥6 GB VRAM）、`0.6B-Q8_0`（842 MB）GGUF | 仅在 WIP 分支，Windows 专用；与 `omni_models.go` 共享 30 语种及 500/30 热词上限（8000 字符）。 |
| **`WhisperKit-1.2.0`**（iOS） | `feat/ios-ane-asr-m1a`（`ios-asr/WhisperEngine.swift`） | **CoreML ANE**（`melCompute: .cpuOnly`，`audioEncoderCompute` 与 `textDecoderCompute` 显式 `.cpuAndNeuralEngine`） | M1a 已打包框架与宿主动态加载器（ABI v1）；当前仅实现批量 `transcribe`，尚未接入流式回调，仓库内尚无实机 RTF/内存基线。 |

---

## 四、已评估未引入的外部方案

| 方案 | 许可证 | 关键实测 / 核查结论 | 决策 |
| --- | --- | --- | --- |
| **Telegram `TinyASR`**（`zh.tzf`, ~67M Zipformer2） | **GPL-3.0-or-later**（代码与权重均强传染） | ① **合规红线阻断**，闭源商业分发不可内嵌；② 本机实测虽快（RTF 0.0106，94× 实时，冷启动 ~71–125 ms，35.5 MiB 压缩包），但中英混说 CER **16.81%** 显著弱于 `Qwen3-ASR-1.7B`（**8.93%**）；③ Mach `phys_footprint` 加载即占 **76.88 MB**，短句 104 MB，流式重解码飙升至 **389–567 MB**（长音频 1.35 GB），越过 iOS 键盘扩展红线。 | **拒绝引入** |
| **`luokelabs/luoke-engine`**（`v0.1.10`, Rust + MLX） | Apache-2.0（兼容商业分发） | ① 单二进制 ~6 MB + stdin/stdout worker，但**仅支持 macOS 26.2+ arm64**（排除 macOS 13–25 及非 macOS 端）；② **转写 worker 的 ANE 在源码中未接线**，编码解码 100% 跑 MLX GPU；③ `Qwen3-ASR-1.7B-8bit` 转写峰值内存高达 **4.38 GB**（常驻 2.57 GB）；④ 无流式与 VAD，且项目极早期（v0.1.10）。 | **不引入**，仅借鉴 3 条工程思路（见下） |
| **SenseVoice-Small / FunASR / Parakeet** | 未做仓库级集成 | 仓库主线与 `feat/ios-ane-asr-m1a` 均无集成代码。历史单次横评中 `SenseVoice-Small` CoreML ANE 极快（RTF ~0.0030）但首次编译耗 109–132 s 且中英混说 CER 17.59%、热词命中 37.5%；`Parakeet` 偏英文场景。 | **暂不纳入最小复用路径** |

### 从 `luoke-engine` 保留的 3 条可借鉴工程思路

1. **Prompt 防注入**：将用户热词/上下文送入 LLM-ASR（如 Qwen3-ASR）prompt 前，先中和分词器控制记号。
2. **数据化 ANE 插件与熔断**：若后续自研 CoreML/ANE 外部资源包，采用纯数据清单 + 全文件 SHA-256 校验，失败熔断自动回退 GPU。
3. **超长音频硬切兜底**：除 `PauseChunker` 外，对超长连续录音保留静音点最大窗口硬切兜底，防单次解码超时或 OOM。

---

## 五、后续维护约定

- 每次**新增、退役或完成外部引擎评估**时，同步更新本文对应章节与表格，避免关键数字和否决依据散落在临时调研报告或分支 commit 中。
- 所有性能、内存与许可证结论须注明**基线版本 / commit / 测试口径**；未实测项显式标注“待补”，不编造基准数据。
