package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// Onboarding is a one-time setup flag. After it completes, missing macOS
// permissions used to be silent: CheckPermissions updated the snapshot, but
// the workspace never reopened a guide. This flow fills that gap without
// locking the app — Later returns to the workspace, and the sidebar keeps
// a way back until every required permission is granted.

func (s *appState) watchPermissionGuide() {
	watchChange(s.onboarding.Get, func(active bool) {
		if !active {
			s.considerLaunchPermissionGuide()
		}
	})
}

func (s *appState) pollPermissions() {
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.refreshPermissions()
			}
		}
	}()
}

func (s *appState) notePermissionStatus(st domain.PermissionStatus) {
	s.permStatus.Set(st)
	provider := s.snap.Peek().Settings.STT.Provider
	if permissionStatusKnown(st) && len(missingRequiredPermissions(st, provider)) == 0 && s.permGuideOpen.Peek() {
		s.permGuideOpen.Set(false)
	}
	s.considerLaunchPermissionGuide()
}

// considerLaunchPermissionGuide opens the guide once, on the first known
// status after onboarding, when a required permission is missing. Later
// losses stay in the sidebar so an in-progress session is not interrupted.
func (s *appState) considerLaunchPermissionGuide() {
	if s.permLaunchDecided || s.permGuideDismissed {
		return
	}
	if s.onboarding.Peek() {
		return
	}
	st := s.permStatus.Peek()
	if !permissionStatusKnown(st) {
		return
	}
	s.permLaunchDecided = true
	if len(missingRequiredPermissions(st, s.snap.Peek().Settings.STT.Provider)) > 0 {
		s.openPermissionGuide()
	}
}

func (s *appState) openPermissionGuide() {
	provider := s.snap.Peek().Settings.STT.Provider
	s.permGuideStep.Set(firstPermissionGuideStep(provider, s.permStatus.Peek()))
	s.permGuideOpen.Set(true)
}

func (s *appState) dismissPermissionGuide() {
	s.permGuideDismissed = true
	s.permLaunchDecided = true
	s.permGuideOpen.Set(false)
}

func (s *appState) openPermissionSettingsPage() {
	s.dismissPermissionGuide()
	s.openSettingsTab(2) // Basics & Permissions
}

func capsuleSuggestsPermissionIssue(cs domain.CapsuleState) bool {
	if cs.Phase != domain.CapsuleError {
		return false
	}
	switch cs.Message.Key {
	case "capsule.errors.accessibility_required", "capsule.errors.audio_failed", "capsule.errors.stt_failed":
		return true
	default:
		return false
	}
}

func joinPermissionNames(tr *i18n.Translator, lang domain.Language, perms []domain.Permission) string {
	names := make([]string, len(perms))
	for i, p := range perms {
		names[i] = permissionTitle(tr, lang, p)
	}
	sep := ", "
	if strings.HasPrefix(strings.ToLower(string(lang)), "zh") {
		sep = "、"
	}
	return strings.Join(names, sep)
}

func renderPermissionGuide(s *appState) {
	c := mygoui.Current()
	titleBar := c.TitleBar()
	mygoui.Dynamic(func() {
		lang := s.lang.Get()
		provider := s.snap.Get().Settings.STT.Provider
		status := s.permStatus.Get()
		steps := permissionGuideSteps(provider)
		step := s.permGuideStep.Get()
		if step < 0 || step >= len(steps) {
			step = 0
		}
		renderPermissionGuideContent(s, titleBar, lang, status, steps, step)
	})
}

