package phonemic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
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
	if info["hostName"] != "desk" || info["os"] != runtime.GOOS || info["version"] != "1.2" || info["aiEnabled"] != false || info["aiConfigured"] != true || info["sttEngine"] != string(domain.STTAppleSpeech) {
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
	option := func(service *Service) { service.SetCompute(&testCompute{}) }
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
