package mobileapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestAutoQualityTieredByPhysicalResolution(t *testing.T) {
	cases := []struct {
		name          string
		viewW, viewH  float32
		pixelLongEdge int
		wantMaxEdge   int
	}{
		{name: "iPhone SE compact", viewW: 375, viewH: 667, pixelLongEdge: 1334, wantMaxEdge: 1920},
		{name: "Unknown low-res phone", viewW: 390, viewH: 844, pixelLongEdge: 0, wantMaxEdge: 1920},
		{name: "iPhone 17 Retina", viewW: 402, viewH: 874, pixelLongEdge: 2622, wantMaxEdge: 2560},
		{name: "OnePlus 7 Pro QHD+", viewW: 412, viewH: 892, pixelLongEdge: 3120, wantMaxEdge: 2560},
		{name: "Meizu 21 Pro 3K+", viewW: 411, viewH: 915, pixelLongEdge: 3192, wantMaxEdge: 2560},
		{name: "iPad tablet", viewW: 744, viewH: 1133, pixelLongEdge: 2266, wantMaxEdge: 3200},
		{name: "iPad Pro landscape", viewW: 1194, viewH: 834, pixelLongEdge: 2388, wantMaxEdge: 3200},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newApp(silentHaptics{}, func(command) bool { return true })
			a.prefs.ScreenQuality = screenQualityAuto
			a.desktop.viewportW = tc.viewW
			a.desktop.viewportH = tc.viewH
			a.desktop.videoCaps = mobileVideoCaps{PixelLongEdge: tc.pixelLongEdge}
			a.desktop.videoCapsLoaded = true
			if got := a.preferredMaxEdge(); got != tc.wantMaxEdge {
				t.Fatalf("%s: preferredMaxEdge() = %d, want %d", tc.name, got, tc.wantMaxEdge)
			}
		})
	}

	// Verify screen-diag JSON updates telemetry & diagnosticScreenMetrics.
	a := newApp(silentHaptics{}, func(command) bool { return true })
	peer := &client{}
	f := newScreenFeed()
	peer.video.Store(f)
	a.peer = peer
	a.desktop.feed = f
	a.desktop.state = screenState{Active: true, Codec: "hevc", Width: 2560, Height: 1600, FPS: 60, Tier: 4}
	f.telemetry.publish(screenLiveMetrics{RTTMs: 4, RenderFPS: 60, TargetFPS: 60, RxBitrateMbps: 16.4, Width: 2560, Height: 1600, ZeroCopyActive: true})
	peer.handleScreenDiag([]byte(`{"type":"screen-diag","bweBitrateBps":34500000,"targetBitrateBps":18000000,"bitrateScale":1.0,"maxEdge":2560,"tier":4,"ceilingTier":4}`))
	got := a.currentScreenLiveMetrics()
	if got.BWEBitrateBps != 34_500_000 || got.TargetBitrateBps != 18_000_000 || got.MaxEdge != 2560 || got.CeilingTier != 4 {
		t.Fatalf("unexpected screen-diag live metrics: %+v", got)
	}
	// Closing feed snapshots metrics into lastScreenMetrics for Diagnostics page.
	a.stopFeed()
	cached := a.diagnosticScreenMetrics()
	if cached.BWEBitrateBps != 34_500_000 || cached.Width != 2560 || cached.CeilingTier != 4 {
		t.Fatalf("expected cached lastScreenMetrics after stopFeed, got %+v", cached)
	}
}

