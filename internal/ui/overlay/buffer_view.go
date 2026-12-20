package overlay

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

var (
	colorBufferConflictBg  = style.LightDark(style.RGBA(245, 158, 11, 0.09), style.RGBA(251, 191, 36, 0.12))
	colorBufferConflictBdr = style.LightDark(style.RGBA(217, 119, 6, 0.22), style.RGBA(251, 191, 36, 0.26))
	colorBufferErrorBg     = style.LightDark(style.RGBA(239, 68, 68, 0.08), style.RGBA(248, 113, 113, 0.12))
	colorBufferErrorBdr    = style.LightDark(style.RGBA(239, 68, 68, 0.20), style.RGBA(248, 113, 113, 0.24))
	colorBufferSummaryBg   = style.LightDark(style.RGBA(245, 158, 11, 0.12), style.RGBA(251, 191, 36, 0.16))
	colorBufferSummaryFg   = style.LightDark(style.Hex("#92400E"), style.Hex("#FDE68A"))
	colorBufferReturnBg    = style.LightDark(style.RGBA(37, 99, 235, 0.08), style.RGBA(96, 165, 250, 0.14))
	colorBufferReturnHover = style.LightDark(style.RGBA(37, 99, 235, 0.14), style.RGBA(96, 165, 250, 0.22))
	colorBufferReturnBdr   = style.LightDark(style.RGBA(37, 99, 235, 0.22), style.RGBA(96, 165, 250, 0.30))
	colorBufferReturnFg    = style.LightDark(style.Hex("#1D4ED8"), style.Hex("#93C5FD"))
	colorBufferDraftFade   = style.LightDark(style.RGBA(15, 23, 42, 0.56), style.RGBA(248, 250, 252, 0.58))
	colorBufferBtnDisabled = style.LightDark(style.RGBA(15, 23, 42, 0.30), style.RGBA(248, 250, 252, 0.30))
)

const (
	bufferSummaryFlashDuration = 1200 * time.Millisecond
	bufferCopiedFeedbackDelay  = 1200 * time.Millisecond
)

type bufferRenderKey struct {
	phase domain.BufferPhase
}

type bufferDraftSyncKey struct {
	sessionID string
	rev       uint64
	text      string
}

func targetAppLabel(app domain.ActiveAppContext) string {
	if name := strings.TrimSpace(app.AppName); name != "" {
		return name
	}
	if bid := strings.TrimSpace(app.BundleID); bid != "" {
		parts := strings.Split(bid, ".")
		return parts[len(parts)-1]
	}
	return ""
}

func bufferTargetSwitched(buf domain.BufferSnapshot) bool {
	if buf.TargetPinned {
		return false
	}
	if buf.InitialTarget.ProcessID == 0 || buf.ActiveTarget.ProcessID == 0 {
		return false
	}
	if buf.InitialTarget.ProcessID == buf.ActiveTarget.ProcessID {
		return false
	}
	return targetAppLabel(buf.InitialTarget) != ""
}

// buildBufferDiffRanges locates DiffHighlights spans inside text and maps them
// to glowing amber TextRanges that decay smoothly over 1.2s.
func buildBufferDiffRanges(text string, highlights []domain.CanvasSpan, alpha float32, isDark bool) []ui.TextRange {
	if alpha <= 0 || text == "" || len(highlights) == 0 {
		return nil
	}
	baseBg := colorCanvasCorrBgLight
	baseFg := colorCanvasCorrFgLight
	if isDark {
		baseBg = colorCanvasCorrBgDark
		baseFg = colorCanvasCorrFgDark
	}
	bg := baseBg.Alpha(float32(baseBg.A) / 255.0 * alpha)
	ranges := make([]ui.TextRange, 0, len(highlights))
	searchFrom := 0
	for _, sp := range highlights {
		needle := strings.TrimSpace(sp.Text)
		if needle == "" {
			continue
		}
		idx := strings.Index(text[searchFrom:], needle)
		if idx < 0 {
			idx = strings.Index(text, needle)
			if idx < 0 {
				continue
			}
		} else {
			idx += searchFrom
		}
		startRune := utf8.RuneCountInString(text[:idx])
		endRune := startRune + utf8.RuneCountInString(needle)
		searchFrom = idx + len(needle)
		ranges = append(ranges, ui.TextRange{
			Start:      startRune,
			End:        endRune,
			Background: bg,
			Color:      baseFg,
			Radius:     4,
			PaddingX:   2,
		})
	}
	return ranges
}

