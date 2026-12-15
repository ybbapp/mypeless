package phonemic

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const computeLimit = 15 << 20

type ComputeBackend interface {
	ComputeInfo() (domain.STTProvider, bool)
	RemoteCompute(context.Context, domain.ComputeRequest) (domain.ComputeResult, error)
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
	s.mu.Lock()
	room.computePort = listener.Addr().(*net.TCPAddr).Port
	s.mu.Unlock()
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
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if server.Shutdown(ctx) != nil {
			_ = server.Close()
		}
	}
}

func (s *Service) computeHandler(room *pairing, backend ComputeBackend) http.Handler {
	slots := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		out := json.NewEncoder(w)
		fail := func(status int) {
			w.WriteHeader(status)
			_ = out.Encode(map[string]any{"ok": false, "error": http.StatusText(status)})
		}
		s.mu.Lock()
		token, host, version := s.state.DeviceID, s.state.HostName, s.appVersion
		active := room != nil && s.room == room && room.ctx.Err() == nil && token != ""
		device := s.access.find(r.Header.Get("X-Mypeless-Device-ID"))
		blocked := device != nil && device.Status == Blocked
		s.mu.Unlock()
		digest := sha256.Sum256([]byte("mypeless-compute-v1:" + token))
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
			engine, enabled := backend.ComputeInfo()
			_ = out.Encode(map[string]any{"ok": true, "hostName": host, "os": runtime.GOOS, "version": version, "sttEngine": engine, "aiEnabled": enabled})
			return
		}
		if r.URL.Path != "/api/compute/dictate" && r.URL.Path != "/api/compute/polish" {
			fail(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPost {
			fail(http.StatusMethodNotAllowed)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			fail(http.StatusTooManyRequests)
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
		if r.URL.Path == "/api/compute/polish" {
			if json.Unmarshal(data, &req) != nil || strings.TrimSpace(req.Text) == "" {
				fail(http.StatusBadRequest)
				return
			}
		} else {
			query := r.URL.Query()
			format := query.Get("format")
			if format == "" {
				media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
				format = map[string]string{"audio/pcm": "pcm16", "audio/wav": "wav"}[media]
			}
			req.Audio = computeAudio(data, format)
			req.AppName, req.DeviceName, req.Scene = query.Get("appName"), query.Get("deviceName"), query.Get("scene")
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
		ctx, cancel := context.WithTimeout(r.Context(), 85*time.Second)
		defer cancel()
		result, err := backend.RemoteCompute(ctx, req)
		if err != nil {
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
