package phonemic

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

const computeLimit = 15 << 20

type ComputeBackend interface {
	ComputeInfo() (domain.STTProvider, bool, bool)
	RemoteCompute(context.Context, domain.ComputeRequest) (domain.ComputeResult, error)
}

// RemoteCapsuleNotifier is an optional ComputeBackend extension that synchronizes
// companion listening state (e.g. Apple Watch wrist-raise) with the desktop capsule.
type RemoteCapsuleNotifier interface {
	BeginRemoteDictationCapsule(deviceName, sessionID string)
	CancelRemoteDictationCapsule(sessionID string)
}

// RemoteInjectBackend is an optional ComputeBackend extension that handles the
// full desktop capsule lifecycle, injection + recovery fallback, and accurate
// single-write history recording for dictate?inject=1 requests.
type RemoteInjectBackend interface {
	RemoteComputeWithInject(
		ctx context.Context,
		req domain.ComputeRequest,
		inject func(context.Context, string) (domain.InjectionResult, error),
	) (domain.ComputeResult, domain.RemoteInjectOutcome, error)
}

type computeInjectResponse struct {
	domain.ComputeResult
	OK        bool   `json:"ok"`
	Injected  bool   `json:"injected"`
	Copied    bool   `json:"copied"`
	Error     string `json:"error,omitempty"`
	ElapsedMS int64  `json:"elapsedMs"`
}

func (s *Service) SetCompute(backend ComputeBackend) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.compute = backend
}

func (s *Service) startCompute(room *pairing, backend ComputeBackend) func() {
	listener, err := net.Listen("tcp", ":19421")
	if err != nil {
		listener, err = net.Listen("tcp", ":0")
	}
	if err != nil {
		log.Printf("phone compute listen: %v", err)
		return func() {}
	}
	port := listener.Addr().(*net.TCPAddr).Port
	s.mu.Lock()
	room.computePort = port
	host := s.state.HostName
	deviceID := s.state.DeviceID
	advertise := s.advertiseBonjour
	s.mu.Unlock()
	stopBonjour := func() {}
	if advertise != nil {
		stopBonjour = advertiseWithMeta(advertise, host, port, bonjourChannel(buildinfo.Channel), bonjourRID(deviceID))
	}
	server := &http.Server{
		Handler:           s.computeHandler(room, backend),
		BaseContext:       func(net.Listener) context.Context { return room.ctx },
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("phone compute serve: %v", err)
		}
	}()
	return func() {
		stopBonjour()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if server.Shutdown(ctx) != nil {
			_ = server.Close()
		}
	}
}

