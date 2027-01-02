package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

// PhoneMicService is the direct, LAN-only phone microphone control surface
// injected into MainViewOptions. It may be nil when disabled or in headless tests.
type PhoneMicService interface {
	Connect(deviceID string) error
	Disconnect()
	Snapshot() domain.PhoneMicState
	Watch(context.Context) <-chan struct{}
	SetMuted(bool) error
}

type phoneMicRotator interface {
	Rotate() error
}

type phoneAccess interface {
	PhoneDevices() []phonemic.Device
	ApproveDevice(string) error
	RemoveDevice(string) error
}

type phoneDiscovery interface {
	NearbyDevices() []phonemic.NearbyDevice
	DiscoveryActive() bool
	SetDiscoveryActive(bool)
}

type phonePairApprover interface {
	PendingPairRequests() []phonemic.PendingPairRequest
	ApprovePairRequest(string) error
	RejectPairRequest(string) error
}

func pairRequestsEqual(a, b []phonemic.PendingPairRequest) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].RequestID != b[i].RequestID ||
			a[i].DeviceID != b[i].DeviceID ||
			a[i].DeviceName != b[i].DeviceName ||
			a[i].Platform != b[i].Platform ||
			a[i].IP != b[i].IP ||
			!a[i].CreatedAt.Equal(b[i].CreatedAt) ||
			!a[i].ExpiresAt.Equal(b[i].ExpiresAt) {
			return false
		}
	}
	return true
}

func nearbyDevicesEqual(a, b []phonemic.NearbyDevice) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Name != b[i].Name ||
			a[i].Platform != b[i].Platform ||
			a[i].Role != b[i].Role ||
			a[i].Port != b[i].Port ||
			a[i].Channel != b[i].Channel ||
			a[i].RID != b[i].RID ||
			a[i].Verified != b[i].Verified ||
			!slices.Equal(a[i].Addresses, b[i].Addresses) {
			return false
		}
	}
	return true
}

func (s *appState) refreshPhoneState() {
	previous := s.phoneState.Peek()
	st := s.opts.PhoneMic.Snapshot()
	s.phoneState.Set(st)
	if st.ControllerDeviceID != previous.ControllerDeviceID || st.ControllerName != previous.ControllerName {
		s.refreshAudioDevices()
	}
	if s.snap.Peek().Settings.OnboardingComplete && st.ControllerDeviceID != previous.ControllerDeviceID {
		next := s.snap.Peek().Settings
		switch {
		case st.Connected && st.ControllerDeviceID != "" && next.AudioDeviceID != phonemic.DeviceID:
			next.AudioDeviceID = phonemic.DeviceID
			s.updateSettings(next, nil)
		case !st.Connected && next.AudioDeviceID == phonemic.DeviceID:
			// A disconnected phone cannot record. Return to automatic selection.
			next.AudioDeviceID = ""
			s.updateSettings(next, nil)
		}
	}
	if access, ok := s.opts.PhoneMic.(phoneAccess); ok {
		s.phoneDevices.Set(access.PhoneDevices())
	}
}

type phoneScreenStopper interface {
	StopScreenShare()
}

func (s *appState) watchPhoneMic() {
	if s.opts.PhoneMic == nil {
		return
	}
	events := s.opts.PhoneMic.Watch(s.ctx)
	s.post(s.refreshPhoneState)
	if events == nil {
		return
	}
	go func() {
		for {
			select {
			case <-s.ctx.Done():
				return
			case _, ok := <-events:
				if !ok {
					return
				}
				s.post(func() {
					if !s.phoneBusy.Peek() {
						s.refreshPhoneState()
					}
				})
			}
		}
	}()
}

func (s *appState) phoneAction(errorKey string, run func() error) {
	if s.opts.PhoneMic == nil || s.phoneBusy.Peek() {
		return
	}
	s.phoneBusy.Set(true)
	s.runAsync(func() {
		err := run()
		s.post(func() {
			s.refreshPhoneState()
			s.phoneBusy.Set(false)
			if err != nil && errorKey != "" {
				s.toastError(s.TPeek(errorKey))
			}
		})
	})
}

func formatPhoneMicHostInfo(st domain.PhoneMicState) string {
	host := strings.TrimSpace(st.HostName)
	var ips []string
	for _, ip := range st.LocalIPs {
		if trimmed := strings.TrimSpace(ip); trimmed != "" {
			ips = append(ips, trimmed)
		}
	}
	var parts []string
	if host != "" {
		parts = append(parts, host)
	}
	if len(ips) > 0 {
		parts = append(parts, strings.Join(ips, ", "))
	}
	return strings.Join(parts, " · ")
}

func formatPhoneScreenCodec(codec string) string {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case string(domain.ScreenCodecHEVC):
		return "HEVC"
	case string(domain.ScreenCodecH264):
		return "H.264"
	default:
		return strings.ToUpper(strings.TrimSpace(codec))
	}
}

func formatPhoneScreenInfo(st domain.PhoneMicState, devMode bool) string {
	if buildinfo.IsRelease() && !devMode {
		return ""
	}
	var parts []string
	if codec := formatPhoneScreenCodec(st.ScreenCodec); codec != "" {
		parts = append(parts, codec)
	}
	if st.ScreenWidth > 0 && st.ScreenHeight > 0 {
		parts = append(parts, fmt.Sprintf("%d×%d", st.ScreenWidth, st.ScreenHeight))
	}
	if st.ScreenFPS > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", st.ScreenFPS))
	}
	return strings.Join(parts, " · ")
}

func (s *appState) connectPhoneMic() {
	s.phoneAction("phoneMic.connectError", func() error {
		return s.opts.PhoneMic.Connect("")
	})
}

func (s *appState) phoneMicRotator() (phoneMicRotator, bool) {
	if s.opts.PhoneMic == nil {
		return nil, false
	}
	rotator, ok := s.opts.PhoneMic.(phoneMicRotator)
	return rotator, ok
}

func (s *appState) rotatePhoneMic() {
	rotator, ok := s.phoneMicRotator()
	if !ok {
		return
	}
	s.phoneAction("phoneMic.connectError", func() error {
		return rotator.Rotate()
	})
}

func (s *appState) phoneScreenStopper() (phoneScreenStopper, bool) {
	if s.opts.PhoneMic == nil {
		return nil, false
	}
	stopper, ok := s.opts.PhoneMic.(phoneScreenStopper)
	return stopper, ok
}

func (s *appState) stopPhoneScreenShare() {
	stopper, ok := s.phoneScreenStopper()
	if !ok {
		return
	}
	s.phoneAction("", func() error {
		stopper.StopScreenShare()
		return nil
	})
}

func (s *appState) disconnectPhoneMic() {
	s.phoneAction("", func() error {
		s.opts.PhoneMic.Disconnect()
		return nil
	})
}

func (s *appState) setPhoneMicMuted(muted bool) {
	s.phoneAction("phoneMic.controlError", func() error {
		return s.opts.PhoneMic.SetMuted(muted)
	})
}

func audioDeviceName(s *appState, lang domain.Language, device domain.AudioDevice) string {
	if device.Remote {
		return t(s.tr, lang, "phoneMic.title")
	}
	return device.Name
}

var (
	qrCardShadows = []style.BoxShadow{
		{X: 0, Y: 1, Blur: 3, Spread: 0, Color: style.LightDark(style.RGBA(15, 23, 42, 0.06), style.RGBA(0, 0, 0, 0.25))},
	}

	qrCardHoverShadows = []style.BoxShadow{
		{X: 0, Y: 4, Blur: 14, Spread: -1, Color: style.LightDark(style.RGBA(37, 99, 235, 0.16), style.RGBA(59, 130, 246, 0.28))},
		{X: 0, Y: 2, Blur: 6, Spread: 0, Color: style.LightDark(style.RGBA(15, 23, 42, 0.08), style.RGBA(0, 0, 0, 0.35))},
	}

	qrDialogShadows = []style.BoxShadow{
		{X: 0, Y: 1, Blur: 0, Spread: 0, Color: style.LightDark(style.RGBA(255, 255, 255, 0.90), style.RGBA(255, 255, 255, 0.08)), Inset: true},
		{X: 0, Y: 18, Blur: 48, Spread: -8, Color: style.LightDark(style.RGBA(15, 23, 42, 0.22), style.RGBA(0, 0, 0, 0.60))},
	}
)

