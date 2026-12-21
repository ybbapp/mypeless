package storage

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestRetireManagedSpeech(t *testing.T) {
	for _, tc := range []struct {
		old, want string
		ram       uint64
		download  bool
	}{
		{"Qwen3-ASR-1.7B-4bit", "Qwen3-ASR-1.7B-4bit", 8, false},
		{"mlx-community/Qwen3-ASR-0.6B-8bit", "Qwen3-ASR-0.6B-8bit", 16, false},
		{"SenseVoiceSmall", "Qwen3-ASR-0.6B-4bit", 8, true},
		{"SenseVoiceSmall", "Qwen3-ASR-1.7B-4bit", 12, true},
	} {
		s := domain.Settings{STT: domain.STTConfig{Provider: domain.STTOMLX, OMLXMode: "managed", Model: tc.old, BaseURL: "http://localhost:8888", CredentialKey: "old", Language: "en"}}
		recommend := func() string { return stt.RecommendOmniModel(tc.ram<<30, nil) }
		if !retireOMLX(&s, nil, recommend) || s.STT.Provider != domain.STTSGLangOmni || s.STT.Model != tc.want || s.STT.OMLXMode != "" || s.STT.BaseURL != "" || s.STT.CredentialKey != "" || s.STT.Language != "en" || strings.Contains(s.MigrationNotice, "Download") != tc.download {
			t.Fatalf("%+v => %+v", tc, s)
		}
		if retireOMLX(&s, nil, nil) {
			t.Fatal("migration repeated")
		}
	}
}

func TestRetireManagedLLM(t *testing.T) {
	fallback := domain.LLMConfig{Provider: "ollama", BaseURL: "http://localhost:11434/v1", Model: "local"}
	for _, tc := range []struct {
		codex, backup bool
		want          string
	}{{true, true, "codex"}, {false, true, "ollama"}, {false, false, ""}} {
		s := domain.Settings{AutoPolish: true, LLM: domain.LLMConfig{Provider: "omlx", Model: "old", CredentialKey: "old", FallbackCooldownSeconds: 30}}
		if tc.backup {
			s.LLM.Fallbacks = []domain.LLMConfig{{Provider: "omlx"}, {}, fallback}
		}
		if !retireOMLX(&s, func() bool { return tc.codex }, nil) || s.LLM.Provider != tc.want || s.LLM.CredentialKey != "" || s.AutoPolish != (tc.want != "") || s.LLM.FallbackCooldownSeconds != 30 || (s.MigrationNotice == "") != tc.codex {
			t.Fatalf("%+v => %+v", tc, s)
		}
		if tc.codex && !reflect.DeepEqual(s.LLM.Fallbacks, []domain.LLMConfig{fallback}) {
			t.Fatal(s.LLM)
		}
		if retireOMLX(&s, nil, nil) {
			t.Fatal("migration repeated")
		}
	}
}

func TestRetireExternalProvidersOnReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	open := func() *SQLiteStore {
		s, err := NewSQLiteStore(path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	store := open()
	ctx := t.Context()
	old := domain.DefaultSettings()
	old.STT = domain.STTConfig{Provider: "omlx", BaseURL: "https://speech.example/v1", Model: "speech", CredentialKey: "stt.omlx"}
	old.LLM = domain.LLMConfig{Provider: "omlx", BaseURL: "https://chat.example/v1", Model: "chat", CredentialKey: "chat-slot"}
	if err := store.SaveSettings(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	var first domain.Settings
	for i := range 2 {
		store = open()
		s, err := store.LoadSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Providers) != 2 || s.MigrationNotice != "" || s.STT.Provider != domain.STTOpenAI || s.STT.ProviderID != "migrated-omlx-stt" || s.LLM.Provider != "custom" || s.LLM.ProviderID != "migrated-omlx-llm" {
			t.Fatal(s)
		}
		if s.STT.BaseURL != old.STT.BaseURL || s.STT.Model != old.STT.Model || s.STT.CredentialKey != old.STT.CredentialKey || s.LLM.BaseURL != old.LLM.BaseURL || s.LLM.Model != old.LLM.Model || s.LLM.CredentialKey != old.LLM.CredentialKey || s.LLM.Protocol != domain.ProtocolOpenAICompatible {
			t.Fatal(s)
		}
		if err := store.CheckEndpoints(ctx, s); err != nil {
			t.Fatal(err)
		}
		if i == 1 && !reflect.DeepEqual(s, first) {
			t.Fatal("settings changed on second launch")
		}
		first = s
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
