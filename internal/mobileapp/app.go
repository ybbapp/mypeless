package mobileapp

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	_ "github.com/egoist/mygo/locales/zh-Hant"
	"github.com/egoist/mygo/plugins/camera"
	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/plugins/sensors"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

var mobileSupportedLanguages = []string{"zh-Hans", "zh-Hant", "en"}

// SupportedLanguages returns the BCP 47 language tags declared to MyGo so
// App.Locale() / ctx.Locale() follow the user's system language (Chinese or
// English) instead of collapsing to MyGo's default ["en"].
func SupportedLanguages() []string {
	return slices.Clone(mobileSupportedLanguages)
}

type app struct {
	shares                                 shareInbox
	packJobs                               chan packJob
	packStatus                             string
	dictStatus                             imeDictStatus
	dictStatusFn                           func(context.Context) (imeDictStatus, error)
	dictSyncNowFn                          func(context.Context, map[string]any) (imeDictStatus, error)
	handset                                *handsetMode
	desktop                                desktopView
	window                                 *mygo.Window
	link, text                             *ui.Signal[string]
	revision                               *ui.Signal[int]
	toolsSig                               *ui.Signal[string]
	composerMode                           *ui.Signal[string]
	keyboardSource                         *ui.Signal[string]
	builtinKeyboardSupported               bool
	builtinKeyboardVisible                 bool
	builtinKbdHeight                       *ui.Signal[float32]
	builtinPreedit                         *ui.Signal[string]
	builtinLastSent                        *ui.Signal[string]
	builtinKeyboardFn                      func(method string, payload map[string]any)
	voiceLevel                             *ui.Signal[float32]
	voiceLevelAt                           time.Time
	voiceAGC                               mobileWaveformAGC
	pendingKeyboardFocus                   bool
	keyboardOpen                           *ui.Signal[bool]
	keyboardBlurDebounce                   time.Duration
	blurDismissCancel                      func()
	windowBlurred                          bool
	editor                                 *ui.TextAreaElement
	pad                                    pad
	motion                                 pointing
	stopSensors                            func()
	info, cluster                          event
	clusterRevision                        int
	versions                               requirements
	transition                             time.Time
	impact                                 bool
	edge                                   string
	status, tools                          string
	dark, settings                         bool
	uiLang                                 domain.Language
	systemBarSynced, systemBarDark         bool
	manualPair, hostMenuOpen               bool
	lan                                    lanDiscoveryState
	routes                                 *ui.Signal[int]
	routesRefresh                          *ui.Signal[int]
	found                                  map[string]hostRoute
	lastAutoRaw                            string
	connected, connecting                  bool
	pendingStart, pendingStop, starting    bool
	voiceTapAt                             time.Time
	localVoice                             bool // Only cancel locally initiated recordings on backgrounding.
	micLive, micOpening, micAuthorized     bool
	micReason                              string
	recent                                 []string
	hostsMeta                              map[string]recentHost
	hostSelect                             hostSelectionPref
	saveHostSelectionFn                    func(hostSelectionPref)
	syncHostStateFn                        func(map[string]any)
	userDisconnected                       bool
	ime                                    imeState
	scanner                                *camera.Camera
	scanPending                            bool
	cancel                                 context.CancelFunc
	peer                                   *client
	generation                             int
	micDone                                <-chan struct{}
	backgrounded                           bool
	micCancel                              context.CancelFunc
	padLoop                                *ui.FrameLoop
	twoFinger                              twoFingerArbiter
	gestureGen                             uint64
	blackoutWakeUntil                      time.Time
	suppressUntil, deadline, lastActivity  time.Time
	control                                event
	caption                                event
	captionAnim                            captionState
	captionTick                            *ui.Signal[int]
	captionLoop                            *ui.FrameLoop
	captionTelemetryDisabled               bool
	captionTelemetryExpanded               bool
	captionExpanded                        bool
	prefs                                  preferences
	room                                   pairing
	directHint, discoveredHint, lastDirect directTarget
	retry                                  *time.Timer
	backoff                                time.Duration
	failStreak                             int
	lastRetryDelay                         time.Duration
	retryRand                              func() float64
	reconnecting, muted, blackout          bool
	transferID                             string
	stopTransfer                           context.CancelFunc
	dropQueue                              []droppedEntry
	dropHover                              bool
	power                                  chan powerState
	powerFailed                            bool
	now                                    func() time.Time
	after                                  func(time.Duration, func()) func()
	driver                                 HapticDriver
	backspace                              keyRepeater
	repeatPointer                          string
	modStates                              map[string]string
	modLastTap                             map[string]time.Time
	modLease                               *modifierLease
	audioProfile                           string
	micModeSupported                       bool
	micModePreferred                       string
	keyboardKnown                          bool
	keyboardEnabled                        bool
	keyboardPlatform                       string
	openSettingsAction                     func(picker bool)
	showMicModesAction                     func()
	setOrientationFn                       func(mode string)
	remoteEnabled                          bool
	remoteAccessibility                    bool
	appSwitcher                            bool
	volumeControlSynced                    bool
	volumeControlActive                    bool
	setVolumeControlFn                     func(bool)
	volumeHUD                              volumeHUDState
	volumeHUDTick                          *ui.Signal[int]
	volumeHUDLoop                          *ui.FrameLoop
	touchBar                               touchBarState
	touchBarTick                           *ui.Signal[int]
	mirror                                 inputMirrorState
	mirrorTick                             *ui.Signal[int]
	clip                                   clipboardSyncState
	clipTick                               *ui.Signal[int]
	setSyncedClipboardFn                   func(map[string]any)
	readClipboardFn                        func() (string, error)
	writeClipboardFn                       func(string) error
	pendingLiveOpenDesktop                 bool
	liveActivityLast                       liveActivitySnapshot
	liveActivityFn                         func(method string, payload map[string]any)
	updater                                *mobileUpdater
	updateTick                             *ui.Signal[int]
	standbyMic                             *standbyMicState
}

type liveActivitySnapshot struct {
	Connected     bool
	DesktopActive bool
	HostName      string
	VoicePhase    string
}

func (remote *app) AppSwitcherSupported() bool    { return remote.appSwitcher }
func (remote *app) SystemSwitcherActive() bool    { return remote.pad.SystemSwitcherActive }
func (remote *app) SwitchDirection() int          { return remote.pad.SwitchDirection }
func (remote *app) SwitchSteps() int              { return remote.pad.SwitchSteps }
func (remote *app) SwitchCancelActive() bool      { return remote.pad.SwitchCancelActive }
func (remote *app) SwitchCancelProgress() float64 { return remote.pad.SwitchCancelProgress }

func (remote *app) syncSystemBars(dark bool) {
	if remote.window == nil {
		return
	}
	if remote.systemBarSynced && remote.systemBarDark == dark {
		return
	}
	remote.systemBarSynced = true
	remote.systemBarDark = dark
	style := mygo.BarStyleDark
	bg := "#F2F5F9"
	if dark {
		style = mygo.BarStyleLight
		bg = "#090C11"
	}
	mygo.SystemBars.SetStyle(style)
	go mygo.Native("remoteinput").Call(context.Background(), "setSystemBarTheme", map[string]any{
		"dark":      dark,
		"bg":        bg,
		"immersive": false,
	}, nil)
	remote.syncBuiltinKeyboardState()
}

func (remote *app) setFullscreenSystemBars(immersive bool) {
	if remote.window == nil {
		return
	}
	if immersive {
		mygo.SystemBars.SetStyle(mygo.BarStyleLight)
		mygo.SystemBars.SetHidden(true)
		go mygo.Native("remoteinput").Call(context.Background(), "setSystemBarTheme", map[string]any{
			"dark":      true,
			"bg":        "#050810",
			"immersive": true,
		}, nil)
		return
	}
	mygo.SystemBars.SetHidden(false)
	remote.systemBarSynced = false
	remote.syncSystemBars(remote.dark)
}

func newApp(haptic HapticDriver, send func(command) bool) *app {
	prefs := decodePreferences(nil)
	a := &app{
		now: time.Now, prefs: prefs, driver: haptic,
		link: ui.NewSignal(""), text: ui.NewSignal(""), revision: ui.NewSignal(0),
		routes:               ui.NewSignal(0),
		routesRefresh:        ui.NewSignal(0),
		toolsSig:             ui.NewSignal(""),
		composerMode:             ui.NewSignal("voice"),
		keyboardSource:           ui.NewSignal(keyboardSourceSystem),
		builtinKeyboardSupported: defaultBuiltinKeyboardSupported(),
		builtinKbdHeight:         ui.NewSignal[float32](0),
		builtinPreedit:           ui.NewSignal(""),
		builtinLastSent:          ui.NewSignal(""),
		voiceLevel:               ui.NewSignal[float32](0),
		keyboardOpen:         ui.NewSignal(false),
		keyboardBlurDebounce: defaultKeyboardBlurDebounce,
		captionTick:          ui.NewSignal(0),
		volumeHUDTick:        ui.NewSignal(0),
		touchBarTick:         ui.NewSignal(0),
		mirrorTick:           ui.NewSignal(0),
		clipTick:             ui.NewSignal(0),
		updateTick:           ui.NewSignal(0),
		modLease:             new(modifierLease),
		desktop:              desktopView{viewScale: 1},
		pad:                  pad{haptic: haptic, screen: point{1920, 1080}, invertScroll: !prefs.NaturalScroll, edgeWidth: padEdgeWidth},
	}
	if send != nil {
		a.pad.send = func(message command) bool {
			ok := send(message)
			if ok {
				a.noteCommandActivity(message.Type)
			}
			return ok
		}
	}
	a.pad.onMouseAction = a.consumeOnceModifiers
	a.pad.onInputActivity = a.noteModifierActivity
	a.pad.onCursorDelta = a.predictCursorDelta
	a.pad.onClick = a.noteLocalCursorClick
	return a
}