// renderPhoneMicPanel renders the direct LAN phone microphone card for Home
// (smartly collapsed when a local mic is present and no phone is connected)
// and Settings.
func renderPhoneMicPanel(s *appState, lang domain.Language, alwaysExpanded bool, qrExpanded *mygoui.Signal[bool]) {
	if s.opts.PhoneMic == nil {
		return
	}
	icons := getIcons()
	msg := func(key string, args ...any) string { return t(s.tr, lang, "phoneMic."+key, args...) }
	_, canRotate := s.phoneMicRotator()
	discovery, hasDiscovery := s.opts.PhoneMic.(phoneDiscovery)
	pairApprover, hasPairApprover := s.opts.PhoneMic.(phonePairApprover)

	initialDiscoveryActive := false
	var initialNearby []phonemic.NearbyDevice
	if hasDiscovery {
		initialDiscoveryActive = discovery.DiscoveryActive()
		initialNearby = discovery.NearbyDevices()
	}
	var initialPairRequests []phonemic.PendingPairRequest
	if hasPairApprover {
		initialPairRequests = pairApprover.PendingPairRequests()
	}
	discoveryActive := mygoui.NewSignal(initialDiscoveryActive)
	nearbyDevices := mygoui.NewSignalFunc(initialNearby, nearbyDevicesEqual)
	pairRequests := mygoui.NewSignalFunc(initialPairRequests, pairRequestsEqual)
	if hasDiscovery || hasPairApprover {
		panelCtx, cancelPanel := context.WithCancel(s.ctx)
		mygoui.OnCleanup(func() {
			cancelPanel()
			if hasDiscovery && discovery.DiscoveryActive() {
				discovery.SetDiscoveryActive(false)
			}
		})
		if events := s.opts.PhoneMic.Watch(panelCtx); events != nil {
			go func() {
				for {
					select {
					case <-panelCtx.Done():
						return
					case _, ok := <-events:
						if !ok {
							return
						}
						s.post(func() {
							if panelCtx.Err() != nil {
								return
							}
							if hasDiscovery {
								discoveryActive.Set(discovery.DiscoveryActive())
								nearbyDevices.Set(discovery.NearbyDevices())
							}
							if hasPairApprover {
								pairRequests.Set(pairApprover.PendingPairRequests())
							}
						})
					}
				}
			}()
		}
	}

	hasLocalMic := mygoui.NewMemo(func() bool {
		for _, device := range s.audioDevs.Get() {
			if !device.Remote && !device.Virtual {
				return true
			}
		}
		return false
	})
	expanded := mygoui.NewSignal(alwaysExpanded)
	remoteAllowed := mygoui.NewSignal(!s.snap.Peek().Settings.DisablePhoneRemote)
	mygoui.Watch(func() bool {
		return !s.snap.Get().Settings.DisablePhoneRemote
	}, func(enabled, _ bool) {
		if remoteAllowed.Peek() != enabled {
			remoteAllowed.Set(enabled)
		}
	})
	initialTrackpad := s.snap.Peek().Settings.PhoneTrackpad.Normalized()
	threeFingerDrag := mygoui.NewSignal(initialTrackpad.ThreeFingerDragEnabled())
	doubleTapDrag := mygoui.NewSignal(initialTrackpad.DoubleTapDragEnabled())
	mygoui.Watch(func() domain.RemoteTrackpadSettings {
		return s.snap.Get().Settings.PhoneTrackpad.Normalized()
	}, func(cfg, _ domain.RemoteTrackpadSettings) {
		if want := cfg.ThreeFingerDragEnabled(); threeFingerDrag.Peek() != want {
			threeFingerDrag.Set(want)
		}
		if want := cfg.DoubleTapDragEnabled(); doubleTapDrag.Peek() != want {
			doubleTapDrag.Set(want)
		}
	})
	touchBarEnabled := mygoui.NewSignal(!s.snap.Peek().Settings.TouchBar.Disabled)
	mygoui.Watch(func() bool {
		return !s.snap.Get().Settings.TouchBar.Disabled
	}, func(enabled, _ bool) {
		if touchBarEnabled.Peek() != enabled {
			touchBarEnabled.Set(enabled)
		}
	})
	clipboardSyncIdx := mygoui.NewSignal(clipboardSyncModeIndex(s.snap.Peek().Settings.ClipboardSync.Normalized().Mode))
	mygoui.Watch(func() domain.ClipboardSyncMode {
		return s.snap.Get().Settings.ClipboardSync.Normalized().Mode
	}, func(mode, _ domain.ClipboardSyncMode) {
		if want := clipboardSyncModeIndex(mode); clipboardSyncIdx.Peek() != want {
			clipboardSyncIdx.Set(want)
		}
	})
	watchChange(clipboardSyncIdx.Get, func(idx int) {
		mode := clipboardSyncModeAt(idx)
		if s.snap.Peek().Settings.ClipboardSync.Normalized().Mode == mode {
			return
		}
		s.setClipboardSyncMode(mode, func() {
			clipboardSyncIdx.Set(clipboardSyncModeIndex(s.snap.Peek().Settings.ClipboardSync.Normalized().Mode))
		})
	})
	mygoui.Watch(func() bool {
		st := s.phoneState.Get()
		return st.Invite == ""
	}, func(shouldClose, _ bool) {
		if shouldClose && qrExpanded.Peek() {
			qrExpanded.Set(false)
		}
	})

	renderPhoneMicQRDialog(s, msg, qrExpanded)
	advanced := mygoui.NewSignal(false)
	confirm := mygoui.NewSignal(false)
	if canRotate {
		mygoui.AlertDialog(confirm, msg("refreshQR"), msg("resetWarning"),
			mygoui.AlertButton{Label: t(s.tr, lang, "common.cancel")},
			mygoui.AlertButton{Label: msg("confirmReset"), Destructive: true, OnClick: s.rotatePhoneMic})
	}

	shouldShowBody := func() bool {
		if alwaysExpanded || expanded.Get() || !hasLocalMic.Get() || discoveryActive.Get() {
			return true
		}
		if hasPairApprover && len(pairRequests.Get()) > 0 {
			return true
		}
		for _, device := range s.phoneDevices.Get() {
			if device.Status == phonemic.Pending {
				return true
			}
		}
		st := s.phoneState.Get()
		return st.Connected || st.ScreenSharing || st.ErrorKey != ""
	}

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		// Card header: Icon + Title + LAN Security Badge + Local Host Info + Status + Optional Collapse Toggle
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
		).Children(func() {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(10),
				style.Grow(1),
				style.Width(0),
				style.Wrap(true),
			).Children(func() {
				mygoui.Box().Style(
					style.Width(34),
					style.Height(34),
					style.Radius(10),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
					style.Dynamic(func() style.Attr {
						tone := toneAccent
						if s.phoneState.Get().Connected {
							tone = toneSuccess
						}
						fg, bg := toneColors(mygoui.Current().Theme().Dark, tone)
						return style.Of(style.Background(bg), style.TextColor(fg))
					}),
				).Children(func() {
					mygoui.Icon(icons.phone).Style(style.Width(17), style.Height(17))
				})

				mygoui.Column().Style(style.Gap(3)).Children(func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						mygoui.Text(msg("title")).Style(style.FontSize(14), style.FontWeight(style.Semibold))

						// Direct LAN security badge
						mygoui.Row().Style(
							pillBadgeBaseStyle,
							style.Dynamic(func() style.Attr {
								fg, bg := toneColors(mygoui.Current().Theme().Dark, toneSuccess)
								return style.Of(style.Background(bg), style.TextColor(fg))
							}),
						).Children(func() {
							mygoui.Icon(icons.shield).Style(style.Width(11), style.Height(11))
							mygoui.Text(msg("lanBadge")).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.NoWrap(true))
						})
					})

					// Local host name & LAN IP info (e.g. "本机：elm.local · 192.168.1.10")
					mygoui.Show(func() bool { return formatPhoneMicHostInfo(s.phoneState.Get()) != "" }, func() {
						mygoui.Text(func() string {
							return msg("localHost", formatPhoneMicHostInfo(s.phoneState.Get()))
						}).Style(style.FontSize(11.5), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
					})
				})
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
				reactiveStatusBadge(func() string {
					st := s.phoneState.Get()
					switch {
					case st.Connected:
						return msg("connected")
					case st.Opening:
						return msg("opening")
					case st.Waiting || st.Invite != "":
						return msg("waiting")
					default:
						return msg("offline")
					}
				}, func() badgeTone {
					st := s.phoneState.Get()
					switch {
					case st.Connected:
						return toneSuccess
					case st.Opening || st.Waiting || st.Invite != "":
						return toneAccent
					default:
						return toneNeutral
					}
				})

				mygoui.Show(func() bool { return s.phoneState.Get().Connected }, func() {
					reactiveStatusBadge(func() string {
						if !s.snap.Get().Settings.DisablePhoneRemote {
							return msg("remoteOn")
						}
						return msg("remotePaused")
					}, func() badgeTone {
						if !s.snap.Get().Settings.DisablePhoneRemote {
							return toneSuccess
						}
						return toneWarning
					})
				})

				if !alwaysExpanded {
					mygoui.Show(func() bool {
						return hasLocalMic.Get() && !s.phoneState.Get().Connected
					}, func() {
						mygoui.Button(func() string {
							if expanded.Get() {
								return msg("hide")
							}
							return msg("show")
						}).Label(func() string {
							if expanded.Get() {
								return msg("hide")
							}
							return msg("show")
						}).Style(style.Padding(4, 10)).OnClick(func() {
							next := !expanded.Peek()
							expanded.Set(next)
							if !next && hasDiscovery && discovery.DiscoveryActive() {
								discovery.SetDiscoveryActive(false)
								discoveryActive.Set(false)
								nearbyDevices.Set(nil)
							}
						})
					})
				}
			})
		})

		mygoui.Show(shouldShowBody, func() {
			if hasPairApprover {
				renderPhonePairRequests(s, msg, pairApprover, pairRequests)
			}

			mygoui.Show(func() bool { return s.phoneState.Get().ScreenSharing }, func() {
				renderPhoneScreenSharingBanner(s, msg)
			})

			mygoui.Show(func() bool { return s.phoneState.Get().Connected }, func() {
				renderPhoneMicConnected(s, lang, msg)
			})
			mygoui.Show(func() bool { return s.phoneState.Get().Invite != "" }, func() {
				renderPhoneMicInvite(s, msg, func() { qrExpanded.Set(true) })
			}, func() {
				mygoui.Show(func() bool { return !s.phoneState.Get().Connected }, func() { renderPhoneMicDisconnected(s, msg) })
			})

			if hasDiscovery {
				renderPhoneDiscoverySection(s, msg, discovery, discoveryActive, nearbyDevices)
			}

			if access, ok := s.opts.PhoneMic.(phoneAccess); ok {
				renderPhoneDevices(s, msg, access, pairRequests)
			}
			if canRotate {
				mygoui.Show(func() bool { return s.phoneState.Get().Invite != "" }, func() {
					mygoui.Button(msg("advanced")).Label(msg("advanced")).OnClick(func() { advanced.Set(!advanced.Peek()) })
					mygoui.Show(advanced.Get, func() {
						mygoui.Row().Style(
							subtleCardStyle,
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Gap(12),
							style.Wrap(true),
						).Children(func() {
							mygoui.Text(msg("resetHint")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
							mygoui.Button(msg("refreshQR")).
								Label(msg("refreshQR")).
								Style(dangerButtonStyle, style.Padding(5, 10), style.NoShrink(true)).
								Disabled(s.phoneBusy.Get).
								OnClick(func() { confirm.Set(true) })
						})
					})
				})
			}
			renderPhoneMicRemoteSection(s, msg, remoteAllowed, threeFingerDrag, doubleTapDrag, touchBarEnabled, clipboardSyncIdx)

			mygoui.Show(func() bool { return s.phoneState.Get().ErrorKey != "" }, func() {
				mygoui.Row().Style(
					style.Padding(8, 12),
					style.Radius(8),
					style.BorderWidth(1),
					style.Dynamic(func() style.Attr {
						fg, bg := toneColors(mygoui.Current().Theme().Dark, toneDanger)
						return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.35)))
					}),
				).Children(func() {
					mygoui.Text(func() string {
						return t(s.tr, lang, s.phoneState.Get().ErrorKey)
					}).Style(
						style.FontSize(12),
						style.FontWeight(style.Medium),
						style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
					)
				})
			})
		})
	})
}

