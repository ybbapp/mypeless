package stt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

// omniLoopbackClient is dedicated to local loopback requests: never routed
// through a proxy, with no global timeout (contexts and the stall watchdog bound requests).
var omniLoopbackClient = &http.Client{
	Transport: &http.Transport{
		Proxy:               nil,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	},
}

// Omni implements domain.STTEngine and domain.StreamingSTTEngine against a
// managed local sglang-omni qwen3_asr_server process.
type Omni struct {
	manager        *OmniManager
	installer      *OmniInstaller
	client         *http.Client
	endpointFn     func(ctx context.Context, modelID string) (*omniLease, error) // optional override for tests
	stallLimit     time.Duration
	earlyAfter     time.Duration
	pieceMin       time.Duration
	pieceTarget    time.Duration
	pieceMax       time.Duration
	pauseMin       time.Duration
	maxQueuedBytes int
	rolloverBytes  int
	reconnectInit  time.Duration
	reconnectMax   time.Duration
}

var (
	_ domain.STTEngine          = (*Omni)(nil)
	_ domain.StreamingSTTEngine = (*Omni)(nil)
)

// NewOmni creates a local sglang-omni speech engine.
func NewOmni(secrets domain.SecretStore, opts ...Option) *Omni {
	return newOmni(secrets, resolveOptions(opts))
}

func newOmni(_ domain.SecretStore, opts options) *Omni {
	mgr := opts.omniManager
	inst := opts.omniInstaller
	if inst == nil && mgr != nil {
		inst = mgr.Installer()
	}
	return &Omni{
		manager:     mgr,
		installer:   inst,
		client:      omniLoopbackClient,
		earlyAfter:  omniEarlyPiecesAfter,
		pieceMin:    omniEarlyPieceMin,
		pieceTarget: omniEarlyPieceTarget,
		pieceMax:    omniEarlyPieceMax,
		pauseMin:    omniEarlyPauseMin,
	}
}

func (*Omni) ID() domain.STTProvider       { return domain.STTSGLangOmni }
func (*Omni) Name() string                 { return "sglang-omni (Local)" }
func (*Omni) RequiresAPIKey() bool         { return false }
func (*Omni) SupportedLanguages() []string { return slices.Clone(qwenOmniLanguages) }

func (e *Omni) stallTimeout() time.Duration {
	if e.stallLimit > 0 {
		return e.stallLimit
	}
	if e.manager != nil {
		return e.manager.StallTimeout()
	}
	return DefaultOmniStallTimeout
}

func (e *Omni) wsMaxQueuedBytes() int {
	if e.maxQueuedBytes > 0 {
		return e.maxQueuedBytes
	}
	return omniMaxQueuedBytes
}

func (e *Omni) wsRolloverBytes() int {
	if e.rolloverBytes > 0 {
		return e.rolloverBytes
	}
	return omniWSRolloverBytes
}

func (e *Omni) wsReconnectInit() time.Duration {
	if e.reconnectInit > 0 {
		return e.reconnectInit
	}
	return omniWSReconnectInitial
}

func (e *Omni) wsReconnectMax() time.Duration {
	if e.reconnectMax > 0 {
		return e.reconnectMax
	}
	return omniWSReconnectMax
}

func (e *Omni) resolveModelSpec(cfg domain.STTConfig) OmniModelSpec {
	id := strings.TrimSpace(cfg.Model)
	if id == "" && e.installer != nil {
		id = e.installer.RecommendedModel()
	}
	if spec, ok := LookupOmniModel(id); ok {
		return spec
	}
	spec, _ := LookupOmniModel(omniDefaultModelID)
	return spec
}

// Warm starts the recommended (or configured) model in the background.
func (e *Omni) Warm(ctx context.Context) {
	if e.manager == nil {
		return
	}
	modelID := ""
	if e.installer != nil {
		modelID = e.installer.Config().SelectedModel
		if modelID == "" {
			modelID = e.installer.RecommendedModel()
		}
	}
	e.manager.Warm(ctx, modelID)
}

// WarmModel starts a specific model in the background.
func (e *Omni) WarmModel(ctx context.Context, modelID string) {
	if e.manager == nil {
		return
	}
	e.manager.Warm(ctx, modelID)
}

