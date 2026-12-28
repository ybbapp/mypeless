package mobileapp

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	lanAnnounceInterval   = 2500 * time.Millisecond
	lanAnnounceTimeout    = 1500 * time.Millisecond
	lanPairRequestTimeout = 2500 * time.Millisecond
	lanPairPollInterval   = 600 * time.Millisecond
	lanPairPollTimeout    = 65 * time.Second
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
	RID             string   `json:"rid"`
	Announce        bool     `json:"announce"`
	Version         string   `json:"ver,omitempty"`
	ProtocolVersion int      `json:"proto,omitempty"`
}

type lanAnnouncePayload struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Action   string `json:"action"`
}

type lanPairRequestPayload struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	PublicKey  string `json:"publicKey"`
	Platform   string `json:"platform"`
	Timestamp  int64  `json:"timestamp"`
	Signature  string `json:"signature"`
}

type lanPairRequestResponse struct {
	OK            bool   `json:"ok"`
	Status        string `json:"status"`
	RequestID     string `json:"requestId"`
	RequestSecret string `json:"requestSecret"`
	ExpiresInSec  int    `json:"expiresInSec"`
}

type lanPairStatusPayload struct {
	RequestID     string `json:"requestId"`
	RequestSecret string `json:"requestSecret"`
}

type lanPairStatusResponse struct {
	OK       bool     `json:"ok"`
	Status   string   `json:"status"`
	Invite   string   `json:"invite"`
	LANIPs   []string `json:"lanIPs"`
	Port     int      `json:"port"`
	HostName string   `json:"hostName"`
	OS       string   `json:"os"`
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
	pairCancel     context.CancelFunc
	pairCounter    int
}

type lanDiscoveryState struct {
	open             bool
	scanning         bool
	sessionID        string
	deviceName       string
	platform         string
	guideHost        string
	pendingHost      string
	pendingDeviceID  string
	pendingRequestID string
	devices          []lanDevice
	pairedLinks      map[string]string
	refreshedLinks   map[string]bool
	verifying        map[string]bool

	rt *lanRuntime

	// Optional hooks for deterministic unit tests (nil in production).
	transport        http.RoundTripper
	announceInterval time.Duration
	pairPollInterval time.Duration
	pairTimeout      time.Duration
	nativeControl    func(method string) error
	resolveName      func() string
	resolveIdentity  func() (ed25519.PrivateKey, error)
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

func sendLANPairRequest(ctx context.Context, ip string, port int, payload lanPairRequestPayload, transport http.RoundTripper) (int, lanPairRequestResponse, error) {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil || !localIP(parsed) {
		return 0, lanPairRequestResponse{}, errors.New("lan pair-request rejected non-local ip")
	}
	if port < 1 || port > 65535 {
		return 0, lanPairRequestResponse{}, errors.New("lan pair-request rejected invalid port")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, lanPairRequestResponse{}, err
	}
	endpoint := "http://" + net.JoinHostPort(parsed.String(), strconv.Itoa(port)) + "/api/discovery/pair-request"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, lanPairRequestResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{
		Timeout:   lanPairRequestTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, lanPairRequestResponse{}, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, lanPairRequestResponse{}, errors.New("lan pair-request redirect blocked")
	}
	var out lanPairRequestResponse
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, nil
}

func sendLANPairStatus(ctx context.Context, ip string, port int, payload lanPairStatusPayload, transport http.RoundTripper) (int, lanPairStatusResponse, error) {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil || !localIP(parsed) {
		return 0, lanPairStatusResponse{}, errors.New("lan pair-status rejected non-local ip")
	}
	if port < 1 || port > 65535 {
		return 0, lanPairStatusResponse{}, errors.New("lan pair-status rejected invalid port")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, lanPairStatusResponse{}, err
	}
	endpoint := "http://" + net.JoinHostPort(parsed.String(), strconv.Itoa(port)) + "/api/discovery/pair-status"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, lanPairStatusResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{
		Timeout:   lanPairRequestTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, lanPairStatusResponse{}, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, lanPairStatusResponse{}, errors.New("lan pair-status redirect blocked")
	}
	var out lanPairStatusResponse
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, nil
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
	remote.cancelLANPairRequest()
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
	remote.cancelLANPairRequest()
	rt := remote.lan.rt
	if rt == nil && !remote.lan.open {
		return
	}
	var (
		wasOpen   = remote.lan.open
		cancel    context.CancelFunc
		sessionID = remote.lan.sessionID
		name      string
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
				start := time.Now()
				// Never allow primary=true 401 fallback for newly discovered LAN endpoints.
				if !verifyRoute(verifyCtx, addr, token, false, transport) {
					return
				}
				latency := time.Since(start)
				networks, _ := net.InterfaceAddrs()
				sameSubnet := isSameSubnetWithAddrs(candidateIP, networks)
				remote.runLANUI(func() {
					rt.mu.Lock()
					sameSession := rt.sessionCounter == counter
					rt.mu.Unlock()
					if !sameSession {
						return
					}
					remote.applyVerifiedLANRoute(candidateLink, candidateDev, candidateIP, latency, sameSubnet)
				})
			}()
		}
	}
}

