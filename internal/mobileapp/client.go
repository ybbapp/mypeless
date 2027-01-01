package mobileapp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/egoist/mygo"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/twcc"
	piontransport "github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
)

const protocol = "mypeless-lan-v1"

var defaultBaseURL = "https://mypeless.ybbapp.com"

func pairingBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(defaultBaseURL), "/")
	if base == "" {
		return "https://mypeless.ybbapp.com"
	}
	if !strings.Contains(base, "://") {
		return "https://" + base
	}
	return base
}

type pairing struct {
	origin, code string
	lanIPs       []string
	lanPort      int
}

func (room pairing) sameRoom(other pairing) bool {
	return room.origin == other.origin && room.code == other.code
}

func (room pairing) canonicalLink() string {
	if room.origin == "" || room.code == "" {
		return ""
	}
	return room.origin + "/m#" + room.code
}

func parsePairing(raw string) (pairing, error) {
	raw = strings.TrimSpace(raw)
	base := pairingBaseURL()
	for _, prefix := range []string{"mypeless-remote://pair#", "mypeless-remote-beta://pair#"} {
		if strings.HasPrefix(raw, prefix) {
			raw = base + "/m#" + strings.TrimPrefix(raw, prefix)
			break
		}
	}
	if !strings.Contains(raw, "#") {
		raw = base + "/m#" + raw
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil ||
		(parsed.Path != "/m" && parsed.Path != "/mic") || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return pairing{}, errors.New("无效的配对链接")
	}
	frag := strings.TrimSpace(parsed.Fragment)
	var codeStr string
	var params url.Values
	if !strings.ContainsAny(frag, "&=") {
		codeStr = frag
	} else {
		first, rest, hasRest := strings.Cut(frag, "&")
		if !strings.Contains(first, "=") {
			codeStr = strings.TrimSpace(first)
			if hasRest {
				params, _ = url.ParseQuery(rest)
			}
		} else {
			params, _ = url.ParseQuery(frag)
			codeStr = strings.TrimSpace(params.Get("id"))
		}
	}
	code, err := hex.DecodeString(codeStr)
	if err != nil || len(code) != 16 {
		return pairing{}, errors.New("请输入 32 位房间码或完整链接")
	}
	var lanIPs []string
	var lanPort int
	if params != nil {
		if rawLAN := strings.TrimSpace(params.Get("lan")); rawLAN != "" {
			seen := make(map[string]struct{}, 4)
			for _, part := range strings.Split(rawLAN, ",") {
				ip := net.ParseIP(strings.TrimSpace(part))
				if !isUsableLANIP(ip) {
					continue
				}
				canon := ip.To4().String()
				if _, dup := seen[canon]; dup {
					continue
				}
				seen[canon] = struct{}{}
				lanIPs = append(lanIPs, canon)
				if len(lanIPs) >= 4 {
					break
				}
			}
		}
		if rawPort := strings.TrimSpace(params.Get("p")); rawPort != "" {
			if p, err := strconv.Atoi(rawPort); err == nil && p >= 1 && p <= 65535 {
				lanPort = p
			}
		}
	}
	return pairing{
		origin:  parsed.Scheme + "://" + parsed.Host,
		code:    hex.EncodeToString(code),
		lanIPs:  lanIPs,
		lanPort: lanPort,
	}, nil
}

func (room pairing) endpoint() string {
	digest := sha256.Sum256([]byte(room.code))
	return "ws" + strings.TrimPrefix(room.origin, "http") + "/api/room/" + hex.EncodeToString(digest[:16]) + "/ws?role=sender"
}

type command struct {
	Zoom      float64 `json:"zoom,omitempty"`
	Follow    *bool   `json:"follow,omitempty"`
	CursorSep     *bool `json:"cursorSep,omitempty"`
	MaxEdge       int   `json:"maxEdge,omitempty"`
	ManualQuality *bool `json:"manualQuality,omitempty"`
	DisplayID     uint32 `json:"displayId,omitempty"`
	*screenStats
	Muted          *bool    `json:"muted,omitempty"`
	Type           string   `json:"type"`
	Button         string   `json:"button,omitempty"`
	Count          int      `json:"count,omitempty"`
	Key            string   `json:"key,omitempty"`
	Modifiers      []string `json:"modifiers,omitempty"`
	Mode           string   `json:"mode,omitempty"`
	Lease          bool     `json:"lease,omitempty"`
	Text           string   `json:"text,omitempty"`
	Action         string   `json:"action,omitempty"`
	Transport      string   `json:"transport,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	SelStart       int      `json:"selStart,omitempty"`
	SelEnd         int      `json:"selEnd,omitempty"`
	BaseRev        uint64   `json:"baseRev,omitempty"`
	OriginName     string   `json:"originName,omitempty"`
	OriginPlatform string   `json:"originPlatform,omitempty"`
	Manual         bool     `json:"manual,omitempty"`
	PID            int      `json:"pid,omitempty"`
	BundleID       string   `json:"bundleId,omitempty"`
	HostID         string   `json:"hostId,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	ID             uint32   `json:"id,omitempty"`
	Seq            uint32   `json:"seq,omitempty"`
	Delta          int      `json:"delta,omitempty"`
	X              *float64 `json:"x,omitempty"`
	Y              *float64 `json:"y,omitempty"`
	W              *float64 `json:"w,omitempty"`
	H              *float64 `json:"h,omitempty"`
	DX, DY         float64  `json:"-"`
}

