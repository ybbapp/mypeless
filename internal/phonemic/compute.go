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
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/importer"
	"github.com/ybbapp/mypeless/internal/stt"
)

const computeLimit = 15 << 20

type ComputeBackend interface {
	ComputeInfo() (domain.STTProvider, bool, bool)
	RemoteCompute(context.Context, domain.ComputeRequest) (domain.ComputeResult, error)
}

type ComputeTelemetryBackend interface {
	ComputeTelemetry() domain.ComputeTelemetry
}

// ComputeCaptionTelemetryBackend optionally exposes unified caption telemetry
// over HTTP /compute responses without altering domain.ComputeTelemetry.
type ComputeCaptionTelemetryBackend interface {
	CaptionTelemetrySnapshot() *domain.CaptionTelemetry
}

type computeHUD struct {
	STTLabel             string                   `json:"sttLabel,omitempty"`
	AISessionTurns       int                      `json:"aiSessionTurns,omitempty"`
	AISessionInputTokens int                      `json:"aiSessionInputTokens,omitempty"`
	AISessionCachePct    int                      `json:"aiSessionCachePct"`
	Telemetry            *domain.CaptionTelemetry `json:"telemetry,omitempty"`
}

func latestHUD(backend ComputeBackend) *computeHUD {
	var hud *computeHUD
	if source, ok := backend.(ComputeTelemetryBackend); ok {
		t := source.ComputeTelemetry()
		hud = &computeHUD{STTLabel: t.STTLabel, AISessionTurns: t.AISessionTurns, AISessionInputTokens: t.AISessionInputTokens, AISessionCachePct: t.AISessionCachePct}
	}
	if ct, ok := backend.(ComputeCaptionTelemetryBackend); ok {
		if tel := ct.CaptionTelemetrySnapshot(); tel != nil && !tel.IsEmpty() {
			if hud == nil {
				hud = &computeHUD{AISessionCachePct: -1}
			}
			copied := *tel
			hud.Telemetry = &copied
		}
	}
	return hud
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

// RemotePreviewBackend is an optional ComputeBackend extension that runs live
// preview transcription through the host controller's configured STT registry
// (including managed local sglang-omni and resolved provider plugins) without
// persisting history, mutating the desktop capsule, or running LLM polish.
type RemotePreviewBackend interface {
	RemotePreviewTranscribe(ctx context.Context, audio domain.AudioBuffer) (string, error)
}

// RemoteSharedStreamBackend starts a keyboard-only session. Closing samples
// drains the input before RemoteCompute takes ownership of finalization.
type RemoteSharedStreamBackend interface {
	StartSharedStream(samples <-chan domain.AudioChunk) *domain.SharedStream
}

// RemoteStreamBackend is an optional ComputeBackend extension that drives the
// full live desktop dictation pipeline from a streamed PCM16 audio channel.
type RemoteStreamBackend interface {
	RunRemoteStream(
		ctx context.Context,
		req domain.ComputeRequest,
		audioFormat domain.AudioFormat,
		chunks <-chan []byte,
		onPartial func(string),
		inject func(context.Context, string) (domain.InjectionResult, error),
	) (domain.ComputeResult, domain.RemoteInjectOutcome, error)
}

const (
	previewTranscribeTimeout = 8 * time.Second
	watchDedupTTL            = 2 * time.Minute
	watchStreamIdleTimeout   = 15 * time.Second
	watchStreamMaxListenTime = 70 * time.Second
)

type watchDedupEntry struct {
	done      chan struct{}
	result    domain.ComputeResult
	outcome   domain.RemoteInjectOutcome
	err       error
	committed bool
	expiresAt time.Time
}

type watchSessionDedup struct {
	mu      sync.Mutex
	entries map[string]*watchDedupEntry
	ttl     time.Duration
}

func newWatchSessionDedup(ttl time.Duration) *watchSessionDedup {
	if ttl <= 0 {
		ttl = watchDedupTTL
	}
	return &watchSessionDedup{
		entries: make(map[string]*watchDedupEntry),
		ttl:     ttl,
	}
}

func (d *watchSessionDedup) pruneLocked(now time.Time) {
	for id, entry := range d.entries {
		select {
		case <-entry.done:
			if now.After(entry.expiresAt) {
				delete(d.entries, id)
			}
		default:
		}
	}
}

func (d *watchSessionDedup) peekCommitted(sessionID string) (*watchDedupEntry, bool) {
	if sessionID == "" {
		return nil, false
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneLocked(now)
	entry, ok := d.entries[sessionID]
	if !ok {
		return nil, false
	}
	select {
	case <-entry.done:
		if entry.committed {
			return entry, true
		}
	default:
	}
	return nil, false
}

func (d *watchSessionDedup) begin(sessionID string) (*watchDedupEntry, bool) {
	if sessionID == "" {
		return nil, true
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneLocked(now)
	if existing, ok := d.entries[sessionID]; ok {
		return existing, false
	}
	entry := &watchDedupEntry{done: make(chan struct{})}
	d.entries[sessionID] = entry
	return entry, true
}

func (d *watchSessionDedup) finish(sessionID string, entry *watchDedupEntry, res domain.ComputeResult, outcome domain.RemoteInjectOutcome, err error) {
	if entry == nil {
		return
	}
	d.mu.Lock()
	entry.result = res
	entry.outcome = outcome
	entry.err = err
	if err == nil {
		entry.committed = true
		entry.expiresAt = time.Now().Add(d.ttl)
	} else if sessionID != "" && d.entries[sessionID] == entry {
		delete(d.entries, sessionID)
	}
	close(entry.done)
	d.mu.Unlock()
}

type computeInjectResponse struct {
	Text string `json:"text,omitempty"`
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

func (s *Service) ensureIMEBaseStore() *IMEBasePackStore {
	imeBaseStoresMu.Lock()
	binding := imeBaseStores[s]
	if binding != nil {
		imeBaseStoresMu.Unlock()
		return binding.store
	}
	if testing.Testing() {
		imeBaseStoresMu.Unlock()
		return nil
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if s.closing != nil {
		ctx, cancel = context.WithCancel(ctx)
	}
	store := NewIMEBasePackStore(WithIMEBaseContext(ctx))
	imeBaseStores[s] = &imeBaseStoreBinding{explicit: false, store: store}
	imeBaseStoresMu.Unlock()
	if cancel != nil {
		go func() {
			<-s.closing
			cancel()
			imeBaseStoresMu.Lock()
			if cur := imeBaseStores[s]; cur != nil && cur.store == store {
				delete(imeBaseStores, s)
			}
			imeBaseStoresMu.Unlock()
		}()
	}
	store.Start(ctx)
	return store
}

func (s *Service) handleIMEPackManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusMethodNotAllowed)})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	store := s.ensureIMEBaseStore()
	if store == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("{\"ready\":false}\n"))
		}
		return
	}
	_, raw, ok := store.Manifest()
	if !ok {
		store.EnsureAsync()
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("{\"ready\":false}\n"))
		}
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(raw)
	}
}

