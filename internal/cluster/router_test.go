package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type desktop struct {
	rect domain.DisplayRect
	pos  point
	clip string
	log  chan string
}

func (desk *desktop) record(values ...any) error { desk.log <- fmt.Sprint(values...); return nil }
func (desk *desktop) DisplayRects(context.Context) ([]domain.DisplayRect, error) {
	return []domain.DisplayRect{desk.rect}, nil
}
func (desk *desktop) CursorPos(context.Context) (float64, float64, error) {
	return desk.pos.x, desk.pos.y, nil
}
func (desk *desktop) WarpCursor(_ context.Context, horizontal, vertical float64) error {
	desk.pos = point{horizontal, vertical}
	return desk.record("warp", desk.pos)
}
func (desk *desktop) ReadClipboardText(context.Context) (string, error) { return desk.clip, nil }
func (desk *desktop) WriteClipboardText(_ context.Context, text string) error {
	desk.clip = text
	return desk.record("clip", text)
}
func (desk *desktop) MoveMouse(_ context.Context, dx, dy float64) error {
	desk.pos.x += dx
	desk.pos.y += dy
	return desk.record("move", dx, dy)
}
func (desk *desktop) ScrollWheel(_ context.Context, dx, dy float64) error {
	return desk.record("scroll", dx, dy)
}
func (desk *desktop) MouseDown(_ context.Context, button domain.RemoteMouseButton) error {
	return desk.record("down", button)
}
func (desk *desktop) MouseUp(_ context.Context, button domain.RemoteMouseButton) error {
	return desk.record("up", button)
}
func (desk *desktop) MouseClick(_ context.Context, button domain.RemoteMouseButton, count int) error {
	return desk.record("click", button, count)
}
func (desk *desktop) ReleaseMouseButtons(context.Context) error { return desk.record("release") }
func (desk *desktop) PressKey(_ context.Context, key string, mods []domain.RemoteModifier) error {
	return desk.record(key, mods)
}
func (desk *desktop) TypeRemoteText(_ context.Context, text string) error { return desk.record(text) }
func (desk *desktop) PasteFile(_ context.Context, path, mime string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(filepath.Base(filepath.Dir(path)), "mypeless-cluster-") {
		return fmt.Errorf("file not staged")
	}
	defer os.RemoveAll(filepath.Dir(path))
	return desk.record(filepath.Base(path), mime, string(data))
}
func (desk *desktop) SendMediaKey(_ context.Context, action domain.RemoteMediaAction) error {
	return desk.record(action)
}
func (desk *desktop) ListRunningApps(context.Context) ([]domain.RemoteAppInfo, error) {
	return []domain.RemoteAppInfo{{Name: "Editor"}}, nil
}
func (desk *desktop) ActivateApp(_ context.Context, pid int, bundle string) error {
	return desk.record(pid, bundle)
}

