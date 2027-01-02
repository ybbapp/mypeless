package mobiledeploy

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	appdomain "github.com/ybbapp/mypeless/internal/domain"
)

const headlessSecretPrefix = "mobiledeploy.ios.headless."
const anisetteSecret = headlessSecretPrefix + "anisette_state"
const sessionSecret = headlessSecretPrefix + "session"
const certSecret = headlessSecretPrefix + "cert_key"
const passwordSecret = headlessSecretPrefix + "password"

type headlessToken struct {
	Token    string `json:"token"`
	Duration int64  `json:"duration"`
	Expiry   int64  `json:"expiry"`
}

type headlessSession struct {
	ADSID    string        `json:"adsid"`
	AppToken headlessToken `json:"appToken"`
}

type storedSession struct {
	Email string `json:"email"`
	headlessSession
}

type storedCertificate struct {
	TeamID     string    `json:"teamID"`
	CertSHA1   string    `json:"certSHA1"`
	CertDER    string    `json:"certDerBase64"`
	PrivateKey string    `json:"privateKeyPkcs8Base64"`
	NotAfter   time.Time `json:"notAfter"`
}

type storedPassword struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type headlessSecrets struct{ appdomain.SecretStore }

func (s headlessSecrets) read(ctx context.Context, key string, out any) error {
	b, err := s.Get(ctx, key)
	if errors.Is(err, appdomain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return ErrStore
	}
	defer clear(b)
	if raw, ok := out.(*string); ok {
		*raw = string(b)
		return nil
	}
	if uniqueJSON(b) != nil || json.Unmarshal(b, out) != nil {
		return ErrStore
	}
	return nil
}

func (s headlessSecrets) write(ctx context.Context, key string, value any) error {
	var data []byte
	if raw, ok := value.(string); ok {
		data = []byte(raw)
	} else {
		var err error
		if data, err = json.Marshal(value); err != nil {
			return ErrStore
		}
	}
	defer clear(data)
	if err := s.Set(ctx, key, data); err != nil {
		return ErrStore
	}
	return nil
}

func (s headlessSecrets) remove(ctx context.Context, key string) error {
	if err := s.Delete(ctx, key); err != nil && !errors.Is(err, appdomain.ErrNotFound) {
		return ErrStore
	}
	return nil
}

func (s headlessSecrets) purge(ctx context.Context) error {
	var result error
	for _, key := range []string{passwordSecret, sessionSecret, certSecret, anisetteSecret} {
		result = errors.Join(result, s.remove(ctx, key))
	}
	return result
}
