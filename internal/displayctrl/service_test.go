package displayctrl

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type fake struct {
	displays []Display
	notify   func()
	writes   int
	reject   bool
	scale    float32
	slot     string
	blocked  chan struct{}
}

func (f *fake) list(bool) ([]Display, error) {
	var out []Display
	for _, d := range f.displays {
		if d.Online {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fake) subscribe(fn func()) (func(), error) { f.notify = fn; return func() {}, nil }

func (f *fake) enable(d Display, on bool) error {
	p := &f.displays[d.ID-1]
	p.Active = on
	p.Online = on
	return nil
}

func (f *fake) brightness(d Display, v float32) error { f.displays[d.ID-1].Brightness = v; return nil }

func (f *fake) gamma(d Display, v float32) error { f.scale = v; return nil }

func (f *fake) prepare(d Display) (*modeTrial, error) {
	return &modeTrial{restore: func() {
		if f.blocked != nil {
			close(f.blocked)
		}
	}}, nil
}

func (f *fake) mode(d Display, m Mode) error {
	if f.blocked != nil && m.ID == 2 {
		<-f.blocked
	}
	f.displays[d.ID-1].Mode = m
	return nil
}

func (f *fake) profile(d Display, u string) error {
	f.writes++
	f.slot = d.Slot
	f.notify()
	if f.reject {
		return ErrVerify
	}
	if u == "" {
		u = d.FactoryURL
	}
	f.displays[d.ID-1].ProfileURL = u
	return nil
}

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func fixture(t *testing.T) (*Service, *fake) {
	modes := []Mode{{ID: 1, Width: 800}, {ID: 2, Width: 1200}}
	f := &fake{}
	for i, id := range []string{"a", "b", "c"} {
		f.displays = append(f.displays, Display{ID: uint32(i + 1), UUID: id, Physical: true, Online: true, Active: true, Mode: modes[0], Modes: modes, BrightnessSource: "DDC/CI", Brightness: 0.7, Slot: "HDMI HD"})
	}
	s := &Service{b: f, path: filepath.Join(t.TempDir(), "cfg", "display-control.json")}
	must(t, s.Start(context.Background()))
	return s, f
}

func TestTargetedDisableAndRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fixture(t)
		defer s.Close()
		ctx := context.Background()
		watch := s.Watch(ctx)
		must(t, s.SetEnabled(ctx, "b", false))
		<-watch
		if !f.displays[0].Active || f.displays[1].Active || !f.displays[2].Active || !s.Snapshot().Displays[2].Disabled {
			t.Fatal(s.Snapshot())
		}
		must(t, s.SetEnabled(ctx, "b", true))
		must(t, s.SetEnabled(ctx, "a", false))
		must(t, s.SetEnabled(ctx, "b", false))
		if !errors.Is(s.SetEnabled(ctx, "c", false), ErrLastActiveDisplay) {
			t.Fatal("last display")
		}
		must(t, s.RestoreAll(ctx))
		f.displays[0].Physical = false
		f.displays[1].Mirrored = true
		if !errors.Is(s.SetEnabled(ctx, "c", false), ErrLastActiveDisplay) {
			t.Fatal("virtual/mirrored backup")
		}
		if !f.displays[0].Active || !f.displays[1].Active {
			t.Fatal("restore")
		}
	})
}

func TestCleanup(t *testing.T) {
	for _, closeService := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			s, f := fixture(t)
			defer s.Close()
			ctx := context.Background()
			must(t, s.SetEnabled(ctx, "a", false))
			must(t, s.SetDimToZero(ctx, "b", true))
			_, e := s.SwitchMode(ctx, "c", 2)
			must(t, e)
			if closeService {
				must(t, s.Close())
			} else {
				must(t, s.RestoreAll(ctx))
			}
			if !f.displays[0].Active || f.displays[1].Brightness != 0.7 || f.displays[2].Mode.ID != 1 || s.Snapshot().Pending != nil {
				t.Fatal(s.Snapshot())
			}
		})
	}
}

func TestModeDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fixture(t)
		defer s.Close()
		ctx := context.Background()
		start := func(ctx context.Context) string { p, e := s.SwitchMode(ctx, "a", 2); must(t, e); return p.OpID }
		id := start(ctx)
		time.Sleep(14 * time.Second)
		if f.displays[0].Mode.ID != 2 || !errors.Is(s.ConfirmModeSwitch("stale"), ErrModeSwitch) {
			t.Fatal("early revert or stale confirm")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if f.displays[0].Mode.ID != 1 || !errors.Is(s.ConfirmModeSwitch(id), ErrModeSwitch) {
			t.Fatal("timeout")
		}
		must(t, s.RevertModeSwitch(start(ctx)))
		if f.displays[0].Mode.ID != 1 {
			t.Fatal("manual")
		}
		child, cancel := context.WithCancel(ctx)
		start(child)
		cancel()
		synctest.Wait()
		if f.displays[0].Mode.ID != 1 {
			t.Fatal("cancel")
		}
		must(t, s.ConfirmModeSwitch(start(ctx)))
		time.Sleep(16 * time.Second)
		if f.displays[0].Mode.ID != 2 {
			t.Fatal("confirmed")
		}
	})
}

func TestProfileLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fixture(t)
		defer s.Close()
		ctx := context.Background()
		file := func(name string) string {
			path := filepath.Join(filepath.Dir(s.path), name)
			must(t, os.WriteFile(path, []byte(name), 0600))
			resolved, err := filepath.EvalSymlinks(path)
			must(t, err)
			return (&url.URL{Scheme: "file", Path: resolved}).String()
		}
		a, b := file("factory"), file("custom")
		d := &f.displays[0]
		d.Profiles = []string{a, b}
		d.FactoryURL = a
		d.ProfileURL = a
		d.BrightnessSource = ""
		must(t, s.SetDimToZero(ctx, "a", true))
		must(t, s.SetProfile(ctx, "a", b))
		if f.scale != 1 || f.slot != "HDMI HD" {
			t.Fatal(f.scale, f.slot)
		}
		must(t, s.SetProfileLocked(ctx, "a", true))
		storm := func() {
			for range 1000 {
				f.notify()
			}
			synctest.Wait()
		}
		d.ProfileURL = a
		storm()
		time.Sleep(499 * time.Millisecond)
		if f.writes != 1 {
			t.Fatal("debounce")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if d.ProfileURL != b || f.writes != 2 {
			t.Fatal("drift", f.writes)
		}
		storm()
		time.Sleep(32 * time.Second)
		synctest.Wait()
		if f.writes != 2 {
			t.Fatal("self write loop")
		}
		f.reject = true
		d.ProfileURL = a
		storm()
		time.Sleep(16 * time.Second)
		synctest.Wait()
		if f.writes != 6 || !s.Snapshot().Displays[0].LockPaused {
			t.Fatal("retry", f.writes)
		}
		f.reject = false
		must(t, s.SetProfileLocked(ctx, "a", false))
		must(t, s.RestoreFactoryProfile(ctx, "a"))
		if d.ProfileURL != a {
			t.Fatal("factory")
		}
	})
}

func TestRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fixture(t)
		defer s.Close()
		must(t, s.SetEnabled(context.Background(), "b", false))
		info, e := os.Stat(s.path)
		must(t, e)
		if info.Mode().Perm() != 0600 {
			t.Fatal(info.Mode())
		}
		other := &Service{path: s.path}
		must(t, other.load())
		if len(other.state.Disabled) != 0 || f.displays[1].Active {
			t.Fatal("stale records")
		}
	})
}

func TestBrightnessAndDDC(t *testing.T) {
	if validBrightness(1000, 0) || validBrightness(0, float32(math.NaN())) || validBrightness(0, -1) || validBrightness(0, 1.1) || !validBrightness(0, 0) {
		t.Fatal("brightness validation")
	}
	v := uint16(50)
	if !bytes.Equal(request(nil), []byte{0x82, 1, 0x10, 0xac}) || !bytes.Equal(request(&v), []byte{0x84, 3, 0x10, 0, 50, 0x9a}) {
		t.Fatalf("%x %x", request(nil), request(&v))
	}
	frame := []byte{0x6e, 0x88, 2, 0, 0x10, 0, 0, 100, 0, 50, 0}
	frame[10] = checksum(0x50, frame[:10])
	cur, limit, e := decode(frame)
	must(t, e)
	if cur != 50 || limit != 100 {
		t.Fatal(cur, limit)
	}
	for i := range frame {
		bad := slices.Clone(frame)
		bad[i] ^= 1
		if _, _, e := decode(bad); e == nil {
			t.Fatal(i)
		}
	}
	for _, i := range []int{0, 1, 2, 3, 4, 7, 8} {
		bad := slices.Clone(frame)
		bad[i] ^= 100
		bad[10] = checksum(0x50, bad[:10])
		if _, _, e := decode(bad); e == nil {
			t.Fatal(i)
		}
	}
}

func TestDeadlineWhileCommitBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fixture(t)
		defer s.Close()
		// Drain the initial debounce before holding the service mutex.
		time.Sleep(time.Second)
		synctest.Wait()
		f.blocked = make(chan struct{})
		start := time.Now()
		_, e := s.SwitchMode(context.Background(), "a", 2)
		if !errors.Is(e, ErrModeSwitch) || time.Since(start) != 15*time.Second || f.displays[0].Mode.ID != 1 {
			t.Fatal(e, time.Since(start), s.Snapshot())
		}
	})
}

func TestReusedIDAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := fixture(t)
		defer s.Close()
		ctx := context.Background()
		must(t, s.SetEnabled(ctx, "a", false))
		f.displays[0].UUID = "new"
		f.displays[0].Online = true
		if !errors.Is(s.RestoreAll(ctx), ErrDisplay) || f.displays[0].Active {
			t.Fatal("reused ID")
		}
		f.displays[0].UUID = "a"
		must(t, s.RestoreAll(ctx))
		must(t, s.SetDimToZero(ctx, "b", true))
		f.displays[1].Brightness = 0.45
		must(t, s.RestoreAll(ctx))
		if f.displays[1].Brightness != 0.45 {
			t.Fatal("user override lost")
		}
	})
}

func TestEDIDIdentity(t *testing.T) {
	const edid = "4c2d3412-0000-0000-0000-000000000000"
	if !matchesEDID(edid, 0x4c2d, 0x1234) || matchesEDID(edid, 0x4c2d, 0x3412) || matchesEDID(edid, 0x2d4c, 0x1234) {
		t.Fatal("incorrect EDID match")
	}
}
