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
	Zoom   float64 `json:"zoom,omitempty"`
	Follow *bool   `json:"follow,omitempty"`
	*screenStats
	Muted     *bool    `json:"muted,omitempty"`
	Type      string   `json:"type"`
	Button    string   `json:"button,omitempty"`
	Count     int      `json:"count,omitempty"`
	Key       string   `json:"key,omitempty"`
	Modifiers []string `json:"modifiers,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	Lease     bool     `json:"lease,omitempty"`
	Text      string   `json:"text,omitempty"`
	Action         string   `json:"action,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	SelStart       int      `json:"selStart,omitempty"`
	SelEnd         int      `json:"selEnd,omitempty"`
	BaseRev        uint64   `json:"baseRev,omitempty"`
	OriginName     string   `json:"originName,omitempty"`
	OriginPlatform string   `json:"originPlatform,omitempty"`
	Manual         bool     `json:"manual,omitempty"`
	PID            int      `json:"pid,omitempty"`
	BundleID  string   `json:"bundleId,omitempty"`
	HostID    string   `json:"hostId,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	ID        uint32   `json:"id,omitempty"`
	Seq       uint32   `json:"seq,omitempty"`
	Delta     int      `json:"delta,omitempty"`
	DX, DY    float64  `json:"-"`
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
	pack packJob
	screenState
	IsController, IsRequester, Muted, CanSkipPolish, AutoPolish, OK bool
	ControllerDeviceID, ControllerName, Code, ID, Error             string
	ConnectedCount                                                  int
	Devices                                                         []connectedDevice
	PendingRequest                                                  *controlRequest
	RejectedAction                                                  string
	Phase, Mode, PartialText, PolishedText                          string
	AIModel, AIProvider, STTModel                                   string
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
	Modifiers        []string               `json:"modifiers,omitempty"`
	VolumeLevel      *float64               `json:"level,omitempty"`
	TouchBar         *domain.TouchBarState  `json:"-"`
	InputMirror      *domain.InputMirrorSnapshot `json:"-"`
	ClipboardSync    *clipboardSyncEvent    `json:"-"`
	ClipboardHistory *clipboardHistoryEvent `json:"-"`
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

type client struct {
	pack                        *packLink
	video                       atomic.Pointer[screenFeed]
	control, input, audio, file *webrtc.DataChannel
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

func isUsableLANIP(address net.IP) bool {
	if address == nil {
		return false
	}
	ip4 := address.To4()
	if ip4 == nil {
		return false
	}
	if isFakeOrBenchmarkIP(ip4) || ip4.IsLinkLocalUnicast() || ip4.IsLoopback() {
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
	return address.IsPrivate() || address.IsLoopback()
}

type directTarget struct {
	IPs  []string
	Port int
}

const (
	directLANStagger = 450 * time.Millisecond
	directLANTimeout = 1800 * time.Millisecond
)

type wsDialFunc func(ctx context.Context, url string, opts *websocket.DialOptions) (*websocket.Conn, error)

func defaultWSDial(ctx context.Context, rawURL string, opts *websocket.DialOptions) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(ctx, rawURL, opts)
	return conn, err
}

func directLANEndpoint(ip string, port int) string {
	return "ws://" + net.JoinHostPort(ip, strconv.Itoa(computePort(port))) + "/api/lan/ws"
}

// dialSignalingSocket tries cached LAN IPs directly in parallel first (fast local
// handshake without round-tripping through the cloud signaling worker) and falls
// back seamlessly to the original cloud room endpoint if all LAN IPs fail or
// stall past the Happy-Eyeballs stagger window.
func dialSignalingSocket(parent context.Context, room pairing, direct directTarget, stagger time.Duration, dial wsDialFunc) (*websocket.Conn, bool, error) {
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
		}
	}
	if len(lanIPs) == 0 {
		ws, err := dial(parent, room.endpoint(), cloudOpts)
		return ws, false, err
	}

	raceCtx, cancelRace := context.WithCancel(parent)
	defer cancelRace()

	type dialOutcome struct {
		ws     *websocket.Conn
		direct bool
		err    error
	}
	results := make(chan dialOutcome, len(lanIPs)+1)
	directOpts := &websocket.DialOptions{
		Subprotocols: []string{protocol},
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + computeToken(room.code)},
		},
	}

	for _, ip := range lanIPs {
		target := directLANEndpoint(ip, direct.Port)
		go func(endpoint string) {
			dctx, dcancel := context.WithTimeout(raceCtx, directLANTimeout)
			defer dcancel()
			ws, err := dial(dctx, endpoint, directOpts)
			results <- dialOutcome{ws: ws, direct: true, err: err}
		}(target)
	}

	cloudStarted := false
	startCloud := func() {
		if cloudStarted {
			return
		}
		cloudStarted = true
		go func() {
			ws, err := dial(raceCtx, room.endpoint(), cloudOpts)
			results <- dialOutcome{ws: ws, direct: false, err: err}
		}()
	}

	if stagger <= 0 {
		stagger = directLANStagger
	}
	timer := time.NewTimer(stagger)
	defer timer.Stop()

	lanFailed := 0
	var lastErr error
	drainOthers := func(expected int) {
		go func() {
			for range expected {
				res := <-results
				if res.ws != nil {
					_ = res.ws.CloseNow()
				}
			}
		}()
	}

	for {
		var timerCh <-chan time.Time
		if !cloudStarted {
			timerCh = timer.C
		}
		select {
		case <-parent.Done():
			cancelRace()
			return nil, false, parent.Err()
		case <-timerCh:
			startCloud()
		case res := <-results:
			if res.err == nil && res.ws != nil {
				cancelRace()
				remaining := len(lanIPs) - lanFailed - 1
				if res.direct {
					if cloudStarted {
						remaining++
					}
				} else {
					remaining = len(lanIPs) - lanFailed
				}
				if remaining > 0 {
					drainOthers(remaining)
				}
				return res.ws, res.direct, nil
			}
			lastErr = res.err
			if res.direct {
				lanFailed++
				if lanFailed == len(lanIPs) {
					timer.Stop()
					startCloud()
				}
			} else {
				if lanFailed == len(lanIPs) {
					return nil, false, lastErr
				}
			}
		}
	}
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
	settings.SetIPFilter(localIP)
	settings.SetRemoteIPFilter(localIP)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	connection, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer connection.Close()
	peer := &client{}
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
		if ip := net.ParseIP(c.Address); ip != nil && ip.To4() != nil && localIP(ip) {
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
	dialed, _, err := dialSignalingSocket(ctx, room, direct, directLANStagger, dial)
	if err != nil {
		return errors.New("无法连接信令服务")
	}
	socket = dialed
	defer socket.CloseNow()
	peer.file.OnMessage(func(data webrtc.DataChannelMessage) {
		var message event
		if data.IsString && json.Unmarshal(data.Data, &message) == nil && message.Type == "file-result" {
			notify(message)
		}
	})
	var once sync.Once
	var closing sync.Once
	awaitAccess := func() {
		closing.Do(func() { time.AfterFunc(400*time.Millisecond, cancel) })
	}
	for _, channel := range []*webrtc.DataChannel{peer.control, peer.input, peer.audio} {
		channel.OnClose(awaitAccess)
		channel.OnOpen(func() {
			if peer.control.ReadyState() == webrtc.DataChannelStateOpen && peer.input.ReadyState() == webrtc.DataChannelStateOpen && peer.audio.ReadyState() == webrtc.DataChannelStateOpen {
				once.Do(func() {
					timeout.Stop()
					local, other := connection.LocalDescription(), connection.RemoteDescription()
					if local != nil && other != nil {
						peer.pack = &packLink{link: room.origin + "/m#" + room.code, code: imepack.Code(other.SDP, local.SDP), send: peer.control.SendText}
					}
					opened(peer)
				})
			}
		})
	}
	peer.control.OnMessage(func(data webrtc.DataChannelMessage) {
		if job, ok := packMessage(data.Data, data.IsString); ok {
			notify(event{Type: "ime-frame", pack: job})
			return
		}
		var message event
		if data.IsString && json.Unmarshal(data.Data, &message) == nil {
			notify(message)
		}
	})
	connection.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateDisconnected {
			awaitAccess()
		}
	})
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
			if message.Action == "busy" {
				return errors.New("电脑端正忙")
			}
			if message.Action == "pending" {
				return errPending
			}
			return errDenied
		case "left":
			if peer.control.ReadyState() != webrtc.DataChannelStateOpen {
				return errors.New("电脑端已离线")
			}
		}
		if err != nil {
			return errors.New("配对失败，请重试")
		}
	}
}