func Open() {
	mygo.App.SetLanguages(mobileSupportedLanguages...)
	remote := newApp(mygo.Haptics, nil)
	remote.pad.send = func(message command) bool {
		if remote.peer != nil && (remote.hasControl() || message.Type == "request-control" || message.Type == "cancel-control-request") {
			ok := remote.peer.send(message)
			if ok {
				remote.noteCommandActivity(message.Type)
			}
			return ok
		}
		return false
	}
	data, _ := mygo.Secrets.Get("mobile-prefs")
	remote.loadPreferences(data)
	if telData, err := mygo.Secrets.Get(captionTelemetryPrefKey); err == nil {
		remote.loadCaptionTelemetryPref(telData)
	}
	initConnLog()
	remote.power = make(chan powerState, 1)
	watchReady := remote.loadStoredHosts(mygo.Secrets.Get)
	remote.loadHostSelection(mygo.Secrets.Get)
	selected, _ := mygo.Secrets.Get("mobile-ime-host")
	remote.ime.selected = string(selected)
	remote.handset = newHandsetMode(remote)
	remote.window = mygo.NewWindow(mygo.WindowOptions{Title: "Mypeless Remote", Content: ui.View(remote.view)})
	remote.window.OnBlur(remote.handleWindowBlur)
	remote.window.OnFocus(remote.handleWindowFocus)
	remote.packJobs = make(chan packJob, 128)
	go remote.runPacks()
	remote.ime.updates = make(chan imeUpdate, 1)
	go remote.writeIME(remote.ime.updates)
	remote.syncIME()
	remote.syncIMEPrefs()
	updateCtx, cancelUpdate := context.WithCancel(context.Background())
	remote.updater = newMobileUpdater(mobileUpdaterConfig{
		Enabled: androidUpdaterSupported,
		IsBusy:  remote.isUpdateAutoCheckBlocked,
		LoadState: func() ([]byte, error) {
			return mygo.Secrets.Get(mobileUpdateStateKey)
		},
		SaveState: func(data []byte) error {
			return mygo.Secrets.Set(mobileUpdateStateKey, data)
		},
		OnChange: func(mobileUpdateSnapshot) {
			if remote.window != nil {
				remote.window.Update(remote.bumpUpdate)
			}
		},
	})
	remote.updater.start(updateCtx)
	if watchReady {
		remote.syncWatch()
	}
	offShares := remote.listenShares(func() {
		if len(remote.recent) > 0 {
			initial := remote.preferredHostLink()
			if initial == "" {
				initial = remote.recent[0]
			}
			remote.link.Set(initial)
			remote.pair()
		}
	})
	plugin := mygo.Native("remoteinput")
	if runtime.GOOS == "ios" {
		remote.liveActivityFn = func(method string, payload map[string]any) {
			go plugin.Call(context.Background(), method, payload, nil)
		}
	}
	go remote.managePower(remote.power)
	offURL := mygo.App.OnOpenURL(func(url string) {
		remote.handleOpenURL(url, func(method string) {
			go plugin.Call(context.Background(), method, remoteActionArgs(method, url), nil)
		})
	})
	offPower := plugin.On("powerError", func([]byte) { remote.powerFailed = true; remote.refresh() })
	offCallEnded := plugin.On("callEnded", func([]byte) {
		if remote.connected || remote.connecting {
			remote.disconnect()
		}
	})
	offCallMuted := plugin.On("callMuted", func(raw []byte) {
		var payload struct{ Muted bool }
		if json.Unmarshal(raw, &payload) == nil && remote.connected && remote.muted != payload.Muted {
			remote.muted = payload.Muted
			remote.syncMic()
			remote.pad.send(command{Type: "mute-state", Muted: &payload.Muted})
			remote.refresh()
		}
	})
	offCallError := plugin.On("callError", func([]byte) {
		remote.prefs.CallKitKeepAlive = false
		remote.status = "这台设备无法通过通话保持连接，已切换为普通后台连接"
		remote.savePreferences()
	})
	offDropHover := plugin.On("dropHover", func(raw []byte) {
		var payload struct{ Active bool }
		if json.Unmarshal(raw, &payload) == nil && remote.dropHover != payload.Active {
			remote.dropHover = payload.Active
			remote.refresh()
		}
	})
	offDroppedFile := plugin.On("droppedFile", func(raw []byte) {
		var entry droppedEntry
		if json.Unmarshal(raw, &entry) == nil && entry.Path != "" {
			remote.dropHover = false
			remote.handleDroppedFile(entry)
		}
	})
	offAudioProfile := plugin.On("audioProfile", func(raw []byte) {
		var payload struct {
			Profile string `json:"profile"`
		}
		if json.Unmarshal(raw, &payload) == nil && payload.Profile != "" {
			remote.audioProfile = payload.Profile
			remote.refresh()
		}
	})
	offFoldMetrics := plugin.On("foldMetrics", func(raw []byte) {
		var payload struct {
			SplitY float32 `json:"splitY"`
		}
		if json.Unmarshal(raw, &payload) == nil {
			if payload.SplitY < 0 {
				payload.SplitY = 0
			}
			if remote.desktop.foldSplitY != payload.SplitY {
				remote.desktop.foldSplitY = payload.SplitY
				remote.refresh()
			}
		}
	})
	offDeviceOrientation := plugin.On("deviceOrientation", func(raw []byte) {
		var payload struct {
			Orientation string `json:"orientation"`
			IsTablet    bool   `json:"isTablet"`
		}
		if json.Unmarshal(raw, &payload) == nil {
			if !remote.shareVisible() {
				remote.handleDeviceOrientation(payload.Orientation, payload.IsTablet)
			}
		}
	})
	offInstallPerm := plugin.On("installPermissionResult", func(raw []byte) {
		var payload struct {
			Allowed     bool   `json:"allowed"`
			PendingPath string `json:"pendingPath"`
		}
		if json.Unmarshal(raw, &payload) == nil && remote.updater != nil {
			remote.updater.onPermissionResult(payload.Allowed, payload.PendingPath)
		}
	})
	go plugin.Call(context.Background(), "observe", nil, nil)
	remote.refreshNativeStatus()
	offMic := plugin.On("micState", func(raw []byte) {
		remote.handleMicState(raw)
	})
	offAudio := plugin.On("pcm", func(raw []byte) {
		var frame struct{ Data []byte }
		if remote.acceptPCM() && json.Unmarshal(raw, &frame) == nil && len(frame.Data) > 0 && len(frame.Data)%2 == 0 {
			if !remote.micLive {
				remote.micLive, remote.micReason = true, ""
				if !remote.voiceTapAt.IsZero() {
					logConn("mic timing: event=firstPCM elapsed=%dms", remote.now().Sub(remote.voiceTapAt).Milliseconds())
					remote.voiceTapAt = time.Time{}
				}
				remote.resumeVoice()
				remote.refresh()
			}
			remote.updateVoiceLevel(frame.Data)
			remote.peer.pcm(frame.Data)
		}
	})
	offTwo := plugin.On("two", func(raw []byte) {
		var gesture struct {
			Phase  string  `json:"phase"`
			CX     float64 `json:"cx"`
			CY     float64 `json:"cy"`
			Spread float64 `json:"spread"`
			DX     float64 `json:"dx"`
			DY     float64 `json:"dy"`
			Tap    bool    `json:"tap"`
		}
		if !remote.shareVisible() && json.Unmarshal(raw, &gesture) == nil {
			remote.handleTwoFingerGesture(remote.now(), gesture.Phase, gesture.CX, gesture.CY, gesture.Spread, gesture.DX, gesture.DY, gesture.Tap)
		}
	})
	offThree := plugin.On("three", func(raw []byte) {
		var gesture struct {
			Phase string  `json:"phase"`
			DX    float64 `json:"dx"`
			DY    float64 `json:"dy"`
		}
		if !remote.shareVisible() && json.Unmarshal(raw, &gesture) == nil && (gesture.Phase == "end" || !remote.desktop.blockScroll(remote.now())) {
			remote.threeFingers(remote.now(), gesture.Phase, point{gesture.DX, gesture.DY})
		}
	})
	offVolumeKey := plugin.On("volumeKey", func(raw []byte) {
		var payload struct {
			Action string `json:"action"`
		}
		if !remote.shareVisible() && json.Unmarshal(raw, &payload) == nil {
			remote.handleVolumeKey(payload.Action)
		}
	})
	offLAN := plugin.On("lanDevices", func(raw []byte) {
		remote.handleLANDevices(raw)
	})
	offComputeProxy := plugin.On("computeProxyRequest", func(raw []byte) {
		var req computeProxyNativeRequest
		if json.Unmarshal(raw, &req) != nil || req.ID == "" {
			return
		}
		if shouldNoteVoiceActivityForProxyOp(req.Op) && remote.window != nil {
			remote.window.Update(remote.noteVoiceActivity)
		}
		go remote.runComputeProxyRequest(context.Background(), req, func(payload map[string]any) {
			_ = plugin.Call(context.Background(), "computeProxyResponse", payload, nil)
		})
	})
	offDictStatus := plugin.On("imeDictStatus", func(raw []byte) {
		remote.handleDictStatusEvent(raw)
	})
	offBuiltinKbdMetrics := plugin.On("builtinKeyboardMetrics", func(raw []byte) {
		remote.handleBuiltinKeyboardMetrics(raw)
	})
	offBuiltinKbdEvent := plugin.On("builtinKeyboardEvent", func(raw []byte) {
		if !remote.shareVisible() {
			remote.handleBuiltinKeyboardEvent(raw)
		}
	})
	onHide := remote.handleHide
	remote.window.OnHide(onHide)
	offBackground := plugin.On("background", func([]byte) { onHide() })
	if runtime.GOOS != "ios" {
		mygo.App.OnDidResignActive(onHide)
	} else {
		mygo.App.OnDidResignActive(func() { remote.interruptShare(); remote.releaseModifiers() })
	}
	mygo.App.OnDidBecomeActive(func() {
		remote.backgrounded = false
		remote.pullShares()
		remote.handleWindowFocus()
		remote.syncModifierLease(false)
		remote.syncVolumeControl()
		remote.packRefresh(false)
		if remote.pendingLiveOpenDesktop {
			remote.pendingLiveOpenDesktop = false
			remote.openDesktopFromLiveActivity()
		} else {
			remote.resetAutoOpenOnForeground()
		}
		remote.shares.foreground = true
		remote.refresh()
		remote.syncPower()
		remote.syncMic()
		remote.maybeResumeMicOnForeground(runtime.GOOS, func(method string) {
			go plugin.Call(context.Background(), method, nil, nil)
		})
		remote.refreshNativeStatus()
	})
	mygo.App.OnQuit(func() {
		close(remote.ime.updates)
		remote.ime.updates = nil
		offShares()
		offBackground()
		offLAN()
		offComputeProxy()
		offDictStatus()
		offBuiltinKbdMetrics()
		offBuiltinKbdEvent()
		offAudio()
		offMic()
		offTwo()
		offThree()
		offVolumeKey()
		offURL()
		offPower()
		offCallEnded()
		offCallMuted()
		offCallError()
		offDropHover()
		offDroppedFile()
		offAudioProfile()
		offFoldMetrics()
		offDeviceOrientation()
		offInstallPerm()
		cancelUpdate()
		if remote.updater != nil {
			remote.updater.stop()
		}
		remote.stopLANDiscovery()
		remote.handset.close()
		remote.disconnect()
		remote.endLiveActivity()
		close(remote.power)
		remote.power = nil
	})
}

func parseRemoteActionURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	for _, scheme := range []string{"mypeless-remote://", "mypeless-remote-beta://", "mypeless://", "mypeless-beta://"} {
		if strings.HasPrefix(trimmed, scheme) {
			action := strings.TrimPrefix(trimmed, scheme)
			if i := strings.IndexAny(action, "?#"); i >= 0 {
				action = action[:i]
			}
			action = strings.Trim(action, "/")
			switch action {
			case "live/stop-mic", "live/open-desktop":
				return action
			case "dictate", "confirm-dictation", "voice-arm":
				if scheme == "mypeless-remote://" || scheme == "mypeless-remote-beta://" {
					return action
				}
			case "keyboard-settings", "settings":
				if scheme == "mypeless-remote://" || scheme == "mypeless-remote-beta://" {
					return "keyboard-settings"
				}
			}
			return ""
		}
	}
	return ""
}

func (remote *app) openSettingsPage() {
	remote.closeCamera()
	remote.closeHostMenu()
	remote.stopLANDiscovery()
	remote.closeScreen()
	remote.dismissKeyboard()
	remote.blackout = false
	remote.closeClipboardSheet()
	remote.lan.guideHost = ""
	remote.settings = true
	remote.refreshNativeStatus()
	remote.refresh()
}

// HostVoiceBridge parses the original URL, including optional start=1.
func remoteActionArgs(method, raw string) any {
	if method == "voiceArm" {
		return map[string]string{"url": raw}
	}
	return nil
}

func (remote *app) openDesktopFromLiveActivity() {
	remote.closeCamera()
	remote.closeHostMenu()
	remote.stopLANDiscovery()
	remote.dismissKeyboard()
	remote.blackout = false
	remote.closeClipboardSheet()
	remote.lan.guideHost = ""
	remote.settings = false
	if remote.backgrounded {
		remote.pendingLiveOpenDesktop = true
		remote.refresh()
		return
	}
	remote.pendingLiveOpenDesktop = false
	if remote.connected && remote.hasControl() && remote.desktop.state.Available && !remote.desktop.open {
		remote.openScreen()
		return
	}
	remote.refresh()
}

func (remote *app) handleOpenURL(raw string, callNative func(method string)) {
	if remote.shareURL(raw) {
		return
	}
	switch parseRemoteActionURL(raw) {
	case "live/stop-mic":
		if callNative != nil {
			callNative("voiceDisarm")
		}
		remote.syncLiveActivity()
	case "live/open-desktop":
		remote.openDesktopFromLiveActivity()
	case "voice-arm":
		remote.noteVoiceActivity()
		if callNative != nil {
			callNative("voiceArm")
		}
	case "dictate":
		remote.noteVoiceActivity()
		if callNative != nil {
			callNative("observe")
		}
	case "confirm-dictation":
		remote.noteVoiceActivity()
		if callNative != nil {
			callNative("confirmDictation")
		}
	case "keyboard-settings":
		remote.openSettingsPage()
	default:
		remote.openPairing(raw)
	}
}

func liveActivityHostName(raw string) string {
	name := strings.TrimSpace(raw)
	if len(name) > 6 && strings.EqualFold(name[len(name)-6:], ".local") {
		name = strings.TrimSpace(name[:len(name)-6])
	}
	if name == "" {
		return "Mypeless"
	}
	runes := []rune(name)
	if len(runes) > 24 {
		return string(runes[:24])
	}
	return name
}

func (remote *app) currentLiveActivityHostName() string {
	if remote.cluster.Enabled && remote.cluster.ActiveHostID != "" {
		for _, item := range remote.cluster.Hosts {
			if item.ID == remote.cluster.ActiveHostID && strings.TrimSpace(item.Name) != "" {
				return liveActivityHostName(item.Name)
			}
		}
	}
	if strings.TrimSpace(remote.info.HostName) != "" {
		return liveActivityHostName(remote.info.HostName)
	}
	if link := remote.currentRoomLink(); link != "" && remote.hostsMeta != nil {
		if meta, ok := remote.hostsMeta[link]; ok && strings.TrimSpace(meta.HostName) != "" {
			return liveActivityHostName(meta.HostName)
		}
	}
	return "Mypeless"
}

func (remote *app) liveActivityState() liveActivitySnapshot {
	connected := remote.connected && !remote.reconnecting
	if !connected {
		return liveActivitySnapshot{}
	}
	voicePhase := ""
	if remote.hasControl() {
		switch {
		case remote.caption.Phase == "listening" && !remote.pendingStop:
			voicePhase = "listening"
		case remote.caption.Phase == "polishing":
			voicePhase = "polishing"
		case remote.caption.Phase == "transcribing" || remote.pendingStop:
			voicePhase = "transcribing"
		}
	}
	return liveActivitySnapshot{
		Connected:     true,
		DesktopActive: remote.desktop.open && remote.desktop.state.Active && remote.desktop.notice == "",
		HostName:      remote.currentLiveActivityHostName(),
		VoicePhase:    voicePhase,
	}
}

func (remote *app) syncLiveActivity() {
	if remote.liveActivityFn == nil {
		return
	}
	next := remote.liveActivityState()
	if next == remote.liveActivityLast {
		return
	}
	remote.liveActivityLast = next
	remote.liveActivityFn("syncLiveActivity", map[string]any{
		"connected":     next.Connected,
		"desktopActive": next.DesktopActive,
		"hostName":      next.HostName,
		"voicePhase":    next.VoicePhase,
	})
}

func (remote *app) endLiveActivity() {
	if remote.liveActivityFn == nil {
		return
	}
	remote.liveActivityLast = liveActivitySnapshot{}
	remote.liveActivityFn("syncLiveActivity", map[string]any{
		"connected":     false,
		"desktopActive": false,
		"hostName":      "",
		"voicePhase":    "",
	})
}

func (remote *app) refresh() {
	remote.handset.sync()
	remote.syncLiveActivity()
	remote.revision.Set(remote.revision.Peek() + 1)
}

