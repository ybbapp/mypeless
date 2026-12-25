package mobileapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

func TestVoiceArmURL(t *testing.T) {
	for _, raw := range []string{"mypeless-remote://voice-arm", "mypeless-remote://voice-arm?start=1", "mypeless-remote-beta://voice-arm?start=1"} {
		if got := parseRemoteActionURL(raw); got != "voice-arm" {
			t.Fatalf("%q parsed as %q", raw, got)
		}
		calls := 0
		new(app).handleOpenURL(raw, func(method string) {
			calls++
			args, _ := remoteActionArgs(method, raw).(map[string]string)
			if method != "voiceArm" || args["url"] != raw {
				t.Fatalf("%q dispatched as %q without original URL", raw, method)
			}
		})
		if calls != 1 {
			t.Fatalf("%q made %d calls", raw, calls)
		}
	}
}

func TestHandleMicStateSilencedRecoveryAndDedupLog(t *testing.T) {
	dir := t.TempDir()
	setConnLogDir(dir)
	t.Cleanup(func() { setConnLogDir("") })

	view := render(t, nil)
	remote := view.remote
	remote.window = new(mygo.Window)
	remote.peer = new(client)
	remote.connected = true
	remote.micAuthorized = true
	remote.micCancel = func() {}
	remote.micLive = false
	remote.micReason = "opening"

	readLines := func() []string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, connLogFileName))
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			t.Fatal(err)
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			return nil
		}
		return strings.Split(trimmed, "\n")
	}

	if !remote.handleMicState([]byte(`{"ready":true,"reason":"live"}`)) {
		t.Fatal("expected live micState to be handled")
	}
	if !remote.micLive || remote.micReason != "" {
		t.Fatalf("got micLive=%t reason=%q, want true / empty", remote.micLive, remote.micReason)
	}
	if lines := readLines(); len(lines) != 1 || !strings.Contains(lines[0], "live=true") {
		t.Fatalf("unexpected log lines after live: %v", lines)
	}

	// Duplicate live event must not spam conn.log.
	if !remote.handleMicState([]byte(`{"ready":true,"reason":"live"}`)) {
		t.Fatal("expected duplicate live micState to be handled")
	}
	if lines := readLines(); len(lines) != 1 {
		t.Fatalf("expected no duplicate log line, got %v", lines)
	}

	// Silenced via ready=false + reason=silenced.
	if !remote.handleMicState([]byte(`{"ready":false,"reason":"silenced"}`)) {
		t.Fatal("expected silenced micState to be handled")
	}
	if remote.micLive || remote.micReason != "silenced" {
		t.Fatalf("got micLive=%t reason=%q, want false / silenced", remote.micLive, remote.micReason)
	}
	if got := remote.micBlockedText(); got != "还不能说话 · 麦克风被系统静音" {
		t.Fatalf("micBlockedText() = %q", got)
	}
	if lines := readLines(); len(lines) != 2 || !strings.Contains(lines[1], "live=false reason=silenced") {
		t.Fatalf("unexpected log lines after silenced: %v", lines)
	}

	// Silenced via silenced=true even if ready=true must stay silenced and not duplicate log.
	if !remote.handleMicState([]byte(`{"ready":true,"silenced":true}`)) {
		t.Fatal("expected silenced=true micState to be handled")
	}
	if remote.micLive || remote.micReason != "silenced" {
		t.Fatalf("got micLive=%t reason=%q, want false / silenced", remote.micLive, remote.micReason)
	}
	if lines := readLines(); len(lines) != 2 {
		t.Fatalf("expected no duplicate log line for silenced=true, got %v", lines)
	}

	// Recovery back to live resumes pending voice start and logs once.
	remote.starting = true
	if !remote.handleMicState([]byte(`{"ready":true,"reason":"live"}`)) {
		t.Fatal("expected recovery micState to be handled")
	}
	if !remote.micLive || remote.micReason != "" {
		t.Fatalf("got micLive=%t reason=%q, want true / empty", remote.micLive, remote.micReason)
	}
	if remote.starting || len(view.messages) != 1 || view.last().Action != "start" {
		t.Fatalf("expected pending voice start to resume, starting=%t messages=%v", remote.starting, view.messages)
	}
	if lines := readLines(); len(lines) != 3 || !strings.Contains(lines[2], "live=true") {
		t.Fatalf("unexpected log lines after recovery: %v", lines)
	}

	// Ignored when session cannot accept PCM.
	remote.micAuthorized = false
	if remote.handleMicState([]byte(`{"ready":false,"reason":"silenced"}`)) {
		t.Fatal("expected micState to be ignored when !acceptPCM()")
	}
	if !remote.micLive || remote.micReason != "" {
		t.Fatalf("state mutated when !acceptPCM(): live=%t reason=%q", remote.micLive, remote.micReason)
	}
	if lines := readLines(); len(lines) != 3 {
		t.Fatalf("unexpected log line when !acceptPCM(): %v", lines)
	}
}