func renderPermissionGuideContent(
	s *appState,
	titleBar mygoui.Reader[mygoui.TitleBar],
	lang domain.Language,
	status domain.PermissionStatus,
	steps []permissionGuideStep,
	step int,
) {
	current := steps[step]
	perm := current.Perm
	title := permissionTitle(s.tr, lang, perm)
	granted := permissionStateFromStatus(status, perm) == domain.PermissionGranted
	stateLabel, stateTone := permissionStateLabel(s.tr, lang, permissionStateFromStatus(status, perm))
	binary := t(s.tr, lang, "permissions.guide.notGranted")
	if granted {
		binary = t(s.tr, lang, "permissions.guide.granted")
	}
	role := t(s.tr, lang, "permissions.guide.recommended")
	if current.Required {
		role = t(s.tr, lang, "permissions.guide.required")
	}
	missing := 0
	for _, item := range steps {
		if item.Required && permissionNeedsAttention(permissionStateFromStatus(status, item.Perm)) {
			missing++
		}
	}
	ready := permissionStatusKnown(status) && missing == 0
	last := step >= len(steps)-1

	mygoui.Column().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(style.Palette.Background),
	).Children(func() {
		mygoui.Row().DragWindow().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Dynamic(func() style.Attr {
				tb := titleBar.Get()
				topPad := max(tb.Bottom+6, 16)
				return style.Padding(topPad, 28, 12, 28)
			}),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
			style.Gap(12),
		).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(10), style.Grow(1), style.Width(0)).Children(func() {
				brandBadge(28, 19, 8)
				mygoui.Column().Style(style.Gap(1), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Text(t(s.tr, lang, "permissions.guide.title")).Style(style.FontSize(15), style.FontWeight(style.Semibold), style.SingleLine(true))
					mygoui.Text(t(s.tr, lang, "permissions.guide.step", step+1, len(steps))).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
				})
			})
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
				for i := range steps {
					idx := i
					mygoui.Box().Style(
						style.Width(22),
						style.Height(22),
						style.Radius(11),
						style.Align(style.Center),
						style.Justify(style.Center),
						func() style.Attr {
							tk := TokensFor(mygoui.Current().Theme().Dark)
							switch {
							case step == idx:
								return style.Of(style.Background(tk.Accent), style.TextColor(style.RGB(255, 255, 255)))
							case idx < step:
								return style.Of(style.Background(tk.SuccessSoft), style.TextColor(tk.Success))
							default:
								return style.Of(style.Background(tk.Border.Alpha(0.5)), style.TextColor(tk.TextMuted))
							}
						}(),
					).Children(func() {
						mygoui.Text(fmt.Sprintf("%d", idx+1)).Style(style.FontSize(11), style.FontWeight(style.Semibold))
					})
				}
			})
		})

		mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
			mygoui.Column().Style(
				style.Width(style.Fill),
				style.Align(style.Center),
				style.Padding(28, 32),
			).Children(func() {
				mygoui.Column().Style(
					cardStyle,
					style.Width(style.Fill),
					style.MaxWidth(640),
					style.Padding(24),
					style.Gap(14),
				).Children(func() {
					mygoui.Text(t(s.tr, lang, "permissions.guide.subtitle")).Style(mutedTextStyle)
					mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						mygoui.Text(title).Style(pageTitleStyle)
						if current.Required {
							statusBadge(role, toneWarning)
						} else {
							statusBadge(role, toneInfo)
						}
						if granted {
							statusBadge(binary, toneSuccess)
						} else {
							statusBadge(binary, toneDanger)
						}
						statusBadge(stateLabel, stateTone)
					})
					mygoui.Text(permissionDesc(s.tr, lang, perm)).Style(style.FontSize(13), style.TextColor(style.Palette.Text))
					if !current.Required {
						mygoui.Text(t(s.tr, lang, "permissions.guide.recommendedHint")).Style(mutedTextStyle)
					}
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						mygoui.Button(t(s.tr, lang, "permissions.request")).
							Label(fmt.Sprintf("%s %s", t(s.tr, lang, "permissions.request"), title)).
							Disabled(granted).
							OnClick(func() { s.requestPermission(perm) })
						mygoui.Button(t(s.tr, lang, "permissions.openSettings")).
							Label(fmt.Sprintf("%s %s", t(s.tr, lang, "permissions.openSettings"), title)).
							OnClick(func() { s.openPermissionSettings(perm) })
						mygoui.Button(t(s.tr, lang, "permissions.recheck")).OnClick(s.refreshPermissions)
					})
				})
			})
		})

		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Padding(14, 28),
			style.BorderWidth(1, 0, 0, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
			style.Gap(10),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Button(t(s.tr, lang, "permissions.guide.later")).OnClick(s.dismissPermissionGuide)
				mygoui.Button(t(s.tr, lang, "permissions.guide.viewInSettings")).OnClick(s.openPermissionSettingsPage)
			})
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				if step > 0 {
					mygoui.Button(t(s.tr, lang, "permissions.guide.back")).OnClick(func() {
						s.permGuideStep.Update(func(v int) int { return max(0, v-1) })
					})
				}
				advance := t(s.tr, lang, "permissions.guide.next")
				if last || ready {
					advance = t(s.tr, lang, "permissions.guide.done")
				}
				mygoui.PrimaryButton(advance).OnClick(func() {
					if last || ready {
						s.dismissPermissionGuide()
						return
					}
					s.permGuideStep.Update(func(v int) int { return min(len(steps)-1, v+1) })
				})
			})
		})
	})
}

func renderPermissionSidebarAlert(s *appState, lang domain.Language) {
	mygoui.Show(func() bool {
		return len(missingRequiredPermissions(s.permStatus.Get(), s.snap.Get().Settings.STT.Provider)) > 0
	}, func() {
		action := t(s.tr, lang, "permissions.sidebar.action")
		mygoui.ButtonBase().
			Label(action).
			OnClick(s.openPermissionGuide).
			Style(
				style.Width(style.Fill),
				style.Padding(8, 10),
				style.Radius(10),
				style.BorderWidth(1),
				style.Gap(3),
				style.Cursor(style.CursorPointer),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					tk := TokensFor(mygoui.Current().Theme().Dark)
					return style.Of(
						style.Background(tk.WarningSoft),
						style.BorderColor(tk.Warning.Alpha(0.42)),
					)
				}),
				style.Hover(style.BorderColor(style.Palette.Warning)),
			).
			Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
					mygoui.Box().Style(
						style.Width(7),
						style.Height(7),
						style.Radius(3.5),
						style.NoShrink(true),
						style.Background(style.Palette.Warning),
					)
					mygoui.Text(t(s.tr, lang, "permissions.sidebar.title")).Style(
						style.FontSize(12),
						style.FontWeight(style.Semibold),
						style.TextColor(style.Palette.Warning),
						style.SingleLine(true),
						style.Grow(1),
					)
				})
				mygoui.Text(func() string {
					missing := missingRequiredPermissions(s.permStatus.Get(), s.snap.Get().Settings.STT.Provider)
					if len(missing) == 0 {
						return ""
					}
					return t(s.tr, lang, "permissions.sidebar.summary", len(missing), joinPermissionNames(s.tr, lang, missing))
				}).Style(
					style.FontSize(11),
					style.TextColor(style.Palette.Text),
					style.MaxLines(2),
				)
				mygoui.Text(action).Style(
					style.FontSize(11),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Warning),
					style.SingleLine(true),
				)
			})
	})
}