func TestDebugDiagGatingDisconnectedFiveTapAndBetaDirect(t *testing.T) {
	origMode, origChannel, origMobCh := buildinfo.BuildMode, buildinfo.Channel, mobileChannel
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.Channel, mobileChannel = origMode, origChannel, origMobCh
	})
	t.Setenv("MYPELESS_DEBUG_METRICS", "")
	t.Setenv("MYPELESS_SCREEN_DEBUG", "")

	// 1. Release Stable while DISCONNECTED: hidden by default, 5 taps on version unlocks!
	buildinfo.BuildMode = "release"
	buildinfo.Channel = "stable"
	mobileChannel = "stable"

	v := render(t, func(remote *app) {
		remote.connected = false
		remote.recent = []string{"https://example.org/m#" + code}
		remote.hostsMeta = map[string]recentHost{
			"https://example.org/m#" + code: {
				HostName:    "Studio Mac",
				OS:          "macos",
				ConnectedIP: "10.1.0.99",
				LocalIPs:    []string{"10.1.0.99", "100.64.0.251"},
			},
		}
	})
	v.Resize(402, 1600)
	v.Frame()
	v.click("设置")
	v.Frame()

	if v.HasText("开发者诊断") || v.HasText("连接诊断与测速") {
		t.Fatalf("Release Stable disconnected settings must hide diagnostics before 5-tap: %v", v.Texts())
	}
	versionLabel := "Mypeless Mobile v" + currentMobileVersion()
	for range 4 {
		v.click(versionLabel)
		v.Frame()
		if v.remote.prefs.DebugModeUnlocked {
			t.Fatal("must not unlock before 5 taps")
		}
	}
	v.click(versionLabel)
	v.Frame()
	if !v.remote.prefs.DebugModeUnlocked || !v.remote.screenDiagnosticsAllowed() {
		t.Fatalf("5 taps while disconnected must unlock diagnostics: pref=%v allowed=%v", v.remote.prefs.DebugModeUnlocked, v.remote.screenDiagnosticsAllowed())
	}
	v.bounds("连接诊断与测速")

	// Clicking entry opens Debug Diagnostics page cleanly even while disconnected.
	v.click("连接诊断与测速")
	v.Frame()
	if !v.remote.desktop.debugDiagOpen {
		t.Fatal("expected debugDiagOpen=true")
	}
	v.bounds("当前主机与活跃链路")
	v.bounds("双通道一键测速上限")

	// Back button exits back to Settings (stays in settings, closes diag page).
	v.click("返回")
	v.Frame()
	if v.remote.desktop.debugDiagOpen || !v.remote.settings {
		t.Fatalf("expected back to return to Settings: diagOpen=%v settings=%v", v.remote.desktop.debugDiagOpen, v.remote.settings)
	}

	// 2. Beta channel makes entry directly visible without 5-tap unlock.
	buildinfo.Channel = "beta"
	mobileChannel = "beta"
	vBeta := render(t, func(remote *app) {
		remote.connected = false
		remote.recent = []string{"https://example.org/m#" + code}
	})
	vBeta.Resize(402, 1600)
	vBeta.Frame()
	vBeta.click("设置")
	vBeta.Frame()
	vBeta.bounds("连接诊断与测速")
}

