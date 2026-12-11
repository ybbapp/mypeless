package native

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeSecrets struct {
	err error
}

func (f fakeSecrets) Get(string) ([]byte, error) { return nil, f.err }
func (f fakeSecrets) Delete(string) error        { return f.err }
func (f fakeSecrets) Set(string, []byte) error   { return f.err }

func TestKeychainAdapterMapsMissingSecret(t *testing.T) {
	backendErr := fmt.Errorf("credential service: %w", mygo.ErrSecretNotFound)
	s := keychainStore{secrets: fakeSecrets{err: backendErr}}
	if _, err := s.Get(t.Context(), "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing value returned %v", err)
	}
	if err := s.Delete(t.Context(), "missing"); err != nil {
		t.Fatalf("delete missing key: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Get(ctx, "missing"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Get returned %v", err)
	}
}

func TestMemoryStoreCopiesCredentials(t *testing.T) {
	s := NewMemorySecretStore()
	ctx := t.Context()
	key, original := "provider", []byte("secret")
	if err := s.Set(ctx, key, original); err != nil {
		t.Fatal(err)
	}
	original[0] = 0
	got, err := s.Get(ctx, key)
	if err != nil || !slices.Equal(got, []byte("secret")) {
		t.Fatal("Set kept a caller-owned slice")
	}
	got[0] = 0
	got, err = s.Get(ctx, key)
	if err != nil || !slices.Equal(got, []byte("secret")) {
		t.Fatal("Get returned a mutable store slice")
	}
	for range 2 {
		if err := s.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Get(ctx, key); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Get after Delete returned %v", err)
	}
}
