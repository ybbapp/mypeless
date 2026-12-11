package native

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
)

type secrets interface {
	Get(string) ([]byte, error)
	Set(string, []byte) error
	Delete(string) error
}

type keychainStore struct{ secrets secrets }

// NewKeychainSecretStore uses the current MyGo app's Keychain service.
// MyGo resolves the app identifier through its package-level Secrets module.
func NewKeychainSecretStore(_ *mygo.Application) domain.SecretStore {
	return keychainStore{secrets: mygo.Secrets}
}

func (s keychainStore) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	value, err := s.secrets.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, domain.ErrNotFound
	}
	return value, err
}

func (s keychainStore) Set(ctx context.Context, key string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.secrets.Set(key, value)
}

func (s keychainStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := s.secrets.Delete(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil
	}
	return err
}

type memoryStore struct {
	mu     sync.RWMutex
	values map[string][]byte
}

// NewMemorySecretStore creates a process-local store for tests.
func NewMemorySecretStore() domain.SecretStore {
	return &memoryStore{values: make(map[string][]byte)}
}

func (s *memoryStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	value, ok := s.values[key]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return slices.Clone(value), nil
}

func (s *memoryStore) Set(ctx context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.values[key] = slices.Clone(value)
	return nil
}

func (s *memoryStore) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	delete(s.values, key)
	return nil
}