func TestDebugDiagPageRenderFourGridAndRecommendation(t *testing.T) {
	origMode := buildinfo.BuildMode
	buildinfo.BuildMode = "debug"
	t.Cleanup(func() { buildinfo.BuildMode = origMode })

	link := "https://example.org/m#" + code
	v := render(t, func(remote *app) {
		remote.connected = true
		remote.room = pairing{origin: "https://example.org", code: code}
		remote.recent = []string{link}
		remote.info = event{
			HostName:    "Studio Mac",
			ConnectedIP: "10.1.0.99",
			LocalIPs:    []string{"10.1.0.99", "100.64.0.251"},
			ComputePort: 19421,
		}
		remote.desktop.lastScreenMetrics = screenLiveMetrics{
			Width:            2560,
			Height:           1600,
			Tier:             4,
			CeilingTier:      4,
			Codec:            "hevc",
			RenderFPS:        60,
			TargetFPS:        60,
			RenderMs:         4.2,
			RxBitrateMbps:    17.8,
			BWEBitrateBps:    36_000_000,
			TargetBitrateBps: 18_000_000,
			RTTMs:            3,
			RTTPeakMs:        8,
			ZeroCopyActive:   true,
		}
		st := remote.ensureDebugDiag()
		st.iceOverride = &icePairInfo{
			Available:       true,
			LocalIP:         "10.1.0.168",
			LocalPort:       51234,
			LocalType:       "host",
			RemoteIP:        "10.1.0.99",
			RemotePort:      50768,
			RemoteType:      "host",
			Protocol:        "UDP",
			SignalingDirect: true,
			RTTMs:           3,
		}
		st.probeIPsFn = func(ctx context.Context, cfg imeConfig, ips []string, activeIP string) []diagIPProbe {
			return []diagIPProbe{
				{IP: "10.1.0.99", Port: 19421, Active: true, Online: true, SameSubnet: true, RTTMs: 1.4},
				{IP: "100.64.0.251", Port: 19421, Active: false, Online: true, Tailscale: true, RTTMs: 18.2},
			}
		}
		st.runSpeedTestFn = func(ctx context.Context, channel string, durSec int, targetIP string, onProgress func(int, float64)) (speedTestResult, error) {
			if onProgress != nil {
				onProgress(50, 46.5)
			}
			return speedTestResult{
				Channel:       channel,
				TargetIP:      targetIP,
				DurationSec:   durSec,
				DownMbps:      48.4,
				EffectiveMbps: 48.4,
				AvgRTTMs:      2.8,
				P95RTTMs:      5.6,
				JitterMs:      0.9,
				LossPct:       0.0,
				HasLoss:       true,
				Steps: []speedTestStepResult{
					{TargetMbps: 10, RecvMbps: 10.0, Passed: true},
					{TargetMbps: 20, RecvMbps: 20.0, Passed: true},
					{TargetMbps: 35, RecvMbps: 34.8, Passed: true},
					{TargetMbps: 60, RecvMbps: 48.4, Passed: false},
				},
			}, nil
		}
	})
	v.Resize(402, 2200)
	v.Frame()

	v.click("设置")
	v.Frame()
	v.click("连接诊断与测速")
	v.Frame()

	// Verify active link card, ICE pair, multi-IP list, and screen snapshot with BWE.
	for _, want := range []string{
		"Studio Mac",
		"LAN 直连信令",
		"host/host · UDP · 10.1.0.168:51234 ↔ 10.1.0.99:50768",
		"★ 10.1.0.99",
		"1.4 ms",
		"18.2 ms",
		"Tailscale",
		"2560×1600 · T4 / T4 · HEVC",
		"17.8 Mbps / 36.0 Mbps (tgt 18.0M)",
		"Metal 零拷贝",
	} {
		if !v.HasText(want) {
			t.Fatalf("expected diagnostics page text %q, got %v", want, v.Texts())
		}
	}

	// Switch duration to 5s and trigger one-click speed test.
	v.click("5 秒（稳）")
	v.Frame()
	v.click("一键测试连接上限")
	v.Frame()

	// Verify 4-grid metrics, ladder badges, and human-readable recommendation.
	for _, want := range []string{
		"下行上限",
		"48.4 Mbps",
		"平均 / P95 RTT",
		"2.8 / 5.6 ms",
		"抖动",
		"0.9 ms",
		"丢包率",
		"0.0%",
		"阶梯探测：10M ✓  20M ✓  35M ✓  60M ⚠",
		"当前链路上限 ≈ 48 Mbps，可稳跑 3.2K@60（原画）",
	} {
		if !v.HasText(want) {
			t.Fatalf("expected speedtest result text %q, got %v", want, v.Texts())
		}
	}
}

