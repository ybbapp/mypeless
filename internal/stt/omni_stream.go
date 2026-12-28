package stt

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	omniWSConnectTimeout   = 10 * time.Second
	omniFrameBytes         = omniSampleRate / 10 * 2 // 100ms PCM16 mono 16kHz (3200 bytes)
	omniMaxQueuedBytes     = 30 * omniSampleRate * 2 // 30s preview backlog ceiling
	omniWSRolloverBytes    = 90 * omniSampleRate * 2 // roll WS before server's 128s final_audio_ cap
	omniWSOutQueueCap      = 512                     // 51.2s of 100ms frames
	omniWSReconnectInitial   = 200 * time.Millisecond
	omniWSReconnectMax       = 2 * time.Second
	omniPauseWindowMS        = 50 // 50ms energy window
	omniAdaptiveMinThreshold = 0.0003
	omniAdaptiveMaxThreshold = 0.015
	omniSilentGuardP90       = 0.0005
	omniAdaptiveNoiseMult    = 2.5
	omniAdaptiveSpeechRatio  = 0.22
	omniAdaptiveSpeechCap    = 0.50
)

type omniRealtimeEvent struct {
	Type      string `json:"type"`
	Index     int    `json:"event_index"`
	Segment   int    `json:"segment_id"`
	Text      string `json:"text"`
	Final     bool   `json:"is_final"`
	SessionID string `json:"session_id"`
	Error     *struct {
		Type string `json:"type"`
		Code string `json:"code"`
	} `json:"error"`
}

type omniAssembler struct {
	lastIndex   int
	finals      map[int]string
	provSegment int
	provText    string
	hasProv     bool
}

func (a *omniAssembler) apply(index, segment int, text string, final bool) (string, bool) {
	if index > 0 {
		if index <= a.lastIndex {
			return "", false
		}
		a.lastIndex = index
	}
	if a.finals == nil {
		a.finals = make(map[int]string)
	}
	if final {
		a.finals[segment] = text
		if a.hasProv && a.provSegment == segment {
			a.hasProv = false
			a.provText = ""
		}
	} else if _, done := a.finals[segment]; !done {
		a.provSegment = segment
		a.provText = text
		a.hasProv = true
	} else {
		return "", false
	}
	return a.text(), true
}