type recentHost struct {
	HostName           string   `json:"hostName,omitempty"`
	OS                 string   `json:"os,omitempty"`
	ConnectedIP        string   `json:"connectedIP,omitempty"`
	LocalIPs           []string `json:"localIPs,omitempty"`
	ComputePort        int      `json:"computePort,omitempty"`
	LastConnectedAt    int64    `json:"lastConnectedAt,omitempty"`
	AppVersion         string   `json:"appVersion,omitempty"`
	ProtocolVersion    int      `json:"protocolVersion,omitempty"`
	UpdateReadyVersion string   `json:"updateReadyVersion,omitempty"`
	MinMobileVersion   string   `json:"minMobileVersion,omitempty"`
	RemoteEnabled      *bool    `json:"remoteEnabled,omitempty"`
	ScreenAvailable    *bool    `json:"screenAvailable,omitempty"`
	Caps               []string `json:"caps,omitempty"`
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func recentHostEqual(a, b recentHost) bool {
	return a.HostName == b.HostName &&
		a.OS == b.OS &&
		a.ConnectedIP == b.ConnectedIP &&
		a.ComputePort == b.ComputePort &&
		a.LastConnectedAt == b.LastConnectedAt &&
		a.AppVersion == b.AppVersion &&
		a.ProtocolVersion == b.ProtocolVersion &&
		a.UpdateReadyVersion == b.UpdateReadyVersion &&
		a.MinMobileVersion == b.MinMobileVersion &&
		boolPtrEqual(a.RemoteEnabled, b.RemoteEnabled) &&
		boolPtrEqual(a.ScreenAvailable, b.ScreenAvailable) &&
		slices.Equal(a.LocalIPs, b.LocalIPs) &&
		slices.Equal(a.Caps, b.Caps)
}

const (
	maxMergedLocalIPs   = 12
	reservedTailscaleIP = 2
)

func mergeLocalIPs(primary string, incoming, existing []string) []string {
	var primaryCanon string
	var lanV4, tsV4, otherV4, v6 []string
	seen := make(map[string]struct{}, maxMergedLocalIPs)
	add := func(raw string, isPrimary bool) {
		ip := net.ParseIP(strings.TrimSpace(raw))
		if ip == nil || !localIP(ip) {
			return
		}
		canon := ip.String()
		if _, ok := seen[canon]; ok {
			return
		}
		seen[canon] = struct{}{}
		if isPrimary {
			primaryCanon = canon
		}
		if ip.To4() != nil {
			switch {
			case isCGNATIP(ip):
				tsV4 = append(tsV4, canon)
			case isUsableLANIP(ip):
				lanV4 = append(lanV4, canon)
			default:
				otherV4 = append(otherV4, canon)
			}
		} else {
			v6 = append(v6, canon)
		}
	}
	add(primary, true)
	for _, raw := range incoming {
		add(raw, false)
	}
	for _, raw := range existing {
		add(raw, false)
	}

	// Preserve up to reservedTailscaleIP Tailscale addresses across Wi-Fi changes.
	out := make([]string, 0, min(maxMergedLocalIPs, len(seen)))
	emitted := make(map[string]struct{}, maxMergedLocalIPs)
	push := func(ip string) {
		if ip == "" || len(out) >= maxMergedLocalIPs {
			return
		}
		if _, ok := emitted[ip]; ok {
			return
		}
		emitted[ip] = struct{}{}
		out = append(out, ip)
	}
	push(primaryCanon)
	var keepTS []string
	for _, ip := range tsV4 {
		if _, ok := emitted[ip]; ok {
			continue
		}
		if len(keepTS) < reservedTailscaleIP {
			keepTS = append(keepTS, ip)
		}
	}
	lanBudget := maxMergedLocalIPs - len(out) - len(keepTS)
	for _, group := range [][]string{lanV4, otherV4, v6} {
		for _, ip := range group {
			if lanBudget <= 0 {
				break
			}
			if _, ok := emitted[ip]; ok {
				continue
			}
			push(ip)
			lanBudget--
		}
	}
	for _, ip := range keepTS {
		push(ip)
	}
	for _, group := range [][]string{lanV4, tsV4, otherV4, v6} {
		for _, ip := range group {
			push(ip)
		}
	}
	return out
}

func normalizeHostOS(raw, hostName string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case s == "darwin" || s == "macos" || s == "mac":
		return "macos"
	case s == "windows" || s == "win32" || s == "win":
		return "windows"
	case s == "linux":
		return "linux"
	}
	h := strings.ToLower(strings.TrimSpace(hostName))
	switch {
	case strings.HasSuffix(h, ".local") || strings.Contains(h, "mac") || strings.Contains(h, "imac"):
		return "macos"
	case strings.Contains(h, "win") || strings.HasPrefix(h, "desktop-"):
		return "windows"
	default:
		return ""
	}
}

func (remote *app) currentRoomLink() string {
	if remote.room.origin == "" || remote.room.code == "" {
		return ""
	}
	return remote.room.origin + "/m#" + remote.room.code
}

func (remote *app) remember(link string) {
	remote.recent = slices.DeleteFunc(remote.recent, func(value string) bool { return value == link })
	remote.recent = append([]string{link}, remote.recent[:min(5, len(remote.recent))]...)
	remote.syncIME()
	remote.syncWatch()
	data, _ := json.Marshal(remote.recent)
	if remote.window != nil {
		go mygo.Secrets.Set("mobile-recent", data)
	}
}

func (remote *app) removeRecent(link string) {
	remote.packJob(packJob{op: "remove", link: link})
	remote.recent = slices.DeleteFunc(remote.recent, func(value string) bool { return value == link })
	remote.syncIME()
	if remote.hostsMeta != nil {
		delete(remote.hostsMeta, link)
	}
	remote.syncWatch()
	if remote.window != nil {
		recentData, _ := json.Marshal(remote.recent)
		metaData, _ := json.Marshal(remote.hostsMeta)
		go func() {
			_ = mygo.Secrets.Set("mobile-recent", recentData)
			_ = mygo.Secrets.Set("mobile-recent-meta", metaData)
		}()
	}
	remote.refresh()
}

func (remote *app) rememberHostMeta(hostName, rawOS, ip string, localIPs []string) {
	link := remote.currentRoomLink()
	if link == "" {
		return
	}
	if remote.hostsMeta == nil {
		remote.hostsMeta = make(map[string]recentHost)
	}
	meta := remote.hostsMeta[link]
	if remote.info.ComputePort != 0 || meta.ComputePort == 0 {
		meta.ComputePort = computePort(remote.info.ComputePort)
	}
	if trimmed := strings.TrimSpace(hostName); trimmed != "" {
		meta.HostName = trimmed
	}
	if osKind := normalizeHostOS(rawOS, meta.HostName); osKind != "" {
		meta.OS = osKind
	}
	if trimmed := strings.TrimSpace(ip); trimmed != "" {
		meta.ConnectedIP = trimmed
	}
	if merged := mergeLocalIPs(meta.ConnectedIP, localIPs, meta.LocalIPs); len(merged) > 0 {
		meta.LocalIPs = merged
	}
	if recentHostEqual(remote.hostsMeta[link], meta) {
		return
	}
	remote.hostsMeta[link] = meta
	remote.syncIME()
	remote.syncWatch()
	if remote.window != nil {
		data, _ := json.Marshal(remote.hostsMeta)
		go mygo.Secrets.Set("mobile-recent-meta", data)
	}
}

func (remote *app) disconnect() {
	if j := remote.share(); j.active() {
		j.ownDial = false
		remote.interruptShare()
	}
	remote.cancelLANPairRequest()
	remote.cancelStandbyMic(true)
	remote.generation++
	if remote.retry != nil {
		remote.retry.Stop()
		remote.retry = nil
	}
	remote.resetBackoff()
	remote.directHint = directTarget{}
	remote.discoveredHint = directTarget{}
	remote.reconnecting, remote.blackout, remote.muted = false, false, false
	remote.resetPeer()
	remote.hostMenuOpen = false
	remote.connected, remote.connecting, remote.settings = false, false, false
	remote.syncHostState()
	remote.syncVolumeControl()
	remote.syncPower()
	remote.status = ""
	remote.refresh()
}

func (remote *app) resetPeer() {
	remote.shares.remoteState = false
	remote.cancelStandbyMic(true)
	if remote.peer != nil {
		remote.packJob(packJob{op: "disconnect", peer: remote.peer.pack})
	}
	remote.dismissKeyboard()
	remote.clearModifiers()
	remote.desktop.clearSavedViewport()
	remote.closeScreen()
	remote.desktop.resetSession()
	remote.releaseBackspace()
	remote.clearDropQueue()
	remote.finishTransfer("")
	remote.cleanupVoice()
	remote.pendingStop = false
	now := time.Now()
	if remote.now != nil {
		now = remote.now()
	}
	remote.pad.release(now, true)
	remote.pad.velocity = point{}
	remote.pad.smoothVel = point{}
	remote.pad.travelDist = 0
	remote.pad.scrollVelocity = point{}
	remote.pad.released = time.Time{}
	remote.pad.threeFingerDragDisabled = false
	remote.pad.doubleTapDragDisabled = false
	remote.pad.apps = nil
	remote.remoteEnabled, remote.remoteAccessibility, remote.appSwitcher = false, false, false
	remote.pad.SystemSwitcherSupported = false
	remote.syncVolumeControl()
	remote.resetVolumeHUD()
	remote.resetTouchBarAndMirror()
	remote.control = event{}
	remote.caption = event{}
	remote.captionAnim.reset()
	remote.bumpCaption()
	remote.disarmMic()
	remote.lock()
	remote.closeCamera()
	if remote.cancel != nil {
		remote.cancel()
		remote.cancel = nil
	}
	remote.info, remote.cluster, remote.peer = event{}, event{}, nil
	remote.edge = ""
	remote.pad.residual = point{}
	remote.pad.screen = point{1920, 1080}
}

