package phonemic

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type proxyFakeBackend struct {
	mu      sync.Mutex
	fn      func(context.Context, domain.ComputeRequest) (domain.ComputeResult, error)
	lastReq domain.ComputeRequest
}

func (b *proxyFakeBackend) ComputeInfo() (domain.STTProvider, bool, bool) {
	return domain.STTAppleSpeech, true, true
}

func (b *proxyFakeBackend) RemoteCompute(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
	b.mu.Lock()
	b.lastReq = req
	fn := b.fn
	b.mu.Unlock()
	return fn(ctx, req)
}

func makeTestWAV(pcm []byte, rate, channels int) []byte {
	out := make([]byte, 44+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(pcm)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(rate*channels*2))
	binary.LittleEndian.PutUint16(out[32:34], uint16(channels*2))
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(pcm)))
	copy(out[44:], pcm)
	return out
}

func makeTestPCM16(frames int) []byte {
	pcm := make([]byte, frames*2)
	for i := range frames {
		v := int16(0.25 * 32767 * math.Sin(2*math.Pi*440*float64(i)/16000))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(v))
	}
	return pcm
}

func TestParseComputeProxyValidation(t *testing.T) {
	valid := []string{
		`{"type":"compute-proxy","id":"p1","op":"polish","text":"hello","scene":"chat"}`,
		`{"type":"compute-proxy","id":"p2","op":"polish","text":"hello","scene":"chat","polishStyle":"concise"}`,
		`{"type":"compute-proxy","id":"p3","op":"polish","text":"hello","polishStyle":" STRUCTURED "}`,
		`{"type":"compute-proxy","id":"p4","op":"polish","text":"hello","polishStyle":""}`,
		`{"type":"compute-proxy","id":"c1","op":"cancel"}`,
		`{"type":"compute-proxy","id":"d1","op":"dictate","format":"pcm16","seq":0,"done":true,"audio":"` + base64.StdEncoding.EncodeToString(makeTestPCM16(160)) + `"}`,
		`{"type":"compute-proxy","id":"d2","op":"dictate","format":"wav","seq":0,"done":false,"totalBytes":1024,"audio":""}`,
	}
	for _, raw := range valid {
		msg, ok := parseControl([]byte(raw))
		if !ok || msg.Type != "compute-proxy" {
			t.Fatalf("expected valid compute-proxy %s, got ok=%v msg=%+v", raw, ok, msg)
		}
	}

	oversizeChunk := base64.StdEncoding.EncodeToString(make([]byte, maxComputeProxyChunkBytes+2))
	invalid := []string{
		`{"type":"compute-proxy","op":"cancel"}`,                                         // missing id
		`{"type":"compute-proxy","id":"","op":"cancel"}`,                                 // empty id
		`{"type":"compute-proxy","id":"p1","op":"polish","text":"   "}`,                  // blank text
		`{"type":"compute-proxy","id":"p1","op":"polish","text":"hi","scene":"bogus"}`,   // bad scene
		`{"type":"compute-proxy","id":"p1","op":"polish","text":"hi","polishStyle":"bad"}`, // bad polishStyle
		`{"type":"compute-proxy","id":"p1","op":"polish","text":"hi","extra":1}`,         // unknown field
		`{"type":"compute-proxy","id":"d1","op":"dictate","format":"mp3","audio":""}`,    // unsupported format
		`{"type":"compute-proxy","id":"d1","op":"dictate","seq":-1,"audio":""}`,          // negative seq
		`{"type":"compute-proxy","id":"d1","op":"dictate","totalBytes":99999999}`,        // over limit
		`{"type":"compute-proxy","id":"d1","op":"dictate","audio":"` + oversizeChunk + `"}`,
		`{"type":"compute-proxy","id":"x1","op":"unknown"}`,
	}
	for _, raw := range invalid {
		if msg, ok := parseControl([]byte(raw)); ok {
			t.Fatalf("expected invalid compute-proxy %s to fail, got %+v", raw, msg)
		}
	}
}

func TestComputeProxyPolishAndStreamingEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	room := &pairing{ctx: ctx}
	p := &peer{ctx: ctx, deviceID: "phone1", clientID: "c1"}
	backend := &proxyFakeBackend{
		fn: func(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
			if !req.ExplicitPolish || req.Text != "rough draft" || req.Scene != "chat" || req.PolishStyle != domain.PolishStyleStructured {
				return domain.ComputeResult{}, errors.New("unexpected req")
			}
			if req.OnDelta != nil {
				req.OnDelta("Polished ")
				req.OnDelta("draft.")
			}
			return domain.ComputeResult{RawText: req.Text, FinalText: "Polished draft.", AIModel: "gpt-test", Polished: true}, nil
		},
	}
	svc := NewService()
	svc.room = room
	svc.SetCompute(backend)

	msgs := make(chan any, 8)
	raw, _ := json.Marshal(map[string]any{
		"type": "compute-proxy", "id": "pol-1", "op": "polish",
		"text": "rough draft", "scene": "chat", "polishStyle": " STRUCTURED ", "appName": "Mypeless Keyboard", "deviceName": "iPhone",
	})
	msg, ok := parseControl(raw)
	if !ok {
		t.Fatal("parse failed")
	}
	svc.handleComputeProxyWithSender(room, p, func(v any) { msgs <- v }, msg.ComputeProxy)

	var deltas []string
	var result *computeProxyResultMessage
	deadline := time.After(2 * time.Second)
	for result == nil {
		select {
		case v := <-msgs:
			switch m := v.(type) {
			case computeProxyEventMessage:
				deltas = append(deltas, m.Delta)
			case computeProxyResultMessage:
				cp := m
				result = &cp
			}
		case <-deadline:
			t.Fatal("timeout waiting for polish result")
		}
	}
	if !result.OK || result.ID != "pol-1" || result.Text != "Polished draft." || !result.Polished || result.AIModel != "gpt-test" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if strings.Join(deltas, "") != "Polished draft." {
		t.Fatalf("unexpected deltas: %v", deltas)
	}
}

func TestComputeProxyMultiChunkPCM16AndWAVDictate(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	room := &pairing{ctx: ctx}
	p := &peer{ctx: ctx, deviceID: "phone1", clientID: "c1"}
	backend := &proxyFakeBackend{
		fn: func(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
			if req.Audio == nil || len(req.Audio.Samples) == 0 {
				return domain.ComputeResult{}, errors.New("missing audio")
			}
			if req.OnTranscribed != nil {
				req.OnTranscribed("你好世界")
			}
			if req.OnPolishing != nil {
				req.OnPolishing("gemini-test")
			}
			if req.OnDelta != nil {
				req.OnDelta("你好，世界。")
			}
			return domain.ComputeResult{RawText: "你好世界", FinalText: "你好，世界。", AIModel: "gemini-test", Polished: true}, nil
		},
	}
	svc := NewService()
	svc.room = room
	svc.SetCompute(backend)

	pcm := makeTestPCM16(4800) // 9600 bytes split across 2 chunks
	half := len(pcm) / 2
	msgs := make(chan any, 16)
	send := func(v any) { msgs <- v }

	svc.handleComputeProxyWithSender(room, p, send, computeProxyCommand{
		ID: "dic-1", Op: "dictate", Format: "pcm16", Seq: 0, Done: false, HasDone: true,
		TotalBytes: len(pcm), Audio: pcm[:half],
	})
	svc.handleComputeProxyWithSender(room, p, send, computeProxyCommand{
		ID: "dic-1", Op: "dictate", Format: "pcm16", Seq: 1, Done: true, HasDone: true,
		Audio: pcm[half:],
	})

	var phases []string
	var res *computeProxyResultMessage
	deadline := time.After(2 * time.Second)
	for res == nil {
		select {
		case v := <-msgs:
			switch m := v.(type) {
			case computeProxyEventMessage:
				if m.Phase != "" {
					phases = append(phases, m.Phase)
				}
			case computeProxyResultMessage:
				cp := m
				res = &cp
			}
		case <-deadline:
			t.Fatal("timeout waiting for pcm16 result")
		}
	}
	if !res.OK || res.Text != "你好，世界。" || len(backend.lastReq.Audio.Samples) != 4800 {
		t.Fatalf("unexpected pcm16 result: %+v samples=%d", res, len(backend.lastReq.Audio.Samples))
	}
	if strings.Join(phases, ",") != "transcribing,polishing" {
		t.Fatalf("unexpected phases: %v", phases)
	}

	// WAV single-chunk dictate
	wav := makeTestWAV(pcm, 16000, 1)
	svc.handleComputeProxyWithSender(room, p, send, computeProxyCommand{
		ID: "dic-wav", Op: "dictate", Format: "wav", Seq: 0, Done: true, HasDone: true,
		Audio: wav,
	})
	res = nil
	for res == nil {
		select {
		case v := <-msgs:
			if m, ok := v.(computeProxyResultMessage); ok && m.ID == "dic-wav" {
				cp := m
				res = &cp
			}
		case <-deadline:
			t.Fatal("timeout waiting for wav result")
		}
	}
	if !res.OK || len(backend.lastReq.Audio.Samples) != 4800 {
		t.Fatalf("unexpected wav result: %+v", res)
	}
}

func TestComputeProxyCancelAndLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	room := &pairing{ctx: ctx}
	p := &peer{ctx: ctx, deviceID: "phone1", clientID: "c1"}
	started := make(chan struct{})
	backend := &proxyFakeBackend{
		fn: func(reqCtx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
			close(started)
			<-reqCtx.Done()
			return domain.ComputeResult{}, reqCtx.Err()
		},
	}
	svc := NewService()
	svc.room = room
	svc.SetCompute(backend)

	msgs := make(chan any, 8)
	send := func(v any) { msgs <- v }

	// Bad sequence rejected immediately.
	svc.handleComputeProxyWithSender(room, p, send, computeProxyCommand{
		ID: "bad-seq", Op: "dictate", Format: "pcm16", Seq: 2, Done: true, HasDone: true, Audio: makeTestPCM16(100),
	})
	if m := (<-msgs).(computeProxyResultMessage); m.OK || m.Error != "bad_seq" {
		t.Fatalf("expected bad_seq, got %+v", m)
	}

	// Oversize totalBytes rejected immediately.
	svc.handleComputeProxyWithSender(room, p, send, computeProxyCommand{
		ID: "too-big", Op: "dictate", Format: "pcm16", Seq: 0, Done: false, HasDone: true, TotalBytes: computeLimit + 2,
	})
	if m := (<-msgs).(computeProxyResultMessage); m.OK || m.Error != "payload_too_large" {
		t.Fatalf("expected payload_too_large, got %+v", m)
	}

	// In-flight request cancels cleanly.
	svc.handleComputeProxyWithSender(room, p, send, computeProxyCommand{
		ID: "cancel-1", Op: "polish", Text: "wait for cancel",
	})
	<-started
	svc.handleComputeProxyWithSender(room, p, send, computeProxyCommand{
		ID: "cancel-1", Op: "cancel",
	})
	sawCancel := false
	deadline := time.After(2 * time.Second)
	for !sawCancel {
		select {
		case v := <-msgs:
			if m, ok := v.(computeProxyResultMessage); ok && m.ID == "cancel-1" && !m.OK && m.Error == "cancelled" {
				sawCancel = true
			}
		case <-deadline:
			t.Fatal("timeout waiting for cancel confirmation")
		}
	}

	// Session closed rejects cleanly.
	svc.handleComputeProxyWithSender(&pairing{ctx: ctx}, p, send, computeProxyCommand{
		ID: "closed-1", Op: "polish", Text: "nope",
	})
	if m := (<-msgs).(computeProxyResultMessage); m.OK || m.Error != "session_closed" {
		t.Fatalf("expected session_closed, got %+v", m)
	}
}

