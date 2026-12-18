package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/hotkey"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/stt"
)

// The address may contain a token, a private hostname or path. Only expose
// its class. A remote HTTP endpoint deserves attention even if approved.
func endpointKind(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || (u.Scheme != "https" && u.Scheme != "http") {
		return "invalid"
	}
	if strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback() {
		return "loopback"
	}
	if u.Scheme == "http" {
		return "insecure"
	}
	return "https"
}
func speechEndpoint(s domain.STTConfig) string {
	if s.Provider == domain.STTAppleSpeech {
		return "system"
	}
	if s.BaseURL != "" {
		return endpointKind(s.BaseURL)
	}
	if s.Provider == domain.STTOMLX {
		return "loopback"
	}
	return "provider_default"
}
func llmEndpoint(l domain.LLMConfig) string {
	if l.IsCodex() {
		return "loopback"
	}
	if l.BaseURL != "" {
		return endpointKind(l.BaseURL)
	}
	if l.Provider == "omlx" {
		return "loopback"
	}
	return "unset"
}

type finding struct {
	ID      string   `json:"id"`
	Status  string   `json:"status"`
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Next    []string `json:"next,omitempty"`
}

// DoctorJSON lets users copy exactly the same report for assistants that
// cannot execute local commands. This path does not require a socket.
func (d Desktop) DoctorJSON(ctx context.Context, lang domain.Language) string {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, _ := parse([]string{"doctor", "--json"}, lang, d.Version)
	c.source = "desktop"
	return c.execute(ctx, d, "").Body
}

type report struct {
	invocation `json:"-"`
	Checks     []finding      `json:"checks"`
	Summary    map[string]any `json:"summary"`
	Counts     map[string]int `json:"counts"`
}

func (r *report) add(id, status, code string, next ...string) {
	r.Checks = append(r.Checks, finding{id, status, code, r.t("check." + code), next})
	r.Counts[status]++
}

func (c invocation) doctor(ctx context.Context, s settings, d Desktop) output {
	r := report{invocation: c, Summary: summary(s, d), Counts: map[string]int{"pass": 0, "fail": 0, "warn": 0, "skipped": 0}}
	// Also useful when the user shares this one report with a chat-only
	// assistant. Reuse the same redacted values as config show.
	for _, key := range []string{"hotkeys.ptt", "stt.language", "stt.model", "llm.model", "autoStopOnSilence", "autoInject", "outputMethod", "disablePolishFastPath"} {
		r.Summary[key] = lookup(key).read(&s)
	}
	r.Summary["effectivePolishMinChars"] = s.EffectivePolishMinChars()
	if c.source == "defaults" {
		r.add("database", "warn", "first_launch")
	} else {
		r.add("database", "pass", "readable")
	}
	if !s.OnboardingComplete {
		r.add("onboarding", "warn", "onboarding")
	}
	if s.StartMinimized && s.HideTrayIcon {
		r.add("window", "warn", "hidden", "config", "set", "hideTrayIcon=false", "--dry-run")
	}
	if !s.AutoInject || s.OutputMethod == domain.OutputClipboardOnly {
		r.add("output", "pass", "manual_output")
	}
	if hotkey.Validate(s.Hotkeys) != nil || dictationPreset(&s) == "none" {
		r.add("hotkeys", "fail", "hotkeys_invalid", "config", "reset", "hotkeys.ptt", "--dry-run")
	} else {
		r.add("hotkeys", "pass", "hotkeys_valid")
	}
	if s.AutoStopOnSilence {
		for _, binding := range s.Hotkeys.Bindings {
			if binding.Mode == domain.HotkeyPTT && !binding.Toggle && !binding.DoubleTap {
				r.add("autoStopOnSilence", "warn", "hold_mode")
				break
			}
		}
	}
	r.runtime(ctx, s, d)
	r.providers(ctx, s, d)
	var human strings.Builder
	fmt.Fprintln(&human, c.t("report", c.version, c.source))
	fmt.Fprintln(&human, c.t("routing", r.Summary["sttProvider"], r.Summary["stt.language"], r.Summary["llmProvider"], r.Summary["hotkeys.ptt"]))
	for _, item := range r.Checks {
		fmt.Fprintf(&human, "[%s] %s  %s\n", item.Status, item.ID, item.Message)
		if len(item.Next) > 0 {
			fmt.Fprintln(&human, "   mypeless", strings.Join(item.Next, " "))
		}
	}
	fmt.Fprintln(&human, c.t("counts", r.Counts["fail"], r.Counts["warn"], r.Counts["skipped"]))
	var issue *problem
	if r.Counts["fail"] > 0 {
		issue = &problem{Code: "checks_failed", Message: c.t("error.checks_failed")}
	}
	return c.result(r, human.String(), issue)
}