func (remote *app) autoPair(pair func()) {
	raw := strings.TrimSpace(remote.link.Peek())
	if remote.connected || remote.connecting || remote.reconnecting || raw == remote.lastAutoRaw {
		return
	}
	if _, err := parsePairing(raw); err != nil {
		remote.lastAutoRaw = ""
		return
	}
	remote.lastAutoRaw = raw
	pair()
}

func (remote *app) loadStoredHosts(get func(string) ([]byte, error)) bool {
	if get == nil {
		return false
	}
	recentOK := false
	if data, err := get("mobile-recent"); err == nil {
		if json.Unmarshal(data, &remote.recent) == nil {
			recentOK = true
		}
	} else if errors.Is(err, mygo.ErrSecretNotFound) {
		remote.recent = nil
		recentOK = true
	}
	metaOK := false
	if data, err := get("mobile-recent-meta"); err == nil {
		if json.Unmarshal(data, &remote.hostsMeta) == nil {
			metaOK = true
		}
	} else if errors.Is(err, mygo.ErrSecretNotFound) {
		remote.hostsMeta = nil
		metaOK = true
	}
	return recentOK && metaOK
}

func (remote *app) discoveredDirectForCode(code string) directTarget {
	if code == "" || len(remote.lan.devices) == 0 {
		return directTarget{}
	}
	rid := watchRouteID(computeToken(code))
	if rid == "" {
		return directTarget{}
	}
	var ips []string
	port := 0
	for _, dev := range remote.lan.devices {
		if !strings.EqualFold(strings.TrimSpace(dev.RID), rid) {
			continue
		}
		ips = append(ips, dev.IPs...)
		if port == 0 && dev.Port >= 1 && dev.Port <= 65535 {
			port = dev.Port
		}
	}
	if len(ips) == 0 {
		return directTarget{}
	}
	return directTarget{
		IPs:  mergeLocalIPs("", ips, nil),
		Port: port,
	}
}

func buildDirectTarget(room pairing, extra directTarget, meta recentHost, hasMeta bool, discovered directTarget) directTarget {
	return buildDirectTargetWithPreferred(room, extra, meta, hasMeta, discovered, "")
}

func buildDirectTargetWithPreferred(room pairing, extra directTarget, meta recentHost, hasMeta bool, discovered directTarget, preferredIP string) directTarget {
	var merged []string
	seen := make(map[string]struct{}, 8)
	addIP := func(raw string) {
		ip := net.ParseIP(strings.TrimSpace(raw))
		if ip == nil || !localIP(ip) {
			return
		}
		canon := ip.String()
		if _, dup := seen[canon]; dup {
			return
		}
		seen[canon] = struct{}{}
		merged = append(merged, canon)
	}
	if preferredIP != "" {
		addIP(preferredIP)
	}
	for _, ip := range room.lanIPs {
		addIP(ip)
	}
	for _, ip := range extra.IPs {
		addIP(ip)
	}
	if hasMeta {
		addIP(meta.ConnectedIP)
		for _, ip := range meta.LocalIPs {
			addIP(ip)
		}
	}
	for _, ip := range discovered.IPs {
		addIP(ip)
	}
	// Prefer the freshly probed fastest bestIP over stale historical meta.ConnectedIP.
	hasPreferred := false
	if preferredIP != "" {
		if pref := net.ParseIP(strings.TrimSpace(preferredIP)); pref != nil && localIP(pref) {
			canon := pref.String()
			if idx := slices.Index(merged, canon); idx > 0 {
				copy(merged[1:idx+1], merged[:idx])
				merged[0] = canon
			}
			hasPreferred = len(merged) > 0 && merged[0] == canon
		}
	}
	// Otherwise, if the previously successful IP is already present among the
	// authoritative QR/extra targets, promote it to index 0.
	if !hasPreferred && hasMeta && meta.ConnectedIP != "" {
		if pref := net.ParseIP(strings.TrimSpace(meta.ConnectedIP)); pref != nil && localIP(pref) {
			canon := pref.String()
			inAuthoritative := slices.ContainsFunc(room.lanIPs, func(s string) bool {
				p := net.ParseIP(strings.TrimSpace(s))
				return p != nil && p.String() == canon
			}) || slices.ContainsFunc(extra.IPs, func(s string) bool {
				p := net.ParseIP(strings.TrimSpace(s))
				return p != nil && p.String() == canon
			})
			if inAuthoritative {
				if idx := slices.Index(merged, canon); idx > 0 {
					copy(merged[1:idx+1], merged[:idx])
					merged[0] = canon
				}
			}
		}
	}
	if len(merged) > 6 {
		merged = merged[:6]
	}
	if len(merged) == 0 {
		return directTarget{}
	}
	port := 0
	switch {
	case room.lanPort >= 1 && room.lanPort <= 65535:
		port = room.lanPort
	case extra.Port >= 1 && extra.Port <= 65535:
		port = extra.Port
	case hasMeta && meta.ComputePort >= 1 && meta.ComputePort <= 65535:
		port = meta.ComputePort
	case discovered.Port >= 1 && discovered.Port <= 65535:
		port = discovered.Port
	}
	return directTarget{IPs: merged, Port: computePort(port)}
}

func (remote *app) applyDiscoveredBestIPs(found map[string]hostRoute) bool {
	if len(found) == 0 || len(remote.recent) == 0 {
		return false
	}
	changed := false
	for link, route := range found {
		if !route.online || route.bestIP == "" || !slices.Contains(remote.recent, link) {
			continue
		}
		ip := net.ParseIP(strings.TrimSpace(route.bestIP))
		if ip == nil || !localIP(ip) {
			continue
		}
		canon := ip.String()
		if remote.hostsMeta == nil {
			remote.hostsMeta = make(map[string]recentHost)
		}
		meta := remote.hostsMeta[link]
		if meta.ConnectedIP == canon {
			continue
		}
		meta.ConnectedIP = canon
		meta.LocalIPs = mergeLocalIPs(canon, nil, meta.LocalIPs)
		remote.hostsMeta[link] = meta
		changed = true
	}
	if changed && remote.window != nil {
		data, _ := json.Marshal(remote.hostsMeta)
		go mygo.Secrets.Set("mobile-recent-meta", data)
	}
	return changed
}

func (remote *app) resolveDirectTarget(room pairing) directTarget {
	link := room.canonicalLink()
	var meta recentHost
	var hasMeta bool
	if remote.hostsMeta != nil {
		meta, hasMeta = remote.hostsMeta[link]
	}
	preferredIP := ""
	if route, ok := remote.found[link]; ok && route.online && route.bestIP != "" {
		preferredIP = route.bestIP
	}
	return buildDirectTargetWithPreferred(room, remote.directHint, meta, hasMeta, remote.discoveredHint, preferredIP)
}

func (remote *app) openPairing(raw string) {
	remote.openPairingWithDirect(raw, directTarget{})
}

func (remote *app) openPairingWithDirect(raw string, hint directTarget) {
	remote.closeCamera()
	room, err := parsePairing(raw)
	if err != nil {
		remote.stopLANDiscovery()
		remote.lan.guideHost = ""
		remote.status = err.Error()
		remote.refresh()
		return
	}
	discovered := remote.discoveredDirectForCode(room.code)
	remote.stopLANDiscovery()
	remote.lan.guideHost = ""
	remote.link.Set(room.canonicalLink())
	if room.sameRoom(remote.room) && (remote.connected || remote.connecting) && !remote.reconnecting {
		remote.hostMenuOpen = false
		remote.refresh()
		return
	}
	remote.startPairing(room, hint, discovered)
}

func (remote *app) pair() {
	room, err := parsePairing(remote.link.Peek())
	if err != nil {
		remote.stopLANDiscovery()
		remote.status = err.Error()
		remote.refresh()
		return
	}
	discovered := remote.discoveredDirectForCode(room.code)
	remote.stopLANDiscovery()
	remote.link.Set(room.canonicalLink())
	remote.startPairing(room, directTarget{}, discovered)
}

func (remote *app) startPairing(room pairing, hint, discovered directTarget) {
	remote.lan.guideHost = ""
	remote.disconnect()
	remote.manualPair = false
	remote.versions = requirements{}
	remote.room = room
	remote.directHint = hint
	remote.discoveredHint = discovered
	remote.userDisconnected = false
	remote.connecting = true
	remote.syncPower()
	remote.dial()
}