func drawPinIcon(size float32, c style.Color) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		col := p.Theme().Resolve(c)
		x, y, w, h := r.X, r.Y, r.W, r.H
		strokeW := max(size*0.11, 1.2)
		var path ui.Path
		path.MoveTo(x+w*0.58, y+h*0.14).
			LineTo(x+w*0.86, y+h*0.42).
			LineTo(x+w*0.72, y+h*0.52).
			LineTo(x+w*0.64, y+h*0.70).
			LineTo(x+w*0.30, y+h*0.36).
			LineTo(x+w*0.48, y+h*0.28).
			Close()
		p.StrokePath(&path, strokeW, col)
		var needle ui.Path
		needle.MoveTo(x+w*0.46, y+h*0.54).LineTo(x+w*0.18, y+h*0.82)
		p.StrokePath(&needle, strokeW*1.05, col)
	})
	return el
}

func drawReturnIcon(size float32, c style.Color) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		col := p.Theme().Resolve(c)
		x, y, w, h := r.X, r.Y, r.W, r.H
		strokeW := max(size*0.12, 1.2)
		var path ui.Path
		path.MoveTo(x+w*0.38, y+h*0.24).
			LineTo(x+w*0.18, y+h*0.44).
			LineTo(x+w*0.38, y+h*0.64)
		path.MoveTo(x+w*0.20, y+h*0.44).
			LineTo(x+w*0.62, y+h*0.44).
			QuadTo(x+w*0.82, y+h*0.44, x+w*0.82, y+h*0.64).
			QuadTo(x+w*0.82, y+h*0.80, x+w*0.64, y+h*0.80).
			LineTo(x+w*0.42, y+h*0.80)
		p.StrokePath(&path, strokeW, col)
	})
	return el
}

func drawTrashIcon(size float32, c style.Color) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		col := p.Theme().Resolve(c)
		x, y, w, h := r.X, r.Y, r.W, r.H
		strokeW := max(size*0.11, 1.2)
		var path ui.Path
		path.MoveTo(x+w*0.18, y+h*0.28).LineTo(x+w*0.82, y+h*0.28)
		path.MoveTo(x+w*0.38, y+h*0.28).LineTo(x+w*0.38, y+h*0.18).
			LineTo(x+w*0.62, y+h*0.18).LineTo(x+w*0.62, y+h*0.28)
		path.MoveTo(x+w*0.26, y+h*0.28).LineTo(x+w*0.30, y+h*0.82).
			LineTo(x+w*0.70, y+h*0.82).LineTo(x+w*0.74, y+h*0.28)
		p.StrokePath(&path, strokeW, col)
	})
	return el
}

