package stt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestReadOnlyInventory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := domain.DefaultSettings()
	s.LLM = domain.LLMConfig{Provider: "ollama", BaseURL: "http://localhost:11434/PRIVATE", CredentialKey: "PRIVATE", Model: "llama3:8b"}
	s.STT = domain.STTConfig{Provider: domain.STTOpenAI, Model: "bad\nPRIVATE", BaseURL: "https://PRIVATE@example.com"}
	v := inspectModels(s)
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 || v.Configured || v.Running || len(v.Endpoints) != 1 || v.Endpoints[0].Model != "llama3:8b" {
		t.Fatalf("%v %v %+v", files, err, v)
	}
	dir := filepath.Join(home, ".omlx", "models", "SenseVoiceSmall")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"config.json": `{"private":"PRIVATE"}`, "model.safetensors": "weights"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := OMLXManagedConfig{ModelDir: filepath.Dir(dir), APIKey: "PRIVATE", Port: 18765}
	path := filepath.Join(managedDir(home), "managed.json")
	if err := writePrivateJSON(path, cfg); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	v = inspectModels(s)
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || !v.Configured || v.Health != "unknown" || len(v.Models) != 1 || v.Models[0].Capability != "stt" || v.Models[0].State != "downloaded" {
		t.Fatal(v)
	}
	v.MergeVerifiedModels(true, []OMLXModelInfo{{ID: "ok", ModelType: "llm", Loaded: true, Path: "PRIVATE"}, {ID: "bad\nPRIVATE"}, {ID: strings.Repeat("x", 129)}, {ID: "../PRIVATE"}, {ID: "speech", ModelType: "audio_stt"}})
	data, _ := json.Marshal(v)
	if strings.Contains(string(data), "PRIVATE") || len(v.Models) != 2 || v.Models[0].State != "loaded" || v.Models[1].Capability != "stt" {
		t.Fatal(string(data))
	}
}
