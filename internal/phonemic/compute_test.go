package phonemic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

type testCompute struct{ last domain.ComputeRequest }

func (*testCompute) ComputeInfo() (domain.STTProvider, bool) { return domain.STTAppleSpeech, true }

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
	if info["hostName"] != "desk" || info["os"] != runtime.GOOS || info["version"] != "1.2" || info["aiEnabled"] != true || info["sttEngine"] != string(domain.STTAppleSpeech) {
		t.Fatal(info)
	}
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