// NewBufferView builds the reactive MyGo UI view for the persistent editable
// floating voice buffer.
func NewBufferView(ctrl domain.Controller, tr *i18n.Translator, hooks ...BufferViewHooks) func() {
	tr = translatorOrDefault(tr)
	var h BufferViewHooks
	if len(hooks) > 0 {
		h = hooks[0]
	}
	bc, _ := ctrl.(domain.BufferController)

	return func() {
		c := ui.Current()
		configureOverlayThemes(c)

		snapSig, levels := subscribeSnapshots(c, ctrl)

		ui.Watch(func() domain.Theme {
			return snapSig.Get().Settings.Theme
		}, func(theme, _ domain.Theme) {
			applyOverlayTheme(c, theme)
		})

		lang := func() domain.Language {
			l := snapSig.Get().Settings.Language
			if l == "" {
				return domain.LanguageEnglish
			}
			return l
		}

		isDark := func() bool {
			return snapSig.Get().Settings.Theme == domain.ThemeDark
		}

		// Independent draft signal so 50ms audio level updates never disturb
		// the TextArea cursor, focus, or selection.
		initialBuf := snapSig.Peek().Buffer
		draftSig := ui.NewSignal(initialBuf.DraftText)
		lastSyncedSession := initialBuf.SessionID
		lastSyncedRev := initialBuf.DraftRev
		suppressOnChange := false

		// Sync backend draft revisions into the editor only when DraftRev/SessionID
		// changes and the text actually differs from the local editor buffer.
		ui.Watch(func() bufferDraftSyncKey {
			b := snapSig.Get().Buffer
			return bufferDraftSyncKey{
				sessionID: b.SessionID,
				rev:       b.DraftRev,
				text:      b.DraftText,
			}
		}, func(key, _ bufferDraftSyncKey) {
			if key.sessionID == lastSyncedSession && key.rev == lastSyncedRev {
				return
			}
			lastSyncedSession = key.sessionID
			lastSyncedRev = key.rev
			if key.text != draftSig.Peek() {
				suppressOnChange = true
				draftSig.Set(key.text)
				suppressOnChange = false
			}
		})

		// 1.2s warm amber flash timeline triggered when a new AI merge summary arrives.
		summaryTimeline := ui.NewTimeline(ui.TimelineOptions{Paused: true, NonMotion: true})
		summaryFlash := summaryTimeline.Tween(ui.Tween{From: 1, To: 0, Duration: bufferSummaryFlashDuration})
		var lastSummaryKey string
		ui.Watch(func() string {
			b := snapSig.Get().Buffer
			if strings.TrimSpace(b.LastSummary) == "" {
				return ""
			}
			return b.SessionID + "|" + strconv.FormatUint(b.DraftRev, 10) + "|" + b.LastSummary
		}, func(key, _ string) {
			if key == "" {
				lastSummaryKey = ""
				summaryTimeline.Pause()
				return
			}
			if key != lastSummaryKey {
				lastSummaryKey = key
				summaryTimeline.Restart()
			}
		})

		copied := ui.NewSignal(false)
		var cancelCopiedTimer func()
		ui.OnCleanup(func() {
			if cancelCopiedTimer != nil {
				cancelCopiedTimer()
			}
		})

		copyDraft := func() {
			text := draftSig.Peek()
			if strings.TrimSpace(text) == "" {
				return
			}
			c.WriteClipboard(text)
			copied.Set(true)
			if cancelCopiedTimer != nil {
				cancelCopiedTimer()
			}
			cancelCopiedTimer = c.After(bufferCopiedFeedbackDelay, func() {
				cancelCopiedTimer = nil
				copied.Set(false)
			})
		}

		applyEdit := func() {
			if suppressOnChange || bc == nil {
				return
			}
			val := draftSig.Peek()
			go func() {
				_ = bc.ApplyBufferEdit(context.Background(), val)
			}()
		}

		startRecording := func() {
			if bc == nil {
				return
			}
			go func() {
				_ = bc.StartBufferRecording(context.Background())
			}()
		}

		stopRecording := func() {
			go func() {
				_ = ctrl.StopRecording(context.Background())
			}()
		}

		cancelRecording := func() {
			go func() {
				_ = ctrl.CancelRecording(context.Background())
			}()
		}

		undoRevision := func() {
			if bc == nil {
				return
			}
			go func() {
				_ = bc.UndoBufferRevision(context.Background())
			}()
		}

		clearDraft := func() {
			if bc == nil {
				return
			}
			go func() {
				_ = bc.ClearBuffer(context.Background())
			}()
		}

		closeBuffer := func() {
			if bc == nil {
				return
			}
			go func() {
				_ = bc.CloseBuffer(context.Background())
			}()
		}

		pinInitialTarget := func() {
			if bc == nil {
				return
			}
			go func() {
				_ = bc.SetBufferTargetPinned(context.Background(), true)
			}()
		}

		skipMerge := func() {
			if bc == nil {
				return
			}
			go func() {
				_ = bc.SkipBufferMerge(context.Background())
			}()
		}

		retryMerge := func() {
			if bc == nil {
				return
			}
			go func() {
				_ = bc.RetryBufferMerge(context.Background())
			}()
		}

		resolveConflict := func(apply bool) {
			if bc == nil {
				return
			}
			go func() {
				_ = bc.ResolveBufferConflict(context.Background(), apply)
			}()
		}

		sendBuffer := func() {
			if bc == nil {
				return
			}
			text := draftSig.Peek()
			if strings.TrimSpace(text) == "" {
				return
			}
			phase := snapSig.Peek().Buffer.Phase
			if phase == domain.BufferSending || phase == domain.BufferMerging || phase == domain.BufferRecording {
				return
			}
			if h.BeforeSend != nil {
				h.BeforeSend()
			}
			go func() {
				err := bc.CommitBufferSend(context.Background(), text)
				if h.AfterSend != nil {
					h.AfterSend(err)
				}
			}()
		}

		// Transparent outer frame sized to give elevation shadows clean room.
		ui.Column().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Align(style.Center),
				style.Justify(style.End),
				style.Padding(10, 20, 18, 20),
			).
			Children(func() {
				ui.Column().
					Label("Voice Buffer").
					Style(style.Dynamic(func() style.Attr {
						b := snapSig.Get().Buffer
						bg, border := colorPillBg, colorPillBorder
						switch b.Phase {
						case domain.BufferRecording:
							border = colorPillListenBdr
						case domain.BufferMerging:
							border = colorPillPolishBdr
						case domain.BufferError:
							border = colorPillErrorBdr
						}
						return style.Of(
							style.Width(style.Fill),
							style.MaxWidth(bufferCardMaxWidth),
							style.Align(style.Stretch),
							style.Radius(18),
							style.Background(bg),
							style.BorderWidth(1),
							style.BorderColor(border),
							style.Shadow(capsuleElevationShadows),
							style.Overflow(style.Clip),
							style.NoShrink(true),
						)
					})).
					Children(func() {
						// 1.5px top shimmer strip active only during AI merge.
						renderBufferTopShimmer(func() bool {
							return snapSig.Get().Buffer.Phase == domain.BufferMerging
						})

						ui.DynamicOn(func() bufferRenderKey {
							p := snapSig.Get().Buffer.Phase
							if p == domain.BufferClosed {
								p = domain.BufferEditing
							}
							return bufferRenderKey{phase: p}
						}, func(key bufferRenderKey) {
							switch key.phase {
							case domain.BufferRecording:
								renderBufferRecording(tr, snapSig, levels, lang, stopRecording, cancelRecording)
							default:
								renderBufferMain(bufferMainDeps{
									tr:               tr,
									snapSig:          snapSig,
									draftSig:         draftSig,
									summaryFlash:     summaryFlash,
									copied:           copied,
									lang:             lang,
									isDark:           isDark,
									onEdit:           applyEdit,
									onStartRec:       startRecording,
									onUndo:           undoRevision,
									onClear:          clearDraft,
									onCopy:           copyDraft,
									onSend:           sendBuffer,
									onClose:          closeBuffer,
									onPinInitial:     pinInitialTarget,
									onSkipMerge:      skipMerge,
									onRetryMerge:     retryMerge,
									onResolveConflict: resolveConflict,
								})
							}
						})
					})
			})
	}
}

