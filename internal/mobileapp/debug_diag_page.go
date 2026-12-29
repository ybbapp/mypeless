package mobileapp

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	diagChannelWebRTC = "webrtc"
	diagChannelHTTP   = "http"

	diagProtoMagic0     = 0x4D // 'M'
	diagProtoProbe1     = 0x50 // 'P'
	diagProtoPing1      = 0x52 // 'R'
	diagProbePacketSize = 1152 // <= pion/sctp 1160B max payload (MTU 1191)
	diagHTTPStreamCount = 4
	diagHTTPReadBufSize = 256 << 10
)

var diagLadderStepsMbps = []int{10, 20, 35, 60, 90, 120}

type diagIPProbe struct {
	IP         string
	Port       int
	Active     bool
	Online     bool
	Probing    bool
	SameSubnet bool
	Tailscale  bool
	RTTMs      float64
}

type speedTestStepResult struct {
	TargetMbps  int
	RecvMbps    float64
	SentPackets int
	RecvPackets int
	LossPct     float64
	Passed      bool
}

type speedTestResult struct {
	Channel       string // diagChannelWebRTC or diagChannelHTTP
	TargetIP      string
	DurationSec   int
	DownMbps      float64
	AvgRTTMs      float64
	P95RTTMs      float64
	JitterMs      float64
	LossPct       float64
	HasLoss       bool
	Steps         []speedTestStepResult
	CompletedAt   time.Time
	EffectiveMbps float64
}

type debugDiagState struct {
	channel        string
	durationSec    int
	selectedHTTP   string
	probingIPs     bool
	ipProbes       []diagIPProbe
	probeCancel    context.CancelFunc
	running        bool
	progressPct    int
	liveMbps       float64
	testCancel     context.CancelFunc
	lastResult     *speedTestResult
	lastError      string
	iceOverride    *icePairInfo
	runSpeedTestFn func(ctx context.Context, channel string, durSec int, targetIP string, onProgress func(int, float64)) (speedTestResult, error)
	probeIPsFn     func(ctx context.Context, cfg imeConfig, ips []string, activeIP string) []diagIPProbe
	httpTransport  http.RoundTripper
}

func (a *app) ensureDebugDiag() *debugDiagState {
	if a.desktop.debugDiag == nil {
		a.desktop.debugDiag = &debugDiagState{
			channel:     diagChannelWebRTC,
			durationSec: 2,
		}
	}
	st := a.desktop.debugDiag
	if st.channel != diagChannelHTTP {
		st.channel = diagChannelWebRTC
	}
	if st.durationSec != 5 {
		st.durationSec = 2
	}
	return st
}

func (a *app) openDebugDiagPage() {
	if !a.screenDiagnosticsAllowed() {
		return
	}
	a.closeScreen()
	st := a.ensureDebugDiag()
	a.desktop.debugDiagOpen = true
	st.lastError = ""
	a.refreshDebugDiagIPs()
	a.refresh()
}

func (a *app) closeDebugDiagPage() {
	if a == nil {
		return
	}
	if st := a.desktop.debugDiag; st != nil {
		if st.testCancel != nil {
			st.testCancel()
			st.testCancel = nil
		}
		if st.probeCancel != nil {
			st.probeCancel()
			st.probeCancel = nil
		}
		st.running = false
		st.probingIPs = false
	}
	if a.desktop.debugDiagOpen {
		a.desktop.debugDiagOpen = false
		a.refresh()
	}
}

func (a *app) debugDiagHostInfo() (hostName, activeIP string, cfg imeConfig, ips []string) {
	link := a.currentRoomLink()
	if link == "" && len(a.recent) > 0 {
		link = a.preferredHostLink()
		if link == "" {
			link = a.recent[0]
		}
	}
	if link != "" {
		cfg = a.computeHost(link)
	}
	hostName = strings.TrimSpace(a.info.HostName)
	if hostName == "" && link != "" {
		hostName = strings.TrimSpace(a.hostsMeta[link].HostName)
	}
	if hostName == "" {
		hostName = strings.TrimSpace(cfg.HostName)
	}
	activeIP = strings.TrimSpace(a.info.ConnectedIP)
	if activeIP == "" && a.peer != nil {
		if pair := a.peer.iceCandidatePairInfo(); pair.Available && pair.RemoteIP != "" {
			activeIP = pair.RemoteIP
		}
	}
	if activeIP == "" && link != "" {
		if route, ok := a.found[link]; ok && route.online && route.bestIP != "" {
			activeIP = route.bestIP
		}
	}
	if activeIP == "" {
		activeIP = strings.TrimSpace(cfg.IP)
	}

	var incoming []string
	incoming = append(incoming, a.info.LocalIPs...)
	incoming = append(incoming, a.room.lanIPs...)
	incoming = append(incoming, cfg.IPs...)
	for _, dev := range a.lan.devices {
		if dev.IP != "" && (hostName == "" || strings.EqualFold(strings.TrimSpace(dev.Host), hostName) || a.lan.pairedLinks[dev.ID] == link) {
			incoming = append(incoming, dev.IP)
		}
	}
	ips = mergeLocalIPs(activeIP, incoming, nil)
	if cfg.ComputePort == 0 {
		cfg.ComputePort = computePort(a.info.ComputePort)
	}
	if cfg.ComputeToken == "" && a.room.code != "" {
		cfg.ComputeToken = computeToken(a.room.code)
	}
	return hostName, activeIP, cfg, ips
}

func (a *app) refreshDebugDiagIPs() {
	st := a.ensureDebugDiag()
	if st.probeCancel != nil {
		st.probeCancel()
		st.probeCancel = nil
	}
	_, activeIP, cfg, ips := a.debugDiagHostInfo()
	if len(ips) == 0 {
		st.ipProbes = nil
		st.probingIPs = false
		return
	}
	networks, _ := net.InterfaceAddrs()
	initial := make([]diagIPProbe, 0, len(ips))
	for _, ip := range ips {
		parsed := net.ParseIP(ip)
		initial = append(initial, diagIPProbe{
			IP:         ip,
			Port:       computePort(cfg.ComputePort),
			Active:     ip == activeIP,
			Probing:    true,
			SameSubnet: isSameSubnetWithAddrs(ip, networks),
			Tailscale:  parsed != nil && isCGNATIP(parsed),
		})
	}
	st.ipProbes = initial
	st.probingIPs = true
	if st.selectedHTTP == "" || !slices.Contains(ips, st.selectedHTTP) {
		st.selectedHTTP = activeIP
		if st.selectedHTTP == "" && len(ips) > 0 {
			st.selectedHTTP = ips[0]
		}
	}

	if st.probeIPsFn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		st.probeCancel = cancel
		if a.window == nil {
			probed := st.probeIPsFn(ctx, cfg, ips, activeIP)
			cancel()
			st.probeCancel = nil
			st.ipProbes = probed
			st.probingIPs = false
			return
		}
		go func() {
			defer cancel()
			probed := st.probeIPsFn(ctx, cfg, ips, activeIP)
			a.window.Update(func() {
				if !a.desktop.debugDiagOpen {
					return
				}
				st.probeCancel = nil
				st.ipProbes = probed
				st.probingIPs = false
				a.refresh()
			})
		}()
		return
	}

	if a.window == nil || cfg.ComputeToken == "" {
		// Headless test without custom probe hook: mark static discovery entries.
		for i := range st.ipProbes {
			st.ipProbes[i].Probing = false
		}
		st.probingIPs = false
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	st.probeCancel = cancel
	transport := st.httpTransport
	go func() {
		defer cancel()
		_ = cfg.identify()
		probed := probeHostIPsParallel(ctx, cfg, ips, activeIP, networks, transport)
		if ctx.Err() != nil {
			return
		}
		a.window.Update(func() {
			if !a.desktop.debugDiagOpen {
				return
			}
			st.ipProbes = probed
			st.probingIPs = false
			a.refresh()
		})
	}()
}

