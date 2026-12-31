package phonemic

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"sync"
	"weak"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	imePredictBodyLimit     = 4 << 10 // 4 KiB
	imePredictMaxConcurrent = 2
)

var (
	imePredictSlotsMu sync.Mutex
	imePredictSlots   = make(map[weak.Pointer[Service]]chan struct{})
)

func (s *Service) imePredictLimiter() chan struct{} {
	if s == nil {
		return nil
	}
	wp := weak.Make(s)
	imePredictSlotsMu.Lock()
	defer imePredictSlotsMu.Unlock()
	if slots, ok := imePredictSlots[wp]; ok {
		return slots
	}
	slots := make(chan struct{}, imePredictMaxConcurrent)
	imePredictSlots[wp] = slots
	runtime.AddCleanup(s, func(key weak.Pointer[Service]) {
		imePredictSlotsMu.Lock()
		delete(imePredictSlots, key)
		imePredictSlotsMu.Unlock()
	}, wp)
	return slots
}

func canServeIMEPredictBackend(backend ComputeBackend) bool {
	if backend == nil {
		return false
	}
	pb, ok := backend.(domain.IMEPredictBackend)
	return ok && pb != nil && pb.CanIMEPredict()
}

// canServeIMEPredict reports whether this service's configured compute backend
// supports fast non-Codex IME sentence candidate prediction.
func (s *Service) canServeIMEPredict() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	backend := s.compute
	s.mu.Unlock()
	return canServeIMEPredictBackend(backend)
}

func writeIMEPredictError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": code})
}

// handleIMEPredict serves POST /api/compute/ime/predict using s.compute.
func (s *Service) handleIMEPredict(w http.ResponseWriter, r *http.Request) {
	var backend ComputeBackend
	if s != nil {
		s.mu.Lock()
		backend = s.compute
		s.mu.Unlock()
	}
	s.handleIMEPredictWithBackend(backend, w, r)
}

func (s *Service) handleIMEPredictWithBackend(backend ComputeBackend, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeIMEPredictError(w, http.StatusMethodNotAllowed, http.StatusText(http.StatusMethodNotAllowed))
		return
	}
	if r.ContentLength > imePredictBodyLimit {
		writeIMEPredictError(w, http.StatusRequestEntityTooLarge, http.StatusText(http.StatusRequestEntityTooLarge))
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, imePredictBodyLimit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeIMEPredictError(w, http.StatusRequestEntityTooLarge, http.StatusText(http.StatusRequestEntityTooLarge))
		return
	}
	if err != nil {
		writeIMEPredictError(w, http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
		return
	}

	var req domain.IMEPredictRequest
	if err := json.Unmarshal(data, &req); err != nil {
		writeIMEPredictError(w, http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
		return
	}
	if err := domain.ValidateAndNormalizeIMEPredictRequest(&req); err != nil {
		writeIMEPredictError(w, http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
		return
	}

	pb, ok := backend.(domain.IMEPredictBackend)
	if !ok || pb == nil || !pb.CanIMEPredict() {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	slots := s.imePredictLimiter()
	if slots != nil {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	resp, err := pb.PredictIMECandidate(r.Context(), req)
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !resp.OK || len(resp.Candidates) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}
