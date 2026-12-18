package ui

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

// TrialRunner owns one isolated microphone session. Closing stop
// requests transcription. Context cancellation discards the recording.
type TrialRunner interface {
	RunTrial(ctx context.Context, cfg domain.STTConfig, deviceID string, stop <-chan struct{}, preview func([]float32, string)) (string, error)
}

type phasedTrialRunner interface {
	RunTrialPhased(context.Context, domain.TrialOptions, <-chan struct{}, func([]float32, string), func()) (string, error)
}

func renderTrial(s *appState, lang domain.Language, success *mygoui.Signal[bool]) {
	attempt := mygoui.NewSignal(0)
	mygoui.DynamicOn(attempt.Get, func(id int) {
		renderTrialAttempt(s, lang, success, func() { attempt.Set(id + 1) })
	})
}

func renderTrialAttempt(s *appState, lang domain.Language, success *mygoui.Signal[bool], retry func()) {
	label := func(key string) string { return t(s.tr, lang, key) }
	runner := s.opts.Trial
	ctx, cancel := context.WithCancel(s.ctx)
	levels := mygoui.NewSignalFunc([]float32(nil), nil)
	message := mygoui.NewSignal(label("trial.example"))
	phase := mygoui.NewSignal("idle")
	expanded := mygoui.NewSignal(false)
	switching := mygoui.NewSignal(false)
	disconnected := mygoui.NewSignal("")
	confirmed := mygoui.NewSignal("")
	local := func() bool { return hasTrialMic(s.audioDevs.Get()) }
	connected := func() bool { return s.phoneState.Get().Connected }
	cloudPending := func() bool {
		cfg := s.snap.Get().Settings.STT
		return !needsSpeech(cfg.Provider) && confirmed.Get() != domain.TrialTarget(cfg)
	}
	s.stopMicTest()
	monitorDone := s.micTestDone
	var stop chan struct{}
	var timer func()
	var abort context.CancelFunc
	var phone bool
	var controller string
	var generation int
	publish := func(string) {}
	active := func() bool { return phase.Peek() == "listening" || phase.Peek() == "processing" }
	finish := func() {
		if phase.Peek() != "listening" {
			return
		}
		timer()
		close(stop)
		phase.Set("processing")
		publish("transcribing")
	}
	discard := func() {
		if !active() {
			return
		}
		generation++
		timer()
		abort()
		levels.Set(nil)
		phase.Set("idle")
		message.Set(label("trial.example"))
		publish("idle")
	}
	begin := func(remote bool) {
		if active() {
			return
		}
		snap := s.snap.Peek()
		cfg := snap.Settings.STT
		cfg.Languages = slices.Clone(cfg.Languages)
		st := s.permStatus.Peek()
		peer := s.phoneState.Peek()
		if runner == nil || snap.Sync.EndpointPending || (!needsSpeech(cfg.Provider) && confirmed.Peek() != domain.TrialTarget(cfg)) || (!peer.Connected && st.Microphone != domain.PermissionGranted) || (needsSpeech(cfg.Provider) && st.SpeechRecognition != domain.PermissionGranted) {
			message.Set(label("trial.unavailable"))
			publish("idle")
			return
		}
		if needsSpeech(cfg.Provider) {
			cfg.RequireOnDevice = true
		}
		device := ""
		if peer.Connected {
			if peer.Muted && !remote {
				publish("idle")
				return
			}
			device = domain.PhoneMicDeviceID
		} else {
			for _, d := range s.audioDevs.Peek() {
				if d.LocalTrialMic() && (device == "" || d.Default || d.ID == snap.Settings.AudioDeviceID) {
					device = d.ID
					if device == snap.Settings.AudioDeviceID {
						break
					}
				}
			}
		}
		if device == "" {
			publish("idle")
			return
		}
		phone, controller = peer.Connected, peer.ControllerDeviceID
		generation++
		id := generation
		runCtx, stopRun := context.WithCancel(ctx)
		abort = stopRun
		stop = make(chan struct{})
		done := stop
		success.Set(false)
		switching.Set(false)
		phase.Set("listening")
		message.Set(label("trial.listening"))
		publish("listening")
		timer = s.uiCtx.After(domain.MaxTrialDuration, finish)
		opts := domain.TrialOptions{DeviceID: device, Config: cfg, PhoneControllerID: controller, ConfirmedTarget: confirmed.Peek()}
		s.runAsync(func() {
			defer stopRun()
			if monitorDone != nil {
				select {
				case <-runCtx.Done():
					return
				case <-monitorDone:
				}
			}
			preview := func(data []float32, text string) {
				window := slices.Clone(data[max(0, len(data)-40):])
				s.post(func() {
					if ctx.Err() == nil && generation == id && phase.Peek() == "listening" {
						levels.Set(window)
						if text != "" {
							message.Set(text)
						}
					}
				})
			}
			var result string
			var err error
			if phased, ok := runner.(phasedTrialRunner); ok {
				result, err = phased.RunTrialPhased(runCtx, opts, done, preview, func() {
					s.post(func() {
						if ctx.Err() == nil && generation == id {
							finish()
						}
					})
				})
			} else {
				result, err = runner.RunTrial(runCtx, cfg, device, done, preview)
			}
			s.post(func() {
				if ctx.Err() != nil || id != generation {
					return
				}
				timer()
				levels.Set(nil)
				phase.Set("retry")
				publish("idle")
				switch {
				case phone && errors.Is(err, domain.ErrNotFound):
					disconnected.Set("trial.phone.disconnectedDuring")
					message.Set(label("trial.phone.disconnectedDuring"))
				case phone && errors.Is(err, domain.ErrNoPhoneAudio):
					message.Set(label("trial.phone.noAudio"))
				case errors.Is(err, domain.ErrBusy):
					message.Set(label("trial.busy"))
				case errors.Is(err, domain.ErrNoSpeech):
					message.Set(label("trial.quiet"))
				case err != nil:
					message.Set(label("trial.error"))
				case strings.TrimSpace(result) == "":
					message.Set(label("trial.quiet"))
				default:
					message.Set(result)
					phase.Set("result")
					success.Set(true)
				}
			})
		})
	}
	// The phone can send start immediately before its unmute notification.
	// The recorder accepts only unmuted PCM and bounds the wait for a first packet.
	if mount := s.opts.MountTrial; mount != nil {
		send, release, err := mount(func(action domain.RemoteDictationAction) {
			if ctx.Err() != nil || s.opts.PhoneMic == nil {
				return
			}
			peer := s.opts.PhoneMic.Snapshot()
			s.post(func() {
				if ctx.Err() != nil {
					return
				}
				s.refreshPhoneState()
				now := s.phoneState.Peek()
				if !peer.Connected || !now.Connected || peer.ControllerDeviceID != now.ControllerDeviceID || s.snap.Peek().Settings.DisablePhoneRemote {
					return
				}
				switch action {
				case domain.RemoteStart:
					if !active() {
						begin(true)
					}
				case domain.RemoteStop, domain.RemoteQuickCommit:
					if phone {
						finish()
					}
				case domain.RemoteCancel:
					if phone {
						discard()
					}
				}
			})
		})
		if err != nil {
			cancel()
			// A busy page reserves the next start. Release before rebuilding,
			// since the old view may remain mounted during the transition.
			relinquish := func() {
				if release != nil {
					release()
					release = nil
				}
			}
			mygoui.OnCleanup(relinquish)
			remount := func() { relinquish(); retry() }
			if errors.Is(err, domain.ErrBusy) {
				mygoui.OnCleanup(s.uiCtx.After(time.Second, remount))
			}
			onboardingCard(func() {
				mygoui.Text(label("trial.busy"))
				mygoui.Button(label("common.retry")).OnClick(remount)
			})
			return
		}
		publish = send
		mygoui.OnCleanup(release)
	}
	mygoui.OnCleanup(func() {
		cancel()
		if timer != nil {
			timer()
		}
	})
	type peerID struct {
		connected bool
		id        string
	}
	mygoui.Watch(func() peerID { st := s.phoneState.Get(); return peerID{st.Connected, st.ControllerDeviceID} }, func(now, prev peerID) {
		if now == prev {
			return
		}
		switching.Set(false)
		if now.connected {
			expanded.Set(false)
			disconnected.Set("")
		} else if prev.connected && disconnected.Peek() == "" {
			disconnected.Set("trial.phone.disconnectedIdle")
		}
		if phone && active() && (!now.connected || now.id != controller) {
			discard()
			disconnected.Set("trial.phone.disconnectedDuring")
			message.Set(label("trial.phone.disconnectedDuring"))
		}
	})
	pairing := func() bool {
		return switching.Get() || (!connected() && !success.Get() && !local() && s.audioDevsLoaded.Get() && s.opts.PhoneMic != nil)
	}
	mygoui.Column().Style(style.Width(style.Fill), style.MaxWidth(580), style.Gap(12)).Children(func() {
		onboardingCard(func() {
			mygoui.Show(pairing, func() {
				introTitle(label("trial.phone.title"))
				mygoui.Text(label("trial.phone.subtitle")).Style(mutedTextStyle)
				renderTrialPairing(s, lang, false, disconnected)
				renderTrialRecheck(s, lang, switching)
			}, func() {
				renderTrialHeader(s, lang, switching, success, disconnected, local, phase)
				mygoui.Text(func() string {
					cfg := s.snap.Get().Settings.STT
					if needsSpeech(cfg.Provider) {
						return label("trial.local")
					}
					target := sttProviderName(s.tr, lang, cfg.Provider)
					if endpoint, err := url.Parse(cfg.BaseURL); err == nil && endpoint.Host != "" {
						target = endpoint.Host
					}
					return t(s.tr, lang, "trial.target", target)
				}).Style(mutedTextStyle)
				mygoui.Column().Style(style.Gap(14), style.Padding(10, 0, 6, 0), style.Align(style.Center), mygoui.Animate(&mygoui.Transition{Animation: mygoui.Snappy, Opacity: true}), style.Enter(style.Opacity(0))).Children(func() {
					mygoui.Text(func() string {
						if phase.Get() == "processing" {
							return label("trial.processing")
						}
						return message.Get()
					}).Style(style.MinHeight(32), style.FontSize(16), style.FontWeight(style.Medium), style.MaxLines(3), style.TextAlign(style.Center))
					wave := mygoui.Box().Style(style.Width(style.Fill), style.Height(52))
					mygoui.Effect(func() {
						_ = levels.Get()
						_ = phase.Get()
						wave.Repaint()
					})
					wave.Draw(func(p *mygoui.Painter, r mygoui.Rect) { drawWave(p, r, levels.Peek(), phase.Peek() == "listening") })
					mygoui.Show(func() bool { return connected() && s.phoneState.Get().Muted }, func() {
						mygoui.Row().Style(style.Align(style.Center)).Children(func() {
							mygoui.Text(label("trial.phone.mutedBanner")).Style(style.TextColor(currentTokens().Warning))
							mygoui.Show(func() bool { return s.phoneState.Get().Control }, func() { trialLink(label("phoneMic.unmute"), func() { s.setPhoneMicMuted(false) }) })
						})
					})
					mygoui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
						mygoui.Show(success, func() { mygoui.Button(label("common.copy")).OnClick(func() { s.copyText(message.Peek()) }) })
						mygoui.Show(func() bool { return s.audioDevsLoaded.Get() && !local() && !connected() && !success.Get() }, func() {
							mygoui.Text(label("dock.mic"))
							mygoui.Row().Style(style.Gap(10)).Children(func() {
								mygoui.Button(label("dock.sound")).OnClick(s.openSoundSettings)
								mygoui.Button(label("scenes.refresh")).OnClick(s.refreshAudioDevices)
							})
						}, func() {
							if runner == nil {
								mygoui.Text(label("trial.unavailable")).Style(mutedTextStyle)
								return
							}
							mygoui.DynamicOn(func() string {
								if cloudPending() {
									return "confirm"
								}
								if !connected() && local() && s.permStatus.Get().Microphone != domain.PermissionGranted {
									if s.permStatus.Get().Microphone == domain.PermissionDenied {
										return "settings"
									}
									return "permission"
								}
								return "record"
							}, func(mode string) {
								if mode == "confirm" {
									mygoui.Button(label("trial.phone.confirm")).OnClick(func() { confirmed.Set(domain.TrialTarget(s.snap.Peek().Settings.STT)) })
									return
								}
								if mode == "settings" {
									mygoui.Button(label("permissions.openSettings")).OnClick(func() { s.openPermissionSettings(domain.PermissionMicrophone) })
									return
								}
								if mode == "permission" {
									mygoui.Button(label("intro.allow")).OnClick(func() { s.requestPermission(domain.PermissionMicrophone) })
									return
								}
								renderTrialButton(s, lang, phase, func() { begin(false) }, finish)

							})
						})

					})
					mygoui.Show(func() bool { return connected() && !s.snap.Get().Settings.DisablePhoneRemote }, func() { mygoui.Text(label("trial.phone.speakFromPhoneHint")).Style(mutedTextStyle) })
				})
			})
		})
		if s.opts.PhoneMic != nil {
			mygoui.Show(func() bool { return local() && !switching.Get() }, func() { renderTrialPromo(s, lang, expanded, success, disconnected) })
		}
	})
}

