package stt

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	omniWSConnectTimeout = 10 * time.Second
	omniFrameBytes       = omniSampleRate / 10 * 2       // 100ms PCM16 mono 16kHz (3200 bytes)
	omniMaxQueuedBytes   = 30 * omniSampleRate * 2       // 30s preview backlog ceiling
	omniPauseThreshold   = 0.012                         // ~-38 dBFS RMS for silence cut detection
	omniPauseWindowMS    = 50                            // 50ms energy window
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

	conn      *websocket.Conn
	sessionID string
	out       chan []byte
	pieceWake chan struct{}
	pieceDone chan struct{}
	readDone  chan struct{}
	writeDone chan struct{}

	mu              sync.Mutex
	audio           []byte // PCM16 mono 16kHz retained for unrecognised tail
	audioStart      int    // absolute byte offset of audio[0]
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
}

// StartStream opens a dual-channel sglang-omni session:
//   - Realtime WebSocket (/v1/realtime) for low-latency partial transcripts and
//     KV cache prefill via final_prompt;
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

	var conn *websocket.Conn
	sessionID := ""
	ep := lease.Endpoint()
	u := url.URL{
		Scheme:   "ws",
		Host:     ep.Host + ":" + strconv.Itoa(ep.Port),
		Path:     "/v1/realtime",
		RawQuery: url.Values{"intent": {"transcription"}, "model": {configValue(ep.Model, ep.ModelID)}}.Encode(),
	}
	dctx, dcancel := context.WithTimeout(ctx, omniWSConnectTimeout)
	c, _, dialErr := websocket.Dial(dctx, u.String(), &websocket.DialOptions{HTTPClient: e.client})
	if dialErr == nil {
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
		}); werr == nil {
			for {
				ev, rerr := readOmniWSEvent(dctx, c)
				if rerr != nil {
					c.CloseNow()
					c = nil
					break
				}
				if ev.Type == "transcription_session.updated" {
					sessionID = ev.SessionID
					conn = c
					break
				}
				if ev.Type == "error" {
					c.CloseNow()
					c = nil
					break
				}
			}
		} else {
			c.CloseNow()
		}
	}
	dcancel()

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
		conn:           conn,
		sessionID:      sessionID,
		out:            make(chan []byte, 512),
		pieceWake:      make(chan struct{}, 1),
		pieceDone:      make(chan struct{}),
		readDone:       make(chan struct{}),
		writeDone:      make(chan struct{}),
		preview:        conn != nil,
	}
	if conn != nil {
		go s.writeLoop()
		go s.readLoop()
	} else {
		close(s.readDone)
		close(s.writeDone)
	}
	go s.earlyPiecesLoop()
	return s, nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished || s.canceled {
		return nil
	}
	s.audio = append(s.audio, pcm...)
	select {
	case s.pieceWake <- struct{}{}:
	default:
	}
	if !s.preview {
		return nil
	}
	s.frameBuf = append(s.frameBuf, pcm...)
	for len(s.frameBuf) >= omniFrameBytes {
		frame := append([]byte(nil), s.frameBuf[:omniFrameBytes]...)
		s.frameBuf = s.frameBuf[omniFrameBytes:]
		if !s.enqueueFrameLocked(frame) {
			break
		}
	}
	return nil
}

func (s *omniStreamSession) enqueueFrameLocked(frame []byte) bool {
	if s.queued+len(frame) > omniMaxQueuedBytes {
		s.preview = false
		return false
	}
	raw, _ := json.Marshal(map[string]string{
		"type":  "input_audio_buffer.append",
		"audio": base64.StdEncoding.EncodeToString(frame),
	})
	select {
	case s.out <- raw:
		s.queued += len(frame)
		return true
	default:
		s.preview = false
		return false
	}
}

func (s *omniStreamSession) writeLoop() {
	defer close(s.writeDone)
	for {
		select {
		case raw, ok := <-s.out:
			if !ok {
				return
			}
			n := omniAppendAudioBytes(raw)
			if err := s.conn.Write(s.ctx, websocket.MessageText, raw); err != nil {
				s.mu.Lock()
				s.preview = false
				s.mu.Unlock()
				return
			}
			s.mu.Lock()
			s.queued -= n
			if s.queued < 0 {
				s.queued = 0
			}
			s.mu.Unlock()
		case <-s.ctx.Done():
			return
		}
	}
}

