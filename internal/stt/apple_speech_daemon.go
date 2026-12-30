package stt

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ybbapp/mypeless/internal/audio"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	defaultSpeechDaemonIdleTimeout = 5 * time.Minute
	defaultSpeechDaemonStopTimeout = 2 * time.Second
	defaultSpeechDaemonWarmTimeout = 15 * time.Second
	defaultSpeechDaemonReqTimeout  = 45 * time.Second
	defaultSpeechStreamFinishWait  = 15 * time.Second
)

type speechDaemonRequest struct {
	ID                int64    `json:"id,omitempty"`
	Cmd               string   `json:"cmd"`
	Path              string   `json:"path,omitempty"`
	PCM               string   `json:"pcm,omitempty"`
	SampleRate        float64  `json:"sampleRate,omitempty"`
	Channels          int      `json:"channels,omitempty"`
	Language          string   `json:"language,omitempty"`
	SessionID         string   `json:"sessionId,omitempty"`
	ContextualStrings []string `json:"contextualStrings,omitempty"`
	Install           *bool    `json:"install,omitempty"`
}

type speechDaemonResponse struct {
	ID          int64   `json:"id,omitempty"`
	OK          bool    `json:"ok"`
	Status      string  `json:"status"`
	Language    string  `json:"language,omitempty"`
	AssetStatus string  `json:"assetStatus,omitempty"`
	Text        string  `json:"text,omitempty"`
	SessionID   string  `json:"sessionId,omitempty"`
	SampleRate  float64 `json:"sampleRate,omitempty"`
	Channels    int     `json:"channels,omitempty"`
	LatencyMS   int64   `json:"latencyMs,omitempty"`
	Error       string  `json:"error,omitempty"`
}

type speechDaemonEvent struct {
	Event        string `json:"event"`
	SessionID    string `json:"sessionId"`
	Text         string `json:"text,omitempty"`
	Segment      string `json:"segment,omitempty"`
	Language     string `json:"language,omitempty"`
	Final        bool   `json:"final,omitempty"`
	RangeStartMS int64  `json:"rangeStartMs,omitempty"`
	RangeEndMS   int64  `json:"rangeEndMs,omitempty"`
	Error        string `json:"error,omitempty"`
}

type daemonTransportError struct {
	err error
}

func (e daemonTransportError) Error() string { return e.err.Error() }
func (e daemonTransportError) Unwrap() error { return e.err }

func isDaemonTransportError(err error) bool {
	var te daemonTransportError
	return errors.As(err, &te)
}

type speechDaemonClient struct {
	helperPathFn func() string
	helperArgs   []string
	idleTimeout  time.Duration
	stopTimeout  time.Duration

	mu           sync.Mutex
	proc         *speechDaemonProc
	activeRefs   int
	idleTimer    *time.Timer
	lastLanguage string
	closed       bool
	sessionSeq   atomic.Uint64
}

func newSpeechDaemonClient(helperPathFn func() string) *speechDaemonClient {
	return &speechDaemonClient{
		helperPathFn: helperPathFn,
		helperArgs:   []string{"--serve"},
		idleTimeout:  defaultSpeechDaemonIdleTimeout,
		stopTimeout:  defaultSpeechDaemonStopTimeout,
	}
}

func (c *speechDaemonClient) setLastLanguage(lang string) {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return
	}
	c.mu.Lock()
	c.lastLanguage = lang
	c.mu.Unlock()
}

func (c *speechDaemonClient) getLastLanguage() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastLanguage
}

func (c *speechDaemonClient) available() bool {
	return c != nil && c.helperPathFn != nil && c.helperPathFn() != ""
}

func (c *speechDaemonClient) acquireProc() (*speechDaemonProc, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("Apple Speech helper daemon is closed")
	}
	if c.idleTimer != nil {
		c.idleTimer.Stop()
		c.idleTimer = nil
	}
	if c.proc != nil && c.proc.isAlive() {
		p := c.proc
		c.activeRefs++
		c.mu.Unlock()
		return p, nil
	}
	path := ""
	if c.helperPathFn != nil {
		path = c.helperPathFn()
	}
	if path == "" {
		c.mu.Unlock()
		return nil, errors.New("Apple Speech helper binary is unavailable")
	}
	args := append([]string(nil), c.helperArgs...)
	p, err := startSpeechDaemonProc(path, args)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	c.proc = p
	c.activeRefs++
	c.mu.Unlock()
	return p, nil
}

