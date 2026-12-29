package overlay

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const recoveryCopiedDismissDelay = 350 * time.Millisecond

var (
	// Dark frosted obsidian glass card for bottom-left recovery dock.
	colorRecoveryCardBg       = style.RGBA(18, 21, 29, 0.95)
	colorRecoveryCardBorder   = style.RGBA(255, 255, 255, 0.14)
	colorRecoveryText         = style.Hex("#F8FAFC")
	colorRecoveryTextSoft     = style.Hex("#CBD5E1")
	colorRecoveryMuted        = style.Hex("#94A3B8")
	colorRecoveryAmberDot     = style.Hex("#FBBF24")
	colorRecoverySuccessDot   = style.Hex("#4ADE80")
	colorRecoveryPreviewBg    = style.RGBA(255, 255, 255, 0.055)
	colorRecoveryPreviewBdr   = style.RGBA(255, 255, 255, 0.09)
	colorRecoverySecBtnBg      = style.RGBA(255, 255, 255, 0.07)
	colorRecoverySecBtnHover   = style.RGBA(255, 255, 255, 0.13)
	colorRecoverySecBtnPress   = style.RGBA(255, 255, 255, 0.18)
	colorRecoverySecBtnBorder  = style.RGBA(255, 255, 255, 0.12)
	colorRecoveryInsertReadyBg = style.RGBA(52, 211, 153, 0.16)
	colorRecoveryInsertHoverBg = style.RGBA(52, 211, 153, 0.24)
	colorRecoveryInsertPressBg = style.RGBA(52, 211, 153, 0.30)
	colorRecoveryInsertBorder  = style.RGBA(52, 211, 153, 0.45)
	colorRecoveryInsertText    = style.Hex("#A7F3D0")
	colorRecoveryWarnText      = style.Hex("#FCD34D")
	colorRecoveryCopiedBg      = style.Hex("#16A34A")
	colorRecoveryCopiedHover  = style.Hex("#15803D")
	colorRecoveryShadows      = []style.BoxShadow{
		{X: 0, Y: 1, Blur: 0, Spread: 0, Color: style.RGBA(255, 255, 255, 0.11), Inset: true},
		{X: 0, Y: 2, Blur: 6, Spread: 0, Color: style.RGBA(0, 0, 0, 0.28)},
		{X: 0, Y: 6, Blur: 16, Spread: -2, Color: style.RGBA(0, 0, 0, 0.42)},
	}
)

func recoveryReasonKey(reason domain.RecoveryReason) string {
	switch reason {
	case domain.RecoveryReasonFocusChanged:
		return "recovery.reason.focusChanged"
	case domain.RecoveryReasonNoEditable:
		return "recovery.reason.noEditable"
	case domain.RecoveryReasonSecureField:
		return "recovery.reason.secureField"
	case domain.RecoveryReasonSecureInput:
		return "recovery.reason.secureInput"
	case domain.RecoveryReasonUnconfirmed:
		return "recovery.reason.unconfirmed"
	default:
		return "recovery.reason.injectFailed"
	}
}