func (remote *app) dial() {
	if remote.retry != nil {
		remote.retry.Stop()
		remote.retry = nil
	}
	remote.generation++
	room := remote.room
	direct := remote.resolveDirectTarget(room)
	remote.lastDirect = direct
	remote.refresh()
	if remote.window == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	remote.cancel = cancel
	generation := remote.generation
	post := func(change func()) {
		remote.window.Update(func() {
			if generation == remote.generation {
				change()
			}
		})
	}
	if !remote.reconnecting {
		go func() {
			versions := checkVersions(ctx, http.DefaultClient, room.origin)
			post(func() { remote.versions = versions; remote.refresh() })
		}()
	}
	go func() {
		err := connect(ctx, room, direct, func(message event) {
			switch message.Type {
			case "ime-frame":
				post(func() {
					if remote.peer != nil {
						job := message.pack
						job.peer = remote.peer.pack
						remote.packJob(job)
					}
				})
			case "screen-cursor":
				post(func() {
					remote.receive(message)
				})
			case "share-channel", "share-result", "screen-state", "host-info", "cluster-state", "cluster-switch", "apps", "remote-state", "app-switch-state", "modifiers-state", "volume-state", "remote-error", "control-state", "caption", "mute", "file-result", "touchbar-state", "input-mirror-state", "clipboard-sync", "clipboard-history":
				post(func() {
					remote.receive(message)
					if message.Type == "control-state" || message.Type == "host-info" {
						remote.syncHostState()
					}
					if message.Type != "caption" && message.Type != "volume-state" && message.Type != "touchbar-state" && message.Type != "input-mirror-state" && message.Type != "clipboard-sync" && message.Type != "clipboard-history" {
						remote.refresh()
					}
				})
			}
		}, func(peer *client) {
			post(func() {
				if !remote.connected {
					link := room.origin + "/m#" + room.code
					if remote.hostsMeta == nil {
						remote.hostsMeta = make(map[string]recentHost)
					}
					meta := remote.hostsMeta[link]
					meta.LastConnectedAt = unixMillis(remote.now())
					remote.hostsMeta[link] = meta
					remote.remember(link)
				}
				remote.peer, remote.connected, remote.connecting = peer, true, false
				if remote.control.Type == "" {
					remote.desktop.awaitingControlState = true
				}
				remote.syncIME()
				remote.syncHostState()
				remote.packRefresh(false)
				remote.resetBackoff()
				remote.reconnecting, remote.status = false, ""
				remote.advanceShare()
				remote.refresh()
				remote.lastActivity = remote.now()
				remote.syncStandbyMicTimer()
				remote.syncPower()
				remote.setMuted(remote.muted)
				remote.syncMic()
				remote.syncVolumeControl()
				go mygo.Native("remoteinput").Call(ctx, "observe", nil, nil)
			})
		})
		post(func() { remote.failed(err); remote.refresh() })
	}()
}

func (remote *app) receive(message event) {
	defer remote.advanceShare()
	switch message.Type {
	case "screen-cursor":
		if message.Cursor != nil {
			cur := &remote.desktop.cursor
			prevHas := cur.HasRemote
			prevRX, prevRY := cur.RemoteX, cur.RemoteY
			prevPX, prevPY := cur.PredX, cur.PredY
			prevDisplay := cur.DisplayID
			cur.applyRemote(*message.Cursor, remote.now())
			remoteMoved := prevHas && (prevDisplay != cur.DisplayID || math.Hypot(cur.RemoteX-prevRX, cur.RemoteY-prevRY) > cursorFollowDeadzone)
			predMoved := prevHas && (cur.PredX != prevPX || cur.PredY != prevPY)
			pinching := remote.twoFinger.isPinching() || remote.desktop.pinchIdleCancel != nil
			if remote.desktop.open && remote.desktop.viewScale > viewportPanThreshold && cur.HasRemote && !pinching {
				if remoteMoved {
					remote.desktop.followCursor = true
				}
				if remote.desktop.followCursor && (remoteMoved || predMoved || !prevHas) {
					remote.desktop.keepCursorInComfortBox(remote.vpadStageRect(), cur.PredX, cur.PredY)
				}
			}
			if remote.desktop.surface != nil {
				remote.desktop.surface.Repaint()
			}
		}
	case "screen-state":
		remote.updateScreen(message.screenState)
	case "control-state":
		remote.desktop.awaitingControlState = false
		if !message.IsController {
			prevState := remote.desktop.state
			prevState.Active = false
			remote.dismissKeyboard()
			remote.closeScreen()
			remote.desktop.resetSession()
			remote.desktop.state = prevState
		}
		remote.updateControl(message, remote.now())
		if message.IsController && !remote.shareVisible() {
			remote.maybeAutoOpenScreen()
		}
	case "caption":
		if !remote.hasControl() {
			return
		}
		before := remote.voiceControls()
		remote.pendingStart = false
		if message.Phase != "listening" || message.RejectedAction != "" {
			remote.pendingStop = false
			remote.localVoice = false
			remote.resetVoiceLevel()
		}
		if isCaptionStreaming(message.Phase) {
			remote.starting = false
		}
		remote.caption = message
		if remote.handset != nil {
			// A rejected start can replay an existing desktop recording.
			if message.RejectedAction == "start" && remote.handset.automatic {
				remote.handset.ended()
				remote.handset.vibrate("cancel")
				remote.refresh()
			}
			if message.RejectedAction != "" {
				remote.handset.awaitingResult = false
			}
			remote.handset.caption(message.Phase)
		}
		now := remote.now()
		remote.captionAnim.receive(message, now)
		if remote.desktop.open && isCaptionTerminal(message.Phase) {
			remote.captionAnim.hideAt = now.Add(1500 * time.Millisecond)
		}
		remote.bumpCaption()
		if remote.captionLoop != nil {
			remote.captionLoop.Start()
		}
		remote.syncLiveActivity()
		if before != remote.voiceControls() {
			remote.refresh()
		}
	case "mute":
		remote.setMuted(message.Muted)
	case "share-result":
		remote.shareResult(message)
	case "file-result":
		remote.shareResult(message)
		if message.ID != "" && message.ID == remote.transferID {
			if message.OK {
				remote.finishTransferWithVisual("已发送到电脑", message.AttachedVisual)
			} else {
				remote.finishTransfer("发送失败，请检查电脑端远控权限")
			}
		}
	case "host-info":
		message.ComputePort = computePort(message.ComputePort)
		remote.info = message
		ip := message.ConnectedIP
		if ip == "" && len(message.LocalIPs) > 0 {
			ip = message.LocalIPs[0]
		}
		remote.rememberHostMeta(message.HostName, message.HostOS, ip, message.LocalIPs)
		proto := 0
		if n, err := message.ProtocolVersion.Int64(); err == nil && n > 0 {
			proto = int(n)
		}
		remote.syncHostVersionMeta(remote.currentRoomLink(), message.AppVersion, proto, message.UpdateReadyVersion)
		if shouldSyncPowerOnHostInfo(runtime.GOOS, remote.prefs) {
			remote.syncPower()
		}
	case "cluster-state":
		if remote.cluster.ActiveHostID != "" && remote.cluster.ActiveHostID != message.ActiveHostID {
			remote.interruptShare()
			remote.dismissKeyboard()
			remote.clearModifiers()
			remote.closeScreen()
			remote.desktop.resetSession()
			remote.resetVolumeHUD()
			remote.resetTouchBarAndMirror()
		}
		arrange(message.Hosts)
		remote.cluster = message
		remote.clusterRevision++
		for _, item := range message.Hosts {
			if item.ID == message.ActiveHostID {
				remote.rememberHostMeta(remote.info.HostName, item.OS, remote.info.ConnectedIP, remote.info.LocalIPs)
				break
			}
		}
		if !message.Enabled || len(message.Hosts) < 2 {
			remote.lock()
		}
	case "cluster-switch":
		if remote.share() != nil {
			remote.interruptShare()
			return
		}
		remote.dismissKeyboard()
		remote.clearModifiers()
		remote.closeScreen()
		remote.desktop.resetSession()
		remote.resetVolumeHUD()
		remote.resetTouchBarAndMirror()
		remote.pad.cancelThreeFingerDrag(remote.now())
		if remote.pad.SystemSwitcherActive || remote.pad.switching || remote.pad.SwitchCancelActive {
			remote.pad.cancelSystemSwitch(false)
		}
		remote.pad.haptic.Light()
		remote.cluster.ActiveHostID = message.ToHostID
		remote.edge = message.Edge
		if remote.edge == "" {
			var from, to float64
			for _, item := range remote.cluster.Hosts {
				if item.ID == message.FromHostID {
					from = item.X
				}
				if item.ID == message.ToHostID {
					to = item.X
				}
			}
			remote.edge = "right"
			if from > to {
				remote.edge = "left"
			}
		}
		remote.transition = time.Time{}
		remote.impact = true
		if remote.padLoop != nil {
			remote.padLoop.Start()
		}
	case "apps":
		if !remote.pad.switching {
			remote.pad.apps = message.Items
		}
	case "remote-state":
		remote.shares.remoteState = true
		remote.remoteEnabled = message.Enabled
		remote.remoteAccessibility = message.Accessibility
		threeFingerDrag := true
		if message.ThreeFingerDrag != nil {
			threeFingerDrag = *message.ThreeFingerDrag
		}
		doubleTapDrag := true
		if message.DoubleTapDrag != nil {
			doubleTapDrag = *message.DoubleTapDrag
		}
		wasDragging := remote.pad.dragging || remote.pad.threeFingerDragging
		remote.pad.setDragOptions(threeFingerDrag, doubleTapDrag, remote.now())
		if !message.Enabled || !message.Accessibility {
			remote.pad.release(remote.now(), true)
		}
		if wasDragging && !remote.pad.dragging && !remote.pad.threeFingerDragging && remote.padLoop != nil {
			remote.padLoop.Start()
		}
		supported := message.AppSwitcher && message.Enabled && message.Accessibility
		remote.appSwitcher = supported
		remote.pad.SystemSwitcherSupported = supported
		if !supported && (remote.pad.SystemSwitcherActive || remote.pad.SwitchCancelActive) {
			remote.pad.cancelSystemSwitch(true)
			if remote.padLoop != nil {
				remote.padLoop.Start()
			}
		}
		if !message.Enabled {
			remote.resetVolumeHUD()
		}
		remote.syncVolumeControl()
	case "volume-state":
		if message.VolumeLevel != nil {
			remote.receiveVolumeState(*message.VolumeLevel, message.Muted)
		}
	case "app-switch-state":
		wasActive := remote.pad.SystemSwitcherActive || remote.pad.switching
		ended := remote.pad.handleSwitchState(message.SwitchID, message.SwitchState, message.Reason)
		if message.SwitchState == "error" && (ended || wasActive) {
			switch message.Reason {
			case "busy":
				remote.status = "应用切换正忙，请稍后再试"
			case "permission_required":
				remote.status = "请在电脑授予辅助功能权限"
			default:
				remote.status = "系统切应用暂不可用"
			}
		}
		if (wasActive || ended) && !remote.pad.SystemSwitcherActive && remote.padLoop != nil {
			remote.padLoop.Start()
		}
	case "modifiers-state":
		remote.applyRemoteModifiersState(message.Modifiers)
	case "touchbar-state":
		remote.receiveTouchBarState(message.TouchBar)
	case "input-mirror-state":
		remote.receiveInputMirrorState(message.InputMirror)
	case "clipboard-sync":
		remote.receiveClipboardSync(message.ClipboardSync)
	case "clipboard-history":
		remote.receiveClipboardHistory(message.ClipboardHistory)
	case "remote-error":
		if message.Code == "screen_permission_required" {
			if remote.desktop.open {
				remote.screenFailure(message.Code)
			}
			return
		}
		if message.Code == "screen_unavailable" || message.Code == "screen_not_ready" {
			if remote.desktop.open {
				remote.handleRecoverableScreenError(message.Code)
			}
			return
		}
		if remote.handleRemoteInputSecurityError(message.Code) {
			return
		}
		remote.status = "电脑端未执行，请检查远控权限"
		if message.Code == "not_controller" {
			remote.control.Type = "control-state"
			remote.control.IsController = false
			remote.updateControl(remote.control, remote.now())
			remote.status = "当前未持有控制权，请点击请求控制"
		}
	}
	size := point{remote.info.ScreenWidth, remote.info.ScreenHeight}
	for _, item := range remote.cluster.Hosts {
		if remote.cluster.Enabled && item.ID == remote.cluster.ActiveHostID && item.Width > 0 && item.Height > 0 {
			size = point{item.Width, item.Height}
		}
	}
	if size.x <= 0 || size.y <= 0 {
		size = point{1920, 1080}
	}
	remote.pad.screen = size
}

