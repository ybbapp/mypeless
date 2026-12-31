package phonemic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	// Keep each WebRTC DataChannel JSON message safely below SCTP limits.
	maxComputeProxyControlBytes = 48 << 10
	maxComputeProxyChunkBytes   = 32 << 10
	maxComputeProxySessions     = 4
	computeProxyTimeout         = 85 * time.Second
	imePredictProxyTimeout      = 1500 * time.Millisecond
	computeProxyUploadIdleTTL   = 45 * time.Second
	computeProxyMaxTextBytes    = 64 << 10
)

type computeProxyCommand struct {
	ID             string
	Op             string // "polish", "dictate", "ime_predict", "cancel"
	Text           string
	Scene          string
	AppName        string
	DeviceName     string
	SkipPolish     bool
	PolishStyle    string
	Format         string // "pcm16", "wav"
	Audio          []byte
	Seq            int
	Done           bool
	HasDone        bool
	TotalBytes     int
	RawPinyin      string
	SelectedPrefix string
	TopLocal       []string
	ContextBefore  string
}

type computeProxyEventMessage struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Phase   string `json:"phase,omitempty"`
	RawText string `json:"rawText,omitempty"`
	AIModel string `json:"aiModel,omitempty"`
	Delta   string `json:"delta,omitempty"`
}

type computeProxyResultMessage struct {
	Type       string                       `json:"type"`
	ID         string                       `json:"id"`
	OK         bool                         `json:"ok"`
	Text       string                       `json:"text,omitempty"`
	RawText    string                       `json:"rawText,omitempty"`
	AIModel    string                       `json:"aiModel,omitempty"`
	Polished   bool                         `json:"polished,omitempty"`
	Error      string                       `json:"error,omitempty"`
	ElapsedMS  int64                        `json:"elapsedMs,omitempty"`
	Candidates []domain.IMEPredictCandidate `json:"candidates,omitzero"`
	LatencyMS  int64                        `json:"latencyMs,omitempty"`
}

type computeProxyUpload struct {
	peer       *peer
	dc         *webrtc.DataChannel
	format     string
	scene      string
	appName    string
	deviceName string
	skipPolish bool
	totalBytes int
	nextSeq    int
	buf        []byte
	timer      *time.Timer
}

type computeProxyManager struct {
	mu             sync.Mutex
	uploads        map[string]*computeProxyUpload
	running        map[string]context.CancelFunc
	predictRunning map[string]context.CancelFunc
}

func (m *computeProxyManager) initLocked() {
	if m.uploads == nil {
		m.uploads = make(map[string]*computeProxyUpload)
	}
	if m.running == nil {
		m.running = make(map[string]context.CancelFunc)
	}
	if m.predictRunning == nil {
		m.predictRunning = make(map[string]context.CancelFunc)
	}
}