func (c *speechDaemonClient) releaseRef(p *speechDaemonProc) {
	c.mu.Lock()
	if c.activeRefs > 0 {
		c.activeRefs--
	}
	if c.activeRefs == 0 && !c.closed && c.proc == p && c.idleTimeout > 0 {
		timeout := c.idleTimeout
		if c.idleTimer != nil {
			c.idleTimer.Stop()
		}
		target := p
		c.idleTimer = time.AfterFunc(timeout, func() {
			c.stopIfIdle(target)
		})
	}
	c.mu.Unlock()
}

func (c *speechDaemonClient) dropDeadProc(p *speechDaemonProc) {
	c.mu.Lock()
	if c.proc == p {
		c.proc = nil
	}
	c.mu.Unlock()
	if p != nil {
		p.stop(c.stopTimeout)
	}
}

func (c *speechDaemonClient) stopIfIdle(target *speechDaemonProc) {
	c.mu.Lock()
	if c.closed || c.activeRefs > 0 || c.proc != target {
		c.mu.Unlock()
		return
	}
	c.proc = nil
	c.idleTimer = nil
	c.mu.Unlock()
	target.stop(c.stopTimeout)
}

func (c *speechDaemonClient) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	c.closed = true
	if c.idleTimer != nil {
		c.idleTimer.Stop()
		c.idleTimer = nil
	}
	p := c.proc
	c.proc = nil
	c.mu.Unlock()
	if p != nil {
		p.stop(c.stopTimeout)
	}
	return nil
}

func (c *speechDaemonClient) callWithRetry(ctx context.Context, req speechDaemonRequest) (speechDaemonResponse, int, error) {
	var lastErr error
	for attempt := range 2 {
		if err := ctx.Err(); err != nil {
			return speechDaemonResponse{}, 0, err
		}
		p, err := c.acquireProc()
		if err != nil {
			return speechDaemonResponse{}, 0, err
		}
		pid := p.pid()
		resp, err := p.call(ctx, req)
		c.releaseRef(p)
		if err == nil {
			return resp, pid, nil
		}
		lastErr = err
		if !isDaemonTransportError(err) || attempt == 1 || ctx.Err() != nil {
			if isDaemonTransportError(err) {
				c.dropDeadProc(p)
			}
			return speechDaemonResponse{}, pid, err
		}
		c.dropDeadProc(p)
	}
	return speechDaemonResponse{}, 0, lastErr
}

func (c *speechDaemonClient) Warm(ctx context.Context, language string) (speechDaemonResponse, error) {
	if c == nil {
		return speechDaemonResponse{}, errors.New("Apple Speech helper daemon is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, defaultSpeechDaemonWarmTimeout)
	defer cancel()
	lang := strings.TrimSpace(language)
	if lang == "" {
		lang = c.getLastLanguage()
	} else {
		c.setLastLanguage(lang)
	}
	resp, _, err := c.callWithRetry(ctx, speechDaemonRequest{
		Cmd:      "warmup",
		Language: lang,
	})
	if err != nil {
		return resp, err
	}
	if !resp.OK {
		return resp, fmt.Errorf("Apple Speech helper warmup failed: %s", daemonErrorText(resp))
	}
	return resp, nil
}

func (c *speechDaemonClient) TranscribePCM(ctx context.Context, pcm []byte, sampleRate, channels int, language string, contextualStrings []string) (speechDaemonResponse, int, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultSpeechDaemonReqTimeout)
	defer cancel()
	c.setLastLanguage(language)
	req := speechDaemonRequest{
		Cmd:               "transcribe_pcm",
		PCM:               base64.StdEncoding.EncodeToString(pcm),
		SampleRate:        float64(sampleRate),
		Channels:          channels,
		Language:          language,
		ContextualStrings: limitSpeechContextualStrings(contextualStrings),
	}
	return c.callWithRetry(ctx, req)
}

func (c *speechDaemonClient) TranscribeFile(ctx context.Context, path string, language string, contextualStrings []string) (speechDaemonResponse, int, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultSpeechDaemonReqTimeout)
	defer cancel()
	c.setLastLanguage(language)
	req := speechDaemonRequest{
		Cmd:               "transcribe_file",
		Path:              path,
		Language:          language,
		ContextualStrings: limitSpeechContextualStrings(contextualStrings),
	}
	return c.callWithRetry(ctx, req)
}

