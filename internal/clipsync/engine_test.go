package clipsync

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestSettingsAndDomainHelpers(t *testing.T) {
	cases := []struct {
		in   domain.ClipboardSyncMode
		want domain.ClipboardSyncMode
	}{
		{"", domain.ClipboardSyncSmart},
		{"smart", domain.ClipboardSyncSmart},
		{" SMART ", domain.ClipboardSyncSmart},
		{"auto", domain.ClipboardSyncAuto},
		{"Auto", domain.ClipboardSyncAuto},
		{"manual", domain.ClipboardSyncManual},
		{"off", domain.ClipboardSyncOff},
		{"unknown", domain.ClipboardSyncSmart},
	}
	for _, tc := range cases {
		got := (domain.ClipboardSyncSettings{Mode: tc.in}).Normalized()
		if got.Mode != tc.want {
			t.Fatalf("Normalized(%q) = %q, want %q", tc.in, got.Mode, tc.want)
		}
	}

	if preview := domain.ClipboardPreview("  hello\n\tworld   again  ", 20); preview != "hello world again" {
		t.Fatalf("ClipboardPreview = %q, want %q", preview, "hello world again")
	}
	if preview := domain.ClipboardPreview("你好世界和平安康", 4); preview != "你好世界…" {
		t.Fatalf("ClipboardPreview UTF-8 truncation = %q, want %q", preview, "你好世界…")
	}
}

func TestObserveLocalValidationAndDedup(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	eng := NewEngine(Config{
		SelfDeviceID: "mac-1",
		SelfName:     "MacBook Pro",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncSmart,
		Now:          clk.Now,
	})

	// Concealed, empty, whitespace-only, invalid UTF-8, and oversized texts must be rejected.
	if _, ok := eng.ObserveLocal("secret-pass", true); ok {
		t.Fatal("concealed text must not broadcast")
	}
	if len(eng.History()) != 0 {
		t.Fatalf("concealed text must not enter history, got %d items", len(eng.History()))
	}
	if _, ok := eng.ObserveLocal("", false); ok {
		t.Fatal("empty text must not broadcast")
	}
	if _, ok := eng.ObserveLocal("   \n\t  ", false); ok {
		t.Fatal("whitespace-only text must not broadcast")
	}
	if _, ok := eng.ObserveLocal(string([]byte{0xff, 0xfe, 'a'}), false); ok {
		t.Fatal("invalid UTF-8 must not broadcast")
	}
	oversized := strings.Repeat("a", domain.MaxClipboardSyncBytes+1)
	if _, ok := eng.ObserveLocal(oversized, false); ok {
		t.Fatal("text exceeding MaxClipboardSyncBytes must not broadcast")
	}

	// Exact MaxClipboardSyncBytes is allowed.
	maxAllowed := strings.Repeat("b", domain.MaxClipboardSyncBytes)
	item, ok := eng.ObserveLocal(maxAllowed, false)
	if !ok {
		t.Fatal("text at MaxClipboardSyncBytes should broadcast")
	}
	if item.ByteLen != domain.MaxClipboardSyncBytes || item.OriginDeviceID != "mac-1" || item.OriginPlatform != "macos" {
		t.Fatalf("unexpected item metadata: %+v", item)
	}

	// Identical text must be deduplicated.
	if _, ok := eng.ObserveLocal(maxAllowed, false); ok {
		t.Fatal("duplicate local text must not re-broadcast")
	}

	// CRLF vs LF normalization deduplicates identical multiline content.
	if _, ok := eng.ObserveLocal("line1\nline2", false); !ok {
		t.Fatal("new multiline text should broadcast")
	}
	if _, ok := eng.ObserveLocal("line1\r\nline2", false); ok {
		t.Fatal("CRLF variant of identical text must deduplicate")
	}

	// Concealed copy clears lastLocalHash so intentionally copying the previous
	// safe text afterward can broadcast again, without storing the secret.
	if _, ok := eng.ObserveLocal("1password-secret", true); ok {
		t.Fatal("concealed copy must not broadcast")
	}
	if _, ok := eng.ObserveLocal("line1\nline2", false); !ok {
		t.Fatal("re-copying previous text after a concealed clipboard change should broadcast")
	}
	for _, h := range eng.History() {
		if strings.Contains(h.Text, "secret") {
			t.Fatalf("concealed text leaked into history: %+v", h)
		}
	}
}