func renderBufferTopShimmer(activeFn func() bool) {
	el := ui.Box().Style(
		style.Height(1.5),
		style.Align(style.Stretch),
		style.Dynamic(func() style.Attr {
			if activeFn() {
				return style.Background(colorDivider)
			}
			return style.Height(0)
		}),
	)
	active := false
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if !active || r.W <= 0 || r.H <= 0 {
			return
		}
		accent := p.Theme().Resolve(colorCanvasShimmerAccent)
		if p.ReduceMotion() {
			p.Fill(r, accent.Alpha(0.55), r.H/2)
			return
		}
		p.AnimationFrame()
		phase := float64(p.Now().UnixMilli()%1400) / 1400.0
		bandW := r.W * 0.36
		x := r.X - bandW + float32(phase)*(r.W+bandW)
		clipX := max(r.X, x)
		clipEnd := min(r.X+r.W, x+bandW)
		if clipEnd <= clipX {
			return
		}
		p.FillGradient(ui.Rect{X: clipX, Y: r.Y, W: clipEnd - clipX, H: r.H}, ui.LinearGradient{
			From:  accent.Alpha(0.05),
			To:    accent.Alpha(0.75),
			Angle: 90,
		}, r.H/2)
	})
	ui.Effect(func() {
		active = activeFn()
		el.Repaint()
	})
}

