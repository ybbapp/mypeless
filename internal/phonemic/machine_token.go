package phonemic

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"

	"github.com/ybbapp/mypeless/internal/domain"
)

const machineSecretKey = "phonemic.machine_secret"

var (
	machineSecretMu sync.Mutex
	processSecret   *[32]byte
)

func WithSecretStore(store domain.SecretStore) Option {
	return func(s *Service) { s.secrets = store }
}

func (s *Service) machineToken() (string, error) {
	return s.deriveMachineToken(false)
}

func (s *Service) deriveMachineToken(rotate bool) (string, error) {
	id, err := s.machineID()
	id = strings.ToUpper(strings.TrimSpace(id))
	if err != nil || id == "" {
		return "", errors.New("machine identifier unavailable")
	}
	secret, err := s.machineSecret(rotate)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, secret[:])
	mac.Write([]byte(signalProtocol + ":" + id))
	return hex.EncodeToString(mac.Sum(nil)[:16]), nil
}

func (s *Service) machineSecret(rotate bool) ([32]byte, error) {
	machineSecretMu.Lock()
	defer machineSecretMu.Unlock()
	var secret [32]byte
	ctx := context.Background()
	if !rotate {
		if s.secrets == nil {
			if processSecret != nil {
				return *processSecret, nil
			}
		} else {
			encoded, err := s.secrets.Get(ctx, machineSecretKey)
			switch {
			case err == nil:
				if len(encoded) != hex.EncodedLen(len(secret)) {
					return secret, errors.New("invalid phone microphone machine secret")
				}
				if _, err := hex.Decode(secret[:], encoded); err != nil {
					return secret, errors.New("invalid phone microphone machine secret")
				}
				return secret, nil
			case !errors.Is(err, domain.ErrNotFound):
				return secret, errors.New("could not read phone microphone machine secret")
			}
		}
	}
	if _, err := rand.Read(secret[:]); err != nil {
		return secret, err
	}
	if s.secrets == nil {
		processSecret = &secret
	} else {
		encoded := make([]byte, hex.EncodedLen(len(secret)))
		hex.Encode(encoded, secret[:])
		if err := s.secrets.Set(ctx, machineSecretKey, encoded); err != nil {
			return secret, errors.New("could not save phone microphone machine secret")
		}
	}
	return secret, nil
}

// Rotate replaces the machine secret and opens a room with the new code.
func (s *Service) Rotate() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed {
		return context.Canceled
	}
	if s.access.loadErr != nil {
		return s.connectionError("phoneMic.deviceError", s.access.loadErr)
	}
	token, err := s.deriveMachineToken(true)
	if err != nil {
		return s.connectionError("phoneMic.secretError", err)
	}
	return s.connect(token)
}