func TestEchoSuppressionAndNoPingPong(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	eng := NewEngine(Config{
		SelfDeviceID: "mac-1",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncSmart,
		Now:          clk.Now,
	})

	remoteItem := domain.ClipboardSyncItem{
		ID:             "remote-1",
		SHA256:         HashText("from android"),
		Text:           "from android",
		OriginDeviceID: "android-1",
		OriginName:     "Pixel",
		OriginPlatform: "android",
		CreatedAtMs:    clk.Now().UnixMilli(),
	}

	apply, accepted := eng.ReceiveRemote(remoteItem, "old mac text", "android")
	if !apply || !accepted {
		t.Fatalf("ReceiveRemote(smart, android) = (%v, %v), want (true, true)", apply, accepted)
	}

	// Immediate local watcher poll seeing the applied remote text must NOT re-broadcast.
	clk.Advance(200 * time.Millisecond)
	if _, ok := eng.ObserveLocal("from android", false); ok {
		t.Fatal("echo within 4s window must be suppressed")
	}

	// Even after the 4s window, if clipboard still holds the same hash, do not re-broadcast.
	clk.Advance(5 * time.Second)
	if _, ok := eng.ObserveLocal("from android", false); ok {
		t.Fatal("unchanged clipboard still matching applied hash must not re-broadcast")
	}

	// If user copies something else and then AFTER the 4s window intentionally copies
	// the old text again, it should broadcast.
	if _, ok := eng.ObserveLocal("something else", false); !ok {
		t.Fatal("new local copy should broadcast")
	}
	clk.Advance(5 * time.Second)
	if _, ok := eng.ObserveLocal("from android", false); !ok {
		t.Fatal("intentional re-copy after echo window and intermediate change should broadcast")
	}
}

func TestHandoffSameContentDedupZeroDuplicateWrite(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	eng := NewEngine(Config{
		SelfDeviceID: "mac-1",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncAuto,
		Now:          clk.Now,
	})

	// Apple Handoff already placed "handoff note" on the local macOS pasteboard.
	remoteItem := domain.ClipboardSyncItem{
		ID:             "ios-1",
		SHA256:         HashText("handoff note"),
		Text:           "handoff note",
		OriginDeviceID: "iphone-1",
		OriginName:     "Evlic's iPhone",
		OriginPlatform: "ios",
		CreatedAtMs:    clk.Now().UnixMilli(),
	}

	apply, accepted := eng.ReceiveRemote(remoteItem, "handoff note", "ios")
	if apply {
		t.Fatal("identical local clipboard content (Handoff already synced) must NOT rewrite local clipboard")
	}
	if !accepted {
		t.Fatal("Handoff-deduped remote item should still be accepted into history")
	}

	hist := eng.History()
	if len(hist) != 1 || hist[0].OriginDeviceID != "iphone-1" || hist[0].OriginName != "Evlic's iPhone" {
		t.Fatalf("expected history ring updated with remote origin, got %+v", hist)
	}

	// Next local poll seeing the same Handoff text must not echo it back out.
	clk.Advance(300 * time.Millisecond)
	if _, ok := eng.ObserveLocal("handoff note", false); ok {
		t.Fatal("Handoff-deduped content must not echo back on next local poll")
	}
}

