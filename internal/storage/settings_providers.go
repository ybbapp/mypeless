package storage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

func migrateProviderSettings(ctx context.Context, tx *sql.Tx) error {
	s, err := loadSettings(ctx, tx)
	if err != nil {
		return err
	}
	before := endpoints(s)
	if !retireOMLX(&s, func() bool { return agentcli.FindBinary("codex") != "" }, stt.RecommendedOmniModelForHost) {
		return nil
	}
	// Approval is scoped to the old provider, exact address and Keychain slot.
	for i, item := range endpoints(s) {
		old := before[i]
		if old.provider != "omlx" || item.address == "" || item.address != old.address || item.slot != old.slot {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sync_approved_endpoints SELECT kind,?,address,slot FROM sync_approved_endpoints WHERE kind=? AND provider=? AND address=? AND slot=?`, item.provider, old.kind, old.provider, old.address, old.slot); err != nil {
			return err
		}
	}
	return saveSettings(ctx, tx, s)
}

func retireOMLX(s *domain.Settings, codexAvailable func() bool, recommend func() string) bool {
	changed := s.STT.OMLXMode != ""
	notice := func(en, zh string) {
		if s.Language == domain.LanguageChinese {
			en = zh
		}
		s.MigrationNotice = strings.TrimSpace(s.MigrationNotice + " " + en)
	}
	external := func(cap, base, key, model string) string {
		prefix := "migrated-omlx-" + cap
		id := prefix
		for n := 2; slices.ContainsFunc(s.Providers, func(p domain.ProviderProfile) bool { return p.ID == id }); n++ {
			id = fmt.Sprintf("%s-%d", prefix, n)
		}
		p := domain.ProviderProfile{ID: id, PluginID: "custom", Name: "oMLX (" + strings.ToUpper(cap) + ")", Protocol: domain.ProtocolOpenAICompatible, BaseURL: base, CredentialKey: key, Capabilities: []string{cap}, Enabled: true, RequiresAPIKey: key != ""}
		if cap == "stt" {
			p.DefaultSTTModel = model
		} else {
			p.DefaultLLMModel = model
		}
		s.Providers = append(s.Providers, p)
		return id
	}
	if s.STT.Provider == domain.STTOMLX {
		changed = true
		cfg := &s.STT
		if cfg.EffectiveOMLXMode() == domain.OMLXModeExternal && strings.TrimSpace(cfg.BaseURL) != "" {
			cfg.Provider = domain.STTOpenAI
			cfg.ProviderID = external("stt", cfg.BaseURL, cfg.CredentialKey, cfg.Model)
		} else {
			cfg.Provider = domain.STTSGLangOmni
			cfg.BaseURL = ""
			cfg.CredentialKey = ""
			cfg.ProviderID = ""
			if model, ok := stt.LookupOmniModel(cfg.Model); ok {
				cfg.Model = model.ID
			} else {
				cfg.Model = recommend()
				notice("Download "+cfg.Model+" to replace the unsupported speech model.", "请下载 "+cfg.Model+" 替代已不支持的语音模型。")
			}
		}
	}
	s.STT.OMLXMode = ""
	migrateLLM := func(cfg *domain.LLMConfig) bool {
		if !strings.EqualFold(strings.TrimSpace(cfg.Provider), "omlx") {
			return false
		}
		changed = true
		if strings.TrimSpace(cfg.BaseURL) == "" {
			return true
		}
		cfg.Provider = "custom"
		cfg.ProviderID = external("llm", cfg.BaseURL, cfg.CredentialKey, cfg.Model)
		return false
	}
	managed := migrateLLM(&s.LLM)
	var fallbacks []domain.LLMConfig
	for _, fb := range s.LLM.Fallbacks {
		if migrateLLM(&fb) {
			continue
		}
		if managed && !fb.IsCodex() && (strings.TrimSpace(fb.BaseURL) == "" || strings.TrimSpace(fb.Model+fb.CachedModel) == "") {
			continue
		}
		fallbacks = append(fallbacks, fb)
	}
	if !changed {
		return false
	}
	if managed {
		cooldown := s.LLM.FallbackCooldownSeconds
		s.LLM = domain.LLMConfig{}
		if codexAvailable() {
			s.LLM.Provider = string(domain.LLMCodex)
		} else {
			fallbacks = slices.DeleteFunc(fallbacks, domain.LLMConfig.IsCodex)
			if len(fallbacks) > 0 {
				s.LLM = fallbacks[0]
				fallbacks = fallbacks[1:]
			}
			if s.LLM.BaseURL == "" {
				s.AutoPolish = false
				notice("Mypeless no longer runs oMLX. Choose an AI provider to resume polishing.", "已停止托管 oMLX，请选择 AI 供应商以继续润色。")
			} else {
				notice("Mypeless no longer runs oMLX. Polishing now uses the configured fallback model.", "已停止托管 oMLX，润色已切换到已配置的备选模型。")
			}
		}
		s.LLM.FallbackCooldownSeconds = cooldown
	}
	s.LLM.Fallbacks = fallbacks
	return true
}

// Another device can send an endpoint without its device-local profile. Retain
// the concrete route so normal endpoint approval still applies on this device.
func detachMissingProfiles(s *domain.Settings) {
	detach := func(id *string, base string) {
		if *id != "" && base != "" && !slices.ContainsFunc(s.Providers, func(p domain.ProviderProfile) bool { return p.ID == *id }) {
			*id = ""
		}
	}
	detach(&s.STT.ProviderID, s.STT.BaseURL)
	detach(&s.LLM.ProviderID, s.LLM.BaseURL)
	for i := range s.LLM.Fallbacks {
		fb := &s.LLM.Fallbacks[i]
		detach(&fb.ProviderID, fb.BaseURL)
	}
}