func renderTrialButton(s *appState, lang domain.Language, phase *mygoui.Signal[string], start, finish func()) {
	label := func(key string) string { return t(s.tr, lang, key) }
	var pressed time.Time
	var started bool
	mygoui.PrimaryButton(func() string {
		switch phase.Get() {
		case "listening":
			return label("trial.stop")
		case "processing":
			return label("trial.processing")
		case "result":
			return label("trial.again")
		case "retry":
			return label("common.retry")
		}
		return label("trial.press")
	}).Style(style.Dynamic(func() style.Attr {
		if phase.Get() == "result" {
			return style.Of(style.Background(currentTokens().CardSubtleBg), style.TextColor(style.Palette.Text), style.BorderColor(style.Palette.Border), style.BorderWidth(1))
		}
		return style.Background(style.Palette.Accent)
	}), style.Radius(20), style.Padding(10, 18)).Disabled(func() bool {
		switch phase.Get() {
		case "processing":
			return true
		case "listening":
			return false
		}
		if peer := s.phoneState.Get(); peer.Connected {
			return peer.Muted
		}
		return !hasTrialMic(s.audioDevs.Get())
	}).OnPress(func(down bool) {
		if down {
			pressed = s.uiCtx.Now()
			started = phase.Peek() != "listening"
			if started {
				start()
			}
			return
		}
		if !started || s.uiCtx.Now().Sub(pressed) >= 350*time.Millisecond {
			finish()
		}
	}).OnClick(func() {
		if pressed.IsZero() {
			if phase.Peek() == "listening" {
				finish()
			} else {
				start()
			}
		}
		pressed = time.Time{}
	})
}
