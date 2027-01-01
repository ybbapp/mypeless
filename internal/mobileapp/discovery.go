package mobileapp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type hostRoute struct {
	online, sameSubnet bool
	latency            time.Duration
	bestIP             string
	info               pingInfo
	hasInfo            bool
}

func hostRouteEqual(a, b hostRoute) bool {
	return a.online == b.online &&
		a.sameSubnet == b.sameSubnet &&
		a.latency == b.latency &&
		a.bestIP == b.bestIP &&
		a.hasInfo == b.hasInfo &&
		a.info.OK == b.info.OK &&
		a.info.Version == b.info.Version &&
		a.info.ProtocolVersion == b.info.ProtocolVersion &&
		a.info.UpdateReadyVersion == b.info.UpdateReadyVersion &&
		a.info.MinMobileVersion == b.info.MinMobileVersion &&
		boolPtrEqual(a.info.RemoteEnabled, b.info.RemoteEnabled) &&
		boolPtrEqual(a.info.ScreenAvailable, b.info.ScreenAvailable) &&
		slices.Equal(a.info.Caps, b.info.Caps)
}

type hostCompatStatus int

const (
	hostCompatOK hostCompatStatus = iota
	hostCompatRemoteDisabled
	hostCompatUpdateMobile
	hostCompatUpdateHost
	hostCompatUpdateReady
)

func (st hostCompatStatus) labelKey() string {
	switch st {
	case hostCompatRemoteDisabled:
		return "mobile.host.compat.remoteDisabled"
	case hostCompatUpdateMobile:
		return "mobile.host.compat.updateMobile"
	case hostCompatUpdateHost:
		return "mobile.host.compat.updateHost"
	case hostCompatUpdateReady:
		return "mobile.host.compat.updateReady"
	default:
		return ""
	}
}

// evaluateHostCompat inspects optional version, protocol, and capability
// metadata from a host probe/cache and returns the single highest-priority
// compatibility hint. Missing fields from legacy hosts never trigger warnings.
func evaluateHostCompat(info pingInfo, minHostProto int, minHostVer, mobileVer string) hostCompatStatus {
	if info.RemoteEnabled != nil && !*info.RemoteEnabled {
		return hostCompatRemoteDisabled
	}
	if info.MinMobileVersion != "" && older(mobileVer, info.MinMobileVersion) {
		return hostCompatUpdateMobile
	}
	if (info.ProtocolVersion > 0 && minHostProto > 0 && info.ProtocolVersion < minHostProto) ||
		(info.Version != "" && minHostVer != "" && older(info.Version, minHostVer)) {
		return hostCompatUpdateHost
	}
	if info.UpdateReadyVersion != "" {
		return hostCompatUpdateReady
	}
	return hostCompatOK
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	copied := *v
	return &copied
}

func (remote *app) effectiveHostInfo(link string) pingInfo {
	if route, ok := remote.found[link]; ok && route.hasInfo {
		return route.info
	}
	meta := remote.hostsMeta[link]
	info := pingInfo{
		Version:            meta.AppVersion,
		ProtocolVersion:    meta.ProtocolVersion,
		UpdateReadyVersion: meta.UpdateReadyVersion,
		MinMobileVersion:   meta.MinMobileVersion,
		RemoteEnabled:      cloneBoolPtr(meta.RemoteEnabled),
		ScreenAvailable:    cloneBoolPtr(meta.ScreenAvailable),
		Caps:               slices.Clone(meta.Caps),
	}
	if link == remote.currentRoomLink() && remote.connected {
		if v := strings.TrimSpace(remote.info.AppVersion); v != "" {
			info.Version = v
		}
		if n, err := remote.info.ProtocolVersion.Int64(); err == nil && n > 0 {
			info.ProtocolVersion = int(n)
		}
		if v := strings.TrimSpace(remote.info.UpdateReadyVersion); v != "" {
			info.UpdateReadyVersion = v
		}
	}
	return info
}