func (remote *app) lock() {
	if remote.stopSensors != nil {
		remote.stopSensors()
		remote.stopSensors = nil
	}
	remote.motion = pointing{}
}

func (remote *app) toggleMotion() {
	defer remote.refresh()
	if remote.motion.enabled {
		remote.lock()
		return
	}
	remote.motion.enabled = true
	remote.status = ""
	if remote.window == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	remote.stopSensors = cancel
	go func() {
		var stops []func()
		defer func() {
			for _, stop := range stops {
				stop()
			}
		}()
		for _, kind := range []sensors.Sensor{sensors.Accelerometer, sensors.Gyroscope} {
			stop, err := sensors.Watch(ctx, kind, 20*time.Millisecond, func(reading sensors.Reading) {
				if ctx.Err() != nil {
					return
				}
				if kind == sensors.Accelerometer {
					remote.motion.gravity(reading)
					return
				}
				remote.motion.rotate(reading)
				if id := remote.motion.target(remote.cluster.Hosts, remote.cluster.ActiveHostID, reading.Time); id != "" {
					remote.switchHost(id, "sensor")
				}
				if remote.padLoop != nil {
					remote.padLoop.Start()
				}
			})
			if err != nil {
				remote.window.Update(func() {
					if ctx.Err() == nil {
						remote.lock()
						remote.status = "传感器不可用，请手动切换"
						remote.refresh()
					}
				})
				return
			}
			stops = append(stops, stop)
		}
		<-ctx.Done()
	}()
}

func (remote *app) switchHost(id, reason string) {
	if remote.share() != nil {
		return
	}
	if id != "" && id != remote.cluster.ActiveHostID {
		remote.dismissKeyboard()
		remote.releaseModifiers()
		remote.pad.cancelThreeFingerDrag(remote.now())
		if remote.pad.SystemSwitcherActive || remote.pad.switching || remote.pad.SwitchCancelActive {
			remote.pad.cancelSystemSwitch(true)
		}
		remote.pad.send(command{Type: "switch-host", HostID: id, Reason: reason})
	}
}

func (remote *app) closeCamera() {
	if j := remote.share(); j != nil {
		j.scanning = false
	}
	if remote.scanner != nil {
		remote.scanner.Destroy()
		remote.scanner = nil
	}
}

func (remote *app) scan() {
	remote.stopLANDiscovery()
	if remote.scanPending {
		return
	}
	if remote.window == nil {
		remote.showCamera(false)
		return
	}
	remote.scanPending = true
	generation := remote.generation
	go func() {
		status, err := permissionflow.Request(context.Background(), permissionflow.Camera)
		remote.window.Update(func() {
			remote.scanPending = false
			if remote.generation == generation {
				remote.showCamera(err == nil && status == permissionflow.Granted)
			}
		})
	}()
}

func (remote *app) showCamera(authorized bool) {
	if authorized {
		scanner, err := camera.New(remote.window, camera.Options{OnCode: func(code camera.Code) {
			if remote.scanner == nil {
				return
			}
			remote.openPairing(code.Text)
		}})
		if err == nil {
			remote.scanner = scanner
			remote.status = ""
			remote.refresh()
			return
		}
	}
	if j := remote.share(); j != nil {
		j.scanning = false
	}
	remote.status = "相机不可用，请粘贴链接或房间码"
	remote.refresh()
}

type voiceView struct{ recording, starting, busy, skip, cancellable bool }

func (remote *app) voiceControls() voiceView {
	phase := remote.caption.Phase
	return voiceView{
		recording:   !remote.pendingStop && (remote.pendingStart || phase == "listening"),
		starting:    remote.starting,
		busy:        remote.pendingStop || (isCaptionStreaming(phase) && phase != "listening"),
		skip:        phase == "polishing" && remote.caption.CanSkipPolish,
		cancellable: phase == "polishing" || phase == "transcribing",
	}
}

func (remote *app) startVoice() {
	if remote.shareVisible() {
		return
	}
	if state := remote.voiceControls(); state.recording || state.busy {
		return
	}
	if !remote.connected || remote.muted || !remote.hasControl() {
		if remote.connected && !remote.reconnecting && !remote.muted && !remote.hasControl() {
			remote.noteVoiceActivity()
		}
		remote.refresh()
		return
	}
	remote.syncMic()
	if remote.window != nil && !remote.micLive {
		wasStarting := remote.starting
		remote.starting = remote.wantMic()
		if remote.starting && !wasStarting {
			remote.voiceTapAt = remote.now()
			// Optimistic haptic feedback on tap while mic opens asynchronously.
			remote.pad.haptic.Light()
		}
		remote.refresh()
		return
	}
	wasStarting := remote.starting
	remote.starting = false
	remote.voiceTapAt = time.Time{}
	remote.pendingStart = remote.pad.send(command{Type: "dictation", Action: "start"})
	remote.localVoice = remote.pendingStart
	if remote.pendingStart && !wasStarting {
		remote.pad.haptic.Light()
	}
	remote.refresh()
}

func (remote *app) resumeVoice() {
	if remote.starting && remote.acceptPCM() && remote.micLive {
		remote.startVoice()
	}
}

func (remote *app) bumpCaption() {
	if remote.captionTick != nil {
		remote.captionTick.Set(remote.captionTick.Peek() + 1)
	}
}

func (remote *app) bumpUpdate() {
	if remote.updateTick != nil {
		remote.updateTick.Set(remote.updateTick.Peek() + 1)
	}
	remote.refresh()
}

func (remote *app) isUpdateAutoCheckBlocked() bool {
	if remote.micLive || remote.micOpening || remote.starting || remote.pendingStart {
		return true
	}
	return remote.desktop.open
}

func (remote *app) wantMic() bool {
	return (!remote.backgrounded || remote.prefs.KeepAlive) && remote.connected && !remote.reconnecting && remote.peer != nil && !remote.muted && remote.hasControl() && !remote.isStandbyMicOff() && remote.window != nil
}

// A valid native frame is stronger evidence than a delayed micState event.
func (remote *app) acceptPCM() bool {
	return remote.micAuthorized && remote.micCancel != nil && remote.wantMic()
}

// Queue on the UI thread so a late stop cannot overtake the next start.
func (remote *app) queueMic(op func()) {
	previous := remote.micDone
	done := make(chan struct{})
	remote.micDone = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		op()
	}()
}

func (remote *app) syncMic() {
	if remote.wantMic() {
		remote.armMic()
		return
	}
	if remote.micLive || remote.micOpening || remote.micCancel != nil {
		remote.disarmMic()
	}
}