func TestRecommendQualityFromSpeedTestTiers(t *testing.T) {
	cases := []struct {
		name       string
		res        speedTestResult
		lang       domain.Language
		wantPreset string
		wantSubstr string
	}{
		{
			name:       "Ultra 3.2K zh",
			res:        speedTestResult{Channel: diagChannelWebRTC, DownMbps: 48, EffectiveMbps: 48, P95RTTMs: 6, HasLoss: true, LossPct: 0.1},
			lang:       domain.LanguageChinese,
			wantPreset: screenQualityUltra,
			wantSubstr: "3.2K@60",
		},
		{
			name:       "HD 2.5K zh",
			res:        speedTestResult{Channel: diagChannelWebRTC, DownMbps: 30, EffectiveMbps: 30, P95RTTMs: 12, HasLoss: true, LossPct: 0.2},
			lang:       domain.LanguageChinese,
			wantPreset: screenQualityHD,
			wantSubstr: "2.5K@60",
		},
		{
			name:       "Auto 1080p en",
			res:        speedTestResult{Channel: diagChannelWebRTC, DownMbps: 18, EffectiveMbps: 18, P95RTTMs: 18, HasLoss: true, LossPct: 0.5},
			lang:       domain.LanguageEnglish,
			wantPreset: screenQualityAuto,
			wantSubstr: "1080p@60",
		},
		{
			name:       "Smooth 1600p zh",
			res:        speedTestResult{Channel: diagChannelHTTP, DownMbps: 14, EffectiveMbps: 9.8, P95RTTMs: 22},
			lang:       domain.LanguageChinese,
			wantPreset: screenQualitySmooth,
			wantSubstr: "1600p@45",
		},
		{
			name:       "Unstable loss zh",
			res:        speedTestResult{Channel: diagChannelWebRTC, DownMbps: 35, EffectiveMbps: 35, P95RTTMs: 15, HasLoss: true, LossPct: 4.5},
			lang:       domain.LanguageChinese,
			wantPreset: screenQualitySmooth,
			wantSubstr: "波动较大",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			headline, preset := recommendQualityFromSpeedTest(tc.res, tc.lang)
			if preset != tc.wantPreset || !strings.Contains(headline, tc.wantSubstr) {
				t.Fatalf("got preset=%q headline=%q, want preset=%q substr=%q", preset, headline, tc.wantPreset, tc.wantSubstr)
			}
		})
	}
}

func TestRunHTTPRawSpeedTestClient(t *testing.T) {
	token := computeToken(code)
	var mode atomic.Int32 // 0=ok, 1=409, 2=429
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/compute/route" {
			nonce := r.Header.Get("X-Mypeless-Nonce")
			mac := hmac.New(sha256.New, []byte(token))
			mac.Write([]byte("mypeless-route:" + nonce))
			w.Header().Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/api/compute/speedtest/down" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch mode.Load() {
		case 1:
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "screen_active"})
			return
		case 2:
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "busy"})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		payload := make([]byte, 256<<10)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	host, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)

	// 1. Success path computes throughput + RTT.
	res, err := runHTTPRawSpeedTest(t.Context(), host, port, token, "dev1", 2, srv.Client().Transport, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.DownMbps <= 0 || res.Channel != diagChannelHTTP || res.TargetIP != host || res.HasLoss {
		t.Fatalf("unexpected HTTP speedtest result: %+v", res)
	}

	// 2. 409 maps to errDiagScreenActive.
	mode.Store(1)
	if _, err := runHTTPRawSpeedTest(t.Context(), host, port, token, "dev1", 2, srv.Client().Transport, nil); err != errDiagScreenActive {
		t.Fatalf("expected errDiagScreenActive, got %v", err)
	}

	// 3. 429 maps to errDiagBusy.
	mode.Store(2)
	if _, err := runHTTPRawSpeedTest(t.Context(), host, port, token, "dev1", 2, srv.Client().Transport, nil); err != errDiagBusy {
		t.Fatalf("expected errDiagBusy, got %v", err)
	}
}

