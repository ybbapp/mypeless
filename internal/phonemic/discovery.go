package phonemic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	nearbyMobileTTL        = 10 * time.Second
	nearbyMobileMaxEntries = 32
	nearbyAnnounceMaxBytes = 1024
	nearbyMaxNameRunes     = 48
	nearbyRateWindow       = 10 * time.Second
	nearbyRateLimitPerIP   = 20
	nearbyRateMaxTrackedIP = 128
)

// NearbyDevice describes an unpaired LAN peer discovered via DNS-SD or
// foreground mobile unicast announcement. It is intentionally isolated from
// paired/approved device access records.
type NearbyDevice struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Platform  string    `json:"platform"`
	Role      string    `json:"role"`
	Addresses []string  `json:"addresses"`
	Port      int       `json:"port,omitempty"`
	Channel   string    `json:"channel,omitempty"`
	RID       string    `json:"rid,omitempty"`
	Verified  bool      `json:"verified"`
	LastSeen  time.Time `json:"lastSeen"`
}

type bonjourBrowseEvent struct {
	Added        bool
	InstanceName string
	Domain       string
	IfaceIndex   uint32
	HostTarget   string
	Port         int
	TXT          map[string]string
	Addresses    []string
}

type bonjourInstanceKey struct {
	name       string
	domain     string
	ifaceIndex uint32
}

type bonjourInstanceRecord struct {
	instanceName string
	domain       string
	ifaceIndex   uint32
	hostTarget   string
	port         int
	txt          map[string]string
	addresses    []string
	lastSeen     time.Time
}

type nearbyMobileRecord struct {
	id       string
	name     string
	platform string
	address  string
	lastSeen time.Time
}

type rateWindow struct {
	start time.Time
	count int
}

type discoveryState struct {
	active    bool
	gen       uint64
	cancel    context.CancelFunc
	instances map[bonjourInstanceKey]bonjourInstanceRecord
	mobiles   map[string]nearbyMobileRecord
	rate      map[string]rateWindow
}

// DiscoveryActive reports whether active LAN device discovery is running.
func (s *Service) DiscoveryActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.discovery.active
}

// DiscoveryHTTPHandler exposes the service's real HTTP handler for LAN
// discovery endpoints (such as POST /api/discovery/announce) without binding a
// fixed port, allowing integration tests to verify desktop-mobile contracts.
func (s *Service) DiscoveryHTTPHandler() http.Handler {
	return s.computeHandler(nil, nil)
}

// SetDiscoveryActive starts or stops active LAN device discovery.
// Stopping immediately clears discovered peers and stops DNS-SD browsing.
func (s *Service) SetDiscoveryActive(active bool) {
	s.mu.Lock()
	if s.closed {
		active = false
	}
	if s.discovery.active == active {
		s.mu.Unlock()
		return
	}
	prevCancel := s.discovery.cancel
	s.discovery.active = active
	s.discovery.gen++
	gen := s.discovery.gen
	s.discovery.instances = nil
	s.discovery.mobiles = nil
	s.discovery.rate = nil
	if !active {
		s.discovery.cancel = nil
		s.notifyLocked()
		s.mu.Unlock()
		if prevCancel != nil {
			prevCancel()
		}
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.discovery.cancel = cancel
	s.discovery.instances = make(map[bonjourInstanceKey]bonjourInstanceRecord)
	s.discovery.mobiles = make(map[string]nearbyMobileRecord)
	s.discovery.rate = make(map[string]rateWindow)
	browse := s.browseBonjour
	s.notifyLocked()
	s.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	if browse != nil {
		go browse(ctx, func(ev bonjourBrowseEvent) {
			s.handleBonjourEvent(gen, ev)
		})
	}
	go s.runDiscoveryReaper(ctx, gen)
}

func (s *Service) runDiscoveryReaper(ctx context.Context, gen uint64) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			if !s.discovery.active || s.discovery.gen != gen {
				s.mu.Unlock()
				return
			}
			if s.pruneExpiredMobilesLocked(s.nowTime()) {
				s.notifyLocked()
			}
			s.mu.Unlock()
		}
	}
}

