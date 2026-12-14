package cluster

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.RemoteDesktop = (*ClusterRouter)(nil)

type endpoint struct {
	call       execute
	geometry   bool
	box        domain.DisplayRect
	pos        point
	calibrated time.Time
}

func (target *endpoint) refresh(ctx context.Context, host *domain.ClusterHost) {
	if !target.geometry {
		return
	}
	reply, err := target.call(ctx, command{Op: "displays"})
	if box := bounds(reply.Rects); err == nil && box.Width > 0 {
		target.box = box
		host.Width, host.Height = box.Width, box.Height
	}
}

func (target *endpoint) locate(ctx context.Context) {
	if !target.geometry {
		return
	}
	reply, err := target.call(ctx, command{Op: "cursor"})
	if err == nil {
		target.pos = point{reply.X - target.box.X, reply.Y - target.box.Y}
	}
	target.calibrated = time.Now()
}

type ClusterRouter struct {
	mu       sync.Mutex
	config   domain.ClusterConfig
	state    domain.ClusterStateSnapshot
	devices  map[string]*endpoint
	push     pressure
	onState  func(domain.ClusterStateSnapshot)
	onSwitch func(domain.ClusterSwitchEvent)
}

func self(config domain.ClusterConfig) domain.ClusterHost {
	host := domain.ClusterHost{Width: 1920, Height: 1080}
	for _, placement := range config.Placements {
		if placement.ID == config.SelfID {
			host = placement
			break
		}
	}
	host.ID, host.Name, host.OS, host.Online = config.SelfID, config.SelfName, runtime.GOOS, true
	return host
}

func NewClusterRouter(config domain.ClusterConfig, desktop domain.RemoteDesktop) *ClusterRouter {
	_, geometry := desktop.(domain.ScreenGeometryDesktop)
	device := &endpoint{call: local(desktop), geometry: geometry}
	host := self(config)
	device.refresh(context.Background(), &host)
	device.pos = point{host.Width / 2, host.Height / 2}
	state := domain.ClusterStateSnapshot{Type: "cluster-state", Enabled: config.Role == domain.ClusterHub, ActiveHostID: host.ID, Hosts: []domain.ClusterHost{host}}
	for _, member := range config.Placements {
		if member.ID != host.ID {
			member.Online = false
			state.Hosts = append(state.Hosts, member)
		}
	}
	return &ClusterRouter{config: config, state: state, devices: map[string]*endpoint{host.ID: device}}
}

func (router *ClusterRouter) host(id string) *domain.ClusterHost {
	for index := range router.state.Hosts {
		if router.state.Hosts[index].ID == id {
			return &router.state.Hosts[index]
		}
	}
	return nil
}

func (router *ClusterRouter) snapshot() domain.ClusterStateSnapshot {
	state := router.state
	state.Hosts = slices.Clone(state.Hosts)
	return state
}

func (router *ClusterRouter) Snapshot() domain.ClusterStateSnapshot {
	router.mu.Lock()
	defer router.mu.Unlock()
	return router.snapshot()
}

func (router *ClusterRouter) OnStateChange(fn func(domain.ClusterStateSnapshot)) {
	router.mu.Lock()
	defer router.mu.Unlock()
	router.onState = fn
}

func (router *ClusterRouter) OnSwitch(fn func(domain.ClusterSwitchEvent)) {
	router.mu.Lock()
	defer router.mu.Unlock()
	router.onSwitch = fn
}

func (router *ClusterRouter) unlockAndNotify(event domain.ClusterSwitchEvent) {
	state, onState, onSwitch := router.snapshot(), router.onState, router.onSwitch
	router.mu.Unlock()
	if event.Type != "" && onSwitch != nil {
		onSwitch(event)
	}
	if onState != nil {
		onState(state)
	}
}

func (router *ClusterRouter) connect(ctx context.Context, member domain.ClusterHost, device *endpoint) bool {
	router.mu.Lock()
	if !router.state.Enabled || member.ID == "" || router.devices[member.ID] != nil {
		router.mu.Unlock()
		return false
	}
	host := router.host(member.ID)
	if host == nil {
		anchor := router.state.Hosts[0]
		for _, other := range router.state.Hosts {
			if other.X+other.Width > anchor.X+anchor.Width {
				anchor = other
			}
		}
		member = Layout{Side: RightOf}.Place(anchor, member)
		router.state.Hosts = append(router.state.Hosts, member)
		host = router.host(member.ID)
	}
	host.Name, host.OS, host.Online = member.Name, member.OS, true
	if member.Width > 0 && member.Height > 0 && (device.geometry || host.Width <= 0 || host.Height <= 0) {
		host.Width, host.Height = member.Width, member.Height
	}
	device.refresh(ctx, host)
	device.pos = point{host.Width / 2, host.Height / 2}
	router.devices[host.ID] = device
	router.unlockAndNotify(domain.ClusterSwitchEvent{})
	return true
}

func (router *ClusterRouter) disconnect(id string) {
	router.mu.Lock()
	delete(router.devices, id)
	router.host(id).Online = false
	if router.state.ActiveHostID == id {
		router.state.ActiveHostID = router.config.SelfID
		router.devices[router.config.SelfID].calibrated = time.Time{}
		router.push = pressure{last: time.Now()}
	}
	router.unlockAndNotify(domain.ClusterSwitchEvent{})
}