func (e *Omni) acquireLease(ctx context.Context, modelID string) (*omniLease, error) {
	if e.endpointFn != nil {
		return e.endpointFn(ctx, modelID)
	}
	if e.manager == nil {
		return nil, ErrOmniNotInstalled
	}
	return e.manager.acquire(ctx, modelID, false)
}

// Transcribe sends audio through the managed qwen3_asr_server SSE endpoint,
// cutting audio longer than 60s at quiet boundaries and trimming echoed terms.
func (e *Omni) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transcription{}, err
	}
	wav, err := EncodeWAV(audio)
	if err != nil {
		return domain.Transcription{}, err
	}
	if len(wav) <= wavHeaderSize {
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	pcm := wav[wavHeaderSize:]
	spec := e.resolveModelSpec(opts.Config)
	lease, err := e.acquireLease(ctx, spec.ID)
	if err != nil {
		return domain.Transcription{}, err
	}
	defer lease.Release()

	langHint := omniLanguageHint(cloudLanguage(opts.Config))
	bias := spec.buildContextBias(opts.ContextualStrings)
	text, detected, err := e.transcribeFinal(ctx, &lease, spec, pcm, langHint, bias, omniPrior{})
	if err != nil {
		return domain.Transcription{}, err
	}
	return transcription(text, configValue(detected, langHint))
}

// TestConnection verifies /health returns 200 and executes a 1s silence probe
// (accepting ErrNoSpeech).
func (e *Omni) TestConnection(ctx context.Context, config domain.STTConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	spec := e.resolveModelSpec(config)
	lease, err := e.acquireLease(ctx, spec.ID)
	if err != nil {
		return err
	}
	defer lease.Release()

	ep := lease.Endpoint()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.BaseURL()+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("sglang-omni: health check failed: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sglang-omni: health check returned HTTP %d", resp.StatusCode)
	}
	silence := make([]byte, omniSampleRate*2)
	_, _, err = e.transcribeFinal(ctx, &lease, spec, silence, "", omniContextBias{}, omniPrior{})
	if errors.Is(err, domain.ErrNoSpeech) {
		return nil
	}
	return err
}

type omniPrior struct {
	text              string
	session           string
	guessAutoLanguage bool
}

type omniFinalRequest struct {
	pcm       []byte // PCM16 mono 16 kHz
	language  string
	context   string
	maxTokens int
	layout    string
	known     omniPrior
	pieceEnd  int
}

type omniFinalResult struct {
	text     string
	tokens   int
	language string
	length   bool
}

func (e *Omni) transcribeFinal(ctx context.Context, leasePtr **omniLease, spec OmniModelSpec, pcm []byte, langHint string, bias omniContextBias, known omniPrior) (string, string, error) {
	budget := omniTokenBudget(omniPCMDuration(pcm))
	chunks := splitOmniChunks(pcm)
	if len(chunks) > 1 {
		known.text = ""
		known.session = ""
		known.guessAutoLanguage = false
	}
	parts := make([]string, 0, len(chunks))
	firstDetected := ""
	for _, c := range chunks {
		if budget <= 0 {
			break
		}
		startKnown := known
		known = omniPrior{}
		req := omniFinalRequest{
			pcm:       c.pcm,
			language:  langHint,
			context:   bias.context,
			maxTokens: budget,
			layout:    omniAudioLayout,
			known:     startKnown,
		}
		res, err := e.doFinalWithRetry(ctx, leasePtr, spec.ID, req)
		if err != nil {
			return "", "", err
		}
		text := trimOmniEcho(ctx, res.text, res.length, bias.terms, func(rctx context.Context) (string, error) {
			plainReq := req
			plainReq.context = ""
			plainReq.known.guessAutoLanguage = false
			plainRes, rerr := e.doFinalWithRetry(rctx, leasePtr, spec.ID, plainReq)
			if rerr != nil {
				return "", rerr
			}
			return plainRes.text, nil
		})
		budget -= res.tokens
		if firstDetected == "" && res.language != "" {
			firstDetected = res.language
		}
		parts = append(parts, text)
	}
	return joinOmniParts(parts), configValue(langHint, firstDetected), nil
}