func (c *speechDaemonClient) StartStream(ctx context.Context, opts domain.TranscribeOptions, onPartial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lang := appleRecognitionLocale(opts.Config)
	c.setLastLanguage(lang)
	sessionID := fmt.Sprintf("s-%d", c.sessionSeq.Add(1))

	var p *speechDaemonProc
	var startResp speechDaemonResponse
	var err error
	for attempt := range 2 {
		p, err = c.acquireProc()
		if err != nil {
			return nil, err
		}
		startCtx, cancel := context.WithTimeout(ctx, defaultSpeechDaemonWarmTimeout)
		startResp, err = p.call(startCtx, speechDaemonRequest{
			Cmd:               "stream_start",
			SessionID:         sessionID,
			Language:          lang,
			SampleRate:        wavRate,
			Channels:          1,
			ContextualStrings: limitSpeechContextualStrings(opts.ContextualStrings),
		})
		cancel()
		if err == nil {
			break
		}
		c.releaseRef(p)
		if !isDaemonTransportError(err) || attempt == 1 || ctx.Err() != nil {
			if isDaemonTransportError(err) {
				c.dropDeadProc(p)
			}
			return nil, err
		}
		c.dropDeadProc(p)
	}
	if !startResp.OK {
		c.releaseRef(p)
		return nil, fmt.Errorf("Apple Speech helper stream_start failed: %s", daemonErrorText(startResp))
	}

	stream := newSpeechDaemonStream(c, p, sessionID, lang, startResp.Language, opts, ctx, onPartial)
	p.registerStream(sessionID, stream)
	return stream, nil
}

func limitSpeechContextualStrings(words []string) []string {
	if len(words) == 0 {
		return nil
	}
	if len(words) > 100 {
		words = words[:100]
	}
	return append([]string(nil), words...)
}

func daemonErrorText(resp speechDaemonResponse) string {
	if strings.TrimSpace(resp.Error) != "" {
		return strings.TrimSpace(resp.Error)
	}
	if strings.TrimSpace(resp.Status) != "" {
		return strings.TrimSpace(resp.Status)
	}
	return "unknown error"
}

// MARK: - Subprocess Transport

type speechDaemonProc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	done  chan struct{}

	writeMu sync.Mutex

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan speechDaemonResponse
	streams map[string]*speechDaemonStream
	dead    bool
	deadErr error
	stopOnce sync.Once
}

func startSpeechDaemonProc(binary string, args []string) (*speechDaemonProc, error) {
	cmd := exec.Command(binary, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("Apple Speech helper stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("Apple Speech helper stdout pipe: %w", err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("Apple Speech helper start: %w", err)
	}
	p := &speechDaemonProc{
		cmd:     cmd,
		stdin:   stdin,
		done:    make(chan struct{}),
		pending: make(map[int64]chan speechDaemonResponse),
		streams: make(map[string]*speechDaemonStream),
	}
	go func() {
		waitErr := cmd.Wait()
		if waitErr == nil {
			waitErr = io.EOF
		}
		p.markDead(daemonTransportError{err: fmt.Errorf("Apple Speech helper exited: %w", waitErr)})
		close(p.done)
	}()
	go p.readLoop(stdout)
	return p, nil
}

func (p *speechDaemonProc) pid() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *speechDaemonProc) isAlive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.dead
}

func (p *speechDaemonProc) markDead(err error) {
	p.mu.Lock()
	if p.dead {
		p.mu.Unlock()
		return
	}
	p.dead = true
	p.deadErr = err
	pending := p.pending
	p.pending = nil
	streams := p.streams
	p.streams = nil
	p.mu.Unlock()

	for _, ch := range pending {
		close(ch)
	}
	for _, stream := range streams {
		stream.onTransportError(err)
	}
}

func (p *speechDaemonProc) registerStream(sessionID string, stream *speechDaemonStream) {
	p.mu.Lock()
	if p.dead {
		err := p.deadErr
		p.mu.Unlock()
		stream.onTransportError(err)
		return
	}
	p.streams[sessionID] = stream
	p.mu.Unlock()
}

func (p *speechDaemonProc) unregisterStream(sessionID string) {
	p.mu.Lock()
	if p.streams != nil {
		delete(p.streams, sessionID)
	}
	p.mu.Unlock()
}

func (p *speechDaemonProc) readLoop(stdout io.Reader) {
	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			p.handleLine(line)
		}
		if err != nil {
			p.markDead(daemonTransportError{err: fmt.Errorf("Apple Speech helper read: %w", err)})
			return
		}
	}
}