func (s *Service) handleIMEPackFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusMethodNotAllowed)})
		return
	}
	name := strings.TrimPrefix(r.URL.Path, imepack.BasePackPathPrefix)
	if r.URL.EscapedPath() != imepack.BasePackPathPrefix+name {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
		return
	}
	id, ok := imepack.BasePackIDByFile(name)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
		return
	}
	store := s.ensureIMEBaseStore()
	if store == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("{\"ready\":false}\n"))
		}
		return
	}
	path, entry, ready := store.PackFile(id)
	if !ready {
		if _, _, manifestReady := store.Manifest(); manifestReady {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
			return
		}
		store.EnsureAsync()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("{\"ready\":false}\n"))
		}
		return
	}
	f, err := os.Open(path)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("{\"ready\":false}\n"))
		}
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.Bytes {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("{\"ready\":false}\n"))
		}
		return
	}
	w.Header().Set("ETag", `"`+entry.SHA256+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, entry.File, info.ModTime(), f)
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
	if s.room == room && s.refreshQRLocked() {
		s.notifyLocked()
	}
	host := s.state.HostName
	deviceID := s.state.DeviceID
	version := s.appVersion
	protocol := s.protocolVersion
	advertise := s.advertiseBonjour
	s.mu.Unlock()
	stopBonjour := func() {}
	if advertise != nil {
		stopBonjour = advertiseWithMetaAndVersion(advertise, host, port, bonjourChannel(buildinfo.Channel), bonjourRID(deviceID), version, protocol)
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

func (s *Service) hostScreenAvailable() bool {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	return s.remote.screen.streamer != nil && s.remote.screen.permission
}

func hostCapabilities(remoteEnabled, screenAvailable, hasVoiceCompute, hasAIPolish, hasIncomingImage bool) []string {
	caps := make([]string, 0, 6)
	if screenAvailable && remoteEnabled {
		caps = append(caps, "screen")
	}
	if remoteEnabled {
		caps = append(caps, "remote_input")
	}
	if hasVoiceCompute {
		caps = append(caps, "voice_compute")
	}
	if hasAIPolish {
		caps = append(caps, "ai_polish")
	}
	caps = append(caps, "diag_speedtest")
	if hasIncomingImage {
		caps = append(caps, "camera_dictation")
	}
	return caps
}

func (s *Service) computeHandler(room *pairing, backend ComputeBackend) http.Handler {
	finals := make(chan struct{}, 2)
	previews := make(chan struct{}, 1)
	speech := previewTranscriber{secrets: s.secrets}
	dedup := newWatchSessionDedup(watchDedupTTL)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		out := json.NewEncoder(w)
		var writeMu sync.Mutex
		var streaming, startedStream, finished bool
		// A zero status denotes an intermediate NDJSON event.
		write := func(status int, body any) {
			writeMu.Lock()
			defer writeMu.Unlock()
			if finished || r.Context().Err() != nil {
				return
			}
			finished = status != 0
			if !startedStream {
				if streaming && (status == 0 || status == http.StatusOK) {
					w.Header().Set("Content-Type", "application/x-ndjson")
					startedStream = true
				} else if status != http.StatusOK {
					w.WriteHeader(status)
				}
			}
			_ = out.Encode(body)
			if startedStream {
				_ = http.NewResponseController(w).Flush()
			}
		}
		failCode := func(status int, code string) {
			write(status, map[string]any{"ok": false, "error": code})
		}
		fail := func(status int) { failCode(status, http.StatusText(status)) }
		// Foreground mobile discovery announcement & one-tap LAN pair request
		// endpoints run before Bearer auth and strictly enforce LAN-only source
		// IPs, Ed25519 signatures (for pair requests), and rate limits.
		switch r.URL.Path {
		case "/api/discovery/announce":
			s.handleDiscoveryAnnounce(w, r)
			return
		case "/api/discovery/pair-request":
			s.handleDiscoveryPairRequest(w, r)
			return
		case "/api/discovery/pair-status":
			s.handleDiscoveryPairStatus(w, r)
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
		if r.URL.Path == "/api/compute/speedtest/down" {
			s.handleSpeedtestDown(w, r)
			return
		}
		if r.URL.Path == "/api/compute/ime/packs/manifest" {
			s.handleIMEPackManifest(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, imepack.BasePackPathPrefix) {
			s.handleIMEPackFile(w, r)
			return
		}
		if r.URL.Path == imeDomainsManifestPath {
			s.handleIMEDomainManifest(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, importer.UserDomainPathPrefix) {
			s.handleIMEDomainFile(w, r)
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
			telemetry := domain.ComputeTelemetry{STTProvider: engine, AISessionCachePct: -1}
			if source, ok := backend.(ComputeTelemetryBackend); ok {
				telemetry = source.ComputeTelemetry()
			}
			telemetry.AIEnabled, telemetry.AIConfigured = enabled, configured
			s.mu.Lock()
			sharedMicActive := s.sharedMicActiveLocked(room)
			protocolVersion := s.protocolVersion
			updateReadyVersion := s.updateReadyVersion
			minMobileVersion := s.minMobileVersion
			hasIncomingImage := s.onIncomingImage != nil
			hasSvcCompute := s.compute != nil
			s.mu.Unlock()
			remoteEnabled, injectEnabled := s.remoteInjectInfo()
			screenAvailable := s.hostScreenAvailable()
			caps := hostCapabilities(remoteEnabled, screenAvailable, backend != nil, enabled && configured, hasIncomingImage)
			canIMEPredict := s.canServeIMEPredict()
			if !canIMEPredict && !hasSvcCompute {
				canIMEPredict = canServeIMEPredictBackend(backend)
			}
			if canIMEPredict {
				caps = append(caps, "ime_predict")
			}
			var pingTel *domain.CaptionTelemetry
			if ct, ok := backend.(ComputeCaptionTelemetryBackend); ok {
				if tel := ct.CaptionTelemetrySnapshot(); tel != nil && !tel.IsEmpty() {
					copied := *tel
					pingTel = &copied
				}
			}
			_ = out.Encode(struct {
				domain.ComputeTelemetry
				OK                 bool                     `json:"ok"`
				HostName           string                   `json:"hostName"`
				OS                 string                   `json:"os"`
				Version            string                   `json:"version"`
				ProtocolVersion    int                      `json:"protocolVersion,omitempty"`
				UpdateReadyVersion string                   `json:"updateReadyVersion,omitempty"`
				MinMobileVersion   string                   `json:"minMobileVersion,omitempty"`
				STTEngine          domain.STTProvider       `json:"sttEngine"`
				RemoteEnabled      bool                     `json:"remoteEnabled"`
				InjectEnabled      bool                     `json:"injectEnabled"`
				ScreenAvailable    bool                     `json:"screenAvailable,omitempty"`
				SharedMicActive    bool                     `json:"sharedMicActive"`
				Caps               []string                 `json:"caps,omitempty"`
				Telemetry          *domain.CaptionTelemetry `json:"telemetry,omitempty"`
			}{
				ComputeTelemetry: telemetry,
				OK:               true, HostName: host, OS: runtime.GOOS, Version: version,
				ProtocolVersion: protocolVersion, UpdateReadyVersion: updateReadyVersion, MinMobileVersion: minMobileVersion,
				STTEngine: engine, RemoteEnabled: remoteEnabled, InjectEnabled: injectEnabled, ScreenAvailable: screenAvailable,
				SharedMicActive: sharedMicActive, Caps: caps, Telemetry: pingTel,
			})
			return
		}
		if r.URL.Path == "/api/compute/ime/predict" {
			s.mu.Lock()
			hasSvcCompute := s.compute != nil
			s.mu.Unlock()
			if hasSvcCompute {
				s.handleIMEPredict(w, r)
			} else {
				s.handleIMEPredictWithBackend(backend, w, r)
			}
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
		if r.URL.Path == "/api/compute/watch-stream" {
			s.handleWatchStream(room, backend, dedup, w, r, started)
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
			response, status := s.sharedControl(room, backend, r.Header.Get("X-Mypeless-Device-ID"), action, r.URL.Query().Get("sessionId"))
			if status != 200 {
				fail(status)
				return
			}
			write(status, response)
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
		var req domain.ComputeRequest
		streaming = r.Header.Get("Accept") == "application/x-ndjson" && !preview && (!shared || action == "stop")
		writeHUD := func(status int, frame map[string]any) {
			if hud := latestHUD(backend); hud != nil {
				if hud.STTLabel != "" {
					frame["sttLabel"] = hud.STTLabel
				}
				frame["aiSessionTurns"] = hud.AISessionTurns
				frame["aiSessionInputTokens"] = hud.AISessionInputTokens
				frame["aiSessionCachePct"] = hud.AISessionCachePct
				if hud.Telemetry != nil {
					frame["telemetry"] = hud.Telemetry
				}
			}
			write(status, frame)
		}
		if streaming {
			req.OnDelta = func(chunk string) { write(0, map[string]string{"delta": chunk}) }
			if r.URL.Path != "/api/compute/polish" {
				req.OnTranscribed = func(rawText string) { writeHUD(0, map[string]any{"phase": "transcribing", "rawText": rawText}) }
				req.OnPolishing = func(aiModel string) { writeHUD(0, map[string]any{"phase": "polishing", "aiModel": aiModel}) }
			}
		}
		if shared {
			response, status := s.sharedResult(r, room, backend, &speech, req)
			if status != 200 {
				fail(status)
				return
			}
			writeHUD(status, response)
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
		inject := false
		if r.URL.Path == "/api/compute/polish" {
			req.ExplicitPolish = true
			if json.Unmarshal(data, &req) != nil || strings.TrimSpace(req.Text) == "" {
				fail(http.StatusBadRequest)
				return
			}
			req.PolishStyle = domain.NormalizePolishStyle(req.PolishStyle)
			if !domain.ValidPolishStyle(req.PolishStyle) {
				failCode(http.StatusBadRequest, "invalid_polish_style")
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
			ctx, cancel := context.WithTimeout(r.Context(), previewTranscribeTimeout)
			defer cancel()
			text, err := speech.transcribe(ctx, backend, *req.Audio)
			if err != nil {
				if errors.Is(err, domain.ErrNoSpeech) {
					text = ""
				} else {
					if !errors.Is(err, context.Canceled) {
						log.Printf("phone compute dictate preview: %v", err)
					}
					fail(http.StatusBadGateway)
					return
				}
			}
			writeHUD(http.StatusOK, map[string]any{"ok": true, "rawText": text, "finalText": text, "elapsedMs": time.Since(started).Milliseconds()})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 85*time.Second)
		defer cancel()

		if inject {
			var result domain.ComputeResult
			var outcome domain.RemoteInjectOutcome
			var err error
			runInject := func() (domain.ComputeResult, domain.RemoteInjectOutcome, error) {
				if injectBackend, ok := backend.(RemoteInjectBackend); ok {
					return injectBackend.RemoteComputeWithInject(ctx, req, s.injectRemoteTextResult)
				}
				res, runErr := backend.RemoteCompute(ctx, req)
				if runErr == nil && strings.TrimSpace(res.FinalText) == "" {
					runErr = domain.ErrNoSpeech
				}
				var outOutcome domain.RemoteInjectOutcome
				if runErr == nil {
					injectRes, injectErr := s.injectRemoteTextResult(ctx, res.FinalText)
					if injectErr == nil && (injectRes.Status == domain.OutputFailed || injectRes.Status == domain.OutputPartial) {
						injectErr = errors.New("text output failed")
					}
					switch {
					case injectErr == nil:
						outOutcome.Injected = true
					case errors.Is(injectErr, errRemoteDisabled) || errors.Is(injectErr, domain.ErrPermissionRequired) || errors.Is(injectErr, domain.ErrInvalidConfig):
						outOutcome.Err = injectErr
					default:
						outOutcome.Err = injectErr
						if injectRes.Status == domain.OutputCopied {
							outOutcome.Copied = true
						} else if !errors.Is(injectErr, domain.ErrSecureField) {
							outOutcome.Copied = s.copyRemoteFallback(ctx, res.FinalText)
						}
					}
				}
				return res, outOutcome, runErr
			}
			for {
				entry, leader := dedup.begin(req.SessionID)
				if leader {
					result, outcome, err = runInject()
					dedup.finish(req.SessionID, entry, result, outcome, err)
					break
				}
				select {
				case <-entry.done:
					if entry.committed {
						result, outcome, err = entry.result, entry.outcome, nil
						goto injectDone
					}
					// Previous attempt did not commit (e.g. cancelled/errored before inject); retry as leader.
				case <-ctx.Done():
					err = ctx.Err()
					goto injectDone
				}
			}
		injectDone:
			if err != nil {
				if errors.Is(err, domain.ErrNoSpeech) {
					logComputeNoSpeech(r.URL.Path+"?inject=1", req, req.Audio, false)
					failCode(http.StatusUnprocessableEntity, "no_speech")
					return
				}
				fail(http.StatusBadGateway)
				return
			}
			response := computeInjectResponse{
				ComputeResult: result,
				OK:            outcome.Injected || outcome.Copied,
				Injected:      outcome.Injected,
				Copied:        outcome.Copied,
				ElapsedMS:     time.Since(started).Milliseconds(),
			}
			status := http.StatusOK
			if response.OK {
				response.Text = result.FinalText
			} else {
				status, response.Error = injectErrorResponse(outcome.Err)
			}
			write(status, struct {
				computeInjectResponse
				*computeHUD
			}{response, latestHUD(backend)})
			return
		}
		result, err := backend.RemoteCompute(ctx, req)
		if err != nil {
			if errors.Is(err, domain.ErrNoSpeech) {
				logComputeNoSpeech(r.URL.Path, req, req.Audio, false)
				failCode(http.StatusUnprocessableEntity, "no_speech")
				return
			}
			fail(http.StatusBadGateway)
			return
		}
		var hud *computeHUD
		if !req.ExplicitPolish {
			hud = latestHUD(backend)
		}
		write(http.StatusOK, struct {
			*computeHUD
			domain.ComputeResult
			Text      string `json:"text"`
			OK        bool   `json:"ok"`
			ElapsedMS int64  `json:"elapsedMs"`
		}{hud, result, result.FinalText, true, time.Since(started).Milliseconds()})
	})
}

func logComputeNoSpeech(route string, req domain.ComputeRequest, audio *domain.AudioBuffer, hasImages bool) {
	samples := 0
	audioSec := 0.0
	if audio != nil {
		samples = len(audio.Samples)
		if audio.Format.SampleRate > 0 {
			ch := max(1, audio.Format.Channels)
			audioSec = float64(samples) / float64(audio.Format.SampleRate*ch)
		} else if audio.Duration > 0 {
			audioSec = audio.Duration.Seconds()
		}
	}
	log.Printf("phone compute no_speech: route=%s sessionId=%s samples=%d audio_sec=%.3f has_images=%t",
		route, strings.TrimSpace(req.SessionID), samples, audioSec, hasImages)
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
	secrets domain.SecretStore
	engines domain.STTRegistry
	checked domain.STTConfig
	expires time.Time
}

// RemoteCompute persists even unpolished text. Keep previews entirely outside it.
func (p *previewTranscriber) transcribe(ctx context.Context, backend ComputeBackend, audio domain.AudioBuffer) (string, error) {
	if preview, ok := backend.(RemotePreviewBackend); ok {
		return preview.RemotePreviewTranscribe(ctx, audio)
	}
	source, ok := backend.(interface{ Snapshot() domain.AppSnapshot })
	if !ok {
		return "", domain.ErrInvalidConfig
	}
	snap := source.Snapshot()
	cfg, err := snap.Settings.ResolveSTT(snap.Settings.STT)
	if err != nil {
		return "", err
	}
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
	if p.engines == nil {
		p.engines = stt.NewRegistry(p.secrets)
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
	chunks      chan domain.AudioChunk
	stream      *domain.SharedStream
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
	if c.chunks != nil && n > 0 {
		chunk := domain.AudioChunk{Format: pcmFormat, Samples: samples[:n:n], Offset: time.Duration(len(c.samples)) * samplePeriod}
		select {
		case c.chunks <- chunk:
		default:
			// A missing chunk invalidates incremental finish. Keep the complete PCM.
			close(c.chunks)
			c.chunks = nil
		}
	}
	c.samples = append(c.samples, samples[:n]...)
	c.level, c.last = level, now
}

func (c *sharedCapture) close(room *pairing) {
	sharedCaptures.CompareAndDelete(room, c)
	c.timer.Stop()
	c.stopCleanup()
	if c.chunks != nil {
		close(c.chunks)
	}
}

func (s *Service) sharedMicActiveLocked(room *pairing) bool {
	p := room.controller
	return s.room == room && p != nil && p.connected && p.pcmOpen && !p.muted && s.state.Connected && !s.state.Muted && time.Since(s.lastPCM) <= 2*time.Second
}

func (s *Service) sharedControl(room *pairing, backend ComputeBackend, device, action, id string) (map[string]any, int) {
	s.mu.Lock()
	if device == "" || s.room != room || room.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, http.StatusForbidden
	}
	value, _ := sharedCaptures.Load(room)
	old, _ := value.(*sharedCapture)
	if action == "cancel" {
		if old == nil || old.device != device || old.id != id {
			s.mu.Unlock()
			return nil, http.StatusNotFound
		}
		old.close(room)
		s.mu.Unlock()
		if old.stream != nil {
			old.stream.Cancel()
		}
		return map[string]any{"ok": true}, 200
	}
	p := room.controller
	if !s.sharedMicActiveLocked(room) || p.deviceID != device {
		s.mu.Unlock()
		return map[string]any{"ok": true, "shared": false}, 200
	}
	if old != nil {
		old.close(room)
		if old.stream != nil {
			defer old.stream.Cancel()
		}
	}
	c := &sharedCapture{id: rand.Text(), device: device, source: p, last: time.Now()}
	sharedCaptures.Store(room, c)
	cleanup := func() {
		s.mu.Lock()
		if current, _ := sharedCaptures.Load(room); current != c {
			s.mu.Unlock()
			return
		}
		c.close(room)
		s.mu.Unlock()
		if c.stream != nil {
			c.stream.Cancel()
		}
	}
	c.stopCleanup = context.AfterFunc(room.ctx, cleanup)
	c.timer = time.AfterFunc(65*time.Second, cleanup)
	live, ok := backend.(RemoteSharedStreamBackend)
	if ok {
		c.chunks = make(chan domain.AudioChunk, 512)
	}
	chunks := c.chunks
	s.mu.Unlock()
	if ok {
		stream := live.StartSharedStream(chunks)
		s.mu.Lock()
		if current, _ := sharedCaptures.Load(room); current != c {
			s.mu.Unlock()
			if stream != nil {
				stream.Cancel()
			}
			return nil, http.StatusNotFound
		}
		c.stream = stream
		if stream == nil {
			c.chunks = nil
		}
		s.mu.Unlock()
	}
	return map[string]any{"ok": true, "shared": true, "sessionId": c.id}, 200
}

func (s *Service) sharedResult(r *http.Request, room *pairing, backend ComputeBackend, speech *previewTranscriber, req domain.ComputeRequest) (map[string]any, int) {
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
	stream := c.stream
	intact := c.chunks != nil
	if preview {
		c.previewed = len(samples)
	} else {
		c.close(room)
	}
	s.mu.Unlock()
	audio := domain.AudioBuffer{Format: pcmFormat, Samples: samples, Duration: time.Duration(len(samples)) * samplePeriod}
	if preview {
		var text string
		var live bool
		if stream != nil && intact {
			text, live = stream.Preview()
		}
		if fresh && !live {
			ctx, cancel := context.WithTimeout(r.Context(), previewTranscribeTimeout)
			defer cancel()
			var err error
			text, err = speech.transcribe(ctx, backend, audio)
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, domain.ErrNoSpeech) {
				log.Printf("phone compute shared preview: %v", err)
			}
		}
		return map[string]any{"ok": true, "text": text, "rms": level, "active": active}, 200
	}
	if stream != nil {
		defer stream.Cancel()
		if intact {
			req.SharedStream = stream
		}
	}
	if len(samples) == 0 {
		return nil, http.StatusBadRequest
	}
	ctx, cancel := context.WithTimeout(r.Context(), 85*time.Second)
	defer cancel()
	req.Audio, req.AppName, req.Scene = &audio, "Mypeless Keyboard", "auto"
	result, err := backend.RemoteCompute(ctx, req)
	if err != nil {
		return nil, http.StatusBadGateway
	}
	return map[string]any{
		"ok": true, "text": result.FinalText,
		"rawText": result.RawText, "aiModel": result.AIModel, "polished": result.Polished,
	}, 200
}

type watchStreamResultMessage struct {
	Type string `json:"type"`
	computeInjectResponse
}

func buildWatchStreamResult(res domain.ComputeResult, outcome domain.RemoteInjectOutcome, err error, started time.Time) watchStreamResultMessage {
	elapsed := time.Since(started).Milliseconds()
	if err != nil {
		code := "stt_failed"
		switch {
		case errors.Is(err, domain.ErrNoSpeech):
			code = "no_speech"
		case errors.Is(err, context.Canceled):
			code = "cancelled"
		case errors.Is(err, errRemoteDisabled), errors.Is(err, domain.ErrPermissionRequired), errors.Is(err, domain.ErrInvalidConfig):
			_, code = injectErrorResponse(err)
		}
		return watchStreamResultMessage{
			Type: "result",
			computeInjectResponse: computeInjectResponse{
				ComputeResult: res,
				OK:            false,
				Injected:      false,
				Copied:        false,
				Error:         code,
				ElapsedMS:     elapsed,
			},
		}
	}
	if outcome.Injected {
		return watchStreamResultMessage{
			Type: "result",
			computeInjectResponse: computeInjectResponse{
				ComputeResult: res,
				OK:            true,
				Injected:      true,
				Copied:        false,
				ElapsedMS:     elapsed,
			},
		}
	}
	if outcome.Copied {
		return watchStreamResultMessage{
			Type: "result",
			computeInjectResponse: computeInjectResponse{
				ComputeResult: res,
				OK:            true,
				Injected:      false,
				Copied:        true,
				ElapsedMS:     elapsed,
			},
		}
	}
	_, code := injectErrorResponse(outcome.Err)
	return watchStreamResultMessage{
		Type: "result",
		computeInjectResponse: computeInjectResponse{
			ComputeResult: res,
			OK:            false,
			Injected:      false,
			Copied:        false,
			Error:         code,
			ElapsedMS:     elapsed,
		},
	}
}

func decodePCMBuffer(data []byte, format domain.AudioFormat) *domain.AudioBuffer {
	channels := format.Channels
	rate := format.SampleRate
	if rate < 8000 || rate > 192000 || channels < 1 || channels > 2 || len(data) == 0 || len(data)%(2*channels) != 0 {
		return nil
	}
	samples := make([]float32, len(data)/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(data[i*2:]))) / 32768
	}
	return &domain.AudioBuffer{
		Format:   format,
		Samples:  samples,
		Duration: time.Duration(len(samples)/channels) * time.Second / time.Duration(rate),
	}
}

func (s *Service) handleWatchStream(
	room *pairing,
	backend ComputeBackend,
	dedup *watchSessionDedup,
	w http.ResponseWriter,
	r *http.Request,
	started time.Time,
) {
	out := json.NewEncoder(w)
	fail := func(status int, code string) {
		w.WriteHeader(status)
		_ = out.Encode(map[string]any{"ok": false, "error": code})
	}
	if r.Method != http.MethodGet {
		fail(http.StatusMethodNotAllowed, http.StatusText(http.StatusMethodNotAllowed))
		return
	}
	query := r.URL.Query()
	sampleRate := 16000
	if raw := strings.TrimSpace(query.Get("sampleRate")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 8000 || v > 192000 {
			fail(http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
			return
		}
		sampleRate = v
	}
	channels := 1
	if raw := strings.TrimSpace(query.Get("channels")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 2 {
			fail(http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
			return
		}
		channels = v
	}
	scene := strings.TrimSpace(query.Get("scene"))
	switch scene {
	case "", "auto", "chat", "code":
	default:
		fail(http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
		return
	}
	skip := strings.TrimSpace(query.Get("skipPolish"))
	if skip != "" && skip != "true" && skip != "false" {
		fail(http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
		return
	}
	if _, err := s.checkRemoteInject(); err != nil {
		status, code := injectErrorResponse(err)
		fail(status, code)
		return
	}

	deviceName := strings.TrimSpace(query.Get("deviceName"))
	if deviceName == "" {
		deviceName = "Apple Watch"
	}
	appName := strings.TrimSpace(query.Get("appName"))
	if appName == "" {
		appName = "Mypeless Watch"
	}
	req := domain.ComputeRequest{
		SessionID:  strings.TrimSpace(query.Get("sessionId")),
		DeviceName: deviceName,
		AppName:    appName,
		Scene:      scene,
		SkipPolish: skip == "true",
	}
	audioFormat := domain.AudioFormat{SampleRate: sampleRate, Channels: channels}

	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(256 << 10)

	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		payload, mErr := json.Marshal(v)
		if mErr != nil {
			return mErr
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wcancel := context.WithTimeout(room.ctx, 3*time.Second)
		defer wcancel()
		return ws.Write(wctx, websocket.MessageText, payload)
	}

	// If this sessionId already committed (e.g. reconnect after drop), return cached result immediately.
	if cached, ok := dedup.peekCommitted(req.SessionID); ok {
		_ = writeJSON(buildWatchStreamResult(cached.result, cached.outcome, nil, started))
		_ = ws.Close(websocket.StatusNormalClosure, "done")
		return
	}

	streamCtx, cancelStream := context.WithCancel(room.ctx)
	chunks := make(chan []byte, 256)
	var chunksClosed bool
	closeChunks := func() {
		if !chunksClosed {
			chunksClosed = true
			close(chunks)
		}
	}

	partialCh := make(chan string, 1)
	partialStop := make(chan struct{})
	partialDone := make(chan struct{})
	var partialsStopped bool
	stopPartials := func() {
		if !partialsStopped {
			partialsStopped = true
			close(partialStop)
			<-partialDone
		}
	}
	go func() {
		defer close(partialDone)
		for {
			select {
			case <-partialStop:
				return
			case text := <-partialCh:
				_ = writeJSON(map[string]any{"type": "partial", "text": text})
			}
		}
	}()
	emitPartial := func(text string) {
		select {
		case partialCh <- text:
		default:
			select {
			case <-partialCh:
			default:
			}
			select {
			case partialCh <- text:
			default:
			}
		}
	}

	var (
		backendRes  domain.ComputeResult
		backendOut  domain.RemoteInjectOutcome
		backendErr  error
		backendDone = make(chan struct{})
	)
	go func() {
		defer close(backendDone)
		if sb, ok := backend.(RemoteStreamBackend); ok {
			backendRes, backendOut, backendErr = sb.RunRemoteStream(
				streamCtx,
				req,
				audioFormat,
				chunks,
				emitPartial,
				s.injectRemoteTextResult,
			)
			return
		}
		// Fallback for mock ComputeBackend implementations that do not implement RemoteStreamBackend.
		var rawPCM []byte
	collect:
		for {
			select {
			case <-streamCtx.Done():
				backendErr = streamCtx.Err()
				return
			case frame, ok := <-chunks:
				if !ok {
					break collect
				}
				if len(rawPCM)+len(frame) <= computeLimit {
					rawPCM = append(rawPCM, frame...)
				}
			}
		}
		if streamCtx.Err() != nil {
			backendErr = streamCtx.Err()
			return
		}
		audio := decodePCMBuffer(rawPCM, audioFormat)
		if audio == nil {
			logComputeNoSpeech("/api/compute/watch-stream", req, nil, false)
			backendErr = domain.ErrNoSpeech
			return
		}
		reqCopy := req
		reqCopy.Audio = audio
		if injectBackend, ok := backend.(RemoteInjectBackend); ok {
			backendRes, backendOut, backendErr = injectBackend.RemoteComputeWithInject(streamCtx, reqCopy, s.injectRemoteTextResult)
			return
		}
		res, runErr := backend.RemoteCompute(streamCtx, reqCopy)
		if runErr == nil && strings.TrimSpace(res.FinalText) == "" {
			logComputeNoSpeech("/api/compute/watch-stream", reqCopy, audio, false)
			runErr = domain.ErrNoSpeech
		}
		var outOutcome domain.RemoteInjectOutcome
		if runErr == nil {
			injectRes, injectErr := s.injectRemoteTextResult(streamCtx, res.FinalText)
			if injectErr == nil && (injectRes.Status == domain.OutputFailed || injectRes.Status == domain.OutputPartial) {
				injectErr = errors.New("text output failed")
			}
			switch {
			case injectErr == nil:
				outOutcome.Injected = true
			case errors.Is(injectErr, errRemoteDisabled) || errors.Is(injectErr, domain.ErrPermissionRequired) || errors.Is(injectErr, domain.ErrInvalidConfig):
				outOutcome.Err = injectErr
			default:
				outOutcome.Err = injectErr
				if injectRes.Status == domain.OutputCopied {
					outOutcome.Copied = true
				} else if !errors.Is(injectErr, domain.ErrSecureField) {
					outOutcome.Copied = s.copyRemoteFallback(streamCtx, res.FinalText)
				}
			}
		}
		backendRes, backendOut, backendErr = res, outOutcome, runErr
	}()

	type wsFrame struct {
		msgType websocket.MessageType
		data    []byte
	}
	readCtx, cancelRead := context.WithCancel(room.ctx)
	incoming := make(chan wsFrame, 8)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer close(incoming)
		for {
			msgType, data, rErr := ws.Read(readCtx)
			if rErr != nil {
				return
			}
			select {
			case incoming <- wsFrame{msgType: msgType, data: data}:
			case <-readCtx.Done():
				return
			}
		}
	}()

	cleanupWS := func(normal bool) {
		cancelRead()
		if normal {
			_ = ws.Close(websocket.StatusNormalClosure, "done")
		} else {
			_ = ws.CloseNow()
		}
		<-readDone
	}

	if err := writeJSON(map[string]any{"type": "ready", "sessionId": req.SessionID}); err != nil {
		cancelStream()
		closeChunks()
		<-backendDone
		stopPartials()
		cleanupWS(false)
		return
	}

	idle := time.NewTimer(watchStreamIdleTimeout)
	defer idle.Stop()
	maxListen := time.NewTimer(watchStreamMaxListenTime)
	defer maxListen.Stop()

	totalBytes := 0
	stoppedByClient := false

listenLoop:
	for {
		select {
		case <-room.ctx.Done():
			break listenLoop
		case <-idle.C:
			break listenLoop
		case <-maxListen.C:
			break listenLoop
		case <-backendDone:
			// Backend terminated while still listening (e.g. desktop user pressed Esc / clicked Cancel, or startup error).
			stopPartials()
			if errors.Is(backendErr, context.Canceled) {
				_ = writeJSON(map[string]any{"type": "cancelled"})
			} else {
				_ = writeJSON(buildWatchStreamResult(backendRes, backendOut, backendErr, started))
			}
			cancelStream()
			closeChunks()
			cleanupWS(true)
			return
		case frame, ok := <-incoming:
			if !ok {
				// Unexpected disconnect before client sent "stop" -> silent cancel.
				break listenLoop
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(watchStreamIdleTimeout)

			switch frame.msgType {
			case websocket.MessageBinary:
				if len(frame.data) == 0 || len(frame.data)%(2*channels) != 0 {
					continue
				}
				if totalBytes+len(frame.data) > computeLimit {
					continue
				}
				totalBytes += len(frame.data)
				select {
				case chunks <- frame.data:
				case <-streamCtx.Done():
				case <-backendDone:
				}
			case websocket.MessageText:
				var ctrl struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(frame.data, &ctrl) != nil {
					continue
				}
				switch ctrl.Type {
				case "ping":
					_ = writeJSON(map[string]any{"type": "pong"})
				case "cancel":
					cancelStream()
					closeChunks()
					<-backendDone
					stopPartials()
					_ = writeJSON(map[string]any{"type": "cancelled"})
					cleanupWS(true)
					return
				case "stop":
					stoppedByClient = true
					break listenLoop
				}
			}
		}
	}

	if !stoppedByClient {
		cancelStream()
		closeChunks()
		<-backendDone
		stopPartials()
		cleanupWS(false)
		return
	}

	// Client sent "stop": stop forwarding partials, guard finalization with sessionId dedup,
	// and keep finalization decoupled from WS socket drops so text still injects cleanly.
	stopPartials()

	entry, leader := dedup.begin(req.SessionID)
	if leader {
		closeChunks()
		stopTimer := time.AfterFunc(85*time.Second, cancelStream)
		finalDone := make(chan struct{})
		go func() {
			defer close(finalDone)
			defer stopTimer.Stop()
			defer cancelStream()
			<-backendDone
			dedup.finish(req.SessionID, entry, backendRes, backendOut, backendErr)
		}()
		select {
		case <-finalDone:
			_ = writeJSON(buildWatchStreamResult(backendRes, backendOut, backendErr, started))
			cleanupWS(true)
		case <-readDone:
			// Client disconnected after "stop": finalization continues in background and populates dedup.
			cleanupWS(false)
		case <-room.ctx.Done():
			cleanupWS(false)
		}
		return
	}

	// Another request with the same sessionId is already finalizing or committed.
	cancelStream()
	closeChunks()
	go func() { <-backendDone }()

	select {
	case <-entry.done:
		var res domain.ComputeResult
		var outOutcome domain.RemoteInjectOutcome
		var resErr error
		if entry.committed {
			res, outOutcome, resErr = entry.result, entry.outcome, nil
		} else {
			res, outOutcome, resErr = entry.result, entry.outcome, entry.err
		}
		_ = writeJSON(buildWatchStreamResult(res, outOutcome, resErr, started))
		cleanupWS(true)
	case <-readDone:
		cleanupWS(false)
	case <-room.ctx.Done():
		cleanupWS(false)
	}
}