func TestStaleRemotePacketDoesNotOverwriteNewerLocalClipboard(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 10, 0, time.UTC))
	eng := NewEngine(Config{
		SelfDeviceID: "mac-1",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncAuto,
		Now:          clk.Now,
	})

	// User copies fresh text locally at t=10s.
	if _, ok := eng.ObserveLocal("fresh local copy", false); !ok {
		t.Fatal("fresh local copy should broadcast")
	}

	// Slow packet created 2.5s earlier (> 1.5s skew tolerance) arrives at t=10.2s.
	clk.Advance(200 * time.Millisecond)
	stale := domain.ClipboardSyncItem{
		ID:             "stale-1",
		Text:           "stale remote copy",
		OriginDeviceID: "win-1",
		OriginPlatform: "windows",
		CreatedAtMs:    clk.Now().Add(-2500 * time.Millisecond).UnixMilli(),
	}
	apply, accepted := eng.ReceiveRemote(stale, "fresh local copy", "windows")
	if apply {
		t.Fatal("stale remote packet (>1.5s behind local change) must NOT overwrite local clipboard")
	}
	if !accepted {
		t.Fatal("stale remote packet should still be preserved in history ring")
	}
	if _, found := eng.FindByID("stale-1"); !found {
		t.Fatal("stale item should be accessible in history ring")
	}

	// A packet within 1.5s skew (e.g. 500ms earlier) is still applied.
	nearFresh := domain.ClipboardSyncItem{
		ID:             "fresh-remote",
		Text:           "near fresh remote",
		OriginDeviceID: "win-1",
		OriginPlatform: "windows",
		CreatedAtMs:    clk.Now().Add(-500 * time.Millisecond).UnixMilli(),
	}
	apply, accepted = eng.ReceiveRemote(nearFresh, "fresh local copy", "windows")
	if !apply || !accepted {
		t.Fatalf("remote packet within 1.5s skew should apply, got (%v, %v)", apply, accepted)
	}
}

func TestReceiveRemoteValidation(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	eng := NewEngine(Config{
		SelfDeviceID: "mac-1",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncAuto,
		Now:          clk.Now,
	})

	// Own device echo rejected.
	apply, accepted := eng.ReceiveRemote(domain.ClipboardSyncItem{
		Text:           "own text",
		OriginDeviceID: "mac-1",
	}, "", "macos")
	if apply || accepted {
		t.Fatalf("self-origin item must be rejected, got (%v, %v)", apply, accepted)
	}

	// Tampered SHA-256 rejected.
	apply, accepted = eng.ReceiveRemote(domain.ClipboardSyncItem{
		Text:           "hello",
		SHA256:         strings.Repeat("0", 64),
		OriginDeviceID: "android-1",
	}, "", "android")
	if apply || accepted {
		t.Fatalf("mismatched SHA256 must be rejected, got (%v, %v)", apply, accepted)
	}

	// Raw CRLF hash from a Windows sender is accepted and canonicalized.
	crlfText := "win\r\nline"
	rawSum := sha256.Sum256([]byte(crlfText))
	apply, accepted = eng.ReceiveRemote(domain.ClipboardSyncItem{
		Text:           crlfText,
		SHA256:         hex.EncodeToString(rawSum[:]),
		OriginDeviceID: "win-1",
		OriginPlatform: "windows",
	}, "", "windows")
	if !apply || !accepted {
		t.Fatalf("valid raw-CRLF hashed item should be accepted, got (%v, %v)", apply, accepted)
	}
	latest, ok := eng.Latest()
	if !ok || latest.SHA256 != HashText(crlfText) {
		t.Fatalf("expected canonicalized hash %s, got %+v", HashText(crlfText), latest)
	}

	// Invalid UTF-8, empty, oversized rejected.
	for _, bad := range []string{"", "   ", string([]byte{0xff}), strings.Repeat("x", domain.MaxClipboardSyncBytes+1)} {
		if a, ok := eng.ReceiveRemote(domain.ClipboardSyncItem{
			Text:           bad,
			OriginDeviceID: "android-1",
		}, "", "android"); a || ok {
			t.Fatalf("invalid remote text len=%d should be rejected", len(bad))
		}
	}

	// Off mode rejects everything.
	eng.SetMode(domain.ClipboardSyncOff)
	if a, ok := eng.ReceiveRemote(domain.ClipboardSyncItem{
		Text:           "blocked when off",
		OriginDeviceID: "android-1",
	}, "", "android"); a || ok {
		t.Fatalf("off mode must reject remote items, got (%v, %v)", a, ok)
	}
}