func TestRunHTTPRawSpeedTestMultiStreamAndLegacy429Fallback(t *testing.T) {
	token := computeToken(code)

	// 1. Multi-stream server: verify 4 parallel streams share one testId and aggregate bytes.
	var (
		mu         sync.Mutex
		seenTestID = map[string]int{}
		seenStream = map[string]bool{}
	)
	multiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/compute/route" {
			nonce := r.Header.Get("X-Mypeless-Nonce")
			mac := hmac.New(sha256.New, []byte(token))
			mac.Write([]byte("mypeless-route:" + nonce))
			w.Header().Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/api/compute/speedtest/down" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		seenTestID[r.URL.Query().Get("testId")]++
		seenStream[r.URL.Query().Get("stream")] = true
		mu.Unlock()
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(make([]byte, 256<<10))
	}))
	defer multiSrv.Close()

	host, portStr, _ := net.SplitHostPort(multiSrv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	res, err := runHTTPRawSpeedTest(t.Context(), host, port, token, "dev1", 2, multiSrv.Client().Transport, nil)
	if err != nil {
		t.Fatalf("multi-stream speedtest failed: %v", err)
	}
	if res.DownMbps <= 0 {
		t.Fatalf("expected positive multi-stream DownMbps, got %+v", res)
	}
	mu.Lock()
	if len(seenTestID) != 1 {
		t.Fatalf("expected all 4 streams to share 1 testId, got %v", seenTestID)
	}
	for id, count := range seenTestID {
		if id == "" || count != diagHTTPStreamCount {
			t.Fatalf("expected %d streams for testId %q, got %d", diagHTTPStreamCount, id, count)
		}
	}
	if len(seenStream) != diagHTTPStreamCount {
		t.Fatalf("expected %d distinct stream indices, got %v", diagHTTPStreamCount, seenStream)
	}
	mu.Unlock()

	// 2. Legacy Mac simulation: only 1 active stream allowed; other 3 get 429.
	// Client must seamlessly finish on the winning 1 stream without returning an error.
	var legacyActive atomic.Int32
	var legacy429 atomic.Int32
	var legacy200 atomic.Int32
	legacySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/compute/route" {
			nonce := r.Header.Get("X-Mypeless-Nonce")
			mac := hmac.New(sha256.New, []byte(token))
			mac.Write([]byte("mypeless-route:" + nonce))
			w.Header().Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/api/compute/speedtest/down" {
			http.NotFound(w, r)
			return
		}
		if !legacyActive.CompareAndSwap(0, 1) {
			legacy429.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "busy"})
			return
		}
		defer legacyActive.Store(0)
		legacy200.Add(1)
		w.Header().Set("Content-Type", "application/octet-stream")
		// Hold the single slot briefly so sibling streams deterministically hit 429.
		time.Sleep(60 * time.Millisecond)
		_, _ = w.Write(make([]byte, 256<<10))
	}))
	defer legacySrv.Close()

	lHost, lPortStr, _ := net.SplitHostPort(legacySrv.Listener.Addr().String())
	lPort, _ := strconv.Atoi(lPortStr)
	legacyRes, err := runHTTPRawSpeedTest(t.Context(), lHost, lPort, token, "dev1", 2, legacySrv.Client().Transport, nil)
	if err != nil {
		t.Fatalf("legacy 429 fallback must succeed seamlessly, got err: %v", err)
	}
	if legacyRes.DownMbps <= 0 || legacy200.Load() == 0 || legacy429.Load() == 0 {
		t.Fatalf("unexpected legacy fallback stats: res=%+v ok200=%d busy429=%d", legacyRes, legacy200.Load(), legacy429.Load())
	}
}

func TestIsSameSubnetEloOP7PNoFalseCrossSubnet(t *testing.T) {
	_, op7pNet, err := net.ParseCIDR("10.1.0.209/16")
	if err != nil {
		t.Fatal(err)
	}
	networks := []net.Addr{op7pNet}
	if !isSameSubnetWithAddrs("10.1.0.99", networks) {
		t.Fatal("10.1.0.99 must be classified as same subnet as 10.1.0.209/16")
	}
	if isSameSubnetWithAddrs("192.168.50.50", networks) {
		t.Fatal("192.168.50.50 must be classified as cross subnet vs 10.1.0.209/16")
	}
}