func (remote *app) applyVerifiedLANRoute(link string, dev lanDevice, verifiedIP string, latency time.Duration, sameSubnet bool) {
	if !slices.Contains(remote.recent, link) {
		return
	}
	if remote.hostsMeta == nil {
		remote.hostsMeta = make(map[string]recentHost)
	}
	candidateRoute := hostRoute{
		online:     true,
		sameSubnet: sameSubnet,
		latency:    latency,
		bestIP:     verifiedIP,
	}
	oldRoute, hadOld := remote.found[link]
	promotePrimary := !hadOld || !oldRoute.online || oldRoute.bestIP == "" || oldRoute.bestIP == verifiedIP || compareRoutes(candidateRoute, oldRoute) < 0

	meta := remote.hostsMeta[link]
	meta.ComputePort = computePort(dev.Port)
	if promotePrimary {
		meta.ConnectedIP = verifiedIP
		meta.LocalIPs = mergeLocalIPs(verifiedIP, nil, meta.LocalIPs)
	} else {
		meta.LocalIPs = mergeLocalIPs(meta.ConnectedIP, []string{verifiedIP}, meta.LocalIPs)
	}
	if strings.TrimSpace(meta.HostName) == "" && strings.TrimSpace(dev.Host) != "" {
		meta.HostName = strings.TrimSpace(dev.Host)
	}
	if meta.OS == "" {
		if osKind := normalizeHostOS(dev.OS, dev.Host); osKind != "" {
			meta.OS = osKind
		}
	}
	metaUnchanged := recentHostEqual(remote.hostsMeta[link], meta)
	if metaUnchanged && (!promotePrimary || (hadOld && hostRouteEqual(oldRoute, candidateRoute))) {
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
	if promotePrimary {
		remote.found[link] = candidateRoute
	}
	remote.syncIME()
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

func (remote *app) clearLANPairState() {
	if rt := remote.lan.rt; rt != nil {
		rt.mu.Lock()
		if rt.pairCancel != nil {
			rt.pairCancel()
			rt.pairCancel = nil
		}
		rt.mu.Unlock()
	}
	remote.lan.pendingHost = ""
	remote.lan.pendingDeviceID = ""
	remote.lan.pendingRequestID = ""
}

func (remote *app) cancelLANPairRequest() {
	if rt := remote.lan.rt; rt != nil {
		rt.mu.Lock()
		rt.pairCounter++
		if rt.pairCancel != nil {
			rt.pairCancel()
			rt.pairCancel = nil
		}
		rt.mu.Unlock()
	}
	remote.lan.pendingHost = ""
	remote.lan.pendingDeviceID = ""
	remote.lan.pendingRequestID = ""
}

func (remote *app) finishLANPairUI(rt *lanRuntime, pairSeq int, fn func()) {
	remote.runLANUI(func() {
		rt.mu.Lock()
		active := rt.pairCounter == pairSeq
		rt.mu.Unlock()
		if !active {
			return
		}
		fn()
	})
}

func (remote *app) requestLANPairing(dev lanDevice) {
	remote.cancelLANPairRequest()
	hostName := lanDisplayName(dev)
	ips := mergeLocalIPs(dev.IP, dev.IPs, nil)
	port := dev.Port
	if len(ips) == 0 || port < 1 || port > 65535 {
		remote.stopLANDiscovery()
		remote.lan.guideHost = hostName
		remote.status = ""
		remote.refresh()
		return
	}

	remote.lan.guideHost = ""
	remote.lan.pendingHost = hostName
	remote.lan.pendingDeviceID = dev.ID
	remote.lan.pendingRequestID = ""
	remote.status = ""

	rt := remote.lan.runtime()
	ctx, cancel := context.WithCancel(context.Background())
	rt.mu.Lock()
	rt.pairCounter++
	pairSeq := rt.pairCounter
	rt.pairCancel = cancel
	rt.mu.Unlock()

	platform := defaultDiscoveryPlatform(remote.lan.platform, remote.keyboardPlatform)
	deviceName := remote.resolveLANDeviceName(platform)
	transport := remote.lan.transport
	resolveKey := remote.lan.resolveIdentity
	pollInterval := remote.lan.pairPollInterval
	if pollInterval <= 0 {
		pollInterval = lanPairPollInterval
	}
	maxWait := remote.lan.pairTimeout
	if maxWait <= 0 {
		maxWait = lanPairPollTimeout
	}
	nowFn := remote.now
	if nowFn == nil {
		nowFn = time.Now
	}
	ts := nowFn().Unix()

	remote.refresh()
	go remote.runLANPairFlow(ctx, rt, pairSeq, dev, hostName, ips, port, platform, deviceName, ts, transport, resolveKey, pollInterval, maxWait)
}

func prioritizeLANPairIPs(ctx context.Context, ips []string, port int, networks []net.Addr, allowTCPProbe bool) []string {
	if len(ips) <= 1 {
		return slices.Clone(ips)
	}
	ordered := slices.Clone(ips)
	slices.SortStableFunc(ordered, func(a, b string) int {
		aSame := isSameSubnetWithAddrs(a, networks)
		bSame := isSameSubnetWithAddrs(b, networks)
		if aSame != bSame {
			if aSame {
				return -1
			}
			return 1
		}
		return 0
	})
	if !allowTCPProbe || port < 1 || port > 65535 {
		return ordered
	}

	probeCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	type probeResult struct {
		ip         string
		sameSubnet bool
		latency    time.Duration
		ok         bool
	}
	results := make(chan probeResult, len(ordered))
	var dialer net.Dialer
	for _, ip := range ordered {
		addr := net.JoinHostPort(ip, strconv.Itoa(port))
		same := isSameSubnetWithAddrs(ip, networks)
		go func(ip, addr string, same bool) {
			start := time.Now()
			conn, err := dialer.DialContext(probeCtx, "tcp", addr)
			if err != nil {
				results <- probeResult{ip: ip, sameSubnet: same}
				return
			}
			_ = conn.Close()
			results <- probeResult{ip: ip, sameSubnet: same, latency: time.Since(start), ok: true}
		}(ip, addr, same)
	}

	var reachable []probeResult
	var coalesce *time.Timer
	var coalesceCh <-chan time.Time
	defer func() {
		if coalesce != nil {
			coalesce.Stop()
		}
	}()
	for range len(ordered) {
		select {
		case <-ctx.Done():
			return ordered
		case <-coalesceCh:
			cancel()
			goto done
		case r := <-results:
			if r.ok {
				reachable = append(reachable, r)
				if coalesce == nil {
					coalesce = time.NewTimer(25 * time.Millisecond)
					coalesceCh = coalesce.C
				}
			}
		}
	}
done:
	if len(reachable) == 0 {
		return ordered
	}
	slices.SortFunc(reachable, func(a, b probeResult) int {
		if a.sameSubnet != b.sameSubnet {
			if a.sameSubnet {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.latency, b.latency)
	})
	out := make([]string, 0, len(ordered))
	seen := make(map[string]struct{}, len(ordered))
	for _, r := range reachable {
		out = append(out, r.ip)
		seen[r.ip] = struct{}{}
	}
	for _, ip := range ordered {
		if _, ok := seen[ip]; !ok {
			out = append(out, ip)
		}
	}
	return out
}

func (remote *app) runLANPairFlow(
	ctx context.Context,
	rt *lanRuntime,
	pairSeq int,
	dev lanDevice,
	hostName string,
	ips []string,
	port int,
	platform, deviceName string,
	timestamp int64,
	transport http.RoundTripper,
	resolveKey func() (ed25519.PrivateKey, error),
	pollInterval, maxWait time.Duration,
) {
	var (
		key ed25519.PrivateKey
		err error
	)
	if resolveKey != nil {
		key, err = resolveKey()
	} else {
		key, err = identity()
	}
	if err != nil {
		remote.finishLANPairUI(rt, pairSeq, func() {
			remote.clearLANPairState()
			remote.status = err.Error()
			remote.refresh()
		})
		return
	}

	pub := key.Public().(ed25519.PublicKey)
	deviceID := hex.EncodeToString(pub[:16])
	msg := fmt.Sprintf("mypeless-pair-req\n%s\n%d", deviceID, timestamp)
	payload := lanPairRequestPayload{
		DeviceID:   deviceID,
		DeviceName: deviceName,
		PublicKey:  base64.StdEncoding.EncodeToString(pub),
		Platform:   platform,
		Timestamp:  timestamp,
		Signature:  base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(msg))),
	}

	var (
		activeIP   string
		statusCode int
		pairResp   lanPairRequestResponse
		gotHTTP    bool
	)
	networks, _ := net.InterfaceAddrs()
	orderedIPs := prioritizeLANPairIPs(ctx, ips, port, networks, transport == nil)
	for _, ip := range orderedIPs {
		if ctx.Err() != nil {
			return
		}
		reqCtx, reqCancel := context.WithTimeout(ctx, lanPairRequestTimeout)
		code, resp, reqErr := sendLANPairRequest(reqCtx, ip, port, payload, transport)
		reqCancel()
		if reqErr != nil {
			continue
		}
		activeIP = ip
		statusCode = code
		pairResp = resp
		gotHTTP = true
		break
	}
	if ctx.Err() != nil {
		return
	}
	if !gotHTTP {
		remote.finishLANPairUI(rt, pairSeq, func() {
			remote.clearLANPairState()
			remote.status = "无法连接到「" + hostName + "」，请确认在同一局域网或改用扫码"
			remote.refresh()
		})
		return
	}

	switch {
	case statusCode == http.StatusNotFound:
		remote.finishLANPairUI(rt, pairSeq, func() {
			remote.stopLANDiscovery()
			remote.lan.guideHost = hostName
			remote.status = ""
			remote.refresh()
		})
		return
	case statusCode == http.StatusForbidden || pairResp.Status == "blocked":
		remote.finishLANPairUI(rt, pairSeq, func() {
			remote.clearLANPairState()
			remote.status = "该电脑已阻止此设备，请在电脑端设备管理中解除"
			remote.refresh()
		})
		return
	case statusCode == http.StatusServiceUnavailable || pairResp.Status == "unavailable":
		remote.finishLANPairUI(rt, pairSeq, func() {
			remote.clearLANPairState()
			remote.status = "电脑端暂未就绪，请打开电脑端 Mypeless 后重试"
			remote.refresh()
		})
		return
	case statusCode != http.StatusOK || pairResp.Status != "pending" || pairResp.RequestID == "" || pairResp.RequestSecret == "":
		remote.finishLANPairUI(rt, pairSeq, func() {
			remote.clearLANPairState()
			remote.status = "发起连接请求失败，请重试或改用扫码"
			remote.refresh()
		})
		return
	}

	remote.finishLANPairUI(rt, pairSeq, func() {
		remote.lan.pendingRequestID = pairResp.RequestID
		remote.refresh()
	})

	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	statusPayload := lanPairStatusPayload{
		RequestID:     pairResp.RequestID,
		RequestSecret: pairResp.RequestSecret,
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			remote.finishLANPairUI(rt, pairSeq, func() {
				remote.clearLANPairState()
				remote.status = "连接请求已超时，请重试或改用扫码"
				remote.refresh()
			})
			return
		case <-ticker.C:
			pollCtx, pollCancel := context.WithTimeout(ctx, lanPairRequestTimeout)
			code, st, pollErr := sendLANPairStatus(pollCtx, activeIP, port, statusPayload, transport)
			pollCancel()
			if ctx.Err() != nil {
				return
			}
			if pollErr != nil {
				continue
			}
			switch {
			case code == http.StatusNotFound || st.Status == "expired":
				remote.finishLANPairUI(rt, pairSeq, func() {
					remote.clearLANPairState()
					remote.status = "连接请求已超时，请重试或改用扫码"
					remote.refresh()
				})
				return
			case code == http.StatusForbidden || st.Status == "denied":
				remote.finishLANPairUI(rt, pairSeq, func() {
					remote.clearLANPairState()
					remote.status = "连接请求验证失败，请重试或改用扫码"
					remote.refresh()
				})
				return
			case code == http.StatusOK && st.Status == "rejected":
				remote.finishLANPairUI(rt, pairSeq, func() {
					remote.clearLANPairState()
					remote.status = "电脑端已拒绝连接请求"
					remote.refresh()
				})
				return
			case code == http.StatusOK && st.Status == "approved":
				remote.finishLANPairUI(rt, pairSeq, func() {
					remote.applyApprovedLANPairing(dev, activeIP, port, st)
				})
				return
			case code == http.StatusOK && st.Status == "pending":
				continue
			}
		}
	}
}

