package phonemic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/stt"
)

type testCompute struct {
	last     domain.ComputeRequest
	snapshot domain.AppSnapshot
}

func (backend *testCompute) Snapshot() domain.AppSnapshot { return backend.snapshot }

func (*testCompute) ComputeInfo() (domain.STTProvider, bool, bool) {
	return domain.STTAppleSpeech, false, true
}

func (backend *testCompute) RemoteCompute(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
	backend.last = req
	return domain.ComputeResult{RawText: req.Text, FinalText: "final", Scene: req.Scene, AIModel: "ai", STTModel: "stt"}, ctx.Err()
}

func TestComputeHTTP(t *testing.T) {
	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	service.state.HostName = "desk"
	service.SetHostVersion("1.2", 1)
	service.access.list = []Device{{DeviceID: "removed", Status: Blocked}}
	backend := &testCompute{}
	handler := service.computeHandler(room, backend)
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))
	call := func(path, auth, device string, body []byte, status int) map[string]any {
		t.Helper()
		method := http.MethodPost
		if path == "ping" {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, "/api/compute/"+path, bytes.NewReader(body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Mypeless-Device-ID", device)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var result map[string]any
		if response.Code != status || json.Unmarshal(response.Body.Bytes(), &result) != nil || result["ok"] != (status == 200) {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body.String())
		}
		return result
	}
	for _, path := range []string{"ping", "polish", "dictate"} {
		call(path, "", "", nil, 401)
		call(path, "Bearer "+testCode, "", nil, 401)
		call(path, bearer, "removed", nil, 403)
	}
	info := call("ping", bearer, "phone", nil, 200)
	if info["hostName"] != "desk" || info["os"] != runtime.GOOS || info["version"] != "1.2" || info["aiEnabled"] != false || info["aiConfigured"] != true || info["sttEngine"] != string(domain.STTAppleSpeech) || info["remoteEnabled"] != false || info["injectEnabled"] != false {
		t.Fatal(info)
	}
	speech := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"text":"实时预览"}`)
	}))
	defer speech.Close()
	backend.snapshot.Settings.STT = domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: speech.URL}
	previewPCM := make([]byte, sampleRate*2)
	for i := range sampleRate {
		v := int16(0.25 * 32767 * math.Sin(2*math.Pi*440*float64(i)/sampleRate))
		binary.LittleEndian.PutUint16(previewPCM[i*2:], uint16(v))
	}
	for _, format := range []string{"pcm16", "preview-pcm16"} {
		got := call("dictate?preview=1&format="+format, bearer, "phone", previewPCM, 200)
		if got["finalText"] != "实时预览" || got["aiModel"] != nil || backend.last.Audio != nil || got["elapsedMs"].(float64) >= 1200 {
			t.Fatal(got, backend.last)
		}
	}
	t.Run("shared", func(t *testing.T) {
		const start = "shared-dictate?action=start"
		call(start, "", "phone", nil, 401)
		call(start, bearer, "", nil, 403)
		call(start, bearer, "removed", nil, 403)
		p := &peer{deviceID: "phone", connected: true, pcmOpen: true}
		room.controller = p
		service.state.Connected = true
		service.lastPCM = time.Now().Add(-3 * time.Second)
		if call(start, bearer, "phone", nil, 200)["shared"] != false {
			t.Fatal("stale stream")
		}
		service.receivePCM(room, p, nil, []byte{0, 64})
		service.state.Muted = true
		if call(start, bearer, "phone", nil, 200)["shared"] != false {
			t.Fatal("muted stream")
		}
		service.state.Muted = false
		if call(start, bearer, "other", nil, 200)["shared"] != false {
			t.Fatal("wrong peer")
		}
		begin := func() string {
			res := call(start, bearer, "phone", nil, 200)
			id, _ := res["sessionId"].(string)
			if res["shared"] != true || id == "" {
				t.Fatal(res)
			}
			return "&sessionId=" + id
		}
		id := begin()
		if err := service.Start(t.Context(), domain.RecordingOptions{}); err != nil {
			t.Fatal(err)
		}
		sharedPCM := make([]byte, sampleRate*2)
		for i := range sampleRate {
			v := int16(0.5 * math.Sqrt2 * 32767 * math.Sin(2*math.Pi*440*float64(i)/sampleRate))
			binary.LittleEndian.PutUint16(sharedPCM[i*2:], uint16(v))
		}
		service.receivePCM(room, p, nil, sharedPCM)
		const preview = "shared-dictate?action=preview"
		const stop = "shared-dictate?action=stop"
		const cancel = "shared-dictate?action=cancel"
		call(preview+id, bearer, "other", nil, 404)
		call(stop+id, bearer, "other", nil, 404)
		got := call(preview+id, bearer, "phone", nil, 200)
		if rms, _ := got["rms"].(float64); got["text"] != "实时预览" || math.Abs(rms-0.5) > 0.01 || backend.last.Audio != nil {
			t.Fatal(got)
		}
		if call(preview+id, bearer, "phone", nil, 200)["text"] != "" {
			t.Fatal("duplicate preview")
		}
		service.receivePCM(room, p, nil, []byte{0, 32})
		got = call(stop+id, bearer, "phone", nil, 200)
		if got["text"] != "final" || backend.last.SkipPolish || len(backend.last.Audio.Samples) != sampleRate+1 {
			t.Fatal(got)
		}
		call(stop+id, bearer, "phone", nil, 404)
		service.receivePCM(room, p, nil, []byte{0, 32})
		desktop, err := service.Stop(t.Context())
		if err != nil || len(desktop.Samples) != sampleRate+2 {
			t.Fatal("desktop recorder affected", err)
		}
		id = begin()
		call(cancel+id, bearer, "phone", nil, 200)
		call(preview+id, bearer, "phone", nil, 404)
		id = begin()
		value, _ := sharedCaptures.Load(room)
		value.(*sharedCapture).timer.Reset(time.Millisecond)
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if _, ok := sharedCaptures.Load(room); !ok {
				break
			}
			time.Sleep(time.Millisecond)
		}
		call(stop+id, bearer, "phone", nil, 404)
	})
	text := call("polish", bearer, "", []byte(`{"text":"你好","deviceName":"鱼@iPhone","appName":"WeChat","scene":"chat"}`), 200)
	if text["rawText"] != "你好" || text["finalText"] != "final" || text["aiModel"] != "ai" || text["elapsedMs"] == nil || backend.last.DeviceName != "鱼@iPhone" || backend.last.AppName != "WeChat" {
		t.Fatal(text, backend.last)
	}
	for _, path := range []string{"polish", "dictate?format=wav", "dictate?format=pcm16", "dictate?format=mp3"} {
		call(path, bearer, "", []byte{1}, 400)
	}
	call("polish", bearer, "", make([]byte, computeLimit+1), 413)
	pcm := call("dictate?format=pcm16&scene=code&skipPolish=true&deviceName=phone&appName=IDE", bearer, "", []byte{0, 128, 0, 64}, 200)
	audio := backend.last.Audio
	if pcm["sttModel"] != "stt" || pcm["scene"] != "code" || !backend.last.SkipPolish || backend.last.DeviceName != "phone" || backend.last.AppName != "IDE" || audio.Format.SampleRate != 16000 || audio.Format.Channels != 1 || audio.Duration != 125*time.Microsecond || audio.Samples[0] != -1 || audio.Samples[1] != 0.5 {
		t.Fatal(pcm, backend.last, audio)
	}
	samples := make([]float32, 1600)
	samples[20] = 0.8
	wav, err := stt.EncodeWAV(domain.AudioBuffer{Samples: samples, Format: audio.Format})
	if err != nil {
		t.Fatal(err)
	}
	call("dictate?format=wav", bearer, "", wav, 200)
	if backend.last.Audio.Format != audio.Format || len(backend.last.Audio.Samples) != (len(wav)-44)/2 {
		t.Fatal("wrong WAV frames")
	}
	service.room = nil
	call("ping", bearer, "", nil, 401)
}

func TestComputeListenerLifecycle(t *testing.T) {
	option := func(service *Service) {
		service.SetCompute(&testCompute{})
		service.advertiseBonjour = func(string, int) func() { return func() {} }
	}
	first := newLoopbackWithKeepalive(t, 25*time.Second, option)
	second := newLoopbackWithKeepalive(t, 25*time.Second, option)
	port := func(service *Service) int {
		service.mu.Lock()
		defer service.mu.Unlock()
		data, err := json.Marshal(service.hostInfoLocked(service.room, "127.0.0.1"))
		var message struct {
			Type string `json:"type"`
			Port int    `json:"computePort"`
		}
		if err != nil || json.Unmarshal(data, &message) != nil || message.Type != "host-info" || message.Port != service.room.computePort {
			t.Fatalf("bad host-info: %s", data)
		}
		return message.Port
	}
	if port(first.svc) == 0 || port(second.svc) == 0 || port(first.svc) == port(second.svc) {
		t.Fatal("expected distinct listeners")
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/api/compute/ping", port(second.svc))
	client := http.Client{Timeout: time.Second}
	response, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal(response.StatusCode)
	}
	second.svc.Disconnect()
	if response, err := client.Get(url); err == nil {
		response.Body.Close()
		t.Fatal("listener survived disconnect")
	}
}

type streamCompute struct {
	testCompute
	release chan struct{}
}

func (b *streamCompute) RemoteCompute(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
	if !req.ExplicitPolish || req.OnDelta == nil {
		return domain.ComputeResult{}, domain.ErrInvalidConfig
	}
	req.OnDelta("你好")
	select {
	case <-ctx.Done():
		return domain.ComputeResult{}, ctx.Err()
	case <-b.release:
	}
	return domain.ComputeResult{FinalText: "你好。"}, nil
}
func TestComputeStreamBeforeFinal(t *testing.T) {
	s := NewService()
	room := &pairing{ctx: t.Context()}
	s.room = room
	s.state.DeviceID = testCode
	backend := &streamCompute{release: make(chan struct{}, 1)}
	server := httptest.NewServer(s.computeHandler(room, backend))
	defer server.Close()
	defer close(backend.release)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/api/compute/polish", bytes.NewBufferString(`{"text":"你好"}`))
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode))))
	req.Header.Set("Accept", "application/x-ndjson")
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	decoder := json.NewDecoder(res.Body)
	var event, final map[string]any
	if err := decoder.Decode(&event); err != nil || event["delta"] != "你好" {
		t.Fatal(event, err)
	}
	backend.release <- struct{}{}
	if err := decoder.Decode(&final); err != nil || final["ok"] != true || final["finalText"] != "你好。" {
		t.Fatal(final, err)
	}
}

type injectCompute struct {
	testCompute
	text string
	err  error
}

func (b *injectCompute) RemoteCompute(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
	b.last = req
	if b.err != nil {
		return domain.ComputeResult{}, b.err
	}
	return domain.ComputeResult{RawText: b.text, FinalText: b.text, Scene: req.Scene}, ctx.Err()
}

type fakeInjector struct {
	fakeRemote
	injected domain.InjectionRequest
	err      error
}

func (f *fakeInjector) InjectText(_ context.Context, req domain.InjectionRequest) (domain.InjectionResult, error) {
	f.injected = req
	return domain.InjectionResult{}, f.err
}

func TestComputeDictateInject(t *testing.T) {
	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	service.state.HostName = "desk"
	service.access.list = []Device{{DeviceID: "blocked-watch", Status: Blocked}}
	backend := &injectCompute{text: "你好世界"}
	handler := service.computeHandler(room, backend)
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))
	pcm := []byte{0, 64, 0, 32}
	call := func(path, auth, device string, body []byte, status int) map[string]any {
		t.Helper()
		method := http.MethodPost
		if path == "ping" {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, "/api/compute/"+path, bytes.NewReader(body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Mypeless-Device-ID", device)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var result map[string]any
		if response.Code != status || json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("%s: got %d %s (want %d)", path, response.Code, response.Body.String(), status)
		}
		return result
	}

	call("dictate?format=pcm16&inject=1", "", "watch", pcm, 401)
	call("dictate?format=pcm16&inject=1", bearer, "blocked-watch", pcm, 403)
	call("dictate?format=pcm16&inject=maybe", bearer, "watch", pcm, 400)
	call("dictate?format=pcm16&preview=1&inject=1", bearer, "watch", pcm, 400)

	// Remote disabled rejects before calling RemoteCompute.
	if got := call("dictate?format=pcm16&inject=1", bearer, "watch", pcm, 403); got["error"] != "remote_disabled" || backend.last.Audio != nil {
		t.Fatalf("remote disabled: %v", got)
	}
	desk := &fakeRemote{calls: make(chan string, 4)}
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, false)
	if info := call("ping", bearer, "watch", nil, 200); info["remoteEnabled"] != true || info["injectEnabled"] != false {
		t.Fatalf("ping without accessibility: %v", info)
	}
	if got := call("dictate?format=pcm16&inject=1", bearer, "watch", pcm, 403); got["error"] != "permission_required" || backend.last.Audio != nil {
		t.Fatalf("missing accessibility: %v", got)
	}

	// Success via RemoteDesktop.TypeRemoteText.
	service.SetRemoteState(true, true)
	if info := call("ping", bearer, "watch", nil, 200); info["remoteEnabled"] != true || info["injectEnabled"] != true {
		t.Fatalf("ping ready: %v", info)
	}
	got := call("dictate?format=pcm16&inject=1&deviceName=Apple%20Watch&appName=Mypeless%20Watch", bearer, "watch", pcm, 200)
	if got["ok"] != true || got["injected"] != true || got["finalText"] != "你好世界" {
		t.Fatalf("inject via TypeRemoteText: %v", got)
	}
	select {
	case typed := <-desk.calls:
		if typed != "你好世界" {
			t.Fatalf("unexpected typed text: %q", typed)
		}
	default:
		t.Fatal("expected TypeRemoteText call")
	}
	if backend.last.DeviceName != "Apple Watch" || backend.last.AppName != "Mypeless Watch" {
		t.Fatalf("unexpected request metadata: %+v", backend.last)
	}

	// No speech maps to 422 no_speech without attempting injection.
	backend.err = domain.ErrNoSpeech
	if got := call("dictate?format=pcm16&inject=1", bearer, "watch", pcm, 422); got["error"] != "no_speech" || len(desk.calls) != 0 {
		t.Fatalf("no speech: %v calls=%d", got, len(desk.calls))
	}

	// Long text uses InjectText when implemented by the desktop bridge.
	longText := strings.Repeat("测", 600)
	backend.err = nil
	backend.text = longText
	injector := &fakeInjector{}
	service.SetRemote(injector, nil)
	service.SetRemoteState(true, true)
	got = call("dictate?format=pcm16&inject=true", bearer, "watch", pcm, 200)
	if got["ok"] != true || got["injected"] != true || injector.injected.Text != longText || !injector.injected.ProtectClipboard || injector.injected.Mode != domain.InjectAtCursor {
		t.Fatalf("inject via InjectText: %v req=%+v", got, injector.injected)
	}

	// Injection failure is reported honestly with finalText retained.
	injector.err = domain.ErrPasteUnconfirmed
	got = call("dictate?format=pcm16&inject=1", bearer, "watch", pcm, 502)
	if got["ok"] != false || got["injected"] != false || got["copied"] != false || got["error"] != "inject_failed" || got["finalText"] != longText {
		t.Fatalf("inject failure: %v", got)
	}
}

type fakeClipboardInjector struct {
	fakeInjector
	clipboard string
	clipErr   error
}

func (f *fakeClipboardInjector) ClipboardWrite(_ context.Context, text string) error {
	if f.clipErr != nil {
		return f.clipErr
	}
	f.clipboard = text
	return nil
}

type watchFullBackend struct {
	testCompute
	begun     []string
	cancelled []string
	lastReq   domain.ComputeRequest
	text      string
	outcome   domain.RemoteInjectOutcome
	err       error
	useInject bool
}

func (b *watchFullBackend) BeginRemoteDictationCapsule(deviceName, sessionID string) {
	b.begun = append(b.begun, deviceName+"|"+sessionID)
}

func (b *watchFullBackend) CancelRemoteDictationCapsule(sessionID string) {
	b.cancelled = append(b.cancelled, sessionID)
}

func (b *watchFullBackend) RemoteComputeWithInject(
	ctx context.Context,
	req domain.ComputeRequest,
	inject func(context.Context, string) (domain.InjectionResult, error),
) (domain.ComputeResult, domain.RemoteInjectOutcome, error) {
	b.lastReq = req
	if b.err != nil {
		return domain.ComputeResult{}, domain.RemoteInjectOutcome{}, b.err
	}
	res := domain.ComputeResult{RawText: b.text, FinalText: b.text, Scene: req.Scene, STTModel: "Apple Speech"}
	if b.useInject && inject != nil {
		_, err := inject(ctx, res.FinalText)
		if err == nil {
			return res, domain.RemoteInjectOutcome{Injected: true}, nil
		}
		return res, domain.RemoteInjectOutcome{Err: err}, nil
	}
	return res, b.outcome, nil
}

func TestComputeWatchStateHTTP(t *testing.T) {
	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	service.access.list = []Device{{DeviceID: "blocked-watch", Status: Blocked}}
	backend := &watchFullBackend{}
	handler := service.computeHandler(room, backend)
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))

	do := func(method, auth, device, body string, wantStatus int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, "/api/compute/watch-state", strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Mypeless-Device-ID", device)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		if rec.Code != wantStatus || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("%s %s: got %d %s (want %d)", method, body, rec.Code, rec.Body.String(), wantStatus)
		}
		return out
	}

	// Auth, blocked device, method, and payload validation.
	do(http.MethodPost, "", "watch", `{"state":"listening"}`, 401)
	do(http.MethodPost, bearer, "blocked-watch", `{"state":"listening"}`, 403)
	do(http.MethodGet, bearer, "watch", "", 405)
	do(http.MethodPost, bearer, "watch", `not-json`, 400)
	do(http.MethodPost, bearer, "watch", `{"state":"unknown"}`, 400)
	do(http.MethodPost, bearer, "watch", `{}`, 400)

	// Remote disabled & accessibility permission checks.
	if got := do(http.MethodPost, bearer, "watch", `{"state":"listening","deviceName":"Apple Watch","sessionId":"s1"}`, 403); got["error"] != "remote_disabled" {
		t.Fatalf("remote disabled: %v", got)
	}
	desk := &fakeRemote{calls: make(chan string, 2)}
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, false)
	if got := do(http.MethodPost, bearer, "watch", `{"state":"listening","deviceName":"Apple Watch","sessionId":"s1"}`, 403); got["error"] != "permission_required" {
		t.Fatalf("permission required: %v", got)
	}
	if len(backend.begun) != 0 || len(backend.cancelled) != 0 {
		t.Fatalf("unexpected notifier calls before ready: begun=%v cancelled=%v", backend.begun, backend.cancelled)
	}

	// Ready: listening -> BeginRemoteDictationCapsule, cancelled -> CancelRemoteDictationCapsule.
	service.SetRemoteState(true, true)
	if got := do(http.MethodPost, bearer, "watch", `{"state":"listening","deviceName":"Apple Watch","sessionId":"s1"}`, 200); got["ok"] != true {
		t.Fatalf("listening: %v", got)
	}
	if got := do(http.MethodPost, bearer, "watch", `{"state":"cancelled","deviceName":"Apple Watch","sessionId":"s1"}`, 200); got["ok"] != true {
		t.Fatalf("cancelled: %v", got)
	}
	if len(backend.begun) != 1 || backend.begun[0] != "Apple Watch|s1" {
		t.Fatalf("begun = %v", backend.begun)
	}
	if len(backend.cancelled) != 1 || backend.cancelled[0] != "s1" {
		t.Fatalf("cancelled = %v", backend.cancelled)
	}
}

func TestComputeDictateInjectCopiedFallbackAndRemoteInjectBackend(t *testing.T) {
	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))
	pcm := []byte{0, 64, 0, 32}

	t.Run("mock_backend_with_clipboard_fallback", func(t *testing.T) {
		backend := &injectCompute{text: "兜底复制内容"}
		clipDesk := &fakeClipboardInjector{}
		service.SetRemote(clipDesk, nil)
		service.SetRemoteState(true, true)
		handler := service.computeHandler(room, backend)

		call := func(path string, wantStatus int) map[string]any {
			t.Helper()
			req := httptest.NewRequest(http.MethodPost, "/api/compute/"+path, bytes.NewReader(pcm))
			req.Header.Set("Authorization", bearer)
			req.Header.Set("X-Mypeless-Device-ID", "watch")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			var out map[string]any
			if rec.Code != wantStatus || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
				t.Fatalf("%s: got %d %s (want %d)", path, rec.Code, rec.Body.String(), wantStatus)
			}
			return out
		}

		// Inject success -> 200 ok=true, injected=true, copied=false.
		got := call("dictate?format=pcm16&inject=1", 200)
		if got["ok"] != true || got["injected"] != true || got["copied"] != false || got["finalText"] != "兜底复制内容" {
			t.Fatalf("inject success: %v", got)
		}

		// Paste unconfirmed + clipboard fallback succeeds -> 200 ok=true, injected=false, copied=true.
		clipDesk.err = domain.ErrPasteUnconfirmed
		got = call("dictate?format=pcm16&inject=1", 200)
		if got["ok"] != true || got["injected"] != false || got["copied"] != true || got["finalText"] != "兜底复制内容" || clipDesk.clipboard != "兜底复制内容" {
			t.Fatalf("copied fallback: %v clipboard=%q", got, clipDesk.clipboard)
		}

		// Secure field must NOT copy -> 502 ok=false, injected=false, copied=false.
		clipDesk.clipboard = "preserved"
		clipDesk.err = domain.ErrSecureField
		got = call("dictate?format=pcm16&inject=1", 502)
		if got["ok"] != false || got["injected"] != false || got["copied"] != false || got["error"] != "inject_failed" || clipDesk.clipboard != "preserved" {
			t.Fatalf("secure field: %v clipboard=%q", got, clipDesk.clipboard)
		}

		// Clipboard write error -> 502 ok=false, injected=false, copied=false.
		clipDesk.err = domain.ErrPasteUnconfirmed
		clipDesk.clipErr = errors.New("clipboard unavailable")
		got = call("dictate?format=pcm16&inject=1", 502)
		if got["ok"] != false || got["injected"] != false || got["copied"] != false || got["error"] != "inject_failed" {
			t.Fatalf("clipboard failure: %v", got)
		}
	})

	t.Run("remote_inject_backend_session_and_inject0_isolation", func(t *testing.T) {
		backend := &watchFullBackend{text: "手表全链路测试"}
		desk := &fakeInjector{}
		service.SetRemote(desk, nil)
		service.SetRemoteState(true, true)
		handler := service.computeHandler(room, backend)

		call := func(path string, wantStatus int) map[string]any {
			t.Helper()
			req := httptest.NewRequest(http.MethodPost, "/api/compute/"+path, bytes.NewReader(pcm))
			req.Header.Set("Authorization", bearer)
			req.Header.Set("X-Mypeless-Device-ID", "watch")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			var out map[string]any
			if rec.Code != wantStatus || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
				t.Fatalf("%s: got %d %s (want %d)", path, rec.Code, rec.Body.String(), wantStatus)
			}
			return out
		}

		// inject=1 forwards sessionId and returns ok=true, injected=true, copied=false.
		backend.useInject = true
		got := call("dictate?format=pcm16&inject=1&sessionId=watch-sess-9&deviceName=Apple%20Watch", 200)
		if got["ok"] != true || got["injected"] != true || got["copied"] != false || backend.lastReq.SessionID != "watch-sess-9" {
			t.Fatalf("inject=1 success: %v req=%+v", got, backend.lastReq)
		}

		// inject=1 copied fallback -> 200 ok=true, injected=false, copied=true.
		backend.useInject = false
		backend.outcome = domain.RemoteInjectOutcome{Injected: false, Copied: true, Err: domain.ErrPasteUnconfirmed}
		got = call("dictate?format=pcm16&inject=1&sessionId=watch-sess-10", 200)
		if got["ok"] != true || got["injected"] != false || got["copied"] != true || got["finalText"] != "手表全链路测试" {
			t.Fatalf("inject=1 copied: %v", got)
		}

		// inject=0 uses plain RemoteCompute (no injected/copied fields, zero regression).
		backend.lastReq = domain.ComputeRequest{}
		got = call("dictate?format=pcm16&inject=0", 200)
		if got["ok"] != true || got["finalText"] != "final" || got["injected"] != nil || got["copied"] != nil || backend.lastReq.Audio != nil {
			t.Fatalf("inject=0 regression: %v lastInjectReq=%+v", got, backend.lastReq)
		}
	})
}

func TestBonjourTXTRecord(t *testing.T) {
	tooLong := strings.Repeat("x", 256)
	raw := encodeTXTRecord([]string{"", "v=1", "host=mac.local", tooLong})
	want := append([]byte{3}, "v=1"...)
	want = append(want, 14)
	want = append(want, "host=mac.local"...)
	if !bytes.Equal(raw, want) {
		t.Fatalf("encodeTXTRecord: got %q want %q", raw, want)
	}
}

func TestComputeBonjourLifecycle(t *testing.T) {
	var gotHost string
	var gotPort int
	stopped := false
	svc := NewService(func(s *Service) {
		s.SetCompute(&testCompute{})
		s.hostInfo = func() (string, []string) { return "test-mac.local", []string{"127.0.0.1"} }
		s.advertiseBonjour = func(host string, port int) func() {
			gotHost, gotPort = host, port
			return func() { stopped = true }
		}
	})
	room := &pairing{ctx: t.Context()}
	svc.room = room
	cleanup := svc.startCompute(room, &testCompute{})
	if gotHost != "test-mac.local" || gotPort <= 0 || gotPort != room.computePort || stopped {
		t.Fatalf("unexpected bonjour start: host=%q port=%d roomPort=%d stopped=%v", gotHost, gotPort, room.computePort, stopped)
	}
	cleanup()
	if !stopped {
		t.Fatal("expected bonjour registration to stop on cleanup")
	}
}

type watchStreamMockBackend struct {
	watchFullBackend
	mu           sync.Mutex
	streamCalls  atomic.Int32
	injectCalls  atomic.Int32
	receivedPCM  []byte
	partials     []string
	resultText   string
	blockFinal   chan struct{}
	finalEntered chan struct{}
	cancelSeen   chan struct{}
	outcome      domain.RemoteInjectOutcome
	streamErr    error
}

func (b *watchStreamMockBackend) RemoteComputeWithInject(
	ctx context.Context,
	req domain.ComputeRequest,
	inject func(context.Context, string) (domain.InjectionResult, error),
) (domain.ComputeResult, domain.RemoteInjectOutcome, error) {
	b.injectCalls.Add(1)
	b.mu.Lock()
	text := b.resultText
	outcome := b.outcome
	b.mu.Unlock()
	if text == "" {
		text = "fallback-text"
	}
	if !outcome.Injected && !outcome.Copied && outcome.Err == nil {
		outcome.Injected = true
	}
	if inject != nil && outcome.Injected {
		if _, err := inject(ctx, text); err != nil {
			return domain.ComputeResult{RawText: text, FinalText: text}, domain.RemoteInjectOutcome{Err: err}, nil
		}
	}
	return domain.ComputeResult{RawText: text, FinalText: text, STTModel: "Apple Speech"}, outcome, nil
}

func (b *watchStreamMockBackend) RunRemoteStream(
	ctx context.Context,
	req domain.ComputeRequest,
	audioFormat domain.AudioFormat,
	chunks <-chan []byte,
	onPartial func(string),
	inject func(context.Context, string) (domain.InjectionResult, error),
) (domain.ComputeResult, domain.RemoteInjectOutcome, error) {
	b.streamCalls.Add(1)
	b.mu.Lock()
	partials := append([]string(nil), b.partials...)
	blockFinal := b.blockFinal
	finalEntered := b.finalEntered
	cancelSeen := b.cancelSeen
	text := b.resultText
	outcome := b.outcome
	streamErr := b.streamErr
	b.mu.Unlock()

	var collected []byte
	partialIdx := 0
readLoop:
	for {
		select {
		case <-ctx.Done():
			if cancelSeen != nil {
				select {
				case cancelSeen <- struct{}{}:
				default:
				}
			}
			return domain.ComputeResult{}, domain.RemoteInjectOutcome{}, ctx.Err()
		case frame, ok := <-chunks:
			if !ok {
				break readLoop
			}
			collected = append(collected, frame...)
			if onPartial != nil && partialIdx < len(partials) {
				onPartial(partials[partialIdx])
				partialIdx++
			}
		}
	}
	if ctx.Err() != nil {
		if cancelSeen != nil {
			select {
			case cancelSeen <- struct{}{}:
			default:
			}
		}
		return domain.ComputeResult{}, domain.RemoteInjectOutcome{}, ctx.Err()
	}
	b.mu.Lock()
	b.receivedPCM = append([]byte(nil), collected...)
	b.mu.Unlock()

	if finalEntered != nil {
		select {
		case finalEntered <- struct{}{}:
		default:
		}
	}
	if blockFinal != nil {
		select {
		case <-blockFinal:
		case <-ctx.Done():
			return domain.ComputeResult{}, domain.RemoteInjectOutcome{}, ctx.Err()
		}
	}
	if streamErr != nil {
		return domain.ComputeResult{}, domain.RemoteInjectOutcome{}, streamErr
	}
	if len(collected) == 0 {
		return domain.ComputeResult{}, domain.RemoteInjectOutcome{}, domain.ErrNoSpeech
	}
	b.injectCalls.Add(1)
	if !outcome.Injected && !outcome.Copied && outcome.Err == nil {
		outcome.Injected = true
	}
	if inject != nil && outcome.Injected {
		if _, err := inject(ctx, text); err != nil {
			return domain.ComputeResult{RawText: text, FinalText: text}, domain.RemoteInjectOutcome{Err: err}, nil
		}
	}
	return domain.ComputeResult{RawText: text, FinalText: text, STTModel: "Apple Speech"}, outcome, nil
}

func TestComputeWatchStreamWSAndSessionDedup(t *testing.T) {
	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	service.access.list = []Device{{DeviceID: "blocked-watch", Status: Blocked}}
	backend := &watchStreamMockBackend{
		partials:   []string{"你好", "你好世界"},
		resultText: "你好世界",
	}
	server := httptest.NewServer(service.computeHandler(room, backend))
	defer server.Close()

	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))
	wsBase := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/compute/watch-stream"

	// 1. Pre-upgrade HTTP auth, method, query & remote-permission checks.
	checkHTTP := func(method, path, auth, device string, wantStatus int, wantErr string) {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+"/api/compute/"+path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if device != "" {
			req.Header.Set("X-Mypeless-Device-ID", device)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(res.Body).Decode(&body)
		if res.StatusCode != wantStatus || (wantErr != "" && body["error"] != wantErr) {
			t.Fatalf("%s %s: got %d %v (want %d %q)", method, path, res.StatusCode, body, wantStatus, wantErr)
		}
	}
	checkHTTP(http.MethodGet, "watch-stream", "", "watch-1", 401, "")
	checkHTTP(http.MethodGet, "watch-stream", bearer, "blocked-watch", 403, "")
	checkHTTP(http.MethodPost, "watch-stream", bearer, "watch-1", 405, "")
	checkHTTP(http.MethodGet, "watch-stream?sampleRate=100", bearer, "watch-1", 400, "")
	checkHTTP(http.MethodGet, "watch-stream?scene=invalid", bearer, "watch-1", 400, "")
	checkHTTP(http.MethodGet, "watch-stream", bearer, "watch-1", 403, "remote_disabled")

	desk := &fakeRemote{calls: make(chan string, 16)}
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, false)
	checkHTTP(http.MethodGet, "watch-stream", bearer, "watch-1", 403, "permission_required")
	service.SetRemoteState(true, true)

	dialWS := func(query string) *websocket.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		hdr := http.Header{
			"Authorization":        []string{bearer},
			"X-Mypeless-Device-ID": []string{"watch-1"},
		}
		ws, _, err := websocket.Dial(ctx, wsBase+"?"+query, &websocket.DialOptions{HTTPHeader: hdr})
		if err != nil {
			t.Fatalf("ws dial %s: %v", query, err)
		}
		return ws
	}
	readEvent := func(ws *websocket.Conn) map[string]any {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("ws read: %v", err)
		}
		var ev map[string]any
		if err := json.Unmarshal(data, &ev); err != nil {
			t.Fatalf("ws unmarshal %s: %v", data, err)
		}
		return ev
	}

	// 2. Happy path: ready -> PCM binary chunks -> live partials -> ping/pong -> stop -> result.
	ws := dialWS("sessionId=sess-happy&sampleRate=16000&channels=1&deviceName=Apple%20Watch")
	if ev := readEvent(ws); ev["type"] != "ready" || ev["sessionId"] != "sess-happy" {
		t.Fatalf("unexpected ready event: %v", ev)
	}
	pcm := []byte{0, 32, 0, 64, 0, 16, 0, 48}
	if err := ws.Write(t.Context(), websocket.MessageBinary, pcm); err != nil {
		t.Fatal(err)
	}
	if ev := readEvent(ws); ev["type"] != "partial" || ev["text"] != "你好" {
		t.Fatalf("expected first partial, got %v", ev)
	}
	if err := ws.Write(t.Context(), websocket.MessageText, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatal(err)
	}
	if ev := readEvent(ws); ev["type"] != "pong" {
		t.Fatalf("expected pong, got %v", ev)
	}
	if err := ws.Write(t.Context(), websocket.MessageBinary, pcm); err != nil {
		t.Fatal(err)
	}
	if ev := readEvent(ws); ev["type"] != "partial" || ev["text"] != "你好世界" {
		t.Fatalf("expected second partial, got %v", ev)
	}
	if err := ws.Write(t.Context(), websocket.MessageText, []byte(`{"type":"stop"}`)); err != nil {
		t.Fatal(err)
	}
	if ev := readEvent(ws); ev["type"] != "result" || ev["ok"] != true || ev["injected"] != true || ev["copied"] != false || ev["finalText"] != "你好世界" {
		t.Fatalf("unexpected final result: %v", ev)
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")
	if typed := <-desk.calls; typed != "你好世界" {
		t.Fatalf("typed = %q", typed)
	}

	// 3. Explicit cancel: sends cancelled and never injects.
	cancelSeen := make(chan struct{}, 1)
	backend.mu.Lock()
	backend.cancelSeen = cancelSeen
	backend.mu.Unlock()
	wsCancel := dialWS("sessionId=sess-cancel&sampleRate=16000&channels=1")
	_ = readEvent(wsCancel) // ready
	if err := wsCancel.Write(t.Context(), websocket.MessageText, []byte(`{"type":"cancel"}`)); err != nil {
		t.Fatal(err)
	}
	if ev := readEvent(wsCancel); ev["type"] != "cancelled" {
		t.Fatalf("expected cancelled event, got %v", ev)
	}
	_ = wsCancel.Close(websocket.StatusNormalClosure, "")
	select {
	case <-cancelSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not observe cancel")
	}

	// 4. Unexpected disconnect BEFORE stop -> cancels stream cleanly, does NOT commit dedup,
	//    and HTTP fallback with the same sessionId succeeds cleanly (injects ONCE).
	wsDrop := dialWS("sessionId=sess-drop-before&sampleRate=16000&channels=1")
	_ = readEvent(wsDrop) // ready
	_ = wsDrop.Write(t.Context(), websocket.MessageBinary, pcm)
	_ = wsDrop.CloseNow()
	select {
	case <-cancelSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not cancel after pre-stop disconnect")
	}
	beforeCalls := backend.injectCalls.Load()
	httpFallback := func(sessionID string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, server.URL+"/api/compute/dictate?format=pcm16&inject=1&sessionId="+sessionID, bytes.NewReader(pcm))
		req.Header.Set("Authorization", bearer)
		req.Header.Set("X-Mypeless-Device-ID", "watch-1")
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&out) != nil {
			t.Fatalf("fallback %s: status=%d out=%v", sessionID, res.StatusCode, out)
		}
		return out
	}
	got := httpFallback("sess-drop-before")
	if got["ok"] != true || got["injected"] != true || got["finalText"] != "你好世界" || backend.injectCalls.Load() != beforeCalls+1 {
		t.Fatalf("pre-stop fallback failed: %v calls=%d", got, backend.injectCalls.Load())
	}
	<-desk.calls

	// 5. Disconnect AFTER stop while finalization is still in-flight ->
	//    Mac keeps finalizing, HTTP fallback with same sessionId waits & coalesces,
	//    and subsequent HTTP/WS retries replay cached result with ZERO duplicate typing!
	blockFinal := make(chan struct{})
	finalEntered := make(chan struct{}, 1)
	backend.mu.Lock()
	backend.blockFinal = blockFinal
	backend.finalEntered = finalEntered
	backend.resultText = "去重成功"
	backend.mu.Unlock()

	callsBeforeDedup := backend.injectCalls.Load()
	wsDedup := dialWS("sessionId=sess-dedup-1&sampleRate=16000&channels=1")
	_ = readEvent(wsDedup) // ready
	if err := wsDedup.Write(t.Context(), websocket.MessageBinary, pcm); err != nil {
		t.Fatal(err)
	}
	if err := wsDedup.Write(t.Context(), websocket.MessageText, []byte(`{"type":"stop"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finalEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not enter finalization after stop")
	}
	// Simulate sudden Wi-Fi drop AFTER stop before Mac returns result.
	_ = wsDedup.CloseNow()

	fallbackDone := make(chan map[string]any, 1)
	go func() {
		fallbackDone <- httpFallback("sess-dedup-1")
	}()
	// Brief pause so HTTP fallback joins the in-flight dedup entry before we release.
	time.Sleep(40 * time.Millisecond)
	close(blockFinal)

	coalesced := <-fallbackDone
	if coalesced["ok"] != true || coalesced["injected"] != true || coalesced["finalText"] != "去重成功" {
		t.Fatalf("coalesced fallback result = %v", coalesced)
	}
	if backend.injectCalls.Load() != callsBeforeDedup+1 {
		t.Fatalf("duplicate injection occurred! calls=%d want %d", backend.injectCalls.Load(), callsBeforeDedup+1)
	}
	if typed := <-desk.calls; typed != "去重成功" {
		t.Fatalf("typed = %q", typed)
	}

	// Additional HTTP retry AND WS reconnect with same committed sessionId must replay cache without re-injecting.
	replayed := httpFallback("sess-dedup-1")
	if replayed["ok"] != true || replayed["finalText"] != "去重成功" {
		t.Fatalf("cached HTTP replay = %v", replayed)
	}
	wsReplay := dialWS("sessionId=sess-dedup-1&sampleRate=16000&channels=1")
	if ev := readEvent(wsReplay); ev["type"] != "result" || ev["ok"] != true || ev["finalText"] != "去重成功" {
		t.Fatalf("cached WS replay = %v", ev)
	}
	_ = wsReplay.Close(websocket.StatusNormalClosure, "")
	if backend.injectCalls.Load() != callsBeforeDedup+1 || len(desk.calls) != 0 {
		t.Fatalf("cached replay triggered extra injection: calls=%d deskQueue=%d", backend.injectCalls.Load(), len(desk.calls))
	}
}

