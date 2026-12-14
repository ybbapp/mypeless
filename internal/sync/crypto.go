package sync

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

var ErrPassphrase = errors.New("incorrect sync passphrase")

type cryptoHeader struct {
	Salt  []byte `json:"kdf_salt"`
	Check []byte `json:"key_check"`
}

const keyCheck = "mypeless-v1"

func random(size int) []byte { data := make([]byte, size); rand.Read(data); return data }
func RecoveryCode() string   { return base64.RawURLEncoding.EncodeToString(random(24)) }
func derive(pass string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, pass, salt, 600000, 32)
}
func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrPassphrase
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func aad(vault string, event storage.Event) []byte {
	return []byte(vault + "\x00" + event.Key + "\x00" + event.Kind + "\x00" + event.Stamp())
}
func (header cryptoHeader) verify(vault string, key []byte) (cipher.AEAD, error) {
	box, err := gcm(key)
	if err != nil {
		return nil, err
	}
	plain, err := box.Open(nil, nil, header.Check, []byte(vault))
	if err != nil || !bytes.Equal(plain, []byte(keyCheck)) {
		return nil, ErrPassphrase
	}
	return box, nil
}

func (engine *Engine) credentials(ctx context.Context, vault, pass string, create bool, status *domain.SyncSnapshot) error {
	engine.secretMu.Lock()
	defer engine.secretMu.Unlock()
	raw, err := engine.transport.Read(ctx, cryptoFile)
	var header cryptoHeader
	var key []byte
	if errors.Is(err, fs.ErrNotExist) {
		status.CredentialState = domain.CredentialSyncNotConfigured
		if !create {
			if pass != "" {
				return ErrPassphrase
			}
			return nil
		}
		header.Salt = random(32)
		if engine.secrets == nil {
			return ErrUnavailable
		}
		key, err = derive(pass, header.Salt)
		if err != nil {
			return err
		}
		box, err := gcm(key)
		if err != nil {
			return err
		}
		header.Check = box.Seal(nil, nil, []byte(keyCheck), []byte(vault))
		raw, err = json.Marshal(header)
		if err != nil {
			return err
		}
		if err = engine.transport.Publish(ctx, cryptoFile, raw); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if json.Unmarshal(raw, &header) != nil || len(header.Salt) != 32 || len(header.Check) != 12+len(keyCheck)+16 {
		return ErrInvalid
	}
	status.CredentialState = domain.CredentialSyncNeedsUnlock
	if engine.secrets == nil {
		return ErrUnavailable
	}
	name := "sync.vault_key." + vault
	if pass != "" && key == nil {
		key, err = derive(pass, header.Salt)
	} else if pass == "" {
		key, err = engine.secrets.Get(ctx, name)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	box, err := header.verify(vault, key)
	if err != nil {
		return err
	}
	if pass != "" {
		if err = engine.secrets.Set(ctx, name, key); err != nil {
			return err
		}
	}
	status.CredentialState = domain.CredentialSyncUnlocked
	changes, err := engine.store.Credentials(ctx)
	if err != nil {
		return err
	}
	settings, err := engine.store.LoadSettings(ctx)
	if err != nil {
		return err
	}
	for _, key := range []string{"stt.openai", "stt.deepgram", "stt.assemblyai", "stt.aliyun", "stt.volcengine", "llm.api_key", settings.STT.CredentialKey, settings.LLM.CredentialKey} {
		if _, known := changes[key]; !known && storage.CredentialName.MatchString(key) {
			changes[key] = storage.CredentialChange{Dirty: true}
		}
	}
	for key, change := range changes {
		if !storage.CredentialName.MatchString(key) {
			return ErrInvalid
		}
		if change.Dirty {
			value, err := engine.secrets.Get(ctx, key)
			deleted := errors.Is(err, domain.ErrNotFound)
			if err != nil && !deleted {
				return err
			}
			if deleted && change.Name == "" {
				continue
			}
			err = engine.store.FinishCredential(ctx, key, deleted, func(event storage.Event) (json.RawMessage, error) {
				return json.Marshal(box.Seal(nil, nil, value, aad(vault, event)))
			})
			if err != nil {
				return err
			}
		} else if pending := change.Pending; pending != nil {
			var ciphertext []byte
			if json.Unmarshal(pending.Data, &ciphertext) != nil || len(ciphertext) < box.Overhead() {
				return ErrInvalid
			}
			value, err := box.Open(nil, nil, ciphertext, aad(vault, *pending))
			if err != nil {
				return ErrInvalid
			}
			if pending.Kind == "secret_delete" {
				err = engine.secrets.Delete(ctx, key)
			} else {
				err = engine.secrets.Set(ctx, key, value)
			}
			if err != nil {
				return err
			}
			if err = engine.store.FinishCredential(ctx, key, false, nil); err != nil {
				return err
			}
		}
	}
	return nil
}
