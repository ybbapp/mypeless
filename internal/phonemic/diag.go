package phonemic

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

const (
	diagPacketSize          = 1152 // <= pion/sctp 1160B max payload (MTU 1191) to avoid 2x fragmentation
	diagMagicProbe0         = 0x4D // 'M'
	diagMagicProbe1         = 0x50 // 'P'
	diagMagicPing1          = 0x52 // 'R' (RTT echo ping/pong)
	diagMinDurationSec      = 1
	diagDefaultDuration     = 2
	diagMaxDurationSec      = 5
	diagMaxSteps            = 8
	diagMaxStepMbps         = 160
	diagDCMaxBytes          = 128 << 20 // 128 MiB hard cap for WebRTC diag channel (120M x 5s)
	diagHTTPMaxBytes        = 1 << 30   // 1 GiB hard cap for HTTP speedtest (bounded by 5s deadline)
	diagDCBufferedCap       = 1 << 20   // 1 MiB SCTP send buffer backpressure ceiling
	diagHTTPChunkSize       = 256 << 10 // 256 KiB write chunks for HTTP speedtest
	diagHTTPMaxStreams      = 4         // max concurrent HTTP speedtest streams per testId
	diagPacingBurstSec      = 0.0015    // 1.5ms fine-grained pacing window to avoid 5ms bursts
	diagDoneRetransmitCount = 3
	diagDoneRetransmitGap   = 20 * time.Millisecond
)

var (
	diagDefaultStepsMbps = []int{10, 20, 35, 60, 90, 120}
	diagHTTPStaticChunk  = makeDiagChunk(diagHTTPChunkSize)
	diagHTTPMaxBytesHook = int64(diagHTTPMaxBytes)

	diagSlotsMu sync.Mutex
	diagSlots   = map[*Service]*diagSlot{}
)

type diagSlot struct {
	id        string
	cancel    context.CancelFunc
	multiHTTP bool
	leases    map[*diagHTTPLease]context.CancelFunc
}

type diagHTTPLease struct {
	slot *diagSlot
}

func makeDiagChunk(size int) []byte {
	buf := make([]byte, size)
	for i := range buf {
		buf[i] = byte((i*31 + 17) & 0xff)
	}
	return buf
}

func (s *Service) acquireDiagSlot(id string, cancel context.CancelFunc) (*diagSlot, bool) {
	diagSlotsMu.Lock()
	defer diagSlotsMu.Unlock()
	if _, busy := diagSlots[s]; busy {
		return nil, false
	}
	slot := &diagSlot{id: id, cancel: cancel}
	diagSlots[s] = slot
	return slot, true
}

func (s *Service) releaseDiagSlot(slot *diagSlot) {
	if slot == nil {
		return
	}
	diagSlotsMu.Lock()
	if diagSlots[s] == slot {
		delete(diagSlots, s)
	}
	diagSlotsMu.Unlock()
}

func (s *Service) acquireHTTPDiagLease(testID string, cancel context.CancelFunc) (*diagHTTPLease, bool) {
	diagSlotsMu.Lock()
	defer diagSlotsMu.Unlock()
	if existing, busy := diagSlots[s]; busy {
		if !existing.multiHTTP || existing.id != testID || len(existing.leases) >= diagHTTPMaxStreams {
			return nil, false
		}
		lease := &diagHTTPLease{slot: existing}
		existing.leases[lease] = cancel
		return lease, true
	}
	slot := &diagSlot{
		id:        testID,
		multiHTTP: true,
		leases:    make(map[*diagHTTPLease]context.CancelFunc, diagHTTPMaxStreams),
	}
	lease := &diagHTTPLease{slot: slot}
	slot.leases[lease] = cancel
	diagSlots[s] = slot
	return lease, true
}

func (s *Service) releaseHTTPDiagLease(lease *diagHTTPLease) {
	if lease == nil || lease.slot == nil {
		return
	}
	diagSlotsMu.Lock()
	slot := lease.slot
	delete(slot.leases, lease)
	if len(slot.leases) == 0 && diagSlots[s] == slot {
		delete(diagSlots, s)
	}
	diagSlotsMu.Unlock()
}