type previewRemoteBackend struct {
	testCompute
	mu           sync.Mutex
	previewCalls int
	lastAudio    domain.AudioBuffer
	previewText  string
	previewErr   error
}

func (b *previewRemoteBackend) RemotePreviewTranscribe(_ context.Context, audio domain.AudioBuffer) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.previewCalls++
	b.lastAudio = audio
	return b.previewText, b.previewErr
}

func TestSharedDictatePreviewAndDictatePreviewUseRemotePreviewBackend(t *testing.T) {
	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	service.state.HostName = "desk"

	// Configure sglang_omni in snapshot so an isolated stt.NewRegistry without
	// OmniManager would fail with ErrOmniNotInstalled if RemotePreviewBackend
	// were bypassed.
	backend := &previewRemoteBackend{
		testCompute: testCompute{
			snapshot: domain.AppSnapshot{
				Settings: domain.Settings{
					STT: domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-0.6B-8bit"},
				},
			},
		},
		previewText: "共享麦实时字幕",
	}
	handler := service.computeHandler(room, backend)
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))

	call := func(path string, body []byte, wantStatus int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/compute/"+path, bytes.NewReader(body))
		req.Header.Set("Authorization", bearer)
		req.Header.Set("X-Mypeless-Device-ID", "phone")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var result map[string]any
		if rec.Code != wantStatus || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
			t.Fatalf("%s: got %d %s (want %d)", path, rec.Code, rec.Body.String(), wantStatus)
		}
		return result
	}

	// 1. Shared mic path: /api/compute/shared-dictate?action=preview
	p := &peer{deviceID: "phone", connected: true, pcmOpen: true}
	room.controller = p
	service.state.Connected = true
	service.state.Muted = false
	service.receivePCM(room, p, nil, []byte{0, 64})

	startRes := call("shared-dictate?action=start", nil, 200)
	sessionID, _ := startRes["sessionId"].(string)
	if startRes["shared"] != true || sessionID == "" {
		t.Fatalf("shared start failed: %v", startRes)
	}
	pcm := make([]byte, sampleRate*2)
	for i := range sampleRate {
		v := int16(0.3 * 32767 * math.Sin(2*math.Pi*440*float64(i)/sampleRate))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(v))
	}
	service.receivePCM(room, p, nil, pcm)

	sharedPrev := call("shared-dictate?action=preview&sessionId="+sessionID, nil, 200)
	if sharedPrev["ok"] != true || sharedPrev["text"] != "共享麦实时字幕" || sharedPrev["active"] != true {
		t.Fatalf("shared preview = %v", sharedPrev)
	}
	if backend.last.Audio != nil || backend.previewCalls != 1 || len(backend.lastAudio.Samples) != sampleRate {
		t.Fatalf("shared preview did not use RemotePreviewBackend cleanly: calls=%d samples=%d remoteLast=%+v", backend.previewCalls, len(backend.lastAudio.Samples), backend.last)
	}

	// Shared preview error returns empty text while keeping session alive (no crash/502).
	service.receivePCM(room, p, nil, pcm[:3200])
	backend.mu.Lock()
	backend.previewText = ""
	backend.previewErr = errors.New("temporary omni timeout")
	backend.mu.Unlock()
	sharedErrRes := call("shared-dictate?action=preview&sessionId="+sessionID, nil, 200)
	if sharedErrRes["ok"] != true || sharedErrRes["text"] != "" || sharedErrRes["active"] != true {
		t.Fatalf("shared preview transient error response = %v", sharedErrRes)
	}
	call("shared-dictate?action=cancel&sessionId="+sessionID, nil, 200)

	// 2. Background mic path: /api/compute/dictate?preview=1 (both preview-pcm16 and pcm16)
	backend.mu.Lock()
	backend.previewText = "后台麦实时字幕"
	backend.previewErr = nil
	backend.mu.Unlock()
	for _, format := range []string{"preview-pcm16", "pcm16"} {
		res := call("dictate?preview=1&format="+format, pcm, 200)
		if res["ok"] != true || res["rawText"] != "后台麦实时字幕" || res["finalText"] != "后台麦实时字幕" || backend.last.Audio != nil {
			t.Fatalf("dictate preview (%s) = %v remoteLast=%+v", format, res, backend.last)
		}
	}

	// Leading silence (ErrNoSpeech) returns 200 with empty preview text rather than 502.
	backend.mu.Lock()
	backend.previewText = ""
	backend.previewErr = domain.ErrNoSpeech
	backend.mu.Unlock()
	silentRes := call("dictate?preview=1&format=preview-pcm16", pcm, 200)
	if silentRes["ok"] != true || silentRes["rawText"] != "" || silentRes["finalText"] != "" {
		t.Fatalf("dictate preview ErrNoSpeech = %v", silentRes)
	}

	// Non-silence error surfaces as 502 Bad Gateway for dictate?preview=1.
	backend.mu.Lock()
	backend.previewErr = errors.New("omni crashed")
	backend.mu.Unlock()
	errRes := call("dictate?preview=1&format=preview-pcm16", pcm, 502)
	if errRes["ok"] != false {
		t.Fatalf("dictate preview error = %v", errRes)
	}
}