func TestSuppressOwnWriteForProtectClipboard(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	eng := NewEngine(Config{
		SelfDeviceID: "mac-1",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncSmart,
		Now:          clk.Now,
	})

	// User already had "original clip" synced.
	if _, ok := eng.ObserveLocal("original clip", false); !ok {
		t.Fatal("initial copy should broadcast")
	}

	// Mypeless ProtectClipboard injects temporary dictation text and restores original.
	eng.SuppressOwnWrite("temporary dictation injection")
	eng.SuppressOwnWrite("original clip")

	clk.Advance(100 * time.Millisecond)
	if _, ok := eng.ObserveLocal("temporary dictation injection", false); ok {
		t.Fatal("suppressed ProtectClipboard write must NOT broadcast")
	}
	clk.Advance(300 * time.Millisecond)
	if _, ok := eng.ObserveLocal("original clip", false); ok {
		t.Fatal("restored original clipboard must NOT re-broadcast")
	}

	// History must contain only the real user copy.
	hist := eng.History()
	if len(hist) != 1 || hist[0].Text != "original clip" {
		t.Fatalf("unexpected history after suppressed paste: %+v", hist)
	}

	// After suppression window expires, an intentional copy of the same phrase broadcasts.
	clk.Advance(5 * time.Second)
	if _, ok := eng.ObserveLocal("temporary dictation injection", false); !ok {
		t.Fatal("intentional copy after suppression window expires should broadcast")
	}
}

func TestSmartVsAutoVsManualPlatformPolicy(t *testing.T) {
	cases := []struct {
		mode     domain.ClipboardSyncMode
		platform string
		want     bool
	}{
		// smart: non-Apple auto-writes, Apple peers use non-intrusive Offer.
		{domain.ClipboardSyncSmart, "android", true},
		{domain.ClipboardSyncSmart, "windows", true},
		{domain.ClipboardSyncSmart, "web", true},
		{domain.ClipboardSyncSmart, "ios", false},
		{domain.ClipboardSyncSmart, "ipados", false},
		{domain.ClipboardSyncSmart, "macos", false},
		{domain.ClipboardSyncSmart, "", false},
		// auto: all peers auto-write.
		{domain.ClipboardSyncAuto, "ios", true},
		{domain.ClipboardSyncAuto, "ipados", true},
		{domain.ClipboardSyncAuto, "macos", true},
		{domain.ClipboardSyncAuto, "android", true},
		{domain.ClipboardSyncAuto, "windows", true},
		{domain.ClipboardSyncAuto, "web", true},
		// manual & off: never auto-write.
		{domain.ClipboardSyncManual, "android", false},
		{domain.ClipboardSyncManual, "windows", false},
		{domain.ClipboardSyncOff, "android", false},
	}

	eng := NewEngine(Config{SelfDeviceID: "mac-1", SelfPlatform: "macos"})
	for _, tc := range cases {
		if got := ShouldAutoWriteForPeer(tc.mode, tc.platform); got != tc.want {
			t.Errorf("ShouldAutoWriteForPeer(%q, %q) = %v, want %v", tc.mode, tc.platform, got, tc.want)
		}
		if got := eng.ShouldAutoWriteForPeer(tc.mode, tc.platform); got != tc.want {
			t.Errorf("eng.ShouldAutoWriteForPeer(%q, %q) = %v, want %v", tc.mode, tc.platform, got, tc.want)
		}
	}

	// Verify smart mode end-to-end with iOS offer + MarkAppliedToLocal.
	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	smartEng := NewEngine(Config{
		SelfDeviceID: "mac-1",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncSmart,
		Now:          clk.Now,
	})
	iosItem := domain.ClipboardSyncItem{
		ID:             "ios-offer-1",
		Text:           "from iphone",
		OriginDeviceID: "iphone-1",
		OriginPlatform: "ios",
		CreatedAtMs:    clk.Now().UnixMilli(),
	}
	apply, accepted := smartEng.ReceiveRemote(iosItem, "mac local", "ios")
	if apply || !accepted {
		t.Fatalf("smart mode iOS item should be offer-only (apply=false, accepted=true), got (%v, %v)", apply, accepted)
	}
	// User clicks "Apply" on offer, writes locally, and marks applied so watcher won't echo.
	smartEng.MarkAppliedToLocal("from iphone")
	if _, ok := smartEng.ObserveLocal("from iphone", false); ok {
		t.Fatal("MarkAppliedToLocal must suppress watcher echo")
	}

	// Manual mode never auto-broadcasts in ObserveLocal, but PrepareManualSend works.
	smartEng.SetMode(domain.ClipboardSyncManual)
	if _, ok := smartEng.ObserveLocal("manual copy", false); ok {
		t.Fatal("manual mode ObserveLocal must not auto-broadcast")
	}
	manualItem, ok := smartEng.PrepareManualSend("manual copy")
	if !ok || manualItem.Text != "manual copy" {
		t.Fatalf("PrepareManualSend failed: (%+v, %v)", manualItem, ok)
	}
}

