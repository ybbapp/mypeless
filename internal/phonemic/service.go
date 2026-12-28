// Package phonemic receives peer-to-peer PCM from the Mypeless phone mic page.
package phonemic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	qrcode "github.com/skip2/go-qrcode"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	DeviceID       = domain.PhoneMicDeviceID
	signalProtocol = "mypeless-lan-v1"
	sampleRate     = 16000
)

var (
	errDisconnected = errors.New("phone microphone is disconnected")
	errControl      = errors.New("phone microphone control is unavailable")
)

// Option configures a Service before pairing starts.
type Option func(*Service)

// WithBaseURL overrides MYPELESS_STREAM_URL and the default pairing site.
func WithBaseURL(base string) Option {
	return func(s *Service) { s.base = base }
}

func WithMachineID(fn func() (string, error)) Option {
	return func(s *Service) { s.machineID = fn }
}

type Service struct {
	ime                  *imeProvider
	imeDecoder           imeDecoderCache
	base                 string
	dropDir              string
	machineID            func() (string, error)
	secrets              domain.SecretStore
	access               deviceStore
	compute              ComputeBackend
	computeProxy         computeProxyManager
	keepaliveInterval    time.Duration
	controlHandoverDelay time.Duration
	hostInfo             func() (string, []string)
	advertiseBonjour     func(hostName string, port int) func()
	browseBonjour        func(ctx context.Context, onEvent func(bonjourBrowseEvent))
	now                  func() time.Time

	lifecycle          sync.Mutex // serializes room replacement and shutdown
	closed             bool
	closing            chan struct{}
	tcpMuxMu           sync.Mutex
	tcpListener        net.Listener
	tcpMux             ice.TCPMux
	mu                 sync.Mutex // protects the room, snapshot, subscribers and audio
	room               *pairing
	discovery          discoveryState
	pair               pairRequestState
	state              domain.PhoneMicState
	changes            map[chan struct{}]struct{}
	devices            map[chan struct{}]struct{}
	monitors           map[chan float32]struct{}
	recording          *recording
	lastPCM            time.Time
	publishedPackets   uint64
	captionMu          sync.Mutex
	caption            CaptionUpdate
	remote             remoteSession
	appVersion         string
	protocolVersion    int
	updateReadyVersion string
	minMobileVersion   string
	screenWidth        int
	screenHeight       int
	onSwitchHost       func(ctx context.Context, hostID, reason string) error
	onIncomingImage    func(ctx context.Context, path, mime string) (attached bool, err error)
	clusterSnapshot    func() *domain.ClusterStateSnapshot
}

type pairing struct {
	computePort    int
	qrPayload      string
	ctx            context.Context
	cancel         context.CancelFunc
	done           chan struct{}
	peers          map[string]*peer
	controller     *peer
	pendingControl *controlRequest
	controlDirty   bool
	replayOnGrant  bool
	retry          chan struct{}
	kicks          chan *peer
}

// NewService creates an idle phone microphone receiver.
func NewService(opts ...Option) *Service {
	s := &Service{
		base:                 buildinfo.DefaultStreamURL(),
		machineID:            readMachineID,
		keepaliveInterval:    25 * time.Second,
		controlHandoverDelay: 3 * time.Second,
		hostInfo:             localHostInfo,
		advertiseBonjour:     registerBonjour,
		browseBonjour:        browseBonjour,
		now:                  time.Now,
		closing:              make(chan struct{}),
		changes:              make(map[chan struct{}]struct{}),
		devices:              make(map[chan struct{}]struct{}),
		monitors:             make(map[chan float32]struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	s.state.HostName, s.state.LocalIPs = s.hostInfo()
	return s
}

func roomFor(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:16])
}

func pairingURLs(base, token string) (invite, signal string, err error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme == "http" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") {
		return "", "", errors.New("invalid phone microphone service URL")
	}
	if _, err := hex.DecodeString(token); len(token) != 32 || err != nil || token != strings.ToLower(token) {
		return "", "", errors.New("invalid phone microphone pairing code")
	}
	invite = u.JoinPath("m").String() + "#" + token
	ws := u.JoinPath("api", "room", roomFor(token), "ws")
	ws.Scheme = "wss"
	if u.Scheme == "http" {
		ws.Scheme = "ws"
	}
	ws.RawQuery = "role=receiver"
	return invite, ws.String(), nil
}

