package ui

import (
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"testing"
	"time"
)

func TestAudioTicksOnlyNotifyWaveform(t *testing.T) {
	var s *appState
	var page, wave, phone, qr int
	tt := mygoui.NewTester(func() {
		s = newAppState(nil, nil, MainViewOptions{}, mygoui.Current())
		matrix := phoneQRMatrix(s)
		mygoui.Effect(func() { _ = s.snap.Get(); page++ })
		mygoui.Effect(func() { _ = s.levels.Get(); wave++ })
		mygoui.Effect(func() { _ = s.phoneState.Get(); phone++ })
		mygoui.Effect(func() { _ = matrix.Get(); qr++ })
		mygoui.Box()
	}, 200, 200)
	defer s.cancel()
	snap := s.snap.Peek()
	snap.Capsule.Phase = domain.CapsuleListening
	s.applySnapshot(snap)
	tt.Advance(time.Millisecond)
	before, meters := page, wave
	for i := 1; i <= 8; i++ {
		snap.Revision++
		snap.Capsule.Duration += 50 * time.Millisecond
		snap.Capsule.Levels = []float32{float32(i) / 10}
		s.applySnapshot(snap)
		tt.Advance(time.Millisecond)
	}
	if page != before || wave != meters+8 {
		t.Fatalf("page +%d, waveform +%d", page-before, wave-meters)
	}
	snap.Settings.AudioDeviceID = "phone"
	s.applySnapshot(snap)
	tt.Advance(time.Millisecond)
	if page != before+1 || s.settingsRevision.Peek() != 0 || s.settingsDraft.Peek().AudioDeviceID != "phone" {
		t.Fatal("audio routing must update in place")
	}
	st := domain.PhoneMicState{Invite: "invite", QR: [][]bool{{true}}}
	s.phoneState.Set(st)
	tt.Advance(time.Millisecond)
	calls, paints := phone, qr
	st.QR = [][]bool{{true}}
	s.phoneState.Set(st)
	tt.Advance(time.Millisecond)
	if phone != calls {
		t.Fatal("identical phone state notified listeners")
	}
	st.Level = .8
	st.Packets++
	s.phoneState.Set(st)
	tt.Advance(time.Millisecond)
	if phone != calls+1 || qr != paints {
		t.Fatal("phone traffic invalidated QR")
	}
	st.QR = [][]bool{{false}}
	s.phoneState.Set(st)
	tt.Advance(time.Millisecond)
	if qr != paints+1 {
		t.Fatal("missed same-size QR update")
	}
}