func (s *Service) computeHandler(room *pairing, backend ComputeBackend) http.Handler {
	finals := make(chan struct{}, 2)
	previews := make(chan struct{}, 1)
	speech := previewTranscriber{engines: stt.NewRegistry(s.secrets)}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		out := json.NewEncoder(w)
		startedStream := false
		fail := func(status int) {
			if !startedStream {
				w.WriteHeader(status)
			}
			_ = out.Encode(map[string]any{"ok": false, "error": http.StatusText(status)})
		}
		failCode := func(status int, code string) {
			if !startedStream {
				w.WriteHeader(status)
			}
			_ = out.Encode(map[string]any{"ok": false, "error": code})
		}
		// Foreground mobile discovery announcement runs before Bearer auth
		// and is strictly restricted to LAN peers while discovery is active.
		if r.URL.Path == "/api/discovery/announce" {
			s.handleDiscoveryAnnounce(w, r)
			return
		}
		s.mu.Lock()
		token, host, version := s.state.DeviceID, s.state.HostName, s.appVersion
		active := room != nil && s.room == room && room.ctx.Err() == nil && token != ""
		device := s.access.find(r.Header.Get("X-Mypeless-Device-ID"))
		blocked := device != nil && device.Status == Blocked
		s.mu.Unlock()
		digest := sha256.Sum256([]byte("mypeless-compute-v1:" + token))
		// Prove possession of the pairing secret before a client sends its
		// bearer token or audio to a potentially stale LAN address.
		if active && r.Method == http.MethodGet && r.URL.Path == "/api/compute/route" {
			nonce := r.Header.Get("X-Mypeless-Nonce")
			if len(nonce) != 36 {
				fail(http.StatusBadRequest)
				return
			}
			mac := hmac.New(sha256.New, []byte(hex.EncodeToString(digest[:])))
			mac.Write([]byte("mypeless-route:" + nonce))
			w.Header().Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !active || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+hex.EncodeToString(digest[:]))) != 1 {
			fail(http.StatusUnauthorized)
			return
		}
		if blocked {
			fail(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/lan/ws" {
			s.handleDirectLANSignal(room, w, r)
			return
		}
		if backend == nil {
			fail(http.StatusServiceUnavailable)
			return
		}
		if r.ContentLength > computeLimit {
			fail(http.StatusRequestEntityTooLarge)
			return
		}
		if r.URL.Path == "/api/compute/ping" {
			if r.Method != http.MethodGet {
				fail(http.StatusMethodNotAllowed)
				return
			}
			engine, enabled, configured := backend.ComputeInfo()
			remoteEnabled, injectEnabled := s.remoteInjectInfo()
			_ = out.Encode(map[string]any{
				"ok":            true,
				"hostName":      host,
				"os":            runtime.GOOS,
				"version":       version,
				"sttEngine":     engine,
				"aiEnabled":     enabled,
				"aiConfigured":  configured,
				"remoteEnabled": remoteEnabled,
				"injectEnabled": injectEnabled,
			})
			return
		}
		if r.URL.Path == "/api/compute/watch-state" {
			if r.Method != http.MethodPost {
				fail(http.StatusMethodNotAllowed)
				return
			}
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, computeLimit))
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				fail(http.StatusRequestEntityTooLarge)
				return
			}
			if err != nil {
				fail(http.StatusBadRequest)
				return
			}
			var body struct {
				State      string `json:"state"`
				DeviceName string `json:"deviceName"`
				SessionID  string `json:"sessionId"`
			}
			if json.Unmarshal(data, &body) != nil {
				fail(http.StatusBadRequest)
				return
			}
			switch body.State {
			case "listening", "cancelled":
			default:
				fail(http.StatusBadRequest)
				return
			}
			if _, err := s.checkRemoteInject(); err != nil {
				status, code := injectErrorResponse(err)
				failCode(status, code)
				return
			}
			if notifier, ok := backend.(RemoteCapsuleNotifier); ok {
				switch body.State {
				case "listening":
					notifier.BeginRemoteDictationCapsule(strings.TrimSpace(body.DeviceName), strings.TrimSpace(body.SessionID))
				case "cancelled":
					notifier.CancelRemoteDictationCapsule(strings.TrimSpace(body.SessionID))
				}
			}
			_ = out.Encode(map[string]any{"ok": true})
			return
		}
		shared := r.URL.Path == "/api/compute/shared-dictate"
		if !shared && r.URL.Path != "/api/compute/dictate" && r.URL.Path != "/api/compute/polish" {
			fail(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPost {
			fail(http.StatusMethodNotAllowed)
			return
		}
		preview := r.URL.Path == "/api/compute/dictate" && r.URL.Query().Get("preview") == "1"
		action := r.URL.Query().Get("action")
		if shared && (action == "start" || action == "cancel") {
			response, status := s.sharedControl(room, r.Header.Get("X-Mypeless-Device-ID"), action, r.URL.Query().Get("sessionId"))
			if status != 200 {
				fail(status)
				return
			}
			_ = out.Encode(response)
			return
		}
		slots := finals
		if preview || (shared && action == "preview") {
			slots = previews
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			fail(http.StatusTooManyRequests)
			return
		}
		var delta func(string)
		if r.Header.Get("Accept") == "application/x-ndjson" && !preview {
			delta = func(chunk string) {
				if !startedStream {
					w.Header().Set("Content-Type", "application/x-ndjson")
					startedStream = true
				}
				_ = out.Encode(map[string]string{"delta": chunk})
				_ = http.NewResponseController(w).Flush()
			}
		}
		if shared {
			response, status := s.sharedResult(r, room, backend, &speech, delta)
			if status != 200 {
				fail(status)
				return
			}
			_ = out.Encode(response)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, computeLimit))
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			fail(http.StatusBadRequest)
			return
		}
		var req domain.ComputeRequest
		inject := false
		if r.URL.Path == "/api/compute/polish" {
			req.ExplicitPolish = true
			if json.Unmarshal(data, &req) != nil || strings.TrimSpace(req.Text) == "" {
				fail(http.StatusBadRequest)
				return
			}
		} else {
			query := r.URL.Query()
			var ok bool
			inject, ok = parseBoolQuery(query.Get("inject"))
			if !ok || (preview && inject) {
				fail(http.StatusBadRequest)
				return
			}
			format := query.Get("format")
			// Older hosts reject this format instead of saving interim history.
			if preview && format == "preview-pcm16" {
				format = "pcm16"
			}
			if format == "" {
				media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
				format = map[string]string{"audio/pcm": "pcm16", "audio/wav": "wav"}[media]
			}
			req.Audio = computeAudio(data, format)
			req.AppName, req.DeviceName, req.Scene = query.Get("appName"), query.Get("deviceName"), query.Get("scene")
			req.SessionID = strings.TrimSpace(query.Get("sessionId"))
			skip := query.Get("skipPolish")
			if req.Audio == nil || (skip != "" && skip != "true" && skip != "false") {
				fail(http.StatusBadRequest)
				return
			}
			req.SkipPolish = skip == "true"
		}
		switch req.Scene {
		case "", "auto", "chat", "code":
		default:
			fail(http.StatusBadRequest)
			return
		}
		if inject {
			if _, err := s.checkRemoteInject(); err != nil {
				if notifier, ok := backend.(RemoteCapsuleNotifier); ok && req.SessionID != "" {
					notifier.CancelRemoteDictationCapsule(req.SessionID)
				}
				status, code := injectErrorResponse(err)
				failCode(status, code)
				return
			}
		}
		if preview {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			text, err := speech.transcribe(ctx, backend, *req.Audio)
			if err != nil {
				fail(http.StatusBadGateway)
				return
			}
			_ = out.Encode(map[string]any{"ok": true, "rawText": text, "finalText": text, "elapsedMs": time.Since(started).Milliseconds()})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 85*time.Second)
		defer cancel()
		req.OnDelta = delta
		if inject {
			var result domain.ComputeResult
			var outcome domain.RemoteInjectOutcome
			var err error
			if injectBackend, ok := backend.(RemoteInjectBackend); ok {
				result, outcome, err = injectBackend.RemoteComputeWithInject(ctx, req, s.injectRemoteTextResult)
			} else {
				result, err = backend.RemoteCompute(ctx, req)
				if err == nil && strings.TrimSpace(result.FinalText) == "" {
					err = domain.ErrNoSpeech
				}
				if err == nil {
					injectRes, injectErr := s.injectRemoteTextResult(ctx, result.FinalText)
					if injectErr == nil && (injectRes.Status == domain.OutputFailed || injectRes.Status == domain.OutputPartial) {
						injectErr = errors.New("text output failed")
					}
					switch {
					case injectErr == nil:
						outcome.Injected = true
					case errors.Is(injectErr, errRemoteDisabled) || errors.Is(injectErr, domain.ErrPermissionRequired) || errors.Is(injectErr, domain.ErrInvalidConfig):
						outcome.Err = injectErr
					default:
						outcome.Err = injectErr
						if injectRes.Status == domain.OutputCopied {
							outcome.Copied = true
						} else if !errors.Is(injectErr, domain.ErrSecureField) {
							outcome.Copied = s.copyRemoteFallback(ctx, result.FinalText)
						}
					}
				}
			}
			if err != nil {
				if errors.Is(err, domain.ErrNoSpeech) {
					failCode(http.StatusUnprocessableEntity, "no_speech")
					return
				}
				fail(http.StatusBadGateway)
				return
			}
			if outcome.Injected {
				_ = out.Encode(computeInjectResponse{
					ComputeResult: result,
					OK:            true,
					Injected:      true,
					Copied:        false,
					ElapsedMS:     time.Since(started).Milliseconds(),
				})
				return
			}
			if outcome.Copied {
				_ = out.Encode(computeInjectResponse{
					ComputeResult: result,
					OK:            true,
					Injected:      false,
					Copied:        true,
					ElapsedMS:     time.Since(started).Milliseconds(),
				})
				return
			}
			status, code := injectErrorResponse(outcome.Err)
			if !startedStream {
				w.WriteHeader(status)
			}
			_ = out.Encode(computeInjectResponse{
				ComputeResult: result,
				OK:            false,
				Injected:      false,
				Copied:        false,
				Error:         code,
				ElapsedMS:     time.Since(started).Milliseconds(),
			})
			return
		}
		result, err := backend.RemoteCompute(ctx, req)
		if err != nil {
			if errors.Is(err, domain.ErrNoSpeech) {
				failCode(http.StatusUnprocessableEntity, "no_speech")
				return
			}
			fail(http.StatusBadGateway)
			return
		}
		_ = out.Encode(struct {
			domain.ComputeResult
			OK        bool  `json:"ok"`
			ElapsedMS int64 `json:"elapsedMs"`
		}{result, true, time.Since(started).Milliseconds()})
	})
}