// qrInviteURL embeds up to two primary physical LAN IPv4 addresses and the
// local compute port into the URL fragment (#id=<code>&lan=<ip1>[,<ip2>]&p=<port>)
// so mobile clients can dial LAN direct immediately without leaking LAN topology
// to any remote server. The canonical s.state.Invite remains unchanged.
func qrInviteURL(invite string, localIPs []string, computePort int) string {
	if invite == "" || computePort <= 0 || computePort > 65535 {
		return invite
	}
	base, fragment, ok := strings.Cut(invite, "#")
	if !ok {
		return invite
	}
	code := strings.TrimPrefix(strings.TrimSpace(fragment), "id=")
	if code == "" || strings.ContainsAny(code, "&=# \t\r\n") {
		return invite
	}
	selected := make([]string, 0, 2)
	seen := make(map[netip.Addr]struct{}, 2)
	for _, raw := range localIPs {
		ip, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		if !ip.Is4() || ip.IsLoopback() || isFakeOrBenchmarkIP(ip) || isCGNATIP(ip) || !(ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			continue
		}
		if _, dup := seen[ip]; dup {
			continue
		}
		seen[ip] = struct{}{}
		selected = append(selected, ip.String())
		if len(selected) == 2 {
			break
		}
	}
	if len(selected) == 0 {
		return invite
	}
	return base + "#id=" + code + "&lan=" + strings.Join(selected, ",") + "&p=" + strconv.Itoa(computePort)
}

func (s *Service) refreshQRLocked() bool {
	if s.room == nil || s.state.Invite == "" {
		return false
	}
	payload := qrInviteURL(s.state.Invite, s.state.LocalIPs, s.room.computePort)
	if payload == s.room.qrPayload && len(s.state.QR) > 0 {
		return false
	}
	qr, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		return false
	}
	s.room.qrPayload = payload
	s.state.QR = qr.Bitmap()
	return true
}

// Connect starts signaling using a machine-derived or explicitly supplied code.
func (s *Service) Connect(deviceID string) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed {
		return context.Canceled
	}
	if s.access.loadErr != nil {
		// Retry from a fresh store so a partially parsed file never supplies approvals.
		var next deviceStore
		next.load(s.access.path)
		if next.loadErr != nil {
			return s.connectionError("phoneMic.deviceError", next.loadErr)
		}
		s.mu.Lock()
		s.access = next
		s.mu.Unlock()
	}
	if deviceID == "" {
		var err error
		deviceID, err = s.machineToken()
		if err != nil {
			return s.connectionError("phoneMic.secretError", err)
		}
	}
	return s.connect(deviceID)
}

func (s *Service) connectionError(key string, err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.ErrorKey = key
	s.notifyLocked()
	return err
}