func formatRecoveryPreview(text string) string {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		if s := strings.TrimSpace(line); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

type recoveryRenderKey struct {
	visible       bool
	id            uint64
	expanded      bool
	copied        bool
	expandable    bool
	hasVisual     bool
	hasOrigin     bool
	canInsertBack bool
	originFocused bool
	hasMessage    bool
	originApp     string
}

func recoveryInsertLabel(tr *i18n.Translator, l domain.Language, originApp string) string {
	origin := strings.TrimSpace(originApp)
	if origin != "" {
		return tr.T(l, "recovery.insertInto", origin)
	}
	return tr.T(l, "recovery.insertOrigin")
}

// NewRecoveryView builds the reactive MyGo UI view for the independent
// bottom-left anti-loss recovery card.
func NewRecoveryView(ctrl domain.Controller, tr *i18n.Translator, hooks ...RecoveryViewHooks) func() {
	tr = translatorOrDefault(tr)
	var h RecoveryViewHooks
	if len(hooks) > 0 {
		h = hooks[0]
	}

	return func() {
		c := ui.Current()
		prepareTransparentOverlayView(c)

		snapSig, _ := subscribeSnapshots(c, ctrl)
		expanded := ui.NewSignal(false)
		copied := ui.NewSignal(false)
		var cancelCopiedTimer func()
		clearCopiedTimer := func() {
			if cancelCopiedTimer != nil {
				cancelCopiedTimer()
				cancelCopiedTimer = nil
			}
		}
		ui.OnCleanup(clearCopiedTimer)

		ui.Watch(func() domain.Theme {
			return snapSig.Get().Settings.Theme
		}, func(theme, _ domain.Theme) {
			applyOverlayTheme(c, theme)
			c.Root().Style(style.Background(style.Transparent))
		})

		ui.Watch(func() uint64 {
			return snapSig.Get().Recovery.ID
		}, func(cur, prev uint64) {
			if cur != prev {
				clearCopiedTimer()
				copied.Set(false)
				if expanded.Peek() {
					expanded.Set(false)
					if h.OnExpandChanged != nil {
						h.OnExpandChanged(false)
					}
				}
			}
		})

		lang := func() domain.Language {
			l := snapSig.Get().Settings.Language
			if l == "" {
				return domain.LanguageChinese
			}
			return l
		}

		dismiss := func() {
			clearCopiedTimer()
			copied.Set(false)
			if expanded.Peek() {
				expanded.Set(false)
				if h.OnExpandChanged != nil {
					h.OnExpandChanged(false)
				}
			}
			if rc, ok := ctrl.(domain.RecoveryController); ok {
				go func() {
					_ = rc.DismissRecovery(context.Background())
				}()
			}
		}

		copyAndDismiss := func() {
			rec := snapSig.Peek().Recovery
			if !recoveryIsActive(rec) || copied.Peek() {
				return
			}
			recID := rec.ID
			rc, ok := ctrl.(domain.RecoveryController)
			if !ok {
				return
			}
			go func() {
				if err := rc.CopyRecoveryResult(context.Background()); err != nil {
					return
				}
				c.Post(func() {
					if snapSig.Peek().Recovery.ID != recID {
						return
					}
					copied.Set(true)
					clearCopiedTimer()
					cancelCopiedTimer = c.After(recoveryCopiedDismissDelay, func() {
						cancelCopiedTimer = nil
						if snapSig.Peek().Recovery.ID == recID {
							go func() {
								_ = rc.DismissRecovery(context.Background())
							}()
						}
					})
				})
			}()
		}

		insertIntoOrigin := func() {
			rec := snapSig.Peek().Recovery
			if !recoveryIsActive(rec) || !rec.CanInsertBack {
				return
			}
			ri, ok := ctrl.(domain.RecoveryInsertController)
			if !ok {
				return
			}
			go func() {
				_ = ri.InsertRecoveryIntoOrigin(context.Background())
			}()
		}

		toggleExpand := func() {
			if !recoveryCanExpand(snapSig.Peek().Recovery.Text) {
				return
			}
			next := !expanded.Peek()
			expanded.Set(next)
			if h.OnExpandChanged != nil {
				h.OnExpandChanged(next)
			}
		}

		ui.Box().Style(
			style.Grow(1),
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Direction(style.Vertical),
			style.Justify(style.End),
			style.Align(style.Start),
			style.Padding(recoveryShadowPad),
			style.Background(style.Transparent),
		).Children(func() {
			ui.DynamicOn(func() recoveryRenderKey {
				rec := snapSig.Get().Recovery
				vis := recoveryIsActive(rec)
				return recoveryRenderKey{
					visible:       vis,
					id:            rec.ID,
					expanded:      expanded.Get(),
					copied:        copied.Get(),
					expandable:    vis && recoveryCanExpand(rec.Text),
					hasVisual:     vis && rec.VisualCount > 0,
					hasOrigin:     vis && rec.Reason == domain.RecoveryReasonFocusChanged && strings.TrimSpace(rec.OriginApp) != "",
					canInsertBack: vis && rec.CanInsertBack,
					originFocused: vis && rec.CanInsertBack && rec.OriginFocused,
					hasMessage:    vis && strings.TrimSpace(rec.Message.Key) != "",
					originApp:     strings.TrimSpace(rec.OriginApp),
				}
			}, func(key recoveryRenderKey) {
				if !key.visible {
					return
				}
				renderRecoveryCard(tr, snapSig, lang, key, toggleExpand, insertIntoOrigin, copyAndDismiss, dismiss)
			})
		})
	}
}

func renderRecoveryCard(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	key recoveryRenderKey,
	onToggleExpand func(),
	onInsert func(),
	onCopy func(),
	onDismiss func(),
) {
	ui.Column().Style(
		style.Width(recoveryCardWidth),
		style.Padding(12, 14),
		style.Gap(9),
		style.Radius(16),
		style.Background(colorRecoveryCardBg),
		style.BorderWidth(1),
		style.BorderColor(colorRecoveryCardBorder),
		style.Shadow(colorRecoveryShadows),
	).Children(func() {
		// Top row: status dot + reason badge + char/image stats + circular close button.
		ui.Row().Style(
			style.Width(style.Fill),
			style.Align(style.Center),
			style.Gap(7),
		).Children(func() {
			dotColor := colorRecoveryAmberDot
			if key.copied || key.originFocused {
				dotColor = colorRecoverySuccessDot
			}
			ui.Box().Style(
				style.Width(7),
				style.Height(7),
				style.Radius(999),
				style.Background(dotColor),
				style.NoShrink(true),
			)

			ui.Text(func() string {
				return tr.T(lang(), recoveryReasonKey(snapSig.Get().Recovery.Reason))
			}).Style(
				style.FontSize(12),
				style.FontWeight(style.Semibold),
				style.TextColor(colorRecoveryText),
				style.SingleLine(true),
				style.MaxLines(1),
				style.Ellipsis("…"),
				style.Shrink(1),
			)

			ui.Text(func() string {
				rec := snapSig.Get().Recovery
				n := utf8.RuneCountInString(strings.TrimSpace(rec.Text))
				meta := tr.T(lang(), "recovery.charCount", n)
				if rec.VisualCount > 0 {
					meta += " · " + tr.T(lang(), "recovery.imageCount", rec.VisualCount)
				}
				return meta
			}).Style(
				style.FontSize(11),
				style.FontWeight(style.Medium),
				style.TextColor(colorRecoveryMuted),
				style.FontFeatures("tnum"),
				style.NoWrap(true),
				style.MaxLines(1),
				style.NoShrink(true),
			)

			ui.Spacer()

			ui.ButtonBase().
				Label(func() string { return tr.T(lang(), "recovery.dismissAria") }).
				OnClick(onDismiss).
				Style(
					style.Width(22),
					style.Height(22),
					style.Radius(999),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Background(colorRecoverySecBtnBg),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(colorRecoverySecBtnHover)),
					style.Pressed(style.Background(colorRecoverySecBtnPress)),
					style.NoShrink(true),
				).
				Children(func() {
					drawIcon(iconClose, 9.5, colorRecoveryTextSoft)
				})
		})

		// Middle section: compact 1–3 line preview or scrollable full text when expanded.
		if key.expanded {
			ui.Box().Style(
				style.Width(style.Fill),
				style.Height(156),
				style.Padding(8, 10),
				style.Radius(10),
				style.Background(colorRecoveryPreviewBg),
				style.BorderWidth(1),
				style.BorderColor(colorRecoveryPreviewBdr),
			).Children(func() {
				ui.ScrollView().Style(
					style.Width(style.Fill),
					style.Height(style.Fill),
				).Children(func() {
					ui.Text(func() string {
						return strings.TrimSpace(snapSig.Get().Recovery.Text)
					}).Style(
						style.Width(style.Fill),
						style.FontSize(12.5),
						style.LineHeight(1.42),
						style.TextColor(colorRecoveryTextSoft),
					)
				})
			})
		} else {
			previewStyle := []style.Attr{
				style.Width(style.Fill),
				style.Padding(8, 10),
				style.Radius(10),
				style.Background(colorRecoveryPreviewBg),
				style.BorderWidth(1),
				style.BorderColor(colorRecoveryPreviewBdr),
			}
			if key.expandable {
				previewStyle = append(previewStyle, style.Cursor(style.CursorPointer))
				ui.ButtonBase().
					Label(func() string { return tr.T(lang(), "recovery.previewExpandAria") }).
					OnClick(onToggleExpand).
					Style(previewStyle...).
					Children(func() {
						ui.Text(func() string {
							return formatRecoveryPreview(snapSig.Get().Recovery.Text)
						}).Style(
							style.Width(style.Fill),
							style.FontSize(12.5),
							style.LineHeight(1.4),
							style.TextColor(colorRecoveryTextSoft),
							style.MaxLines(recoveryPreviewMaxLines),
							style.Ellipsis("…"),
						)
					})
			} else {
				ui.Box().Style(previewStyle...).Children(func() {
					ui.Text(func() string {
						return formatRecoveryPreview(snapSig.Get().Recovery.Text)
					}).Style(
						style.Width(style.Fill),
						style.FontSize(12.5),
						style.LineHeight(1.4),
						style.TextColor(colorRecoveryTextSoft),
						style.MaxLines(recoveryPreviewMaxLines),
						style.Ellipsis("…"),
					)
				})
			}
		}

		if key.hasMessage {
			ui.Text(func() string {
				msg := snapSig.Get().Recovery.Message
				if strings.TrimSpace(msg.Key) == "" {
					return ""
				}
				return tr.T(lang(), msg.Key, msg.Args...)
			}).Style(
				style.Width(style.Fill),
				style.FontSize(11),
				style.FontWeight(style.Medium),
				style.TextColor(colorRecoveryWarnText),
				style.SingleLine(true),
				style.MaxLines(1),
				style.Ellipsis("…"),
			)
		}

		// Bottom row: optional expand/origin cue on left + Close, Insert Back & Copy actions on right.
		ui.Row().Style(
			style.Width(style.Fill),
			style.Align(style.Center),
			style.Gap(6),
		).Children(func() {
			switch {
			case key.expandable:
				toggleKey := "recovery.expand"
				if key.expanded {
					toggleKey = "recovery.collapse"
				}
				ui.ButtonBase().
					Label(func() string { return tr.T(lang(), toggleKey) }).
					OnClick(onToggleExpand).
					Style(
						style.Height(28),
						style.Padding(0, 6),
						style.Radius(8),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Background(style.Transparent),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(colorRecoverySecBtnBg)),
						style.Pressed(style.Background(colorRecoverySecBtnHover)),
						style.NoShrink(true),
					).
					Children(func() {
						ui.Text(func() string { return tr.T(lang(), toggleKey) }).Style(
							style.FontSize(11.5),
							style.FontWeight(style.Medium),
							style.TextColor(colorRecoveryMuted),
							style.NoWrap(true),
							style.MaxLines(1),
						)
					})
			case key.hasOrigin && !key.canInsertBack:
				ui.Text(func() string {
					return tr.T(lang(), "recovery.originApp", snapSig.Get().Recovery.OriginApp)
				}).Style(
					style.FontSize(11),
					style.TextColor(colorRecoveryMuted),
					style.SingleLine(true),
					style.MaxLines(1),
					style.MaxWidth(132),
					style.Ellipsis("…"),
				)
			case key.originFocused && key.originApp != "":
				ui.Text(func() string {
					return tr.T(lang(), "recovery.originReturned", snapSig.Get().Recovery.OriginApp)
				}).Style(
					style.FontSize(11),
					style.FontWeight(style.Medium),
					style.TextColor(colorRecoveryInsertText),
					style.SingleLine(true),
					style.MaxLines(1),
					style.MaxWidth(104),
					style.Ellipsis("…"),
				)
			case key.hasOrigin:
				ui.Text(func() string {
					return tr.T(lang(), "recovery.originApp", snapSig.Get().Recovery.OriginApp)
				}).Style(
					style.FontSize(11),
					style.TextColor(colorRecoveryMuted),
					style.SingleLine(true),
					style.MaxLines(1),
					style.MaxWidth(104),
					style.Ellipsis("…"),
				)
			}

			ui.Spacer()

			// Secondary action: Close immediately without touching clipboard.
			ui.ButtonBase().
				Label(func() string { return tr.T(lang(), "recovery.close") }).
				OnClick(onDismiss).
				Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Height(30),
					style.Padding(0, 10),
					style.Radius(9),
					style.Background(colorRecoverySecBtnBg),
					style.BorderWidth(1),
					style.BorderColor(colorRecoverySecBtnBorder),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(colorRecoverySecBtnHover)),
					style.Pressed(style.Background(colorRecoverySecBtnPress)),
					style.NoShrink(true),
				).
				Children(func() {
					ui.Text(func() string { return tr.T(lang(), "recovery.close") }).Style(
						style.FontSize(12),
						style.FontWeight(style.Medium),
						style.TextColor(colorRecoveryTextSoft),
						style.NoWrap(true),
						style.MaxLines(1),
					)
				})

			if key.canInsertBack {
				insBg := colorRecoverySecBtnBg
				insHover := colorRecoverySecBtnHover
				insPress := colorRecoverySecBtnPress
				insBorder := colorRecoverySecBtnBorder
				insText := colorRecoveryTextSoft
				if key.originFocused {
					insBg = colorRecoveryInsertReadyBg
					insHover = colorRecoveryInsertHoverBg
					insPress = colorRecoveryInsertPressBg
					insBorder = colorRecoveryInsertBorder
					insText = colorRecoveryInsertText
				}
				ui.ButtonBase().
					Label(func() string { return recoveryInsertLabel(tr, lang(), snapSig.Get().Recovery.OriginApp) }).
					OnClick(onInsert).
					Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Height(30),
						style.Padding(0, 10),
						style.Radius(9),
						style.Background(insBg),
						style.BorderWidth(1),
						style.BorderColor(insBorder),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(insHover)),
						style.Pressed(style.Background(insPress)),
						style.NoShrink(true),
					).
					Children(func() {
						ui.Text(func() string { return recoveryInsertLabel(tr, lang(), snapSig.Get().Recovery.OriginApp) }).Style(
							style.FontSize(12),
							style.FontWeight(style.Semibold),
							style.TextColor(insText),
							style.SingleLine(true),
							style.MaxLines(1),
							style.MaxWidth(96),
							style.Ellipsis("…"),
						)
					})
			}

			// Primary action: Copy full text to clipboard with brief 350ms check feedback.
			copyBg := colorPrimaryBtnBg
			copyHover := colorPrimaryBtnHover
			copyPress := colorPrimaryBtnPressed
			copyLabelKey := "recovery.copy"
			copyIcon := iconCopy
			if key.copied {
				copyBg = colorRecoveryCopiedBg
				copyHover = colorRecoveryCopiedHover
				copyPress = colorRecoveryCopiedHover
				copyLabelKey = "recovery.copied"
				copyIcon = iconCheck
			}
			ui.ButtonBase().
				Label(func() string { return tr.T(lang(), copyLabelKey) }).
				OnClick(onCopy).
				Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Height(30),
					style.Padding(0, 12),
					style.Gap(5),
					style.Radius(9),
					style.Background(copyBg),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(copyHover)),
					style.Pressed(style.Background(copyPress)),
					style.NoShrink(true),
				).
				Children(func() {
					drawIcon(copyIcon, 12, colorPrimaryBtnText)
					ui.Text(func() string { return tr.T(lang(), copyLabelKey) }).Style(
						style.FontSize(12),
						style.FontWeight(style.Semibold),
						style.TextColor(colorPrimaryBtnText),
						style.NoWrap(true),
						style.MaxLines(1),
					)
				})
		})
	})
}