func (e *Omni) doFinalWithRetry(ctx context.Context, leasePtr **omniLease, modelID string, req omniFinalRequest) (omniFinalResult, error) {
	lease := *leasePtr
	res, sent, err := e.doFinalSSE(ctx, lease.Endpoint(), req)
	if err != nil &&
		ctx.Err() == nil &&
		!errors.Is(err, context.DeadlineExceeded) &&
		!sent &&
		isDialConnRefused(err) {
		freshLease, recErr := e.acquireLease(ctx, modelID)
		if recErr != nil {
			return omniFinalResult{}, recErr
		}
		lease.Release()
		*leasePtr = freshLease
		res, _, err = e.doFinalSSE(ctx, freshLease.Endpoint(), req)
	}
	return res, err
}

func (e *Omni) doFinalSSE(ctx context.Context, ep OmniEndpoint, r omniFinalRequest) (omniFinalResult, bool, error) {
	started := time.Now()
	modelName := configValue(ep.Model, ep.ModelID)
	body, ctype := buildOmniMultipart(r, modelName)
	biasLines := 0
	if r.context != "" {
		biasLines = strings.Count(r.context, "\n") + 1
	}
	guessAuto := r.known.session != "" && r.known.guessAutoLanguage && r.language == "" && r.known.text == ""
	audioSec := omniPCMDuration(r.pcm).Seconds()

	logFinal := func(status int, res omniFinalResult, err error) {
		took := time.Since(started)
		if err != nil {
			log.Printf("sglang-omni final failed: model=%s audio_sec=%.2f lang=%q bias_terms=%d session_reuse=%v piece_end=%d guess_auto_lang=%v has_guessed_text=%v status=%d took=%s err=%v",
				modelName, audioSec, r.language, biasLines, r.known.session != "", r.pieceEnd, guessAuto, r.known.text != "", status, took.Round(time.Millisecond), err)
			return
		}
		if r.known.session != "" || r.pieceEnd > 0 {
			log.Printf("sglang-omni final ok: model=%s audio_sec=%.2f lang=%q detected=%q bias_terms=%d session_reuse=%v piece_end=%d guess_auto_lang=%v has_guessed_text=%v tokens=%d cutoff=%v took=%s",
				modelName, audioSec, r.language, res.language, biasLines, r.known.session != "", r.pieceEnd, guessAuto, r.known.text != "", res.tokens, res.length, took.Round(time.Millisecond))
		}
		audioDur := omniPCMDuration(r.pcm)
		memMB, memPeakMB := SampleProcessMemoryMB(ep.PID)
		domain.EmitSTTMetrics(ctx, domain.STTMetrics{
			Engine:          "sglang-omni",
			Backend:         "MLX",
			Model:           configValue(ep.ModelID, modelName),
			ComputeHost:     "local",
			AudioDurationMS: audioDur.Milliseconds(),
			LatencyMS:       took.Milliseconds(),
			RTF:             computeRTF(took, audioDur),
			MemMB:           memMB,
			MemPeakMB:       memPeakMB,
		})
	}

	stall := e.stallTimeout()
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var sent atomic.Bool
	traceCtx := httptrace.WithClientTrace(reqCtx, &httptrace.ClientTrace{
		GotConn:      func(httptrace.GotConnInfo) { sent.Store(true) },
		WroteHeaders: func() { sent.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { sent.Store(true) },
	})
	httpReq, err := http.NewRequestWithContext(traceCtx, http.MethodPost, ep.BaseURL()+"/v1/audio/transcriptions", body)
	if err != nil {
		logFinal(0, omniFinalResult{}, err)
		return omniFinalResult{}, false, err
	}
	httpReq.Header.Set("Content-Type", ctype)

	var stalled atomic.Bool
	watch := time.AfterFunc(stall, func() {
		stalled.Store(true)
		cancel()
	})
	defer watch.Stop()

	resp, err := e.client.Do(httpReq)
	if err != nil {
		if stalled.Load() {
			e.killStalled(ep.PID, "http_headers_stall")
			err = errors.New("sglang-omni: server stalled waiting for response headers")
		}
		logFinal(0, omniFinalResult{}, err)
		return omniFinalResult{}, sent.Load(), err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if detail := extractOmniErrorDetail(raw); detail != "" {
			err = fmt.Errorf("sglang-omni: HTTP %d: %s", resp.StatusCode, detail)
		} else {
			err = &speechHTTPError{provider: e.Name(), status: resp.StatusCode}
		}
		logFinal(resp.StatusCode, omniFinalResult{}, err)
		return omniFinalResult{}, true, err
	}

	rd := bufio.NewReaderSize(resp.Body, 64<<10)
	var done *omniFinalResult
	for {
		watch.Reset(stall)
		line, err := rd.ReadString('\n')
		if err != nil {
			if stalled.Load() {
				e.killStalled(ep.PID, "sse_stream_stall")
				err = errors.New("sglang-omni: server stalled during transcription stream")
				logFinal(resp.StatusCode, omniFinalResult{}, err)
				return omniFinalResult{}, true, err
			}
			if done != nil && errors.Is(err, io.EOF) {
				logFinal(resp.StatusCode, *done, nil)
				return *done, true, nil
			}
			if errors.Is(err, io.EOF) {
				err = errors.New("sglang-omni: transcription stream ended before result")
			}
			logFinal(resp.StatusCode, omniFinalResult{}, err)
			return omniFinalResult{}, true, err
		}
		payload, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "data:")
		if !ok {
			continue // heartbeat ":" or blank line
		}
		payload = strings.TrimSpace(payload)
		if payload == "[DONE]" {
			if done == nil {
				err = errors.New("sglang-omni: transcription stream ended before result")
				logFinal(resp.StatusCode, omniFinalResult{}, err)
				return omniFinalResult{}, true, err
			}
			logFinal(resp.StatusCode, *done, nil)
			return *done, true, nil
		}
		evRes, err := parseOmniSSEEvent(payload)
		if err != nil {
			logFinal(resp.StatusCode, omniFinalResult{}, err)
			return omniFinalResult{}, true, err
		}
		if evRes != nil {
			done = evRes
		}
	}
}