func renderPendingPairCard(
	s *appState,
	msg func(string, ...any) string,
	name string,
	source string,
	platformLabel string,
	platformTone badgeTone,
	hint string,
	onAllow func(),
	onDecline func(),
) {
	icons := getIcons()
	mygoui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Padding(12, 14),
		style.Radius(10),
		style.BorderWidth(1),
		style.Gap(12),
		style.Wrap(true),
		style.Dynamic(func() style.Attr {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, toneAccent)
			return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.35)))
		}),
	).Children(func() {
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(10),
			style.Grow(1),
			style.Width(0),
		).Children(func() {
			mygoui.Box().Style(
				style.Width(30),
				style.Height(30),
				style.Radius(8),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					fg, bg := toneColors(mygoui.Current().Theme().Dark, toneAccent)
					return style.Of(style.Background(bg), style.TextColor(fg))
				}),
			).Children(func() {
				mygoui.Icon(icons.phone).Style(style.Width(15), style.Height(15))
			})

			mygoui.Column().Style(style.Gap(3), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(6),
					style.Wrap(true),
				).Children(func() {
					mygoui.Text(msg("pairRequestTitle", name, source)).Style(
						style.FontSize(13),
						style.FontWeight(style.Semibold),
						style.TextColor(style.Palette.Text),
					)
					if platformLabel != "" {
						statusBadge(platformLabel, platformTone)
					}
				})
				mygoui.Text(hint).Style(
					style.FontSize(11.5),
					style.TextColor(style.Palette.TextMuted),
				)
			})
		})

		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(8),
			style.NoShrink(true),
		).Children(func() {
			mygoui.PrimaryButton(msg("pairRequestAllow")).
				Label(msg("pairRequestAllow")).
				Style(style.Padding(5, 12)).
				Disabled(s.phoneBusy.Get).
				OnClick(onAllow)
			mygoui.Button(msg("pairRequestDecline")).
				Label(msg("pairRequestDecline")).
				Style(style.Padding(5, 10)).
				Disabled(s.phoneBusy.Get).
				OnClick(onDecline)
		})
	})
}

func renderPhonePairRequests(
	s *appState,
	msg func(string, ...any) string,
	approver phonePairApprover,
	pairRequests *mygoui.Signal[[]phonemic.PendingPairRequest],
) {
	decide := func(req phonemic.PendingPairRequest, approve bool) {
		if s.phoneBusy.Peek() {
			return
		}
		name := strings.TrimSpace(req.DeviceName)
		if name == "" {
			name = req.DeviceID
		}
		s.phoneBusy.Set(true)
		s.runAsync(func() {
			var err error
			if approve {
				err = approver.ApprovePairRequest(req.RequestID)
			} else {
				err = approver.RejectPairRequest(req.RequestID)
			}
			next := approver.PendingPairRequests()
			s.post(func() {
				s.refreshPhoneState()
				pairRequests.Set(next)
				s.phoneBusy.Set(false)
				if err != nil {
					s.toastError(msg("pairRequestError"))
					return
				}
				s.markPairResolved(req.DeviceID)
				if approve {
					s.toast(msg("pairRequestApproved", name))
				} else {
					s.toast(msg("pairRequestRejected", name))
				}
			})
		})
	}

	mygoui.Show(func() bool { return len(pairRequests.Get()) > 0 }, func() {
		mygoui.Column().Style(style.Gap(8)).Children(func() {
			mygoui.For(pairRequests.Get, func(req phonemic.PendingPairRequest) string {
				return req.RequestID + "|" + req.DeviceName + "|" + req.IP
			}, func(req phonemic.PendingPairRequest) {
				name := strings.TrimSpace(req.DeviceName)
				if name == "" {
					name = req.DeviceID
				}
				platformLabel, platformTone := nearbyPlatformBadge(req.Platform, msg)
				source := strings.TrimSpace(req.IP)
				if source == "" {
					source = platformLabel
				}
				renderPendingPairCard(
					s, msg, name, source, platformLabel, platformTone, msg("pairRequestHint"),
					func() { decide(req, true) },
					func() { decide(req, false) },
				)
			})
		})
	})
}

func renderPhoneScreenSharingBanner(s *appState, msg func(string, ...any) string) {
	_, canStop := s.phoneScreenStopper()
	icons := getIcons()

	mygoui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Padding(10, 12),
		style.Radius(9),
		style.BorderWidth(1),
		style.Gap(10),
		style.Wrap(true),
		style.Dynamic(func() style.Attr {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, toneAccent)
			return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.35)))
		}),
	).Children(func() {
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(10),
			style.Grow(1),
			style.Width(0),
		).Children(func() {
			mygoui.Box().Style(
				style.Width(28),
				style.Height(28),
				style.Radius(8),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					fg, bg := toneColors(mygoui.Current().Theme().Dark, toneAccent)
					return style.Of(style.Background(bg), style.TextColor(fg))
				}),
			).Children(func() {
				mygoui.Icon(icons.screen).Style(style.Width(15), style.Height(15))
			})

			mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(msg("screenSharingTitle")).Style(
					style.FontSize(12.5),
					style.FontWeight(style.Semibold),
					style.TextColor(style.LightDark(lightTokens.Accent, darkTokens.Accent)),
				)
				mygoui.Text(func() string {
					if info := formatPhoneScreenInfo(s.phoneState.Get(), s.snap.Get().Settings.DevMode); info != "" {
						return msg("screenSharingDetail", info)
					}
					return msg("screenSharingFallback")
				}).Style(style.FontSize(11.5), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
			})
		})

		if canStop {
			mygoui.Button(msg("screenSharingStop")).
				Label(msg("screenSharingStop")).
				Style(dangerButtonStyle, style.Padding(5, 10), style.NoShrink(true)).
				Disabled(s.phoneBusy.Get).
				OnClick(s.stopPhoneScreenShare)
		}
	})
}

func clipboardSyncModeIndex(mode domain.ClipboardSyncMode) int {
	switch mode.Normalized() {
	case domain.ClipboardSyncAuto:
		return 1
	case domain.ClipboardSyncManual:
		return 2
	case domain.ClipboardSyncOff:
		return 3
	default:
		return 0
	}
}

func clipboardSyncModeAt(idx int) domain.ClipboardSyncMode {
	switch idx {
	case 1:
		return domain.ClipboardSyncAuto
	case 2:
		return domain.ClipboardSyncManual
	case 3:
		return domain.ClipboardSyncOff
	default:
		return domain.ClipboardSyncSmart
	}
}

func renderPhoneMicRemoteSection(
	s *appState,
	msg func(string, ...any) string,
	remoteAllowed *mygoui.Signal[bool],
	threeFingerDrag *mygoui.Signal[bool],
	doubleTapDrag *mygoui.Signal[bool],
	touchBarEnabled *mygoui.Signal[bool],
	clipboardSyncIdx *mygoui.Signal[int],
) {
	revertTrackpad := func() {
		cfg := s.snap.Peek().Settings.PhoneTrackpad.Normalized()
		threeFingerDrag.Set(cfg.ThreeFingerDragEnabled())
		doubleTapDrag.Set(cfg.DoubleTapDragEnabled())
	}
	revertTouchBar := func() {
		touchBarEnabled.Set(!s.snap.Peek().Settings.TouchBar.Disabled)
	}

	mygoui.Column().Style(style.Gap(8)).Children(func() {
		mygoui.Row().Style(
			subtleCardStyle,
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(12),
		).Children(func() {
			mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(msg("remoteTitle")).Style(style.FontSize(13), style.FontWeight(style.Medium))
				mygoui.Text(msg("remoteDesc")).Style(mutedTextStyle)
			})
			mygoui.Switch(remoteAllowed, "").
				Label(msg("remoteTitle")).
				OnChange(func() {
					s.setPhoneRemoteEnabled(remoteAllowed.Peek(), func() {
						remoteAllowed.Set(!s.snap.Peek().Settings.DisablePhoneRemote)
					})
				})
		})

		mygoui.Show(func() bool {
			return !s.snap.Get().Settings.DisablePhoneRemote &&
				s.permStatus.Get().Accessibility != domain.PermissionGranted
		}, func() {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Padding(10, 12),
				style.Radius(9),
				style.BorderWidth(1),
				style.Gap(10),
				style.Wrap(true),
				style.Dynamic(func() style.Attr {
					fg, bg := toneColors(mygoui.Current().Theme().Dark, toneWarning)
					return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.35)))
				}),
			).Children(func() {
				mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Text(msg("remoteAccessibilityTitle")).Style(
						style.FontSize(12.5),
						style.FontWeight(style.Semibold),
						style.TextColor(style.LightDark(lightTokens.Warning, darkTokens.Warning)),
					)
					mygoui.Text(msg("remoteAccessibilityHint")).Style(mutedTextStyle)
				})
				mygoui.Button(msg("remoteOpenSettings")).
					Label(msg("remoteOpenSettings")).
					Style(style.Padding(5, 10), style.NoShrink(true)).
					OnClick(func() { s.openPermissionSettings(domain.PermissionAccessibility) })
			})
		})

		mygoui.Show(func() bool {
			return !s.snap.Get().Settings.DisablePhoneRemote
		}, func() {
			mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
				mygoui.Column().Style(style.Gap(2)).Children(func() {
					mygoui.Text(msg("trackpadDragTitle")).Style(style.FontSize(13), style.FontWeight(style.Medium))
					mygoui.Text(msg("trackpadDragSyncHint")).Style(mutedTextStyle)
				})

				mygoui.Box().Style(
					style.Width(style.Fill),
					style.Height(1),
					style.Background(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
				)

				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(12),
				).Children(func() {
					mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
						mygoui.Text(msg("trackpadThreeFingerTitle")).Style(style.FontSize(13), style.FontWeight(style.Medium))
						mygoui.Text(msg("trackpadThreeFingerDesc")).Style(mutedTextStyle)
					})
					mygoui.Switch(threeFingerDrag, "").
						Label(msg("trackpadThreeFingerTitle")).
						OnChange(func() {
							s.setPhoneTrackpadDrag(threeFingerDrag.Peek(), doubleTapDrag.Peek(), revertTrackpad)
						})
				})

				mygoui.Box().Style(
					style.Width(style.Fill),
					style.Height(1),
					style.Background(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
				)

				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(12),
				).Children(func() {
					mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
						mygoui.Text(msg("trackpadDoubleTapTitle")).Style(style.FontSize(13), style.FontWeight(style.Medium))
						mygoui.Text(msg("trackpadDoubleTapDesc")).Style(mutedTextStyle)
					})
					mygoui.Switch(doubleTapDrag, "").
						Label(msg("trackpadDoubleTapTitle")).
						OnChange(func() {
							s.setPhoneTrackpadDrag(threeFingerDrag.Peek(), doubleTapDrag.Peek(), revertTrackpad)
						})
				})
			})

			mygoui.Row().Style(
				subtleCardStyle,
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(12),
			).Children(func() {
				mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Text(msg("touchBarTitle")).Style(style.FontSize(13), style.FontWeight(style.Medium))
					mygoui.Text(msg("touchBarDesc")).Style(mutedTextStyle)
				})
				mygoui.Switch(touchBarEnabled, "").
					Label(msg("touchBarTitle")).
					OnChange(func() {
						s.setTouchBarEnabled(touchBarEnabled.Peek(), revertTouchBar)
					})
			})

			mygoui.Column().Style(subtleCardStyle, style.Gap(8)).Children(func() {
				mygoui.Column().Style(style.Gap(2)).Children(func() {
					mygoui.Text(msg("clipboardSyncTitle")).Style(style.FontSize(13), style.FontWeight(style.Medium))
					mygoui.Text(msg("clipboardSyncDesc")).Style(mutedTextStyle)
				})
				mygoui.Segmented(
					clipboardSyncIdx,
					msg("clipboardSyncSmart"),
					msg("clipboardSyncAuto"),
					msg("clipboardSyncManual"),
					msg("clipboardSyncOff"),
				).FillEqually().Label(msg("clipboardSyncTitle"))
			})
		})
	})
}