func (s *Service) connect(deviceID string) error {
	s.mu.Lock()
	current := s.room
	active := current != nil && current.ctx.Err() == nil && s.state.DeviceID == deviceID
	if active && (s.state.ErrorKey == "phoneMic.secretError" || s.state.ErrorKey == "phoneMic.deviceError") {
		s.state.ErrorKey = ""
		s.notifyLocked()
	}
	if active && s.state.Opening {
		select {
		case current.retry <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	if active {
		s.refreshInterfaces(current)
		return nil
	}
	invite, signal, err := pairingURLs(s.base, deviceID)
	if err != nil {
		return err
	}
	qr, err := qrcode.New(invite, qrcode.Medium)
	if err != nil {
		return errors.New("could not create phone microphone QR code")
	}
	s.disconnect()
	ctx, cancel := context.WithCancel(context.Background())
	room := &pairing{qrPayload: invite, retry: make(chan struct{}, 1), ctx: ctx, cancel: cancel, done: make(chan struct{}), peers: make(map[string]*peer), kicks: make(chan *peer, 256)}
	s.mu.Lock()
	s.room = room
	s.state.Opening = true
	s.state.DeviceID = deviceID
	s.state.Invite = invite
	s.state.QR = qr.Bitmap()
	s.notifyLocked()
	s.mu.Unlock()
	go s.run(room, signal, deviceID)
	return nil
}

func (s *Service) Disconnect() {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.disconnect()
}

func (s *Service) Close() {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.closing)
	s.SetDiscoveryActive(false)
	s.disconnect()
	s.closeTCPMux()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, watchers := range []map[chan struct{}]struct{}{s.changes, s.devices} {
		for ch := range watchers {
			delete(watchers, ch)
			close(ch)
		}
	}
}

func (s *Service) ensureTCPMux() ice.TCPMux {
	s.tcpMuxMu.Lock()
	defer s.tcpMuxMu.Unlock()
	if s.tcpMux != nil {
		return s.tcpMux
	}
	ln, err := net.Listen("tcp4", ":0")
	if err != nil {
		return nil
	}
	s.tcpListener = ln
	s.tcpMux = webrtc.NewICETCPMux(nil, ln, 8)
	return s.tcpMux
}

func (s *Service) closeTCPMux() {
	s.tcpMuxMu.Lock()
	mux := s.tcpMux
	ln := s.tcpListener
	s.tcpMux = nil
	s.tcpListener = nil
	s.tcpMuxMu.Unlock()
	if mux != nil {
		_ = mux.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

func (s *Service) disconnect() {
	hostName, localIPs := s.hostInfo()
	s.mu.Lock()
	room := s.room
	s.room = nil
	s.pair.requests = nil
	s.setConnectedLocked(false)
	s.state = domain.PhoneMicState{HostName: hostName, LocalIPs: localIPs, RemoteEnabled: s.state.RemoteEnabled}
	s.notifyLocked()
	s.mu.Unlock()
	if room != nil {
		room.cancel()
		s.syncRemote()
		<-room.done
	}
}

// A connected controller may be muted or have stopped sending audio.
func (s *Service) micState() (domain.PhoneMicState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, s.state.Connected && s.state.ControllerDeviceID != "" && !s.state.Muted && time.Since(s.lastPCM) < time.Second
}

// Snapshot returns the current state. The QR matrix is shared and read-only.
func (s *Service) Snapshot() domain.PhoneMicState {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.state
	state.LocalIPs = slices.Clone(state.LocalIPs)
	return state
}

// Watch signals that Snapshot has changed. Slow subscribers may skip updates.
func (s *Service) Watch(ctx context.Context) <-chan struct{} {
	return s.watch(ctx, s.changes)
}

// WatchDevices signals only when the phone mic is added or removed.
func (s *Service) WatchDevices(ctx context.Context) <-chan struct{} {
	return s.watch(ctx, s.devices)
}

func (s *Service) watch(ctx context.Context, watchers map[chan struct{}]struct{}) <-chan struct{} {
	ch := make(chan struct{}, 1)
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed || ctx.Err() != nil {
		close(ch)
		return ch
	}
	s.mu.Lock()
	watchers[ch] = struct{}{}
	s.mu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
		case <-s.closing:
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := watchers[ch]; ok {
			delete(watchers, ch)
			close(ch)
		}
	}()
	return ch
}

func sendLatest[T any](ch chan T, value T) {
	select {
	case ch <- value:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	// All publishers hold the same lock, so there is room now.
	ch <- value
}

func (s *Service) notifyLocked() {
	for ch := range s.changes {
		sendLatest(ch, struct{}{})
	}
}

func (s *Service) setConnectedLocked(connected bool) {
	if s.state.Connected == connected {
		return
	}
	s.state.Connected = connected
	if connected {
		s.state.Rate = sampleRate
	} else {
		if s.recording != nil {
			s.recording.disconnect()
		}
		s.closeMonitorsLocked()
		s.state.Level = 0
		s.state.Rate = 0
	}
	for ch := range s.devices {
		sendLatest(ch, struct{}{})
	}
}