func (s *Service) cancelDiagSlot(id string) {
	diagSlotsMu.Lock()
	slot := diagSlots[s]
	var cancels []context.CancelFunc
	if slot != nil && (id == "" || slot.id == id) {
		if slot.cancel != nil {
			cancels = append(cancels, slot.cancel)
		}
		for _, fn := range slot.leases {
			if fn != nil {
				cancels = append(cancels, fn)
			}
		}
	}
	diagSlotsMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (s *Service) isScreenActive() bool {
	s.mu.Lock()
	sharing := s.state.ScreenSharing
	s.mu.Unlock()
	if sharing {
		return true
	}
	s.remote.mu.Lock()
	running := s.remote.screen.running() || s.remote.screen.cancel != nil
	s.remote.mu.Unlock()
	return running
}

func (s *Service) isDiagAuthorized(room *pairing, p *peer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.room == room && room != nil && p != nil && room.peers[p.clientID] == p && room.controller == p
}

type diagControlMsg struct {
	Type        string `json:"type"`
	ID          string `json:"id,omitempty"`
	Mode        string `json:"mode,omitempty"`
	DurationSec int    `json:"durationSec,omitempty"`
	StepsMbps   []int  `json:"stepsMbps,omitempty"`
}

type diagStepSummary struct {
	Mbps        int   `json:"mbps"`
	SentPackets int   `json:"sentPackets"`
	SentBytes   int64 `json:"sentBytes"`
}

type diagDoneMsg struct {
	Type        string            `json:"type"`
	ID          string            `json:"id"`
	SentPackets int               `json:"sentPackets"`
	SentBytes   int64             `json:"sentBytes"`
	ElapsedMs   int64             `json:"elapsedMs"`
	Steps       []diagStepSummary `json:"steps,omitempty"`
}

func sendDiagError(dc *webrtc.DataChannel, id, code string) {
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload := map[string]string{"type": "diag-error", "code": code}
	if id != "" {
		payload["id"] = id
	}
	if data, err := json.Marshal(payload); err == nil {
		_ = dc.SendText(string(data))
	}
}

func normalizeDiagDuration(sec int) int {
	if sec <= 0 {
		return diagDefaultDuration
	}
	if sec < diagMinDurationSec {
		return diagMinDurationSec
	}
	if sec > diagMaxDurationSec {
		return diagMaxDurationSec
	}
	return sec
}

func normalizeDiagSteps(raw []int) []int {
	if len(raw) == 0 {
		out := make([]int, len(diagDefaultStepsMbps))
		copy(out, diagDefaultStepsMbps)
		return out
	}
	limit := min(len(raw), diagMaxSteps)
	out := make([]int, 0, limit)
	for i := 0; i < limit; i++ {
		v := raw[i]
		if v < 1 {
			v = 1
		}
		if v > diagMaxStepMbps {
			v = diagMaxStepMbps
		}
		out = append(out, v)
	}
	return out
}

func (s *Service) attachDiagChannel(room *pairing, p *peer, dc *webrtc.DataChannel) {
	if dc == nil {
		return
	}
	var closeMu sync.Mutex
	var activeCancel context.CancelFunc
	setActiveCancel := func(fn context.CancelFunc) {
		closeMu.Lock()
		activeCancel = fn
		closeMu.Unlock()
	}
	dc.OnClose(func() {
		closeMu.Lock()
		fn := activeCancel
		activeCancel = nil
		closeMu.Unlock()
		if fn != nil {
			fn()
		}
	})
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if !s.isDiagAuthorized(room, p) {
			if msg.IsString {
				sendDiagError(dc, "", "not_controller")
			}
			return
		}
		// Binary RTT echo ping: 16B packet starting with "MR" echoed immediately.
		if !msg.IsString {
			if len(msg.Data) >= 16 && len(msg.Data) <= 64 && msg.Data[0] == diagMagicProbe0 && msg.Data[1] == diagMagicPing1 {
				if dc.ReadyState() == webrtc.DataChannelStateOpen {
					_ = dc.Send(msg.Data)
				}
			}
			return
		}
		if len(msg.Data) > 2048 {
			return
		}
		var cmd diagControlMsg
		if json.Unmarshal(msg.Data, &cmd) != nil {
			return
		}
		switch cmd.Type {
		case "speedtest-stop":
			s.cancelDiagSlot(cmd.ID)
		case "speedtest-start":
			if s.isScreenActive() {
				sendDiagError(dc, cmd.ID, "screen_active")
				return
			}
			durSec := normalizeDiagDuration(cmd.DurationSec)
			steps := normalizeDiagSteps(cmd.StepsMbps)
			ctx, cancel := context.WithTimeout(p.ctx, time.Duration(durSec)*time.Second+500*time.Millisecond)
			slot, ok := s.acquireDiagSlot(cmd.ID, cancel)
			if !ok {
				cancel()
				sendDiagError(dc, cmd.ID, "busy")
				return
			}
			setActiveCancel(cancel)
			go func() {
				defer func() {
					cancel()
					setActiveCancel(nil)
					s.releaseDiagSlot(slot)
				}()
				getCtrlDC := func() *webrtc.DataChannel {
					s.mu.Lock()
					defer s.mu.Unlock()
					if s.room == room && p != nil {
						return p.control
					}
					return nil
				}
				runDiagLadder(ctx, dc, getCtrlDC, cmd.ID, time.Duration(durSec)*time.Second, steps)
			}()
		}
	})
}