func renderPhoneMicDisconnected(s *appState, msg func(string, ...any) string) {
	mygoui.Row().Style(
		subtleCardStyle,
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Gap(12),
		style.Wrap(true),
	).Children(func() {
		mygoui.Text(msg("disconnectedHint")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
		mygoui.PrimaryButton(msg("connect")).
			Label(msg("connect")).
			Style(style.NoShrink(true)).
			Disabled(s.phoneBusy.Get).
			OnClick(s.connectPhoneMic)
	})
}

func formatPhoneDeviceLabel(device phonemic.Device, msg func(string, ...any) string) string {
	name := device.DeviceName
	if device.DeviceID == phonemic.LegacyID {
		name = msg("legacy")
	} else if name == "" {
		name = device.DeviceID
	} else {
		if device.Status == phonemic.Pending {
			name += " · " + shortPhoneDeviceID(device.DeviceID, 8)
		} else {
			name += " · " + shortPhoneDeviceID(device.DeviceID, 4)
		}
	}
	if device.IP != "" {
		name += " · " + device.IP
	}
	return name
}

func shortPhoneDeviceID(id string, digits int) string {
	if len(id) <= digits {
		return id
	}
	return id[len(id)-digits:]
}

func renderPhoneDevices(s *appState, msg func(string, ...any) string, access phoneAccess, pairRequests *mygoui.Signal[[]phonemic.PendingPairRequest]) {
	visiblePending := func() []phonemic.Device {
		covered := make(map[string]struct{})
		if pairRequests != nil {
			for _, req := range pairRequests.Get() {
				covered[strings.TrimSpace(req.DeviceID)] = struct{}{}
			}
		}
		var pending []phonemic.Device
		for _, device := range s.phoneDevices.Get() {
			if device.Status != phonemic.Pending {
				continue
			}
			if _, dup := covered[strings.TrimSpace(device.DeviceID)]; dup {
				continue
			}
			pending = append(pending, device)
		}
		return pending
	}
	visibleAllowed := func() []phonemic.Device {
		var allowed []phonemic.Device
		for _, device := range s.phoneDevices.Get() {
			if device.Status == phonemic.Approved {
				allowed = append(allowed, device)
			}
		}
		return allowed
	}
	decideDevice := func(device phonemic.Device, approve bool) {
		if s.phoneBusy.Peek() {
			return
		}
		name := strings.TrimSpace(device.DeviceName)
		if name == "" {
			name = device.DeviceID
		}
		s.phoneBusy.Set(true)
		s.runAsync(func() {
			var err error
			if approve {
				err = access.ApproveDevice(device.DeviceID)
			} else {
				err = access.RemoveDevice(device.DeviceID)
			}
			s.post(func() {
				s.refreshPhoneState()
				s.phoneBusy.Set(false)
				if err != nil {
					s.toastError(s.TPeek("phoneMic.deviceError"))
					return
				}
				s.markPairResolved(device.DeviceID)
				if approve {
					s.toast(msg("pairRequestApproved", name))
				} else {
					s.toast(msg("pairRequestRejected", name))
				}
			})
		})
	}
	mygoui.Show(func() bool { return len(visiblePending()) > 0 }, func() {
		mygoui.Column().Style(style.Gap(8)).Children(func() {
			mygoui.For(visiblePending, func(device phonemic.Device) phonemic.Device { return device }, func(device phonemic.Device) {
				name := strings.TrimSpace(device.DeviceName)
				if device.DeviceID == phonemic.LegacyID {
					name = msg("legacy")
				} else if name == "" {
					name = device.DeviceID
				}
				source := strings.TrimSpace(device.IP)
				if source == "" {
					source = shortPhoneDeviceID(device.DeviceID, 8)
				}
				renderPendingPairCard(
					s, msg, name, source, "", toneAccent, msg("pending"),
					func() { decideDevice(device, true) },
					func() { decideDevice(device, false) },
				)
			})
		})
	})
	mygoui.Show(func() bool { return len(visibleAllowed()) > 0 }, func() {
		mygoui.Text(msg("devices")).Style(style.FontWeight(style.Semibold))
		mygoui.For(visibleAllowed, func(device phonemic.Device) phonemic.Device { return device }, func(device phonemic.Device) {
			mygoui.Row().Style(style.Align(style.Center), style.Wrap(true), style.Gap(8)).Children(func() {
				status := device.Status
				if device.Connected {
					status = "connected"
				}
				mygoui.Text(formatPhoneDeviceLabel(device, msg)+" · "+msg(status)).Style(mutedTextStyle, style.Grow(1), style.Width(0))
				mygoui.Button(msg("remove")).Label(msg("remove")).Disabled(s.phoneBusy.Get).OnClick(func() {
					s.phoneAction("phoneMic.deviceError", func() error {
						err := access.RemoveDevice(device.DeviceID)
						if err == nil {
							s.markPairResolved(device.DeviceID)
						}
						return err
					})
				})
			})
		})
	})
}

func renderPhoneMicInvite(s *appState, msg func(string, ...any) string, onEnlarge func()) {

	mygoui.Row().Style(
		subtleCardStyle,
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Padding(14, 16),
		style.Gap(18),
	).Children(func() {
		// Clickable high-contrast white rounded QR card with enlarge hint below
		mygoui.Column().Style(style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
			mygoui.ButtonBase().
				Label(msg("qr")).
				OnClick(onEnlarge).
				Style(
					style.Padding(10),
					style.Radius(12),
					style.Background(style.Hex("#FFFFFF")),
					style.BorderWidth(1),
					style.BorderColor(style.LightDark(style.RGBA(15, 23, 42, 0.08), style.RGBA(255, 255, 255, 0.14))),
					style.Shadow(qrCardShadows),
					style.Cursor(style.CursorPointer),
					mygoui.Animate(&mygoui.Transition{
						Animation: mygoui.Snappy,
						Colors:    true,
						Shadow:    true,
						Pose:      true,
					}),
					style.Hover(
						style.BorderColor(style.Palette.Accent.Alpha(0.60)),
						style.Shadow(qrCardHoverShadows),
						style.Scale(1.02),
					),
					style.Pressed(
						style.Scale(0.98),
					),
				).
				Children(func() {
					renderPhoneQR(s, "", 136)
				})

			mygoui.Text(msg("clickToEnlarge")).Style(
				style.FontSize(11),
				style.FontWeight(style.Medium),
				style.TextColor(style.Palette.TextMuted),
			)
		})

		mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(12), style.Align(style.Start), style.Justify(style.Center)).Children(func() {
			mygoui.Text(msg("scanHint")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.PrimaryButton(msg("copy")).
					Label(msg("copy")).
					OnClick(func() { s.copyText(s.phoneState.Peek().Invite) })
				mygoui.Show(func() bool { return !s.phoneState.Get().Connected }, func() {
					mygoui.Button(msg("stop")).
						Label(msg("stop")).
						Style(style.Padding(5, 10)).
						Disabled(s.phoneBusy.Get).
						OnClick(s.disconnectPhoneMic)
				})
			})
		})
	})
}

