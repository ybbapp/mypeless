package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/phonemic"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestComputePanelSave(t *testing.T) {
	ctx := t.Context()
	secrets := native.NewMemorySecretStore()
	host, err := openCompute(ctx, t.TempDir(), secrets, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.close()
	view := ui.NewTester(func() { computePanel(ctx, host) }, 352, 760)
	if err := view.Click("STT API Key"); err != nil {
		t.Fatal(err)
	}
	view.Type("speech-token")
	view.Frame()
	if err := view.Click("STT 保存 / Save"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		view.Frame()
		if slot := host.current(false).credential; slot != "" {
			key, err := secrets.Get(ctx, slot)
			if err != nil || string(key) != "speech-token" || host.current(true).credential != "" {
				t.Fatal("wrong credential saved")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("STT settings not delivered")
}

func TestComputeSettings(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	secrets := native.NewMemorySecretStore()
	phone := phonemic.NewService(phonemic.WithSecretStore(secrets))
	defer phone.Close()
	open := func() *computeHost {
		h, err := openCompute(ctx, dir, secrets, nil, phone)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := open()
	if s := h.ctrl.Snapshot().Settings; s.STT.Provider != domain.STTOpenAI || s.AudioDeviceID != phonemic.DeviceID || !s.AutoInject {
		t.Fatalf("unexpected defaults: %+v", s.STT)
	}
	speech := endpoint{provider: "deepgram", address: "https://api.deepgram.com", model: "nova-3"}
	if err := h.saveEndpoint(ctx, speech, "test-token", false, false); err != nil {
		t.Fatal(err)
	}
	slot := h.current(false).credential
	speech.address = "https://different.example"
	if err := h.saveEndpoint(ctx, speech, "", false, false); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("changed endpoint reused key: %v", err)
	}
	cfg, _ := domain.LLMPreset("ollama")
	if err := h.saveEndpoint(ctx, polishEndpoint(cfg), "", true, true); err != nil {
		t.Fatal(err)
	}
	h.close()
	h = open()
	defer h.close()
	provider, auto, available := h.ctrl.ComputeInfo()
	if provider != domain.STTDeepgram || !auto || !available || h.current(true).address != cfg.BaseURL {
		t.Fatal("compute settings lost on restart")
	}
	if key, err := secrets.Get(ctx, slot); err != nil || string(key) != "test-token" || h.current(false).credential != slot {
		t.Fatal("credential was not stored separately")
	}
}

type modelTransport struct{}

func (modelTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body string
	switch r.URL.Path {
	case "/v1/audio/transcriptions":
		if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("model") != "whisper-1" || len(r.MultipartForm.File["file"]) == 0 {
			return nil, errors.New("missing audio or model")
		}
		body = `{"text":"please send the meeting notes to the team tomorrow morning"}`
	case "/v1/chat/completions":
		body = `{"choices":[{"message":{"content":"Please send the meeting notes to the team tomorrow morning."}}]}`
	default:
		return nil, fmt.Errorf("unexpected model route %s", r.URL.Path)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

type phoneAudio struct {
	buffer domain.AudioBuffer
}

func (phoneAudio) ListDevices(context.Context) ([]domain.AudioDevice, error) {
	return []domain.AudioDevice{{ID: phonemic.DeviceID, Remote: true}}, nil
}

func (a phoneAudio) Start(_ context.Context, opts domain.RecordingOptions) error {
	if opts.DeviceID != phonemic.DeviceID {
		return domain.ErrInvalidConfig
	}
	return nil
}
func (a phoneAudio) Stop(context.Context) (domain.AudioBuffer, error) { return a.buffer, nil }
func (phoneAudio) Samples() <-chan domain.AudioChunk                  { return nil }
func (phoneAudio) LevelsChannel() <-chan float32                      { return nil }
func (phoneAudio) IsRecording() bool                                  { return true }

type foreground struct {
	domain.NativeBridge
	inserted chan domain.InjectionRequest
}

func (f foreground) Permissions(context.Context) (domain.PermissionStatus, error) {
	return domain.PermissionStatus{Accessibility: domain.PermissionGranted}, nil
}
func (f foreground) ActiveApp(context.Context) (domain.ActiveAppContext, error) {
	return domain.ActiveAppContext{AppName: "Notepad", ProcessID: 42}, nil
}
func (f foreground) InjectText(_ context.Context, r domain.InjectionRequest) (domain.InjectionResult, error) {
	f.inserted <- r
	return domain.InjectionResult{Status: domain.OutputInserted}, nil
}

func TestPhoneComputeAndDictation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := storage.NewSQLiteStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	client := &http.Client{Transport: modelTransport{}}
	secrets := native.NewMemorySecretStore()
	desk := foreground{inserted: make(chan domain.InjectionRequest, 1)}
	audio := domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: 16000, Channels: 1}, Samples: make([]float32, 16000), Duration: time.Second}
	for i := range audio.Samples {
		audio.Samples[i] = float32(0.3 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	ctrl, err := startCompute(ctx, dir, pipeline.Deps{
		Store: db, Usage: db, Secrets: secrets, Native: desk, Audio: phoneAudio{buffer: audio},
		STT: stt.NewRegistry(secrets, stt.WithHTTPClient(client)), LLM: llm.NewOpenAIClient(secrets, llm.WithHTTPClient(client)),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Stop(context.Background())
	h := computeHost{ctrl: ctrl, store: db}
	if err := h.saveEndpoint(ctx, endpoint{provider: "openai", address: "http://localhost:8000/v1", model: "whisper-1"}, "", false, false); err != nil {
		t.Fatal(err)
	}
	cfg, _ := domain.LLMPreset("ollama")
	if err := h.saveEndpoint(ctx, polishEndpoint(cfg), "", true, true); err != nil {
		t.Fatal(err)
	}
	const want = "Please send the meeting notes to the team tomorrow morning."
	var backend phonemic.ComputeBackend = ctrl
	result, err := backend.RemoteCompute(ctx, domain.ComputeRequest{Audio: &audio})
	if err != nil || result.FinalText != want || result.RawText == want || result.AIModel != domain.FormatModelWithProvider(cfg.Provider, cfg.Model, "", true) {
		t.Fatalf("keyboard: %+v, %v", result, err)
	}
	if len(desk.inserted) != 0 {
		t.Fatal("keyboard result inserted into desktop")
	}
	dictate := phoneDictation(ctrl)
	for _, action := range []domain.RemoteDictationAction{domain.RemoteStart, domain.RemoteCancel, domain.RemoteStart, domain.RemoteStop} {
		if err := dictate(ctx, action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	select {
	case req := <-desk.inserted:
		if req.Text != want || req.Target.ProcessID != 42 {
			t.Fatalf("injection: %+v", req)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("no injection: %+v", ctrl.Snapshot().Capsule)
	}
	if !errors.Is(dictate(ctx, "invalid"), domain.ErrInvalidConfig) {
		t.Fatal("unknown action accepted")
	}
}