func (router *ClusterRouter) SwitchHost(ctx context.Context, id, reason string) error {
	if reason != "manual" && reason != "sensor" {
		return errors.New("invalid switch reason")
	}
	router.mu.Lock()
	return router.switchLocked(ctx, crossing{id: id}, reason)
}

func (router *ClusterRouter) switchLocked(ctx context.Context, hit crossing, reason string) error {
	from := router.state.ActiveHostID
	old, target := router.devices[from], router.devices[hit.id]
	if target == nil || !router.state.Enabled {
		router.mu.Unlock()
		return errors.New("cluster host unavailable")
	}
	if from == hit.id {
		router.mu.Unlock()
		return nil
	}
	if _, err := old.call(ctx, command{Op: "release"}); err != nil {
		router.mu.Unlock()
		return err
	}
	host := router.host(hit.id)
	target.refresh(ctx, host)
	if hit.edge != "" {
		landing := hit.landing.clamp(*host)
		if target.geometry {
			if _, err := target.call(ctx, command{Op: "warp", X: landing.x + target.box.X, Y: landing.y + target.box.Y}); err != nil {
				router.mu.Unlock()
				return err
			}
		} else {
			if _, err := target.call(ctx, command{Op: "move", X: landing.x - target.pos.x, Y: landing.y - target.pos.y}); err != nil {
				router.mu.Unlock()
				return err
			}
		}
		target.pos, target.calibrated = landing, time.Now()
	} else {
		target.locate(ctx)
	}
	if router.config.ClipboardSync {
		if reply, err := old.call(ctx, command{Op: "read"}); err == nil {
			_, _ = target.call(ctx, command{Op: "write", Value: reply.Text})
		}
	}
	router.state.ActiveHostID = hit.id
	router.push = pressure{last: time.Now()}
	router.unlockAndNotify(domain.ClusterSwitchEvent{Type: "cluster-switch", FromHostID: from, ToHostID: hit.id, Edge: hit.edge, Reason: reason})
	return nil
}

func (router *ClusterRouter) MoveMouse(ctx context.Context, dx, dy float64) error {
	router.mu.Lock()
	id := router.state.ActiveHostID
	device, host := router.devices[id], router.host(id)
	if router.state.Enabled && (id == router.config.SelfID || time.Since(device.calibrated) > 500*time.Millisecond) {
		device.locate(ctx)
	}
	next := point{device.pos.x + dx, device.pos.y + dy}
	_, err := device.call(ctx, command{Op: "move", X: dx, Y: dy})
	if err == nil && router.state.Enabled {
		device.pos = next.clamp(*host)
		hit := router.push.advance(router.state, *host, next, router.config.EdgeResistancePx, time.Now())
		if hit.id != "" {
			return router.switchLocked(ctx, hit, "edge")
		}
	}
	router.mu.Unlock()
	return err
}

func (router *ClusterRouter) route(ctx context.Context, cmd command) error {
	router.mu.Lock()
	defer router.mu.Unlock()
	_, err := router.devices[router.state.ActiveHostID].call(ctx, cmd)
	return err
}

func (router *ClusterRouter) ListRunningApps(ctx context.Context) ([]domain.RemoteAppInfo, error) {
	router.mu.Lock()
	defer router.mu.Unlock()
	reply, err := router.devices[router.state.ActiveHostID].call(ctx, command{Op: "apps"})
	return reply.Apps, err
}
func (router *ClusterRouter) ScrollWheel(ctx context.Context, dx, dy float64) error {
	return router.route(ctx, command{Op: "scroll", X: dx, Y: dy})
}
func (router *ClusterRouter) MouseClick(ctx context.Context, button domain.RemoteMouseButton, count int) error {
	return router.route(ctx, command{Op: "click", Value: string(button), Number: count})
}
func (router *ClusterRouter) MouseDown(ctx context.Context, button domain.RemoteMouseButton) error {
	return router.route(ctx, command{Op: "down", Value: string(button)})
}
func (router *ClusterRouter) MouseUp(ctx context.Context, button domain.RemoteMouseButton) error {
	return router.route(ctx, command{Op: "up", Value: string(button)})
}
func (router *ClusterRouter) ReleaseMouseButtons(ctx context.Context) error {
	return router.route(ctx, command{Op: "release"})
}
func (router *ClusterRouter) PressKey(ctx context.Context, key string, mods []domain.RemoteModifier) error {
	return router.route(ctx, command{Op: "key", Value: key, Modifiers: mods})
}
func (router *ClusterRouter) TypeRemoteText(ctx context.Context, text string) error {
	return router.route(ctx, command{Op: "text", Value: text})
}
func (router *ClusterRouter) PasteFile(ctx context.Context, first, second string) error {
	return router.route(ctx, command{Op: "paste", Value: first, Extra: second})
}
func (router *ClusterRouter) SendMediaKey(ctx context.Context, action domain.RemoteMediaAction) error {
	return router.route(ctx, command{Op: "media", Value: string(action)})
}
func (router *ClusterRouter) ActivateApp(ctx context.Context, pid int, bundle string) error {
	return router.route(ctx, command{Op: "activate", Number: pid, Value: bundle})
}