func renderPhoneMicQRDialog(
	s *appState,
	msg func(string, ...any) string,
	qrExpanded *mygoui.Signal[bool],
) {
	icons := getIcons()

	mygoui.DialogBase(qrExpanded, func(backdrop, panel mygoui.Element) {
		backdrop.Style(
			style.Padding(24),
			style.Background(style.RGBA(0, 0, 0, 0.54)),
		)
		panel.Label(msg("zoomTitle")).Style(
			style.Width(406),
			style.MaxWidth(style.Fill),
			style.Padding(20, 24),
			style.Gap(16),
			style.Radius(18),
			style.BorderWidth(1),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.Shadow(qrDialogShadows),
			style.Align(style.Center),
			mygoui.Animate(&mygoui.Transition{
				Animation: mygoui.Snappy,
				Opacity:   true,
				Pose:      true,
			}),
			style.Enter(style.Scale(0.92), style.Opacity(0)),
			style.Exit(style.Scale(0.95), style.Opacity(0)),
		)

		// Top header: title + optional local host info + close button
		mygoui.Row().Style(
			style.Width(style.Fill),
			style.Direction(style.Horizontal),
			style.Align(style.Start),
			style.Justify(style.SpaceBetween),
			style.Gap(12),
		).Children(func() {
			mygoui.Column().Style(style.Gap(3), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(msg("zoomTitle")).Style(
					style.FontSize(16),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
				)
				mygoui.Show(func() bool { return formatPhoneMicHostInfo(s.phoneState.Get()) != "" }, func() {
					mygoui.Text(func() string {
						return msg("localHost", formatPhoneMicHostInfo(s.phoneState.Get()))
					}).Style(
						style.FontSize(12),
						style.FontFeatures("tnum"),
						style.TextColor(style.Palette.TextMuted),
					)
				})
			})

			mygoui.ButtonBase().
				Label(msg("closeQR")).
				OnClick(func() { qrExpanded.Set(false) }).
				Style(
					style.Width(30),
					style.Height(30),
					style.Radius(15),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
					style.Background(style.LightDark(style.RGBA(15, 23, 42, 0.05), style.RGBA(255, 255, 255, 0.08))),
					style.TextColor(style.Palette.TextMuted),
					style.Cursor(style.CursorPointer),
					style.Hover(
						style.Background(style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(255, 255, 255, 0.14))),
						style.TextColor(style.Palette.Text),
					),
					style.Pressed(style.Scale(0.94)),
				).
				Children(func() {
					mygoui.Icon(icons.close).Style(style.Width(14), style.Height(14))
				})
		})

		// Middle: pure white rounded quiet-zone frame around 320x320 QR code
		mygoui.Box().Style(
			style.Padding(18),
			style.Radius(16),
			style.Background(style.Hex("#FFFFFF")),
			style.BorderWidth(1),
			style.BorderColor(style.LightDark(style.RGBA(15, 23, 42, 0.08), style.RGBA(255, 255, 255, 0.14))),
			style.NoShrink(true),
		).Children(func() {
			renderPhoneQR(s, "", 320)
		})

		// Bottom: compact action row + subtle dismiss hint
		mygoui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Gap(10),
				style.Wrap(true),
			).Children(func() {
				mygoui.PrimaryButton(msg("copy")).
					Label(msg("copy")).
					OnClick(func() { s.copyText(s.phoneState.Peek().Invite) })
			})

			mygoui.Text(msg("zoomHint")).Style(
				style.FontSize(11.5),
				style.TextColor(style.Palette.TextMuted),
				style.TextAlign(style.Center),
			)
		})
	})
}

func phoneQRMatrix(s *appState) *mygoui.Memo[[][]bool] {
	return mygoui.NewMemoFunc(func() [][]bool { return s.phoneState.Get().QR }, func(a, b [][]bool) bool { return slices.EqualFunc(a, b, slices.Equal[[]bool]) })
}

func renderPhoneQR(s *appState, label string, size float32) {
	box := mygoui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	if label != "" {
		box.Label(label)
	}
	qr := phoneQRMatrix(s)
	mygoui.Effect(func() {
		_ = qr.Get()
		box.Repaint()
	})
	box.Draw(func(p *mygoui.Painter, rect mygoui.Rect) {
		p.Fill(rect, style.Hex("#FFFFFF"), 0)
		matrix := s.phoneState.Peek().QR
		if len(matrix) == 0 {
			return
		}
		// The button already provides a white margin. Use the spare quiet
		// modules for a larger integer pixel pitch on small onboarding codes.
		inset := 0
		if size <= trialQRSize && len(matrix) >= 29 && !slices.Contains(matrix[0], true) && len(matrix[4]) > 4 && matrix[4][4] {
			matrix = matrix[4 : len(matrix)-4]
			inset = 4
		}
		cell := float32(math.Floor(float64(min(rect.W, rect.H) / float32(len(matrix)))))
		if cell < 1 {
			cell = 1
		}
		qrSize := cell * float32(len(matrix))
		x := float32(math.Floor(float64(rect.X + (rect.W-qrSize)/2)))
		y := float32(math.Floor(float64(rect.Y + (rect.H-qrSize)/2)))
		ink := style.Hex("#0F172A")
		for row, modules := range matrix {
			for col, dark := range modules {
				if dark {
					p.Fill(mygoui.Rect{X: x + float32(col-inset)*cell, Y: y + float32(row)*cell, W: cell, H: cell}, ink, 0)
				}
			}
		}
	})
}

func renderPhoneMicConnected(
	s *appState,
	lang domain.Language,
	msg func(string, ...any) string,
) {
	selected := mygoui.NewMemo(func() bool {
		devices := s.audioDevs.Get()
		id := s.snap.Get().Settings.AudioDeviceID
		for _, device := range devices {
			if device.Remote && (device.ID == id || (id == "" && device.Default)) {
				return true
			}
		}
		return false
	})

	mygoui.Column().Style(subtleCardStyle, style.Padding(12, 14), style.Gap(10)).Children(func() {
		mygoui.Text(func() string {
			st := s.phoneState.Get()
			name := st.ControllerName
			if name == "" {
				name = msg("title")
			}
			return msg("controller", name, st.ConnectedCount)
		}).Style(style.FontWeight(style.Medium))
		// Peer LAN IP + Stats row
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
			style.Wrap(true),
		).Children(func() {
			mygoui.Show(func() bool { return strings.TrimSpace(s.phoneState.Get().PeerIP) != "" }, func() {
				reactiveStatusBadge(func() string {
					return msg("peerIp", s.phoneState.Get().PeerIP)
				}, func() badgeTone { return toneInfo })
			})

			mygoui.Text(func() string {
				st := s.phoneState.Get()
				return msg("stats", st.Rate, st.Packets, int(math.Round(float64(st.Level)*100)))
			}).Style(style.FontSize(11.5), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
		})

		// Real-time 28-segment input level bar
		meterBox := mygoui.Box().
			Label(msg("inputLevel")).
			Style(
				style.Width(style.Fill),
				style.Height(24),
				style.Radius(7),
				style.Background(style.Palette.Surface),
				style.BorderWidth(1),
				style.BorderColor(style.Palette.Border),
			)
		mygoui.Effect(func() {
			_ = s.phoneState.Get().Level
			_ = s.phoneState.Get().Muted
			meterBox.Repaint()
		})
		meterBox.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			st := mygoui.Untrack(func() domain.PhoneMicState { return s.phoneState.Peek() })
			lvl := st.Level
			if st.Muted {
				lvl = 0
			}
			display := float32(math.Pow(float64(min(1, max(0, lvl))), 0.72))
			th := p.Theme()
			tk := TokensFor(th.Dark)
			const segs = 28
			gap := float32(3)
			padX := float32(8)
			padY := float32(5)
			availW := max(r.W-2*padX, 0)
			segW := max((availW-float32(segs-1)*gap)/float32(segs), 2)
			segH := max(r.H-2*padY, 4)
			lit := int(math.Round(float64(display) * segs))
			for i := 0; i < segs; i++ {
				col := th.Border
				if i < lit {
					switch {
					case i >= segs-4:
						col = tk.Danger
					case i >= segs-9:
						col = tk.Warning
					default:
						col = tk.Success
					}
				}
				x := r.X + padX + float32(i)*(segW+gap)
				p.Fill(mygoui.Rect{X: x, Y: r.Y + padY, W: segW, H: segH}, col, 2)
			}
		})

		// Action row: Use as Microphone / Active badge + Mute + Disconnect
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.Show(selected.Get, func() {
				statusBadge(msg("selected"), toneSuccess)
			}, func() {
				mygoui.PrimaryButton(msg("use")).
					Label(msg("use")).
					OnClick(func() {
						for _, device := range s.audioDevs.Peek() {
							if device.Remote {
								s.selectAudioDevice(device.ID, msg("title"))
								return
							}
						}
					})
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.Button(func() string {
					if s.phoneState.Get().Muted {
						return msg("unmute")
					}
					return msg("mute")
				}).
					Label(func() string {
						if s.phoneState.Get().Muted {
							return msg("unmute")
						}
						return msg("mute")
					}).
					Disabled(func() bool {
						return s.phoneBusy.Get() || !s.phoneState.Get().Control
					}).
					OnClick(func() {
						s.setPhoneMicMuted(!s.phoneState.Peek().Muted)
					})

				mygoui.Button(msg("disconnect")).
					Label(msg("disconnect")).
					Style(dangerButtonStyle).
					Disabled(s.phoneBusy.Get).
					OnClick(s.disconnectPhoneMic)
			})
		})
	})
}

func nearbyDeviceRenderKey(dev phonemic.NearbyDevice) string {
	return dev.ID + "|" + dev.Name + "|" + dev.Platform + "|" + dev.Role + "|" + strconv.Itoa(dev.Port) + "|" + strings.Join(dev.Addresses, ",")
}

func nearbyPlatformBadge(platform string, msg func(string, ...any) string) (string, badgeTone) {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "windows":
		return msg("nearbyPlatformWindows"), toneInfo
	case "ios":
		return msg("nearbyPlatformIOS"), toneSuccess
	case "android":
		return msg("nearbyPlatformAndroid"), toneSuccess
	default:
		return msg("nearbyPlatformMacOS"), toneAccent
	}
}

func formatNearbyDesktopPrimaryAddress(dev phonemic.NearbyDevice) string {
	if len(dev.Addresses) == 0 {
		return ""
	}
	if dev.Port > 0 {
		return net.JoinHostPort(dev.Addresses[0], strconv.Itoa(dev.Port))
	}
	return dev.Addresses[0]
}

func formatNearbyDesktopDisplay(dev phonemic.NearbyDevice, msg func(string, ...any) string) string {
	primary := formatNearbyDesktopPrimaryAddress(dev)
	if primary == "" {
		return msg("nearbyNoAddress")
	}
	if len(dev.Addresses) > 1 {
		return fmt.Sprintf("%s · +%d", primary, len(dev.Addresses)-1)
	}
	return primary
}