func probeHostIPsParallel(ctx context.Context, cfg imeConfig, ips []string, activeIP string, networks []net.Addr, transport http.RoundTripper) []diagIPProbe {
	out := make([]diagIPProbe, len(ips))
	var wg sync.WaitGroup
	for i, rawIP := range ips {
		ip := rawIP
		wg.Add(1)
		go func(idx int, targetIP string) {
			defer wg.Done()
			parsed := net.ParseIP(targetIP)
			entry := diagIPProbe{
				IP:         targetIP,
				Port:       computePort(cfg.ComputePort),
				Active:     targetIP == activeIP,
				SameSubnet: isSameSubnetWithAddrs(targetIP, networks),
				Tailscale:  parsed != nil && isCGNATIP(parsed),
			}
			addr := net.JoinHostPort(targetIP, strconv.Itoa(entry.Port))
			if verifyRoute(ctx, addr, cfg.ComputeToken, targetIP == activeIP, transport) {
				cand := cfg
				cand.IP = targetIP
				cand.ComputePort = entry.Port
				t0 := time.Now()
				if _, ok := pingOne(ctx, cand, transport); ok {
					entry.Online = true
					entry.RTTMs = float64(time.Since(t0).Microseconds()) / 1000.0
				}
			}
			out[idx] = entry
		}(i, ip)
	}
	wg.Wait()
	return out
}