func (a *omniAssembler) text() string {
	ids := make([]int, 0, len(a.finals))
	for id := range a.finals {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	parts := make([]string, 0, len(ids)+1)
	for _, id := range ids {
		parts = append(parts, a.finals[id])
	}
	if a.hasProv {
		parts = append(parts, a.provText)
	}
	return joinOmniParts(parts)
}

type omniStreamSession struct {
	engine    *Omni
	lease     *omniLease
	spec      OmniModelSpec
	langHint  string
	bias      omniContextBias
	onPartial func(domain.PartialTranscript)

	ctx            context.Context
	cancel         context.CancelFunc
	planningCtx    context.Context
	cancelPlanning context.CancelFunc

	pieceWake     chan struct{}
	pieceDone     chan struct{}
	reconnectWake chan struct{}
	reconnectDone chan struct{}

	mu                sync.Mutex
	conn              *websocket.Conn
	sessionID         string
	wsGen             uint64
	wsOut             chan []byte
	wsCancel          context.CancelFunc
	wsBaseByte        int // absolute stream byte offset of current WS session's sample 0
	wsReceivedSegment bool
	streamedBytes     int // written PCM at the most recent nonempty segment
	segmentWake       chan struct{}
	wsSentBytes       int    // bytes enqueued to current WS session
	previewPrefix     string // live text preserved across WS rollovers/reconnects
	reconnectReason   string
	rolloverWanted    bool
	nextRolloverAt    time.Time
	reconnectFailed   int

	audio           []byte // PCM16 mono 16kHz retained for unrecognised tail
	audioStart      int    // absolute byte offset of audio[0]
	windowRMS       []float64
	rmsNextOffset   int // absolute byte offset of next unmeasured 50ms RMS window
	frameBuf        []byte // staging buffer to flush 100ms WS frames
	queued          int
	preview         bool
	finished        bool
	canceled        bool
	asm             omniAssembler
	pieceCommitted  int // bytes committed by EarlyPieces
	pieceTexts      []string
	pieceLanguage   string
	activePieceDone chan struct{}
	releaseOnce     sync.Once
	startedAt       time.Time
	firstAudioAt    time.Time
	firstPartialMS  int64
	lastSegmentAt   time.Time
}

func dialOmniWS(ctx context.Context, client *http.Client, ep OmniEndpoint, langHint string, bias omniContextBias, reason string) (*websocket.Conn, string, error) {
	modelName := configValue(ep.Model, ep.ModelID)
	u := url.URL{
		Scheme:   "ws",
		Host:     ep.Host + ":" + strconv.Itoa(ep.Port),
		Path:     "/v1/realtime",
		RawQuery: url.Values{"intent": {"transcription"}, "model": {modelName}}.Encode(),
	}
	dctx, dcancel := context.WithTimeout(ctx, omniWSConnectTimeout)
	defer dcancel()

	c, _, err := websocket.Dial(dctx, u.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		log.Printf("sglang-omni realtime dial failed: model=%s lang=%q bias_terms=%d reason=%s err=%v",
			modelName, langHint, len(bias.terms), reason, err)
		return nil, "", err
	}
	c.SetReadLimit(1 << 20)
	sessionCfg := map[string]any{
		"input_audio_format": "pcm16",
		"turn_detection":     nil,
		"final_prompt":       bias.context,
	}
	if langHint != "" {
		sessionCfg["language"] = langHint
	}
	if werr := writeOmniWSJSON(dctx, c, map[string]any{
		"type":    "session.update",
		"session": sessionCfg,
	}); werr != nil {
		c.CloseNow()
		log.Printf("sglang-omni realtime session.update failed: model=%s lang=%q bias_terms=%d reason=%s err=%v",
			modelName, langHint, len(bias.terms), reason, werr)
		return nil, "", werr
	}
	for {
		ev, rerr := readOmniWSEvent(dctx, c)
		if rerr != nil {
			c.CloseNow()
			log.Printf("sglang-omni realtime handshake read failed: model=%s lang=%q bias_terms=%d reason=%s err=%v",
				modelName, langHint, len(bias.terms), reason, rerr)
			return nil, "", rerr
		}
		if ev.Type == "transcription_session.updated" {
			log.Printf("sglang-omni realtime connected: model=%s lang=%q bias_terms=%d session=%s reason=%s",
				modelName, langHint, len(bias.terms), ev.SessionID, reason)
			return c, ev.SessionID, nil
		}
		if ev.Type == "error" {
			code := "error"
			if ev.Error != nil && ev.Error.Code != "" {
				code = ev.Error.Code
			}
			c.CloseNow()
			err = fmt.Errorf("sglang-omni: realtime session refused (%s)", code)
			log.Printf("sglang-omni realtime refused: model=%s lang=%q bias_terms=%d reason=%s code=%s",
				modelName, langHint, len(bias.terms), reason, code)
			return nil, "", err
		}
	}
}

// StartStream opens a dual-channel sglang-omni session:
//   - Realtime WebSocket (/v1/realtime) for low-latency partial transcripts and
//     KV cache prefill via final_prompt, with automatic rollover/reconnect so
//     long recordings (>1m) keep streaming smoothly;
//   - SSE Final (/v1/audio/transcriptions) reusing realtime_session at Finish,
//     with background EarlyPieces cutting for long recordings (>20s).
func (e *Omni) StartStream(ctx context.Context, opts domain.TranscribeOptions, onPartial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec := e.resolveModelSpec(opts.Config)
	lease, err := e.acquireLease(ctx, spec.ID)
	if err != nil {
		return nil, err
	}
	langHint := omniLanguageHint(cloudLanguage(opts.Config))
	bias := spec.buildContextBias(opts.ContextualStrings)

	conn, sessionID, dialErr := dialOmniWS(ctx, e.client, lease.Endpoint(), langHint, bias, "initial")

	sctx, cancel := context.WithCancel(ctx)
	pctx, cancelPlanning := context.WithCancel(sctx)
	s := &omniStreamSession{
		engine:         e,
		lease:          lease,
		spec:           spec,
		langHint:       langHint,
		bias:           bias,
		onPartial:      onPartial,
		ctx:            sctx,
		cancel:         cancel,
		planningCtx:    pctx,
		cancelPlanning: cancelPlanning,
		segmentWake:    make(chan struct{}, 1),
		pieceWake:      make(chan struct{}, 1),
		pieceDone:      make(chan struct{}),
		reconnectWake:  make(chan struct{}, 1),
		reconnectDone:  make(chan struct{}),
		startedAt:      time.Now(),
	}
	if conn != nil {
		s.attachWSLocked(conn, sessionID, 0, false)
	} else if dialErr != nil {
		s.reconnectReason = "initial_failed"
		select {
		case s.reconnectWake <- struct{}{}:
		default:
		}
	}
	go s.reconnectLoop()
	go s.earlyPiecesLoop()
	return s, nil
}

func (s *omniStreamSession) previewTextLocked() string {
	return joinOmniParts([]string{s.previewPrefix, s.asm.text()})
}

// attachWSLocked installs a connected WS session and launches its read/write loops.
// Caller must hold s.mu. Returns any superseded connection and cancel func for closing outside s.mu.
func (s *omniStreamSession) attachWSLocked(conn *websocket.Conn, sessionID string, baseByte int, keepFrameBuf bool) (*websocket.Conn, context.CancelFunc) {
	oldConn := s.conn
	oldCancel := s.wsCancel

	if s.conn != nil {
		s.previewPrefix = s.previewTextLocked()
		s.asm = omniAssembler{}
	}
	if !keepFrameBuf {
		s.frameBuf = nil
	}
	s.wsGen++
	gen := s.wsGen
	wsCtx, wsCancel := context.WithCancel(s.planningCtx)
	wsOut := make(chan []byte, omniWSOutQueueCap)

	s.conn = conn
	s.sessionID = sessionID
	s.wsOut = wsOut
	s.wsCancel = wsCancel
	s.wsBaseByte = baseByte
	s.wsReceivedSegment = false
	s.wsSentBytes = 0
	s.queued = 0
	s.preview = true
	s.rolloverWanted = false

	// Rescue a silent socket with the retained, unacknowledged audio. Do
	// not charge replayed frames against the new socket's speech watchdog.
	replayBytes := 0
	if !keepFrameBuf && s.reconnectReason == "no_segments" {
		pending := s.audio[baseByte-s.audioStart:]
		for len(pending) >= omniFrameBytes {
			wsOut <- slices.Clone(pending[:omniFrameBytes])
			pending = pending[omniFrameBytes:]
			replayBytes += omniFrameBytes
		}
		s.frameBuf = slices.Clone(pending)
		s.queued = replayBytes
		s.wsSentBytes = replayBytes
	}
	s.reconnectReason = ""
	go s.writeLoop(wsCtx, gen, conn, wsOut, replayBytes)
	go s.readLoop(wsCtx, gen, conn)
	return oldConn, oldCancel
}

// dropWSLocked detaches the active WS generation (if gen matches), preserves the
// accumulated live preview text, and schedules background reconnection.
// Caller must hold s.mu. Returns the detached conn and cancel func to clean up outside s.mu.
func (s *omniStreamSession) dropWSLocked(gen uint64, reason string, err error) (*websocket.Conn, context.CancelFunc) {
	if s.wsGen == gen && s.finished {
		s.preview = false
	}
	if s.wsGen != gen || s.finished || s.canceled || (!s.preview && s.conn == nil) {
		return nil, nil
	}
	oldConn := s.conn
	oldCancel := s.wsCancel
	audioSec := float64(s.audioStart+len(s.audio)) / float64(omniSampleRate*2)
	queuedBytes := s.queued

	s.previewPrefix = s.previewTextLocked()
	s.asm = omniAssembler{}
	s.conn = nil
	s.sessionID = ""
	s.wsOut = nil
	s.wsCancel = nil
	s.frameBuf = nil
	s.queued = 0
	s.wsSentBytes = 0
	s.preview = false
	s.rolloverWanted = false
	s.wsGen++

	if s.planningCtx.Err() == nil {
		s.reconnectReason = reason
		select {
		case s.reconnectWake <- struct{}{}:
		default:
		}
		log.Printf("sglang-omni realtime preview interrupted: model=%s ws_gen=%d reason=%s audio_sec=%.2f queued_bytes=%d err=%v",
			s.spec.ID, gen, reason, audioSec, queuedBytes, err)
	}
	return oldConn, oldCancel
}

func (s *omniStreamSession) reconnectLoop() {
	defer close(s.reconnectDone)
	for {
		select {
		case <-s.reconnectWake:
		case <-s.planningCtx.Done():
			return
		}
		for {
			s.mu.Lock()
			if s.finished || s.canceled || s.planningCtx.Err() != nil {
				s.mu.Unlock()
				return
			}
			rollover := s.rolloverWanted && s.preview
			if !rollover && s.preview {
				s.mu.Unlock()
				break
			}
			reason := s.reconnectReason
			if rollover {
				reason = "rollover"
			} else if reason == "" {
				reason = "reconnect"
			}
			failed := s.reconnectFailed
			lease := s.lease
			s.mu.Unlock()

			if !rollover && failed > 0 {
				delay := s.engine.wsReconnectInit()
				maxDelay := s.engine.wsReconnectMax()
				for i := 1; i < failed && delay < maxDelay; i++ {
					delay *= 2
				}
				if delay > maxDelay {
					delay = maxDelay
				}
				t := time.NewTimer(delay)
				select {
				case <-t.C:
				case <-s.planningCtx.Done():
					t.Stop()
					return
				}
			}

			if lease == nil {
				return
			}
			conn, sessionID, err := dialOmniWS(s.planningCtx, s.engine.client, lease.Endpoint(), s.langHint, s.bias, reason)
			if err != nil {
				if s.planningCtx.Err() != nil {
					return
				}
				s.mu.Lock()
				s.reconnectFailed++
				s.rolloverWanted = false
				if rollover {
					s.nextRolloverAt = time.Now().Add(s.engine.wsReconnectMax())
				}
				stillDown := !s.preview
				s.mu.Unlock()
				if !stillDown {
					break
				}
				continue
			}

			s.mu.Lock()
			if s.finished || s.canceled || s.planningCtx.Err() != nil {
				s.mu.Unlock()
				conn.CloseNow()
				return
			}
			var baseByte int
			keepFrameBuf := rollover && s.preview
			if keepFrameBuf {
				baseByte = s.audioStart + len(s.audio) - len(s.frameBuf)
			} else {
				baseByte = s.audioStart + len(s.audio)
				if s.reconnectReason == "no_segments" {
					budget := min(s.engine.wsMaxQueuedBytes()/2, omniWSOutQueueCap*omniFrameBytes/2)
					baseByte = max(s.wsBaseByte, s.audioStart, baseByte-budget/2*2)
				}
			}
			oldConn, oldCancel := s.attachWSLocked(conn, sessionID, baseByte, keepFrameBuf)
			if rollover {
				s.reconnectFailed = 0
			}
			gen := s.wsGen
			s.mu.Unlock()

			if oldCancel != nil {
				oldCancel()
			}
			if oldConn != nil {
				oldConn.CloseNow()
			}
			log.Printf("sglang-omni realtime active: model=%s ws_gen=%d session=%s base_sec=%.2f reason=%s",
				s.spec.ID, gen, sessionID, float64(baseByte)/float64(omniSampleRate*2), reason)
			break
		}
	}
}

func writeOmniWSJSON(ctx context.Context, c *websocket.Conn, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, raw)
}