func formatNearbyMobileDisplay(dev phonemic.NearbyDevice, msg func(string, ...any) string) string {
	hint := msg("nearbyMobilePairHint")
	if len(dev.Addresses) > 0 && strings.TrimSpace(dev.Addresses[0]) != "" {
		return dev.Addresses[0] + " · " + hint
	}
	return hint
}

func renderPhoneDiscoverySection(
	s *appState,
	msg func(string, ...any) string,
	discovery phoneDiscovery,
	discoveryActive *mygoui.Signal[bool],
	nearbyDevices *mygoui.Signal[[]phonemic.NearbyDevice],
) {
	icons := getIcons()

	toggle := func(active bool) {
		discovery.SetDiscoveryActive(active)
		discoveryActive.Set(discovery.DiscoveryActive())
		nearbyDevices.Set(discovery.NearbyDevices())
	}

	mygoui.Column().Style(subtleCardStyle, style.Padding(12, 14), style.Gap(10)).Children(func() {
		// Header row: icon + title/description + scan/stop toggle
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(10),
				style.Grow(1),
				style.Width(0),
			).Children(func() {
				mygoui.Box().Style(
					style.Width(28),
					style.Height(28),
					style.Radius(8),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
					style.Dynamic(func() style.Attr {
						tone := toneNeutral
						if discoveryActive.Get() {
							tone = toneAccent
						}
						fg, bg := toneColors(mygoui.Current().Theme().Dark, tone)
						return style.Of(style.Background(bg), style.TextColor(fg))
					}),
				).Children(func() {
					mygoui.Icon(icons.globe).Style(style.Width(15), style.Height(15))
				})

				mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(6),
						style.Wrap(true),
					).Children(func() {
						mygoui.Text(msg("discoveryTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
						mygoui.Show(discoveryActive.Get, func() {
							statusBadge(msg("discoveryScanning"), toneAccent)
						})
						mygoui.Show(func() bool { return discoveryActive.Get() && len(nearbyDevices.Get()) > 0 }, func() {
							reactiveStatusBadge(func() string {
								return msg("discoveryCount", len(nearbyDevices.Get()))
							}, func() badgeTone { return toneNeutral })
						})
					})

					mygoui.Text(func() string {
						if discoveryActive.Get() {
							return msg("discoveryScanningHint")
						}
						return msg("discoveryDesc")
					}).Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
				})
			})

			mygoui.Row().Style(style.NoShrink(true)).Children(func() {
				mygoui.Show(discoveryActive.Get, func() {
					mygoui.Button(msg("discoveryStop")).
						Label(msg("discoveryStop")).
						Style(style.Padding(5, 12)).
						OnClick(func() { toggle(false) })
				}, func() {
					mygoui.Button(msg("discoveryStart")).
						Label(msg("discoveryStart")).
						Style(style.Padding(5, 12)).
						OnClick(func() { toggle(true) })
				})
			})
		})

		// Expanded discovery results area (only mounted while actively scanning)
		mygoui.Show(discoveryActive.Get, func() {
			mygoui.Show(func() bool { return len(nearbyDevices.Get()) == 0 }, func() {
				mygoui.Column().Style(
					style.Padding(12, 14),
					style.Radius(9),
					style.BorderWidth(1),
					style.BorderColor(style.Palette.Border),
					style.Background(style.Palette.Surface),
					style.Gap(3),
				).Children(func() {
					mygoui.Text(msg("discoveryEmptyTitle")).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
					mygoui.Text(msg("discoveryEmptyHint")).Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
				})
			}, func() {
				mygoui.Column().Style(style.Gap(8)).Children(func() {
					mygoui.For(nearbyDevices.Get, nearbyDeviceRenderKey, func(dev phonemic.NearbyDevice) {
						platformLabel, platformTone := nearbyPlatformBadge(dev.Platform, msg)
						isMobile := dev.Role == "mobile"
						devIcon := icons.screen
						if isMobile {
							devIcon = icons.phone
						}
						primaryAddr := formatNearbyDesktopPrimaryAddress(dev)

						mygoui.Row().Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Padding(10, 12),
							style.Radius(9),
							style.BorderWidth(1),
							style.BorderColor(style.Palette.Border),
							style.Background(style.Palette.Surface),
							style.Gap(10),
							style.Wrap(true),
						).Children(func() {
							mygoui.Row().Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Gap(10),
								style.Grow(1),
								style.Width(0),
							).Children(func() {
								mygoui.Box().Style(
									style.Width(28),
									style.Height(28),
									style.Radius(8),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.NoShrink(true),
									style.Dynamic(func() style.Attr {
										fg, bg := toneColors(mygoui.Current().Theme().Dark, platformTone)
										return style.Of(style.Background(bg), style.TextColor(fg))
									}),
								).Children(func() {
									mygoui.Icon(devIcon).Style(style.Width(14), style.Height(14))
								})

								mygoui.Column().Style(style.Gap(3), style.Grow(1), style.Width(0)).Children(func() {
									mygoui.Row().Style(
										style.Direction(style.Horizontal),
										style.Align(style.Center),
										style.Gap(6),
										style.Wrap(true),
									).Children(func() {
										mygoui.Text(dev.Name).Style(style.FontSize(13), style.FontWeight(style.Medium))
										statusBadge(platformLabel, platformTone)
										statusBadge(msg("nearbyUnpaired"), toneNeutral)
									})

									detail := formatNearbyDesktopDisplay(dev, msg)
									if isMobile {
										detail = formatNearbyMobileDisplay(dev, msg)
									}
									mygoui.Text(detail).Style(
										style.FontSize(11.5),
										style.FontFeatures("tnum"),
										style.TextColor(style.Palette.TextMuted),
									)
								})
							})

							mygoui.Row().Style(style.NoShrink(true)).Children(func() {
								if isMobile {
									mygoui.Button(msg("nearbyCopyInvite")).
										Label(msg("nearbyCopyInvite") + " · " + dev.Name).
										Style(style.Padding(4, 10)).
										Disabled(func() bool { return s.phoneState.Get().Invite == "" }).
										OnClick(func() { s.copyText(s.phoneState.Peek().Invite) })
								} else if primaryAddr != "" {
									mygoui.Button(msg("nearbyCopyAddress")).
										Label(msg("nearbyCopyAddress") + " · " + dev.Name).
										Style(style.Padding(4, 10)).
										OnClick(func() { s.copyText(primaryAddr) })
								}
							})
						})
					})
				})
			})
		})
	})
}

func (s *appState) refreshMobileDeploy() {
	snapshot := s.opts.MobileDeploy.Snapshot()
	s.deployState.Set(&snapshot)
}

type deployMessage func(string, ...any) string

func deployExpiry(msg deployMessage, expiry time.Time) string {
	left := time.Until(expiry)
	switch {
	case left <= 0:
		return msg("expired")
	case left < time.Hour:
		return msg("lessHour")
	case left < 24*time.Hour:
		return msg("hours", int(left.Hours()))
	default:
		return msg("days", int(left.Hours()/24))
	}
}

const appleDevicesStoreURL = "ms-windows-store://pdp/?productid=9NP83LWLPZ9K"

func deploySummary(msg deployMessage, devices []mobiledeploy.Device) string {
	var expiry time.Time
	needsLogin := false
	for _, d := range devices {
		if d.Platform != mobiledeploy.IOS || d.Role == "watch" || !d.Online {
			continue
		}
		if d.Binding != nil && d.Binding.EffectiveMode() == mobiledeploy.IOSModeHeadless && !d.Installed.EffectiveExpiry.IsZero() {
			if expiry.IsZero() || d.Installed.EffectiveExpiry.Before(expiry) {
				expiry = d.Installed.EffectiveExpiry
			}
		}
		if len(d.Candidates) == 0 {
			if d.Binding == nil {
				needsLogin = true
			}
			continue
		}
		if d.Binding == nil && len(d.Candidates) > 1 {
			return msg("choose")
		}
		for _, c := range d.Candidates {
			if d.Binding != nil && c.Binding != *d.Binding {
				continue
			}
			if !c.EarliestExpiry.IsZero() && (expiry.IsZero() || c.EarliestExpiry.Before(expiry)) {
				expiry = c.EarliestExpiry
			}
		}
	}
	if needsLogin {
		return msg("login")
	}
	if expiry.IsZero() {
		return msg("unknown")
	}
	return msg("signing", deployExpiry(msg, expiry))
}