func (r *report) runtime(ctx context.Context, s settings, d Desktop) {
	if d.Controller == nil {
		r.add("desktop", "skipped", "offline")
		r.add("permissions", "skipped", "requires_desktop")
		r.add("microphone", "skipped", "requires_desktop")
		return
	}
	if d.Controller.HotkeysActive() {
		r.add("hotkeys.listener", "pass", "listening")
	} else {
		r.add("hotkeys.listener", "fail", "listener_stopped")
	}
	if state, err := d.Controller.CheckPermissions(ctx); err != nil {
		r.add("permissions", "warn", "permissions_unavailable")
	} else {
		states := permissionStates(state)
		for _, p := range permissionNames {
			if p == domain.PermissionScreenRecording || p == domain.PermissionSpeechRecognition && s.STT.Provider != domain.STTAppleSpeech {
				continue
			}
			key := "permissions." + string(p)
			switch st := states[p]; st {
			case domain.PermissionGranted:
				r.add(key, "pass", "granted")
			case domain.PermissionRestricted:
				r.add(key, "fail", "restricted")
			case domain.PermissionNotDetermined:
				r.add(key, "fail", "not_determined")
			case domain.PermissionDenied:
				r.add(key, "fail", "denied", "permissions", "open", string(p))
			default:
				r.add(key, "warn", "permissions_unavailable")
			}
		}
	}
	devices, err := d.Controller.ListAudioDevices(ctx)
	selected := false
	for _, dev := range deviceList(devices, s.AudioDeviceID) {
		selected = selected || dev.Selected
	}
	switch {
	case err != nil:
		r.add("microphone", "warn", "devices_unavailable", "devices")
	case len(devices) == 0:
		r.add("microphone", "fail", "no_mic", "devices")
	case !selected && s.AudioDeviceID == "":
		r.add("microphone", "warn", "no_default", "devices")
	case !selected:
		r.add("microphone", "fail", "mic_missing", "config", "set", "audioDevice=default", "--dry-run")
	default:
		r.add("microphone", "pass", "mic_ready")
	}
	if s.Sync.Enabled {
		sync := d.Controller.Snapshot().Sync
		if sync.State == domain.SyncUnavailable || sync.State == domain.SyncError {
			r.add("sync", "warn", "sync_failed")
		}
		if sync.CredentialState == domain.CredentialSyncNeedsUnlock {
			r.add("sync.credentials", "warn", "sync_locked")
		}
	}
}

// Validation is deliberately local. Only the separate test command may make
// a request. Never accept a credential name from the caller or a synced row
// that does not match the selected service.
func (r *report) providers(ctx context.Context, s settings, d Desktop) {
	r.provider(ctx, "stt", s, d)
	if llmEndpoint(s.LLM) == "unset" {
		if s.AutoPolish {
			r.add("llm.endpoint", "fail", "llm_missing", "config", "set", "autoPolish=false", "--dry-run")
		} else {
			r.add("llm.endpoint", "skipped", "llm_off")
		}
	} else {
		r.provider(ctx, "llm", s, d)
	}
	if s.STT.Provider == domain.STTOMLX && s.STT.EffectiveOMLXMode() == domain.OMLXModeManaged && s.STT.BaseURL == "" {
		installed, configured := stt.InspectManagedOMLX()
		switch {
		case !installed:
			r.add("omlx.managed", "fail", "omlx_missing")
		case !configured:
			r.add("omlx.managed", "fail", "omlx_config")
		default:
			r.add("omlx.managed", "pass", "omlx_ready")
		}
	}
}