func readOmniWSEvent(ctx context.Context, c *websocket.Conn) (omniRealtimeEvent, error) {
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			return omniRealtimeEvent{}, err
		}
		var ev omniRealtimeEvent
		if typ == websocket.MessageText && json.Unmarshal(b, &ev) == nil && ev.Type != "" {
			return ev, nil
		}
	}
}

func (s *omniStreamSession) PushAudio(chunk domain.AudioChunk) error {
	pcm := convertChunkToPCM16(chunk)
	if len(pcm) == 0 {
		return nil
	}
	var oldConn *websocket.Conn
	var oldCancel context.CancelFunc

	s.mu.Lock()
	if s.finished || s.canceled {
		s.mu.Unlock()
		return nil
	}
	if s.firstAudioAt.IsZero() {
		s.firstAudioAt = time.Now()
	}
	s.audio = append(s.audio, pcm...)
	s.appendWindowRMSLocked()
	select {
	case s.pieceWake <- struct{}{}:
	default:
	}
	if !s.preview {
		s.mu.Unlock()
		return nil
	}
	s.frameBuf = append(s.frameBuf, pcm...)
	for len(s.frameBuf) >= omniFrameBytes {
		frame := append([]byte(nil), s.frameBuf[:omniFrameBytes]...)
		s.frameBuf = s.frameBuf[omniFrameBytes:]
		var ok bool
		ok, oldConn, oldCancel = s.enqueueFrameLocked(frame)
		if !ok {
			break
		}
	}
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldConn != nil {
		oldConn.CloseNow()
	}
	return nil
}