func runDiagLadder(ctx context.Context, dc *webrtc.DataChannel, getCtrlDC func() *webrtc.DataChannel, id string, totalDur time.Duration, steps []int) {
	if len(steps) == 0 || dc == nil {
		return
	}
	started := time.Now()
	stepDur := totalDur / time.Duration(len(steps))
	if stepDur < 50*time.Millisecond {
		stepDur = 50 * time.Millisecond
	}
	buf := make([]byte, diagPacketSize)
	buf[0] = diagMagicProbe0
	buf[1] = diagMagicProbe1
	for i := 16; i < len(buf); i++ {
		buf[i] = byte(i & 0xff)
	}
	var totalPackets int
	var totalBytes int64
	var seq uint32
	summaries := make([]diagStepSummary, len(steps))
	pacingTimer := time.NewTimer(time.Hour)
	pacingTimer.Stop()
	defer pacingTimer.Stop()
	waitFor := func(d time.Duration) {
		if d <= 0 {
			return
		}
		if !pacingTimer.Stop() {
			select {
			case <-pacingTimer.C:
			default:
			}
		}
		pacingTimer.Reset(d)
		select {
		case <-ctx.Done():
		case <-pacingTimer.C:
		}
	}

	for stepIdx, mbps := range steps {
		summaries[stepIdx].Mbps = mbps
		stepStart := time.Now()
		stepEnd := stepStart.Add(stepDur)
		bytesPerSec := float64(mbps) * 1_000_000.0 / 8.0
		var stepSentBytes int64
		var stepSentPackets int

		for {
			if ctx.Err() != nil || dc.ReadyState() != webrtc.DataChannelStateOpen || totalBytes >= diagDCMaxBytes {
				break
			}
			now := time.Now()
			if !now.Before(stepEnd) {
				break
			}
			if dc.BufferedAmount() >= diagDCBufferedCap {
				waitFor(time.Millisecond)
				continue
			}
			elapsed := now.Sub(stepStart).Seconds()
			allowedBytes := int64((elapsed + diagPacingBurstSec) * bytesPerSec)
			if stepSentBytes >= allowedBytes {
				waitBytes := float64(stepSentBytes) - elapsed*bytesPerSec
				sleepDur := time.Duration(waitBytes / bytesPerSec * float64(time.Second))
				if sleepDur < 500*time.Microsecond {
					sleepDur = 500 * time.Microsecond
				}
				if sleepDur > 2*time.Millisecond {
					sleepDur = 2 * time.Millisecond
				}
				if rem := stepEnd.Sub(now); sleepDur > rem {
					sleepDur = rem
				}
				waitFor(sleepDur)
				continue
			}
			seq++
			buf[2] = byte(stepIdx)
			buf[3] = 0
			binary.BigEndian.PutUint32(buf[4:8], seq)
			binary.BigEndian.PutUint64(buf[8:16], uint64(now.UnixMicro()))
			if err := dc.Send(buf); err != nil {
				break
			}
			stepSentPackets++
			stepSentBytes += int64(len(buf))
			totalPackets++
			totalBytes += int64(len(buf))
		}
		summaries[stepIdx].SentPackets = stepSentPackets
		summaries[stepIdx].SentBytes = stepSentBytes
		if ctx.Err() != nil || dc.ReadyState() != webrtc.DataChannelStateOpen || totalBytes >= diagDCMaxBytes {
			break
		}
	}

	done := diagDoneMsg{
		Type:        "speedtest-done",
		ID:          id,
		SentPackets: totalPackets,
		SentBytes:   totalBytes,
		ElapsedMs:   time.Since(started).Milliseconds(),
		Steps:       summaries,
	}
	data, err := json.Marshal(done)
	if err != nil {
		return
	}
	doneText := string(data)
	// Deliver completion reliably over the ordered control channel so high-loss
	// ladder steps never stall waiting for an unreliable speedtest-done packet.
	if getCtrlDC != nil {
		if ctrl := getCtrlDC(); ctrl != nil && ctrl.ReadyState() == webrtc.DataChannelStateOpen {
			_ = ctrl.SendText(doneText)
		}
	}
	// Also send 3 redundant copies on the diag channel for older clients that only
	// listen on "diag" and as backup; clients deduplicate idempotently by test ID.
	for attempt := 0; attempt < diagDoneRetransmitCount; attempt++ {
		if dc.ReadyState() != webrtc.DataChannelStateOpen {
			break
		}
		_ = dc.SendText(doneText)
		if attempt+1 >= diagDoneRetransmitCount || ctx.Err() != nil {
			break
		}
		waitFor(diagDoneRetransmitGap)
	}
}

