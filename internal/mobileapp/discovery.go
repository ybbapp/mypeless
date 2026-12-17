package mobileapp

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
)

type hostRoute struct {
	online, sameSubnet bool
	latency            time.Duration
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
	links := slices.Clone(remote.recent)
	slices.SortStableFunc(links, func(a, b string) int { return compareRoutes(remote.found[a], remote.found[b]) })
	return links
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
				route = hostRoute{online: true, latency: time.Since(start)}
				for _, network := range networks {
					if subnet, ok := network.(*net.IPNet); ok && subnet.Contains(net.ParseIP(ip)) {
						route.sameSubnet = true
						break
					}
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
					remote.found = found
					remote.routes.Set(remote.routes.Peek() + 1)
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
