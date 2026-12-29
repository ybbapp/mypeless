package ui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/unattended"
)

// UnattendedService abstracts the macOS launchd daemon/agent manager for UI and tests.
type UnattendedService interface {
	Status(ctx context.Context) unattended.State
	Install(ctx context.Context, appBinaryPath string) error
	Uninstall(ctx context.Context) error
	CurrentExecutable() (string, error)
}

var (
	unattendedSvcMu      sync.RWMutex
	unattendedSvcFactory = func() UnattendedService { return unattended.NewManager() }
)

func getUnattendedService() UnattendedService {
	unattendedSvcMu.RLock()
	factory := unattendedSvcFactory
	unattendedSvcMu.RUnlock()
	if factory == nil {
		return unattended.NewManager()
	}
	return factory()
}

func unattendedBadgeInfo(st unattended.State) (string, badgeTone) {
	switch {
	case !st.Supported:
		return "unattended.badge.unsupported", toneNeutral
	case st.NeedsRepair:
		return "unattended.badge.needsRepair", toneWarning
	case st.Installed && st.Running:
		return "unattended.badge.running", toneSuccess
	case st.Installed:
		return "unattended.badge.installed", toneWarning
	default:
		return "unattended.badge.disabled", toneNeutral
	}
}

func renderAdvancedSystemServicesSection(s *appState, lang domain.Language) {
	label := func(key string) string { return t(s.tr, lang, key) }
	svc := getUnattendedService()

	initState := svc.Status(context.Background())
	state := mygoui.NewSignal(initState)
	expanded := mygoui.NewSignal(initState.NeedsRepair)
	busy := mygoui.NewSignal(false)
	feedback := mygoui.NewSignal("")
	feedbackErr := mygoui.NewSignal(false)

	refreshStatus := func() {
		if busy.Peek() {
			return
		}
		s.runAsync(func() {
			ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			defer cancel()
			next := svc.Status(ctx)
			s.post(func() {
				state.Set(next)
			})
		})
	}

	runInstall := func(isRepair bool) {
		if busy.Peek() {
			return
		}
		busy.Set(true)
		feedback.Set("")
		feedbackErr.Set(false)
		s.runAsync(func() {
			ctx, cancel := context.WithTimeout(s.ctx, 60*time.Second)
			defer cancel()
			bin, err := svc.CurrentExecutable()
			if err == nil {
				err = svc.Install(ctx, bin)
			}
			next := svc.Status(ctx)
			s.post(func() {
				busy.Set(false)
				state.Set(next)
				switch {
				case err == nil:
					feedbackErr.Set(false)
					if isRepair {
						feedback.Set(label("unattended.feedback.repaired"))
					} else {
						feedback.Set(label("unattended.feedback.enabled"))
					}
				case errors.Is(err, unattended.ErrCanceled):
					feedbackErr.Set(false)
					feedback.Set(label("unattended.feedback.canceled"))
				default:
					feedbackErr.Set(true)
					feedback.Set(t(s.tr, lang, "unattended.feedback.failed", err.Error()))
				}
			})
		})
	}

	runUninstall := func() {
		if busy.Peek() {
			return
		}
		busy.Set(true)
		feedback.Set("")
		feedbackErr.Set(false)
		s.runAsync(func() {
			ctx, cancel := context.WithTimeout(s.ctx, 60*time.Second)
			defer cancel()
			err := svc.Uninstall(ctx)
			next := svc.Status(ctx)
			s.post(func() {
				busy.Set(false)
				state.Set(next)
				switch {
				case err == nil:
					feedbackErr.Set(false)
					feedback.Set(label("unattended.feedback.disabled"))
				case errors.Is(err, unattended.ErrCanceled):
					feedbackErr.Set(false)
					feedback.Set(label("unattended.feedback.canceled"))
				default:
					feedbackErr.Set(true)
					feedback.Set(t(s.tr, lang, "unattended.feedback.failed", err.Error()))
				}
			})
		})
	}

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(12)).Children(func() {
		mygoui.ButtonBase().
			Label(label("unattended.advancedGroup")).
			OnClick(func() { expanded.Set(!expanded.Peek()) }).
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Width(style.Fill),
				style.Gap(10),
				style.Cursor(style.CursorPointer),
			).
			Children(func() {
				mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Text(func() string {
						if expanded.Get() {
							return label("unattended.advancedGroup") + " ▾"
						}
						return label("unattended.advancedGroup") + " ▸"
					}).Style(sectionTitleStyle)
					mygoui.Text(label("unattended.advancedHint")).Style(mutedTextStyle)
				})
				reactiveStatusBadge(func() string {
					key, _ := unattendedBadgeInfo(state.Get())
					return label(key)
				}, func() badgeTone {
					_, tone := unattendedBadgeInfo(state.Get())
					return tone
				})
			})

		mygoui.Show(expanded, func() {
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
				mygoui.Divider()
				mygoui.Text(label("unattended.title")).Style(style.FontSize(13.5), style.FontWeight(style.Semibold), style.Width(style.Fill))
				mygoui.Text(label("unattended.description")).Style(mutedTextStyle, style.Width(style.Fill))

				mygoui.Show(func() bool {
					return strings.TrimSpace(state.Get().BinaryPath) != ""
				}, func() {
					mygoui.Text(func() string {
						return t(s.tr, lang, "unattended.binaryPath", state.Get().BinaryPath)
					}).Style(mutedTextStyle, style.Width(style.Fill))
				})

				mygoui.Row().Style(style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
					mygoui.Show(func() bool {
						st := state.Get()
						return st.Supported && !st.Installed && !st.NeedsRepair
					}, func() {
						mygoui.Button(label("unattended.action.enable")).
							Label(label("unattended.action.enable")).
							Disabled(busy.Get).
							OnClick(func() { runInstall(false) })
					})

					mygoui.Show(func() bool {
						st := state.Get()
						return st.Supported && st.NeedsRepair
					}, func() {
						mygoui.Button(label("unattended.action.repair")).
							Label(label("unattended.action.repair")).
							Disabled(busy.Get).
							OnClick(func() { runInstall(true) })
					})

					mygoui.Show(func() bool {
						st := state.Get()
						return st.Supported && (st.Installed || st.DaemonInstalled || st.AgentInstalled)
					}, func() {
						mygoui.Button(label("unattended.action.disable")).
							Label(label("unattended.action.disable")).
							Disabled(busy.Get).
							OnClick(runUninstall)
					})

					mygoui.Show(func() bool {
						return state.Get().Supported
					}, func() {
						mygoui.Button(label("unattended.action.refresh")).
							Label(label("unattended.action.refresh")).
							Disabled(busy.Get).
							OnClick(refreshStatus)
					})

					mygoui.Show(busy.Get, func() {
						mygoui.Text(label("unattended.busy")).Style(mutedTextStyle)
					})
				})

				mygoui.Show(func() bool {
					return feedback.Get() != ""
				}, func() {
					mygoui.Text(feedback.Get).Style(style.FontSize(12), style.Width(style.Fill), style.Dynamic(func() style.Attr {
						tk := TokensFor(mygoui.Current().Theme().Dark)
						if feedbackErr.Get() {
							return style.TextColor(tk.Danger)
						}
						return style.TextColor(tk.TextMuted)
					}))
				})

				mygoui.Column().Style(warningBox(10, 12), style.Width(style.Fill), style.Gap(4)).Children(func() {
					mygoui.Text("• " + label("unattended.note.filevault")).Style(mutedTextStyle, style.Width(style.Fill))
					mygoui.Text("• " + label("unattended.note.permissions")).Style(mutedTextStyle, style.Width(style.Fill))
				})
			})
		})
	})
}