func (p *speechDaemonProc) handleLine(line []byte) {
	var envelope struct {
		ID    int64  `json:"id"`
		Event string `json:"event"`
	}
	if err := json.Unmarshal(line, &envelope); err != nil {
		return
	}
	if envelope.Event != "" {
		var ev speechDaemonEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return
		}
		p.mu.Lock()
		stream := p.streams[ev.SessionID]
		p.mu.Unlock()
		if stream != nil {
			stream.onEvent(ev)
		}
		return
	}
	if envelope.ID <= 0 {
		return
	}
	var resp speechDaemonResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return
	}
	p.mu.Lock()
	ch := p.pending[envelope.ID]
	delete(p.pending, envelope.ID)
	p.mu.Unlock()
	if ch != nil {
		ch <- resp
		close(ch)
	}
}

func (p *speechDaemonProc) call(ctx context.Context, req speechDaemonRequest) (speechDaemonResponse, error) {
	if err := ctx.Err(); err != nil {
		return speechDaemonResponse{}, err
	}
	p.mu.Lock()
	if p.dead {
		err := p.deadErr
		p.mu.Unlock()
		if err == nil {
			err = daemonTransportError{err: io.EOF}
		}
		return speechDaemonResponse{}, err
	}
	p.nextID++
	id := p.nextID
	req.ID = id
	ch := make(chan speechDaemonResponse, 1)
	p.pending[id] = ch
	p.mu.Unlock()

	payload, err := json.Marshal(req)
	if err != nil {
		p.mu.Lock()
		if p.pending != nil {
			delete(p.pending, id)
		}
		p.mu.Unlock()
		return speechDaemonResponse{}, err
	}
	payload = append(payload, '\n')

	p.writeMu.Lock()
	_, writeErr := p.stdin.Write(payload)
	p.writeMu.Unlock()
	if writeErr != nil {
		p.mu.Lock()
		if p.pending != nil {
			delete(p.pending, id)
		}
		p.mu.Unlock()
		wrapped := daemonTransportError{err: fmt.Errorf("Apple Speech helper write: %w", writeErr)}
		p.markDead(wrapped)
		return speechDaemonResponse{}, wrapped
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			p.mu.Lock()
			deadErr := p.deadErr
			p.mu.Unlock()
			if deadErr == nil {
				deadErr = daemonTransportError{err: io.EOF}
			}
			return speechDaemonResponse{}, deadErr
		}
		return resp, nil
	case <-ctx.Done():
		p.mu.Lock()
		if p.pending != nil {
			delete(p.pending, id)
		}
		p.mu.Unlock()
		return speechDaemonResponse{}, ctx.Err()
	}
}

func (p *speechDaemonProc) stop(grace time.Duration) {
	p.stopOnce.Do(func() {
		p.writeMu.Lock()
		_ = p.stdin.Close()
		p.writeMu.Unlock()

		if grace <= 0 {
			grace = defaultSpeechDaemonStopTimeout
		}
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-p.done:
			return
		case <-timer.C:
			if p.cmd.Process != nil {
				_ = p.cmd.Process.Kill()
			}
			<-p.done
		}
	})
}

// MARK: - Streaming Session

type speechDaemonStream struct {
	client    *speechDaemonClient
	proc      *speechDaemonProc
	sessionID string
	opts      domain.TranscribeOptions
	ctx       context.Context
	startedAt time.Time

	dspMu   sync.Mutex
	dsp     *audio.DSPProcessor
	dspRate int

	stateMu        sync.Mutex
	language       string
	lastText       string
	lastChanged    time.Time
	firstAudioAt   time.Time
	firstPartialMS int64
	sampleRate     int
	totalSamples   int64
	closed         bool
	transportErr   error

	partials    chan domain.PartialTranscript
	partialDone chan struct{}
	stopDone    chan struct{}
	releaseOnce sync.Once
	cancelOnce  sync.Once
}

func newSpeechDaemonStream(
	client *speechDaemonClient,
	proc *speechDaemonProc,
	sessionID string,
	reqLang string,
	resolvedLang string,
	opts domain.TranscribeOptions,
	ctx context.Context,
	onPartial func(domain.PartialTranscript),
) *speechDaemonStream {
	lang := strings.ReplaceAll(resolvedLang, "_", "-")
	if lang == "" {
		lang = strings.ReplaceAll(reqLang, "_", "-")
	}
	s := &speechDaemonStream{
		client:    client,
		proc:      proc,
		sessionID: sessionID,
		opts:      opts,
		ctx:       ctx,
		startedAt: time.Now(),
		language:  lang,
		stopDone:  make(chan struct{}),
	}
	if onPartial != nil {
		s.partials = make(chan domain.PartialTranscript, 16)
		s.partialDone = make(chan struct{})
		go s.deliverPartials(onPartial)
	}
	return s
}

