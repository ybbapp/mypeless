package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

var CredentialName = regexp.MustCompile(`^(stt|llm)\.[a-zA-Z0-9_.-]{1,128}$`)

func portableEndpoint(address, key, group string) bool {
	if key != "" && (!CredentialName.MatchString(key) || !strings.HasPrefix(key, group+".")) {
		return false
	}
	if address == "" {
		return true
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.User != nil || parsed.Scheme != "https" && parsed.Scheme != "http" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	ip := net.ParseIP(host)
	return host != "" && host != "localhost" && !strings.HasSuffix(host, ".localhost") && !ip.IsLoopback() && !ip.IsUnspecified() && !strings.HasPrefix(host, "127.")
}

func portable(settings *domain.Settings) map[string]any {
	fields := map[string]any{
		"language": &settings.Language, "theme": &settings.Theme, "hideCapsuleWhenIdle": &settings.HideCapsuleWhenIdle,
		"maxRecordingDuration": &settings.MaxRecordingDuration, "autoPolish": &settings.AutoPolish, "disablePolishFastPath": &settings.DisablePolishFastPath,
		"disableAutoStopOnSilence": &settings.DisableAutoStopOnSilence, "autoInject": &settings.AutoInject, "outputMethod": &settings.OutputMethod,
		"protectClipboard": &settings.ProtectClipboard, "defaultSceneId": &settings.DefaultSceneID, "polishInstructions": &settings.PolishInstructions,
		"contextAdaptation": &settings.ContextAdaptation, "useSelectedText": &settings.UseSelectedText, "translationLanguage": &settings.TranslationLanguage,
		"translationTargets": &settings.TranslationTargets, "bindings": &settings.Hotkeys.Bindings,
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
	before := portable(&prev)
	for key, value := range portable(&next) {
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
	target := portable(&settings)[event.Key]
	if target == nil {
		return nil
	}
	switch event.Key {
	case "stt":
		settings.STT = domain.STTConfig{}
	case "llm":
		settings.LLM = domain.LLMConfig{}
	}
	if err = json.Unmarshal(event.Data, target); err != nil {
		return err
	}
	if portable(&settings)[event.Key] == nil {
		return domain.ErrInvalidConfig
	}
	settings.LLM.CachedModel = cached
	return saveSettings(ctx, tx, settings)
}
