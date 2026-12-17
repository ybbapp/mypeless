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

// TrialRunner owns one isolated local-microphone session. Closing stop
// requests transcription. Context cancellation discards the recording.
type TrialRunner interface {
	RunTrial(ctx context.Context, cfg domain.STTConfig, deviceID string, stop <-chan struct{}, preview func([]float32, string)) (string, error)
}

func renderTrial(s *appState, lang domain.Language, success *mygoui.Signal[bool]) {
	label := func(key string) string { return t(s.tr, lang, key) }
	runner := s.opts.Trial
	ctx, cancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cancel)
	levels := mygoui.NewSignalFunc([]float32(nil), nil)
	message := mygoui.NewSignal(label("trial.example"))
	phase := mygoui.NewSignal("idle")
	s.stopMicTest()
	monitorDone := s.micTestDone
	var stop chan struct{}
	var generation int
	var timer func()
	finish := func() {
		if phase.Peek() == "listening" {
			phase.Set("processing")
			close(stop)
			timer()
		}
	}
	mygoui.OnCleanup(func() {
		if timer != nil {
			timer()
		}
	})
	start := func() {
		if phase.Peek() == "processing" {
			return
		}
		if phase.Peek() == "listening" {
			finish()
			return
		}
		snap := s.snap.Peek()
		cfg := snap.Settings.STT
		cfg.Languages = slices.Clone(cfg.Languages)
		st := s.permStatus.Peek()
		if runner == nil || snap.Sync.EndpointPending || st.Microphone != domain.PermissionGranted || (needsSpeech(cfg.Provider) && st.SpeechRecognition != domain.PermissionGranted) {
			message.Set(label("trial.unavailable"))
			return
		}
		if needsSpeech(cfg.Provider) {
			cfg.RequireOnDevice = true
		}
		device := ""
		for _, d := range s.audioDevs.Peek() {
			if !d.Remote && !d.Virtual && !d.Continuity && (device == "" || d.Default || d.ID == snap.Settings.AudioDeviceID) {
				device = d.ID
				if d.ID == snap.Settings.AudioDeviceID {
					break
				}
			}
		}
		generation++
		id := generation
		stop = make(chan struct{})
		done := stop
		success.Set(false)
		phase.Set("listening")
		message.Set(label("trial.listening"))
		timer = s.uiCtx.After(15*time.Second, finish)
		s.runAsync(func() {
			if monitorDone != nil {
				select {
				case <-ctx.Done():
					return
				case <-monitorDone:
				}
			}
			result, err := runner.RunTrial(ctx, cfg, device, done, func(data []float32, text string) {
				window := slices.Clone(data[max(0, len(data)-40):])
				s.post(func() {
					if ctx.Err() == nil && generation == id && phase.Peek() == "listening" {
						levels.Set(window)
						if text != "" {
							message.Set(text)
						}
					}
				})
			})
			s.post(func() {
				if ctx.Err() != nil || generation != id {
					return
				}
				timer()
				levels.Set(nil)
				phase.Set("retry")
				switch {
				case errors.Is(err, domain.ErrNoSpeech):
					message.Set(label("trial.quiet"))
				case errors.Is(err, domain.ErrBusy):
					message.Set(label("trial.busy"))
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
	mygoui.Column().Style(style.Gap(18), style.Align(style.Center)).Children(func() {
		mygoui.Text(func() string {
			if phase.Get() == "processing" {
				return label("trial.processing")
			}
			return message.Get()
		}).Style(style.FontSize(16), style.FontWeight(style.Medium), style.MaxLines(5), style.TextAlign(style.Center))
		wave := mygoui.Box().Style(style.Width(style.Fill), style.Height(52))
		mygoui.Effect(func() {
			_ = levels.Get()
			_ = phase.Get()
			wave.Repaint()
		})
		wave.Draw(func(p *mygoui.Painter, r mygoui.Rect) { drawWave(p, r, levels.Peek(), phase.Peek() == "listening") })
		mygoui.Show(success, func() { mygoui.Button(label("common.copy")).OnClick(func() { s.copyText(message.Peek()) }) })
		mygoui.Show(func() bool { return s.audioDevsLoaded.Get() && !hasPhysicalMic(s.audioDevs.Get()) }, func() {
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
			}).Style(style.Radius(20), style.Padding(10, 18)).Disabled(func() bool { return phase.Get() == "processing" }).OnPress(func(down bool) {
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
					start()
				}
				pressed = time.Time{}
			})
		})
	})
}