func expect(t *testing.T, desk *desktop, want ...string) {
	t.Helper()
	for _, value := range want {
		select {
		case got := <-desk.log:
			if got != value {
				t.Fatalf("expected %q, got %q", value, got)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing %q", value)
		}
	}
}

func TestLoopback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	home := &desktop{rect: domain.DisplayRect{Width: 1728, Height: 1117}, pos: point{1726, 600}, clip: "hello", log: make(chan string, 32)}
	remote := &desktop{rect: domain.DisplayRect{X: -100, Width: 2560, Height: 1440}, log: make(chan string, 32)}
	config := domain.ClusterConfig{Role: domain.ClusterHub, SelfID: "mac", PairToken: fmt.Sprintf("%x", nonce()), ClipboardSync: true, Placements: []domain.ClusterHost{Layout{Side: RightOf}.Place(mac, windows)}}
	router := NewClusterRouter(config, home)
	server := httptest.NewServer(Hub{Router: router})
	defer server.Close()
	spoke := Spoke{Desktop: remote, Config: domain.ClusterConfig{Role: domain.ClusterSpoke, SelfID: "pc", PairToken: "wrong", HubAddress: "ws" + strings.TrimPrefix(server.URL, "http")}}
	if spoke.session(ctx) == nil || router.Snapshot().Hosts[1].Online {
		t.Fatal("accepted bad token")
	}
	if router.SwitchHost(ctx, "pc", "manual") == nil {
		t.Fatal("selected offline host")
	}
	states := make(chan domain.ClusterStateSnapshot, 12)
	router.OnStateChange(func(state domain.ClusterStateSnapshot) { states <- state })
	var events []domain.ClusterSwitchEvent
	router.OnSwitch(func(event domain.ClusterSwitchEvent) { events = append(events, event) })
	spoke.Config.PairToken = config.PairToken
	done := make(chan error, 1)
	start := func() context.CancelFunc {
		session, stop := context.WithCancel(ctx)
		go func() { done <- spoke.Run(session) }()
		return stop
	}
	state := func(active string, online bool) {
		t.Helper()
		select {
		case snapshot := <-states:
			if snapshot.ActiveHostID != active || snapshot.Hosts[1].Online != online || snapshot.Type != "cluster-state" || !snapshot.Enabled {
				t.Fatal(snapshot)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	stop := start()
	defer stop()
	state("mac", true)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(router.MoveMouse(ctx, 30, 0))
	state("pc", true)
	expect(t, home, "move30 0", "release")
	expect(t, remote, "warp{-96 600}", "cliphello")
	check(router.MoveMouse(ctx, 3, 2))
	check(router.PressKey(ctx, "a", []domain.RemoteModifier{domain.RemoteCtrl}))
	check(router.TypeRemoteText(ctx, "voice"))
	check(router.ScrollWheel(ctx, 1, -2))
	check(router.MouseDown(ctx, domain.RemoteLeft))
	check(router.MouseUp(ctx, domain.RemoteLeft))
	check(router.MouseClick(ctx, domain.RemoteRight, 2))
	check(router.SendMediaKey(ctx, domain.RemoteMute))
	check(router.ActivateApp(ctx, 42, "editor"))
	apps, err := router.ListRunningApps(ctx)
	check(err)
	if len(apps) != 1 || apps[0].Name != "Editor" {
		t.Fatal(apps)
	}
	path := filepath.Join(t.TempDir(), "note.txt")
	check(os.WriteFile(path, []byte("contents"), 0600))
	check(router.PasteFile(ctx, path, "text/plain"))
	expect(t, remote, "move3 2", "a[ctrl]", "voice", "scroll1 -2", "downleft", "upleft", "clickright2", "mute", "42editor", "note.txttext/plaincontents")
	check(router.SwitchHost(ctx, "mac", "manual"))
	state("mac", true)
	check(router.SwitchHost(ctx, "pc", "sensor"))
	state("pc", true)
	if !slices.Equal(events, []domain.ClusterSwitchEvent{
		{Type: "cluster-switch", FromHostID: "mac", ToHostID: "pc", Edge: RightOf, Reason: "edge"},
		{Type: "cluster-switch", FromHostID: "pc", ToHostID: "mac", Reason: "manual"},
		{Type: "cluster-switch", FromHostID: "mac", ToHostID: "pc", Reason: "sensor"},
	}) {
		t.Fatal(events)
	}
	router.push.last = time.Now().Add(-cooldown)
	check(router.MoveMouse(ctx, -40, 0))
	state("mac", true)
	expect(t, remote, "release", "cliphello", "move-40 0", "release")
	expect(t, home, "cliphello", "release", "warp{1724 602}", "cliphello")
	check(router.SwitchHost(ctx, "pc", "manual"))
	state("pc", true)
	stop()
	<-done
	state("mac", false)
	expect(t, remote, "cliphello", "release")
	check(router.TypeRemoteText(ctx, "local"))
	expect(t, home, "release", "local")
}

func TestReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	config := domain.ClusterConfig{Role: domain.ClusterHub, SelfID: "mac", PairToken: fmt.Sprintf("%x", nonce())}
	router := NewClusterRouter(config, &desktop{log: make(chan string, 4)})
	connections := make(chan context.CancelFunc, 4)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		session, drop := context.WithCancel(request.Context())
		defer drop()
		connections <- drop
		Hub{Router: router}.ServeHTTP(writer, request.WithContext(session))
	}))
	defer server.Close()
	states := make(chan bool, 4)
	router.OnStateChange(func(state domain.ClusterStateSnapshot) { states <- state.Hosts[1].Online })
	spoke := Spoke{Config: domain.ClusterConfig{Role: domain.ClusterSpoke, SelfID: "pc", PairToken: config.PairToken, HubAddress: server.URL}, Desktop: &desktop{log: make(chan string, 4)}}
	go spoke.Run(ctx)
	for index, want := range []bool{true, false, true, false} {
		select {
		case online := <-states:
			if online != want {
				t.Fatal(index, online)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("missing transition %d", index)
		}
		if index == 0 {
			drop := <-connections
			drop()
		}
		if index == 2 {
			cancel()
		}
	}
}

func TestVirtualCursor(t *testing.T) {
	ctx := t.Context()
	type basic struct{ domain.RemoteDesktop }
	home, remote := &desktop{log: make(chan string, 8)}, &desktop{log: make(chan string, 8)}
	router := NewClusterRouter(domain.ClusterConfig{Role: domain.ClusterHub, SelfID: "mac", Placements: []domain.ClusterHost{mac}, EdgeResistancePx: 10}, basic{home})
	router.connect(ctx, windows, &endpoint{call: local(basic{remote})})
	if err := router.MoveMouse(ctx, 870, 0); err != nil || router.Snapshot().ActiveHostID != "mac" {
		t.Fatal(err)
	}
	if err := router.MoveMouse(ctx, 4, 0); err != nil || router.Snapshot().ActiveHostID != "pc" {
		t.Fatal(err)
	}
	expect(t, remote, "move-1276 -161.5")
}

func TestWire(t *testing.T) {
	var request SwitchHostRequest
	if err := json.Unmarshal([]byte(`{"type":"switch-host","hostId":"pc","reason":"sensor"}`), &request); err != nil || request.HostID != "pc" || request.Reason != "sensor" {
		t.Fatal(request, err)
	}
	data, err := json.Marshal(domain.ClusterConfig{PairToken: "never-persist"})
	if err != nil || strings.Contains(string(data), "never-persist") {
		t.Fatal("secret leaked")
	}
	data, err = json.Marshal(domain.ClusterSwitchEvent{Type: "cluster-switch", FromHostID: "mac", ToHostID: "pc", Reason: "manual"})
	if err != nil || string(data) != `{"type":"cluster-switch","fromHostId":"mac","toHostId":"pc","edge":"","reason":"manual"}` {
		t.Fatal(string(data))
	}
}