func TestComputeProxyIMEPredictForwardSkipTimeoutAndCancel(t *testing.T) {
	// Parse validation.
	validRaw := `{"type":"compute-proxy","id":"ip-1","op":"ime_predict","rawPinyin":"jintianwanshang","selectedPrefix":"嗯","topLocal":["今天晚上","今天往赏"],"contextBefore":"刚开完会，"}`
	msg, ok := parseControl([]byte(validRaw))
	if !ok || msg.Type != "compute-proxy" || msg.ComputeProxy.Op != "ime_predict" || msg.ComputeProxy.RawPinyin != "jintianwanshang" || len(msg.ComputeProxy.TopLocal) != 2 {
		t.Fatalf("expected valid ime_predict parse, got ok=%v msg=%+v", ok, msg)
	}
	for _, bad := range []string{
		`{"type":"compute-proxy","id":"ip-bad1","op":"ime_predict"}`,
		`{"type":"compute-proxy","id":"ip-bad2","op":"ime_predict","rawPinyin":"short"}`,
		`{"type":"compute-proxy","id":"ip-bad3","op":"ime_predict","rawPinyin":"jintianwanshang","extra":1}`,
	} {
		if _, ok := parseControl([]byte(bad)); ok {
			t.Fatalf("expected invalid ime_predict %s to fail parse", bad)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	room := &pairing{ctx: ctx}
	p := &peer{ctx: ctx, deviceID: "phone1", clientID: "c1"}

	var gotReq domain.IMEPredictRequest
	var reqMu sync.Mutex
	backend := &fakeIMEPredictBackend{
		canPredict: true,
		fn: func(reqCtx context.Context, req domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
			reqMu.Lock()
			gotReq = req
			reqMu.Unlock()
			return domain.IMEPredictResponse{
				OK:         true,
				Candidates: []domain.IMEPredictCandidate{{Text: "今天晚上去哪儿", Reason: "natural"}},
				LatencyMs:  55,
			}, nil
		},
	}

	svc := NewService()
	svc.room = room
	svc.SetCompute(backend)

	msgs := make(chan any, 8)
	send := func(v any) { msgs <- v }

	// 1. Happy path forwarding.
	svc.handleComputeProxyWithSender(room, p, send, msg.ComputeProxy)
	select {
	case v := <-msgs:
		res := v.(computeProxyResultMessage)
		if !res.OK || res.ID != "ip-1" || len(res.Candidates) != 1 || res.Candidates[0].Text != "今天晚上去哪儿" || res.LatencyMS != 55 {
			t.Fatalf("unexpected ime_predict proxy result: %+v", res)
		}
		reqMu.Lock()
		if gotReq.RawPinyin != "jintianwanshang" || gotReq.SelectedPrefix != "嗯" || len(gotReq.TopLocal) != 2 || gotReq.ContextBefore != "刚开完会，" {
			reqMu.Unlock()
			t.Fatalf("forwarded req mismatch: %+v", gotReq)
		}
		reqMu.Unlock()
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for ime_predict result")
	}

	// 2. ErrIMEPredictSkipped -> {ok: true, candidates: []}.
	backend.fn = func(context.Context, domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
		return domain.IMEPredictResponse{}, domain.ErrIMEPredictSkipped
	}
	cmdSkip := msg.ComputeProxy
	cmdSkip.ID = "ip-skip"
	svc.handleComputeProxyWithSender(room, p, send, cmdSkip)
	resSkip := (<-msgs).(computeProxyResultMessage)
	rawSkip, _ := json.Marshal(resSkip)
	if !resSkip.OK || resSkip.Candidates == nil || len(resSkip.Candidates) != 0 || !strings.Contains(string(rawSkip), `"candidates":[]`) {
		t.Fatalf("expected {ok:true, candidates:[]} on skip, got %+v json=%s", resSkip, string(rawSkip))
	}

	// 3. DeadlineExceeded -> {ok: true, candidates: []}.
	backend.fn = func(context.Context, domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
		return domain.IMEPredictResponse{}, context.DeadlineExceeded
	}
	cmdTO := msg.ComputeProxy
	cmdTO.ID = "ip-timeout"
	svc.handleComputeProxyWithSender(room, p, send, cmdTO)
	resTO := (<-msgs).(computeProxyResultMessage)
	rawTO, _ := json.Marshal(resTO)
	if !resTO.OK || resTO.Candidates == nil || len(resTO.Candidates) != 0 || !strings.Contains(string(rawTO), `"candidates":[]`) {
		t.Fatalf("expected {ok:true, candidates:[]} on timeout, got %+v json=%s", resTO, string(rawTO))
	}

	// 4. Cancel in-flight ime_predict.
	started := make(chan struct{})
	backend.fn = func(reqCtx context.Context, _ domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
		close(started)
		<-reqCtx.Done()
		return domain.IMEPredictResponse{}, reqCtx.Err()
	}
	cmdCancel := msg.ComputeProxy
	cmdCancel.ID = "ip-cancel"
	svc.handleComputeProxyWithSender(room, p, send, cmdCancel)
	<-started
	svc.handleComputeProxyWithSender(room, p, send, computeProxyCommand{ID: "ip-cancel", Op: "cancel"})
	sawCancel := false
	deadline := time.After(2 * time.Second)
	for !sawCancel {
		select {
		case v := <-msgs:
			if m, ok := v.(computeProxyResultMessage); ok && m.ID == "ip-cancel" && !m.OK && m.Error == "cancelled" {
				sawCancel = true
			}
		case <-deadline:
			t.Fatal("timeout waiting for ime_predict cancel")
		}
	}
}