func (msg command) encode() (string, []byte) {
	if msg.Type == "m" || msg.Type == "s" {
		data, _ := json.Marshal(struct {
			Type string  `json:"t"`
			DX   float64 `json:"dx"`
			DY   float64 `json:"dy"`
		}{msg.Type, msg.DX, msg.DY})
		return "input", data
	}
	if msg.Type == "modifiers" {
		mods := msg.Modifiers
		if mods == nil {
			mods = []string{}
		}
		mode := msg.Mode
		lease := msg.Lease
		if len(mods) == 0 {
			mode = ""
			lease = false
		}
		data, _ := json.Marshal(struct {
			Type      string   `json:"type"`
			Modifiers []string `json:"modifiers"`
			Mode      string   `json:"mode,omitempty"`
			Lease     bool     `json:"lease,omitempty"`
		}{msg.Type, mods, mode, lease})
		return "control", data
	}
	if msg.Type == "input-mirror-edit" {
		data, _ := json.Marshal(struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			SelStart int    `json:"selStart"`
			SelEnd   int    `json:"selEnd"`
			BaseRev  uint64 `json:"baseRev,omitempty"`
		}{msg.Type, msg.Text, msg.SelStart, msg.SelEnd, msg.BaseRev})
		return "control", data
	}
	data, _ := json.Marshal(msg)
	return "control", data
}

type application struct {
	PID            int
	BundleID, Name string
	Active         bool
}
type connectedDevice struct {
	DeviceID, DeviceName      string
	IsController, IsRequester bool
}
type controlRequest struct {
	DeviceID, DeviceName string
	RemainingMS, TotalMS int
}
type event struct {
	Caps []string
	pack packJob
	screenState
	IsController, IsRequester, Muted, CanSkipPolish, AutoPolish, OK bool
	AttachedVisual                                                  bool `json:"attachedVisual,omitempty"`
	ControllerDeviceID, ControllerName, Code, ID, Error             string
	ConnectedCount                                                  int
	Devices                                                         []connectedDevice
	PendingRequest                                                  *controlRequest
	RejectedAction                                                  string
	Phase, Mode, PartialText, PolishedText                          string
	AIModel, AIProvider, STTModel                                   string
	PreparedChunks                                                  int                      `json:"preparedChunks,omitempty"`
	PreparedChunkPulse                                              int                      `json:"preparedChunkPulse,omitempty"`
	Telemetry                                                       *domain.CaptionTelemetry `json:"telemetry,omitempty"`
	Type, HostName, HostOS, ConnectedIP                             string
	ComputePort                                                     int `json:"computePort,omitempty"`
	LocalIPs                                                        []string
	ScreenWidth, ScreenHeight                                       float64
	ProtocolVersion                                                 json.Number
	AppVersion, UpdateReadyVersion                                  string
	Enabled                                                         bool
	Accessibility                                                   bool
	AppSwitcher                                                     bool
	ThreeFingerDrag                                                 *bool  `json:"threeFingerDrag,omitempty"`
	DoubleTapDrag                                                   *bool  `json:"doubleTapDrag,omitempty"`
	SwitchID                                                        uint32 `json:"-"`
	SwitchState                                                     string `json:"-"`
	ActiveHostID, FromHostID, ToHostID, Edge, Reason                string
	Hosts                                                           []host
	Items                                                           []application
	Modifiers                                                       []string                    `json:"modifiers,omitempty"`
	VolumeLevel                                                     *float64                    `json:"level,omitempty"`
	TouchBar                                                        *domain.TouchBarState       `json:"-"`
	InputMirror                                                     *domain.InputMirrorSnapshot `json:"-"`
	ClipboardSync                                                   *clipboardSyncEvent         `json:"-"`
	ClipboardHistory                                                *clipboardHistoryEvent      `json:"-"`
	Cursor                                                          *domain.ScreenCursorState   `json:"-"`
}

type clipboardSyncEvent struct {
	Mode      domain.ClipboardSyncMode `json:"mode,omitempty"`
	AutoWrite bool                     `json:"autoWrite,omitempty"`
	domain.ClipboardSyncItem
}

type clipboardHistoryEvent struct {
	Mode  domain.ClipboardSyncMode   `json:"mode,omitempty"`
	Items []domain.ClipboardSyncItem `json:"items"`
}