func (e *Omni) killStalled(pid int, reason string) {
	if pid > 0 {
		defaultProcMemSampler.Reset(pid)
	}
	if e.manager != nil && pid > 0 {
		go func() { _ = e.manager.KillAndReset(pid, reason) }()
	}
}

func buildOmniMultipart(r omniFinalRequest, model string) (*bytes.Buffer, string) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	field := func(k, v string) { _ = w.WriteField(k, v) }
	if model != "" {
		field("model", model)
	}
	field("stream", "true")
	field("response_format", "json")
	if r.language != "" {
		field("language", r.language)
	}
	if r.context != "" {
		field("prompt", r.context)
	}
	if r.maxTokens > 0 {
		field("max_new_tokens", strconv.Itoa(r.maxTokens))
	}
	field("stop_at_end_of_text", "true")
	field("stop_on_token_loop", "true")
	field("include_generation_metadata", "true")
	if r.layout != "" {
		field("audio_layout", r.layout)
	}
	if r.known.text != "" {
		field("guessed_text", r.known.text)
	}
	if r.known.session != "" {
		field("realtime_session", r.known.session)
		if r.pieceEnd > 0 {
			field("realtime_piece_end", strconv.Itoa(r.pieceEnd))
		}
		if r.known.guessAutoLanguage && r.language == "" && r.known.text == "" {
			field("guess_auto_language", "true")
		}
	}
	fw, _ := w.CreateFormFile("file", "audio.wav")
	_, _ = fw.Write(omniWrapWAV(r.pcm))
	_ = w.Close()
	return &b, w.FormDataContentType()
}

func omniWrapWAV(pcm []byte) []byte {
	wav := newWAV(len(pcm) / 2)
	copy(wav[wavHeaderSize:], pcm)
	return wav
}