func parseBoolQuery(value string) (bool, bool) {
	switch value {
	case "", "0", "false":
		return false, true
	case "1", "true":
		return true, true
	default:
		return false, false
	}
}

func injectErrorResponse(err error) (int, string) {
	switch {
	case errors.Is(err, errRemoteDisabled):
		return http.StatusForbidden, "remote_disabled"
	case errors.Is(err, domain.ErrPermissionRequired):
		return http.StatusForbidden, "permission_required"
	case errors.Is(err, domain.ErrInvalidConfig):
		return http.StatusServiceUnavailable, "inject_unavailable"
	default:
		return http.StatusBadGateway, "inject_failed"
	}
}

func computeAudio(data []byte, format string) *domain.AudioBuffer {
	rate, channels := 16000, 1
	if format == "wav" {
		little := binary.LittleEndian
		if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" || int(little.Uint32(data[4:])) != len(data)-8 {
			return nil
		}
		chunks := data[12:]
		data = nil
		rate = 0
		for len(chunks) >= 8 {
			size := int(little.Uint32(chunks[4:]))
			if size < 0 || size+size%2 > len(chunks)-8 {
				return nil
			}
			chunk := chunks[8 : 8+size]
			switch string(chunks[:4]) {
			case "fmt ":
				if size < 16 || little.Uint16(chunk) != 1 || little.Uint16(chunk[14:]) != 16 {
					return nil
				}
				channels, rate = int(little.Uint16(chunk[2:])), int(little.Uint32(chunk[4:]))
			case "data":
				data = chunk
			}
			chunks = chunks[8+size+size%2:]
		}
	} else if format != "pcm16" {
		return nil
	}
	if rate < 8000 || rate > 192000 || channels < 1 || channels > 2 || len(data) == 0 || len(data)%(2*channels) != 0 {
		return nil
	}
	samples := make([]float32, len(data)/2)
	for index := range samples {
		samples[index] = float32(int16(binary.LittleEndian.Uint16(data[index*2:]))) / 32768
	}
	return &domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: rate, Channels: channels}, Samples: samples, Duration: time.Duration(len(samples)/channels) * time.Second / time.Duration(rate)}
}