func (remote *app) applyApprovedLANPairing(dev lanDevice, activeIP string, fallbackPort int, st lanPairStatusResponse) {
	room, err := parsePairing(st.Invite)
	if err != nil {
		remote.clearLANPairState()
		remote.status = "配对信息无效，请重试或改用扫码"
		remote.refresh()
		return
	}
	lanIPs := mergeLocalIPs("", st.LANIPs, nil)
	if len(lanIPs) == 0 {
		lanIPs = mergeLocalIPs("", room.lanIPs, nil)
	}
	if len(lanIPs) == 0 {
		lanIPs = mergeLocalIPs(activeIP, dev.IPs, nil)
	}
	port := st.Port
	if port < 1 || port > 65535 {
		if room.lanPort >= 1 && room.lanPort <= 65535 {
			port = room.lanPort
		} else {
			port = computePort(fallbackPort)
		}
	}
	hostName := strings.TrimSpace(st.HostName)
	if hostName == "" {
		hostName = lanDisplayName(dev)
	}
	hostOS := normalizeHostOS(st.OS, hostName)
	if hostOS == "" {
		hostOS = normalizeHostOS(dev.OS, hostName)
	}
	canonical := room.canonicalLink()
	if remote.hostsMeta == nil {
		remote.hostsMeta = make(map[string]recentHost)
	}
	meta := remote.hostsMeta[canonical]
	meta.HostName = hostName
	if hostOS != "" {
		meta.OS = hostOS
	}
	if len(lanIPs) > 0 {
		meta.ConnectedIP = lanIPs[0]
		meta.LocalIPs = mergeLocalIPs(lanIPs[0], lanIPs, meta.LocalIPs)
	}
	meta.ComputePort = computePort(port)
	remote.hostsMeta[canonical] = meta
	remote.syncIME()

	if remote.lan.persistMeta != nil {
		remote.lan.persistMeta(remote.hostsMeta)
	} else if remote.window != nil {
		data, _ := json.Marshal(remote.hostsMeta)
		go mygo.Secrets.Set("mobile-recent-meta", data)
	}

	remote.stopLANDiscovery()
	remote.openPairingWithDirect(canonical, directTarget{
		IPs:  lanIPs,
		Port: computePort(port),
	})
}

func (remote *app) selectLANDevice(dev lanDevice) {
	link := remote.lan.pairedLinks[dev.ID]
	if link != "" {
		hint := directTarget{
			IPs:  mergeLocalIPs(dev.IP, dev.IPs, nil),
			Port: computePort(dev.Port),
		}
		remote.openPairingWithDirect(link, hint)
		return
	}
	remote.requestLANPairing(dev)
}

func (remote *app) openLANDiscoveryFromMenu() {
	remote.hostMenuOpen = false
	if remote.connected || remote.connecting {
		remote.disconnect()
	}
	remote.manualPair = false
	remote.startLANDiscovery()
}