func renderBufferRecording(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	levels *ui.Signal[[]float32],
	lang func() domain.Language,
	onStop func(),
	onCancel func(),
) {
	modeAccent := func() style.Color {
		return modeAccentColor(snapSig.Get().Capsule.Mode)
	}
	modeGrad := func() (style.Color, style.Color) {
		return modeGradientColors(snapSig.Get().Capsule.Mode)
	}
	isRec := func() bool {
		return snapSig.Get().Buffer.Phase == domain.BufferRecording
	}
	hasDraft := func() bool {
		return strings.TrimSpace(snapSig.Get().Buffer.DraftText) != ""
	}
	liveText := func() string {
		s := snapSig.Get()
		if t := strings.TrimSpace(s.Buffer.PendingSpeech); t != "" {
			return t
		}
		if s.Capsule.Canvas != nil {
			if t := strings.TrimSpace(canvasPlainText(s.Capsule.Canvas)); t != "" {
				return t
			}
		}
		return strings.TrimSpace(s.Capsule.PartialText)
	}
	hasLive := func() bool { return liveText() != "" }

	// Draggable recording top bar.
	ui.Row().
		DragWindow().
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Height(40),
			style.Padding(0, 14),
			style.Gap(8),
		).
		Children(func() {
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(8),
				style.NoShrink(true),
			).Children(func() {
				audible := ui.NewMemo(func() bool {
					if !isRec() {
						return false
					}
					for _, lv := range levels.Get() {
						if lv > 0.01 {
							return true
						}
					}
					return false
				})
				PulseDot(modeAccent, audible.Get)
				WaveformView(levels.Get, isRec, modeGrad)
				ui.Text(func() string {
					return formatDurationMMSS(snapSig.Get().Capsule.Duration)
				}).Style(
					style.FontSize(12),
					style.FontWeight(style.Semibold),
					style.FontFeatures("tnum"),
					style.TextColor(style.Palette.Text),
					style.NoWrap(true),
					style.MinWidth(38),
					style.TextAlign(style.End),
				)
			})

			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(6),
				style.NoShrink(true),
			).Children(func() {
				ui.Box().Style(
					style.Padding(2, 8),
					style.Radius(999),
					style.Background(colorChipBg),
					style.BorderWidth(1),
					style.BorderColor(colorChipBorder),
				).Children(func() {
					ui.Text(func() string {
						s := snapSig.Get()
						eff := s.Capsule.Language
						if strings.TrimSpace(eff) == "" {
							eff = s.Settings.STT.Language
						}
						return formatCapsuleLangBadge(tr, lang(), eff)
					}).Style(
						style.FontSize(11),
						style.FontWeight(style.Semibold),
						style.TextColor(style.Palette.Text),
						style.NoWrap(true),
					)
				})
			})
		})

	ui.Box().Style(style.Height(1), style.Margin(0, 14), style.Background(colorDivider))

	// Body: faded existing draft summary (<= 2 lines) when appending + live transcript.
	ui.Column().Style(
		style.Align(style.Stretch),
		style.Padding(10, 14),
		style.Gap(8),
		style.MinHeight(64),
	).Children(func() {
		ui.Show(hasDraft, func() {
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Stretch),
				style.Gap(8),
			).Children(func() {
				ui.Box().Style(
					style.Width(2),
					style.Radius(1),
					style.Background(colorDivider),
					style.NoShrink(true),
				)
				ui.Text(func() string {
					return strings.TrimSpace(snapSig.Get().Buffer.DraftText)
				}).Style(
					style.FontSize(12.5),
					style.LineHeight(1.38),
					style.TextColor(colorBufferDraftFade),
					style.MaxLines(2),
					style.Ellipsis("…"),
					style.Grow(1),
					style.Width(0),
				)
			})
		})

		ui.Show(hasLive, func() {
			ui.Text(liveText).Style(
				style.FontSize(13.5),
				style.LineHeight(1.42),
				style.TextColor(style.Palette.Text),
				style.MaxLines(3),
				style.Ellipsis("…"),
			)
		})
	})

	ui.Box().Style(style.Height(1), style.Margin(0, 14), style.Background(colorDivider))

	// Minimal recording footer.
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.End),
		style.Height(42),
		style.Padding(0, 12),
		style.Gap(8),
	).Children(func() {
		bufferSecondaryButton(
			func() string { return tr.T(lang(), "buffer.cancel") },
			nil,
			func() bool { return false },
			onCancel,
		)
		bufferPrimaryButton(
			func() string { return tr.T(lang(), "buffer.stopAndWrite") },
			func() bool { return false },
			onStop,
		)
	})
}

type bufferMainDeps struct {
	tr                *i18n.Translator
	snapSig           *ui.Signal[domain.AppSnapshot]
	draftSig          *ui.Signal[string]
	summaryFlash      *ui.Memo[float32]
	copied            *ui.Signal[bool]
	lang              func() domain.Language
	isDark            func() bool
	onEdit            func()
	onStartRec        func()
	onUndo            func()
	onClear           func()
	onCopy            func()
	onSend            func()
	onClose           func()
	onPinInitial      func()
	onSkipMerge       func()
	onRetryMerge      func()
	onResolveConflict func(bool)
}