func parseOmniSSEEvent(payload string) (*omniFinalResult, error) {
	var ev struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Metadata *struct {
			Tokens   *int    `json:"generated_token_count"`
			Language *string `json:"language"`
			Finish   string  `json:"finish_reason"`
		} `json:"generation_metadata"`
		Error *struct {
			Type string `json:"type"`
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(payload), &ev); err != nil || ev.Type == "" {
		return nil, errors.New("sglang-omni: unreadable transcription event")
	}
	switch ev.Type {
	case "transcript.text.done":
		r := &omniFinalResult{text: ev.Text}
		if m := ev.Metadata; m != nil {
			if m.Tokens != nil {
				r.tokens = *m.Tokens
			}
			r.length = m.Finish == "length"
			if m.Language != nil {
				r.language = *m.Language
			}
		}
		return r, nil
	case "error":
		code := "error"
		if ev.Error != nil && ev.Error.Code != "" {
			code = ev.Error.Code
		}
		return nil, fmt.Errorf("sglang-omni: transcription failed (%s)", code)
	}
	return nil, nil
}

type omniAudioChunk struct {
	pcm    []byte
	offset time.Duration
}

func omniPCMDuration(pcm []byte) time.Duration {
	return time.Duration(len(pcm)/2) * time.Second / omniSampleRate
}

func splitOmniChunks(pcm []byte) []omniAudioChunk {
	total := len(pcm) / 2
	minSamples := int(omniMinChunkSeconds * omniSampleRate)
	padded := func(from, to int) []byte {
		b := pcm[from*2 : to*2]
		if to-from < minSamples {
			out := make([]byte, minSamples*2)
			copy(out, b)
			return out
		}
		return b
	}
	at := func(s int) time.Duration { return time.Duration(s) * time.Second / omniSampleRate }
	maxSamples := int(omniChunkSeconds * omniSampleRate)
	if total <= maxSamples {
		return []omniAudioChunk{{pcm: padded(0, total)}}
	}
	search := int(omniCutSearch.Seconds() * omniSampleRate)
	window := max(int(omniCutWindow.Seconds()*omniSampleRate), 1)
	var out []omniAudioChunk
	for start := 0; start < total; {
		end := min(start+maxSamples, total)
		if end >= total || total-start <= maxSamples+search {
			out = append(out, omniAudioChunk{pcm: padded(start, total), offset: at(start)})
			break
		}
		from := max(start, end-search)
		to := min(total-search, end+search)
		cut := end
		if to-from > window {
			cut = omniQuietestSample(pcm, from, to, window)
		}
		cut = max(cut, start+omniSampleRate)
		out = append(out, omniAudioChunk{pcm: padded(start, min(cut, total)), offset: at(start)})
		start = cut
	}
	return out
}

func omniQuietestSample(pcm []byte, from, to, window int) int {
	if to <= from || len(pcm) < 2 {
		return from
	}
	to = min(to, len(pcm)/2)
	window = max(min(window, to-from), 1)
	sample := func(i int) float64 {
		return float64(int16(binary.LittleEndian.Uint16(pcm[i*2:]))) / 32768.0
	}
	var sum float64
	for i := from; i < from+window; i++ {
		s := sample(i)
		sum += s * s
	}
	best, bestAt := sum, 0
	for off := 1; off <= to-from-window; off++ {
		leaving, entering := sample(from+off-1), sample(from+off+window-1)
		sum += entering*entering - leaving*leaving
		if sum < best {
			best, bestAt = sum, off
		}
	}
	return from + bestAt + window/2
}

var omniUnspacedScripts = [][2]rune{
	{0x0E00, 0x0EFF}, {0x1000, 0x109F}, {0x1780, 0x17FF}, {0x2E80, 0x303F},
	{0x3040, 0x30FF}, {0x3400, 0x9FFF}, {0xF900, 0xFAFF}, {0xFF00, 0xFFEF},
	{0x20000, 0x2FA1F},
}

func omniSpacedRune(r rune) bool {
	if r == utf8.RuneError || strings.ContainsRune(" \t\n\r\v\f 　", r) {
		return false
	}
	for _, u := range omniUnspacedScripts {
		if r >= u[0] && r <= u[1] {
			return false
		}
	}
	return true
}

func joinOmniParts(parts []string) string {
	var b strings.Builder
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if b.Len() > 0 {
			last, _ := utf8.DecodeLastRuneInString(b.String())
			first, _ := utf8.DecodeRuneInString(p)
			if omniSpacedRune(last) && omniSpacedRune(first) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(p)
	}
	return b.String()
}