func (s *omniStreamSession) enqueueFrameLocked(frame []byte) (bool, *websocket.Conn, context.CancelFunc) {
	if s.wsOut == nil || !s.preview {
		return false, nil, nil
	}
	if s.queued+len(frame) > s.engine.wsMaxQueuedBytes() {
		oldConn, oldCancel := s.dropWSLocked(s.wsGen, "backpressure", nil)
		return false, oldConn, oldCancel
	}
	select {
	case s.wsOut <- frame:
		s.queued += len(frame)
		s.wsSentBytes += len(frame)
		if limit := s.engine.wsRolloverBytes(); limit > 0 && s.wsSentBytes >= limit && !s.rolloverWanted && time.Now().After(s.nextRolloverAt) {
			s.rolloverWanted = true
			select {
			case s.reconnectWake <- struct{}{}:
			default:
			}
		}
		return true, nil, nil
	default:
		oldConn, oldCancel := s.dropWSLocked(s.wsGen, "queue_full", nil)
		return false, oldConn, oldCancel
	}
}

func (s *omniStreamSession) writeLoop(wsCtx context.Context, gen uint64, conn *websocket.Conn, out <-chan []byte, replayBytes int) {
	voicedBytes := 0
	for {
		select {
		case frame, ok := <-out:
			if !ok {
				return
			}
			raw, _ := json.Marshal(map[string]string{
				"type":  "input_audio_buffer.append",
				"audio": base64.StdEncoding.EncodeToString(frame),
			})
			n := len(frame)
			if replayBytes > 0 {
				replayBytes -= n
			} else if omniWindowRMS(frame, 0, n/2) >= 0.002 {
				voicedBytes += n
			}
			if err := conn.Write(wsCtx, websocket.MessageText, raw); err != nil {
				s.mu.Lock()
				oldConn, oldCancel := s.dropWSLocked(gen, "write_error", err)
				s.mu.Unlock()
				if oldCancel != nil {
					oldCancel()
				}
				if oldConn != nil {
					oldConn.CloseNow()
				}
				return
			}
			s.mu.Lock()
			if s.wsGen == gen {
				// Count successfully written speech, excluding silence and queue time.
				if !s.wsReceivedSegment && voicedBytes >= 10*omniSampleRate*2 {
					oldConn, oldCancel := s.dropWSLocked(gen, "no_segments", nil)
					s.mu.Unlock()
					if oldCancel != nil {
						oldCancel()
					}
					if oldConn != nil {
						oldConn.CloseNow()
					}
					return
				}
				s.queued -= n
				if s.queued < 0 {
					s.queued = 0
				}
			}
			s.mu.Unlock()
		case <-wsCtx.Done():
			return
		}
	}
}

