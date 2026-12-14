package stt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestOMLXTranscribeAndAutoKey(t *testing.T) {
	home := t.TempDir()
	omlxDir := filepath.Join(home, ".omlx")
	if err := os.MkdirAll(omlxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(omlxDir, ".api_key"), []byte("local-omlx-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotAuth, gotModel, gotPrompt, gotLang string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		gotModel = r.FormValue("model")
		gotPrompt = r.FormValue("prompt")
		gotLang = r.FormValue("language")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"测试 update progress 入库","language":"zh"}`))
	}))
	defer server.Close()

	engine := NewOMLX(nil, WithHTTPClient(server.Client()))
	engine.homeDir = func() (string, error) { return home, nil }

	// 1. Qwen3-ASR receives compact custom prompt (custom words prioritized over seeds) and auto-reads ~/.omlx/.api_key.
	res, err := engine.Transcribe(context.Background(), testAudio(), domain.TranscribeOptions{
		Config: domain.STTConfig{
			Provider: domain.STTOMLX,
			BaseURL:  server.URL + "/v1",
			Model:    "Qwen3-ASR-1.7B-4bit",
		},
		ContextualStrings: append([]string{"WDGT", "Antigravity", "CLI"}, seeds...),
	})
	if err != nil {
		t.Fatalf("Transcribe failed: %v", err)
	}
	if res.Text != "测试 update progress 入库" {
		t.Errorf("text = %q", res.Text)
	}
	if gotAuth != "Bearer local-omlx-secret" {
		t.Errorf("Authorization = %q, want Bearer local-omlx-secret", gotAuth)
	}
	if gotModel != "Qwen3-ASR-1.7B-4bit" {
		t.Errorf("model = %q", gotModel)
	}
	if !strings.Contains(gotPrompt, "WDGT") || !strings.Contains(gotPrompt, "Antigravity") || !strings.Contains(gotPrompt, "CLI") {
		t.Errorf("prompt missing custom terms: %q", gotPrompt)
	}
	if gotLang != "" {
		t.Errorf("expected empty language for auto CN-EN, got %q", gotLang)
	}

	// 2. SenseVoiceSmall does not support prompt biasing -> prompt must be omitted.
	gotPrompt = "stale"
	_, err = engine.Transcribe(context.Background(), testAudio(), domain.TranscribeOptions{
		Config: domain.STTConfig{
			Provider: domain.STTOMLX,
			BaseURL:  server.URL + "/v1",
			Model:    "SenseVoiceSmall",
			Language: "zh",
		},
		ContextualStrings: []string{"WDGT", "CLI"},
	})
	if err != nil {
		t.Fatalf("SenseVoice Transcribe failed: %v", err)
	}
	if gotPrompt != "" {
		t.Errorf("SenseVoiceSmall should not receive prompt, got %q", gotPrompt)
	}
	if gotLang != "zh" {
		t.Errorf("language = %q, want zh", gotLang)
	}
}

func TestOMLXTestConnectionVerifiesModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"Qwen3-ASR-1.7B-4bit","model_type":"audio_stt"}]}`))
		case "/v1/audio/transcriptions":
			// 1s silence returns empty text -> ErrNoSpeech -> treated as healthy connection.
			_, _ = w.Write([]byte(`{"text":""}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	engine := NewOMLX(nil, WithHTTPClient(server.Client()))
	engine.homeDir = func() (string, error) { return t.TempDir(), nil }

	// Installed model succeeds
	if err := engine.TestConnection(context.Background(), domain.STTConfig{
		Provider: domain.STTOMLX,
		BaseURL:  server.URL + "/v1",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}); err != nil {
		t.Fatalf("expected installed model to succeed, got: %v", err)
	}

	// Missing model returns ErrInvalidConfig instead of false green light
	err := engine.TestConnection(context.Background(), domain.STTConfig{
		Provider: domain.STTOMLX,
		BaseURL:  server.URL + "/v1",
		Model:    "NonExistent-Model",
	})
	if !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("missing model err = %v, want ErrInvalidConfig", err)
	}
}

func TestOMLXManagerDetectAndDownload(t *testing.T) {
	var downloadedRepo string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"Qwen3.5-4B-MLX-4bit","model_type":"vlm"},
				{"id":"Qwen3-ASR-1.7B-4bit","model_type":"audio_stt"},
				{"id":"GLM-ASR-Nano-2512-8bit","model_type":"audio_stt"}
			]}`))
		case "/admin/api/hf/tasks":
			_, _ = w.Write([]byte(`{"tasks":[{"task_id":"t1","repo_id":"mlx-community/SenseVoiceSmall","status":"downloading","progress":42.5}]}`))
		case "/admin/api/hf/download":
			var body struct {
				RepoID string `json:"repo_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			downloadedRepo = body.RepoID
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	mgr := NewOMLXManager(nil, WithHTTPClient(server.Client()))
	mgr.homeDir = func() (string, error) { return t.TempDir(), nil }
	mgr.detectInstall = func(string) string { return "/Applications/oMLX.app" }

	st := mgr.Detect(context.Background(), server.URL+"/v1", "")
	if !st.Installed || !st.Running {
		t.Fatalf("expected installed+running, got %+v", st)
	}
	if len(st.STTModels) != 2 {
		t.Fatalf("STTModels = %v, want 2 audio_stt models", st.STTModels)
	}
	if len(st.Downloads) != 1 || st.Downloads[0].Progress != 42.5 {
		t.Fatalf("Downloads = %+v", st.Downloads)
	}
	if err := mgr.DownloadModel(context.Background(), server.URL+"/v1", "", "mlx-community/Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatalf("DownloadModel failed: %v", err)
	}
	if downloadedRepo != "mlx-community/Qwen3-ASR-0.6B-8bit" {
		t.Errorf("downloadedRepo = %q", downloadedRepo)
	}
}

func TestOMLXDetectRejectsNonOMLXHTMLServer(t *testing.T) {
	// Simulates another app (e.g. Casdoor SPA) occupying port 8000 and returning HTML 200 OK.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Casdoor</title></head><body></body></html>`))
	}))
	defer server.Close()

	mgr := NewOMLXManager(nil, WithHTTPClient(server.Client()))
	mgr.homeDir = func() (string, error) { return t.TempDir(), nil }
	mgr.detectInstall = func(string) string { return "" }

	st := mgr.Detect(context.Background(), server.URL+"/v1", "")
	if st.Running || st.Installed {
		t.Fatalf("HTML server must not be detected as running/installed oMLX: %+v", st)
	}
	if !st.PortConflict {
		t.Fatalf("expected PortConflict=true when another service answers on port: %+v", st)
	}
	if err := mgr.DownloadModel(context.Background(), server.URL+"/v1", "", "mlx-community/Qwen3-ASR-1.7B-4bit"); err == nil {
		t.Fatalf("expected DownloadModel to reject HTML 200 response from non-oMLX server")
	}
}