func (a *app) startDebugSpeedTest(lang domain.Language) {
	st := a.ensureDebugDiag()
	if st.running {
		return
	}
	st.lastError = ""
	st.progressPct = 0
	st.liveMbps = 0

	_, activeIP, cfg, ips := a.debugDiagHostInfo()
	targetIP := strings.TrimSpace(st.selectedHTTP)
	if targetIP == "" {
		targetIP = activeIP
	}
	if targetIP == "" && len(ips) > 0 {
		targetIP = ips[0]
	}

	if st.runSpeedTestFn == nil {
		if st.channel == diagChannelWebRTC && (!a.connected || a.peer == nil || a.peer.pc == nil) {
			st.lastError = i18n.T(lang, "mobile.diag.errNotConnected")
			a.refresh()
			return
		}
		if st.channel == diagChannelHTTP && (targetIP == "" || cfg.ComputeToken == "") {
			st.lastError = i18n.T(lang, "mobile.diag.errNoTargetIP")
			a.refresh()
			return
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	st.testCancel = cancel
	st.running = true
	channel := st.channel
	durSec := st.durationSec
	peer := a.peer
	transport := st.httpTransport
	customRun := st.runSpeedTestFn

	finish := func(res speedTestResult, err error) {
		st.testCancel = nil
		st.running = false
		if err != nil {
			st.lastError = formatSpeedTestError(lang, err)
		} else {
			cp := res
			st.lastResult = &cp
			st.progressPct = 100
			st.liveMbps = res.DownMbps
			st.lastError = ""
		}
		a.refresh()
	}

	// In headless ui.Tester (window == nil), execute injected test runners
	// synchronously on the UI thread so reactive signals never race.
	if a.window == nil && customRun != nil {
		res, err := customRun(ctx, channel, durSec, targetIP, func(pct int, mbps float64) {
			st.progressPct = min(99, max(0, pct))
			st.liveMbps = mbps
		})
		cancel()
		finish(res, err)
		return
	}
	a.refresh()

	go func() {
		defer cancel()
		onProgress := func(pct int, mbps float64) {
			if a.window != nil {
				a.window.Update(func() {
					if st.running {
						st.progressPct = min(99, max(0, pct))
						st.liveMbps = mbps
						a.refresh()
					}
				})
			}
		}

		var res speedTestResult
		var err error
		if customRun != nil {
			res, err = customRun(ctx, channel, durSec, targetIP, onProgress)
		} else if channel == diagChannelWebRTC {
			res, err = runWebRTCLadderSpeedTest(ctx, peer, durSec, onProgress)
		} else {
			_ = cfg.identify()
			res, err = runHTTPRawSpeedTest(ctx, targetIP, computePort(cfg.ComputePort), cfg.ComputeToken, cfg.DeviceID, durSec, transport, onProgress)
		}

		if a.window != nil {
			a.window.Update(func() { finish(res, err) })
		}
	}()
}

func (a *app) stopDebugSpeedTest(lang domain.Language) {
	st := a.ensureDebugDiag()
	if st.testCancel != nil {
		st.testCancel()
		st.testCancel = nil
	}
	if st.running {
		st.running = false
		st.lastError = i18n.T(lang, "mobile.diag.errCanceled")
		a.refresh()
	}
}

var (
	errDiagScreenActive = errors.New("screen_active")
	errDiagBusy         = errors.New("busy")
	errDiagUnsupported  = errors.New("unsupported")
)

func formatSpeedTestError(lang domain.Language, err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return i18n.T(lang, "mobile.diag.errCanceled")
	case errors.Is(err, errDiagScreenActive):
		return i18n.T(lang, "mobile.diag.errScreenActive")
	case errors.Is(err, errDiagBusy):
		return i18n.T(lang, "mobile.diag.errBusy")
	case errors.Is(err, errDiagUnsupported):
		return i18n.T(lang, "mobile.diag.errUnsupported")
	default:
		return i18n.T(lang, "mobile.diag.errFailed", err.Error())
	}
}

func computeMeanP95(samples []float64) (avg, p95 float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	var sum float64
	for _, v := range sorted {
		sum += v
	}
	avg = sum / float64(len(sorted))
	idx := int(math.Ceil(0.95*float64(len(sorted)))) - 1
	idx = max(0, min(len(sorted)-1, idx))
	return avg, sorted[idx]
}

// runWebRTCLadderSpeedTest opens an unreliable unordered "diag" DataChannel
// on the active PeerConnection and runs a stepped downlink probe
// (10/20/35/60/90/120 Mbps) alongside 100ms "MR" RTT echo pings.
func runWebRTCLadderSpeedTest(ctx context.Context, peer *client, durSec int, onProgress func(int, float64)) (speedTestResult, error) {
	if peer == nil || peer.pc == nil {
		return speedTestResult{}, errors.New("webrtc unavailable")
	}
	if durSec != 5 {
		durSec = 2
	}
	dc, err := peer.pc.CreateDataChannel("diag", &webrtc.DataChannelInit{
		Ordered:        new(false),
		MaxRetransmits: new(uint16(0)),
	})
	if err != nil {
		return speedTestResult{}, err
	}
	defer func() { _ = dc.Close() }()

	openCh := make(chan struct{})
	var openOnce sync.Once
	dc.OnOpen(func() { openOnce.Do(func() { close(openCh) }) })

	type diagServerDone struct {
		Type        string `json:"type"`
		ID          string `json:"id"`
		SentPackets int    `json:"sentPackets"`
		SentBytes   int64  `json:"sentBytes"`
		ElapsedMs   int64  `json:"elapsedMs"`
		Steps       []struct {
			Mbps        int   `json:"mbps"`
			SentPackets int   `json:"sentPackets"`
			SentBytes   int64 `json:"sentBytes"`
		} `json:"steps"`
	}

	testID := fmt.Sprintf("st-%d", time.Now().UnixNano())
	ctrlDoneCh := make(chan []byte, 4)
	peer.registerDiagDone(testID, ctrlDoneCh)
	defer peer.unregisterDiagDone(testID)

	stepSlots := max(len(diagLadderStepsMbps), 8)
	var (
		mu          sync.Mutex
		stepRecv    = make([]int, stepSlots)
		stepBytes   = make([]int64, stepSlots)
		stepFirstAt = make([]time.Time, stepSlots)
		stepLastAt  = make([]time.Time, stepSlots)
		totalRecv   int
		totalBytes  int64
		maxSeq      uint32
		prevSendUs  int64
		prevRecvUs  int64
		hasTransit  bool
		jitterUs    float64
		rttSamples  []float64
		gotAnyProbe bool
	)
	doneCh := make(chan diagServerDone, 1)
	var doneOnce sync.Once
	acceptDone := func(raw []byte) {
		var done diagServerDone
		if json.Unmarshal(raw, &done) != nil {
			return
		}
		if done.ID != "" && done.ID != testID {
			return
		}
		doneOnce.Do(func() {
			doneCh <- done
		})
	}
	errCh := make(chan error, 1)

	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		now := time.Now()
		if !msg.IsString {
			// RTT echo pong ("MR")
			if len(msg.Data) >= 16 && msg.Data[0] == diagProtoMagic0 && msg.Data[1] == diagProtoPing1 {
				sentNs := int64(binary.BigEndian.Uint64(msg.Data[8:16]))
				if sentNs > 0 {
					rttMs := float64(now.UnixNano()-sentNs) / float64(time.Millisecond)
					if rttMs >= 0 && rttMs < 10_000 {
						mu.Lock()
						rttSamples = append(rttSamples, rttMs)
						mu.Unlock()
					}
				}
				return
			}
			// Probe packet ("MP")
			if len(msg.Data) >= 16 && msg.Data[0] == diagProtoMagic0 && msg.Data[1] == diagProtoProbe1 {
				stepIdx := int(msg.Data[2])
				seq := binary.BigEndian.Uint32(msg.Data[4:8])
				sendUs := int64(binary.BigEndian.Uint64(msg.Data[8:16]))
				recvUs := now.UnixMicro()

				mu.Lock()
				gotAnyProbe = true
				totalRecv++
				totalBytes += int64(len(msg.Data))
				if seq > maxSeq {
					maxSeq = seq
				}
				if stepIdx >= 0 && stepIdx < len(stepRecv) {
					stepRecv[stepIdx]++
					stepBytes[stepIdx] += int64(len(msg.Data))
					if stepFirstAt[stepIdx].IsZero() {
						stepFirstAt[stepIdx] = now
					}
					stepLastAt[stepIdx] = now
				}
				if hasTransit {
					d := float64((recvUs - prevRecvUs) - (sendUs - prevSendUs))
					if d < 0 {
						d = -d
					}
					jitterUs += (d - jitterUs) / 16.0
				}
				prevSendUs, prevRecvUs, hasTransit = sendUs, recvUs, true
				mu.Unlock()
			}
			return
		}
		var peek struct {
			Type string `json:"type"`
			Code string `json:"code"`
		}
		if json.Unmarshal(msg.Data, &peek) != nil {
			return
		}
		switch peek.Type {
		case "diag-error":
			var mapped error
			switch peek.Code {
			case "screen_active":
				mapped = errDiagScreenActive
			case "busy":
				mapped = errDiagBusy
			default:
				mapped = errors.New(peek.Code)
			}
			select {
			case errCh <- mapped:
			default:
			}
		case "speedtest-done":
			acceptDone(msg.Data)
		}
	})

	select {
	case <-openCh:
	case <-ctx.Done():
		return speedTestResult{}, ctx.Err()
	case <-time.After(2 * time.Second):
		return speedTestResult{}, errDiagUnsupported
	}

	startPayload, _ := json.Marshal(map[string]any{
		"type":        "speedtest-start",
		"id":          testID,
		"mode":        "ladder",
		"durationSec": durSec,
		"stepsMbps":   diagLadderStepsMbps,
	})
	if err := dc.SendText(string(startPayload)); err != nil {
		return speedTestResult{}, err
	}
	started := time.Now()
	totalDur := time.Duration(durSec) * time.Second

	// Send 16-byte "MR" RTT pings every 100ms while updating live progress.
	pingTicker := time.NewTicker(100 * time.Millisecond)
	defer pingTicker.Stop()
	noResponseTimer := time.NewTimer(1500 * time.Millisecond)
	defer noResponseTimer.Stop()
	hardTimeout := time.NewTimer(totalDur + 2500*time.Millisecond)
	defer hardTimeout.Stop()

	var pingSeq uint32
	pingBuf := make([]byte, 16)
	pingBuf[0], pingBuf[1] = diagProtoMagic0, diagProtoPing1
	var prevBytes int64
	prevTick := started

	var serverDone *diagServerDone
	for serverDone == nil {
		select {
		case <-ctx.Done():
			stopPayload, _ := json.Marshal(map[string]string{"type": "speedtest-stop", "id": testID})
			_ = dc.SendText(string(stopPayload))
			return speedTestResult{}, ctx.Err()
		case err := <-errCh:
			return speedTestResult{}, err
		case raw := <-ctrlDoneCh:
			acceptDone(raw)
		case done := <-doneCh:
			cp := done
			serverDone = &cp
		case <-noResponseTimer.C:
			mu.Lock()
			got := gotAnyProbe || len(rttSamples) > 0
			mu.Unlock()
			if !got {
				return speedTestResult{}, errDiagUnsupported
			}
		case <-hardTimeout.C:
			return speedTestResult{}, errors.New("timeout")
		case now := <-pingTicker.C:
			pingSeq++
			binary.BigEndian.PutUint32(pingBuf[4:8], pingSeq)
			binary.BigEndian.PutUint64(pingBuf[8:16], uint64(now.UnixNano()))
			_ = dc.Send(pingBuf)

			mu.Lock()
			curBytes := totalBytes
			mu.Unlock()
			dt := now.Sub(prevTick).Seconds()
			var liveMbps float64
			if dt > 0 {
				liveMbps = float64(curBytes-prevBytes) * 8.0 / (dt * 1_000_000.0)
			}
			prevBytes, prevTick = curBytes, now
			pct := int(now.Sub(started).Seconds() / totalDur.Seconds() * 100)
			if onProgress != nil {
				onProgress(min(99, max(1, pct)), liveMbps)
			}
		}
	}

	mu.Lock()
	defer mu.Unlock()

	avgRTT, p95RTT := computeMeanP95(rttSamples)
	jitterMs := jitterUs / 1000.0
	activeTargets := diagLadderStepsMbps
	if serverDone != nil && len(serverDone.Steps) > 0 {
		activeTargets = make([]int, len(serverDone.Steps))
		for i, s := range serverDone.Steps {
			activeTargets[i] = s.Mbps
		}
	}
	stepDurSec := float64(durSec) / float64(max(1, len(activeTargets)))

	steps := make([]speedTestStepResult, 0, len(activeTargets))
	var bestPassMbps float64
	var maxRecvMbps float64
	for i, targetMbps := range activeTargets {
		sentPkts := 0
		if serverDone != nil && i < len(serverDone.Steps) {
			sentPkts = serverDone.Steps[i].SentPackets
		}
		var recvPkts int
		var sBytes int64
		var dur float64
		if i < len(stepRecv) {
			recvPkts = stepRecv[i]
			sBytes = stepBytes[i]
			dur = stepLastAt[i].Sub(stepFirstAt[i]).Seconds()
		}
		if dur < stepDurSec*0.5 {
			dur = stepDurSec
		}
		recvMbps := 0.0
		if dur > 0 {
			recvMbps = float64(sBytes) * 8.0 / (dur * 1_000_000.0)
		}
		if recvMbps > maxRecvMbps {
			maxRecvMbps = recvMbps
		}
		lossPct := 0.0
		if sentPkts > 0 && recvPkts <= sentPkts {
			lossPct = float64(sentPkts-recvPkts) / float64(sentPkts) * 100.0
		}
		passed := sentPkts > 0 && recvPkts > 0 && lossPct < 1.0 && recvMbps >= float64(targetMbps)*0.75
		if passed && recvMbps > bestPassMbps {
			bestPassMbps = recvMbps
		}
		steps = append(steps, speedTestStepResult{
			TargetMbps:  targetMbps,
			RecvMbps:    recvMbps,
			SentPackets: sentPkts,
			RecvPackets: recvPkts,
			LossPct:     lossPct,
			Passed:      passed,
		})
	}

	totalSent := int(maxSeq)
	if serverDone != nil && serverDone.SentPackets > totalSent {
		totalSent = serverDone.SentPackets
	}
	totalLossPct := 0.0
	if totalSent > 0 && totalRecv <= totalSent {
		totalLossPct = float64(totalSent-totalRecv) / float64(totalSent) * 100.0
	}
	downMbps := bestPassMbps
	if downMbps <= 0 {
		downMbps = maxRecvMbps
	}
	if downMbps <= 0 {
		elapsed := time.Since(started).Seconds()
		if elapsed > 0 {
			downMbps = float64(totalBytes) * 8.0 / (elapsed * 1_000_000.0)
		}
	}
	return speedTestResult{
		Channel:       diagChannelWebRTC,
		DurationSec:   durSec,
		DownMbps:      downMbps,
		EffectiveMbps: downMbps,
		AvgRTTMs:      avgRTT,
		P95RTTMs:      p95RTT,
		JitterMs:      jitterMs,
		LossPct:       totalLossPct,
		HasLoss:       true,
		Steps:         steps,
		CompletedAt:   time.Now(),
	}, nil
}