func omniAppendAudioBytes(msg []byte) int {
	var m struct {
		Audio string `json:"audio"`
	}
	if json.Unmarshal(msg, &m) != nil {
		return 0
	}
	pad := 0
	for i := len(m.Audio) - 1; i >= 0 && m.Audio[i] == '='; i-- {
		pad++
	}
	n := base64.StdEncoding.DecodedLen(len(m.Audio)) - pad
	if n < 0 {
		return 0
	}
	return n
}

func (s *omniStreamSession) readLoop() {
	defer close(s.readDone)
	for {
		ev, err := readOmniWSEvent(s.ctx, s.conn)
		if err != nil {
			s.mu.Lock()
			s.preview = false
			s.mu.Unlock()
			return
		}
		switch ev.Type {
		case "transcription.segment":
			s.mu.Lock()
			text, ok := s.asm.apply(ev.Index, ev.Segment, ev.Text, ev.Final)
			cb := s.onPartial
			finished := s.finished
			s.mu.Unlock()
			if ok && !finished && cb != nil {
				cb(domain.PartialTranscript{
					Text:     text,
					Final:    false,
					Language: s.langHint,
				})
			}
		case "error":
			s.mu.Lock()
			s.preview = false
			s.mu.Unlock()
			s.conn.CloseNow()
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
		s.mu.Unlock()

		totalSamples := (start + len(pending)) / 2
		pendingSamples := len(pending) / 2
		if totalSamples < afterSamples || pendingSamples < targetSamples || totalSamples-lookedSamples < omniSampleRate {
			continue
		}
		lookedSamples = totalSamples
		cutSamples, ok := omniFindPieceCut(pending, minSamples, maxSamples, pauseSamples, windowSamples)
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
		if s.sessionID != "" && s.preview {
			known.session = s.sessionID
			if start == 0 && s.langHint != "" {
				known.text = s.asm.text()
			} else if start == 0 {
				known.guessAutoLanguage = true
			}
		}
		leasePtr := &s.lease
		s.mu.Unlock()

		piecePCM := pending[:cutSamples*2]
		pieceEndSample := (start + len(piecePCM)) / 2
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

func omniFindPieceCut(pending []byte, lo, hi, pauseMin, window int) (int, bool) {
	total := len(pending) / 2
	to := min(total, hi)
	if to <= lo {
		return 0, false
	}
	step := omniSampleRate * omniPauseWindowMS / 1000
	if step <= 0 {
		step = 800
	}
	bestStart, bestLen := -1, 0
	runStart := -1
	for pos := lo; pos+step <= to; pos += step {
		if omniWindowRMS(pending, pos, step) < omniPauseThreshold {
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
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	s.finished = true
	// Flush any remaining sub-100ms frame to the preview socket before closing.
	if s.preview && len(s.frameBuf) > 0 {
		frame := append([]byte(nil), s.frameBuf...)
		s.frameBuf = nil
		s.enqueueFrameLocked(frame)
	}
	s.preview = false
	s.mu.Unlock()

	s.cancelPlanning()
	<-s.pieceDone
	defer s.cleanup()

	s.mu.Lock()
	done := s.pieceCommitted
	texts := slices.Clone(s.pieceTexts)
	lang := s.pieceLanguage
	tail := append([]byte(nil), s.audio[done-s.audioStart:]...)
	previewText := s.asm.text()
	sessionID := s.sessionID
	leasePtr := &s.lease
	s.mu.Unlock()

	tailText := ""
	tailLang := ""
	if len(tail) > 0 {
		var known omniPrior
		known.session = sessionID
		if done == 0 {
			if s.langHint != "" {
				known.text = previewText
			} else {
				known.guessAutoLanguage = true
			}
		}
		var err error
		tailText, tailLang, err = s.engine.transcribeFinal(ctx, leasePtr, s.spec, tail, s.langHint, s.bias, known)
		if err != nil {
			return domain.Transcription{}, err
		}
	}
	if lang == "" {
		lang = configValue(s.langHint, tailLang)
	}
	fullText := joinOmniParts(append(texts, tailText))
	return transcription(fullText, lang)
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
		if s.conn != nil {
			s.conn.CloseNow()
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
