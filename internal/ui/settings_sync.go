package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func (s *appState) runSync(command func(context.Context) error, failed func()) {
	if s.ctrl == nil || s.syncBusy.Peek() {
		return
	}
	s.syncBusy.Set(true)
	s.runAsync(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		err := command(ctx)
		s.post(func() {
			s.syncBusy.Set(false)
			if err == nil {
				return
			}
			if failed != nil {
				failed()
			}
			key := "sync.error"
			switch {
			case errors.Is(err, domain.ErrSyncPassphrase):
				key = "sync.passphraseIncorrect"
			case errors.Is(err, domain.ErrSyncDownloading):
				key = "sync.downloading"
			case errors.Is(err, domain.ErrSyncUnavailable):
				key = "sync.unavailable"
			case errors.Is(err, domain.ErrSyncInvalidData):
				key = "sync.invalidData"
			}
			s.toastError(s.TPeek(key))
		})
	})
}

func syncStatus(status domain.SyncSnapshot) (string, badgeTone) {
	if !status.Enabled {
		return "sync.disabled", toneNeutral
	}
	switch status.State {
	case domain.SyncIdle:
		return "sync.idle", toneSuccess
	case domain.SyncDownloading:
		return "sync.downloading", toneInfo
	case domain.SyncUnavailable:
		return "sync.unavailable", toneWarning
	case domain.SyncError:
		return "sync.error", toneDanger
	default:
		return "sync.running", toneInfo
	}
}

func renderSyncCard(s *appState, lang domain.Language) {
	label := func(key string) string { return t(s.tr, lang, key) }
	busy := func() bool { return s.syncBusy.Get() || s.snap.Get().Sync.State == domain.SyncRunning }
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Text(label("sync.title")).Style(sectionTitleStyle, style.Grow(1))
			reactiveStatusBadge(func() string {
				key, _ := syncStatus(s.snap.Get().Sync)
				return label(key)
			}, func() badgeTone {
				_, tone := syncStatus(s.snap.Get().Sync)
				return tone
			})
			mygoui.DynamicOn(func() bool { return s.snap.Get().Sync.Enabled }, func(enabled bool) {
				on := mygoui.NewSignal(enabled)
				watchChange(on.Get, func(next bool) {
					if next != enabled {
						s.runSync(func(ctx context.Context) error { return s.ctrl.SetSyncEnabled(ctx, next) }, func() { on.Set(enabled) })
					}
				})
				mygoui.Switch(on, "").Label(label("sync.enable")).Disabled(s.syncBusy.Get)
			})
		})
		mygoui.Text(label("sync.scope")).Style(mutedTextStyle)
		mygoui.Row().Style(style.Align(style.Center), style.Gap(12), style.Wrap(true)).Children(func() {
			mygoui.Text(func() string {
				last := s.snap.Get().Sync.LastSyncAt
				if last.IsZero() {
					return label("sync.never")
				}
				return t(s.tr, lang, "sync.last", formatTimestamp(s.tr, lang, last, s.opts.Now()))
			}).Style(mutedTextStyle)
			mygoui.Text(func() string {
				return t(s.tr, lang, "sync.peers", s.snap.Get().Sync.PeerDeviceCount)
			}).Style(mutedTextStyle, style.Grow(1))
			mygoui.Button(label("sync.now")).Label(label("sync.now")).
				Disabled(func() bool { return !s.snap.Get().Sync.Enabled || busy() }).
				OnClick(func() { s.runSync(s.ctrl.TriggerSyncNow, nil) })
		})
		mygoui.Show(func() bool {
			status := s.snap.Get().Sync
			return status.PendingUploads+status.PendingDownloads > 0
		}, func() {
			mygoui.Text(func() string {
				status := s.snap.Get().Sync
				return t(s.tr, lang, "sync.pending", status.PendingUploads, status.PendingDownloads)
			}).Style(mutedTextStyle)
		})
		mygoui.DynamicOn(func() string {
			status := s.snap.Get().Sync
			key, _ := syncStatus(status)
			if !status.Enabled || status.LastErrorKey == key {
				return ""
			}
			switch status.LastErrorKey {
			case "", "sync.passphraseIncorrect", "sync.invalidData", "sync.unavailable", "sync.downloading", "sync.downloadFailed", "sync.additionalPassphrase":
				return status.LastErrorKey
			default:
				return "sync.error"
			}
		}, func(key string) {
			if key != "" {
				statusBadge(label(key), toneDanger)
			}
		})
		mygoui.DynamicOn(func() domain.CredentialSyncState {
			status := s.snap.Get().Sync
			if !status.Enabled && status.CredentialState != domain.CredentialSyncUnlocked {
				return ""
			}
			return status.CredentialState
		}, func(state domain.CredentialSyncState) {
			if state != "" {
				renderSyncKeys(s, state, label, busy)
			}
		})
	})
}

func renderSyncKeys(s *appState, state domain.CredentialSyncState, label func(string) string, busy func() bool) {
	mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
		mygoui.Text(label("sync.keys")).Style(sectionTitleStyle)
		if state == domain.CredentialSyncUnlocked {
			mygoui.Text(label("sync.unlocked")).Style(mutedTextStyle)
			mygoui.Button(label("sync.lock")).Label(label("sync.lock")).Disabled(busy).
				OnClick(func() { s.runSync(s.ctrl.LockSyncSecrets, nil) })
			return
		}
		setup := state == domain.CredentialSyncNotConfigured
		hint, action := "sync.unlockHint", "sync.unlock"
		if setup {
			hint, action = "sync.setupHint", "sync.setup"
		}
		mygoui.Text(label(hint)).Style(mutedTextStyle)
		pass := s.syncPassphrase
		empty := func() bool { return strings.TrimSpace(pass.Get()) == "" }
		mygoui.TextInput(pass).Password(true).Placeholder(label("sync.passphrase")).Label(label("sync.passphrase")).Disabled(busy)
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			if setup {
				mygoui.Button(label("sync.generate")).Label(label("sync.generate")).Disabled(busy).
					OnClick(func() { pass.Set(domain.RecoveryCode()) })
				mygoui.Button(label("sync.copy")).Label(label("sync.copy")).Disabled(empty).
					OnClick(func() { s.copyText(pass.Peek()) })
			}
			mygoui.PrimaryButton(label(action)).Label(label(action)).Disabled(func() bool { return busy() || empty() }).
				OnClick(func() {
					value := pass.Peek()
					s.runSync(func(ctx context.Context) error {
						if setup {
							return s.ctrl.SetSyncPassphrase(ctx, value)
						}
						return s.ctrl.UnlockSyncSecrets(ctx, value)
					}, nil)
				})
		})
	})
}
