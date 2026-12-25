package mobileapp

import (
	"slices"
	"strings"
	"testing"
)

func TestLiveActivityActionURLs(t *testing.T) {
	cases := map[string]string{
		"mypeless://live/stop-mic":               "live/stop-mic",
		"mypeless://live/open-desktop":           "live/open-desktop",
		"mypeless-beta://live/stop-mic":          "live/stop-mic",
		"mypeless-beta://live/open-desktop":      "live/open-desktop",
		"mypeless-remote://live/stop-mic":        "live/stop-mic",
		"mypeless-remote://live/open-desktop":    "live/open-desktop",
		"mypeless-remote-beta://live/stop-mic":   "live/stop-mic",
		"mypeless-remote-beta://live/open-desktop": "live/open-desktop",
		"mypeless://live/stop-mic?from=island":   "live/stop-mic",
		"mypeless://dictate":                     "",
		"mypeless://pair#abc":                    "",
		"mypeless-remote://voice-arm?start=1":    "voice-arm",
	}
	for raw, want := range cases {
		if got := parseRemoteActionURL(raw); got != want {
			t.Errorf("parseRemoteActionURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestLiveActivityStopMicAndOpenDesktopCallbacks(t *testing.T) {
	var sent []command
	var payloads []map[string]any
	r := newApp(silentHaptics{}, func(cmd command) bool {
		sent = append(sent, cmd)
		return true
	})
	r.liveActivityFn = func(method string, payload map[string]any) {
		payloads = append(payloads, payload)
	}
	r.connected = true
	r.info.HostName = "elo.local"
	r.desktop.state.Available = true
	r.desktop.state.Active = false
	r.control = event{Type: "control-state", IsController: true}

	// stop-mic must invoke voiceDisarm native callback.
	var nativeMethods []string
	r.handleOpenURL("mypeless://live/stop-mic", func(method string) {
		nativeMethods = append(nativeMethods, method)
	})
	if !slices.Equal(nativeMethods, []string{"voiceDisarm"}) {
		t.Fatalf("stop-mic native calls = %v, want [voiceDisarm]", nativeMethods)
	}
	if len(payloads) != 1 || payloads[0]["hostName"] != "elo" || payloads[0]["connected"] != true {
		t.Fatalf("unexpected syncLiveActivity payload: %+v", payloads)
	}

	// open-desktop while backgrounded should defer until active.
	r.backgrounded = true
	r.settings = true
	r.handleOpenURL("mypeless://live/open-desktop", nil)
	if !r.pendingLiveOpenDesktop || r.settings || r.desktop.open {
		t.Fatalf("expected deferred open-desktop: pending=%t settings=%t open=%t", r.pendingLiveOpenDesktop, r.settings, r.desktop.open)
	}

	// Once foregrounded, open-desktop enters desktop view.
	r.backgrounded = false
	r.pendingLiveOpenDesktop = false
	r.openDesktopFromLiveActivity()
	if !r.desktop.open {
		t.Fatal("expected desktop.open = true after openDesktopFromLiveActivity")
	}
	if len(sent) == 0 || sent[0].Type != "screen" || sent[0].Action != "start" {
		t.Fatalf("expected screen/start command, got %+v", sent)
	}
}

func TestLiveActivityStateSyncAndDedup(t *testing.T) {
	var calls []map[string]any
	r := newApp(silentHaptics{}, nil)
	r.liveActivityFn = func(method string, payload map[string]any) {
		if method == "syncLiveActivity" {
			calls = append(calls, payload)
		}
	}

	// Initially disconnected -> matches zero snapshot, no redundant call.
	r.syncLiveActivity()
	if len(calls) != 0 {
		t.Fatalf("expected no initial disconnected call, got %v", calls)
	}

	// Connect with host name (strips .local).
	r.connected = true
	r.info.HostName = "elm.local"
	r.control = event{Type: "control-state", IsController: true}
	r.syncLiveActivity()
	if len(calls) != 1 || calls[0]["hostName"] != "elm" || calls[0]["desktopActive"] != false || calls[0]["voicePhase"] != "" {
		t.Fatalf("unexpected connect payload: %+v", calls)
	}

	// Duplicate sync is suppressed.
	r.syncLiveActivity()
	if len(calls) != 1 {
		t.Fatalf("expected deduped sync, got %d calls", len(calls))
	}

	// Desktop active transitions properly.
	r.desktop.open = true
	r.desktop.state.Active = true
	r.syncLiveActivity()
	if len(calls) != 2 || calls[1]["desktopActive"] != true {
		t.Fatalf("expected desktopActive=true, got %+v", calls)
	}

	// Voice phases override on caption.
	r.caption = event{Type: "caption", Phase: "listening"}
	r.syncLiveActivity()
	r.caption = event{Type: "caption", Phase: "transcribing"}
	r.syncLiveActivity()
	r.caption = event{Type: "caption", Phase: "polishing"}
	r.syncLiveActivity()
	if len(calls) != 5 || calls[2]["voicePhase"] != "listening" || calls[3]["voicePhase"] != "transcribing" || calls[4]["voicePhase"] != "polishing" {
		t.Fatalf("unexpected voice phase sequence: %+v", calls)
	}

	// Disconnect / end immediately clears state.
	r.connected = false
	r.desktop.open = false
	r.desktop.state.Active = false
	r.syncLiveActivity()
	if len(calls) != 6 || calls[5]["connected"] != false || calls[5]["desktopActive"] != false || calls[5]["voicePhase"] != "" {
		t.Fatalf("expected cleared state on disconnect, got %+v", calls)
	}
}

func TestLiveActivityHostNameSanitization(t *testing.T) {
	if got := liveActivityHostName(""); got != "Mypeless" {
		t.Fatalf("empty = %q", got)
	}
	if got := liveActivityHostName("  elo.local  "); got != "elo" {
		t.Fatalf("elo.local = %q", got)
	}
	long := strings.Repeat("a", 40)
	if got := liveActivityHostName(long); len([]rune(got)) != 24 {
		t.Fatalf("long name len = %d, want 24", len([]rune(got)))
	}
}