func (s *Service) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Service) handleBonjourEvent(gen uint64, ev bonjourBrowseEvent) {
	name := strings.TrimSpace(ev.InstanceName)
	if name == "" {
		return
	}
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(ev.Domain), "."))
	if domain == "" {
		domain = "local"
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.discovery.active || s.discovery.gen != gen {
		return
	}
	if s.discovery.instances == nil {
		s.discovery.instances = make(map[bonjourInstanceKey]bonjourInstanceRecord)
	}
	key := bonjourInstanceKey{
		name:       strings.ToLower(name),
		domain:     domain,
		ifaceIndex: ev.IfaceIndex,
	}
	if !ev.Added {
		changed := false
		if ev.IfaceIndex == 0 {
			for k := range s.discovery.instances {
				if k.name == key.name && k.domain == key.domain {
					delete(s.discovery.instances, k)
					changed = true
				}
			}
		} else if _, ok := s.discovery.instances[key]; ok {
			delete(s.discovery.instances, key)
			changed = true
		}
		if changed {
			s.notifyLocked()
		}
		return
	}

	cleanAddrs := normalizeNearbyAddresses(ev.Addresses)
	txtCopy := make(map[string]string, len(ev.TXT))
	for k, v := range ev.TXT {
		txtCopy[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	rec := bonjourInstanceRecord{
		instanceName: name,
		domain:       domain,
		ifaceIndex:   ev.IfaceIndex,
		hostTarget:   strings.TrimSuffix(strings.TrimSpace(ev.HostTarget), "."),
		port:         ev.Port,
		txt:          txtCopy,
		addresses:    cleanAddrs,
		lastSeen:     s.nowTime(),
	}
	s.discovery.instances[key] = rec
	s.notifyLocked()
}

// NearbyDevices returns a deduplicated, self-excluded, deterministically sorted
// snapshot of currently visible LAN desktop and mobile peers.
func (s *Service) NearbyDevices() []NearbyDevice {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.discovery.active {
		return nil
	}
	now := s.nowTime()
	s.pruneExpiredMobilesLocked(now)

	selfRID := strings.ToLower(bonjourRID(s.state.DeviceID))
	selfHost := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(s.state.HostName, ".local")))
	selfPort := 0
	if s.room != nil {
		selfPort = s.room.computePort
	}
	selfIPs := make(map[string]struct{}, len(s.state.LocalIPs))
	for _, ip := range s.state.LocalIPs {
		if parsed, err := netip.ParseAddr(strings.TrimSpace(ip)); err == nil {
			selfIPs[parsed.Unmap().WithZone("").String()] = struct{}{}
		}
	}

	type desktopGroup struct {
		dev   NearbyDevice
		addrs map[string]struct{}
	}
	groups := make(map[string]*desktopGroup)

	for _, rec := range s.discovery.instances {
		rid := strings.ToLower(rec.txt["rid"])
		if selfRID != "" && rid != "" && rid == selfRID {
			continue
		}
		if isSelfBonjourInstance(rec, selfHost, selfPort, selfIPs) {
			continue
		}

		platform := normalizeBonjourPlatform(rec.txt["os"])
		role := normalizeBonjourRole(rec.txt["role"])
		displayName := sanitizeNearbyName(rec.instanceName)
		if displayName == "" {
			displayName = sanitizeNearbyName(strings.TrimSuffix(rec.txt["host"], ".local"))
		}
		if displayName == "" {
			displayName = sanitizeNearbyName(strings.TrimSuffix(rec.hostTarget, ".local"))
		}
		if displayName == "" {
			displayName = "Mypeless"
		}

		groupKey := "inst:" + strings.ToLower(displayName) + ":" + strconv.Itoa(rec.port)
		if rid != "" {
			groupKey = "rid:" + rid
		}

		g := groups[groupKey]
		if g == nil {
			g = &desktopGroup{
				dev: NearbyDevice{
					ID:       "desktop:" + groupKey,
					Name:     displayName,
					Platform: platform,
					Role:     role,
					Port:     rec.port,
					Channel:  rec.txt["ch"],
					RID:      rid,
					Verified: false,
					LastSeen: rec.lastSeen,
				},
				addrs: make(map[string]struct{}),
			}
			groups[groupKey] = g
		} else {
			if rec.lastSeen.After(g.dev.LastSeen) {
				g.dev.LastSeen = rec.lastSeen
			}
			if g.dev.Port == 0 && rec.port > 0 {
				g.dev.Port = rec.port
			}
			if g.dev.Channel == "" && rec.txt["ch"] != "" {
				g.dev.Channel = rec.txt["ch"]
			}
			if g.dev.Platform == "macos" && platform != "macos" {
				g.dev.Platform = platform
			}
		}
		for _, addr := range rec.addresses {
			g.addrs[addr] = struct{}{}
		}
	}

	out := make([]NearbyDevice, 0, len(groups)+len(s.discovery.mobiles))
	for _, g := range groups {
		addrs := make([]string, 0, len(g.addrs))
		for addr := range g.addrs {
			addrs = append(addrs, addr)
		}
		g.dev.Addresses = sortNearbyAddresses(addrs)
		out = append(out, g.dev)
	}

	for _, mob := range s.discovery.mobiles {
		var addrs []string
		if mob.address != "" {
			addrs = []string{mob.address}
		}
		out = append(out, NearbyDevice{
			ID:        mob.id,
			Name:      mob.name,
			Platform:  mob.platform,
			Role:      "mobile",
			Addresses: addrs,
			Verified:  false,
			LastSeen:  mob.lastSeen,
		})
	}

	slices.SortFunc(out, func(a, b NearbyDevice) int {
		if a.Role != b.Role {
			if a.Role == "desktop" {
				return -1
			}
			if b.Role == "desktop" {
				return 1
			}
			return strings.Compare(a.Role, b.Role)
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		if c := strings.Compare(a.Platform, b.Platform); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func isSelfBonjourInstance(rec bonjourInstanceRecord, selfHost string, selfPort int, selfIPs map[string]struct{}) bool {
	if selfPort <= 0 || rec.port != selfPort {
		return false
	}
	if selfHost != "" {
		inst := strings.ToLower(strings.TrimSuffix(rec.instanceName, ".local"))
		txtHost := strings.ToLower(strings.TrimSuffix(rec.txt["host"], ".local"))
		targetHost := strings.ToLower(strings.TrimSuffix(rec.hostTarget, ".local"))
		if inst == selfHost || txtHost == selfHost || targetHost == selfHost {
			return true
		}
	}
	for _, addr := range rec.addresses {
		if parsed, err := netip.ParseAddr(addr); err == nil {
			clean := parsed.Unmap().WithZone("")
			if clean.IsLoopback() {
				return true
			}
			if _, match := selfIPs[clean.String()]; match {
				return true
			}
		}
	}
	return false
}

func (s *Service) pruneExpiredMobilesLocked(now time.Time) bool {
	if len(s.discovery.mobiles) == 0 {
		return false
	}
	changed := false
	for id, rec := range s.discovery.mobiles {
		if now.Sub(rec.lastSeen) > nearbyMobileTTL {
			delete(s.discovery.mobiles, id)
			changed = true
		}
	}
	return changed
}

func (s *Service) allowDiscoveryRateLocked(ipKey string, now time.Time) bool {
	if s.discovery.rate == nil {
		s.discovery.rate = make(map[string]rateWindow)
	}
	if len(s.discovery.rate) >= nearbyRateMaxTrackedIP {
		for k, win := range s.discovery.rate {
			if now.Sub(win.start) >= nearbyRateWindow {
				delete(s.discovery.rate, k)
			}
		}
		if _, exists := s.discovery.rate[ipKey]; !exists && len(s.discovery.rate) >= nearbyRateMaxTrackedIP {
			return false
		}
	}
	win, ok := s.discovery.rate[ipKey]
	if !ok || now.Sub(win.start) >= nearbyRateWindow {
		s.discovery.rate[ipKey] = rateWindow{start: now, count: 1}
		return true
	}
	if win.count >= nearbyRateLimitPerIP {
		return false
	}
	win.count++
	s.discovery.rate[ipKey] = win
	return true
}

type discoveryAnnounceRequest struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Action   string `json:"action"`
}

func (s *Service) handleDiscoveryAnnounce(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	out := json.NewEncoder(w)
	fail := func(status int) {
		w.WriteHeader(status)
		_ = out.Encode(map[string]any{"ok": false, "error": http.StatusText(status)})
	}

	if r.Method != http.MethodPost {
		fail(http.StatusMethodNotAllowed)
		return
	}

	remoteIP, ok := parseLANRemoteIP(r.RemoteAddr)
	if !ok {
		fail(http.StatusForbidden)
		return
	}
	ipStr := remoteIP.Unmap().WithZone("").String()

	now := s.nowTime()
	s.mu.Lock()
	active := s.discovery.active
	if !active {
		s.mu.Unlock()
		_ = out.Encode(map[string]any{"ok": true, "accepted": false})
		return
	}
	if !s.allowDiscoveryRateLocked(ipStr, now) {
		s.mu.Unlock()
		fail(http.StatusTooManyRequests)
		return
	}
	s.mu.Unlock()

	if r.ContentLength > nearbyAnnounceMaxBytes {
		fail(http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, nearbyAnnounceMaxBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		fail(http.StatusBadRequest)
		return
	}

	var req discoveryAnnounceRequest
	if err := json.Unmarshal(body, &req); err != nil {
		fail(http.StatusBadRequest)
		return
	}
	if !validNearbySessionID(req.ID) {
		fail(http.StatusBadRequest)
		return
	}
	if req.Platform != "ios" && req.Platform != "android" {
		fail(http.StatusBadRequest)
		return
	}
	action := req.Action
	if action == "" {
		action = "announce"
	}
	if action != "announce" && action != "leave" {
		fail(http.StatusBadRequest)
		return
	}

	name := sanitizeNearbyName(req.Name)
	if name == "" {
		if req.Platform == "ios" {
			name = "iPhone"
		} else {
			name = "Android"
		}
	}

	s.mu.Lock()
	if !s.discovery.active {
		s.mu.Unlock()
		_ = out.Encode(map[string]any{"ok": true, "accepted": false})
		return
	}
	s.pruneExpiredMobilesLocked(now)
	if s.discovery.mobiles == nil {
		s.discovery.mobiles = make(map[string]nearbyMobileRecord)
	}
	if action == "leave" {
		if _, existed := s.discovery.mobiles[req.ID]; existed {
			delete(s.discovery.mobiles, req.ID)
			s.notifyLocked()
		}
	} else {
		prev, existed := s.discovery.mobiles[req.ID]
		if !existed && len(s.discovery.mobiles) >= nearbyMobileMaxEntries {
			s.mu.Unlock()
			fail(http.StatusTooManyRequests)
			return
		}
		s.discovery.mobiles[req.ID] = nearbyMobileRecord{
			id:       req.ID,
			name:     name,
			platform: req.Platform,
			address:  ipStr,
			lastSeen: now,
		}
		if !existed || prev.name != name || prev.platform != req.Platform || prev.address != ipStr {
			s.notifyLocked()
		}
	}
	hostName := s.state.HostName
	rid := bonjourRID(s.state.DeviceID)
	s.mu.Unlock()

	_ = out.Encode(map[string]any{
		"ok":       true,
		"accepted": true,
		"hostName": hostName,
		"os":       runtime.GOOS,
		"rid":      rid,
	})
}

func parseLANRemoteIP(remoteAddr string) (netip.Addr, bool) {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else {
		host = strings.Trim(host, "[]")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	if !lanIP(ip) {
		return netip.Addr{}, false
	}
	return ip, true
}

func validNearbySessionID(id string) bool {
	if len(id) < 16 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func sanitizeNearbyName(raw string) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		count++
		if count >= nearbyMaxNameRunes {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func normalizeNearbyAddresses(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		ip, err := netip.ParseAddr(strings.TrimSpace(entry))
		if err != nil {
			continue
		}
		ip = ip.Unmap().WithZone("")
		if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || !lanIP(ip) {
			continue
		}
		s := ip.String()
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return sortNearbyAddresses(out)
}

func sortNearbyAddresses(addrs []string) []string {
	slices.SortFunc(addrs, func(a, b string) int {
		ra, rb := nearbyAddrRank(a), nearbyAddrRank(b)
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	return addrs
}

func nearbyAddrRank(raw string) int {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return 9
	}
	ip = ip.Unmap()
	switch {
	case ip.Is4() && ip.IsPrivate():
		return 0
	case ip.Is4() && ip.IsLinkLocalUnicast():
		return 1
	case ip.Is6() && ip.IsPrivate():
		return 2
	case ip.Is6() && ip.IsLinkLocalUnicast():
		return 3
	case ip.IsLoopback():
		return 4
	default:
		return 5
	}
}