type atomicByteCounter struct {
	n *atomic.Int64
}

func (c atomicByteCounter) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return len(p), nil
}

// runHTTPRawSpeedTest measures RTT via /api/compute/route and streams up to 4
// parallel GET /api/compute/speedtest/down?seconds=2|5&testId=... connections
// with Bearer auth. Against legacy hosts that enforce single-stream 429, it
// seamlessly completes on the winning single stream without error.
func runHTTPRawSpeedTest(ctx context.Context, targetIP string, port int, token, deviceID string, durSec int, transport http.RoundTripper, onProgress func(int, float64)) (speedTestResult, error) {
	if targetIP == "" || token == "" {
		return speedTestResult{}, errors.New("missing target or token")
	}
	if durSec != 5 {
		durSec = 2
	}
	if transport == nil {
		dialer := &net.Dialer{
			Timeout:   3 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		tr := &http.Transport{
			DialContext: func(dctx context.Context, network, address string) (net.Conn, error) {
				conn, err := dialer.DialContext(dctx, network, address)
				if err != nil {
					return nil, err
				}
				if tc, ok := conn.(*net.TCPConn); ok {
					_ = tc.SetReadBuffer(mobileICEUDPSocketBufBytes)
					_ = tc.SetWriteBuffer(mobileICEUDPSocketBufBytes)
				}
				return conn, nil
			},
			DisableKeepAlives:   false,
			MaxIdleConns:        8,
			MaxIdleConnsPerHost: 8,
			MaxConnsPerHost:     8,
			ReadBufferSize:      diagHTTPReadBufSize,
			WriteBufferSize:     diagHTTPReadBufSize,
		}
		defer tr.CloseIdleConnections()
		transport = tr
	}
	hc := &http.Client{
		Transport: transport,
		Timeout:   time.Duration(durSec)*time.Second + 4*time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	addr := net.JoinHostPort(targetIP, strconv.Itoa(computePort(port)))

	// 1. Measure baseline HTTP RTT + jitter (5 fast /api/compute/route probes).
	rttSamples := make([]float64, 0, 5)
	for i := 0; i < 5; i++ {
		if ctx.Err() != nil {
			return speedTestResult{}, ctx.Err()
		}
		t0 := time.Now()
		if verifyRoute(ctx, addr, token, false, transport) {
			rttSamples = append(rttSamples, float64(time.Since(t0).Microseconds())/1000.0)
		}
	}
	avgRTT, p95RTT := computeMeanP95(rttSamples)
	var jitterMs float64
	if len(rttSamples) >= 2 {
		var diffSum float64
		for i := 1; i < len(rttSamples); i++ {
			diffSum += math.Abs(rttSamples[i] - rttSamples[i-1])
		}
		jitterMs = diffSum / float64(len(rttSamples)-1)
	}

	// 2. Stream raw downlink bytes across 4 parallel Keep-Alive streams (gracefully
	// falling back to 1 stream when a legacy host replies 429 on extra streams).
	testID := fmt.Sprintf("http-%d", time.Now().UnixNano())
	started := time.Now()
	totalDur := time.Duration(durSec) * time.Second

	var totalBytes atomic.Int64
	var okStreams atomic.Int32
	var screenActiveCount atomic.Int32
	var busyCount atomic.Int32
	var unsupportedCount atomic.Int32
	var errMu sync.Mutex
	var firstErr error
	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	doneProgress := make(chan struct{})
	var progressWG sync.WaitGroup
	if onProgress != nil {
		progressWG.Add(1)
		go func() {
			defer progressWG.Done()
			ticker := time.NewTicker(150 * time.Millisecond)
			defer ticker.Stop()
			var prevBytes int64
			lastTick := started
			for {
				select {
				case <-doneProgress:
					return
				case <-ctx.Done():
					return
				case now := <-ticker.C:
					cur := totalBytes.Load()
					dt := now.Sub(lastTick).Seconds()
					if dt > 0 {
						liveMbps := float64(cur-prevBytes) * 8.0 / (dt * 1_000_000.0)
						pct := int(now.Sub(started).Seconds() / totalDur.Seconds() * 100)
						onProgress(min(99, max(1, pct)), liveMbps)
					}
					prevBytes = cur
					lastTick = now
				}
			}
		}()
	}

	var wg sync.WaitGroup
	for streamIdx := 0; streamIdx < diagHTTPStreamCount; streamIdx++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rawURL := fmt.Sprintf("http://%s/api/compute/speedtest/down?seconds=%d&testId=%s&stream=%d", addr, durSec, testID, idx)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
			if err != nil {
				recordErr(err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+token)
			if deviceID != "" {
				req.Header.Set("X-Mypeless-Device-ID", deviceID)
			}
			resp, err := hc.Do(req)
			if err != nil {
				recordErr(err)
				return
			}
			defer resp.Body.Close()

			switch resp.StatusCode {
			case http.StatusOK:
				okStreams.Add(1)
			case http.StatusConflict:
				_, _ = io.Copy(io.Discard, resp.Body)
				screenActiveCount.Add(1)
				return
			case http.StatusTooManyRequests:
				_, _ = io.Copy(io.Discard, resp.Body)
				busyCount.Add(1)
				return
			case http.StatusNotFound:
				_, _ = io.Copy(io.Discard, resp.Body)
				unsupportedCount.Add(1)
				return
			default:
				_, _ = io.Copy(io.Discard, resp.Body)
				recordErr(fmt.Errorf("HTTP %d", resp.StatusCode))
				return
			}

			buf := make([]byte, diagHTTPReadBufSize)
			if _, copyErr := io.CopyBuffer(atomicByteCounter{n: &totalBytes}, resp.Body, buf); copyErr != nil {
				recordErr(copyErr)
			}
		}(streamIdx)
	}
	wg.Wait()
	close(doneProgress)
	progressWG.Wait()

	if ctx.Err() != nil {
		return speedTestResult{}, ctx.Err()
	}
	if okStreams.Load() == 0 {
		switch {
		case screenActiveCount.Load() > 0:
			return speedTestResult{}, errDiagScreenActive
		case busyCount.Load() > 0:
			return speedTestResult{}, errDiagBusy
		case unsupportedCount.Load() > 0:
			return speedTestResult{}, errDiagUnsupported
		case firstErr != nil:
			return speedTestResult{}, firstErr
		default:
			return speedTestResult{}, errors.New("speedtest failed")
		}
	}
	if totalBytes.Load() == 0 && firstErr != nil {
		return speedTestResult{}, firstErr
	}

	elapsed := time.Since(started).Seconds()
	if elapsed <= 0 {
		elapsed = 0.001
	}
	downMbps := float64(totalBytes.Load()) * 8.0 / (elapsed * 1_000_000.0)
	return speedTestResult{
		Channel:       diagChannelHTTP,
		TargetIP:      targetIP,
		DurationSec:   durSec,
		DownMbps:      downMbps,
		EffectiveMbps: downMbps * 0.70,
		AvgRTTMs:      avgRTT,
		P95RTTMs:      p95RTT,
		JitterMs:      jitterMs,
		HasLoss:       false,
		CompletedAt:   time.Now(),
	}, nil
}

// recommendQualityFromSpeedTest turns raw speed-test measurements into a
// single-sentence human-readable quality tier recommendation aligned with
// adaptive.go's HEVC bitrates (T2=5.5M, T3=10M, T4=18M, T5=26M).
func recommendQualityFromSpeedTest(res speedTestResult, lang domain.Language) (headline string, recommendedPreset string) {
	eff := res.EffectiveMbps
	if eff <= 0 {
		if res.Channel == diagChannelHTTP {
			eff = res.DownMbps * 0.70
		} else {
			eff = res.DownMbps
		}
	}
	lossHigh := res.HasLoss && res.LossPct >= 3.0
	rttHigh := res.P95RTTMs >= 80.0
	if eff < 7.0 || lossHigh || rttHigh {
		return i18n.T(lang, "mobile.diag.recUnstable", fmt.Sprintf("%.1f", res.DownMbps), fmt.Sprintf("%.1f", res.LossPct)), screenQualitySmooth
	}
	cleanLoss := !res.HasLoss || res.LossPct < 1.0
	cleanRTT := res.P95RTTMs <= 0 || res.P95RTTMs < 40.0
	rounded := fmt.Sprintf("%.0f", math.Round(res.DownMbps))
	switch {
	case eff >= 38.0 && cleanLoss && cleanRTT:
		return i18n.T(lang, "mobile.diag.recUltra", rounded), screenQualityUltra
	case eff >= 24.0 && cleanLoss && cleanRTT:
		return i18n.T(lang, "mobile.diag.recHD", rounded), screenQualityHD
	case eff >= 14.0 && (!res.HasLoss || res.LossPct < 1.5) && (res.P95RTTMs <= 0 || res.P95RTTMs < 50.0):
		return i18n.T(lang, "mobile.diag.recAuto", rounded), screenQualityAuto
	default:
		return i18n.T(lang, "mobile.diag.recSmooth", rounded), screenQualitySmooth
	}
}

// diagnoseLinkBottleneck inspects the active ICE candidate pair and speed-test
// result to emit a concise, human-readable topology/ceiling hint when a clear
// physical or routing bottleneck is detected.
func diagnoseLinkBottleneck(ice icePairInfo, res speedTestResult, lang domain.Language) string {
	localType := strings.ToLower(strings.TrimSpace(ice.LocalType))
	remoteType := strings.ToLower(strings.TrimSpace(ice.RemoteType))
	if ice.Available && (localType == "relay" || remoteType == "relay" || localType == "prflx" || remoteType == "prflx") {
		if ice.LocalIP != "" && ice.RemoteIP != "" {
			endpoint := fmt.Sprintf("%s ↔ %s (%s/%s)", ice.LocalIP, ice.RemoteIP, localType, remoteType)
			return i18n.T(lang, "mobile.diag.bottleneckNATDetail", endpoint)
		}
		return i18n.T(lang, "mobile.diag.bottleneckNAT")
	}
	if res.Channel == diagChannelHTTP && res.DownMbps > 0 {
		switch {
		case res.DownMbps > 960.0:
			return i18n.T(lang, "mobile.diag.bottleneckGigabitPlus")
		case res.DownMbps >= 820.0:
			return i18n.T(lang, "mobile.diag.bottleneck1GbE")
		case ice.Available && localType == "host" && remoteType == "host" && res.DownMbps >= 150.0 && res.DownMbps <= 320.0:
			return i18n.T(lang, "mobile.diag.bottleneckDoubleHopWiFi")
		}
	}
	return ""
}

func (remote *app) currentICEPairForDiag() icePairInfo {
	if st := remote.desktop.debugDiag; st != nil && st.iceOverride != nil {
		return *st.iceOverride
	}
	if remote.peer != nil {
		return remote.peer.iceCandidatePairInfo()
	}
	return icePairInfo{}
}

func (remote *app) debugDiagPage() {
	ctx := ui.Current()
	th := remotePalette(ctx.Theme().Dark)
	lang := remote.resolveLocale(ctx)
	st := remote.ensureDebugDiag()

	hostName, activeIP, _, _ := remote.debugDiagHostInfo()
	ice := remote.currentICEPairForDiag()
	metrics := remote.diagnosticScreenMetrics()

	// Card 1: Host & Active Link + Multi-IP Probe List
	settingsCard(th, func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Text(i18n.T(lang, "mobile.diag.activeLink")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(th.Text), s.Grow(1), s.Basis(0), s.MaxLines(1))
			button(i18n.T(lang, "mobile.diag.refresh"), func() {
				remote.refreshDebugDiagIPs()
				remote.refresh()
			}).Style(
				s.Height(30), s.Basis(66), s.Grow(0), s.NoShrink(true),
				s.Radius(radiusPill), s.FontSize(12),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.AccentText),
			)
		})

		// Host + signaling status row
		statusDot := th.TextMuted
		sigLabel := i18n.T(lang, "mobile.diag.disconnected")
		if remote.connected {
			statusDot = th.LiveHold
			if ice.SignalingDirect {
				sigLabel = i18n.T(lang, "mobile.diag.sigDirect")
			} else {
				sigLabel = i18n.T(lang, "mobile.diag.sigCloud")
			}
		}
		displayHost := hostName
		if displayHost == "" {
			displayHost = i18n.T(lang, "mobile.diag.disconnected")
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(statusDot), s.NoShrink(true))
			ui.Text(displayHost).Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.Grow(1), s.Basis(0), s.MaxLines(1), s.Ellipsis("…"))
			ui.Box().Style(s.Padding(2, 8), s.Radius(radiusPill), s.Background(th.AccentSoft), s.NoShrink(true)).Children(func() {
				ui.Text(sigLabel).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1))
			})
		})

		diagKV := func(k, v string) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(k).Style(s.Width(96), s.NoShrink(true), s.FontSize(12), s.TextColor(th.TextMuted), s.MaxLines(1))
				ui.Text(v).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(12), s.FontFeatures("tnum"), s.FontWeight(s.Medium), s.TextColor(th.Text), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
			})
		}

		ipText := activeIP
		if ipText == "" {
			ipText = "--"
		}
		diagKV(i18n.T(lang, "mobile.diag.activeIP"), ipText)

		iceSummary := i18n.T(lang, "mobile.diag.iceUnavailable")
		if ice.Available {
			parts := []string{
				fmt.Sprintf("%s/%s · %s", ice.LocalType, ice.RemoteType, ice.Protocol),
				fmt.Sprintf("%s:%d ↔ %s:%d", ice.LocalIP, ice.LocalPort, ice.RemoteIP, ice.RemotePort),
			}
			if ice.Tailscale {
				parts = append(parts, "["+i18n.T(lang, "mobile.diag.tailscale")+"]")
			}
			iceSummary = strings.Join(parts, " · ")
		}
		diagKV(i18n.T(lang, "mobile.diag.icePair"), iceSummary)

		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(th.BorderSubtle))

		// Multi-IP Probe List
		ui.Text(i18n.T(lang, "mobile.diag.multiIPTitle")).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(th.Text))
		ui.Text(i18n.T(lang, "mobile.diag.multiIPHint")).Style(s.FontSize(11), s.TextColor(th.TextMuted))

		if len(st.ipProbes) == 0 {
			ui.Text(i18n.T(lang, "mobile.diag.noIPs")).Style(s.FontSize(12), s.TextColor(th.TextMuted))
		} else {
			for _, item := range st.ipProbes {
				p := item
				selected := st.selectedHTTP == p.IP
				rowBg := cardControlBg(th)
				rowBorder := th.BorderSubtle
				if selected {
					rowBg = th.AccentSoft
					rowBorder = th.Accent.Alpha(0.38)
				}
				tagText := i18n.T(lang, "mobile.diag.crossSubnet")
				if p.Tailscale {
					tagText = i18n.T(lang, "mobile.diag.tailscale")
				} else if p.SameSubnet {
					tagText = i18n.T(lang, "mobile.diag.sameSubnet")
				}
				rttText := i18n.T(lang, "mobile.diag.unreachable")
				rttColor := th.TextMuted
				dotCol := th.TextMuted
				switch {
				case p.Probing:
					rttText = i18n.T(lang, "mobile.diag.probing")
					dotCol = th.Warning
				case p.Online:
					rttText = fmt.Sprintf("%.1f ms", p.RTTMs)
					rttColor = th.SuccessText
					dotCol = th.LiveHold
				}
				prefix := "  "
				if p.Active {
					prefix = "★ "
				}
				ui.Row().Role(ui.RoleButton).Label(p.IP).OnClick(func() {
					st.selectedHTTP = p.IP
					if remote.pad.haptic != nil {
						remote.pad.haptic.Selection()
					}
					remote.refresh()
				}).Style(
					s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(radiusControl),
					s.Background(rowBg), s.BorderWidth(1), s.BorderColor(rowBorder),
					s.Align(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Text(prefix+p.IP).Style(s.FontSize(12.5), s.FontFeatures("tnum"), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.Grow(1), s.Basis(0), s.MaxLines(1), s.Ellipsis("…"))
					ui.Box().Style(s.Padding(2, 6), s.Radius(radiusPill), s.Background(th.ControlActive), s.NoShrink(true)).Children(func() {
						ui.Text(tagText).Style(s.FontSize(10.5), s.TextColor(th.TextMuted), s.MaxLines(1))
					})
					ui.Text(rttText).Style(s.FontSize(12), s.FontFeatures("tnum"), s.FontWeight(s.Semibold), s.TextColor(rttColor), s.NoShrink(true))
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dotCol), s.NoShrink(true))
				})
			}
		}
	})

	// Card 2: Screen Stream Snapshot
	settingsCard(th, func() {
		ui.Text(i18n.T(lang, "mobile.diag.screenTitle")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(th.Text))
		hasSnap := metrics.Width > 0 || metrics.RTTMs > 0 || metrics.RxBitrateMbps > 0 || metrics.BWEBitrateBps > 0
		if !hasSnap {
			ui.Text(i18n.T(lang, "mobile.diag.screenEmpty")).Style(s.FontSize(12), s.TextColor(th.TextMuted))
		} else {
			diagRow := func(label, value string) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(label).Style(s.Width(118), s.NoShrink(true), s.FontSize(12), s.TextColor(th.TextMuted), s.MaxLines(1))
					ui.Text(value).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(12), s.FontFeatures("tnum"), s.FontWeight(s.Medium), s.TextColor(th.Text), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
				})
			}
			resStr := "--"
			if metrics.Width > 0 && metrics.Height > 0 {
				parts := []string{fmt.Sprintf("%d×%d", metrics.Width, metrics.Height)}
				if metrics.CeilingTier > 0 {
					parts = append(parts, fmt.Sprintf("T%d / T%d", metrics.Tier, metrics.CeilingTier))
				} else if metrics.Tier > 0 {
					parts = append(parts, fmt.Sprintf("T%d", metrics.Tier))
				}
				if c := strings.ToUpper(strings.TrimSpace(metrics.Codec)); c != "" {
					parts = append(parts, c)
				}
				resStr = strings.Join(parts, " · ")
			}
			fpsStr := "--"
			if metrics.RenderFPS > 0 || metrics.TargetFPS > 0 {
				fpsStr = fmt.Sprintf("%.0f / %d fps", metrics.RenderFPS, metrics.TargetFPS)
			}
			if metrics.RenderMs > 0 {
				fpsStr += fmt.Sprintf(" · %.1f ms", metrics.RenderMs)
			}
			rxStr := "--"
			if metrics.RxBitrateMbps > 0 {
				rxStr = fmt.Sprintf("%.1f Mbps", metrics.RxBitrateMbps)
			}
			bweStr := "--"
			if metrics.BWEBitrateBps > 0 {
				bweStr = fmt.Sprintf("%.1f Mbps", float64(metrics.BWEBitrateBps)/1_000_000.0)
			}
			bitrateBWE := rxStr + " / " + bweStr
			if metrics.TargetBitrateBps > 0 {
				bitrateBWE += fmt.Sprintf(" (tgt %.1fM)", float64(metrics.TargetBitrateBps)/1_000_000.0)
			}
			rttStr := "--"
			if metrics.RTTMs > 0 {
				rttStr = fmt.Sprintf("%d ms", metrics.RTTMs)
				if metrics.RTTPeakMs > 0 {
					rttStr += fmt.Sprintf(" (peak %d)", metrics.RTTPeakMs)
				}
			}
			rttDrop := fmt.Sprintf("%s · %s %d (%d)", rttStr, i18n.T(lang, "screen.metrics.dropped"), metrics.Dropped, metrics.TotalDropped)
			renderPath := i18n.T(lang, "screen.metrics.softwareFallback")
			if metrics.ZeroCopyActive {
				renderPath = i18n.T(lang, "screen.metrics.zeroCopy")
			}
			diagRow(i18n.T(lang, "mobile.diag.resAndTier"), resStr)
			diagRow(i18n.T(lang, "mobile.diag.fpsAndRender"), fpsStr)
			diagRow(i18n.T(lang, "mobile.diag.bitrateAndBWE"), bitrateBWE)
			diagRow(i18n.T(lang, "mobile.diag.rttAndDrop"), rttDrop)
			diagRow(i18n.T(lang, "mobile.diag.renderAndPreset"), renderPath+" · "+remote.screenQualityLabel(lang))
		}
	})

	// Card 3: Dual-Channel Speed Test
	settingsCard(th, func() {
		ui.Text(i18n.T(lang, "mobile.diag.speedTitle")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(th.Text))

		segBtn := func(title string, selected bool, onClick func()) {
			bg, border, fg := cardControlBg(th), th.BorderSubtle, th.Text
			if selected {
				bg, border, fg = th.AccentSoft, th.Accent.Alpha(0.40), th.AccentText
			}
			button(title, onClick).Style(
				s.Height(34), s.FontSize(12.5), s.Radius(radiusControl), s.NoShrink(true),
				s.Background(bg), s.BorderColor(border), s.TextColor(fg),
			)
		}

		// Channel selector: WebRTC Ladder vs HTTP Raw
		ui.Text(i18n.T(lang, "mobile.diag.channelLabel")).Style(s.FontSize(11.5), s.TextColor(th.TextMuted))
		row(func() {
			segBtn(i18n.T(lang, "mobile.diag.channelWebRTC"), st.channel == diagChannelWebRTC, func() {
				if !st.running {
					st.channel = diagChannelWebRTC
					st.lastError = ""
					remote.refresh()
				}
			})
			segBtn(i18n.T(lang, "mobile.diag.channelHTTP"), st.channel == diagChannelHTTP, func() {
				if !st.running {
					st.channel = diagChannelHTTP
					st.lastError = ""
					remote.refresh()
				}
			})
		})

		// Duration selector: 2s vs 5s
		ui.Text(i18n.T(lang, "mobile.diag.durationLabel")).Style(s.FontSize(11.5), s.TextColor(th.TextMuted))
		row(func() {
			segBtn(i18n.T(lang, "mobile.diag.duration2s"), st.durationSec == 2, func() {
				if !st.running {
					st.durationSec = 2
					remote.refresh()
				}
			})
			segBtn(i18n.T(lang, "mobile.diag.duration5s"), st.durationSec == 5, func() {
				if !st.running {
					st.durationSec = 5
					remote.refresh()
				}
			})
		})

		if st.channel == diagChannelHTTP && st.selectedHTTP != "" {
			ui.Text(i18n.T(lang, "mobile.diag.httpTarget", st.selectedHTTP)).Style(s.FontSize(11.5), s.FontFeatures("tnum"), s.TextColor(th.TextMuted))
		}

		// Action button or live progress + Stop button
		if st.running {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text(i18n.T(lang, "mobile.diag.testing", st.progressPct, fmt.Sprintf("%.1f", st.liveMbps))).Style(
					s.FontSize(13), s.FontWeight(s.Semibold), s.FontFeatures("tnum"), s.TextColor(th.AccentText),
				)
				// Progress bar
				ui.Box().Style(s.Width(s.Fill), s.Height(6), s.Radius(3), s.Background(th.ControlActive), s.Overflow(s.Clip)).Children(func() {
					frac := float32(max(4, min(100, st.progressPct))) / 100.0
					ui.Box().Style(s.Height(6), s.Radius(3), s.Background(th.Accent), s.Grow(frac))
				})
				row(func() {
					button(i18n.T(lang, "mobile.diag.stopTest"), func() {
						remote.stopDebugSpeedTest(lang)
					}).Style(
						s.Height(40), s.Radius(radiusControl), s.FontSize(14),
						s.Background(th.DangerSoft), s.BorderColor(th.Danger.Alpha(0.32)), s.TextColor(th.DangerText),
					)
				})
			})
		} else {
			row(func() {
				button(i18n.T(lang, "mobile.diag.startTest"), func() {
					remote.startDebugSpeedTest(lang)
				}).Style(
					s.Height(44), s.Radius(radiusControl), s.FontSize(14.5), s.FontWeight(s.Semibold),
					s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White),
				)
			})
		}

		if st.lastError != "" {
			ui.Box().Style(
				s.Width(s.Fill), s.Padding(8, 10), s.Radius(radiusControl),
				s.Background(th.DangerSoft), s.BorderWidth(1), s.BorderColor(th.Danger.Alpha(0.30)),
			).Children(func() {
				ui.Text(st.lastError).Style(s.FontSize(12), s.TextColor(th.DangerText), s.LineHeight(1.35))
			})
		}

		// Results: 2x2 four-grid + ladder pills + human-readable recommendation
		if res := st.lastResult; res != nil {
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(th.BorderSubtle))

			metricCell := func(title, value string, valColor s.Color) {
				ui.Column().Style(
					s.Grow(1), s.Basis(0), s.Padding(10, 10), s.Gap(3),
					s.Radius(radiusControl), s.Background(cardControlBg(th)),
					s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
				).Children(func() {
					ui.Text(title).Style(s.FontSize(11), s.TextColor(th.TextMuted), s.MaxLines(1))
					ui.Text(value).Style(s.FontSize(15), s.FontWeight(s.Bold), s.FontFeatures("tnum"), s.TextColor(valColor), s.MaxLines(1), s.Ellipsis("…"))
				})
			}

			downText := fmt.Sprintf("%.1f Mbps", res.DownMbps)
			rttText := "--"
			if res.AvgRTTMs > 0 || res.P95RTTMs > 0 {
				rttText = fmt.Sprintf("%.1f / %.1f ms", res.AvgRTTMs, res.P95RTTMs)
			}
			jitterText := "--"
			if res.JitterMs > 0 || res.AvgRTTMs > 0 {
				jitterText = fmt.Sprintf("%.1f ms", res.JitterMs)
			}
			lossText := "--"
			lossColor := th.Text
			if res.HasLoss {
				lossText = fmt.Sprintf("%.1f%%", res.LossPct)
				if res.LossPct < 1.0 {
					lossColor = th.SuccessText
				} else if res.LossPct < 3.0 {
					lossColor = th.WarningText
				} else {
					lossColor = th.DangerText
				}
			}

			row(func() {
				metricCell(i18n.T(lang, "mobile.diag.metricDown"), downText, th.AccentText)
				metricCell(i18n.T(lang, "mobile.diag.metricRTT"), rttText, th.Text)
			})
			row(func() {
				metricCell(i18n.T(lang, "mobile.diag.metricJitter"), jitterText, th.Text)
				metricCell(i18n.T(lang, "mobile.diag.metricLoss"), lossText, lossColor)
			})

			if len(res.Steps) > 0 {
				var parts []string
				for _, step := range res.Steps {
					mark := "⚠"
					if step.Passed {
						mark = "✓"
					}
					parts = append(parts, fmt.Sprintf("%dM %s", step.TargetMbps, mark))
				}
				ui.Text(i18n.T(lang, "mobile.diag.ladderPrefix")+strings.Join(parts, "  ")).Style(
					s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(th.TextMuted),
				)
			}

			headline, recPreset := recommendQualityFromSpeedTest(*res, lang)
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Gap(8),
				s.Radius(radiusControl), s.Background(th.AccentSoft),
				s.BorderWidth(1), s.BorderColor(th.Accent.Alpha(0.28)),
			).Children(func() {
				ui.Text(headline).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.LineHeight(1.4))
				if recPreset != "" && recPreset != remote.screenQualityPreset() {
					presetTitle := i18n.T(lang, "screen.quality."+recPreset)
					row(func() {
						button(i18n.T(lang, "mobile.diag.applyPreset", presetTitle), func() {
							remote.setScreenQuality(recPreset)
						}).Style(
							s.Height(32), s.Radius(radiusControl), s.FontSize(12.5),
							s.Background(th.Surface), s.BorderColor(th.Accent.Alpha(0.35)), s.TextColor(th.AccentText),
						)
					})
				}
			})

			if hint := diagnoseLinkBottleneck(ice, *res, lang); hint != "" {
				ui.Box().Style(
					s.Width(s.Fill), s.Padding(8, 12),
					s.Radius(radiusControl), s.Background(cardControlBg(th)),
					s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
				).Children(func() {
					ui.Text(hint).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.LineHeight(1.4))
				})
			}
		}
	})
}