func (r *report) provider(ctx context.Context, group string, s settings, d Desktop) {
	kind, slot, want := llmEndpoint(s.LLM), s.LLM.CredentialKey, "llm.api_key"
	required := kind != "loopback"
	target := settings{LLM: s.LLM}
	if group == "stt" {
		if lookup("stt.provider").read(&s) == "custom" {
			r.add("stt.provider", "fail", "unknown_provider")
			return
		}
		kind, slot, want = speechEndpoint(s.STT), s.STT.CredentialKey, "stt."+string(s.STT.Provider)
		if s.STT.Provider == domain.STTAppleSpeech {
			r.add("stt.endpoint", "pass", "apple")
			return
		}
		// Only flag a known preset belonging to another provider. A custom
		// server may support arbitrary models, and Apple ignores this field.
		if s.STT.BaseURL == "" && s.STT.Model != "" && slices.Contains(lookup("stt.model").Values, s.STT.Model) && !slices.Contains(domain.STTModelPresets(s.STT.Provider), s.STT.Model) {
			r.add("stt.model", "warn", "model_mismatch", "config", "reset", "stt.model", "--dry-run")
		}
		required = s.STT.Provider != domain.STTOMLX && !(s.STT.Provider == domain.STTOpenAI && kind == "loopback")
		target = settings{STT: s.STT}
	}
	switch kind {
	case "invalid":
		r.add(group+".endpoint", "fail", "invalid_endpoint")
		return
	case "insecure":
		r.add(group+".endpoint", "fail", "insecure_endpoint")
		return
	}
	if d.Store != nil {
		err := d.Store.CheckEndpoints(ctx, target)
		switch {
		case errors.Is(err, domain.ErrEndpointApprovalRequired):
			r.add(group+".endpoint", "fail", "approval_required")
		case err != nil:
			r.add(group+".endpoint", "warn", "approval_unknown")
		default:
			r.add(group+".endpoint", "pass", "endpoint_valid")
		}
	}
	id := group + ".credential"
	switch {
	case !required:
		r.add(id, "skipped", "optional_key")
	case slot == "":
		r.add(id, "fail", "missing_key")
	case slot != want:
		r.add(id, "warn", "custom_slot")
	case d.Controller == nil:
		r.add(id, "skipped", "requires_desktop")
	default:
		ok, err := d.Controller.HasCredential(ctx, want)
		switch {
		case err != nil:
			r.add(id, "warn", "key_unavailable")
		case !ok:
			r.add(id, "fail", "missing_key")
		default:
			r.add(id, "pass", "key_present")
		}
	}
}

func (c invocation) testProvider(ctx context.Context, s settings, d Desktop) output {
	group := c.args[0]
	var err error
	if group == "stt" {
		if lookup("stt.provider").read(&s) == "custom" {
			return c.fail("provider_config")
		}
		if kind := speechEndpoint(s.STT); kind == "invalid" || kind == "insecure" {
			return c.fail("provider_config")
		}
		if s.STT.Provider != domain.STTAppleSpeech && s.STT.CredentialKey != "" && s.STT.CredentialKey != "stt."+string(s.STT.Provider) {
			return c.fail("provider_config")
		}
		err = d.Controller.TestSTTConnection(ctx, s.STT)
	} else {
		if kind := llmEndpoint(s.LLM); kind == "unset" || kind == "invalid" || kind == "insecure" {
			return c.fail("provider_config")
		}
		if s.LLM.CredentialKey != "" && s.LLM.CredentialKey != "llm.api_key" {
			return c.fail("provider_config")
		}
		err = d.Controller.TestLLMConnection(ctx, s.LLM)
	}
	var status interface{ HTTPStatus() int }
	var code int
	if errors.As(err, &status) {
		code = status.HTTPStatus()
	}
	switch {
	case errors.Is(err, llm.ErrUnauthorized), code == 401, code == 403:
		return c.fail("provider_access")
	case errors.Is(err, llm.ErrQuotaExceeded), code == 429:
		return c.fail("provider_limit")
	case errors.Is(err, domain.ErrEndpointApprovalRequired):
		return c.fail("approval_required")
	case errors.Is(err, context.DeadlineExceeded):
		return c.fail("timeout")
	case errors.Is(err, stt.ErrOnDeviceUnavailable):
		return c.fail("on_device")
	case errors.Is(err, domain.ErrInvalidConfig), errors.Is(err, domain.ErrNotFound):
		return c.fail("provider_config")
	case err != nil:
		return c.fail("provider_failed")
	}
	return c.result(map[string]any{"service": group, "connected": true}, c.t("connected", group), nil)
}