func (remote *app) armMic() {
	if remote.window == nil || remote.micLive || remote.micOpening {
		return
	}
	if remote.micCancel != nil {
		remote.micCancel()
	}
	remote.micOpening = true
	remote.micReason = "opening"
	ctx, cancel := context.WithCancel(context.Background())
	remote.micCancel = cancel
	remote.queueMic(func() {
		if ctx.Err() != nil {
			return
		}
		status, err := permissionflow.Request(ctx, permissionflow.Microphone)
		plugin := mygo.Native("remoteinput")
		ok := err == nil && status == permissionflow.Granted && ctx.Err() == nil
		if ok {
			remote.window.Update(func() {
				if ctx.Err() == nil {
					remote.micAuthorized = true
				}
			})
			ok = ctx.Err() == nil && plugin.Call(context.Background(), "start", nil, nil) == nil
		}
		if remote.window == nil {
			return
		}
		remote.window.Update(func() {
			if ctx.Err() != nil {
				return
			}
			remote.micOpening = false
			if !ok {
				remote.micLive, remote.micAuthorized, remote.starting = false, false, false
				remote.voiceTapAt = time.Time{}
				remote.micCancel = nil
				cancel()
				remote.micReason = "interrupted"
				if err == nil && status != permissionflow.Granted {
					remote.micReason = "denied"
				}
				remote.status = "无法打开麦克风，还不能说话"
				remote.refresh()
			}
		})
	})
}

func (remote *app) disarmMic() {
	if remote.micCancel != nil {
		remote.micCancel()
		remote.micCancel = nil
	}
	remote.micOpening, remote.micAuthorized, remote.starting = false, false, false
	remote.micLive = false
	if remote.window != nil {
		remote.queueMic(func() { _ = mygo.Native("remoteinput").Call(context.Background(), "stop", nil, nil) })
	}
}

func (remote *app) handleMicState(raw []byte) bool {
	var payload struct {
		Ready    bool   `json:"ready"`
		Reason   string `json:"reason"`
		Silenced bool   `json:"silenced"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	if !remote.acceptPCM() {
		return false
	}
	ready := payload.Ready && !payload.Silenced
	reason := strings.TrimSpace(payload.Reason)
	if ready {
		reason = ""
	} else if payload.Silenced && reason == "" {
		reason = "silenced"
	}
	prevLive := remote.micLive
	prevReason := remote.micReason
	remote.micLive = ready
	if ready {
		remote.micReason = ""
		if !remote.voiceTapAt.IsZero() {
			logConn("mic timing: event=micLive elapsed=%dms", remote.now().Sub(remote.voiceTapAt).Milliseconds())
			remote.voiceTapAt = time.Time{}
		}
		remote.resumeVoice()
	} else if reason != "" {
		remote.micReason = reason
	}
	if prevLive != remote.micLive || prevReason != remote.micReason {
		logConn("mic state changed: live=%t reason=%s", remote.micLive, remote.micReason)
	}
	remote.refresh()
	return true
}

func (remote *app) maybeResumeMicOnForeground(goos string, call func(method string)) {
	if goos != "android" || call == nil {
		return
	}
	if remote.connected && !remote.reconnecting && remote.wantMic() && remote.micCancel != nil && !remote.micOpening {
		call("resumeMic")
	}
}

func (remote *app) micBlockedText() string {
	if !remote.connected || remote.reconnecting {
		return ""
	}
	if remote.muted {
		return "已静音，还不能说话"
	}
	if !remote.hasControl() {
		return "还不能说话 · 当前不由这台手机控制"
	}
	if remote.micLive || remote.window == nil {
		return ""
	}
	switch remote.micReason {
	case "opening":
		return "正在打开麦克风，还不能说话"
	case "interrupted", "locked":
		return "还不能说话 · 麦克风已关闭"
	case "silenced":
		return "还不能说话 · 麦克风被系统静音"
	case "denied":
		return "还不能说话 · 请允许麦克风"
	default:
		return "还不能说话 · 麦克风未打开"
	}
}

func (remote *app) stopVoice(action string) {
	remote.starting = false
	remote.voiceTapAt = time.Time{}
	remote.resetVoiceLevel()
	if remote.hasControl() && remote.voiceControls().recording && remote.pad.send(command{Type: "dictation", Action: action}) {
		remote.pendingStop = true
		remote.pendingStart = false
		remote.localVoice = false
		if action != "cancel" {
			remote.pad.haptic.Success()
		}
	}
	remote.refresh()
}

func (remote *app) cleanupVoice() {
	remote.starting = false
	remote.voiceTapAt = time.Time{}
	remote.resetVoiceLevel()
	if remote.localVoice && remote.hasControl() {
		remote.stopVoice("cancel")
	}
	remote.pendingStart = false
	remote.localVoice = false
}

const (
	mobileWaveFloorDB        = -48.0
	mobileWaveGamma          = 1.25
	mobileWaveAGCDefaultPeak = float32(0.10)
	mobileWaveAGCMinPeak     = float32(0.045)
	mobileWaveAGCMaxPeak     = float32(0.45)
	mobileWaveAGCNoiseGate   = float32(0.004)
	mobileWaveAGCRefPeak     = float32(0.18)
	mobileWaveAGCMaxGain     = float32(4.0)
	mobileWaveAGCAttack      = float32(0.55)
	mobileWaveAGCDecay       = float32(0.18)
	mobileWaveAGCKneeWidth   = float32(0.006)
)

// mobileWaveformAGC maintains a smooth visual envelope for the mobile button
// waveform so un-AGC'd Android speech (0.02–0.05 RMS) and iPhone speech
// (0.10–0.20 RMS) animate at balanced bar heights while room noise stays calm
// and handset.audioLevel keeps receiving the untouched linear level.
type mobileWaveformAGC struct {
	peak float32
}

func (a *mobileWaveformAGC) reset() {
	a.peak = mobileWaveAGCDefaultPeak
}

func (a *mobileWaveformAGC) ensureInit() {
	if a.peak <= 0 {
		a.peak = mobileWaveAGCDefaultPeak
	}
}

func (a *mobileWaveformAGC) process(rms float32) float32 {
	a.ensureInit()
	if rms != rms || rms <= mobileWaveAGCNoiseGate {
		return 0
	}
	target := rms
	if target < mobileWaveAGCMinPeak {
		target = mobileWaveAGCMinPeak
	}
	if target > mobileWaveAGCMaxPeak {
		target = mobileWaveAGCMaxPeak
	}
	alpha := mobileWaveAGCDecay
	if target > a.peak {
		alpha = mobileWaveAGCAttack
	}
	a.peak += (target - a.peak) * alpha
	if a.peak < mobileWaveAGCMinPeak {
		a.peak = mobileWaveAGCMinPeak
	}
	if a.peak > mobileWaveAGCMaxPeak {
		a.peak = mobileWaveAGCMaxPeak
	}
	g := mobileWaveAGCRefPeak / a.peak
	if g < 1.0 {
		g = 1.0
	}
	if g > mobileWaveAGCMaxGain {
		g = mobileWaveAGCMaxGain
	}
	knee := (rms - mobileWaveAGCNoiseGate) / mobileWaveAGCKneeWidth
	if knee < 0 {
		knee = 0
	} else if knee > 1 {
		knee = 1
	}
	effGain := 1.0 + (g-1.0)*knee
	return displayMobileWaveformLevel(rms * effGain)
}

func displayMobileWaveformLevel(raw float32) float32 {
	if raw != raw || raw <= 0 {
		return 0
	}
	if raw > 1 {
		raw = 1
	}
	db := 20.0 * math.Log10(float64(raw))
	if db <= mobileWaveFloorDB {
		return 0
	}
	norm := (db - mobileWaveFloorDB) / (-mobileWaveFloorDB)
	if norm < 0 {
		return 0
	}
	if norm > 1 {
		return 1
	}
	out := math.Pow(norm, mobileWaveGamma)
	if out > 1 {
		return 1
	}
	return float32(out)
}

func samplePCMRMS(pcm []byte) float64 {
	samples := len(pcm) / 2
	if samples == 0 {
		return 0
	}
	var sum float64
	for i := range samples {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i*2:]))) / 32768.0
		sum += v * v
	}
	return math.Sqrt(sum / float64(samples))
}

func samplePCMLevel(pcm []byte) float32 {
	rms := samplePCMRMS(pcm)
	if rms == 0 {
		return 0
	}
	// Boost quiet mobile speech into a responsive 0..1 visual range.
	level := rms * 4.5
	if level > 1 {
		level = 1
	}
	return float32(level)
}

func (remote *app) updateVoiceLevel(pcm []byte) {
	now := remote.now()
	rms := samplePCMRMS(pcm)
	linearLevel := rms * 4.5
	if linearLevel > 1 {
		linearLevel = 1
	}
	if remote.handset != nil {
		// Preserve untouched linear min(1, rms*4.5) for Raise-to-Speak detection.
		remote.handset.audioLevel(float32(linearLevel), now)
	}
	if remote.voiceLevel == nil {
		return
	}
	if !remote.voiceLevelAt.IsZero() && now.Sub(remote.voiceLevelAt) < 60*time.Millisecond {
		return
	}
	remote.voiceLevelAt = now
	remote.voiceLevel.Set(remote.voiceAGC.process(float32(rms)))
}

func (remote *app) resetVoiceLevel() {
	remote.voiceLevelAt = time.Time{}
	remote.voiceAGC.reset()
	if remote.voiceLevel != nil && remote.voiceLevel.Peek() != 0 {
		remote.voiceLevel.Set(0)
	}
}