func renderMobileDeployPanel(s *appState, lang domain.Language) {
	svc := s.opts.MobileDeploy
	msg := func(key string, args ...any) string {
		return t(s.tr, lang, "mobileDeploy."+strings.TrimPrefix(key, "mobileDeploy."), args...)
	}
	expanded := mygoui.NewSignal(false)
	pending := mygoui.NewSignal(false)
	loginRunning := mygoui.NewSignal(false)
	twoFABusy := mygoui.NewSignal(false)
	altIDConfirmed := mygoui.NewSignal(false)
	emailSig := mygoui.NewSignal("")
	passwordSig := mygoui.NewSignal("")
	saveCredsSig := mygoui.NewSignal(false)
	savePwdMode := mygoui.NewSignal(false)
	savePwdSig := mygoui.NewSignal("")
	showAdvanced := mygoui.NewSignal(false)
	anisetteURLSig := mygoui.NewSignal(s.deployState.Peek().Headless.AnisetteURL)
	twoFACodeSig := mygoui.NewSignal("")

	busy := func() bool { return pending.Get() || loginRunning.Get() || s.deployState.Get().Busy }
	toastDeployErr := func(err error) {
		if err == nil || errors.Is(err, context.Canceled) {
			return
		}
		key := err.Error()
		if !strings.HasPrefix(key, "mobileDeploy.") {
			key = "failed"
		}
		s.toastError(msg(key))
	}
	perform := func(action func() error) {
		if pending.Peek() {
			return
		}
		pending.Set(true)
		go func() {
			err := action()
			s.post(func() {
				pending.Set(false)
				s.refreshMobileDeploy()
				toastDeployErr(err)
			})
		}()
	}
	// The service owns accepted jobs, even when the settings window closes.
	jobCtx := context.WithoutCancel(s.ctx)
	mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			mygoui.Column().Style(style.Grow(1)).Children(func() {
				mygoui.Text(msg("title"))
				mygoui.Text(func() string { return deploySummary(msg, s.deployState.Get().Devices) }).Style(mutedTextStyle)
			})
			mygoui.Button(msg("refresh")).Disabled(busy).OnClick(func() { perform(func() error { return svc.Discover(jobCtx) }) })
			mygoui.DynamicOn(expanded.Get, func(open bool) {
				key := "expand"
				if open {
					key = "collapse"
				}
				mygoui.Button(msg(key)).OnClick(func() { expanded.Set(!open) })
			})
		})
		mygoui.Show(func() bool { return s.deployState.Get().ErrorKey != "" }, func() {
			mygoui.Text(func() string { return msg(s.deployState.Get().ErrorKey) })
		})
		mygoui.Show(func() bool {
			mux := s.deployState.Get().Headless.USBMux
			return mux.Checked && !mux.Available
		}, func() {
			mygoui.Column().Style(warningBox(10, 12), style.Gap(6)).Children(func() {
				mygoui.Text(msg("headless.usbmuxTitle")).Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
				mygoui.Text(msg("headless.usbmuxHint")).Style(mutedTextStyle)
				mygoui.PrimaryButton(msg("headless.usbmuxInstall")).
					Label(msg("headless.usbmuxInstall")).
					OnClick(func() {
						if s.opts.OpenExternalURL != nil {
							s.opts.OpenExternalURL(appleDevicesStoreURL)
						}
					})
			})
		})
		mygoui.Show(expanded.Get, func() {
			mygoui.DynamicOn(s.deployState.Get, func(snapshot *mobiledeploy.Snapshot) {
				if len(snapshot.Devices) == 0 {
					mygoui.Text(msg("empty")).Style(mutedTextStyle)
				}
				for _, device := range snapshot.Devices {
					renderDeployDevice(svc, msg, device, pending, perform)
				}
			})
			renderHeadlessDeploySection(
				s, svc, msg, jobCtx,
				busy, pending, loginRunning, twoFABusy,
				altIDConfirmed, emailSig, passwordSig, saveCredsSig,
				savePwdMode, savePwdSig, showAdvanced, anisetteURLSig, twoFACodeSig,
				perform, toastDeployErr,
			)
			mygoui.DynamicOn(func() mobiledeploy.ScheduleConfig { return s.deployState.Get().Schedule }, func(cfg mobiledeploy.ScheduleConfig) {
				renderDeploySchedule(svc, msg, cfg, pending, perform)
			})
			targets := func() []string {
				var ids []string
				for _, d := range s.deployState.Get().Devices {
					if d.Managed {
						ids = append(ids, d.Platform+":"+d.ID)
					}
				}
				return ids
			}
			mygoui.PrimaryButton(msg("run")).Disabled(func() bool { return busy() || len(targets()) == 0 }).OnClick(func() {
				ids := targets()
				perform(func() error { return svc.RunNow(jobCtx, ids) })
			})
			mygoui.Show(busy, func() { mygoui.Text(msg("busy")).Style(mutedTextStyle) })
		})
	})
}

func renderHeadlessDeploySection(
	s *appState,
	svc mobiledeploy.Service,
	msg deployMessage,
	jobCtx context.Context,
	busy func() bool,
	pending, loginRunning, twoFABusy *mygoui.Signal[bool],
	altIDConfirmed *mygoui.Signal[bool],
	emailSig, passwordSig *mygoui.Signal[string],
	saveCredsSig, savePwdMode *mygoui.Signal[bool],
	savePwdSig *mygoui.Signal[string],
	showAdvanced *mygoui.Signal[bool],
	anisetteURLSig, twoFACodeSig *mygoui.Signal[string],
	perform func(func() error),
	toastDeployErr func(error),
) {
	mygoui.Column().Style(subtleCardStyle, style.Gap(8)).Children(func() {
		// Section header with mode badge and sign-out action when signed in
		mygoui.DynamicOn(func() string {
			h := s.deployState.Get().Headless
			if h.Account == nil {
				return "out"
			}
			return fmt.Sprintf("in|%s|%s|%t", h.Account.Email, h.Account.TeamID, h.Account.NeedsReauth)
		}, func(string) {
			acc := s.deployState.Peek().Headless.Account
			mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
					mygoui.Text(msg("headless.title")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
					if acc == nil {
						statusBadge(msg("modeHeadless"), toneAccent)
					} else if acc.NeedsReauth {
						statusBadge(msg("headless.reauthNeeded"), toneWarning)
					} else {
						statusBadge(msg("headless.signedIn"), toneSuccess)
					}
				})
				if acc != nil {
					mygoui.Button(msg("headless.signOut")).
						Label(msg("headless.signOut")).
						Style(quietDangerButtonStyle).
						Disabled(busy).
						OnClick(func() {
							savePwdMode.Set(false)
							savePwdSig.Set("")
							perform(func() error { return svc.LogoutHeadless(jobCtx) })
						})
				}
			})
		})

		// Helper on-demand download / verification progress & error feedback
		mygoui.DynamicOn(func() mobiledeploy.HelperStatus { return s.deployState.Get().Headless.Helper }, func(h mobiledeploy.HelperStatus) {
			switch h.State {
			case "downloading":
				mygoui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
					mygoui.Text(msg("headless.helperDownloading", h.Progress)).Style(mutedTextStyle)
					mygoui.ProgressBar(float64(h.Progress) / 100.0)
				})
			case "verifying":
				mygoui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
					mygoui.Text(msg("headless.helperVerifying")).Style(mutedTextStyle)
					mygoui.ProgressBar(-1.0)
				})
			case "error":
				mygoui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
					errText := msg("headless.helperError")
					if h.ErrorKey != "" {
						errText = msg(h.ErrorKey)
					}
					mygoui.Text(errText).Style(style.FontSize(12), style.TextColor(style.Palette.Danger), style.Grow(1))
					mygoui.Button(msg("headless.helperRetry")).
						Label(msg("headless.helperRetry")).
						Disabled(busy).
						OnClick(func() { perform(func() error { return svc.EnsureHelper(jobCtx) }) })
				})
			case "ready":
				if h.Version != "" {
					mygoui.Text(msg("headless.helperReady", h.Version)).Style(mutedTextStyle)
				}
			}
		})

		// Inline 2FA challenge (interactive even while Busy == true during login)
		mygoui.DynamicOn(func() string {
			ch := s.deployState.Get().Headless.Pending2FA
			if ch == nil {
				return ""
			}
			var sel uint32
			if ch.SelectedNumberID != nil {
				sel = *ch.SelectedNumberID
			}
			return fmt.Sprintf("%s|%s|%d|%d", ch.Method, ch.LastError, len(ch.Numbers), sel)
		}, func(key string) {
			if key == "" {
				return
			}
			ch := s.deployState.Peek().Headless.Pending2FA
			if ch == nil {
				return
			}
			submit2FA := func(sub mobiledeploy.TwoFactorSubmission) {
				if twoFABusy.Peek() {
					return
				}
				twoFABusy.Set(true)
				go func() {
					err := svc.SubmitHeadless2FA(jobCtx, sub)
					if sub.Action == "abort" {
						_ = svc.CancelHeadlessLogin()
					}
					s.post(func() {
						twoFABusy.Set(false)
						s.refreshMobileDeploy()
						if sub.Action == "submit_code" && err == nil {
							twoFACodeSig.Set("")
						}
						toastDeployErr(err)
					})
				}()
			}
			hintKey := "headless.twoFAHintDevice"
			switch ch.Method {
			case "sms":
				hintKey = "headless.twoFAHintSMS"
			case "unknown":
				hintKey = "headless.twoFAHintUnknown"
			}
			mygoui.Column().Style(infoBox(10, 12), style.Gap(8)).Children(func() {
				mygoui.Text(msg("headless.twoFATitle")).Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
				mygoui.Text(msg(hintKey)).Style(mutedTextStyle)
				if ch.LastError != "" {
					mygoui.Text(msg(ch.LastError)).Style(style.FontSize(12), style.TextColor(style.Palette.Danger))
				}
				mygoui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
					mygoui.TextInput(twoFACodeSig).
						Placeholder(msg("headless.twoFACodePlaceholder")).
						Label(msg("headless.twoFACode")).
						Style(style.Grow(1)).
						Disabled(twoFABusy.Get)
					mygoui.PrimaryButton(msg("headless.twoFASubmit")).
						Label(msg("headless.twoFASubmit")).
						Disabled(func() bool { return twoFABusy.Get() || len(strings.TrimSpace(twoFACodeSig.Get())) != 6 }).
						OnClick(func() {
							submit2FA(mobiledeploy.TwoFactorSubmission{
								Action: "submit_code",
								Code:   strings.TrimSpace(twoFACodeSig.Peek()),
							})
						})
				})
				mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
					for _, num := range ch.Numbers {
						n := num
						display := n.NumberWithDialCode
						if display == "" && n.LastTwoDigits != "" {
							display = "••" + n.LastTwoDigits
						}
						label := msg("headless.twoFASendSMS", display)
						mygoui.Button(label).Label(label).Disabled(twoFABusy.Get).OnClick(func() {
							submit2FA(mobiledeploy.TwoFactorSubmission{Action: "send_sms", NumberID: n.ID})
						})
					}
					if ch.Method != "trusted_device" {
						mygoui.Button(msg("headless.twoFASendDevice")).
							Label(msg("headless.twoFASendDevice")).
							Disabled(twoFABusy.Get).
							OnClick(func() { submit2FA(mobiledeploy.TwoFactorSubmission{Action: "send_to_devices"}) })
					}
					mygoui.Button(msg("headless.twoFAResend")).
						Label(msg("headless.twoFAResend")).
						Disabled(twoFABusy.Get).
						OnClick(func() { submit2FA(mobiledeploy.TwoFactorSubmission{Action: "resend_code"}) })
					mygoui.Button(msg("headless.twoFACancel")).
						Label(msg("headless.twoFACancel")).
						Disabled(twoFABusy.Get).
						OnClick(func() { submit2FA(mobiledeploy.TwoFactorSubmission{Action: "abort"}) })
				})
			})
		})

		// Account state: signed-in summary OR sign-in form
		mygoui.DynamicOn(func() string {
			h := s.deployState.Get().Headless
			if h.Account == nil {
				return "out"
			}
			return fmt.Sprintf("in|%s|%s|%t|%t", h.Account.Email, h.Account.TeamID, h.Account.NeedsReauth, h.SaveCredentials)
		}, func(string) {
			h := s.deployState.Peek().Headless
			if h.Account != nil && !h.Account.NeedsReauth {
				team := h.Account.TeamID
				if h.Account.TeamName != "" {
					team = h.Account.TeamName + " (" + h.Account.TeamID + ")"
				}
				mygoui.Text(msg("headless.accountInfo", h.Account.Email, team)).Style(mutedTextStyle)
				savedSig := mygoui.NewSignal(h.SaveCredentials)
				mygoui.Switch(savedSig, msg("headless.saveCredentials")).
					Label(msg("headless.saveCredentials")).
					Disabled(busy)
				watchChange(busy, func(blocked bool) {
					if !blocked && !savePwdMode.Peek() {
						savedSig.Set(h.SaveCredentials)
					}
				})
				watchChange(savedSig.Get, func(on bool) {
					if on == h.SaveCredentials {
						return
					}
					if !on {
						savePwdMode.Set(false)
						savePwdSig.Set("")
						perform(func() error { return svc.SetSaveHeadlessCredentials(jobCtx, false, "") })
						return
					}
					savePwdMode.Set(true)
				})
				mygoui.Show(savePwdMode.Get, func() {
					mygoui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
						mygoui.TextInput(savePwdSig).
							Password(true).
							Placeholder(msg("headless.saveCredentialsPassword")).
							Label(msg("headless.saveCredentialsPassword")).
							Style(style.Grow(1)).
							Disabled(busy)
						mygoui.PrimaryButton(msg("headless.saveCredentialsConfirm")).
							Label(msg("headless.saveCredentialsConfirm")).
							Disabled(func() bool { return busy() || savePwdSig.Get() == "" }).
							OnClick(func() {
								pwd := savePwdSig.Peek()
								savePwdSig.Set("")
								savePwdMode.Set(false)
								perform(func() error { return svc.SetSaveHeadlessCredentials(jobCtx, true, pwd) })
							})
						mygoui.Button(msg("headless.cancel")).
							Label(msg("headless.cancel")).
							OnClick(func() {
								savePwdSig.Set("")
								savePwdMode.Set(false)
								savedSig.Set(false)
							})
					})
				})
				return
			}

			// Signed-out or needs re-auth: show alt-ID risk gate + credentials form
			mygoui.Checkbox(altIDConfirmed, msg("headless.altIDRisk")).
				Label(msg("headless.altIDRisk")).
				Disabled(busy)
			mygoui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.TextInput(emailSig).
					Placeholder(msg("headless.emailPlaceholder")).
					Label(msg("headless.email")).
					Style(style.Grow(1), style.MinWidth(180)).
					Disabled(busy)
				mygoui.TextInput(passwordSig).
					Password(true).
					Placeholder(msg("headless.passwordPlaceholder")).
					Label(msg("headless.password")).
					Style(style.Grow(1), style.MinWidth(160)).
					Disabled(busy)
			})
			mygoui.Switch(saveCredsSig, msg("headless.saveCredentials")).
				Label(msg("headless.saveCredentials")).
				Disabled(busy)
			mygoui.PrimaryButton(func() string {
				if loginRunning.Get() {
					return msg("headless.signingIn")
				}
				return msg("headless.signIn")
			}).
				Label(msg("headless.signIn")).
				Disabled(func() bool {
					return !altIDConfirmed.Get() || busy() || strings.TrimSpace(emailSig.Get()) == "" || passwordSig.Get() == ""
				}).
				OnClick(func() {
					if loginRunning.Peek() {
						return
					}
					req := mobiledeploy.HeadlessLoginRequest{
						Email:                 strings.TrimSpace(emailSig.Peek()),
						Password:              passwordSig.Peek(),
						AnisetteURL:           strings.TrimSpace(anisetteURLSig.Peek()),
						SaveCredentials:       saveCredsSig.Peek(),
						AcknowledgedAltIDRisk: altIDConfirmed.Peek(),
					}
					loginRunning.Set(true)
					go func() {
						err := svc.StartHeadlessLogin(jobCtx, req)
						req.Password = ""
						s.post(func() {
							loginRunning.Set(false)
							passwordSig.Set("")
							s.refreshMobileDeploy()
							toastDeployErr(err)
						})
					}()
				})
		})

		// Collapsible Advanced settings: custom signing server URL (Anisette v3)
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			mygoui.Button(func() string {
				if showAdvanced.Get() {
					return msg("headless.advancedHide")
				}
				return msg("headless.advancedShow")
			}).
				Label(msg("headless.advancedShow")).
				OnClick(func() { showAdvanced.Set(!showAdvanced.Peek()) })
		})
		mygoui.Show(showAdvanced.Get, func() {
			mygoui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.TextInput(anisetteURLSig).
					Placeholder(msg("headless.anisettePlaceholder")).
					Label(msg("headless.anisetteURL")).
					Style(style.Grow(1)).
					Disabled(busy)
				mygoui.Button(msg("headless.saveURL")).
					Label(msg("headless.saveURL")).
					Disabled(busy).
					OnClick(func() {
						url := strings.TrimSpace(anisetteURLSig.Peek())
						perform(func() error { return svc.SetAnisetteURL(url) })
					})
			})
		})
	})
}