func (remote *app) hostCompat(link string) hostCompatStatus {
	route := remote.found[link]
	isConnectedCurrent := remote.connected && !remote.reconnecting && link == remote.currentRoomLink()
	if !route.online && !isConnectedCurrent {
		return hostCompatOK
	}
	return evaluateHostCompat(remote.effectiveHostInfo(link), minExpectedHostProtocol, minCompatibleHostVersion, currentMobileVersion())
}

func (remote *app) syncHostVersionMeta(link, appVersion string, protocolVersion int, updateReadyVersion string) {
	if link == "" {
		return
	}
	if remote.hostsMeta == nil {
		remote.hostsMeta = make(map[string]recentHost)
	}
	meta := remote.hostsMeta[link]
	if v := strings.TrimSpace(appVersion); v != "" {
		meta.AppVersion = v
	}
	if protocolVersion > 0 {
		meta.ProtocolVersion = protocolVersion
	}
	if updateReadyVersion != "" || meta.UpdateReadyVersion != "" {
		meta.UpdateReadyVersion = strings.TrimSpace(updateReadyVersion)
	}
	if recentHostEqual(remote.hostsMeta[link], meta) {
		return
	}
	remote.hostsMeta[link] = meta
	if remote.window != nil {
		data, _ := json.Marshal(remote.hostsMeta)
		go mygo.Secrets.Set("mobile-recent-meta", data)
	}
}

func (remote *app) applyDiscoveredHostInfo(found map[string]hostRoute) {
	if len(found) == 0 {
		return
	}
	changed := false
	for link, route := range found {
		if !route.online || !route.hasInfo {
			continue
		}
		if remote.hostsMeta == nil {
			remote.hostsMeta = make(map[string]recentHost)
		}
		meta := remote.hostsMeta[link]
		if v := strings.TrimSpace(route.info.Version); v != "" {
			meta.AppVersion = v
		}
		if route.info.ProtocolVersion > 0 {
			meta.ProtocolVersion = route.info.ProtocolVersion
		}
		meta.UpdateReadyVersion = strings.TrimSpace(route.info.UpdateReadyVersion)
		meta.MinMobileVersion = strings.TrimSpace(route.info.MinMobileVersion)
		if route.info.RemoteEnabled != nil {
			meta.RemoteEnabled = cloneBoolPtr(route.info.RemoteEnabled)
		}
		if route.info.ScreenAvailable != nil {
			meta.ScreenAvailable = cloneBoolPtr(route.info.ScreenAvailable)
		}
		if route.info.Caps != nil {
			meta.Caps = slices.Clone(route.info.Caps)
		}
		if !recentHostEqual(remote.hostsMeta[link], meta) {
			remote.hostsMeta[link] = meta
			changed = true
		}
	}
	if changed && remote.window != nil {
		data, _ := json.Marshal(remote.hostsMeta)
		go mygo.Secrets.Set("mobile-recent-meta", data)
	}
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
	ver := formatDisplayVersion(remote.effectiveHostInfo(link).Version)
	if route.online {
		status := fmt.Sprintf("在线 · %d ms", max(1, route.latency.Milliseconds()))
		if ver != "" {
			return status + " · " + ver
		}
		return status
	}
	if remote.connected && !remote.reconnecting && link == remote.currentRoomLink() {
		if ver != "" {
			return "在线 · " + ver
		}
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
				info, _, ok := pingOneDetail(ctx, candidate, transport)
				if !ok {
					return
				}
				route = hostRoute{
					online:     true,
					latency:    time.Since(start),
					sameSubnet: isSameSubnetWithAddrs(ip, networks),
					bestIP:     ip,
					info:       info,
					hasInfo:    true,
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
	hidden := remote.settings || (remote.connected && !remote.hostMenuOpen)
	if remote.backgrounded || remote.scanner != nil || (hidden && !remote.shareVisible()) || len(remote.recent) == 0 {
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
	if remote.share() != nil || remote.shares.startup != nil {
		return false
	}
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
					remote.applyDiscoveredHostInfo(found)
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
