package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/hotkey"
)

var CredentialName = regexp.MustCompile(`^(stt\.(openai|deepgram|assemblyai|aliyun|volcengine)|llm\.api_key)$`)

func portableEndpoint(address, key, group string) bool {
	if key != "" && (!CredentialName.MatchString(key) || !strings.HasPrefix(key, group+".")) {
		return false
	}
	if address == "" {
		return true
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.User != nil || parsed.Scheme != "https" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	ip := net.ParseIP(host)
	return host != "" && host != "localhost" && !strings.HasSuffix(host, ".localhost") && !ip.IsLoopback() && !ip.IsUnspecified() && !strings.HasPrefix(host, "127.")
}

func portable(settings *domain.Settings) map[string]any {
	fields := map[string]any{
		"language": &settings.Language, "theme": &settings.Theme, "hideCapsuleWhenIdle": &settings.HideCapsuleWhenIdle,
		"disablePauseChunkAsr": &settings.DisablePauseChunkASR, "liveStreaming": &settings.LiveStreaming,
		"maxRecordingDuration": &settings.MaxRecordingDuration, "autoPolish": &settings.AutoPolish, "disablePolishFastPath": &settings.DisablePolishFastPath,
		"polishMinChars": &settings.PolishMinChars, "autoStopOnSilence": &settings.AutoStopOnSilence, "autoInject": &settings.AutoInject, "outputMethod": &settings.OutputMethod,
		"protectClipboard": &settings.ProtectClipboard, "defaultSceneId": &settings.DefaultSceneID, "polishInstructions": &settings.PolishInstructions,
		"contextAdaptation": &settings.ContextAdaptation, "useSelectedText": &settings.UseSelectedText, "translationLanguage": &settings.TranslationLanguage,
		"translationTargets": &settings.TranslationTargets, "bindings": &settings.Hotkeys.Bindings,
		"phoneTrackpad": &settings.PhoneTrackpad,
		"touchBar":      &settings.TouchBar,
		"clipboardSync": &settings.ClipboardSync,
	}
	if portableEndpoint(settings.STT.BaseURL, settings.STT.CredentialKey, "stt") {
		fields["stt"] = &settings.STT
	}
	if portableEndpoint(settings.LLM.BaseURL, settings.LLM.CredentialKey, "llm") {
		settings.LLM.CachedModel = ""
		fields["llm"] = &settings.LLM
	}
	return fields
}

func recordSettings(tx *sql.Tx, prev, next domain.Settings, base bool) error {
	prev.Normalize()
	next.Normalize()
	before := portable(&prev)
	after := portable(&next)
	for _, key := range slices.Sorted(maps.Keys(after)) {
		value := after[key]
		old, err := json.Marshal(before[key])
		if err != nil {
			return err
		}
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if !bytes.Equal(old, data) {
			if err = enqueue(tx, Event{Kind: "setting", Key: key, Data: data, Baseline: base}, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func applySetting(ctx context.Context, tx *sql.Tx, event Event) error {
	settings, err := loadSettings(ctx, tx)
	if err != nil {
		return err
	}
	cached := settings.LLM.CachedModel
	previous := settings.LLM
	target := portable(&settings)[event.Key]
	if target == nil {
		if event.Key == "stt" || event.Key == "llm" {
			return nil
		}
		return domain.ErrSyncInvalidData
	}
	switch event.Key {
	case "bindings":
		settings.Hotkeys.Bindings = nil
	case "stt":
		settings.STT = domain.STTConfig{}
	case "llm":
		settings.LLM = domain.LLMConfig{}
	case "phoneTrackpad":
		settings.PhoneTrackpad = domain.RemoteTrackpadSettings{}
	case "touchBar":
		settings.TouchBar = domain.TouchBarSettings{}
	case "clipboardSync":
		settings.ClipboardSync = domain.ClipboardSyncSettings{}
	}
	if err = json.Unmarshal(event.Data, target); err != nil {
		return err
	}
	if event.Key == "phoneTrackpad" {
		settings.PhoneTrackpad = settings.PhoneTrackpad.Normalized()
	}
	if event.Key == "clipboardSync" {
		settings.ClipboardSync = settings.ClipboardSync.Normalized()
	}
	if portable(&settings)[event.Key] == nil {
		return domain.ErrInvalidConfig
	}
	if event.Key == "bindings" {
		if err = hotkey.Validate(settings.Hotkeys); err != nil {
			return err
		}
	}
	if event.Key == "stt" && settings.STT.CredentialKey != "" && settings.STT.CredentialKey != "stt."+string(settings.STT.Provider) {
		return domain.ErrSyncInvalidData
	}
	if previous.BaseURL == settings.LLM.BaseURL && previous.CredentialKey == settings.LLM.CredentialKey {
		settings.LLM.CachedModel = cached
	}
	return saveSettings(ctx, tx, settings)
}