func deploySwitch(label string, value bool, disabled func() bool, change func(bool)) {
	sig := mygoui.NewSignal(value)
	mygoui.Switch(sig, label).Label(label).Disabled(disabled)
	watchChange(disabled, func(blocked bool) {
		if !blocked {
			sig.Set(value)
		}
	})
	watchChange(sig.Get, func(on bool) {
		if on != value {
			change(on)
		}
	})
}

func renderDeployDevice(svc mobiledeploy.Service, msg deployMessage, d mobiledeploy.Device, pending *mygoui.Signal[bool], perform func(func() error)) {
	id := d.ID[max(0, len(d.ID)-4):]
	state := "disconnected"
	if d.Online {
		state = "online"
	}
	version := d.Installed.Version
	if version == "" && d.Installed.Build > 0 {
		version = strconv.Itoa(d.Installed.Build)
	}
	if version == "" {
		version = msg("unknownVersion")
	}
	mygoui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
		mygoui.Column().Style(style.Grow(1)).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				mygoui.Text(d.Name)
				if d.Platform == mobiledeploy.IOS && d.Binding != nil {
					if d.Binding.EffectiveMode() == mobiledeploy.IOSModeHeadless {
						statusBadge(msg("modeHeadless"), toneAccent)
					} else {
						statusBadge(msg("modeXcode"), toneInfo)
					}
				}
			})
			mygoui.Text(msg("details", msg(d.Platform), id, msg(state), version)).Style(mutedTextStyle)
			if expiry := d.Installed.EffectiveExpiry; !expiry.IsZero() {
				mygoui.Text(msg("installedExpiry", deployExpiry(msg, expiry))).Style(mutedTextStyle)
			}
		})
		deploySwitch(msg("manage", id), d.Managed, func() bool { return pending.Get() || !d.Managed && !d.Online }, func(on bool) {
			perform(func() error {
				if on && d.Platform == mobiledeploy.IOS && d.Role != "watch" && d.Binding == nil && len(d.Candidates) == 1 {
					if err := svc.BindIdentity(d.Platform, d.ID, &d.Candidates[0].Binding); err != nil {
						return err
					}
				}
				return svc.SetManaged(d.Platform, d.ID, on)
			})
		})
	})
	if d.Platform == mobiledeploy.IOS && d.Role != "watch" && d.Online {
		if len(d.Candidates) == 0 && d.Binding == nil {
			mygoui.Text(msg("login")).Style(mutedTextStyle)
		}
		for _, c := range d.Candidates {
			b := c.Binding
			if d.Binding != nil && *d.Binding == b || d.Binding == nil && len(d.Candidates) == 1 && !d.Managed {
				continue
			}
			var label string
			if b.EffectiveMode() == mobiledeploy.IOSModeHeadless {
				label = msg("bindHeadless", b.TeamID, b.AccountID)
			} else {
				label = msg("bind", b.TeamID, b.CertSHA1[max(0, len(b.CertSHA1)-4):], b.BaseBundleID)
			}
			mygoui.Button(label).Disabled(pending.Get).OnClick(func() {
				perform(func() error { return svc.BindIdentity(d.Platform, d.ID, &b) })
			})
		}
	}
	switch d.Status {
	case "checking", "downloading", "waitingUnlock", "verified", "installed", "updatedWithoutRenewal":
		mygoui.Text(msg(d.Status))
	}
	if d.ErrorKey != "" {
		mygoui.Text(msg(d.ErrorKey))
	}
}

func renderDeploySchedule(svc mobiledeploy.Service, msg deployMessage, cfg mobiledeploy.ScheduleConfig, pending *mygoui.Signal[bool], perform func(func() error)) {
	save := func(next mobiledeploy.ScheduleConfig) { perform(func() error { return svc.SetSchedule(next) }) }
	deploySwitch(msg("schedule"), cfg.Enabled, pending.Get, func(on bool) {
		next := cfg
		next.Enabled = on
		save(next)
	})
	if !cfg.Enabled {
		return
	}
	start, end, zone := mygoui.NewSignal(cfg.Start), mygoui.NewSignal(cfg.End), mygoui.NewSignal(cfg.Zone)
	mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
		mygoui.TextInput(start).Label(msg("start")).Style(style.Width(76))
		mygoui.Text(msg("to"))
		mygoui.TextInput(end).Label(msg("end")).Style(style.Width(76))
		mygoui.TextInput(zone).Label(msg("zone")).Style(style.Grow(1))
		mygoui.Button(msg("save")).Disabled(pending.Get).OnClick(func() {
			next := cfg
			next.Start, next.End, next.Zone = start.Peek(), end.Peek(), zone.Peek()
			save(next)
		})
	})
	deploySwitch(msg("holidays"), cfg.SkipSGHolidays, pending.Get, func(on bool) {
		next := cfg
		next.SkipSGHolidays = on
		save(next)
	})
}