func (s *omniStreamSession) readLoop(wsCtx context.Context, gen uint64, conn *websocket.Conn) {
	for {
		ev, err := readOmniWSEvent(wsCtx, conn)
		if err != nil {
			s.mu.Lock()
			oldConn, oldCancel := s.dropWSLocked(gen, "read_error", err)
			s.mu.Unlock()
			if oldCancel != nil {
				oldCancel()
			}
			if oldConn != nil {
				oldConn.CloseNow()
			}
			return
		}
		switch ev.Type {
		case "transcription.segment":
			s.mu.Lock()
			if s.wsGen != gen {
				s.mu.Unlock()
				return
			}
			_, ok := s.asm.apply(ev.Index, ev.Segment, ev.Text, ev.Final)
			text := s.previewTextLocked()
			cb := s.onPartial
			finished := s.finished
			var metrics *domain.STTMetrics
			if ok && strings.TrimSpace(ev.Text) != "" {
				now := time.Now()
				s.wsReceivedSegment = true
				s.streamedBytes = s.wsSentBytes - s.queued
				refStart := s.firstAudioAt
				if refStart.IsZero() {
					refStart = s.startedAt
				}
				if s.firstPartialMS == 0 && !refStart.IsZero() {
					s.firstPartialMS = max(1, now.Sub(refStart).Milliseconds())
				}
				stepRef := s.lastSegmentAt
				if stepRef.IsZero() {
					stepRef = refStart
				}
				stepMS := int64(0)
				if !stepRef.IsZero() {
					stepMS = max(1, now.Sub(stepRef).Milliseconds())
				}
				s.lastSegmentAt = now
				audioDur := omniPCMDuration(make([]byte, s.audioStart+len(s.audio)))
				var pid int
				var modelName string
				if s.lease != nil {
					ep := s.lease.Endpoint()
					pid = ep.PID
					modelName = configValue(ep.ModelID, ep.Model)
				}
				if modelName == "" {
					modelName = s.spec.ID
				}
				memMB, memPeakMB := SampleProcessMemoryMB(pid)
				metrics = &domain.STTMetrics{
					Engine:          "sglang-omni",
					Backend:         "MLX",
					Model:           modelName,
					ComputeHost:     "local",
					AudioDurationMS: audioDur.Milliseconds(),
					FirstMS:         s.firstPartialMS,
					LatencyMS:       stepMS,
					RTF:             computeRTF(time.Duration(stepMS)*time.Millisecond, audioDur),
					MemMB:           memMB,
					MemPeakMB:       memPeakMB,
					Partial:         true,
				}
				select {
				case s.segmentWake <- struct{}{}:
				default:
				}
				s.reconnectFailed = 0
			}
			s.mu.Unlock()
			if metrics != nil {
				domain.EmitSTTMetrics(s.ctx, *metrics)
			}
			if ok && !finished && cb != nil {
				cb(domain.PartialTranscript{
					Text:     text,
					Final:    false,
					Language: s.langHint,
				})
			}
		case "error":
			code := "error"
			if ev.Error != nil && ev.Error.Code != "" {
				code = ev.Error.Code
			}
			s.mu.Lock()
			oldConn, oldCancel := s.dropWSLocked(gen, "server_error:"+code, nil)
			s.mu.Unlock()
			if oldCancel != nil {
				oldCancel()
			}
			if oldConn != nil {
				oldConn.CloseNow()
			}
			return
		}
	}
}

func (s *omniStreamSession) earlyPiecesLoop() {
	defer close(s.pieceDone)
	afterSamples := int(s.engine.earlyAfter.Seconds() * omniSampleRate)
	minSamples := int(s.engine.pieceMin.Seconds() * omniSampleRate)
	targetSamples := int(s.engine.pieceTarget.Seconds() * omniSampleRate)
	maxSamples := int(s.engine.pieceMax.Seconds() * omniSampleRate)
	pauseSamples := int(s.engine.pauseMin.Seconds() * omniSampleRate)
	windowSamples := max(int(omniCutWindow.Seconds()*omniSampleRate), 1)
	if afterSamples <= 0 || minSamples <= 0 || maxSamples <= minSamples {
		return
	}
	lookedSamples := 0
	for {
		select {
		case <-s.pieceWake:
		case <-s.planningCtx.Done():
			return
		}
		s.mu.Lock()
		if s.finished || s.canceled || s.planningCtx.Err() != nil {
			s.mu.Unlock()
			return
		}
		start := s.pieceCommitted
		pending := append([]byte(nil), s.audio[start-s.audioStart:]...)
		vad := s.adaptiveVADLocked()
		s.mu.Unlock()

		totalSamples := (start + len(pending)) / 2
		pendingSamples := len(pending) / 2
		if totalSamples < afterSamples || pendingSamples < targetSamples || totalSamples-lookedSamples < omniSampleRate {
			continue
		}
		lookedSamples = totalSamples
		cutSamples, ok := omniFindPieceCutWithVAD(pending, minSamples, maxSamples, pauseSamples, windowSamples, vad)
		if !ok {
			continue
		}

		s.mu.Lock()
		if s.finished || s.canceled || s.planningCtx.Err() != nil || s.pieceCommitted != start {
			s.mu.Unlock()
			return
		}
		doneCh := make(chan struct{})
		s.activePieceDone = doneCh
		var known omniPrior
		piecePCM := pending[:cutSamples*2]
		pieceEndSample := 0
		if s.sessionID != "" && s.preview && s.wsBaseByte <= start {
			known.session = s.sessionID
			if start == 0 && s.wsBaseByte == 0 && s.langHint != "" {
				known.text = s.asm.text()
			}
			pieceEndSample = (start + len(piecePCM) - s.wsBaseByte) / 2
		}
		pieceIdx := len(s.pieceTexts) + 1
		leasePtr := &s.lease
		s.mu.Unlock()

		pieceStartSec := float64(start) / float64(omniSampleRate*2)
		pieceEndSec := float64(start+len(piecePCM)) / float64(omniSampleRate*2)
		pieceBegin := time.Now()
		req := omniFinalRequest{
			pcm:       piecePCM,
			language:  s.langHint,
			context:   s.bias.context,
			maxTokens: omniTokenBudget(omniPCMDuration(piecePCM)),
			layout:    omniAudioLayout,
			known:     known,
			pieceEnd:  pieceEndSample,
		}
		res, err := s.engine.doFinalWithRetry(s.ctx, leasePtr, s.spec.ID, req)
		if err == nil {
			res.text = trimOmniEcho(s.ctx, res.text, res.length, s.bias.terms, func(rctx context.Context) (string, error) {
				plainReq := req
				plainReq.context = ""
				plainReq.known.guessAutoLanguage = false
				plainRes, rerr := s.engine.doFinalWithRetry(rctx, leasePtr, s.spec.ID, plainReq)
				if rerr != nil {
					return "", rerr
				}
				return plainRes.text, nil
			})
		}

		log.Printf("sglang-omni early piece: model=%s idx=%d start_sec=%.2f end_sec=%.2f piece_end=%d p15=%.5f p90=%.5f adaptive_thresh=%.5f lang=%q session_reuse=%v guess_auto_lang=%v detected=%q took=%s err=%v",
			s.spec.ID, pieceIdx, pieceStartSec, pieceEndSec, pieceEndSample, vad.P15, vad.P90, vad.Threshold, s.langHint, known.session != "", known.guessAutoLanguage, res.language, time.Since(pieceBegin).Round(time.Millisecond), err)

		s.mu.Lock()
		close(doneCh)
		s.activePieceDone = nil
		if err != nil {
			s.mu.Unlock()
			return
		}
		s.pieceCommitted += len(piecePCM)
		committedOffset := s.pieceCommitted - s.audioStart
		if tail := s.audio[committedOffset:]; committedOffset >= len(tail) {
			s.audio = append([]byte(nil), tail...)
			s.audioStart = s.pieceCommitted
		}
		s.pieceTexts = append(s.pieceTexts, res.text)
		if s.pieceLanguage == "" {
			s.pieceLanguage = configValue(s.langHint, res.language)
		}
		s.mu.Unlock()
		lookedSamples = 0
		select {
		case s.pieceWake <- struct{}{}:
		default:
		}
	}
}

