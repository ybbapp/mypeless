package mobileapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	// Match Mac phonemic limit safely below WebRTC DataChannel SCTP max message size.
	computeProxyRawChunkBytes    = 24 << 10
	computeProxyMaxAudioBytes    = 15 << 20
	computeProxyTimeout          = 85 * time.Second
	imePredictProxyTimeout       = 1500 * time.Millisecond
	imePredictProxyMaxConcurrent = 2
)

func shouldNoteVoiceActivityForProxyOp(op string) bool {
	return op != "cancel" && op != "ime_predict"
}

type computeProxyEvent struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Phase   string `json:"phase,omitempty"`
	RawText string `json:"rawText,omitempty"`
	AIModel string `json:"aiModel,omitempty"`
	Delta   string `json:"delta,omitempty"`
}

type computeProxyResult struct {
	Type       string                       `json:"type"`
	ID         string                       `json:"id"`
	OK         bool                         `json:"ok"`
	Text       string                       `json:"text,omitempty"`
	RawText    string                       `json:"rawText,omitempty"`
	AIModel    string                       `json:"aiModel,omitempty"`
	Polished   bool                         `json:"polished,omitempty"`
	Candidates []domain.IMEPredictCandidate `json:"candidates,omitempty"`
	LatencyMS  int64                        `json:"latencyMs,omitempty"`
	Error      string                       `json:"error,omitempty"`
	ElapsedMS  int64                        `json:"elapsedMs,omitempty"`
}

type computeProxyNativeRequest struct {
	ID             string   `json:"id"`
	Op             string   `json:"op"` // "polish", "dictate", "ime_predict", "cancel"
	Text           string   `json:"text,omitempty"`
	AudioPath      string   `json:"audioPath,omitempty"`
	AudioB64       string   `json:"audio,omitempty"`
	Format         string   `json:"format,omitempty"`
	Scene          string   `json:"scene,omitempty"`
	AppName        string   `json:"appName,omitempty"`
	DeviceName     string   `json:"deviceName,omitempty"`
	SkipPolish     bool     `json:"skipPolish,omitempty"`
	PolishStyle    string   `json:"polishStyle,omitempty"`
	RawPinyin      string   `json:"rawPinyin,omitempty"`
	SelectedPrefix string   `json:"selectedPrefix,omitempty"`
	TopLocal       []string `json:"topLocal,omitempty"`
	ContextBefore  string   `json:"contextBefore,omitempty"`
	HostID         string   `json:"hostId,omitempty"`
}

type computeProxyWaiter struct {
	onEvent func(computeProxyEvent)
	done    chan computeProxyResult
}

type computeProxyClient struct {
	mu              sync.Mutex
	waiters         map[string]*computeProxyWaiter
	predictInFlight int
}

func (c *computeProxyClient) tryAcquirePredict() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.predictInFlight >= imePredictProxyMaxConcurrent {
		return false
	}
	c.predictInFlight++
	return true
}

func (c *computeProxyClient) releasePredict() {
	c.mu.Lock()
	if c.predictInFlight > 0 {
		c.predictInFlight--
	}
	c.mu.Unlock()
}

func (c *computeProxyClient) register(id string, onEvent func(computeProxyEvent)) chan computeProxyResult {
	ch := make(chan computeProxyResult, 1)
	c.mu.Lock()
	if c.waiters == nil {
		c.waiters = make(map[string]*computeProxyWaiter)
	}
	c.waiters[id] = &computeProxyWaiter{onEvent: onEvent, done: ch}
	c.mu.Unlock()
	return ch
}

func (c *computeProxyClient) unregister(id string) {
	c.mu.Lock()
	delete(c.waiters, id)
	c.mu.Unlock()
}

func (c *computeProxyClient) handleEvent(ev computeProxyEvent) {
	c.mu.Lock()
	w := c.waiters[ev.ID]
	c.mu.Unlock()
	if w != nil && w.onEvent != nil {
		w.onEvent(ev)
	}
}

func (c *computeProxyClient) handleResult(res computeProxyResult) {
	c.mu.Lock()
	w := c.waiters[res.ID]
	delete(c.waiters, res.ID)
	c.mu.Unlock()
	if w != nil {
		select {
		case w.done <- res:
		default:
		}
	}
}