type phaseCompute struct {
	testCompute
	turns int
}

func (b *phaseCompute) ComputeTelemetry() domain.ComputeTelemetry {
	return domain.ComputeTelemetry{
		STTProvider:          domain.STTOpenAI,
		STTModel:             "whisper-1",
		STTLabel:             "OpenAI · Whisper",
		AIProvider:           "OpenAI",
		AIModel:              "GPT-4o Mini",
		AIModelFull:          "GPT-4o Mini · OpenAI",
		AISessionTurns:       b.turns,
		AISessionInputTokens: 125,
		AISessionCachePct:    0,
		CapsulePhase:         "transcribing",
		CapsuleStage:         "stt_waiting",
		CapsuleStageDetail:   "OpenAI",
	}
}

func TestComputePingTelemetry(t *testing.T) {
	s := NewService()
	room := &pairing{ctx: t.Context(), controller: &peer{deviceID: "phone", connected: true, pcmOpen: true}}
	s.room = room
	s.state.DeviceID, s.state.HostName, s.state.Connected = testCode, "desk", true
	s.lastPCM = time.Now()
	s.SetHostVersion("1.2", 1)
	handler := s.computeHandler(room, &phaseCompute{turns: 3})
	req := httptest.NewRequest(http.MethodGet, "/api/compute/ping", nil)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode))))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var got map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatal(rec.Body)
	}
	for key, want := range map[string]any{
		"ok":                   true,
		"hostName":             "desk",
		"os":                   runtime.GOOS,
		"version":              "1.2",
		"protocolVersion":      1.0,
		"sttEngine":            string(domain.STTAppleSpeech),
		"aiEnabled":            false,
		"aiConfigured":         true,
		"remoteEnabled":        false,
		"injectEnabled":        false,
		"sharedMicActive":      true,
		"sttProvider":          string(domain.STTOpenAI),
		"sttLabel":             "OpenAI · Whisper",
		"sttModel":             "whisper-1",
		"aiProvider":           "OpenAI",
		"aiModel":              "GPT-4o Mini",
		"aiModelFull":          "GPT-4o Mini · OpenAI",
		"aiSessionTurns":       3.0,
		"aiSessionInputTokens": 125.0,
		"aiSessionCachePct":    0.0,
		"capsulePhase":         "transcribing",
		"capsuleStage":         "stt_waiting",
		"capsuleStageDetail":   "OpenAI",
	} {
		if got[key] != want {
			t.Errorf("%s = %v, want %v", key, got[key], want)
		}
	}
}