// The single preview slot serializes access. Reuse a successful endpoint
// check for one recording window, since some providers test with real audio.
type previewTranscriber struct {
	engines domain.STTRegistry
	checked domain.STTConfig
	expires time.Time
}

// RemoteCompute persists even unpolished text. Keep previews entirely outside it.
func (p *previewTranscriber) transcribe(ctx context.Context, backend ComputeBackend, audio domain.AudioBuffer) (string, error) {
	source, ok := backend.(interface{ Snapshot() domain.AppSnapshot })
	if !ok {
		return "", domain.ErrInvalidConfig
	}
	cfg := source.Snapshot().Settings.STT
	// Custom remote addresses need the controller's endpoint approval check.
	checked := cfg.Provider == p.checked.Provider && cfg.BaseURL == p.checked.BaseURL &&
		cfg.CredentialKey == p.checked.CredentialKey && time.Now().Before(p.expires)
	if raw := strings.TrimSpace(cfg.BaseURL); raw != "" && !checked {
		u, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		if !net.ParseIP(u.Hostname()).IsLoopback() && !strings.EqualFold(u.Hostname(), "localhost") {
			checker, ok := backend.(interface {
				TestSTTConnection(context.Context, domain.STTConfig) error
			})
			if !ok {
				return "", domain.ErrEndpointApprovalRequired
			}
			if err := checker.TestSTTConnection(ctx, cfg); err != nil {
				return "", err
			}
			p.checked, p.expires = cfg, time.Now().Add(time.Minute)
		}
	}
	engine, err := p.engines.Engine(cfg.Provider)
	if err != nil {
		return "", err
	}
	opts := domain.TranscribeOptions{Config: cfg}
	if hints, ok := backend.(interface{ KeyboardHints() []string }); ok {
		opts.ContextualStrings = hints.KeyboardHints()
	}
	result, err := engine.Transcribe(ctx, audio, opts)
	return result.Text, err
}