func (c *computeProxyClient) closeAll() {
	c.mu.Lock()
	waiters := c.waiters
	c.waiters = nil
	c.mu.Unlock()
	for id, w := range waiters {
		select {
		case w.done <- computeProxyResult{Type: "compute-proxy-result", ID: id, OK: false, Error: "session_closed"}:
		default:
		}
	}
}

func (p *client) canComputeProxy() bool {
	return p != nil && p.control != nil && p.sendRawControl != nil
}

func sendComputeProxyFrames(send func(string) error, req computeProxyNativeRequest, audio []byte) error {
	if req.ID == "" {
		return errors.New("missing request id")
	}
	if send == nil {
		return errors.New("proxy unavailable")
	}
	switch req.Op {
	case "cancel":
		data, err := json.Marshal(map[string]any{
			"type": "compute-proxy",
			"id":   req.ID,
			"op":   "cancel",
		})
		if err != nil {
			return err
		}
		return send(string(data))
	case "polish":
		payload := map[string]any{
			"type":       "compute-proxy",
			"id":         req.ID,
			"op":         "polish",
			"text":       req.Text,
			"scene":      req.Scene,
			"appName":    req.AppName,
			"deviceName": req.DeviceName,
		}
		if req.PolishStyle != "" {
			payload["polishStyle"] = req.PolishStyle
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		return send(string(data))
	case "ime_predict":
		predictReq := domain.IMEPredictRequest{
			RawPinyin:      req.RawPinyin,
			SelectedPrefix: req.SelectedPrefix,
			TopLocal:       req.TopLocal,
			ContextBefore:  req.ContextBefore,
			HostID:         req.HostID,
		}
		if err := domain.ValidateAndNormalizeIMEPredictRequest(&predictReq); err != nil {
			return err
		}
		payload := map[string]any{
			"type":      "compute-proxy",
			"id":        req.ID,
			"op":        "ime_predict",
			"rawPinyin": predictReq.RawPinyin,
		}
		if predictReq.SelectedPrefix != "" {
			payload["selectedPrefix"] = predictReq.SelectedPrefix
		}
		if len(predictReq.TopLocal) > 0 {
			payload["topLocal"] = predictReq.TopLocal
		}
		if predictReq.ContextBefore != "" {
			payload["contextBefore"] = predictReq.ContextBefore
		}
		if predictReq.HostID != "" {
			payload["hostId"] = predictReq.HostID
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		return send(string(data))
	case "dictate":
		if len(audio) == 0 {
			return errors.New("empty audio")
		}
		if len(audio) > computeProxyMaxAudioBytes {
			return errors.New("payload_too_large")
		}
		format := req.Format
		if format == "" {
			format = "pcm16"
		}
		seq := 0
		for offset := 0; offset < len(audio); offset += computeProxyRawChunkBytes {
			end := min(len(audio), offset+computeProxyRawChunkBytes)
			done := end == len(audio)
			payload := map[string]any{
				"type":       "compute-proxy",
				"id":         req.ID,
				"op":         "dictate",
				"format":     format,
				"scene":      req.Scene,
				"appName":    req.AppName,
				"deviceName": req.DeviceName,
				"skipPolish": req.SkipPolish,
				"seq":        seq,
				"done":       done,
				"audio":      base64.StdEncoding.EncodeToString(audio[offset:end]),
			}
			if seq == 0 {
				payload["totalBytes"] = len(audio)
			}
			data, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			if err := send(string(data)); err != nil {
				return err
			}
			seq++
		}
		return nil
	default:
		return errors.New("unsupported op")
	}
}

func (remote *app) runComputeProxyRequest(
	ctx context.Context,
	req computeProxyNativeRequest,
	emit func(map[string]any),
) {
	sendErr := func(code string) {
		if emit != nil {
			emit(map[string]any{
				"type":  "result",
				"id":    req.ID,
				"ok":    false,
				"error": code,
			})
		}
	}
	peer := remote.peer
	if !remote.connected || remote.reconnecting || peer == nil || peer.sendRawControl == nil || !remote.hasControl() {
		sendErr("host_offline")
		return
	}
	if req.Op == "cancel" {
		_ = sendComputeProxyFrames(peer.sendRawControl, req, nil)
		peer.proxy.unregister(req.ID)
		return
	}

	if req.Op == "ime_predict" {
		if !peer.proxy.tryAcquirePredict() {
			sendErr("too_many_requests")
			return
		}
		defer peer.proxy.releasePredict()
	}

	var audio []byte
	if req.Op == "dictate" {
		switch {
		case req.AudioPath != "":
			data, err := os.ReadFile(req.AudioPath)
			_ = os.Remove(req.AudioPath)
			if err != nil {
				sendErr("audio_read_failed")
				return
			}
			audio = data
		case req.AudioB64 != "":
			data, err := base64.StdEncoding.DecodeString(req.AudioB64)
			if err != nil {
				sendErr("invalid_audio")
				return
			}
			audio = data
		}
		if len(audio) == 0 {
			sendErr("empty_audio")
			return
		}
		if len(audio) > computeProxyMaxAudioBytes {
			sendErr("payload_too_large")
			return
		}
	}

	resCh := peer.proxy.register(req.ID, func(ev computeProxyEvent) {
		if emit == nil {
			return
		}
		msg := map[string]any{
			"type": "event",
			"id":   req.ID,
		}
		if ev.Phase != "" {
			msg["phase"] = ev.Phase
		}
		if ev.RawText != "" {
			msg["rawText"] = ev.RawText
		}
		if ev.AIModel != "" {
			msg["aiModel"] = ev.AIModel
		}
		if ev.Delta != "" {
			msg["delta"] = ev.Delta
		}
		emit(msg)
	})
	defer peer.proxy.unregister(req.ID)

	if err := sendComputeProxyFrames(peer.sendRawControl, req, audio); err != nil {
		if errors.Is(err, domain.ErrInvalidConfig) {
			sendErr("invalid_request")
			return
		}
		sendErr("send_failed")
		return
	}

	timeout := computeProxyTimeout
	if req.Op == "ime_predict" {
		timeout = imePredictProxyTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case res := <-resCh:
		if emit == nil {
			return
		}
		payload := map[string]any{
			"type":      "result",
			"id":        req.ID,
			"ok":        res.OK,
			"text":      res.Text,
			"rawText":   res.RawText,
			"aiModel":   res.AIModel,
			"polished":  res.Polished,
			"error":     res.Error,
			"elapsedMs": res.ElapsedMS,
		}
		if len(res.Candidates) > 0 {
			payload["candidates"] = res.Candidates
		}
		if res.LatencyMS > 0 {
			payload["latencyMs"] = res.LatencyMS
		}
		emit(payload)
	case <-waitCtx.Done():
		_ = sendComputeProxyFrames(peer.sendRawControl, computeProxyNativeRequest{ID: req.ID, Op: "cancel"}, nil)
		sendErr("timeout")
	}
}

func (remote *app) hostProxyStatePayload() map[string]any {
	link := remote.currentRoomLink()
	connected := remote.connected && !remote.reconnecting
	canProxy := connected && remote.peer != nil && remote.peer.sendRawControl != nil && remote.hasControl()
	activeID := ""
	if cfg := remote.computeHost(link); cfg.ComputeToken != "" {
		activeID = hostTokenID(cfg.ComputeToken)
	}
	hostName := remote.info.HostName
	if hostName == "" && link != "" {
		hostName = remote.hostsMeta[link].HostName
	}
	connectedIP := remote.info.ConnectedIP
	if connectedIP == "" && link != "" {
		connectedIP = remote.hostsMeta[link].ConnectedIP
	}
	return map[string]any{
		"connected":    connected,
		"canProxy":     canProxy,
		"activeHostID": activeID,
		"hostName":     hostName,
		"connectedIP":  connectedIP,
		"revision":     remote.ime.revision,
	}
}

func (remote *app) syncHostState() {
	payload := remote.hostProxyStatePayload()
	if remote.syncHostStateFn != nil {
		remote.syncHostStateFn(payload)
		return
	}
	if remote.window == nil {
		return
	}
	go func() {
		_ = mygo.Native("remoteinput").Call(context.Background(), "syncHostState", payload, nil)
	}()
}
