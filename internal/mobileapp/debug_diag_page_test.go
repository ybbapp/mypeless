package mobileapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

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