type omniAdaptiveVAD struct {
	P15       float64
	P90       float64
	Threshold float64
	AllSilent bool
}

func omniPauseStepSamples() int {
	step := omniSampleRate * omniPauseWindowMS / 1000
	if step <= 0 {
		return 800
	}
	return step
}

func omniWindowRMSSeries(pcm []byte) []float64 {
	total := len(pcm) / 2
	if total == 0 {
		return nil
	}
	step := omniPauseStepSamples()
	nFull := total / step
	if nFull == 0 {
		return []float64{omniWindowRMS(pcm, 0, total)}
	}
	out := make([]float64, 0, nFull)
	for pos := 0; pos+step <= total; pos += step {
		out = append(out, omniWindowRMS(pcm, pos, step))
	}
	return out
}

func omniPercentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	idx := int(math.Round(float64(len(sorted)-1) * p))
	idx = max(0, min(len(sorted)-1, idx))
	return sorted[idx]
}

// omniComputeAdaptiveVAD derives a session-adaptive silence/pause RMS threshold
// from 50ms window RMS values, protecting both quiet high-SNR microphones and
// high-gain microphones while guarding against pure silence/noise-only audio.
func omniComputeAdaptiveVAD(windowRMS []float64) omniAdaptiveVAD {
	if len(windowRMS) == 0 {
		return omniAdaptiveVAD{Threshold: omniAdaptiveMinThreshold, AllSilent: true}
	}
	sorted := slices.Clone(windowRMS)
	slices.Sort(sorted)
	p15 := omniPercentile(sorted, 0.15)
	p90 := omniPercentile(sorted, 0.90)
	if p90 < omniAdaptiveMinThreshold || (p90 < omniSilentGuardP90 && p90 < p15*omniAdaptiveNoiseMult) {
		return omniAdaptiveVAD{
			P15:       p15,
			P90:       p90,
			Threshold: omniAdaptiveMinThreshold,
			AllSilent: true,
		}
	}
	thresh := max(p15*omniAdaptiveNoiseMult, p90*omniAdaptiveSpeechRatio)
	if speechCap := p90 * omniAdaptiveSpeechCap; thresh > speechCap {
		thresh = speechCap
	}
	thresh = max(omniAdaptiveMinThreshold, min(thresh, omniAdaptiveMaxThreshold))
	return omniAdaptiveVAD{
		P15:       p15,
		P90:       p90,
		Threshold: thresh,
		AllSilent: false,
	}
}

func (s *omniStreamSession) appendWindowRMSLocked() {
	step := omniPauseStepSamples()
	stepBytes := step * 2
	audioEnd := s.audioStart + len(s.audio)
	if s.rmsNextOffset < s.audioStart {
		s.rmsNextOffset = s.audioStart
	}
	for audioEnd-s.rmsNextOffset >= stepBytes {
		startSample := (s.rmsNextOffset - s.audioStart) / 2
		s.windowRMS = append(s.windowRMS, omniWindowRMS(s.audio, startSample, step))
		s.rmsNextOffset += stepBytes
	}
}

func (s *omniStreamSession) adaptiveVADLocked() omniAdaptiveVAD {
	if len(s.windowRMS) == 0 {
		return omniComputeAdaptiveVAD(omniWindowRMSSeries(s.audio))
	}
	return omniComputeAdaptiveVAD(s.windowRMS)
}