func (s *speechDaemonStream) deliverPartials(onPartial func(domain.PartialTranscript)) {
	defer close(s.partialDone)
	for {
		select {
		case <-s.stopDone:
			return
		case partial, ok := <-s.partials:
			if !ok {
				return
			}
			select {
			case <-s.stopDone:
				return
			default:
				onPartial(partial)
			}
		}
	}
}

func (s *speechDaemonStream) stopPartials() {
	s.stateMu.Lock()
	if !s.closed {
		s.closed = true
		close(s.stopDone)
	}
	s.stateMu.Unlock()
	if s.partialDone != nil {
		<-s.partialDone
	}
}

func (s *speechDaemonStream) release() {
	s.releaseOnce.Do(func() {
		s.proc.unregisterStream(s.sessionID)
		s.client.releaseRef(s.proc)
	})
}

func (s *speechDaemonStream) onTransportError(err error) {
	s.stateMu.Lock()
	if s.transportErr == nil {
		s.transportErr = err
	}
	s.stateMu.Unlock()
}

func (s *speechDaemonStream) onEvent(ev speechDaemonEvent) {
	if ev.Event != "partial" && ev.Event != "final_segment" {
		return
	}
	text := strings.TrimSpace(ev.Text)
	lang := strings.ReplaceAll(ev.Language, "_", "-")

	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return
	}
	if lang != "" {
		s.language = lang
	} else {
		lang = s.language
	}
	if text == "" || text == s.lastText {
		s.stateMu.Unlock()
		return
	}
	now := time.Now()
	s.lastText = text
	ref := s.firstAudioAt
	if ref.IsZero() {
		ref = s.startedAt
	}
	if s.firstPartialMS == 0 && !ref.IsZero() {
		s.firstPartialMS = max(1, now.Sub(ref).Milliseconds())
	}
	stepRef := s.lastChanged
	if stepRef.IsZero() {
		stepRef = ref
	}
	stepMS := int64(0)
	if !stepRef.IsZero() {
		stepMS = max(1, now.Sub(stepRef).Milliseconds())
	}
	var audioDur time.Duration
	if s.sampleRate > 0 && s.totalSamples > 0 {
		audioDur = time.Duration(s.totalSamples) * time.Second / time.Duration(s.sampleRate)
	}
	firstMS := s.firstPartialMS
	s.lastChanged = now
	partials := s.partials
	s.stateMu.Unlock()

	if s.ctx != nil {
		domain.EmitSTTMetrics(s.ctx, domain.STTMetrics{
			Engine:          "Apple Speech",
			Backend:         "On-Device",
			Model:           "SpeechAnalyzer",
			ComputeHost:     "local",
			AudioDurationMS: audioDur.Milliseconds(),
			FirstMS:         firstMS,
			LatencyMS:       stepMS,
			RTF:             computeRTF(time.Duration(stepMS)*time.Millisecond, audioDur),
			Partial:         true,
		})
	}
	if partials != nil {
		p := domain.PartialTranscript{
			Text:     text,
			Final:    ev.Final,
			Language: lang,
		}
		select {
		case partials <- p:
		default:
			select {
			case <-partials:
			default:
			}
			select {
			case partials <- p:
			default:
			}
		}
	}
}

