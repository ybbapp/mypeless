package mobiledeploy

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeBackend struct {
	started  chan Job
	finished chan error
}

func (f fakeBackend) Discover(context.Context, Channel) ([]Device, error) {
	return []Device{{Platform: Android, ID: "first", Online: true}, {Platform: Android, ID: "second", Online: true}}, nil
}

func (f fakeBackend) Deploy(ctx context.Context, j Job) (Receipt, error) {
	f.started <- j
	<-ctx.Done()
	f.finished <- j.Authorize(false)
	return Receipt{}, ctx.Err()
}

func TestServiceRevocationAndPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	f := fakeBackend{make(chan Job, 2), make(chan error, 2)}
	path := filepath.Join(t.TempDir(), "private", "state.json")
	now := time.Now()
	opts := Options{Backend: f, Path: path, Now: func() time.Time { return now }}
	s, e := New(opts)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if s.Snapshot().Schedule.Enabled || len(s.Snapshot().Devices) != 0 {
		t.Fatal("defaults")
	}
	watch := s.Watch(ctx)
	if e = s.Discover(ctx); e != nil {
		t.Fatal(e)
	}
	for s.Snapshot().Busy {
		select {
		case <-watch:
		case <-ctx.Done():
			t.Fatal("timeout")
		}
	}
	if s.SetManaged(Android, "missing", true) == nil || s.SetManaged(Android, "first", true) != nil {
		t.Fatal("selection")
	}
	copy := s.Snapshot()
	copy.Devices[0].Managed = false
	if !s.Snapshot().Devices[0].Managed {
		t.Fatal("shared snapshot")
	}
	if s.RunNow(ctx, nil) != nil || s.RunNow(ctx, []string{"second"}) != nil || s.Snapshot().Busy {
		t.Fatal("unselected")
	}
	if s.RunNow(ctx, []string{"second", "first"}) != nil {
		t.Fatal("queue")
	}
	select {
	case j := <-f.started:
		if j.Device.ID != "first" || j.Reserve("team:id") != nil || j.Reserve("team:id") != ErrCooldown {
			t.Fatal("guard")
		}
		now = now.Add(6 * time.Hour)
		if j.Reserve("team:id") != nil {
			t.Fatal("cooldown")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if s.RunNow(ctx, []string{"first"}) != ErrBusy {
		t.Fatal("duplicate")
	}
	if e = s.SetManaged(Android, "first", false); e != nil {
		t.Fatal(e)
	}
	select {
	case err := <-f.finished:
		if err != ErrDenied {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	s.Close()
	for p, mode := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
		info, e := os.Stat(p)
		if e != nil || info.Mode().Perm() != mode {
			t.Fatal(p, e)
		}
	}
	restored, e := New(opts)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	snapshot := restored.Snapshot()
	if snapshot.Busy || snapshot.Devices[0].Managed || snapshot.Devices[0].Online || !snapshot.Attempts["team:id"].Equal(now) {
		t.Fatal(snapshot)
	}
	if os.WriteFile(path, []byte(`{"schema":2}`), 0600) != nil {
		t.Fatal("fixture")
	}
	if _, e = New(opts); e != ErrStore {
		t.Fatal("bad schema", e)
	}
}
