package mobileapp

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const (
	lanAnnounceInterval = 2500 * time.Millisecond
	lanAnnounceTimeout  = 1500 * time.Millisecond
)

// lanDevice matches the cross-platform DNS-SD event contract emitted by
// iOS (LANBrowser.swift) and Android (LANBrowser.kt) on "lanDevices".
type lanDevice struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Host     string   `json:"host"`
	IP       string   `json:"ip"`
	IPs      []string `json:"ips"`
	Port     int      `json:"port"`
	OS       string   `json:"os"`
	Channel  string   `json:"channel"`
	RID      string   `json:"rid"`
	Announce bool     `json:"announce"`
}

type lanAnnouncePayload struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Action   string `json:"action"`
}

type lanTarget struct {
	ip   string
	port int
}

type lanRuntime struct {
	mu             sync.Mutex
	activeTargets  []lanTarget
	announcedSet   map[string]lanTarget
	cancel         context.CancelFunc
	triggerCh      chan struct{}
	sessionCounter int
}

type lanDiscoveryState struct {
	open           bool
	scanning       bool
	sessionID      string
	deviceName     string
	platform       string
	guideHost      string
	devices        []lanDevice
	pairedLinks    map[string]string
	refreshedLinks map[string]bool
	verifying      map[string]bool

	rt *lanRuntime

	// Optional hooks for deterministic unit tests (nil in production).
	transport        http.RoundTripper
	announceInterval time.Duration
	nativeControl    func(method string) error
	resolveName      func() string
	onIMESync        func()
	onWatchSync      func()
	persistMeta      func(map[string]recentHost)
	runOnUI          func(func())
}

func (s *lanDiscoveryState) runtime() *lanRuntime {
	if s.rt == nil {
		s.rt = &lanRuntime{}
	}
	return s.rt
}

func newEphemeralSessionID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand failure is practically unreachable on modern OSes; fall back to time entropy.
		now := strconv.FormatInt(time.Now().UnixNano(), 16)
		padded := strings.Repeat("0", max(0, 32-len(now))) + now
		return padded[len(padded)-32:]
	}
	return hex.EncodeToString(raw[:])
}

func defaultDiscoveryPlatform(override, keyboardPlatform string) string {
	for _, candidate := range []string{override, runtime.GOOS, keyboardPlatform} {
		switch strings.ToLower(strings.TrimSpace(candidate)) {
		case "ios":
			return "ios"
		case "android":
			return "android"
		}
	}
	return "ios"
}

func defaultMobileDisplayName(platform string) string {
	if platform == "android" {
		return "Android"
	}
	return "iPhone"
}

func lanDisplayName(dev lanDevice) string {
	if name := strings.TrimSpace(dev.Host); name != "" {
		return name
	}
	if name := strings.TrimSpace(dev.Name); name != "" {
		return name
	}
	return dev.IP
}