func (s *speechDaemonStream) PushAudio(chunk domain.AudioChunk) error {
	if len(chunk.Samples) == 0 {
		return nil
	}
	channels := chunk.Format.Channels
	rate := chunk.Format.SampleRate
	if channels < 1 || rate < 1 || len(chunk.Samples)%channels != 0 {
		return fmt.Errorf("%w: malformed Apple Speech PCM chunk", domain.ErrInvalidConfig)
	}
	s.stateMu.Lock()
	closed := s.closed
	tErr := s.transportErr
	s.stateMu.Unlock()
	if closed {
		return errors.New("Apple Speech: stream no longer accepts audio")
	}
	if tErr != nil {
		return tErr
	}

	samples := chunk.Samples
	if channels == 1 {
		s.dspMu.Lock()
		if s.dsp == nil || s.dspRate != rate {
			s.dsp = audio.NewDSPProcessor(rate, audio.DefaultDSPParams())
			s.dspRate = rate
		}
		samples = s.dsp.ProcessFloat32(samples)
		s.dspMu.Unlock()
	}

	pcm := encodeFloat32ToPCM16LE(samples)
	s.stateMu.Lock()
	if s.firstAudioAt.IsZero() {
		s.firstAudioAt = time.Now()
	}
	s.sampleRate = rate
	s.totalSamples += int64(len(samples) / channels)
	s.stateMu.Unlock()

	callCtx := s.ctx
	if callCtx == nil {
		callCtx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(callCtx, 10*time.Second)
	defer cancel()

	resp, err := s.proc.call(callCtx, speechDaemonRequest{
		Cmd:        "stream_audio",
		SessionID:  s.sessionID,
		PCM:        base64.StdEncoding.EncodeToString(pcm),
		SampleRate: float64(rate),
		Channels:   channels,
	})
	if err != nil {
		if isDaemonTransportError(err) {
			s.onTransportError(err)
			s.client.dropDeadProc(s.proc)
		}
		return err
	}
	if !resp.OK {
		return fmt.Errorf("Apple Speech helper stream_audio failed: %s", daemonErrorText(resp))
	}
	return nil
}

func (s *speechDaemonStream) Finish(ctx context.Context) (domain.Transcription, error) {
	defer s.release()
	finishCtx, cancel := context.WithTimeout(ctx, defaultSpeechStreamFinishWait)
	defer cancel()
	if err := finishCtx.Err(); err != nil {
		_ = s.Cancel()
		return domain.Transcription{}, err
	}
	endedAt := time.Now()
	resp, err := s.proc.call(finishCtx, speechDaemonRequest{
		Cmd:       "stream_finish",
		SessionID: s.sessionID,
	})
	if err != nil {
		if isDaemonTransportError(err) {
			s.client.dropDeadProc(s.proc)
			s.stopPartials()
			return domain.Transcription{}, err
		}
		_ = s.Cancel()
		return domain.Transcription{}, err
	}
	s.stopPartials()
	if !resp.OK {
		return domain.Transcription{}, fmt.Errorf("Apple Speech helper stream_finish failed: %s", daemonErrorText(resp))
	}
	s.stateMu.Lock()
	fallbackText := s.lastText
	lang := s.language
	firstMS := s.firstPartialMS
	rate := s.sampleRate
	samples := s.totalSamples
	s.stateMu.Unlock()

	if respLang := strings.ReplaceAll(resp.Language, "_", "-"); respLang != "" {
		lang = respLang
	}
	text := strings.TrimSpace(resp.Text)
	if text == "" {
		text = strings.TrimSpace(fallbackText)
	}
	if text == "" {
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	var audioDur time.Duration
	if rate > 0 && samples > 0 {
		audioDur = time.Duration(samples) * time.Second / time.Duration(rate)
	}
	took := time.Since(endedAt)
	memMB, memPeakMB := SampleProcessMemoryMB(s.proc.pid())
	domain.EmitSTTMetrics(ctx, domain.STTMetrics{
		Engine:          "Apple Speech",
		Backend:         "On-Device",
		Model:           "SpeechAnalyzer",
		ComputeHost:     "local",
		AudioDurationMS: audioDur.Milliseconds(),
		FirstMS:         firstMS,
		LatencyMS:       max(1, took.Milliseconds()),
		RTF:             computeRTF(took, audioDur),
		MemMB:           memMB,
		MemPeakMB:       memPeakMB,
	})
	return domain.Transcription{Text: text, Language: lang}, nil
}

func (s *speechDaemonStream) Cancel() error {
	s.cancelOnce.Do(func() {
		s.stopPartials()
		if s.proc.isAlive() {
			cancelCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = s.proc.call(cancelCtx, speechDaemonRequest{
				Cmd:       "stream_cancel",
				SessionID: s.sessionID,
			})
			cancel()
		}
		s.release()
	})
	return nil
}

func encodeFloat32ToPCM16LE(samples []float32) []byte {
	out := make([]byte, len(samples)*2)
	for i, value := range samples {
		sample := max(-1.0, min(1.0, float64(value)))
		scale := 32767.0
		if sample < 0 {
			scale = 32768
		}
		pcm := int16(math.Round(sample * scale))
		binary.LittleEndian.PutUint16(out[i*2:], uint16(pcm))
	}
	return out
}
