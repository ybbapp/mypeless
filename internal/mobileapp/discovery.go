package mobileapp

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type hostRoute struct {
	online, sameSubnet bool
	latency            time.Duration
	bestIP             string
}

func isSameSubnetWithAddrs(rawIP string, networks []net.Addr) bool {
	ip := net.ParseIP(strings.TrimSpace(rawIP))
	if ip == nil {
		return false
	}
	for _, network := range networks {
		if subnet, ok := network.(*net.IPNet); ok && subnet.Contains(ip) {
			return true
		}
	}
	return false
}

func compareRoutes(a, b hostRoute) int {
	if a.online != b.online {
		if a.online {
			return -1
		}
		return 1
	}
	if a.sameSubnet != b.sameSubnet {
		if a.sameSubnet {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.latency, b.latency)
}

func (remote *app) sortedHosts() []string {
	return remote.sortCandidatesWithFound(remote.recent, remote.found)
}

func (remote *app) hostStatus(link string) string {
	route, checked := remote.found[link]
	if route.online {
		return fmt.Sprintf("在线 · %d ms", max(1, route.latency.Milliseconds()))
	}
	if remote.connected && !remote.reconnecting && link == remote.currentRoomLink() {
		return "在线"
	}
	if remote.computeHost(link).IP == "" {
		return "地址未知"
	}
	if !checked {
		return "探测中…"
	}
	return "离线"
}

func discoverHosts(ctx context.Context, hosts map[string]imeConfig, deviceID string, networks []net.Addr, transport http.RoundTripper) map[string]hostRoute {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	type result struct {
		link  string
		route hostRoute
	}
	results := make(chan result)
	pending := 0
	best := make(map[string]hostRoute)
	for link, host := range hosts {
		for _, ip := range host.IPs {
			pending++
			candidate := host
			candidate.IP, candidate.DeviceID = ip, deviceID
			go func() {
				var route hostRoute
				defer func() { results <- result{link, route} }()
				addr := net.JoinHostPort(ip, strconv.Itoa(candidate.ComputePort))
				// Discovery must prove ownership even for a previously used address.
				if !verifyRoute(ctx, addr, candidate.ComputeToken, false, transport) {
					return
				}
				start := time.Now()
				if _, ok := pingOne(ctx, candidate, transport); !ok {
					return
				}
				route = hostRoute{
					online:     true,
					latency:    time.Since(start),
					sameSubnet: isSameSubnetWithAddrs(ip, networks),
					bestIP:     ip,
				}
			}()
		}
	}
	for range pending {
		r := <-results
		if old, ok := best[r.link]; !ok || compareRoutes(r.route, old) < 0 {
			best[r.link] = r.route
		}
	}
	return best
}

// watchHostsKey drives ui.DynamicOn for watchHosts so that any change to
// recent links, resolved IPs/port, or the foreground refresh nonce restarts
// probing immediately instead of polling stale addresses or waiting 10s.
func (remote *app) watchHostsKey() string {
	var refresh int
	if remote.routesRefresh != nil {
		refresh = remote.routesRefresh.Get()
	}
	if remote.settings || remote.backgrounded || remote.scanner != nil || (remote.connected && !remote.hostMenuOpen) || len(remote.recent) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d\n", refresh)
	for _, link := range remote.recent {
		cfg := remote.computeHost(link)
		fmt.Fprintf(&b, "%s\t%s\t%s\t%d\n", link, cfg.IP, strings.Join(cfg.IPs, ","), cfg.ComputePort)
	}
	return b.String()
}

func (remote *app) clearStaleOfflineRoutes() bool {
	if len(remote.found) == 0 {
		return false
	}
	cleared := false
	for link, route := range remote.found {
		if !route.online {
			delete(remote.found, link)
			cleared = true
		}
	}
	if cleared && remote.routes != nil {
		remote.routes.Set(remote.routes.Peek() + 1)
	}
	return cleared
}

func (remote *app) triggerHostProbe() {
	if remote.routesRefresh != nil {
		remote.routesRefresh.Set(remote.routesRefresh.Peek() + 1)
	}
}

func (remote *app) shouldReconnectOnForeground() bool {
	if remote.reconnecting {
		return true
	}
	if remote.connected || remote.connecting || remote.room.code == "" {
		return false
	}
	return remote.failStreak > 0 || remote.backoff > 0 || remote.retry != nil
}

func (remote *app) handleForegroundHostsAndReconnect(dial func()) {
	remote.clearStaleOfflineRoutes()
	remote.triggerHostProbe()
	if remote.shouldReconnectOnForeground() {
		logConn("foreground reconnect: resetting backoff")
		if remote.retry != nil {
			remote.retry.Stop()
			remote.retry = nil
		}
		remote.resetBackoff()
		remote.resetPeer()
		if dial != nil {
			dial()
		}
	}
}

// Snapshot UI-owned metadata and poll only while the device list is visible.
func (remote *app) watchHosts() {
	if remote.window == nil {
		return
	}
	hosts := make(map[string]imeConfig)
	for _, link := range remote.recent {
		if config := remote.computeHost(link); config.IP != "" {
			hosts[link] = config
		}
	}
	if len(hosts) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	go func() {
		var identity imeConfig
		if identity.identify() != nil {
			return
		}
		for ctx.Err() == nil {
			networks, _ := net.InterfaceAddrs()
			found := discoverHosts(ctx, hosts, identity.DeviceID, networks, nil)
			if ctx.Err() != nil {
				return
			}
			remote.window.Update(func() {
				if ctx.Err() == nil {
					prevBest := remote.preferredHostLink()
					prevOnline := false
					for _, r := range remote.found {
						if r.online {
							prevOnline = true
							break
						}
					}
					bestIPChanged := remote.applyDiscoveredBestIPs(found)
					remote.found = found
					remote.routes.Set(remote.routes.Peek() + 1)
					newBest := remote.preferredHostLink()
					newOnline := false
					for _, r := range found {
						if r.online {
							newOnline = true
							break
						}
					}
					if newBest != prevBest || newOnline != prevOnline || bestIPChanged {
						remote.syncIME()
					}
					remote.maybeAutoSwitchHost(found)
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
}