func TestDiagnoseLinkBottleneckAndUIRender(t *testing.T) {
	cases := []struct {
		name       string
		ice        icePairInfo
		res        speedTestResult
		lang       domain.Language
		wantSubstr string
		wantEmpty  bool
	}{
		{
			name:       "host/prflx NAT zh",
			ice:        icePairInfo{Available: true, LocalType: "host", RemoteType: "prflx"},
			res:        speedTestResult{Channel: diagChannelWebRTC, DownMbps: 45},
			lang:       domain.LanguageChinese,
			wantSubstr: "跨网段 NAT",
		},
		{
			name:       "host/prflx NAT detail zh",
			ice:        icePairInfo{Available: true, LocalIP: "192.168.50.50", RemoteIP: "192.168.53.107", LocalType: "host", RemoteType: "prflx"},
			res:        speedTestResult{Channel: diagChannelWebRTC, DownMbps: 45},
			lang:       domain.LanguageChinese,
			wantSubstr: "192.168.50.50 ↔ 192.168.53.107 (host/prflx)",
		},
		{
			name:       "host/prflx NAT detail en",
			ice:        icePairInfo{Available: true, LocalIP: "192.168.50.50", RemoteIP: "192.168.53.107", LocalType: "host", RemoteType: "prflx"},
			res:        speedTestResult{Channel: diagChannelWebRTC, DownMbps: 45},
			lang:       domain.LanguageEnglish,
			wantSubstr: "192.168.50.50 ↔ 192.168.53.107 (host/prflx)",
		},
		{
			name:       "relay en",
			ice:        icePairInfo{Available: true, LocalType: "host", RemoteType: "relay"},
			res:        speedTestResult{Channel: diagChannelHTTP, DownMbps: 80},
			lang:       domain.LanguageEnglish,
			wantSubstr: "NAT or relay",
		},
		{
			name:       "host/host HTTP dual-hop Wi-Fi zh",
			ice:        icePairInfo{Available: true, LocalType: "host", RemoteType: "host"},
			res:        speedTestResult{Channel: diagChannelHTTP, DownMbps: 220},
			lang:       domain.LanguageChinese,
			wantSubstr: "双跳半双工",
		},
		{
			name:       "host/host HTTP 1GbE ceiling zh",
			ice:        icePairInfo{Available: true, LocalType: "host", RemoteType: "host"},
			res:        speedTestResult{Channel: diagChannelHTTP, DownMbps: 910},
			lang:       domain.LanguageChinese,
			wantSubstr: "1GbE",
		},
		{
			name:       "HTTP >960 Mbps en",
			ice:        icePairInfo{Available: true, LocalType: "host", RemoteType: "host"},
			res:        speedTestResult{Channel: diagChannelHTTP, DownMbps: 1380},
			lang:       domain.LanguageEnglish,
			wantSubstr: ">1 Gbps",
		},
		{
			name:      "host/host normal 480M HTTP no false hint",
			ice:       icePairInfo{Available: true, LocalType: "host", RemoteType: "host"},
			res:       speedTestResult{Channel: diagChannelHTTP, DownMbps: 480},
			lang:      domain.LanguageChinese,
			wantEmpty: true,
		},
		{
			name:      "host/host WebRTC 118M no false hint",
			ice:       icePairInfo{Available: true, LocalType: "host", RemoteType: "host"},
			res:       speedTestResult{Channel: diagChannelWebRTC, DownMbps: 118},
			lang:      domain.LanguageChinese,
			wantEmpty: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := diagnoseLinkBottleneck(tc.ice, tc.res, tc.lang)
			if tc.wantEmpty {
				if got != "" {
					t.Fatalf("expected empty hint, got %q", got)
				}
				return
			}
			if !strings.Contains(got, tc.wantSubstr) {
				t.Fatalf("got %q, want substring %q", got, tc.wantSubstr)
			}
		})
	}

	// Render bottleneck hint inside Diagnostics page via ui.Tester.
	origMode := buildinfo.BuildMode
	buildinfo.BuildMode = "debug"
	t.Cleanup(func() { buildinfo.BuildMode = origMode })

	v := render(t, func(remote *app) {
		remote.connected = true
		remote.room = pairing{origin: "https://example.org", code: code}
		remote.info = event{HostName: "Studio Mac", ConnectedIP: "192.168.50.50", LocalIPs: []string{"192.168.50.50"}}
		st := remote.ensureDebugDiag()
		st.channel = diagChannelHTTP
		st.iceOverride = &icePairInfo{
			Available:  true,
			LocalIP:    "192.168.51.21",
			LocalPort:  51000,
			LocalType:  "host",
			RemoteIP:   "192.168.50.50",
			RemotePort: 50000,
			RemoteType: "host",
			Protocol:   "UDP",
		}
		st.runSpeedTestFn = func(ctx context.Context, channel string, durSec int, targetIP string, onProgress func(int, float64)) (speedTestResult, error) {
			return speedTestResult{
				Channel:       diagChannelHTTP,
				TargetIP:      targetIP,
				DurationSec:   durSec,
				DownMbps:      912.5,
				EffectiveMbps: 912.5 * 0.70,
				AvgRTTMs:      1.8,
				P95RTTMs:      3.1,
				JitterMs:      0.4,
			}, nil
		}
	})
	v.Resize(402, 2200)
	v.Frame()
	v.click("设置")
	v.Frame()
	v.click("连接诊断与测速")
	v.Frame()
	v.click("一键测试连接上限")
	v.Frame()

	wantHint := "已接近 1GbE 千兆网口上限，升级 2.5G 有线网口 + 160MHz Wi-Fi 可突破千兆"
	if !v.HasText(wantHint) {
		t.Fatalf("expected bottleneck hint %q on diagnostics page, got %v", wantHint, v.Texts())
	}
}