func omniFindPieceCut(pending []byte, lo, hi, pauseMin, window int) (int, bool) {
	vad := omniComputeAdaptiveVAD(omniWindowRMSSeries(pending))
	return omniFindPieceCutWithVAD(pending, lo, hi, pauseMin, window, vad)
}

func omniFindPieceCutWithVAD(pending []byte, lo, hi, pauseMin, window int, vad omniAdaptiveVAD) (int, bool) {
	total := len(pending) / 2
	to := min(total, hi)
	if to <= lo {
		return 0, false
	}
	if vad.AllSilent {
		if total < hi {
			return 0, false
		}
		return omniQuietestSample(pending, lo, hi, window), true
	}
	step := omniPauseStepSamples()
	thresh := max(vad.Threshold, omniAdaptiveMinThreshold)
	bestStart, bestLen := -1, 0
	runStart := -1
	for pos := lo; pos+step <= to; pos += step {
		if omniWindowRMS(pending, pos, step) < thresh {
			if runStart < 0 {
				runStart = pos
			}
			runLen := (pos + step) - runStart
			if runLen > bestLen {
				bestStart = runStart
				bestLen = runLen
			}
		} else {
			runStart = -1
		}
	}
	if bestLen >= pauseMin {
		return bestStart + bestLen/2, true
	}
	if total < hi {
		return 0, false
	}
	return omniQuietestSample(pending, lo, hi, window), true
}

func omniWindowRMS(pcm []byte, startSample, count int) float64 {
	if count <= 0 || (startSample+count)*2 > len(pcm) {
		return 1.0
	}
	var sum float64
	for i := range count {
		s := float64(int16(binary.LittleEndian.Uint16(pcm[(startSample+i)*2:]))) / 32768.0
		sum += s * s
	}
	return math.Sqrt(sum / float64(count))
}

func (s *omniStreamSession) Finish(ctx context.Context) (domain.Transcription, error) {
	result, _, err := s.finish(ctx, false)
	return result, err
}

func (s *omniStreamSession) FinishIncremental(ctx context.Context) (domain.Transcription, bool, error) {
	return s.finish(ctx, true)
}

// Realtime segments carry no audio timestamp. Use the written position as
// an estimate only on an uninterrupted socket, and give late revisions a
// short chance to cover speech that arrived after the last segment.
func (s *omniStreamSession) previewForFinish(ctx context.Context) (string, int) {
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	expired := false
	for {
		s.mu.Lock()
		if !s.preview || s.wsGen != 1 || s.wsBaseByte != 0 || s.pieceCommitted != 0 || s.activePieceDone != nil || s.audioStart != 0 {
			s.mu.Unlock()
			return "", 0
		}
		text, end := s.asm.text(), s.streamedBytes
		tail := s.audio[end:]
		vad := s.adaptiveVADLocked()
		s.mu.Unlock()
		if text != "" && end > 0 {
			if omniSilentTail(tail, vad) || (expired && len(tail) <= omniFrameBytes) {
				return text, end + len(tail)
			}
			if expired && len(tail) <= 3*omniSampleRate*2 {
				return text, end
			}
		}
		if expired {
			return "", 0
		}
		select {
		case <-ctx.Done():
			return "", 0
		case <-s.ctx.Done():
			return "", 0
		case <-timer.C:
			expired = true
		case <-s.segmentWake:
		}
	}
}

func omniSilentTail(pcm []byte, vad omniAdaptiveVAD) bool {
	total := len(pcm) / 2
	if total == 0 {
		return true
	}
	if vad.AllSilent {
		return true
	}
	thresh := max(vad.Threshold, omniAdaptiveMinThreshold)
	step := omniPauseStepSamples()
	for pos := 0; pos < total; pos += step {
		count := min(step, total-pos)
		if omniWindowRMS(pcm, pos, count) >= thresh {
			return false
		}
	}
	return true
}

