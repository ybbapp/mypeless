package domain

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProviderPluginReload(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("broken", "{")
	write("override", `{"id":"openai","name":"invalid","protocol":"anthropic","baseUrl":"https://example.com","capabilities":["llm"]}`)
	write("invalid", `{"id":"bad","name":"bad","protocol":"anthropic","baseUrl":"https://example.com","capabilities":["stt"]}`)
	write("ok", `{"id":"relay","name":"Relay","builtin":true,"sourcePath":"fake","protocol":"openai-compatible","baseUrl":"https://example.com","capabilities":["llm","stt"]}`)
	plugins, err := LoadProviderPlugins(dir)
	if err == nil || len(plugins) != len(BuiltinProviderPlugins())+1 {
		t.Fatal(plugins, err)
	}
	m := plugins[len(plugins)-1]
	if m.ID != "relay" || m.Builtin || m.SourcePath != filepath.Join(dir, "ok.json") {
		t.Fatal(m)
	}
	write("ok", "{}")
	if reloaded, _ := LoadProviderPlugins(dir); len(reloaded) != len(BuiltinProviderPlugins()) {
		t.Fatal(reloaded)
	}
}

func TestProviderResolution(t *testing.T) {
	for _, m := range BuiltinProviderPlugins() {
		p := m.Profile("instance")
		if m.ID == "custom" {
			p.BaseURL = "https://example.com/v1"
		}
		p.CredentialKey = "slot"
		s := Settings{Providers: []ProviderProfile{p}}
		for _, cap := range p.Capabilities {
			if cap == "llm" {
				s.LLM = LLMConfig{ProviderID: p.ID}
			} else {
				s.STT = STTConfig{ProviderID: p.ID}
			}
		}
		if err := s.ResolveProviders(); err != nil {
			t.Fatal(m, err)
		}
		if s.LLM.ProviderID != "" && (s.LLM.Model != p.DefaultLLMModel || s.LLM.CredentialKey != "slot" || s.LLM.Protocol != p.Protocol) {
			t.Fatal(s.LLM)
		}
		if s.STT.ProviderID != "" && (s.STT.Model != p.DefaultSTTModel || s.STT.CredentialKey != "slot" || s.STT.Protocol != p.Protocol) {
			t.Fatal(s.STT)
		}
		s.Providers[0].Enabled = false
		if s.ResolveProviders() == nil {
			t.Fatal("accepted disabled profile")
		}
	}
}
