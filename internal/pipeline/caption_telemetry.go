package pipeline

import (
	"context"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func sttEngineDisplayName(cfg domain.STTConfig, engine domain.STTEngine) string {
	switch cfg.Provider {
	case domain.STTSGLangOmni:
		return "sglang-omni"
	case domain.STTAppleSpeech:
		return "Apple Speech"
	case domain.STTOpenAI:
		return "OpenAI"
	case domain.STTDeepgram:
		return "Deepgram"
	case domain.STTAssemblyAI:
		return "AssemblyAI"
	case domain.STTAliyun:
		return "Aliyun"
	case domain.STTVolcengine:
		return "Volcengine"
	case domain.STTOMLX:
		return "oMLX"
	}
	if engine != nil {
		if name := strings.TrimSpace(engine.Name()); name != "" {
			return name
		}
	}
	return string(cfg.Provider)
}

func sttBackendAndHost(cfg domain.STTConfig) (backend, host string) {
	switch cfg.Provider {
	case domain.STTSGLangOmni:
		return "MLX", "local"
	case domain.STTAppleSpeech:
		if cfg.RequireOnDevice {
			return "On-Device", "local"
		}
		return "System", "local"
	}
	if sttRouteForConfig(cfg) == "local" {
		return "Local", "local"
	}
	return "Cloud", "cloud"
}

func baseCaptionTelemetry(cfg domain.STTConfig, engine domain.STTEngine) *domain.CaptionTelemetry {
	eng := sttEngineDisplayName(cfg, engine)
	backend, host := sttBackendAndHost(cfg)
	model := sttModelName(cfg)
	if model == "" && engine != nil {
		model = strings.TrimSpace(engine.Name())
	}
	if eng == "" && backend == "" && model == "" {
		return nil
	}
	return &domain.CaptionTelemetry{
		STTEngine:   eng,
		STTBackend:  backend,
		STTModel:    model,
		ComputeHost: host,
	}
}

func cloneCaptionTelemetry(src *domain.CaptionTelemetry) *domain.CaptionTelemetry {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func (c *Controller) resolveDictationMicDevice(ctx context.Context, settings domain.Settings) string {
	if c.deps.Audio == nil {
		return ""
	}
	devices, err := c.deps.Audio.ListDevices(ctx)
	if err != nil {
		return ""
	}
	for _, device := range devices {
		selected := settings.AudioDeviceID != "" && settings.AudioDeviceID == device.ID
		if selected || (settings.AudioDeviceID == "" && device.Default) {
			return domain.FormatMicDeviceName(device.Name)
		}
	}
	return ""
}

func applyCapsuleMicDevice(meta *domain.CapsuleState, rawDeviceName string) {
	if meta == nil {
		return
	}
	device := domain.FormatMicDeviceName(rawDeviceName)
	if device == "" {
		return
	}
	meta.MicDeviceName = device
	if meta.Telemetry == nil {
		meta.Telemetry = &domain.CaptionTelemetry{}
	} else {
		meta.Telemetry = cloneCaptionTelemetry(meta.Telemetry)
	}
	meta.Telemetry.MicDevice = device
}

func (c *Controller) ensureCapsuleTelemetryLocked(cfg domain.STTConfig, engine domain.STTEngine) *domain.CaptionTelemetry {
	if c.snapshot.Capsule.Telemetry == nil {
		c.snapshot.Capsule.Telemetry = baseCaptionTelemetry(cfg, engine)
	}
	if c.snapshot.Capsule.Telemetry == nil {
		c.snapshot.Capsule.Telemetry = &domain.CaptionTelemetry{}
	}
	if c.snapshot.Capsule.Telemetry.MicDevice == "" && c.snapshot.Capsule.MicDeviceName != "" {
		tel := cloneCaptionTelemetry(c.snapshot.Capsule.Telemetry)
		tel.MicDevice = domain.FormatMicDeviceName(c.snapshot.Capsule.MicDeviceName)
		c.snapshot.Capsule.Telemetry = tel
	}
	return c.snapshot.Capsule.Telemetry
}

func (c *Controller) applySTTMetricsLocked(cfg domain.STTConfig, engine domain.STTEngine, m domain.STTMetrics) {
	// Always clone-on-write so already-published snapshots remain immutable.
	tel := cloneCaptionTelemetry(c.ensureCapsuleTelemetryLocked(cfg, engine))
	if m.Engine != "" {
		tel.STTEngine = m.Engine
	}
	if m.Backend != "" {
		tel.STTBackend = m.Backend
	}
	if m.Model != "" {
		tel.STTModel = m.Model
	}
	if m.ComputeHost != "" {
		tel.ComputeHost = m.ComputeHost
	}
	if m.AudioDurationMS > 0 {
		tel.AudioDurationMS = m.AudioDurationMS
	}
	if m.FirstMS > 0 && tel.STTFirstMS == 0 {
		tel.STTFirstMS = m.FirstMS
	}
	if m.LatencyMS > 0 {
		tel.STTLatencyMS = m.LatencyMS
	}
	if m.RTF > 0 {
		tel.STTRTF = m.RTF
	}
	if m.MemMB > 0 {
		tel.STTMemMB = m.MemMB
	}
	if m.MemPeakMB > tel.STTMemPeakMB {
		tel.STTMemPeakMB = m.MemPeakMB
	}
	c.snapshot.Capsule.Telemetry = tel
}

func (c *Controller) applySTTDurationFallbackLocked(cfg domain.STTConfig, engine domain.STTEngine, elapsed, audioDur time.Duration) {
	tel := cloneCaptionTelemetry(c.ensureCapsuleTelemetryLocked(cfg, engine))
	if audioDur > 0 {
		tel.AudioDurationMS = audioDur.Milliseconds()
	}
	if elapsed > 0 {
		ms := elapsed.Milliseconds()
		if ms <= 0 {
			ms = 1
		}
		tel.STTLatencyMS = ms
		if audioDur > 0 {
			tel.STTRTF = float32(elapsed.Seconds() / audioDur.Seconds())
		}
	}
	if tel.ComputeHost == "cloud" {
		tel.STTMemMB = 0
		tel.STTMemPeakMB = 0
	}
	c.snapshot.Capsule.Telemetry = tel
}

func (c *Controller) applyLLMUsageTelemetryLocked(call domain.LLMCallUsage) {
	if call.DurationMS <= 0 && call.TTFTMS <= 0 && call.TokensPerSec <= 0 {
		return
	}
	tel := cloneCaptionTelemetry(c.snapshot.Capsule.Telemetry)
	if tel == nil {
		tel = &domain.CaptionTelemetry{}
	}
	if call.TTFTMS > 0 {
		tel.LLMTTFTMS = call.TTFTMS
	}
	if call.DurationMS > 0 {
		tel.LLMLatencyMS = call.DurationMS
	}
	if call.TokensPerSec > 0 {
		tel.LLMTokensPerSec = call.TokensPerSec
	}
	c.snapshot.Capsule.Telemetry = tel
}

func (c *Controller) withSTTMetricsObserver(ctx context.Context, cfg domain.STTConfig, engine domain.STTEngine, active func() bool, onSeen func()) context.Context {
	return domain.WithSTTMetricsObserver(ctx, func(m domain.STTMetrics) {
		if onSeen != nil && !m.Partial {
			onSeen()
		}
		c.mu.Lock()
		if active != nil && !active() {
			c.mu.Unlock()
			return
		}
		c.applySTTMetricsLocked(cfg, engine, m)
		c.publishLocked()
		c.mu.Unlock()
	})
}

// CaptionTelemetrySnapshot returns a cloned copy of the latest capsule telemetry
// for HTTP /compute responses without altering domain.ComputeTelemetry.
func (c *Controller) CaptionTelemetrySnapshot() *domain.CaptionTelemetry {
	c.mu.Lock()
	defer c.mu.Unlock()
	tel := cloneCaptionTelemetry(c.snapshot.Capsule.Telemetry)
	if tel == nil || tel.IsEmpty() {
		return nil
	}
	return tel
}