func renderBufferMain(d bufferMainDeps) {
	isMerging := func() bool { return d.snapSig.Get().Buffer.Phase == domain.BufferMerging }
	isSending := func() bool { return d.snapSig.Get().Buffer.Phase == domain.BufferSending }
	isError := func() bool { return d.snapSig.Get().Buffer.Phase == domain.BufferError }
	isMergeFailed := func() bool {
		return d.snapSig.Get().Buffer.Message.Key == "buffer.mergeFailed"
	}
	hasSummary := func() bool {
		return strings.TrimSpace(d.snapSig.Get().Buffer.LastSummary) != "" && !isMerging()
	}
	hasConflict := func() bool {
		return d.snapSig.Get().Buffer.Conflict != nil
	}
	hasDraft := func() bool {
		return strings.TrimSpace(d.draftSig.Get()) != ""
	}
	canSend := func() bool {
		return hasDraft() && !isMerging() && !isSending()
	}
	canUndo := func() bool {
		return d.snapSig.Get().Buffer.CanUndo && !isMerging() && !isSending()
	}
	showTargetBadge := func() bool {
		b := d.snapSig.Get().Buffer
		return targetAppLabel(b.ActiveTarget) != ""
	}
	showReturnBtn := func() bool {
		return bufferTargetSwitched(d.snapSig.Get().Buffer)
	}

	// Top draggable header (36px).
	ui.Row().
		DragWindow().
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Height(36),
			style.Padding(0, 10, 0, 13),
			style.Gap(8),
		).
		Children(func() {
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(6),
				style.Grow(1),
				style.Width(0),
			).Children(func() {
				ui.Show(isMerging, func() {
					SparklePulse()
					ui.Text(func() string { return d.tr.T(d.lang(), "buffer.merging") }).Style(
						style.FontSize(12),
						style.FontWeight(style.Semibold),
						style.TextColor(colorPolishAccent),
						style.NoWrap(true),
					)
				})

				ui.Show(func() bool { return !isMerging() && showTargetBadge() }, func() {
					ui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(5),
						style.Padding(2, 8),
						style.Radius(999),
						style.Background(colorChipBg),
						style.BorderWidth(1),
						style.BorderColor(colorChipBorder),
						style.NoShrink(true),
					).Children(func() {
						ui.Text(func() string {
							lbl := targetAppLabel(d.snapSig.Get().Buffer.ActiveTarget)
							return d.tr.T(d.lang(), "buffer.targetArrow", lbl)
						}).Style(
							style.FontSize(11.5),
							style.FontWeight(style.Medium),
							style.TextColor(style.Palette.Text),
							style.NoWrap(true),
							style.MaxLines(1),
						)
					})
				})

				ui.Show(func() bool { return !isMerging() && showReturnBtn() }, func() {
					ui.ButtonBase().
						Label(func() string {
							return d.tr.T(d.lang(), "buffer.returnToTarget", targetAppLabel(d.snapSig.Get().Buffer.InitialTarget))
						}).
						OnClick(d.onPinInitial).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Gap(4),
							style.Padding(2, 8),
							style.Radius(999),
							style.Background(colorBufferReturnBg),
							style.BorderWidth(1),
							style.BorderColor(colorBufferReturnBdr),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(colorBufferReturnHover)),
							style.NoShrink(true),
						).
						Children(func() {
							drawReturnIcon(11, colorBufferReturnFg)
							ui.Text(func() string {
								return d.tr.T(d.lang(), "buffer.returnToTarget", targetAppLabel(d.snapSig.Get().Buffer.InitialTarget))
							}).Style(
								style.FontSize(11),
								style.FontWeight(style.Semibold),
								style.TextColor(colorBufferReturnFg),
								style.NoWrap(true),
								style.MaxLines(1),
							)
						})
				})

				ui.Show(func() bool { return !isMerging() && !showTargetBadge() }, func() {
					ui.Text(func() string { return d.tr.T(d.lang(), "buffer.title") }).Style(
						style.FontSize(12),
						style.FontWeight(style.Medium),
						style.TextColor(style.Palette.TextMuted),
						style.NoWrap(true),
					)
				})
			})

			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(6),
				style.NoShrink(true),
			).Children(func() {
				ui.Show(isMerging, func() {
					ui.ButtonBase().
						Label(func() string { return d.tr.T(d.lang(), "buffer.skipMerge") }).
						OnClick(d.onSkipMerge).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Padding(3, 9),
							style.Radius(999),
							style.Background(colorSkipBg),
							style.BorderWidth(1),
							style.BorderColor(colorSkipBorder),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(colorSkipHover)),
							style.NoShrink(true),
						).
						Children(func() {
							ui.Text(func() string { return d.tr.T(d.lang(), "buffer.skipMerge") }).Style(
								style.FontSize(11),
								style.FontWeight(style.Semibold),
								style.TextColor(colorSkipText),
								style.NoWrap(true),
							)
						})
				})

				capsuleCancelButton(func() string { return d.tr.T(d.lang(), "buffer.close") }, d.onClose)
			})
		})

	ui.Box().Style(style.Height(1), style.Background(colorDivider))

	// Short AI rewrite summary line with 1.2s warm amber flash.
	ui.Show(hasSummary, func() {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.Padding(5, 14),
			style.Dynamic(func() style.Attr {
				flash := d.summaryFlash.Get()
				if flash <= 0.01 {
					return style.Background(style.Transparent)
				}
				return style.Background(colorBufferSummaryBg.Alpha(float32(colorBufferSummaryBg.A) / 255.0 * (0.25 + 0.75*flash)))
			}),
		).Children(func() {
			drawIcon(iconSparkle, 10, colorBufferSummaryFg)
			ui.Text(func() string {
				return strings.TrimSpace(d.snapSig.Get().Buffer.LastSummary)
			}).Style(
				style.FontSize(11.5),
				style.FontWeight(style.Medium),
				style.TextColor(colorBufferSummaryFg),
				style.NoWrap(true),
				style.MaxLines(1),
				style.Ellipsis("…"),
				style.Grow(1),
				style.Width(0),
			)
		})
	})

	// Conflict strip when user edited the draft while AI merge was in flight.
	ui.Show(hasConflict, func() {
		ui.Column().Style(
			style.Align(style.Stretch),
			style.Background(colorBufferConflictBg),
		).Children(func() {
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Padding(6, 14),
				style.Gap(8),
			).Children(func() {
				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(6),
					style.Grow(1),
					style.Width(0),
				).Children(func() {
					drawIcon(iconAlert, 12, colorManualIconFg)
					ui.Text(func() string { return d.tr.T(d.lang(), "buffer.conflictTitle") }).Style(
						style.FontSize(12),
						style.FontWeight(style.Medium),
						style.TextColor(colorBufferSummaryFg),
						style.NoWrap(true),
						style.MaxLines(1),
						style.Ellipsis("…"),
					)
				})
				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(6),
					style.NoShrink(true),
				).Children(func() {
					bufferSecondaryButton(
						func() string { return d.tr.T(d.lang(), "buffer.conflictKeep") },
						nil,
						func() bool { return false },
						func() { d.onResolveConflict(false) },
					)
					bufferPrimaryButton(
						func() string { return d.tr.T(d.lang(), "buffer.conflictApply") },
						func() bool { return false },
						func() { d.onResolveConflict(true) },
					)
				})
			})
			ui.Box().Style(style.Height(1), style.Background(colorBufferConflictBdr))
		})
	})

	// Borderless transparent TextArea for direct editing + CJK IME input.
	ui.Box().Style(
		style.Align(style.Stretch),
		style.Padding(10, 14),
	).Children(func() {
		var ta *ui.TextAreaElement
		ta = ui.TextAreaBase(d.draftSig).
			Placeholder(func() string { return d.tr.T(d.lang(), "buffer.placeholder") }).
			Lines(3, 10).
			ReadOnly(func() bool { return isMerging() || isSending() }).
			TextRanges(func() []ui.TextRange {
				b := d.snapSig.Get().Buffer
				return buildBufferDiffRanges(d.draftSig.Get(), b.DiffHighlights, d.summaryFlash.Get(), d.isDark())
			}).
			OnChange(d.onEdit).
			OnSubmit(func() {
				if ta.Composing() {
					return
				}
				d.onSend()
			})
		ta.Label(func() string { return d.tr.T(d.lang(), "buffer.title") }).
			Style(
				style.Width(style.Fill),
				style.Background(style.Transparent),
				style.BorderWidth(0),
				style.Padding(0),
				style.FontSize(13.5),
				style.LineHeight(1.45),
				style.TextColor(style.Palette.Text),
				style.MaxHeight(210),
			).
			OnKey(func(ev ui.KeyEvent) bool {
				if ta.Composing() {
					return false
				}
				if ev.Key == ui.KeyEnter && (ev.Mods&ui.Cmd != 0) {
					d.onSend()
					return true
				}
				if ev.Key == ui.KeyEscape {
					d.onClose()
					return true
				}
				return false
			})
	})

	// Inline error strip preserving draft on send failure or AI merge fallback.
	ui.Show(func() bool { return isError() || isMergeFailed() }, func() {
		ui.Column().Style(
			style.Align(style.Stretch),
			style.Background(colorBufferErrorBg),
		).Children(func() {
			ui.Box().Style(style.Height(1), style.Background(colorBufferErrorBdr))
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Padding(6, 14),
				style.Gap(8),
			).Children(func() {
				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(6),
					style.Grow(1),
					style.Width(0),
				).Children(func() {
					drawIcon(iconAlert, 12, colorPillErrText)
					ui.Text(func() string {
						s := d.snapSig.Get()
						fallback := "buffer.sendFailed"
						if isMergeFailed() {
							fallback = "buffer.mergeFailed"
						}
						return translateMessage(d.tr, s.Settings.Language, s.Buffer.Message, fallback)
					}).Style(
						style.FontSize(11.5),
						style.FontWeight(style.Medium),
						style.TextColor(colorPillErrText),
						style.NoWrap(true),
						style.MaxLines(1),
						style.Ellipsis("…"),
					)
				})

				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(6),
					style.NoShrink(true),
				).Children(func() {
					ui.Show(isMergeFailed, func() {
						bufferSecondaryButton(
							func() string { return d.tr.T(d.lang(), "buffer.retryMerge") },
							nil,
							func() bool { return false },
							d.onRetryMerge,
						)
					})
					ui.Show(func() bool { return isError() && !isMergeFailed() }, func() {
						bufferSecondaryButton(
							func() string { return d.tr.T(d.lang(), "buffer.retrySend") },
							nil,
							func() bool { return !hasDraft() },
							d.onSend,
						)
					})
				})
			})
		})
	})

	ui.Box().Style(style.Height(1), style.Margin(0, 14), style.Background(colorDivider))

	// Minimal bottom action bar (42px).
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Height(42),
		style.Padding(0, 12),
		style.Gap(8),
	).Children(func() {
		// Left: Continue speaking, Undo AI edit / Undo clear, Clear.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			bufferSecondaryButton(
				func() string { return d.tr.T(d.lang(), "buffer.continueSpeaking") },
				func(col style.Color) { drawIcon(iconMic, 11.5, col) },
				func() bool { return isMerging() || isSending() },
				d.onStartRec,
			)
			bufferSecondaryButton(
				func() string {
					key := d.snapSig.Get().Buffer.UndoLabelKey
					if key == "" {
						key = "buffer.undoAI"
					}
					return d.tr.T(d.lang(), key)
				},
				func(col style.Color) { drawIcon(iconReset, 11.5, col) },
				func() bool { return !canUndo() },
				d.onUndo,
			)
			bufferSecondaryButton(
				func() string { return d.tr.T(d.lang(), "buffer.clear") },
				func(col style.Color) { drawTrashIcon(11.5, col) },
				func() bool { return !hasDraft() || isMerging() || isSending() },
				d.onClear,
			)
		})

		// Right: Copy, Send ⌘↵.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			bufferSecondaryButton(
				func() string {
					if d.copied.Get() {
						return d.tr.T(d.lang(), "buffer.copied")
					}
					return d.tr.T(d.lang(), "buffer.copy")
				},
				func(col style.Color) {
					if d.copied.Get() {
						drawIcon(iconCheck, 11.5, colorPillSuccText)
					} else {
						drawIcon(iconCopy, 11.5, col)
					}
				},
				func() bool { return !hasDraft() },
				d.onCopy,
			)
			bufferPrimaryButton(
				func() string {
					if isSending() {
						return d.tr.T(d.lang(), "buffer.sending")
					}
					return d.tr.T(d.lang(), "buffer.sendHint")
				},
				func() bool { return !canSend() },
				d.onSend,
			)
		})
	})
}