func (s *Service) handleSpeedtestDown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusMethodNotAllowed)})
		return
	}
	if s.isScreenActive() {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "screen_active"})
		return
	}
	rawSec := strings.TrimSpace(r.URL.Query().Get("seconds"))
	if rawSec == "" {
		rawSec = strings.TrimSpace(r.URL.Query().Get("sec"))
	}
	sec := diagDefaultDuration
	if rawSec != "" {
		if parsed, err := strconv.Atoi(rawSec); err == nil {
			sec = parsed
		}
	}
	sec = normalizeDiagDuration(sec)

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(sec)*time.Second)
	defer cancel()
	testID := strings.TrimSpace(r.URL.Query().Get("testId"))
	if len(testID) > 64 {
		testID = testID[:64]
	}
	if testID != "" {
		lease, ok := s.acquireHTTPDiagLease(testID, cancel)
		if !ok {
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "busy"})
			return
		}
		defer s.releaseHTTPDiagLease(lease)
	} else {
		slot, ok := s.acquireDiagSlot("http-down", cancel)
		if !ok {
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "busy"})
			return
		}
		defer s.releaseDiagSlot(slot)
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	deadline := time.Now().Add(time.Duration(sec) * time.Second)
	maxBytes := diagHTTPMaxBytesHook
	if maxBytes <= 0 || maxBytes > diagHTTPMaxBytes {
		maxBytes = diagHTTPMaxBytes
	}
	var written int64
	for written < maxBytes && ctx.Err() == nil && time.Now().Before(deadline) {
		chunk := diagHTTPStaticChunk
		if rem := maxBytes - written; int64(len(chunk)) > rem {
			chunk = chunk[:rem]
		}
		n, err := w.Write(chunk)
		written += int64(n)
		if err != nil {
			return
		}
	}
}