func TestMaybeResumeMicOnForeground(t *testing.T) {
	base := func() *app {
		a := newApp(silentHaptics{}, nil)
		a.window = new(mygo.Window)
		a.connected = true
		a.peer = new(client)
		a.micCancel = func() {}
		return a
	}

	var calls []string
	call := func(method string) { calls = append(calls, method) }

	a := base()
	a.maybeResumeMicOnForeground("android", call)
	if len(calls) != 1 || calls[0] != "resumeMic" {
		t.Fatalf("android foreground got calls=%v, want [resumeMic]", calls)
	}

	for name, tc := range map[string]struct {
		goos   string
		mutate func(*app)
	}{
		"ios":          {goos: "ios"},
		"darwin":       {goos: "darwin"},
		"disconnected": {goos: "android", mutate: func(a *app) { a.connected = false }},
		"reconnecting": {goos: "android", mutate: func(a *app) { a.reconnecting = true }},
		"muted":        {goos: "android", mutate: func(a *app) { a.muted = true }},
		"disarmed":     {goos: "android", mutate: func(a *app) { a.micCancel = nil }},
		"opening":      {goos: "android", mutate: func(a *app) { a.micOpening = true }},
		"backgrounded": {goos: "android", mutate: func(a *app) { a.backgrounded = true; a.prefs.KeepAlive = false }},
	} {
		t.Run(name, func(t *testing.T) {
			calls = nil
			app := base()
			if tc.mutate != nil {
				tc.mutate(app)
			}
			app.maybeResumeMicOnForeground(tc.goos, call)
			if len(calls) != 0 {
				t.Fatalf("expected no resumeMic call, got %v", calls)
			}
		})
	}
}

type countingHaptics struct {
	lights    int
	successes int
}

func (h *countingHaptics) Light()     { h.lights++ }
func (h *countingHaptics) Medium()    {}
func (h *countingHaptics) Selection() {}
func (h *countingHaptics) Success()   { h.successes++ }

func TestStartVoiceOptimisticAndRollback(t *testing.T) {
	dir := t.TempDir()
	setConnLogDir(dir)
	t.Cleanup(func() { setConnLogDir("") })

	haptics := &countingHaptics{}
	view := render(t, nil)
	remote := view.remote
	remote.pad.haptic = haptics
	remote.window = new(mygo.Window)
	remote.peer = new(client)
	remote.connected = true
	remote.micAuthorized = true
	remote.micCancel = func() {}
	remote.micOpening = true
	remote.micLive = false
	remote.micReason = "opening"

	// Tap mic while mic is not live yet -> immediate optimistic starting state + light haptic without blocking.
	remote.startVoice()
	if !remote.starting {
		t.Fatal("expected optimistic starting=true while mic is opening")
	}
	if haptics.lights != 1 {
		t.Fatalf("expected 1 light haptic on tap, got %d", haptics.lights)
	}
	if remote.voiceTapAt.IsZero() {
		t.Fatal("expected voiceTapAt to be recorded on tap")
	}
	if len(view.messages) != 0 {
		t.Fatalf("expected no dictation start message before micLive, got %v", view.messages)
	}

	// Duplicate tap while starting must not emit duplicate haptic.
	remote.startVoice()
	if haptics.lights != 1 {
		t.Fatalf("expected no duplicate haptic on repeated tap, got %d", haptics.lights)
	}

	// When micState transitions to live, pending optimistic start resumes immediately and logs timing.
	if !remote.handleMicState([]byte(`{"ready":true,"reason":"live"}`)) {
		t.Fatal("expected live micState to be handled")
	}
	if remote.starting {
		t.Fatal("expected starting=false after resuming dictation")
	}
	if !remote.voiceTapAt.IsZero() {
		t.Fatal("expected voiceTapAt to be cleared after micLive")
	}
	if len(view.messages) != 1 || view.last().Action != "start" {
		t.Fatalf("expected dictation start message, got %v", view.messages)
	}
	if haptics.lights != 1 {
		t.Fatalf("expected exactly 1 light haptic across optimistic start + micLive resume (no double haptic), got %d", haptics.lights)
	}
	data, err := os.ReadFile(filepath.Join(dir, connLogFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mic timing: event=micLive") {
		t.Fatalf("expected micLive timing log, got:\n%s", string(data))
	}

	// Cleanup / rollback clears optimistic starting state and timestamp.
	remote.micLive = false
	remote.pendingStart = false
	remote.localVoice = false
	remote.starting = true
	remote.voiceTapAt = remote.now()
	remote.cleanupVoice()
	if remote.starting || !remote.voiceTapAt.IsZero() {
		t.Fatalf("expected rollback to clear starting and voiceTapAt, got starting=%t voiceTapAt=%v", remote.starting, remote.voiceTapAt)
	}

	// Disconnected tap must not enter optimistic starting state or fire haptic.
	haptics.lights = 0
	remote.connected = false
	remote.startVoice()
	if remote.starting || haptics.lights != 0 {
		t.Fatalf("expected no optimistic start when disconnected, starting=%t lights=%d", remote.starting, haptics.lights)
	}
}