func bufferSecondaryButton(
	label func() string,
	icon func(style.Color),
	disabled func() bool,
	onClick func(),
) {
	ui.ButtonBase().
		Label(label).
		Disabled(disabled).
		OnClick(onClick).
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Height(26),
			style.Padding(0, 9),
			style.Gap(4),
			style.Radius(8),
			style.Background(colorChipBg),
			style.BorderWidth(1),
			style.BorderColor(colorChipBorder),
			style.NoShrink(true),
			style.Dynamic(func() style.Attr {
				if disabled() {
					return style.Of(
						style.Opacity(0.45),
						style.Cursor(style.CursorDefault),
					)
				}
				return style.Of(
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(colorChipHover)),
					style.Pressed(style.Background(colorChipPressed)),
				)
			}),
		).
		Children(func() {
			if icon != nil {
				ui.DynamicOn(disabled, func(off bool) {
					col := style.Palette.Text
					if off {
						col = colorBufferBtnDisabled
					}
					icon(col)
				})
			}
			ui.Text(label).Style(
				style.FontSize(11.5),
				style.FontWeight(style.Medium),
				style.NoWrap(true),
				style.MaxLines(1),
				style.Dynamic(func() style.Attr {
					if disabled() {
						return style.TextColor(colorBufferBtnDisabled)
					}
					return style.TextColor(style.Palette.Text)
				}),
			)
		})
}

func bufferPrimaryButton(
	label func() string,
	disabled func() bool,
	onClick func(),
) {
	ui.ButtonBase().
		Label(label).
		Disabled(disabled).
		OnClick(onClick).
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Height(26),
			style.Padding(0, 11),
			style.Gap(5),
			style.Radius(8),
			style.NoShrink(true),
			style.Dynamic(func() style.Attr {
				if disabled() {
					return style.Of(
						style.Background(colorPrimaryBtnBg.Alpha(0.35)),
						style.Cursor(style.CursorDefault),
					)
				}
				return style.Of(
					style.Background(colorPrimaryBtnBg),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(colorPrimaryBtnHover)),
					style.Pressed(style.Background(colorPrimaryBtnPressed)),
				)
			}),
		).
		Children(func() {
			ui.Text(label).Style(
				style.FontSize(11.5),
				style.FontWeight(style.Semibold),
				style.TextColor(colorPrimaryBtnText),
				style.NoWrap(true),
				style.MaxLines(1),
			)
		})
}