// One tap per pairing, independent of the desktop recorder. Service.mu guards
// session contents. Expiry only removes the matching pointer from the index.
var sharedCaptures sync.Map // *pairing -> *sharedCapture

type sharedCapture struct {
	id, device  string
	source      *peer
	samples     []float32
	level       float32
	last        time.Time
	previewed   int
	timer       *time.Timer
	stopCleanup func() bool
}

func appendSharedPCM(room *pairing, source *peer, samples []float32, level float32, now time.Time) {
	value, ok := sharedCaptures.Load(room)
	if !ok {
		return
	}
	c := value.(*sharedCapture)
	if c.source != source || source.deviceID != c.device {
		return
	}
	n := min(len(samples), 60*sampleRate-len(c.samples))
	c.samples = append(c.samples, samples[:n]...)
	c.level, c.last = level, now
}

func (c *sharedCapture) close(room *pairing) {
	sharedCaptures.CompareAndDelete(room, c)
	c.timer.Stop()
	c.stopCleanup()
}

func (s *Service) sharedControl(room *pairing, device, action, id string) (map[string]any, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if device == "" || s.room != room || room.ctx.Err() != nil {
		return nil, http.StatusForbidden
	}
	value, _ := sharedCaptures.Load(room)
	old, _ := value.(*sharedCapture)
	if action == "cancel" {
		if old == nil || old.device != device || old.id != id {
			return nil, http.StatusNotFound
		}
		old.close(room)
		return map[string]any{"ok": true}, 200
	}
	p := room.controller
	if p == nil || p.deviceID != device || !p.connected || !p.pcmOpen || p.muted || !s.state.Connected || s.state.Muted || time.Since(s.lastPCM) > 2*time.Second {
		return map[string]any{"ok": true, "shared": false}, 200
	}
	if old != nil {
		old.close(room)
	}
	c := &sharedCapture{id: rand.Text(), device: device, source: p, last: time.Now()}
	sharedCaptures.Store(room, c)
	cleanup := func() { sharedCaptures.CompareAndDelete(room, c) }
	c.stopCleanup = context.AfterFunc(room.ctx, cleanup)
	c.timer = time.AfterFunc(65*time.Second, func() { cleanup(); c.stopCleanup() })
	return map[string]any{"ok": true, "shared": true, "sessionId": c.id}, 200
}

func (s *Service) sharedResult(r *http.Request, room *pairing, backend ComputeBackend, speech *previewTranscriber, delta func(string)) (map[string]any, int) {
	q := r.URL.Query()
	preview := q.Get("action") == "preview"
	if !preview && q.Get("action") != "stop" {
		return nil, http.StatusBadRequest
	}
	s.mu.Lock()
	value, _ := sharedCaptures.Load(room)
	c, _ := value.(*sharedCapture)
	if c == nil || c.id != q.Get("sessionId") || c.device != r.Header.Get("X-Mypeless-Device-ID") || s.room != room {
		s.mu.Unlock()
		return nil, http.StatusNotFound
	}
	// Only append past this immutable prefix while transcription is running.
	samples := c.samples[:len(c.samples):len(c.samples)]
	level := c.level
	active := room.controller == c.source && s.state.Connected && !s.state.Muted && time.Since(c.last) < 2*time.Second
	fresh := len(samples) > c.previewed
	if preview {
		c.previewed = len(samples)
	} else {
		c.close(room)
	}
	s.mu.Unlock()
	audio := domain.AudioBuffer{Format: pcmFormat, Samples: samples, Duration: time.Duration(len(samples)) * samplePeriod}
	if preview {
		var text string
		if fresh {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			text, _ = speech.transcribe(ctx, backend, audio)
		}
		return map[string]any{"ok": true, "text": text, "rms": level, "active": active}, 200
	}
	if len(samples) == 0 {
		return nil, http.StatusBadRequest
	}
	ctx, cancel := context.WithTimeout(r.Context(), 85*time.Second)
	defer cancel()
	result, err := backend.RemoteCompute(ctx, domain.ComputeRequest{OnDelta: delta, Audio: &audio, AppName: "Mypeless Keyboard", Scene: "auto"})
	if err != nil {
		return nil, http.StatusBadGateway
	}
	return map[string]any{"ok": true, "text": result.FinalText}, 200
}