func (s *omniStreamSession) finish(ctx context.Context, incremental bool) (domain.Transcription, bool, error) {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return domain.Transcription{}, false, domain.ErrNoSpeech
	}
	s.finished = true
	if incremental && s.preview && len(s.frameBuf) > 0 {
		if ok, _, _ := s.enqueueFrameLocked(s.frameBuf); !ok {
			s.preview = false
		}
		s.frameBuf = nil
	}
	s.mu.Unlock()

	var prefix string
	var covered int
	if incremental {
		prefix, covered = s.previewForFinish(ctx)
	}
	s.cancelPlanning()
	<-s.pieceDone
	<-s.reconnectDone
	defer s.cleanup()
	if err := ctx.Err(); err != nil {
		return domain.Transcription{}, false, err
	}

	s.mu.Lock()
	done := s.pieceCommitted
	texts := slices.Clone(s.pieceTexts)
	lang := s.pieceLanguage
	usedPreview := covered > 0 && done == 0
	if usedPreview {
		done = covered
	}
	tail := s.audio[done-s.audioStart:]
	vad := s.adaptiveVADLocked()
	previewText := s.asm.text()
	sessionID := s.sessionID
	wsBaseByte := s.wsBaseByte
	leasePtr := &s.lease
	s.mu.Unlock()

	if usedPreview {
		texts = []string{trimOmniEcho(ctx, prefix, false, s.bias.terms, nil)}
	}

	tailText := ""
	tailLang := ""
	sessionReused := false
	tailSkippedSilent := false
	var err error
	if len(tail) > 0 && done > 0 && omniSilentTail(tail, vad) {
		tailSkippedSilent = true
	} else if len(tail) > 0 {
		var known omniPrior
		if covered == 0 && sessionID != "" && wsBaseByte <= done {
			known.session = sessionID
			sessionReused = true
			if done == 0 && wsBaseByte == 0 && s.langHint != "" {
				known.text = previewText
			}
		}
		tailText, tailLang, err = s.engine.transcribeFinal(ctx, leasePtr, s.spec, tail, s.langHint, s.bias, known)
		if err != nil {
			log.Printf("sglang-omni stream finish failed: model=%s pieces=%d committed_sec=%.2f tail_sec=%.2f p15=%.5f p90=%.5f adaptive_thresh=%.5f lang=%q session_reuse=%v err=%v",
				s.spec.ID, len(texts), float64(done)/float64(omniSampleRate*2), float64(len(tail))/float64(omniSampleRate*2), vad.P15, vad.P90, vad.Threshold, s.langHint, sessionReused, err)
			return domain.Transcription{}, false, err
		}
	}
	if lang == "" {
		lang = configValue(s.langHint, tailLang)
	}
	tailSec := float64(len(tail)) / float64(omniSampleRate*2)
	if tailSkippedSilent {
		tailSec = 0
	}
	log.Printf("sglang-omni stream finished: model=%s pieces=%d committed_sec=%.2f tail_sec=%.2f skipped_silent_tail=%v p15=%.5f p90=%.5f adaptive_thresh=%.5f lang=%q detected=%q session_reuse=%v guess_auto_lang=false",
		s.spec.ID, len(texts), float64(done)/float64(omniSampleRate*2), tailSec, tailSkippedSilent, vad.P15, vad.P90, vad.Threshold, s.langHint, lang, sessionReused)
	fullText := joinOmniParts(append(texts, tailText))
	result, err := transcription(fullText, lang)
	if err == nil && (usedPreview || tailSkippedSilent || len(tail) == 0) {
		s.mu.Lock()
		firstMS := s.firstPartialMS
		totalAudioDur := omniPCMDuration(make([]byte, s.audioStart+len(s.audio)))
		var pid int
		var modelName string
		if s.lease != nil {
			ep := s.lease.Endpoint()
			pid = ep.PID
			modelName = configValue(ep.ModelID, ep.Model)
		}
		if modelName == "" {
			modelName = s.spec.ID
		}
		ref := s.lastSegmentAt
		if ref.IsZero() {
			ref = s.startedAt
		}
		s.mu.Unlock()
		took := time.Since(ref)
		memMB, memPeakMB := SampleProcessMemoryMB(pid)
		domain.EmitSTTMetrics(ctx, domain.STTMetrics{
			Engine:          "sglang-omni",
			Backend:         "MLX",
			Model:           modelName,
			ComputeHost:     "local",
			AudioDurationMS: totalAudioDur.Milliseconds(),
			FirstMS:         firstMS,
			LatencyMS:       max(1, took.Milliseconds()),
			RTF:             computeRTF(took, totalAudioDur),
			MemMB:           memMB,
			MemPeakMB:       memPeakMB,
		})
	}
	return result, done > 0 && err == nil, err
}

func (s *omniStreamSession) Cancel() error {
	s.mu.Lock()
	s.canceled = true
	s.finished = true
	s.preview = false
	s.mu.Unlock()
	s.cancelPlanning()
	s.cancel()
	s.cleanup()
	return nil
}

func (s *omniStreamSession) cleanup() {
	s.releaseOnce.Do(func() {
		s.cancelPlanning()
		s.cancel()
		s.mu.Lock()
		conn := s.conn
		wsCancel := s.wsCancel
		s.conn = nil
		s.wsCancel = nil
		s.wsOut = nil
		s.mu.Unlock()
		if wsCancel != nil {
			wsCancel()
		}
		if conn != nil {
			conn.CloseNow()
		}
		if s.lease != nil {
			s.lease.Release()
		}
	})
}

func convertChunkToPCM16(chunk domain.AudioChunk) []byte {
	if len(chunk.Samples) == 0 {
		return nil
	}
	rate := chunk.Format.SampleRate
	channels := chunk.Format.Channels
	if rate <= 0 || channels <= 0 || len(chunk.Samples)%channels != 0 {
		return nil
	}
	inFrames := len(chunk.Samples) / channels
	outFrames := int(math.Round(float64(inFrames) * float64(omniSampleRate) / float64(rate)))
	if outFrames <= 0 {
		return nil
	}
	out := make([]byte, outFrames*2)
	for i := range outFrames {
		pos := float64(i) * float64(rate) / float64(omniSampleRate)
		left := min(int(pos), inFrames-1)
		right := min(left+1, inFrames-1)
		f1 := monoFrame(chunk.Samples[left*channels:][:channels])
		f2 := monoFrame(chunk.Samples[right*channels:][:channels])
		sample := f1 + (f2-f1)*(pos-float64(left))
		sample = max(-1.0, min(1.0, sample))
		scale := 32767.0
		if sample < 0 {
			scale = 32768.0
		}
		binary.LittleEndian.PutUint16(out[i*2:], uint16(int16(math.Round(sample*scale))))
	}
	return out
}