func TestSelectOMLXDMGAsset(t *testing.T) {
	assets := []githubReleaseAsset{
		{Name: "omlx-0.8.6-universal2.whl", BrowserDownloadURL: "https://example.invalid/whl"},
		{Name: "oMLX-0.8.6-macos15-sequoia.dmg", BrowserDownloadURL: "https://example.invalid/15.dmg"},
		{Name: "oMLX-0.8.6-macos26-27.dmg", BrowserDownloadURL: "https://example.invalid/26.dmg"},
	}
	a27, err := selectOMLXDMGAsset(assets, 27)
	if err != nil || a27.Name != "oMLX-0.8.6-macos26-27.dmg" {
		t.Fatalf("macOS 27 asset = %+v, err=%v", a27, err)
	}
	a15, err := selectOMLXDMGAsset(assets, 15)
	if err != nil || a15.Name != "oMLX-0.8.6-macos15-sequoia.dmg" {
		t.Fatalf("macOS 15 asset = %+v, err=%v", a15, err)
	}
}

func TestOMLXRecommendedAndPrompt(t *testing.T) {
	recs := OMLXRecommendedModels()
	if len(recs) != 3 {
		t.Fatalf("recommended count = %d, want 3", len(recs))
	}
	ids := []string{recs[0].ID, recs[1].ID, recs[2].ID}
	want := []string{"Qwen3-ASR-1.7B-4bit", "Qwen3-ASR-0.6B-8bit", "SenseVoiceSmall"}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("recommended[%d] = %q, want %q", i, ids[i], want[i])
		}
	}
	zhPrompt := OMLXAISetupPrompt(domain.LanguageChinese, "Qwen3-ASR-1.7B-4bit", "mlx-community/Qwen3-ASR-1.7B-4bit")
	if !strings.Contains(zhPrompt, "jundot/omlx") || !strings.Contains(zhPrompt, "Qwen3-ASR-1.7B-4bit") {
		t.Errorf("unexpected zh AI setup prompt: %q", zhPrompt)
	}
}
