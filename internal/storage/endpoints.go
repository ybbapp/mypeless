package storage

import (
	"context"
	"database/sql"
	"net"
	"net/url"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

type endpoint struct{ kind, provider, address, slot string }

func normalized(raw string) string {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	parsed.Host = strings.ToLower(parsed.Host)
	if parsed.Scheme == "https" {
		parsed.Host = strings.TrimSuffix(parsed.Host, ":443")
	}
	return strings.TrimRight(parsed.String(), "/")
}

func endpoints(settings domain.Settings) [2]endpoint {
	return [2]endpoint{
		{"stt", string(settings.STT.Provider), normalized(settings.STT.BaseURL), settings.STT.CredentialKey},
		{"llm", settings.LLM.Provider, normalized(settings.LLM.BaseURL), settings.LLM.CredentialKey},
	}
}

func approveEndpoints(tx *sql.Tx, previous, next domain.Settings) error {
	before := endpoints(previous)
	for index, item := range endpoints(next) {
		if item == before[index] || item.address == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO sync_approved_endpoints VALUES(?,?,?,?)`, item.kind, item.provider, item.address, item.slot); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) ApproveEndpoints(ctx context.Context, reviewed domain.Settings) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		current, err := loadSettings(ctx, tx)
		if err != nil {
			return err
		}
		if endpoints(current) != endpoints(reviewed) {
			return domain.ErrEndpointApprovalRequired
		}
		return approveEndpoints(tx, domain.Settings{}, reviewed)
	})
}

var officialEndpoints = map[string]string{
	"stt.omlx":       "http://127.0.0.1:8000/v1",
	"stt.openai":     "https://api.openai.com/v1",
	"stt.deepgram":   "https://api.deepgram.com",
	"stt.assemblyai": "https://api.assemblyai.com",
	"stt.aliyun":     "https://dashscope.aliyuncs.com",
	"stt.volcengine": "https://openspeech.bytedance.com",
	"llm.openai":     "https://api.openai.com/v1",
	"llm.deepseek":   "https://api.deepseek.com/v1",
	"llm.groq":       "https://api.groq.com/openai/v1",
	"llm.openrouter": "https://openrouter.ai/api/v1",
}

func (s *SQLiteStore) CheckEndpoints(ctx context.Context, settings domain.Settings) error {
	for _, item := range endpoints(settings) {
		if parsed, err := url.Parse(item.address); err == nil {
			host := strings.TrimSuffix(parsed.Hostname(), ".")
			if strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback() {
				continue
			}
		}
		provider := item.kind + "." + item.provider
		if item.address == "" || item.address == officialEndpoints[provider] || provider == "stt.aliyun" && item.address == "https://dashscope-intl.aliyuncs.com" {
			continue
		}
		var approved bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sync_approved_endpoints WHERE kind=? AND provider=? AND address=? AND slot=?)`, item.kind, item.provider, item.address, item.slot).Scan(&approved); err != nil {
			return err
		}
		if !approved {
			return domain.ErrEndpointApprovalRequired
		}
	}
	return nil
}