func (e *event) UnmarshalJSON(data []byte) error {
	var peek struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &peek); err != nil {
		return err
	}
	switch peek.Type {
	case "screen-cursor":
		var msg struct {
			Type string `json:"type"`
			domain.ScreenCursorState
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			return err
		}
		cur := msg.ScreenCursorState
		*e = event{
			Type:   "screen-cursor",
			Cursor: &cur,
		}
		return nil
	case "app-switch-state":
		var msg struct {
			Type   string `json:"type"`
			ID     uint32 `json:"id"`
			State  string `json:"state"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			return err
		}
		*e = event{
			Type:        msg.Type,
			SwitchID:    msg.ID,
			SwitchState: msg.State,
			Reason:      msg.Reason,
		}
		return nil
	case "touchbar-state":
		var state domain.TouchBarState
		if err := json.Unmarshal(data, &state); err != nil {
			return err
		}
		*e = event{
			Type:     peek.Type,
			TouchBar: &state,
		}
		return nil
	case "input-mirror-state":
		var snap domain.InputMirrorSnapshot
		if err := json.Unmarshal(data, &snap); err != nil {
			return err
		}
		*e = event{
			Type:        peek.Type,
			InputMirror: &snap,
		}
		return nil
	case "clipboard-sync":
		var msg clipboardSyncEvent
		if err := json.Unmarshal(data, &msg); err != nil {
			return err
		}
		*e = event{
			Type:          peek.Type,
			ClipboardSync: &msg,
		}
		return nil
	case "clipboard-history":
		var msg clipboardHistoryEvent
		if err := json.Unmarshal(data, &msg); err != nil {
			return err
		}
		*e = event{
			Type:             peek.Type,
			ClipboardHistory: &msg,
		}
		return nil
	}
	type plainEvent event
	var out plainEvent
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	*e = event(out)
	return nil
}

type signal struct {
	Type       string                   `json:"type"`
	SDP        string                   `json:"sdp,omitempty"`
	Challenge  string                   `json:"challenge,omitempty"`
	DeviceID   string                   `json:"deviceId,omitempty"`
	DeviceName string                   `json:"deviceName,omitempty"`
	PublicKey  string                   `json:"publicKey,omitempty"`
	Signature  string                   `json:"signature,omitempty"`
	Action     string                   `json:"action,omitempty"`
	Candidate  *webrtc.ICECandidateInit `json:"candidate,omitempty"`
}

var (
	identityMu     sync.Mutex
	cachedIdentity ed25519.PrivateKey
)

func identity() (ed25519.PrivateKey, error) {
	identityMu.Lock()
	defer identityMu.Unlock()
	if len(cachedIdentity) == ed25519.PrivateKeySize {
		return cachedIdentity, nil
	}
	const name = "mobile-device-seed"
	seed, err := mygo.Secrets.Get(name)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		seed = make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		err = mygo.Secrets.Set(name, seed)
	}
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("无法读取设备密钥")
	}
	cachedIdentity = ed25519.NewKeyFromSeed(seed)
	return cachedIdentity, nil
}

func signedOffer(key ed25519.PrivateKey, challenge, sdp, deviceName string) signal {
	public := key.Public().(ed25519.PublicKey)
	msg := signal{Type: "offer", SDP: sdp, DeviceID: hex.EncodeToString(public[:16]), DeviceName: sanitizeDeviceName(deviceName), PublicKey: base64.StdEncoding.EncodeToString(public)}
	if msg.DeviceName == "" {
		msg.DeviceName = "Mypeless " + runtime.GOOS
	}
	payload := strings.Join([]string{protocol, challenge, msg.DeviceID, msg.DeviceName, sdp}, "\n")
	msg.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(payload)))
	return msg
}

type icePairInfo struct {
	Available       bool
	LocalIP         string
	LocalPort       uint16
	LocalType       string
	RemoteIP        string
	RemotePort      uint16
	RemoteType      string
	Protocol        string
	Tailscale       bool
	SignalingDirect bool
	RTTMs           int
}

type client struct {
	pc                          *webrtc.PeerConnection
	signalingDirect             atomic.Bool
	lastScreenDiag              atomic.Pointer[screenDiagState]
	diagDoneMu                  sync.Mutex
	diagDone                    map[string]chan []byte
	pack                        *packLink
	proxy                       computeProxyClient
	sendRawControl              func(string) error
	video                       atomic.Pointer[screenFeed]
	control, input, audio, file *webrtc.DataChannel
}

func (peer *client) registerDiagDone(id string, ch chan []byte) {
	if peer == nil || id == "" || ch == nil {
		return
	}
	peer.diagDoneMu.Lock()
	if peer.diagDone == nil {
		peer.diagDone = make(map[string]chan []byte)
	}
	peer.diagDone[id] = ch
	peer.diagDoneMu.Unlock()
}

func (peer *client) unregisterDiagDone(id string) {
	if peer == nil || id == "" {
		return
	}
	peer.diagDoneMu.Lock()
	delete(peer.diagDone, id)
	peer.diagDoneMu.Unlock()
}

func (peer *client) handleDiagDone(raw []byte) {
	if peer == nil || len(raw) == 0 {
		return
	}
	var peek struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &peek) != nil || peek.ID == "" {
		return
	}
	peer.diagDoneMu.Lock()
	ch := peer.diagDone[peek.ID]
	peer.diagDoneMu.Unlock()
	if ch == nil {
		return
	}
	cp := append([]byte(nil), raw...)
	select {
	case ch <- cp:
	default:
	}
}

func (peer *client) iceCandidatePairInfo() icePairInfo {
	if peer == nil {
		return icePairInfo{}
	}
	info := icePairInfo{SignalingDirect: peer.signalingDirect.Load()}
	var iceTransport *webrtc.ICETransport
	if peer.pc != nil && peer.pc.SCTP() != nil && peer.pc.SCTP().Transport() != nil {
		iceTransport = peer.pc.SCTP().Transport().ICETransport()
	} else if peer.control != nil && peer.control.Transport() != nil && peer.control.Transport().Transport() != nil {
		iceTransport = peer.control.Transport().Transport().ICETransport()
	}
	if iceTransport == nil {
		return info
	}
	pair, err := iceTransport.GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil {
		return info
	}
	info.Available = true
	info.LocalIP = pair.Local.Address
	info.LocalPort = pair.Local.Port
	info.LocalType = pair.Local.Typ.String()
	info.RemoteIP = pair.Remote.Address
	info.RemotePort = pair.Remote.Port
	info.RemoteType = pair.Remote.Typ.String()
	info.Protocol = strings.ToUpper(pair.Local.Protocol.String())
	if lip := net.ParseIP(info.LocalIP); lip != nil && isCGNATIP(lip) {
		info.Tailscale = true
	}
	if rip := net.ParseIP(info.RemoteIP); rip != nil && isCGNATIP(rip) {
		info.Tailscale = true
	}
	if stats, ok := iceTransport.GetSelectedCandidatePairStats(); ok && stats.CurrentRoundTripTime > 0 {
		info.RTTMs = int(stats.CurrentRoundTripTime*1000 + 0.5)
	}
	return info
}

var errPending = errors.New("请在电脑端批准此设备，然后重新连接")
var errDenied = errors.New("电脑端已拒绝或结束连接")

func (peer *client) send(msg command) bool {
	channel, data := msg.encode()
	destination := peer.control
	if channel == "input" {
		destination = peer.input
	}
	return destination != nil && destination.ReadyState() == webrtc.DataChannelStateOpen && destination.SendText(string(data)) == nil
}

func (peer *client) pcm(data []byte) {
	for len(data) > 0 {
		if peer.audio.BufferedAmount() >= 16384 {
			return
		}
		chunk := min(640, len(data))
		_ = peer.audio.Send(data[:chunk])
		data = data[chunk:]
	}
}

func isFakeOrBenchmarkIP(address net.IP) bool {
	if ip4 := address.To4(); ip4 != nil {
		return ip4[0] == 198 && (ip4[1]&0xfe) == 18
	}
	return false
}

func isCGNATIP(address net.IP) bool {
	if ip4 := address.To4(); ip4 != nil {
		return ip4[0] == 100 && (ip4[1]&0xc0) == 64
	}
	return false
}

func isNonLANIP(address net.IP) bool {
	return isFakeOrBenchmarkIP(address)
}

func isUsableLANIP(address net.IP) bool {
	if address == nil {
		return false
	}
	ip4 := address.To4()
	if ip4 == nil {
		return false
	}
	if isFakeOrBenchmarkIP(ip4) || isCGNATIP(ip4) || ip4.IsLinkLocalUnicast() || ip4.IsLoopback() {
		return false
	}
	return ip4.IsPrivate()
}

func localIP(address net.IP) bool {
	if address == nil {
		return false
	}
	if isFakeOrBenchmarkIP(address) || address.IsLinkLocalUnicast() {
		return false
	}
	return address.IsPrivate() || address.IsLoopback() || isCGNATIP(address)
}

var excludedMobileInterfacePrefixes = []string{
	// Cellular interfaces (Android / iOS)
	"rmnet", "ccmni", "pdp_ip", "wwan", "clat", "v4-rmnet", "r_rmnet",
	// Container / virtual / VPN / peer-to-peer / VLAN interfaces
	"docker", "br-", "veth", "virbr", "cni", "flannel", "kube", "podman",
	"tun", "tap", "wg", "zt",
	"bridge", "awdl", "llw", "anpi", "vlan", "feth", "vmenet", "vmnet",
	"gif", "stf", "pktap", "iptap", "xhc",
}

// isAllowedMobileLANInterface filters out cellular, container, VPN, and
// virtual interfaces while keeping standard LAN interfaces such as wlan*,
// eth*, en*, and ap*.
func isAllowedMobileLANInterface(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, prefix := range excludedMobileInterfacePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return true
}

type directTarget struct {
	IPs  []string
	Port int
}

const (
	directLANIPStagger     = 175 * time.Millisecond
	directLANStagger       = 450 * time.Millisecond
	directLANTimeout       = 1800 * time.Millisecond
	maxDirectLANCandidates = 6
	peerFailedDebounce     = 400 * time.Millisecond
	peerDisconnectedGrace  = 4500 * time.Millisecond
)

type connectionWatchdog struct {
	mu                sync.Mutex
	failedOnce        bool
	stopped           bool
	disconnectedTimer *time.Timer
	failedTimer       *time.Timer
	grace             time.Duration
	failedDelay       time.Duration
	onCancel          func()
	logFn             func(format string, args ...any)
}

func newConnectionWatchdog(grace, failedDelay time.Duration, onCancel func()) *connectionWatchdog {
	if grace <= 0 {
		grace = peerDisconnectedGrace
	}
	if failedDelay <= 0 {
		failedDelay = peerFailedDebounce
	}
	return &connectionWatchdog{
		grace:       grace,
		failedDelay: failedDelay,
		onCancel:    onCancel,
		logFn:       logConn,
	}
}

func (w *connectionWatchdog) log(format string, args ...any) {
	if w.logFn != nil {
		w.logFn(format, args...)
	}
}

func (w *connectionWatchdog) stop() {
	w.mu.Lock()
	w.stopped = true
	if w.disconnectedTimer != nil {
		w.disconnectedTimer.Stop()
		w.disconnectedTimer = nil
	}
	if w.failedTimer != nil {
		w.failedTimer.Stop()
		w.failedTimer = nil
	}
	w.mu.Unlock()
}

func (w *connectionWatchdog) triggerFailed(reason string) {
	w.mu.Lock()
	if w.stopped || w.failedOnce {
		w.mu.Unlock()
		return
	}
	w.failedOnce = true
	if w.disconnectedTimer != nil {
		w.disconnectedTimer.Stop()
		w.disconnectedTimer = nil
	}
	delay := w.failedDelay
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		w.mu.Lock()
		canceled := w.stopped
		if w.failedTimer == timer {
			w.failedTimer = nil
		}
		w.mu.Unlock()
		if !canceled && w.onCancel != nil {
			w.onCancel()
		}
	})
	w.failedTimer = timer
	w.mu.Unlock()
	w.log("triggering reconnect (%s) in %s", reason, delay)
}

func (w *connectionWatchdog) onState(state webrtc.PeerConnectionState) {
	w.log("peer state=%s", state)
	switch state {
	case webrtc.PeerConnectionStateFailed:
		w.triggerFailed("peer-failed")
	case webrtc.PeerConnectionStateDisconnected:
		w.mu.Lock()
		if w.stopped || w.failedOnce || w.disconnectedTimer != nil {
			w.mu.Unlock()
			return
		}
		grace := w.grace
		var timer *time.Timer
		timer = time.AfterFunc(grace, func() {
			w.mu.Lock()
			if w.stopped || w.failedOnce || w.disconnectedTimer != timer {
				w.mu.Unlock()
				return
			}
			w.disconnectedTimer = nil
			w.failedOnce = true
			w.mu.Unlock()
			w.log("peer disconnected grace expired (%s); canceling for reconnect", grace)
			if w.onCancel != nil {
				w.onCancel()
			}
		})
		w.disconnectedTimer = timer
		w.mu.Unlock()
		w.log("peer disconnected; starting %s grace timer", grace)
	case webrtc.PeerConnectionStateConnected:
		w.mu.Lock()
		recovered := w.disconnectedTimer != nil
		if recovered {
			w.disconnectedTimer.Stop()
			w.disconnectedTimer = nil
		}
		w.mu.Unlock()
		if recovered {
			w.log("peer recovered to connected; canceled disconnected grace timer")
		}
	}
}

type wsDialFunc func(ctx context.Context, url string, opts *websocket.DialOptions) (*websocket.Conn, error)

func defaultWSDial(ctx context.Context, rawURL string, opts *websocket.DialOptions) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(ctx, rawURL, opts)
	return conn, err
}

func directLANEndpoint(ip string, port int) string {
	return "ws://" + net.JoinHostPort(ip, strconv.Itoa(computePort(port))) + "/api/lan/ws"
}

// dialSignalingSocket tries cached LAN IPs directly using Happy-Eyeballs
// staggering (first IP immediately, subsequent IPs staggered by lanStagger)
// and falls back seamlessly to the cloud room endpoint if all LAN IPs fail
// or stall past the cloud stagger window.
func dialSignalingSocket(parent context.Context, room pairing, direct directTarget, stagger time.Duration, dial wsDialFunc) (*websocket.Conn, bool, error) {
	if stagger <= 0 {
		stagger = directLANStagger
	}
	lanStagger := min(directLANIPStagger, stagger)
	return dialSignalingSocketWithStaggers(parent, room, direct, lanStagger, stagger, dial)
}

func dialSignalingSocketWithStaggers(parent context.Context, room pairing, direct directTarget, lanStagger, cloudStagger time.Duration, dial wsDialFunc) (*websocket.Conn, bool, error) {
	if dial == nil {
		dial = defaultWSDial
	}
	cloudOpts := &websocket.DialOptions{Subprotocols: []string{protocol, room.code}}
	var lanIPs []string
	for _, raw := range direct.IPs {
		ip := net.ParseIP(strings.TrimSpace(raw))
		if ip == nil || !localIP(ip) {
			continue
		}
		canon := ip.String()
		duplicate := false
		for _, seen := range lanIPs {
			if seen == canon {
				duplicate = true
				break
			}
		}
		if !duplicate {
			lanIPs = append(lanIPs, canon)
			if len(lanIPs) >= maxDirectLANCandidates {
				break
			}
		}
	}
	if len(lanIPs) == 0 {
		logConn("dial start: cloud-only")
		ws, err := dial(parent, room.endpoint(), cloudOpts)
		if err != nil {
			logConn("dial cloud failed: %v", err)
		} else if ws != nil {
			logConn("dial won: direct=false target=cloud")
		}
		return ws, false, err
	}

	if lanStagger <= 0 {
		lanStagger = directLANIPStagger
	}
	if cloudStagger <= 0 {
		cloudStagger = directLANStagger
	}
	logConn("dial start: lan=%v port=%d lanStagger=%s cloudStagger=%s", lanIPs, computePort(direct.Port), lanStagger, cloudStagger)

	raceCtx, cancelRace := context.WithCancel(parent)
	defer cancelRace()

	type dialOutcome struct {
		ws     *websocket.Conn
		direct bool
		label  string
		err    error
	}
	results := make(chan dialOutcome, len(lanIPs)+1)
	directOpts := &websocket.DialOptions{
		Subprotocols: []string{protocol},
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + computeToken(room.code)},
		},
	}

	launchedLAN := 0
	var lanTimer *time.Timer
	var lanTimerCh <-chan time.Time
	launchNextLAN := func() {
		if launchedLAN >= len(lanIPs) {
			return
		}
		idx := launchedLAN
		ip := lanIPs[idx]
		launchedLAN++
		target := directLANEndpoint(ip, direct.Port)
		logConn("dial lan[%d]=%s", idx, ip)
		go func(endpoint, addr string) {
			dctx, dcancel := context.WithTimeout(raceCtx, directLANTimeout)
			defer dcancel()
			ws, err := dial(dctx, endpoint, directOpts)
			results <- dialOutcome{ws: ws, direct: true, label: addr, err: err}
		}(target, ip)
		if launchedLAN < len(lanIPs) {
			if lanTimer == nil {
				lanTimer = time.NewTimer(lanStagger)
			} else {
				lanTimer.Reset(lanStagger)
			}
			lanTimerCh = lanTimer.C
		} else {
			if lanTimer != nil {
				lanTimer.Stop()
			}
			lanTimerCh = nil
		}
	}
	defer func() {
		if lanTimer != nil {
			lanTimer.Stop()
		}
	}()

	cloudStarted := false
	startCloud := func() {
		if cloudStarted {
			return
		}
		cloudStarted = true
		logConn("dial cloud fallback (launched=%d/%d)", launchedLAN, len(lanIPs))
		go func() {
			ws, err := dial(raceCtx, room.endpoint(), cloudOpts)
			results <- dialOutcome{ws: ws, direct: false, label: "cloud", err: err}
		}()
	}

	cloudTimer := time.NewTimer(cloudStagger)
	defer cloudTimer.Stop()

	lanFailed := 0
	received := 0
	var lastErr error
	drainOthers := func() int {
		remaining := launchedLAN - received
		if cloudStarted {
			remaining++
		}
		if remaining > 0 {
			go func(expected int) {
				for range expected {
					res := <-results
					if res.ws != nil {
						_ = res.ws.CloseNow()
					}
				}
			}(remaining)
		}
		return remaining
	}

	launchNextLAN()

	for {
		var cloudTimerCh <-chan time.Time
		if !cloudStarted {
			cloudTimerCh = cloudTimer.C
		}
		select {
		case <-parent.Done():
			cancelRace()
			drained := drainOthers()
			logConn("dial canceled: draining=%d", drained)
			return nil, false, parent.Err()
		case <-lanTimerCh:
			launchNextLAN()
		case <-cloudTimerCh:
			startCloud()
		case res := <-results:
			received++
			if res.err == nil && res.ws != nil {
				logConn("dial won: direct=%v target=%s", res.direct, res.label)
				cancelRace()
				drainOthers()
				return res.ws, res.direct, nil
			}
			lastErr = res.err
			if res.direct {
				lanFailed++
				logConn("dial lan failed: %s err=%v (%d/%d)", res.label, res.err, lanFailed, len(lanIPs))
				if lanFailed == len(lanIPs) {
					cloudTimer.Stop()
					startCloud()
				} else if launchedLAN < len(lanIPs) {
					// Launch the next candidate immediately when a dial fails fast.
					launchNextLAN()
				}
			} else {
				logConn("dial cloud failed: %v", res.err)
				if lanFailed == len(lanIPs) {
					return nil, false, lastErr
				}
			}
		}
	}
}

const (
	mobileICEUDPSocketBufBytes      = 4 << 20 // 4 MiB target OS UDP socket read/write buffer
	mobileSCTPMaxRecvBufferSize     = 4 << 20 // 4 MiB SCTP receive window (a_rwnd)
	mobileICEHostAcceptanceMinWait  = 200 * time.Millisecond
	mobileICEPrflxAcceptanceMinWait = 1000 * time.Millisecond
)

var mobileUDPBufferFallbackSizes = []int{
	4 << 20,
	2 << 20,
	1 << 20,
	512 << 10,
}

func tuneMobileUDPSocketBuffers(conn any, targetBytes int) {
	if conn == nil || targetBytes <= 0 {
		return
	}
	type readBufSetter interface{ SetReadBuffer(int) error }
	type writeBufSetter interface{ SetWriteBuffer(int) error }

	trySet := func(set func(int) error) {
		if set(targetBytes) == nil {
			return
		}
		for _, sz := range mobileUDPBufferFallbackSizes {
			if sz < targetBytes && set(sz) == nil {
				return
			}
		}
	}
	if rc, ok := conn.(readBufSetter); ok {
		trySet(rc.SetReadBuffer)
	}
	if wc, ok := conn.(writeBufSetter); ok {
		trySet(wc.SetWriteBuffer)
	}
}

type mobileBufferedUDPNet struct {
	piontransport.Net
	bufBytes int
}

type mobileBufferedListenConfig struct {
	piontransport.ListenConfig
	bufBytes int
}

func (c mobileBufferedListenConfig) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	conn, err := c.ListenConfig.ListenPacket(ctx, network, address)
	if err != nil {
		return nil, err
	}
	tuneMobileUDPSocketBuffers(conn, c.bufBytes)
	return conn, nil
}

func newMobileBufferedUDPNet(bufBytes int) (piontransport.Net, error) {
	base, err := stdnet.NewNet()
	if err != nil {
		return nil, err
	}
	return &mobileBufferedUDPNet{Net: base, bufBytes: bufBytes}, nil
}

func (n *mobileBufferedUDPNet) ListenUDP(network string, locAddr *net.UDPAddr) (piontransport.UDPConn, error) {
	conn, err := n.Net.ListenUDP(network, locAddr)
	if err != nil {
		return nil, err
	}
	tuneMobileUDPSocketBuffers(conn, n.bufBytes)
	return conn, nil
}

func (n *mobileBufferedUDPNet) DialUDP(network string, laddr, raddr *net.UDPAddr) (piontransport.UDPConn, error) {
	conn, err := n.Net.DialUDP(network, laddr, raddr)
	if err != nil {
		return nil, err
	}
	tuneMobileUDPSocketBuffers(conn, n.bufBytes)
	return conn, nil
}

func (n *mobileBufferedUDPNet) ListenPacket(network, address string) (net.PacketConn, error) {
	conn, err := n.Net.ListenPacket(network, address)
	if err != nil {
		return nil, err
	}
	tuneMobileUDPSocketBuffers(conn, n.bufBytes)
	return conn, nil
}

func (n *mobileBufferedUDPNet) CreateListenConfig(lc *net.ListenConfig) piontransport.ListenConfig {
	return mobileBufferedListenConfig{ListenConfig: n.Net.CreateListenConfig(lc), bufBytes: n.bufBytes}
}

func connect(parent context.Context, room pairing, direct directTarget, notify func(event), opened func(*client)) error {
	key, err := identity()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	timeout := time.AfterFunc(35*time.Second, cancel)
	defer timeout.Stop()

	// Pre-create PeerConnection and start local LAN ICE gathering immediately
	// IN PARALLEL with WebSocket dialing so host candidates are already warm when "challenge" arrives.
	var settings webrtc.SettingEngine
	settings.SetInterfaceFilter(isAllowedMobileLANInterface)
	settings.SetIPFilter(localIP)
	settings.SetRemoteIPFilter(localIP)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6, webrtc.NetworkTypeTCP4})
	if netStack, err := newMobileBufferedUDPNet(mobileICEUDPSocketBufBytes); err == nil {
		settings.SetNet(netStack)
	}
	settings.SetSCTPMaxReceiveBufferSize(mobileSCTPMaxRecvBufferSize)
	// The mobile offerer is the ICE controlling agent. A router-NAT'd cross-subnet
	// path (e.g. en0 192.168.50.50) appears as typ host to the phone even though the
	// Mac sees the phone as typ prflx, so Pion's prflxAcceptanceMinWait never fires
	// here. Waiting one check interval before nominating host pairs lets the higher-
	// priority same-subnet Wi-Fi pair win instead of racing wired Ethernet.
	settings.SetHostAcceptanceMinWait(mobileICEHostAcceptanceMinWait)
	settings.SetPrflxAcceptanceMinWait(mobileICEPrflxAcceptanceMinWait)
	engine := &webrtc.MediaEngine{}
	if err := engine.RegisterDefaultCodecs(); err != nil {
		return err
	}
	_ = engine.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: mobileTransportCCURI}, webrtc.RTPCodecTypeVideo)
	_ = engine.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: mobilePlayoutDelayURI}, webrtc.RTPCodecTypeVideo)
	registry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(engine, registry); err != nil {
		return err
	}
	twccFactory, err := twcc.NewHeaderExtensionInterceptor()
	if err != nil {
		return err
	}
	registry.Add(twccFactory)
	twccSender, err := twcc.NewSenderInterceptor()
	if err != nil {
		return err
	}
	registry.Add(twccSender)
	connection, err := webrtc.NewAPI(
		webrtc.WithSettingEngine(settings),
		webrtc.WithMediaEngine(engine),
		webrtc.WithInterceptorRegistry(registry),
	).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer connection.Close()
	peer := &client{pc: connection}
	if err := peer.reserveScreen(connection); err != nil {
		return err
	}
	unreliable := &webrtc.DataChannelInit{Ordered: new(false), MaxRetransmits: new(uint16(0))}
	if peer.control, err = connection.CreateDataChannel("control", nil); err != nil {
		return err
	}
	if peer.input, err = connection.CreateDataChannel("input", unreliable); err != nil {
		return err
	}
	if peer.audio, err = connection.CreateDataChannel("pcm16", unreliable); err != nil {
		return err
	}
	if peer.file, err = connection.CreateDataChannel("file", nil); err != nil {
		return err
	}

	var (
		offerSent     bool
		offerMu       sync.Mutex
		wsWriteMu     sync.Mutex
		socket        *websocket.Conn
		firstHostOnce sync.Once
		firstHostCh   = make(chan struct{})
	)
	writeSignal := func(msg signal) error {
		wsWriteMu.Lock()
		defer wsWriteMu.Unlock()
		if socket == nil {
			return errors.New("signaling not ready")
		}
		return wsjson.Write(ctx, socket, msg)
	}
	gathered := webrtc.GatheringCompletePromise(connection)
	connection.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		if ip := net.ParseIP(c.Address); ip != nil && ip.To4() != nil && isUsableLANIP(ip) {
			firstHostOnce.Do(func() { close(firstHostCh) })
		}
		offerMu.Lock()
		sent := offerSent
		offerMu.Unlock()
		if sent {
			init := c.ToJSON()
			go func() { _ = writeSignal(signal{Type: "candidate", Candidate: &init}) }()
		}
	})
	offer, err := connection.CreateOffer(nil)
	if err != nil {
		return err
	}
	if err = connection.SetLocalDescription(offer); err != nil {
		return err
	}

	dial := func(ctx context.Context, endpoint string, opts *websocket.DialOptions) (*websocket.Conn, error) {
		if len(direct.IPs) > 1 && strings.HasPrefix(endpoint, "ws://") && opts.HTTPHeader.Get("Authorization") != "" {
			addr := strings.TrimSuffix(strings.TrimPrefix(endpoint, "ws://"), "/api/lan/ws")
			if !verifyRoute(ctx, addr, computeToken(room.code), endpoint == directLANEndpoint(direct.IPs[0], direct.Port), nil) {
				return nil, errors.New("unverified LAN host")
			}
		}
		return defaultWSDial(ctx, endpoint, opts)
	}
	dialed, isDirect, err := dialSignalingSocket(ctx, room, direct, directLANStagger, dial)
	if err != nil {
		return errors.New("无法连接信令服务")
	}
	peer.signalingDirect.Store(isDirect)
	socket = dialed
	defer socket.CloseNow()
	channelChanged := func() { notify(event{Type: "share-channel"}) }
	peer.file.OnOpen(channelChanged)
	peer.file.OnClose(channelChanged)
	if peer.file.ReadyState() == webrtc.DataChannelStateOpen {
		channelChanged()
	}
	peer.file.OnMessage(func(data webrtc.DataChannelMessage) {
		var message event
		if data.IsString && json.Unmarshal(data.Data, &message) == nil && message.Type == "file-result" {
			notify(message)
		}
	})
	var once sync.Once
	var capsOnce sync.Once
	watchdog := newConnectionWatchdog(peerDisconnectedGrace, peerFailedDebounce, cancel)
	defer watchdog.stop()
	for _, channel := range []*webrtc.DataChannel{peer.control, peer.input, peer.audio} {
		ch := channel
		ch.OnClose(func() { watchdog.triggerFailed("datachannel-closed:" + ch.Label()) })
		ch.OnOpen(func() {
			if peer.control.ReadyState() == webrtc.DataChannelStateOpen {
				capsOnce.Do(func() {
					caps := mobileVideoCapabilities()
					_ = peer.send(command{Type: "screen-stats", screenStats: &screenStats{ZeroCopy: caps.ZeroCopy, MaxRefreshHz: caps.MaxRefreshHz, HEVCMain10: caps.HEVCMain10, HEVCMain444: caps.HEVCMain444}})
				})
			}
			if peer.control.ReadyState() == webrtc.DataChannelStateOpen && peer.input.ReadyState() == webrtc.DataChannelStateOpen && peer.audio.ReadyState() == webrtc.DataChannelStateOpen {
				once.Do(func() {
					timeout.Stop()
					logConn("data channels open (direct=%v)", isDirect)
					local, other := connection.LocalDescription(), connection.RemoteDescription()
					if local != nil && other != nil {
						peer.pack = &packLink{link: room.origin + "/m#" + room.code, code: imepack.Code(other.SDP, local.SDP), send: peer.control.SendText}
					}
					peer.sendRawControl = peer.control.SendText
					opened(peer)
				})
			}
		})
	}
	defer peer.proxy.closeAll()
	peer.control.OnMessage(func(data webrtc.DataChannelMessage) {
		if job, ok := packMessage(data.Data, data.IsString); ok {
			notify(event{Type: "ime-frame", pack: job})
			return
		}
		if data.IsString {
			var peek struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(data.Data, &peek) == nil {
				switch peek.Type {
				case "compute-proxy-event":
					var ev computeProxyEvent
					if json.Unmarshal(data.Data, &ev) == nil {
						peer.proxy.handleEvent(ev)
					}
					return
				case "compute-proxy-result":
					var res computeProxyResult
					if json.Unmarshal(data.Data, &res) == nil {
						peer.proxy.handleResult(res)
					}
					return
				case "screen-diag":
					peer.handleScreenDiag(data.Data)
					return
				case "speedtest-done":
					peer.handleDiagDone(data.Data)
					return
				}
			}
		}
		var message event
		if data.IsString && json.Unmarshal(data.Data, &message) == nil {
			notify(message)
		}
	})
	connection.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		logConn("ice state=%s", state)
	})
	connection.OnConnectionStateChange(watchdog.onState)
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if writeSignal(signal{Type: "keepalive"}) != nil {
					cancel()
					return
				}
			}
		}
	}()
	var pending []webrtc.ICECandidateInit
	for {
		var message signal
		readCtx, stopRead := context.WithTimeout(ctx, 45*time.Second)
		err = wsjson.Read(readCtx, socket, &message)
		stopRead()
		if err != nil {
			logConn("signaling read error: %v", err)
			return errors.New("连接已断开，请确认同一局域网后重试")
		}
		switch message.Type {
		case "ready":
			err = writeSignal(signal{Type: "hello"})
		case "challenge":
			offerMu.Lock()
			alreadySent := offerSent
			offerMu.Unlock()
			if message.Challenge == "" || alreadySent {
				return errors.New("握手异常")
			}
			// Wait briefly for the first local IPv4 candidate (usually already gathered during WS dial),
			// then coalesce 80ms for remaining LAN interfaces instead of blocking seconds on dead interfaces.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-gathered:
			case <-firstHostCh:
				coalesce := time.NewTimer(80 * time.Millisecond)
				select {
				case <-ctx.Done():
					coalesce.Stop()
					return ctx.Err()
				case <-gathered:
					coalesce.Stop()
				case <-coalesce.C:
				}
			case <-time.After(600 * time.Millisecond):
			}
			offerMu.Lock()
			offerSent = true
			offerMu.Unlock()
			deviceName := ""
			if runtime.GOOS == "ios" || runtime.GOOS == "android" {
				deviceName = platformDeviceName()
			}
			err = writeSignal(signedOffer(key, message.Challenge, connection.LocalDescription().SDP, deviceName))
		case "answer":
			err = connection.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: message.SDP})
			for _, candidate := range pending {
				_ = connection.AddICECandidate(candidate)
			}
			pending = nil
		case "candidate":
			if message.Candidate == nil {
				continue
			}
			if connection.RemoteDescription() != nil {
				_ = connection.AddICECandidate(*message.Candidate)
			} else if len(pending) < 256 {
				pending = append(pending, *message.Candidate)
			}
		case "access":
			logConn("signaling access action=%s", message.Action)
			if message.Action == "busy" {
				return errors.New("电脑端正忙")
			}
			if message.Action == "pending" {
				return errPending
			}
			return errDenied
		case "left":
			logConn("signaling left (controlState=%s)", peer.control.ReadyState())
			if peer.control.ReadyState() != webrtc.DataChannelStateOpen {
				return errors.New("电脑端已离线")
			}
		}
		if err != nil {
			return errors.New("配对失败，请重试")
		}
	}
}