func TestHistoryRingCapacityAndDedupPromotion(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	eng := NewEngine(Config{
		SelfDeviceID: "mac-1",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncAuto,
		Now:          clk.Now,
	})

	for i := 1; i <= 15; i++ {
		clk.Advance(time.Second)
		text := fmt.Sprintf("clip-%02d", i)
		if _, ok := eng.ObserveLocal(text, false); !ok {
			t.Fatalf("ObserveLocal(%q) expected broadcast", text)
		}
	}

	hist := eng.History()
	if len(hist) != DefaultHistoryLimit {
		t.Fatalf("history len = %d, want %d", len(hist), DefaultHistoryLimit)
	}
	if hist[0].Text != "clip-15" || hist[9].Text != "clip-06" {
		t.Fatalf("unexpected history bounds: newest=%q oldest=%q", hist[0].Text, hist[9].Text)
	}

	// Re-receiving an existing item promotes it to index 0 without creating a duplicate.
	clk.Advance(time.Second)
	apply, accepted := eng.ReceiveRemote(domain.ClipboardSyncItem{
		ID:             "remote-promo",
		Text:           "clip-08",
		OriginDeviceID: "android-1",
		OriginName:     "Phone",
		OriginPlatform: "android",
		CreatedAtMs:    clk.Now().UnixMilli(),
	}, "clip-15", "android")
	if !apply || !accepted {
		t.Fatalf("expected promotion apply, got (%v, %v)", apply, accepted)
	}

	hist = eng.History()
	if len(hist) != DefaultHistoryLimit {
		t.Fatalf("history len after promotion = %d, want %d", len(hist), DefaultHistoryLimit)
	}
	if hist[0].Text != "clip-08" || hist[0].OriginDeviceID != "android-1" {
		t.Fatalf("expected clip-08 promoted to top with updated origin, got %+v", hist[0])
	}
	seen := make(map[string]int)
	for _, item := range hist {
		seen[item.SHA256]++
		if seen[item.SHA256] > 1 {
			t.Fatalf("duplicate hash in history ring: %s", item.SHA256)
		}
	}

	// Mutating returned slice must not affect engine state.
	hist[0].Text = "mutated"
	latest, ok := eng.Latest()
	if !ok || latest.Text != "clip-08" {
		t.Fatalf("History() must return a copy, engine mutated to %+v", latest)
	}
	if found, ok := eng.FindByHash(HashText("clip-08")); !ok || found.ID != "remote-promo" {
		t.Fatalf("FindByHash failed: (%+v, %v)", found, ok)
	}
}

func TestEngineConcurrentRace(t *testing.T) {
	eng := NewEngine(Config{
		SelfDeviceID: "mac-race",
		SelfPlatform: "macos",
		Mode:         domain.ClipboardSyncSmart,
	})

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			modes := []domain.ClipboardSyncMode{
				domain.ClipboardSyncSmart,
				domain.ClipboardSyncAuto,
				domain.ClipboardSyncManual,
				domain.ClipboardSyncOff,
			}
			for i := range 60 {
				text := fmt.Sprintf("worker-%d-item-%d", id, i%15)
				switch i % 6 {
				case 0:
					eng.ObserveLocal(text, i%11 == 0)
				case 1:
					eng.ReceiveRemote(domain.ClipboardSyncItem{
						Text:           text,
						SHA256:         HashText(text),
						OriginDeviceID: fmt.Sprintf("peer-%d", id),
						OriginPlatform: "android",
						CreatedAtMs:    time.Now().UnixMilli(),
					}, "other", "android")
				case 2:
					eng.SuppressOwnWrite(text)
				case 3:
					eng.MarkAppliedToLocal(text)
				case 4:
					eng.SetMode(modes[(id+i)%len(modes)])
					_ = eng.Mode()
				case 5:
					_ = eng.History()
					_, _ = eng.Latest()
					_, _ = eng.FindByHash(HashText(text))
				}
			}
		}(g)
	}
	wg.Wait()

	if len(eng.History()) > DefaultHistoryLimit {
		t.Fatalf("history exceeded limit: %d", len(eng.History()))
	}
}