func (m *computeProxyManager) cancelForPeer(p *peer) {
	m.mu.Lock()
	var cancels []context.CancelFunc
	for id, up := range m.uploads {
		if up.peer == p {
			if up.timer != nil {
				up.timer.Stop()
			}
			delete(m.uploads, id)
		}
	}
	// Cancel running requests only if no upload remains (cancel map tracks by peer prefix).
	prefix := peerProxyKey(p, "")
	for key, cancel := range m.running {
		if strings.HasPrefix(key, prefix) {
			cancels = append(cancels, cancel)
			delete(m.running, key)
		}
	}
	for key, cancel := range m.predictRunning {
		if strings.HasPrefix(key, prefix) {
			cancels = append(cancels, cancel)
			delete(m.predictRunning, key)
		}
	}
	m.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func peerProxyKey(p *peer, id string) string {
	dev := ""
	cid := ""
	if p != nil {
		dev = p.deviceID
		cid = p.clientID
	}
	return dev + "\x00" + cid + "\x00" + id
}

func parseComputeProxy(values fields) (computeProxyCommand, bool) {
	var cmd computeProxyCommand
	if !values.take("id", &cmd.ID) || cmd.ID == "" || len(cmd.ID) > 128 || strings.ContainsRune(cmd.ID, 0) {
		return cmd, false
	}
	if !values.take("op", &cmd.Op) {
		return cmd, false
	}
	switch cmd.Op {
	case "cancel":
		return cmd, len(values) == 0
	case "polish":
		if !values.take("text", &cmd.Text) || !utf8.ValidString(cmd.Text) || len(cmd.Text) > computeProxyMaxTextBytes || strings.TrimSpace(cmd.Text) == "" {
			return cmd, false
		}
		if _, exists := values["scene"]; exists {
			if !values.take("scene", &cmd.Scene) {
				return cmd, false
			}
		}
		if _, exists := values["appName"]; exists {
			if !values.take("appName", &cmd.AppName) || len(cmd.AppName) > 128 {
				return cmd, false
			}
		}
		if _, exists := values["deviceName"]; exists {
			if !values.take("deviceName", &cmd.DeviceName) || len(cmd.DeviceName) > 128 {
				return cmd, false
			}
		}
		if _, exists := values["polishStyle"]; exists {
			if !values.take("polishStyle", &cmd.PolishStyle) {
				return cmd, false
			}
			cmd.PolishStyle = domain.NormalizePolishStyle(cmd.PolishStyle)
			if !domain.ValidPolishStyle(cmd.PolishStyle) {
				return cmd, false
			}
		}
		switch cmd.Scene {
		case "", "auto", "chat", "code":
		default:
			return cmd, false
		}
		return cmd, len(values) == 0
	case "dictate":
		if _, exists := values["scene"]; exists {
			if !values.take("scene", &cmd.Scene) {
				return cmd, false
			}
		}
		switch cmd.Scene {
		case "", "auto", "chat", "code":
		default:
			return cmd, false
		}
		if _, exists := values["appName"]; exists {
			if !values.take("appName", &cmd.AppName) || len(cmd.AppName) > 128 {
				return cmd, false
			}
		}
		if _, exists := values["deviceName"]; exists {
			if !values.take("deviceName", &cmd.DeviceName) || len(cmd.DeviceName) > 128 {
				return cmd, false
			}
		}
		if _, exists := values["skipPolish"]; exists {
			if !values.take("skipPolish", &cmd.SkipPolish) {
				return cmd, false
			}
		}
		if _, exists := values["format"]; exists {
			if !values.take("format", &cmd.Format) {
				return cmd, false
			}
		}
		if cmd.Format == "" {
			cmd.Format = "pcm16"
		}
		if cmd.Format != "pcm16" && cmd.Format != "wav" {
			return cmd, false
		}
		if _, exists := values["seq"]; exists {
			if !values.take("seq", &cmd.Seq) || cmd.Seq < 0 {
				return cmd, false
			}
		}
		if _, exists := values["totalBytes"]; exists {
			if !values.take("totalBytes", &cmd.TotalBytes) || cmd.TotalBytes < 0 || cmd.TotalBytes > computeLimit {
				return cmd, false
			}
		}
		if _, exists := values["done"]; exists {
			cmd.HasDone = true
			if !values.take("done", &cmd.Done) {
				return cmd, false
			}
		} else {
			cmd.Done = true
		}
		if _, exists := values["audio"]; exists {
			var b64 string
			if !values.take("audio", &b64) {
				return cmd, false
			}
			if len(b64) > 0 {
				decoded, err := base64.StdEncoding.DecodeString(b64)
				if err != nil || len(decoded) > maxComputeProxyChunkBytes {
					return cmd, false
				}
				cmd.Audio = decoded
			}
		}
		return cmd, len(values) == 0
	case "ime_predict":
		if !values.take("rawPinyin", &cmd.RawPinyin) {
			return cmd, false
		}
		if _, exists := values["selectedPrefix"]; exists {
			if !values.take("selectedPrefix", &cmd.SelectedPrefix) {
				return cmd, false
			}
		}
		if _, exists := values["topLocal"]; exists {
			if !values.take("topLocal", &cmd.TopLocal) {
				return cmd, false
			}
		}
		if _, exists := values["contextBefore"]; exists {
			if !values.take("contextBefore", &cmd.ContextBefore) {
				return cmd, false
			}
		}
		if len(values) != 0 {
			return cmd, false
		}
		req := domain.IMEPredictRequest{
			RawPinyin:      cmd.RawPinyin,
			SelectedPrefix: cmd.SelectedPrefix,
			TopLocal:       cmd.TopLocal,
			ContextBefore:  cmd.ContextBefore,
		}
		if err := domain.ValidateAndNormalizeIMEPredictRequest(&req); err != nil {
			return cmd, false
		}
		cmd.RawPinyin = req.RawPinyin
		cmd.SelectedPrefix = req.SelectedPrefix
		cmd.TopLocal = req.TopLocal
		cmd.ContextBefore = req.ContextBefore
		return cmd, true
	default:
		return cmd, false
	}
}

func sendComputeProxyJSON(dc *webrtc.DataChannel, msg any) {
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	_ = dc.SendText(string(data))
}

func (s *Service) handleComputeProxy(room *pairing, sender *peer, dc *webrtc.DataChannel, cmd computeProxyCommand) {
	s.handleComputeProxyWithSender(room, sender, func(v any) { sendComputeProxyJSON(dc, v) }, cmd)
}

func (s *Service) handleComputeProxyWithSender(room *pairing, sender *peer, send func(any), cmd computeProxyCommand) {
	s.mu.Lock()
	backend := s.compute
	active := s.room == room && room != nil && room.ctx.Err() == nil && sender != nil
	s.mu.Unlock()

	sendResult := func(res computeProxyResultMessage) {
		res.Type = "compute-proxy-result"
		res.ID = cmd.ID
		send(res)
	}

	if !active {
		sendResult(computeProxyResultMessage{OK: false, Error: "session_closed"})
		return
	}

	key := peerProxyKey(sender, cmd.ID)
	mgr := &s.computeProxy

	if cmd.Op == "cancel" {
		mgr.mu.Lock()
		mgr.initLocked()
		if up, ok := mgr.uploads[key]; ok {
			if up.timer != nil {
				up.timer.Stop()
			}
			delete(mgr.uploads, key)
		}
		cancel := mgr.running[key]
		delete(mgr.running, key)
		predictCancel := mgr.predictRunning[key]
		delete(mgr.predictRunning, key)
		mgr.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if predictCancel != nil {
			predictCancel()
		}
		sendResult(computeProxyResultMessage{OK: false, Error: "cancelled"})
		return
	}

	if backend == nil {
		sendResult(computeProxyResultMessage{OK: false, Error: "compute_unavailable"})
		return
	}

	if cmd.Op == "ime_predict" {
		req := domain.IMEPredictRequest{
			RawPinyin:      cmd.RawPinyin,
			SelectedPrefix: cmd.SelectedPrefix,
			TopLocal:       cmd.TopLocal,
			ContextBefore:  cmd.ContextBefore,
		}
		s.launchComputeProxyIMEPredict(room, sender, send, key, cmd.ID, backend, req)
		return
	}

	if cmd.Op == "polish" {
		req := domain.ComputeRequest{
			Text:           cmd.Text,
			Scene:          cmd.Scene,
			AppName:        cmd.AppName,
			DeviceName:     cmd.DeviceName,
			PolishStyle:    cmd.PolishStyle,
			ExplicitPolish: true,
		}
		s.launchComputeProxy(room, sender, send, key, cmd.ID, backend, req)
		return
	}

	// cmd.Op == "dictate"
	mgr.mu.Lock()
	mgr.initLocked()
	up, exists := mgr.uploads[key]
	if !exists {
		if cmd.Seq != 0 {
			mgr.mu.Unlock()
			sendResult(computeProxyResultMessage{OK: false, Error: "bad_seq"})
			return
		}
		if len(mgr.uploads)+len(mgr.running) >= maxComputeProxySessions {
			mgr.mu.Unlock()
			sendResult(computeProxyResultMessage{OK: false, Error: "too_many_requests"})
			return
		}
		if cmd.TotalBytes > computeLimit {
			mgr.mu.Unlock()
			sendResult(computeProxyResultMessage{OK: false, Error: "payload_too_large"})
			return
		}
		up = &computeProxyUpload{
			peer:       sender,
			format:     cmd.Format,
			scene:      cmd.Scene,
			appName:    cmd.AppName,
			deviceName: cmd.DeviceName,
			skipPolish: cmd.SkipPolish,
			totalBytes: cmd.TotalBytes,
		}
		if !cmd.Done {
			mgr.uploads[key] = up
		}
	} else {
		if cmd.Seq != up.nextSeq {
			if up.timer != nil {
				up.timer.Stop()
			}
			delete(mgr.uploads, key)
			mgr.mu.Unlock()
			sendResult(computeProxyResultMessage{OK: false, Error: "bad_seq"})
			return
		}
	}
	if len(up.buf)+len(cmd.Audio) > computeLimit {
		if up.timer != nil {
			up.timer.Stop()
		}
		delete(mgr.uploads, key)
		mgr.mu.Unlock()
		sendResult(computeProxyResultMessage{OK: false, Error: "payload_too_large"})
		return
	}
	up.buf = append(up.buf, cmd.Audio...)
	up.nextSeq++
	if !cmd.Done {
		if up.timer != nil {
			up.timer.Stop()
		}
		up.timer = time.AfterFunc(computeProxyUploadIdleTTL, func() {
			mgr.mu.Lock()
			if cur, ok := mgr.uploads[key]; ok && cur == up {
				delete(mgr.uploads, key)
			}
			mgr.mu.Unlock()
		})
		mgr.mu.Unlock()
		return
	}
	if up.timer != nil {
		up.timer.Stop()
	}
	delete(mgr.uploads, key)
	mgr.mu.Unlock()

	audio := computeAudio(up.buf, up.format)
	if audio == nil {
		sendResult(computeProxyResultMessage{OK: false, Error: "invalid_audio"})
		return
	}
	req := domain.ComputeRequest{
		Audio:      audio,
		Scene:      up.scene,
		AppName:    up.appName,
		DeviceName: up.deviceName,
		SkipPolish: up.skipPolish,
	}
	s.launchComputeProxy(room, sender, send, key, cmd.ID, backend, req)
}

func (s *Service) launchComputeProxy(
	room *pairing,
	sender *peer,
	send func(any),
	key, id string,
	backend ComputeBackend,
	req domain.ComputeRequest,
) {
	mgr := &s.computeProxy
	parent := room.ctx
	if sender != nil && sender.ctx != nil {
		parent = sender.ctx
	}
	ctx, cancel := context.WithTimeout(parent, computeProxyTimeout)

	mgr.mu.Lock()
	mgr.initLocked()
	if _, dup := mgr.running[key]; dup {
		mgr.mu.Unlock()
		cancel()
		send(computeProxyResultMessage{Type: "compute-proxy-result", ID: id, OK: false, Error: "duplicate_request"})
		return
	}
	if len(mgr.running) >= maxComputeProxySessions {
		mgr.mu.Unlock()
		cancel()
		send(computeProxyResultMessage{Type: "compute-proxy-result", ID: id, OK: false, Error: "too_many_requests"})
		return
	}
	mgr.running[key] = cancel
	mgr.mu.Unlock()

	go func() {
		started := time.Now()
		defer func() {
			cancel()
			mgr.mu.Lock()
			delete(mgr.running, key)
			mgr.mu.Unlock()
		}()

		req.OnDelta = func(chunk string) {
			if ctx.Err() != nil {
				return
			}
			send(computeProxyEventMessage{
				Type:  "compute-proxy-event",
				ID:    id,
				Delta: chunk,
			})
		}
		if !req.ExplicitPolish {
			req.OnTranscribed = func(rawText string) {
				if ctx.Err() != nil {
					return
				}
				send(computeProxyEventMessage{
					Type:    "compute-proxy-event",
					ID:      id,
					Phase:   "transcribing",
					RawText: rawText,
				})
			}
			req.OnPolishing = func(aiModel string) {
				if ctx.Err() != nil {
					return
				}
				send(computeProxyEventMessage{
					Type:    "compute-proxy-event",
					ID:      id,
					Phase:   "polishing",
					AIModel: aiModel,
				})
			}
		}

		res, err := backend.RemoteCompute(ctx, req)
		elapsed := time.Since(started).Milliseconds()
		if err != nil {
			code := "compute_failed"
			switch {
			case errors.Is(err, domain.ErrNoSpeech):
				code = "no_speech"
			case errors.Is(err, context.Canceled):
				code = "cancelled"
			case errors.Is(err, context.DeadlineExceeded):
				code = "timeout"
			}
			send(computeProxyResultMessage{
				Type:      "compute-proxy-result",
				ID:        id,
				OK:        false,
				Error:     code,
				ElapsedMS: elapsed,
			})
			return
		}
		send(computeProxyResultMessage{
			Type:      "compute-proxy-result",
			ID:        id,
			OK:        true,
			Text:      res.FinalText,
			RawText:   res.RawText,
			AIModel:   res.AIModel,
			Polished:  res.Polished,
			ElapsedMS: elapsed,
		})
	}()
}

func (s *Service) launchComputeProxyIMEPredict(
	room *pairing,
	sender *peer,
	send func(any),
	key, id string,
	backend ComputeBackend,
	req domain.IMEPredictRequest,
) {
	pb, ok := backend.(domain.IMEPredictBackend)
	if !ok || pb == nil || !pb.CanIMEPredict() {
		send(computeProxyResultMessage{
			Type:       "compute-proxy-result",
			ID:         id,
			OK:         true,
			Candidates: []domain.IMEPredictCandidate{},
		})
		return
	}

	slots := s.imePredictLimiter()
	if slots != nil {
		select {
		case slots <- struct{}{}:
		default:
			send(computeProxyResultMessage{
				Type:       "compute-proxy-result",
				ID:         id,
				OK:         true,
				Candidates: []domain.IMEPredictCandidate{},
			})
			return
		}
	}

	mgr := &s.computeProxy
	parent := room.ctx
	if sender != nil && sender.ctx != nil {
		parent = sender.ctx
	}
	ctx, cancel := context.WithTimeout(parent, imePredictProxyTimeout)

	mgr.mu.Lock()
	mgr.initLocked()
	if _, dup := mgr.predictRunning[key]; dup {
		mgr.mu.Unlock()
		cancel()
		if slots != nil {
			<-slots
		}
		send(computeProxyResultMessage{Type: "compute-proxy-result", ID: id, OK: false, Error: "duplicate_request"})
		return
	}
	mgr.predictRunning[key] = cancel
	mgr.mu.Unlock()

	go func() {
		started := time.Now()
		defer func() {
			cancel()
			mgr.mu.Lock()
			delete(mgr.predictRunning, key)
			mgr.mu.Unlock()
			if slots != nil {
				<-slots
			}
		}()

		resp, err := pb.PredictIMECandidate(ctx, req)
		elapsed := time.Since(started).Milliseconds()
		if err != nil {
			if errors.Is(err, domain.ErrIMEPredictSkipped) || errors.Is(err, context.DeadlineExceeded) || (parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
				send(computeProxyResultMessage{
					Type:       "compute-proxy-result",
					ID:         id,
					OK:         true,
					Candidates: []domain.IMEPredictCandidate{},
					LatencyMS:  elapsed,
				})
				return
			}
			if errors.Is(err, context.Canceled) {
				send(computeProxyResultMessage{
					Type:      "compute-proxy-result",
					ID:        id,
					OK:        false,
					Error:     "cancelled",
					LatencyMS: elapsed,
				})
				return
			}
			send(computeProxyResultMessage{
				Type:      "compute-proxy-result",
				ID:        id,
				OK:        false,
				Error:     "compute_failed",
				LatencyMS: elapsed,
			})
			return
		}
		cands := resp.Candidates
		if cands == nil {
			cands = []domain.IMEPredictCandidate{}
		}
		lat := resp.LatencyMs
		if lat <= 0 {
			lat = elapsed
		}
		send(computeProxyResultMessage{
			Type:       "compute-proxy-result",
			ID:         id,
			OK:         true,
			Candidates: cands,
			LatencyMS:  lat,
		})
	}()
}