type mockMobileBufSetter struct {
	limit    int
	gotRead  int
	gotWrite int
}

func (m *mockMobileBufSetter) SetReadBuffer(n int) error {
	if n > m.limit {
		return errors.New("enobufs")
	}
	m.gotRead = n
	return nil
}

func (m *mockMobileBufSetter) SetWriteBuffer(n int) error {
	if n > m.limit {
		return errors.New("enobufs")
	}
	m.gotWrite = n
	return nil
}

func TestMobileBufferedUDPNetAndDiagDoneRouting(t *testing.T) {
	// 1. Buffer fallback behavior.
	m := &mockMobileBufSetter{limit: 2 << 20}
	tuneMobileUDPSocketBuffers(m, mobileICEUDPSocketBufBytes)
	if m.gotRead != 2<<20 || m.gotWrite != 2<<20 {
		t.Fatalf("expected 2 MiB fallback, got read=%d write=%d", m.gotRead, m.gotWrite)
	}

	// 2. Real UDP listen/dial/close + concurrent -race check.
	n, err := newMobileBufferedUDPNet(mobileICEUDPSocketBufBytes)
	if err != nil {
		t.Fatalf("newMobileBufferedUDPNet failed: %v", err)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := n.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if err != nil {
				t.Errorf("ListenUDP failed: %v", err)
				return
			}
			if c.LocalAddr() == nil {
				t.Errorf("LocalAddr nil")
			}
			if err := c.Close(); err != nil {
				t.Errorf("Close failed: %v", err)
			}
		}()
	}
	wg.Wait()

	// 3. Reliable speedtest-done routing by testID.
	peer := &client{}
	ch := make(chan []byte, 2)
	peer.registerDiagDone("st-42", ch)
	defer peer.unregisterDiagDone("st-42")

	peer.handleDiagDone([]byte(`{"type":"speedtest-done","id":"st-other","sentPackets":1}`))
	select {
	case got := <-ch:
		t.Fatalf("unexpected delivery for mismatched ID: %s", got)
	default:
	}

	peer.handleDiagDone([]byte(`{"type":"speedtest-done","id":"st-42","sentPackets":100}`))
	select {
	case got := <-ch:
		if !strings.Contains(string(got), `"sentPackets":100`) {
			t.Fatalf("unexpected payload: %s", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for routed speedtest-done")
	}
}