func parseLANDevices(raw []byte) ([]lanDevice, error) {
	var incoming []lanDevice
	if err := json.Unmarshal(raw, &incoming); err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(incoming))
	out := make([]lanDevice, 0, len(incoming))
	for _, item := range incoming {
		if item.Port < 1 || item.Port > 65535 {
			continue
		}
		ips := mergeLocalIPs(item.IP, item.IPs, nil)
		if len(ips) == 0 {
			continue
		}
		item.IP = ips[0]
		item.IPs = ips
		item.ID = strings.TrimSpace(item.ID)
		item.Name = strings.TrimSpace(item.Name)
		item.Host = strings.TrimSpace(item.Host)
		if item.Host == "" {
			if item.Name != "" {
				item.Host = item.Name
			} else {
				item.Host = item.IP
			}
		}
		if item.Name == "" {
			item.Name = item.Host
		}
		item.OS = strings.ToLower(strings.TrimSpace(item.OS))
		if item.OS == "" {
			// Legacy desktop records omit os; default to darwin.
			item.OS = "darwin"
		}
		item.Channel = strings.TrimSpace(item.Channel)
		if item.Channel == "" {
			item.Channel = "stable"
		}
		item.RID = strings.ToLower(strings.TrimSpace(item.RID))
		if item.ID == "" {
			item.ID = item.Host + "|" + item.IP + "|" + strconv.Itoa(item.Port)
		}
		if _, dup := seen[item.ID]; dup {
			continue
		}
		seen[item.ID] = struct{}{}
		out = append(out, item)
	}
	slices.SortStableFunc(out, func(a, b lanDevice) int {
		na, nb := strings.ToLower(lanDisplayName(a)), strings.ToLower(lanDisplayName(b))
		if c := cmp.Compare(na, nb); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}

func matchRecentByRID(recent []string, rid string) (string, pairing, bool) {
	rid = strings.ToLower(strings.TrimSpace(rid))
	if rid == "" {
		return "", pairing{}, false
	}
	for _, link := range recent {
		room, err := parsePairing(link)
		if err != nil || room.code == "" {
			continue
		}
		if watchRouteID(computeToken(room.code)) == rid {
			return link, room, true
		}
	}
	return "", pairing{}, false
}

func sendLANAnnounce(ctx context.Context, ip string, port int, payload lanAnnouncePayload, transport http.RoundTripper) error {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil || !localIP(parsed) {
		return errors.New("lan announce rejected non-local ip")
	}
	if port < 1 || port > 65535 {
		return errors.New("lan announce rejected invalid port")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := "http://" + net.JoinHostPort(parsed.String(), strconv.Itoa(port)) + "/api/discovery/announce"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{
		Timeout:   lanAnnounceTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return errors.New("lan announce redirect blocked")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("lan announce failed")
	}
	return nil
}

func (remote *app) runLANUI(fn func()) {
	if remote.lan.runOnUI != nil {
		remote.lan.runOnUI(fn)
		return
	}
	if remote.window != nil {
		remote.window.Update(fn)
		return
	}
	fn()
}

func (remote *app) callLANNative(method string) {
	if remote.lan.nativeControl != nil {
		_ = remote.lan.nativeControl(method)
		return
	}
	if remote.window == nil {
		return
	}
	go func() {
		_ = mygo.Native("remoteinput").Call(context.Background(), method, nil, nil)
	}()
}

func (remote *app) resolveLANDeviceName(platform string) string {
	if remote.lan.resolveName != nil {
		if name := sanitizeDeviceName(remote.lan.resolveName()); name != "" {
			return name
		}
	} else if remote.window != nil {
		if name := sanitizeDeviceName(platformDeviceName()); name != "" {
			return name
		}
	}
	return defaultMobileDisplayName(platform)
}

func (remote *app) startLANDiscovery() {
	if remote.lan.open {
		return
	}
	remote.closeCamera()
	remote.lan.guideHost = ""
	remote.lan.open = true
	remote.lan.scanning = true
	remote.lan.devices = nil
	remote.lan.pairedLinks = make(map[string]string)
	remote.lan.refreshedLinks = make(map[string]bool)
	remote.lan.verifying = make(map[string]bool)

	sessionID := newEphemeralSessionID()
	platform := defaultDiscoveryPlatform(remote.lan.platform, remote.keyboardPlatform)
	ctx, cancel := context.WithCancel(context.Background())
	trigger := make(chan struct{}, 1)
	rt := remote.lan.runtime()

	rt.mu.Lock()
	rt.sessionCounter++
	counter := rt.sessionCounter
	remote.lan.sessionID = sessionID
	rt.activeTargets = nil
	rt.announcedSet = make(map[string]lanTarget)
	rt.cancel = cancel
	rt.triggerCh = trigger
	if remote.lan.deviceName == "" {
		remote.lan.deviceName = defaultMobileDisplayName(platform)
	}
	rt.mu.Unlock()

	interval := remote.lan.announceInterval
	if interval <= 0 {
		interval = lanAnnounceInterval
	}
	transport := remote.lan.transport

	go remote.runLANAnnounceLoop(ctx, rt, counter, sessionID, platform, interval, transport, trigger)
	remote.callLANNative("startLANDiscovery")
	remote.refresh()
}

func (remote *app) refreshLANDiscovery() {
	if !remote.lan.open {
		remote.startLANDiscovery()
		return
	}
	remote.lan.scanning = true
	remote.callLANNative("stopLANDiscovery")
	remote.callLANNative("startLANDiscovery")
	rt := remote.lan.runtime()
	rt.mu.Lock()
	ch := rt.triggerCh
	rt.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	remote.refresh()
}

func (remote *app) stopLANDiscovery() {
	rt := remote.lan.rt
	if rt == nil && !remote.lan.open {
		return
	}
	var (
		wasOpen   = remote.lan.open
		cancel    context.CancelFunc
		sessionID = remote.lan.sessionID
		name      = remote.lan.deviceName
		platform  = defaultDiscoveryPlatform(remote.lan.platform, remote.keyboardPlatform)
		targets   []lanTarget
		transport = remote.lan.transport
	)
	if rt != nil {
		rt.mu.Lock()
		wasOpen = wasOpen || rt.cancel != nil
		cancel = rt.cancel
		name = remote.lan.deviceName
		targets = make([]lanTarget, 0, len(rt.announcedSet))
		for _, target := range rt.announcedSet {
			targets = append(targets, target)
		}
		rt.cancel = nil
		rt.triggerCh = nil
		rt.activeTargets = nil
		rt.announcedSet = nil
		rt.mu.Unlock()
	}
	remote.lan.sessionID = ""

	if !wasOpen {
		return
	}
	if cancel != nil {
		cancel()
	}
	remote.lan.open = false
	remote.lan.scanning = false
	remote.lan.verifying = nil

	if sessionID != "" && len(targets) > 0 {
		if name == "" {
			name = defaultMobileDisplayName(platform)
		}
		payload := lanAnnouncePayload{
			ID:       sessionID,
			Name:     name,
			Platform: platform,
			Action:   "leave",
		}
		go func() {
			leaveCtx, leaveCancel := context.WithTimeout(context.Background(), lanAnnounceTimeout)
			defer leaveCancel()
			var wg sync.WaitGroup
			for _, target := range targets {
				wg.Add(1)
				go func(t lanTarget) {
					defer wg.Done()
					_ = sendLANAnnounce(leaveCtx, t.ip, t.port, payload, transport)
				}(target)
			}
			wg.Wait()
		}()
	}

	remote.callLANNative("stopLANDiscovery")
	remote.refresh()
}

func (remote *app) runLANAnnounceLoop(
	ctx context.Context,
	rt *lanRuntime,
	counter int,
	sessionID, platform string,
	interval time.Duration,
	transport http.RoundTripper,
	trigger <-chan struct{},
) {
	if resolved := remote.resolveLANDeviceName(platform); resolved != "" {
		rt.mu.Lock()
		if rt.sessionCounter == counter {
			remote.lan.deviceName = resolved
		}
		rt.mu.Unlock()
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	announceOnce := func() {
		rt.mu.Lock()
		if rt.sessionCounter != counter {
			rt.mu.Unlock()
			return
		}
		targets := slices.Clone(rt.activeTargets)
		name := remote.lan.deviceName
		if name == "" {
			name = defaultMobileDisplayName(platform)
		}
		rt.mu.Unlock()
		if len(targets) == 0 {
			return
		}
		payload := lanAnnouncePayload{
			ID:       sessionID,
			Name:     name,
			Platform: platform,
			Action:   "announce",
		}
		for _, target := range targets {
			if ctx.Err() != nil {
				return
			}
			go func(t lanTarget) {
				reqCtx, reqCancel := context.WithTimeout(ctx, lanAnnounceTimeout)
				defer reqCancel()
				if err := sendLANAnnounce(reqCtx, t.ip, t.port, payload, transport); err == nil {
					rt.mu.Lock()
					if rt.sessionCounter == counter && rt.announcedSet != nil {
						key := net.JoinHostPort(t.ip, strconv.Itoa(t.port))
						rt.announcedSet[key] = t
					}
					rt.mu.Unlock()
				}
			}(target)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-trigger:
			announceOnce()
		case <-ticker.C:
			announceOnce()
		}
	}
}

func (remote *app) handleLANDevices(raw []byte) {
	if !remote.lan.open {
		return
	}
	devices, err := parseLANDevices(raw)
	if err != nil {
		return
	}

	pairedLinks := make(map[string]string)
	var announceTargets []lanTarget
	seenTarget := make(map[string]struct{})
	for _, dev := range devices {
		if link, _, ok := matchRecentByRID(remote.recent, dev.RID); ok {
			pairedLinks[dev.ID] = link
		}
		if dev.Announce {
			key := net.JoinHostPort(dev.IP, strconv.Itoa(dev.Port))
			if _, dup := seenTarget[key]; !dup {
				seenTarget[key] = struct{}{}
				announceTargets = append(announceTargets, lanTarget{ip: dev.IP, port: dev.Port})
			}
		}
	}

	// Sort paired devices ahead of nearby unpaired devices while preserving name order.
	slices.SortStableFunc(devices, func(a, b lanDevice) int {
		_, ap := pairedLinks[a.ID]
		_, bp := pairedLinks[b.ID]
		if ap != bp {
			if ap {
				return -1
			}
			return 1
		}
		na, nb := strings.ToLower(lanDisplayName(a)), strings.ToLower(lanDisplayName(b))
		if c := cmp.Compare(na, nb); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	remote.lan.devices = devices
	remote.lan.pairedLinks = pairedLinks

	rt := remote.lan.runtime()
	rt.mu.Lock()
	prevCount := len(rt.activeTargets)
	prevSet := make(map[string]struct{}, prevCount)
	for _, t := range rt.activeTargets {
		prevSet[net.JoinHostPort(t.ip, strconv.Itoa(t.port))] = struct{}{}
	}
	hasNewTarget := false
	for _, t := range announceTargets {
		if _, existed := prevSet[net.JoinHostPort(t.ip, strconv.Itoa(t.port))]; !existed {
			hasNewTarget = true
			break
		}
	}
	rt.activeTargets = announceTargets
	trigger := rt.triggerCh
	counter := rt.sessionCounter
	transport := remote.lan.transport
	rt.mu.Unlock()

	if hasNewTarget && trigger != nil {
		select {
		case trigger <- struct{}{}:
		default:
		}
	}

	// Verify any newly observed IP/port for known paired hosts via HMAC challenge before updating cache.
	remote.verifyPairedLANRoutes(devices, pairedLinks, rt, counter, transport)
	remote.refresh()
}

func (remote *app) verifyPairedLANRoutes(devices []lanDevice, pairedLinks map[string]string, rt *lanRuntime, counter int, transport http.RoundTripper) {
	if remote.lan.verifying == nil {
		remote.lan.verifying = make(map[string]bool)
	}
	for _, dev := range devices {
		link, ok := pairedLinks[dev.ID]
		if !ok {
			continue
		}
		room, err := parsePairing(link)
		if err != nil || room.code == "" {
			continue
		}
		token := computeToken(room.code)
		meta := remote.hostsMeta[link]
		existingIPs := mergeLocalIPs(meta.ConnectedIP, meta.LocalIPs, nil)
		existingPort := computePort(meta.ComputePort)

		for _, ip := range dev.IPs {
			alreadyPrimary := meta.ConnectedIP == ip && existingPort == dev.Port
			alreadyKnownSecondary := ip != dev.IP && slices.Contains(existingIPs, ip) && existingPort == dev.Port
			if alreadyPrimary || alreadyKnownSecondary {
				continue
			}
			key := link + "|" + ip + "|" + strconv.Itoa(dev.Port)
			if remote.lan.verifying[key] {
				continue
			}
			remote.lan.verifying[key] = true
			candidateDev := dev
			candidateIP := ip
			candidateLink := link
			go func() {
				verifyCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				addr := net.JoinHostPort(candidateIP, strconv.Itoa(candidateDev.Port))
				// Never allow primary=true 401 fallback for newly discovered LAN endpoints.
				if !verifyRoute(verifyCtx, addr, token, false, transport) {
					return
				}
				remote.runLANUI(func() {
					rt.mu.Lock()
					sameSession := rt.sessionCounter == counter
					rt.mu.Unlock()
					if !sameSession {
						return
					}
					remote.applyVerifiedLANRoute(candidateLink, candidateDev, candidateIP)
				})
			}()
		}
	}
}

func (remote *app) applyVerifiedLANRoute(link string, dev lanDevice, verifiedIP string) {
	if !slices.Contains(remote.recent, link) {
		return
	}
	if remote.hostsMeta == nil {
		remote.hostsMeta = make(map[string]recentHost)
	}
	meta := remote.hostsMeta[link]
	meta.ConnectedIP = verifiedIP
	meta.ComputePort = computePort(dev.Port)
	meta.LocalIPs = mergeLocalIPs(verifiedIP, nil, meta.LocalIPs)
	if strings.TrimSpace(meta.HostName) == "" && strings.TrimSpace(dev.Host) != "" {
		meta.HostName = strings.TrimSpace(dev.Host)
	}
	if meta.OS == "" {
		if osKind := normalizeHostOS(dev.OS, dev.Host); osKind != "" {
			meta.OS = osKind
		}
	}
	if recentHostEqual(remote.hostsMeta[link], meta) {
		return
	}
	remote.hostsMeta[link] = meta
	if remote.lan.refreshedLinks == nil {
		remote.lan.refreshedLinks = make(map[string]bool)
	}
	remote.lan.refreshedLinks[link] = true
	if remote.found == nil {
		remote.found = make(map[string]hostRoute)
	}
	remote.found[link] = hostRoute{online: true, sameSubnet: true, latency: time.Millisecond}
	remote.routes.Set(remote.routes.Peek() + 1)

	if remote.lan.onIMESync != nil {
		remote.lan.onIMESync()
	} else {
		remote.syncIME()
	}
	if remote.lan.onWatchSync != nil {
		remote.lan.onWatchSync()
	} else {
		remote.syncWatch()
	}
	if remote.lan.persistMeta != nil {
		remote.lan.persistMeta(remote.hostsMeta)
	} else if remote.window != nil {
		data, _ := json.Marshal(remote.hostsMeta)
		go mygo.Secrets.Set("mobile-recent-meta", data)
	}
	remote.refresh()
}

func (remote *app) selectLANDevice(dev lanDevice) {
	link := remote.lan.pairedLinks[dev.ID]
	if link != "" {
		remote.stopLANDiscovery()
		remote.openPairing(link)
		return
	}
	// Never bypass authentication or auto-connect to an unpaired desktop.
	targetName := lanDisplayName(dev)
	remote.stopLANDiscovery()
	remote.lan.guideHost = targetName
	remote.status = ""
	remote.refresh()
}

func (remote *app) openLANDiscoveryFromMenu() {
	remote.hostMenuOpen = false
	if remote.connected || remote.connecting {
		remote.disconnect()
	}
	remote.manualPair = false
	remote.startLANDiscovery()
}