type capsTestCompute struct{ testCompute }

func (*capsTestCompute) ComputeInfo() (domain.STTProvider, bool, bool) {
	return domain.STTAppleSpeech, true, true
}

func TestComputePingCapsAndVersions(t *testing.T) {
	s := NewService()
	room := &pairing{ctx: t.Context()}
	s.room = room
	s.state.DeviceID, s.state.HostName, s.state.Connected = testCode, "studio", true
	s.SetHostVersion("0.3.202", 2)
	s.SetUpdateReadyVersion("0.3.203")
	s.SetMinMobileVersion("0.3.150")
	s.SetRemoteState(true, true)
	fs := &fakeScreen{}
	fs.permission.Store(true)
	s.SetScreenStreamer(fs)
	s.SetScreenPermission(true)
	s.SetIncomingImageHandler(func(context.Context, string, string) (bool, error) { return true, nil })
	handler := s.computeHandler(room, &capsTestCompute{})

	req := httptest.NewRequest(http.MethodGet, "/api/compute/ping", nil)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode))))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	var got struct {
		OK                 bool     `json:"ok"`
		Version            string   `json:"version"`
		ProtocolVersion    int      `json:"protocolVersion"`
		UpdateReadyVersion string   `json:"updateReadyVersion"`
		MinMobileVersion   string   `json:"minMobileVersion"`
		RemoteEnabled      bool     `json:"remoteEnabled"`
		ScreenAvailable    bool     `json:"screenAvailable"`
		Caps               []string `json:"caps"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !got.OK || got.Version != "0.3.202" || got.ProtocolVersion != 2 || got.UpdateReadyVersion != "0.3.203" || got.MinMobileVersion != "0.3.150" {
		t.Fatalf("unexpected version fields: %+v", got)
	}
	if !got.RemoteEnabled || !got.ScreenAvailable {
		t.Fatalf("expected remoteEnabled and screenAvailable true: %+v", got)
	}
	wantCaps := []string{"screen", "remote_input", "voice_compute", "ai_polish", "diag_speedtest", "camera_dictation"}
	if !slices.Equal(got.Caps, wantCaps) {
		t.Fatalf("caps = %v, want %v", got.Caps, wantCaps)
	}
}

func (b *phaseCompute) RemoteCompute(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
	result := domain.ComputeResult{RawText: "原稿", FinalText: "成稿", AIModel: "GPT-4o Mini · OpenAI", Polished: true}
	if req.OnTranscribed != nil {
		req.OnTranscribed(result.RawText)
		b.turns++
	}
	if req.OnPolishing != nil {
		req.OnPolishing(result.AIModel)
	}
	if req.OnDelta != nil {
		req.OnDelta(result.FinalText)
	}
	return result, ctx.Err()
}

type phaseRecorder struct {
	*httptest.ResponseRecorder
	flushes []int
}

func (r *phaseRecorder) Flush() {
	r.flushes = append(r.flushes, r.Body.Len())
	r.ResponseRecorder.Flush()
}

func TestComputeDictationPhases(t *testing.T) {
	for _, shared := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("shared=%t/stream=%t", shared, stream), func(t *testing.T) {
				s := NewService()
				room := &pairing{ctx: t.Context()}
				s.room = room
				s.state.DeviceID = testCode
				handler := s.computeHandler(room, &phaseCompute{turns: 2})
				pcm := []byte{0, 64, 0, 64}
				path := "dictate?format=pcm16"
				if shared {
					p := &peer{deviceID: "phone", connected: true, pcmOpen: true}
					room.controller = p
					s.state.Connected = true
					s.state.Muted = false
					s.receivePCM(room, p, nil, pcm)
					start, status := s.sharedControl(room, nil, "phone", "start", "")
					if status != 200 || start["shared"] != true {
						t.Fatal(start, status)
					}
					s.receivePCM(room, p, nil, pcm)
					path = "shared-dictate?action=stop&sessionId=" + start["sessionId"].(string)
					pcm = nil
				}
				req := httptest.NewRequest(http.MethodPost, "/api/compute/"+path, bytes.NewReader(pcm))
				req.Header.Set("Authorization", fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode))))
				req.Header.Set("X-Mypeless-Device-ID", "phone")
				if stream {
					req.Header.Set("Accept", "application/x-ndjson")
				}
				rec := &phaseRecorder{ResponseRecorder: httptest.NewRecorder()}
				handler.ServeHTTP(rec, req)
				lines := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n")
				const model = "GPT-4o Mini · OpenAI"
				if stream {
					if rec.Header().Get("Content-Type") != "application/x-ndjson" || len(lines) != 4 || len(rec.flushes) != 4 {
						t.Fatal(rec.Body, rec.flushes)
					}
					var legacyText, legacyDelta string
					offset := 0
					for i, line := range lines {
						offset += len(line) + 1
						var legacy struct{ Delta, Text string }
						if rec.flushes[i] != offset || json.Unmarshal([]byte(line), &legacy) != nil {
							t.Fatal(i, line, rec.flushes)
						}
						legacyDelta += legacy.Delta
						legacyText += legacy.Text
					}
					if legacyDelta != "成稿" || legacyText != "成稿" {
						t.Fatal(legacyDelta, legacyText)
					}
					var raw, polish, delta map[string]any
					if json.Unmarshal([]byte(lines[0]), &raw) != nil || raw["aiSessionTurns"] != 2.0 || raw["aiSessionCachePct"] != 0.0 || raw["sttLabel"] != "OpenAI · Whisper" || raw["phase"] != "transcribing" || raw["rawText"] != "原稿" ||
						json.Unmarshal([]byte(lines[1]), &polish) != nil || polish["aiSessionTurns"] != 3.0 || polish["phase"] != "polishing" || polish["aiModel"] != model ||
						json.Unmarshal([]byte(lines[2]), &delta) != nil || len(delta) != 1 || delta["delta"] != "成稿" {
						t.Fatal(lines)
					}
				} else if len(lines) != 1 || rec.Header().Get("Content-Type") != "application/json" {
					t.Fatal(rec.Body)
				}
				var final map[string]any
				if rec.Code != 200 || json.Unmarshal([]byte(lines[len(lines)-1]), &final) != nil {
					t.Fatal(rec.Code, rec.Body)
				}
				if final["aiSessionInputTokens"] != 125.0 || final["aiSessionCachePct"] != 0.0 || final["sttLabel"] != "OpenAI · Whisper" || final["aiSessionTurns"] == nil {
					t.Fatal(final)
				}
				if final["ok"] != true || final["text"] != "成稿" ||
					final["rawText"] != "原稿" || final["aiModel"] != model || final["polished"] != true {
					t.Fatal(final)
				}
				if !shared && final["finalText"] != "成稿" {
					t.Fatal(rec.Body)
				}
			})
		}
	}
}

type sharedStreamBackend struct {
	testCompute
	chunks   <-chan domain.AudioChunk
	canceled chan struct{}
	previews int
}

func (*sharedStreamBackend) ComputeTelemetry() domain.ComputeTelemetry {
	return domain.ComputeTelemetry{STTLabel: "Apple 语音", AISessionCachePct: -1}
}

func (b *sharedStreamBackend) RemotePreviewTranscribe(context.Context, domain.AudioBuffer) (string, error) {
	b.previews++
	return "batch", nil
}

func (b *sharedStreamBackend) StartSharedStream(chunks <-chan domain.AudioChunk) *domain.SharedStream {
	b.chunks = chunks
	canceled := make(chan struct{})
	b.canceled = canceled
	return &domain.SharedStream{Preview: func() (string, bool) { return "实时文本", true }, Cancel: func() { close(canceled) }}
}

func TestSharedDictateLiveCapture(t *testing.T) {
	s := NewService()
	p := &peer{deviceID: "phone", connected: true, pcmOpen: true}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	room := &pairing{ctx: ctx, controller: p}
	s.room = room
	s.state.DeviceID = testCode
	s.state.Connected = true
	s.state.Muted = false
	backend := &sharedStreamBackend{}
	handler := s.computeHandler(room, backend)
	call := func(action, id string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/compute/shared-dictate?action="+action+"&sessionId="+id, nil)
		req.Header.Set("Authorization", fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode))))
		req.Header.Set("X-Mypeless-Device-ID", "phone")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		var result map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["ok"] != true {
			t.Fatal(action, w.Code, w.Body.String())
		}
		return result
	}
	for _, action := range []string{"stop", "cancel", "timeout", "disconnect"} {
		s.receivePCM(room, p, nil, []byte{0, 64})
		id := call("start", "")["sessionId"].(string)
		for i := range 2 {
			s.receivePCM(room, p, nil, []byte{0, 64})
			select {
			case chunk := <-backend.chunks:
				if chunk.Format != pcmFormat || len(chunk.Samples) != 1 || chunk.Samples[0] != .5 || chunk.Offset != time.Duration(i)*samplePeriod {
					t.Fatal(chunk)
				}
			case <-time.After(time.Second):
				t.Fatal("missing audio")
			}
		}
		for range 2 {
			if preview := call("preview", id); preview["text"] != "实时文本" || preview["sttLabel"] != "Apple 语音" || preview["aiSessionCachePct"] != -1.0 || backend.previews != 0 {
				t.Fatal(preview, backend.previews)
			}
		}
		switch action {
		case "timeout":
			value, _ := sharedCaptures.Load(room)
			value.(*sharedCapture).timer.Reset(time.Millisecond)
		case "disconnect":
			cancel()
		case "stop":
			result := call(action, id)
			if result["text"] != "final" || backend.last.SharedStream == nil || len(backend.last.Audio.Samples) != 2 {
				t.Fatal(result, backend.last)
			}
		default:
			call(action, id)
		}
		select {
		case <-backend.canceled:
		case <-time.After(time.Second):
			t.Fatal("stream leaked on", action)
		}
		if _, open := <-backend.chunks; open {
			t.Fatal("input still open")
		}
	}
}

func TestComputeIMEBasePackEndpoints(t *testing.T) {
	service := NewService()
	roomCtx, roomCancel := context.WithCancel(t.Context())
	room := &pairing{ctx: roomCtx, cancel: roomCancel, done: make(chan struct{})}
	close(room.done)
	defer service.Close()
	service.room = room
	service.state.DeviceID = testCode
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))

	storeDir := filepath.Join(t.TempDir(), "store")
	srcDir := filepath.Join(t.TempDir(), "full")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files, wantManifest, rawManifest := makeTestBundle(t, "full", 1024, 512, 256)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(srcDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(srcDir, imepack.BaseManifestFileName), rawManifest, 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{srcDir}),
		WithIMEBaseRemoteURL(""),
	)
	service.SetIMEBasePackStore(store)
	// Test with nil compute backend to ensure static pack serving does not require STT/LLM backend.
	handler := service.computeHandler(room, nil)

	// Unauthenticated requests -> 401.
	for _, p := range []string{"/api/compute/ime/packs/manifest", "/api/compute/ime/packs/base-zh.pack"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s: got %d, want 401", p, rec.Code)
		}
	}

	// Not ready -> 503 {"ready":false} and triggers async local seed.
	req := httptest.NewRequest(http.MethodGet, "/api/compute/ime/packs/manifest", nil)
	req.Header.Set("Authorization", bearer)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || strings.TrimSpace(rec.Body.String()) != `{"ready":false}` {
		t.Fatalf("unready manifest: got %d %q", rec.Code, rec.Body.String())
	}

	waitCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if !store.Wait(waitCtx) {
		t.Fatal("expected async seed triggered by 503 to complete")
	}

	// Ready manifest -> 200 with canonical paths.
	req = httptest.NewRequest(http.MethodGet, "/api/compute/ime/packs/manifest", nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("ready manifest: got %d ct=%q body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	var gotManifest imepack.BaseManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &gotManifest); err != nil {
		t.Fatal(err)
	}
	if gotManifest.Version != wantManifest.Version {
		t.Fatalf("manifest version mismatch: got %q, want %q", gotManifest.Version, wantManifest.Version)
	}
	for _, p := range gotManifest.Packs {
		if p.Path != "/api/compute/ime/packs/"+p.File {
			t.Fatalf("unexpected pack path %q", p.Path)
		}
	}

	// Path traversal and unknown files -> 404.
	for _, bad := range []string{
		"/api/compute/ime/packs/../../etc/passwd",
		"/api/compute/ime/packs/%2e%2e/base-zh.pack",
		"/api/compute/ime/packs/evil.pack",
		"/api/compute/ime/packs/base-zh.pack/extra",
	} {
		req = httptest.NewRequest(http.MethodGet, bad, nil)
		req.Header.Set("Authorization", bearer)
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("traversal/unknown %s: got %d, want 404", bad, rec.Code)
		}
	}

	// Full download -> 200 with ETag, Cache-Control, Content-Type.
	zhData := files["base-zh.pack"]
	zhSHA := wantManifest.Packs[0].SHA256
	wantETag := `"` + zhSHA + `"`

	req = httptest.NewRequest(http.MethodGet, "/api/compute/ime/packs/base-zh.pack", nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("full download: got %d", rec.Code)
	}
	if rec.Header().Get("ETag") != wantETag ||
		rec.Header().Get("Content-Type") != "application/octet-stream" ||
		rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected headers: %v", rec.Header())
	}
	if !bytes.Equal(rec.Body.Bytes(), zhData) {
		t.Fatal("full download body mismatch")
	}

	// Range request -> 206 Partial Content with exact bytes 100..199.
	req = httptest.NewRequest(http.MethodGet, "/api/compute/ime/packs/base-zh.pack", nil)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("Range", "bytes=100-199")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), zhData[100:200]) {
		t.Fatalf("range request: got %d len=%d", rec.Code, rec.Body.Len())
	}
	if got := rec.Header().Get("Content-Range"); got != fmt.Sprintf("bytes 100-199/%d", len(zhData)) {
		t.Fatalf("unexpected Content-Range: %q", got)
	}

	// If-None-Match -> 304 Not Modified.
	req = httptest.NewRequest(http.MethodGet, "/api/compute/ime/packs/base-zh.pack", nil)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("If-None-Match", wantETag)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("If-None-Match: got %d len=%d", rec.Code, rec.Body.Len())
	}
}

func TestComputePolishStyleValidationAndForwarding(t *testing.T) {
	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	backend := &testCompute{}
	handler := service.computeHandler(room, backend)
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))

	call := func(path string, body []byte, wantStatus int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/compute/"+path, bytes.NewReader(body))
		req.Header.Set("Authorization", bearer)
		req.Header.Set("X-Mypeless-Device-ID", "phone")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		if rec.Code != wantStatus || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("%s (%s): got %d %s (want %d)", path, string(body), rec.Code, rec.Body.String(), wantStatus)
		}
		return out
	}

	// Valid styles (including whitespace/case normalization) pass through.
	for _, tc := range []struct {
		body string
		want string
	}{
		{`{"text":"你好"}`, ""},
		{`{"text":"你好","polishStyle":""}`, ""},
		{`{"text":"你好","polishStyle":"concise"}`, "concise"},
		{`{"text":"你好","polishStyle":"structured"}`, "structured"},
		{`{"text":"你好","polishStyle":"rich"}`, "rich"},
		{`{"text":"你好","polishStyle":"  Rich  "}`, "rich"},
	} {
		backend.last = domain.ComputeRequest{}
		out := call("polish", []byte(tc.body), http.StatusOK)
		if out["ok"] != true || !backend.last.ExplicitPolish || backend.last.PolishStyle != tc.want {
			t.Fatalf("body=%s: out=%v last=%+v (want style=%q)", tc.body, out, backend.last, tc.want)
		}
	}

	// Invalid style returns 400 invalid_polish_style without invoking backend.
	for _, bad := range []string{"summary", "formal", "verbose", "concise;drop"} {
		backend.last = domain.ComputeRequest{}
		body := fmt.Sprintf(`{"text":"你好","polishStyle":%q}`, bad)
		out := call("polish", []byte(body), http.StatusBadRequest)
		if out["ok"] != false || out["error"] != "invalid_polish_style" || backend.last.Text != "" {
			t.Fatalf("bad=%q: out=%v last=%+v", bad, out, backend.last)
		}
	}

	// Dictate endpoint ignores polishStyle query param and leaves ExplicitPolish false.
	backend.last = domain.ComputeRequest{}
	out := call("dictate?format=pcm16&polishStyle=concise", []byte{0, 64, 0, 32}, http.StatusOK)
	if out["ok"] != true || backend.last.ExplicitPolish || backend.last.PolishStyle != "" {
		t.Fatalf("dictate must ignore polishStyle: out=%v last=%+v", out, backend.last)
	}
}

func TestComputeIMEPackOptionalLMAndPredictMount(t *testing.T) {
	// 1. Optional lm-zh.pack serving via /api/compute/ime/packs/lm-zh.pack
	srcDir := filepath.Join(t.TempDir(), "src")
	storeDir := filepath.Join(t.TempDir(), "store")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files, wantManifest, rawManifest := makeTestBundleWithLM(t, "v2-lmcompute01", 1024, 512, 256, 512)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(srcDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(srcDir, imepack.BaseManifestFileName), rawManifest, 0o644); err != nil {
		t.Fatal(err)
	}

	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))

	store := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{srcDir}),
		WithIMEBaseRemoteURL(""),
	)
	if !store.TryLocalSeed() {
		t.Fatal("expected local seed with lm-zh to succeed")
	}
	service.SetIMEBasePackStore(store)

	backend := &fakeIMEPredictBackend{canPredict: true}
	service.SetCompute(backend)
	handler := service.computeHandler(room, backend)

	// lm-zh.pack served with ETag, Range, 304.
	lmData := files["lm-zh.pack"]
	lmETag := `"` + wantManifest.OptionalPacks[0].SHA256 + `"`
	req := httptest.NewRequest(http.MethodGet, "/api/compute/ime/packs/lm-zh.pack", nil)
	req.Header.Set("Authorization", bearer)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), lmData) || rec.Header().Get("ETag") != lmETag {
		t.Fatalf("lm-zh download: got %d len=%d etag=%q", rec.Code, rec.Body.Len(), rec.Header().Get("ETag"))
	}

	// EscapedPath guard rejects encoded traversal to lm-zh.pack.
	req = httptest.NewRequest(http.MethodGet, "/api/compute/ime/packs/%2e%2e/lm-zh.pack", nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("encoded traversal lm-zh: got %d, want 404", rec.Code)
	}

	// 2. /api/compute/ping includes "ime_predict" in caps when backend supports it.
	req = httptest.NewRequest(http.MethodGet, "/api/compute/ping", nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ping status = %d", rec.Code)
	}
	var ping struct {
		Caps []string `json:"caps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ping); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ping.Caps, "ime_predict") {
		t.Fatalf("ping caps missing ime_predict: %v", ping.Caps)
	}

	// 3. POST /api/compute/ime/predict requires Bearer auth and serves predictions.
	predictBody := `{"rawPinyin":"jintianwanshangqunachifan","topLocal":["今天晚上去哪吃饭"]}`
	req = httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(predictBody))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth ime/predict status = %d, want 401", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(predictBody))
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("auth ime/predict status = %d body=%s", rec.Code, rec.Body.String())
	}
	var predResp domain.IMEPredictResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &predResp); err != nil {
		t.Fatal(err)
	}
	if !predResp.OK || len(predResp.Candidates) != 1 || predResp.Candidates[0].Text != "今天晚上去哪儿吃饭" {
		t.Fatalf("unexpected predict response: %+v", predResp)
	}

	// When CanIMEPredict becomes false, ping omits "ime_predict" and predict returns 204.
	backend.canPredict = false
	req = httptest.NewRequest(http.MethodGet, "/api/compute/ping", nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	ping.Caps = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &ping)
	if slices.Contains(ping.Caps, "ime_predict") {
		t.Fatalf("ping caps should omit ime_predict when unavailable: %v", ping.Caps)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(predictBody))
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("disabled ime/predict status = %d, want 204", rec.Code)
	}
}
