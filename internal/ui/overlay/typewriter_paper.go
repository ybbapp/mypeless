package overlay

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	capsulePaperLineH           = 20
	capsulePaperMaxVisibleLines = 9
	capsulePaperMaxVisibleH     = 181 // exact 9-line viewport so scrolled bottom never half-clips a top line
	capsulePaperEditMaxVisibleH = capsulePaperMaxVisibleLines * capsulePaperLineH
	capsulePaperChromeH         = 50  // header (18) + divider (1) + 2*gap (8) + vpad (11) + border (2) + outer gap (10)
	capsuleTypewriterMaxHeight  = 413 // 182 + 50 + 181
	paperEditDebounceDelay      = 400 * time.Millisecond
)

// CapsuleViewHooks allows CapsuleWindow to observe paper edit focus transitions
// without coupling the view directly to *mygo.Window.
type CapsuleViewHooks struct {
	OnPaperEditChanged func(editing bool)
}

// paperTextKeys lists Wave 2 i18n keys with built-in zh/en fallbacks so Wave 1
// does not touch internal/i18n/locales/*.json.
func translatePaperText(tr *i18n.Translator, lang domain.Language, key, zhFallback, enFallback string, args ...any) string {
	tr = translatorOrDefault(tr)
	if got := tr.T(lang, key, args...); got != key {
		return got
	}
	base, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(string(lang), "_", "-")), "-")
	tmpl := enFallback
	if base == "zh" {
		tmpl = zhFallback
	}
	if len(args) == 0 {
		return tmpl
	}
	return fmt.Sprintf(tmpl, args...)
}

func paperBodyHeightForLines(paperLines int, editing bool) int {
	if editing {
		lines := paperLines
		if lines < 2 {
			lines = 2
		}
		if lines > capsulePaperMaxVisibleLines {
			lines = capsulePaperMaxVisibleLines
		}
		return lines * capsulePaperLineH
	}
	if paperLines <= 0 {
		return 0
	}
	h := paperLines*capsulePaperLineH + 1
	if h > capsulePaperMaxVisibleH {
		h = capsulePaperMaxVisibleH
	}
	return h
}

func desiredTypewriterCapsuleHeight(totalLines int) int {
	if totalLines <= 0 {
		return capsuleCompactHeight
	}
	switch totalLines {
	case 1:
		return capsuleSubtitle1LineHeight
	case 2:
		return capsuleSubtitle2LineHeight
	case 3:
		return capsuleSubtitle3LineHeight
	default:
		paperLines := totalLines - capsuleTranscriptMaxLines
		bodyH := paperBodyHeightForLines(paperLines, false)
		return min(capsuleSubtitle3LineHeight+capsulePaperChromeH+bodyH, capsuleTypewriterMaxHeight)
	}
}

func canEditCapsulePaper(cs domain.CapsuleState) bool {
	return cs.Phase == domain.CapsuleListening
}

// paperEditState manages the upper typewriter paper sheet's edit buffer,
// 400ms debounced writeback via domain.LivePaperEditController, incoming STT
// overwrite protection, and flicker-free pending-commit reconciliation.
type paperEditState struct {
	c           *ui.Context
	ctrl        domain.Controller
	hooks       CapsuleViewHooks
	editing     *ui.Signal[bool]
	editDraft   *ui.Signal[string]
	pinned      *ui.Signal[bool]
	overrideRev *ui.Signal[uint64]
	scrollState *ui.ScrollState

	// Edit session snapshot frozen when the user starts editing.
	basePaper          string
	lastCommittedPaper string
	baseCarriage       string
	joinSep            string
	dirty              bool
	suppressOnChange   bool
	cancelDebounce     func()

	// Optimistic pending commit state kept until backend snapshot reflects the
	// edited paper or the dictation session resets.
	hasPendingCommit  bool
	pendingEditedText string
	pendingPaper      string
	pendingBasePaper  string
	pendingCarriage   string
	pendingSep        string

	// latestDocFn supplies the raw backend unified document text for the active
	// transcript pane (Live Canvas or PartialText).
	latestDocFn func() string
}

func newPaperEditState(c *ui.Context, ctrl domain.Controller, hooks CapsuleViewHooks) *paperEditState {
	pe := &paperEditState{
		c:           c,
		ctrl:        ctrl,
		hooks:       hooks,
		editing:     ui.NewSignal(false),
		editDraft:   ui.NewSignal(""),
		pinned:      ui.NewSignal(true),
		overrideRev: ui.NewSignal(uint64(0)),
		scrollState: ui.NewScrollState(),
	}
	ui.OnCleanup(func() {
		pe.stopDebounce()
	})
	return pe
}

func (pe *paperEditState) setLatestDocSource(fn func() string) {
	pe.latestDocFn = fn
}

func (pe *paperEditState) latestDoc() string {
	if pe.latestDocFn == nil {
		return ""
	}
	return pe.latestDocFn()
}

func (pe *paperEditState) stopDebounce() {
	if pe.cancelDebounce != nil {
		pe.cancelDebounce()
		pe.cancelDebounce = nil
	}
}

func (pe *paperEditState) beginEdit(view domain.TypewriterDocumentView) {
	if pe.editing.Peek() || !view.PaperActive {
		return
	}
	pe.stopDebounce()
	pe.basePaper = view.PaperText
	pe.lastCommittedPaper = ""
	pe.baseCarriage = view.CarriageText
	pe.joinSep = view.JoinSeparator
	pe.dirty = false

	pe.suppressOnChange = true
	pe.editDraft.Set(view.PaperText)
	pe.suppressOnChange = false
	pe.editing.Set(true)
	if pe.hooks.OnPaperEditChanged != nil {
		pe.hooks.OnPaperEditChanged(true)
	}
}

func (pe *paperEditState) onDraftChanged(composing bool) {
	if pe.suppressOnChange || !pe.editing.Peek() {
		return
	}
	pe.dirty = true
	pe.stopDebounce()
	if composing {
		return
	}
	pe.cancelDebounce = pe.c.After(paperEditDebounceDelay, func() {
		pe.cancelDebounce = nil
		pe.commitCurrent(false)
	})
}

func (pe *paperEditState) commitCurrent(final bool) {
	pe.stopDebounce()
	if !pe.dirty {
		return
	}
	editedPaper := pe.editDraft.Peek()
	latestDoc := pe.latestDoc()

	liveTail, sep := domain.ExtractLiveTailForPaperEdit(
		latestDoc,
		pe.basePaper,
		pe.lastCommittedPaper,
		pe.baseCarriage,
		pe.joinSep,
		capsuleTranscriptMaxCols,
		capsuleTranscriptMaxLines,
	)
	merged := domain.MergeLivePaperEdit(editedPaper, liveTail, sep)

	pe.lastCommittedPaper = editedPaper
	pe.dirty = false
	pe.hasPendingCommit = true
	pe.pendingEditedText = merged
	pe.pendingPaper = editedPaper
	pe.pendingBasePaper = pe.basePaper
	pe.pendingCarriage = pe.baseCarriage
	pe.pendingSep = sep
	pe.overrideRev.Set(pe.overrideRev.Peek() + 1)

	if lpc, ok := pe.ctrl.(domain.LivePaperEditController); ok && lpc != nil {
		payload := merged
		go func() {
			_ = lpc.ApplyLivePaperEdit(context.Background(), payload)
		}()
	}
}

func (pe *paperEditState) finishEdit(returnFocus bool) {
	if !pe.editing.Peek() {
		return
	}
	pe.commitCurrent(true)
	pe.editing.Set(false)
	if pe.hooks.OnPaperEditChanged != nil {
		pe.hooks.OnPaperEditChanged(false)
	}
	if returnFocus {
		if frc, ok := pe.ctrl.(domain.FocusReturnController); ok && frc != nil {
			go func() {
				_ = frc.ReturnToTargetApp(context.Background())
			}()
		}
	}
}

// reconcileBackendDoc clears pendingCommit once the backend snapshot reflects
// the committed edit (must be called from an Effect/Watch, never a Memo).
func (pe *paperEditState) reconcileBackendDoc(latestDoc string) {
	if !pe.hasPendingCommit || pe.editing.Peek() {
		return
	}
	normLatest := domain.NormalizeTypewriterText(latestDoc)
	normPending := domain.NormalizeTypewriterText(pe.pendingPaper)
	if normLatest == pe.pendingEditedText || (normPending != "" && strings.HasPrefix(normLatest, normPending)) {
		pe.hasPendingCommit = false
		pe.pendingEditedText = ""
		pe.pendingPaper = ""
		pe.overrideRev.Set(pe.overrideRev.Peek() + 1)
	}
}

// handlePhaseTransition flushes any active edit when leaving Listening and
// clears session-scoped overrides once the dictation session completes/resets.
func (pe *paperEditState) handlePhaseTransition(phase domain.CapsulePhase) {
	if phase != domain.CapsuleListening && pe.editing.Peek() {
		pe.finishEdit(false)
	}
	switch phase {
	case domain.CapsuleIdle, domain.CapsuleSuccess, domain.CapsuleError, domain.CapsuleCancelled:
		pe.resetSession()
	}
}

func (pe *paperEditState) resetSession() {
	pe.stopDebounce()
	if pe.editing.Peek() {
		pe.editing.Set(false)
		if pe.hooks.OnPaperEditChanged != nil {
			pe.hooks.OnPaperEditChanged(false)
		}
	}
	changed := pe.hasPendingCommit
	pe.hasPendingCommit = false
	pe.pendingEditedText = ""
	pe.pendingPaper = ""
	pe.pendingBasePaper = ""
	pe.pendingCarriage = ""
	pe.pendingSep = ""
	pe.basePaper = ""
	pe.lastCommittedPaper = ""
	pe.baseCarriage = ""
	pe.joinSep = ""
	pe.dirty = false
	pe.pinned.Set(true)
	if changed {
		pe.overrideRev.Set(pe.overrideRev.Peek() + 1)
	}
}

// effectiveText returns the unified document text taking any active edit or
// in-flight committed edit into account without mutating signals.
func (pe *paperEditState) effectiveText(latestDoc string) string {
	_ = pe.overrideRev.Get()
	if pe.editing.Get() {
		liveTail, sep := domain.ExtractLiveTailForPaperEdit(
			latestDoc,
			pe.basePaper,
			pe.lastCommittedPaper,
			pe.baseCarriage,
			pe.joinSep,
			capsuleTranscriptMaxCols,
			capsuleTranscriptMaxLines,
		)
		return domain.MergeLivePaperEdit(pe.editDraft.Get(), liveTail, sep)
	}
	if pe.hasPendingCommit {
		normLatest := domain.NormalizeTypewriterText(latestDoc)
		normPending := domain.NormalizeTypewriterText(pe.pendingPaper)
		if normLatest == pe.pendingEditedText || (normPending != "" && strings.HasPrefix(normLatest, normPending)) {
			return latestDoc
		}
		liveTail, sep := domain.ExtractLiveTailForPaperEdit(
			latestDoc,
			pe.pendingBasePaper,
			pe.pendingPaper,
			pe.pendingCarriage,
			pe.pendingSep,
			capsuleTranscriptMaxCols,
			capsuleTranscriptMaxLines,
		)
		return domain.MergeLivePaperEdit(pe.pendingPaper, liveTail, sep)
	}
	return latestDoc
}

// effectiveLiveTail returns the live speech tail beneath the user's frozen
// paper prefix while actively editing.
func (pe *paperEditState) effectiveLiveTail(latestDoc string) string {
	_ = pe.overrideRev.Get()
	if !pe.editing.Get() {
		return ""
	}
	liveTail, _ := domain.ExtractLiveTailForPaperEdit(
		latestDoc,
		pe.basePaper,
		pe.lastCommittedPaper,
		pe.baseCarriage,
		pe.joinSep,
		capsuleTranscriptMaxCols,
		capsuleTranscriptMaxLines,
	)
	return liveTail
}

type paperScrollSample struct {
	y    float32
	maxY float32
}

type typewriterPaperSheetSpec struct {
	tr            *i18n.Translator
	lang          func() domain.Language
	state         *paperEditState
	editable      func() bool
	lineCount     func() int
	viewFn        func() domain.TypewriterDocumentView
	renderContent func() // renders read-only paper lines inside the ScrollView
}

// renderTypewriterPaperSheet renders the upper typewriter paper area above the
// 3-line live carriage. It grows upward smoothly with line count up to
// capsulePaperMaxVisibleH, auto-follows the bottom until the user scrolls up,
// and transitions smoothly into a native multi-line TextArea on click.
func renderTypewriterPaperSheet(spec typewriterPaperSheetSpec) {
	pe := spec.state
	scrollState := pe.scrollState

	// Auto-follow bottom on new paper lines; pause auto-follow when user scrolls up.
	ui.Watch(func() paperScrollSample {
		return paperScrollSample{
			y:    scrollState.Y(),
			maxY: scrollState.MaxY(),
		}
	}, func(cur, prev paperScrollSample) {
		if cur.maxY <= 2 {
			pe.pinned.Set(true)
			return
		}
		// User scrolled upward away from bottom: pause auto-follow.
		if cur.y < prev.y-1.5 && cur.maxY-cur.y > 4 {
			pe.pinned.Set(false)
			return
		}
		// User scrolled back down near bottom: resume auto-follow.
		if cur.maxY-cur.y <= 4 {
			pe.pinned.Set(true)
			return
		}
		// New paper lines arrived while pinned to bottom: keep glued to bottom.
		if cur.maxY > prev.maxY && pe.pinned.Peek() {
			scrollState.ScrollTo(0, cur.maxY)
		}
	})

	// When line count grows while pinned (including initial transition from 0 -> N),
	// keep the paper viewport pinned to the latest rolled-up line.
	ui.Watch(spec.lineCount, func(n, prev int) {
		if n > prev && pe.pinned.Peek() && !pe.editing.Peek() {
			scrollState.ScrollTo(0, math.MaxFloat32)
		}
	})

	isEditing := func() bool { return pe.editing.Get() }
	showScrollBottom := func() bool {
		return !isEditing() && !pe.pinned.Get() && scrollState.MaxY() > 2
	}

	scrollToBottom := func() {
		pe.pinned.Set(true)
		scrollState.ScrollTo(0, math.MaxFloat32, ui.Smooth)
	}

	startEditing := func() {
		if !spec.editable() || pe.editing.Peek() {
			return
		}
		pe.beginEdit(spec.viewFn())
	}

	paperRegionLabel := func() string {
		return translatePaperText(spec.tr, spec.lang(), "capsule.paper.regionLabel", "纸页上文", "Paper sheet")
	}

	ui.Column().
		Label(paperRegionLabel).
		OnFocusLeave(func() {
			if pe.editing.Peek() {
				// Blur outside the paper sheet commits immediately without
				// yanking focus away from whatever app or control was clicked.
				pe.finishEdit(false)
			}
		}).
		Style(style.Dynamic(func() style.Attr {
			ed := isEditing()
			bg, bdr := colorPaperBg, colorPaperBorder
			if ed {
				bg, bdr = colorPaperEditBg, colorPaperEditBorder
			}
			return style.Of(
				style.Align(style.Stretch),
				style.Radius(10),
				style.Background(bg),
				style.BorderWidth(1),
				style.BorderColor(bdr),
				style.Shadow(paperTopHighlightShadow),
				style.Padding(5, 10, 6, 10),
				style.Gap(4),
				style.NoShrink(true),
			)
		})).
		Children(func() {
			// Subtle 18px paper micro-header.
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Height(18),
				style.Gap(6),
				style.NoShrink(true),
			).Children(func() {
				// Left hint: calm paper indicator or light editing indicator.
				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(5),
					style.Shrink(1),
				).Children(func() {
					ui.Show(isEditing, func() {
						ui.Box().Style(
							style.Width(5),
							style.Height(5),
							style.Radius(2.5),
							style.Background(colorPaperEditDot),
							style.NoShrink(true),
						)
					})
					ui.Text(func() string {
						if isEditing() {
							return translatePaperText(spec.tr, spec.lang(), "capsule.paper.editing", "编辑中 · 录音继续", "Editing · Recording continues")
						}
						if spec.editable() {
							return translatePaperText(spec.tr, spec.lang(), "capsule.paper.label", "纸页 · 点击可编辑", "Paper · Click to edit")
						}
						return translatePaperText(spec.tr, spec.lang(), "capsule.paper.labelReadOnly", "纸页 · 已产出上文", "Paper · Earlier text")
					}).Style(
						style.FontSize(10),
						style.FontWeight(style.Medium),
						style.NoWrap(true),
						style.MaxLines(1),
						style.Dynamic(func() style.Attr {
							if isEditing() {
								return style.TextColor(colorPaperEditFg)
							}
							return style.TextColor(colorPaperMetaFg)
						}),
					)
				})

				// Right action: "回到底部" when user scrolled up, or "完成" when editing.
				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(4),
					style.NoShrink(true),
				).Children(func() {
					ui.Show(showScrollBottom, func() {
						lbl := func() string {
							return translatePaperText(spec.tr, spec.lang(), "capsule.paper.scrollToBottom", "回到底部", "Bottom")
						}
						ui.ButtonBase().
							Label(lbl).
							OnClick(scrollToBottom).
							Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Gap(3),
								style.Height(18),
								style.Padding(0, 7),
								style.Radius(999),
								style.Background(colorPaperJumpBg),
								style.BorderWidth(1),
								style.BorderColor(colorPaperJumpBorder),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(colorPaperJumpHover)),
								style.Pressed(style.Background(colorPaperJumpPressed)),
								style.NoShrink(true),
							).
							Children(func() {
								ui.Text(func() string { return "↓ " + lbl() }).Style(
									style.FontSize(10),
									style.FontWeight(style.Semibold),
									style.TextColor(colorPaperJumpFg),
									style.NoWrap(true),
									style.MaxLines(1),
								)
							})
					})

					ui.Show(isEditing, func() {
						doneLabel := func() string {
							return translatePaperText(spec.tr, spec.lang(), "capsule.paper.done", "完成", "Done")
						}
						ui.ButtonBase().
							Label(doneLabel).
							OnClick(func() { pe.finishEdit(true) }).
							Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Height(18),
								style.Padding(0, 8),
								style.Radius(999),
								style.Background(colorPaperDoneBg),
								style.BorderWidth(1),
								style.BorderColor(colorPaperDoneBorder),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(colorPaperDoneHover)),
								style.Pressed(style.Background(colorPaperDonePressed)),
								style.NoShrink(true),
							).
							Children(func() {
								ui.Text(doneLabel).Style(
									style.FontSize(10),
									style.FontWeight(style.Semibold),
									style.TextColor(colorPaperDoneFg),
									style.NoWrap(true),
									style.MaxLines(1),
								)
							})
					})
				})
			})

			// Thin internal divider between paper micro-header and text.
			ui.Box().Style(
				style.Height(1),
				style.Background(colorPaperHairline),
			)

			// Paper body: switches cleanly between scrollable reading view and
			// direct native multi-line TextArea on click.
			ui.DynamicOn(isEditing, func(ed bool) {
				if ed {
					var ta *ui.TextAreaElement
					ta = ui.TextAreaBase(pe.editDraft).
						Lines(2, capsulePaperMaxVisibleLines).
						OnChange(func() {
							pe.onDraftChanged(ta.Composing())
						}).
						OnSubmit(func() {
							if ta.Composing() {
								return
							}
							pe.finishEdit(true)
						})
					ta.Label(func() string {
						return translatePaperText(spec.tr, spec.lang(), "capsule.paper.editorLabel", "纸页编辑区", "Paper editor")
					}).
						Style(
							style.Width(style.Fill),
							style.Background(style.Transparent),
							style.BorderWidth(0),
							style.Padding(0, 10, 0, 0),
							style.FontSize(13),
							style.FixedLineHeight(capsulePaperLineH),
							style.TextColor(style.Palette.Text),
							style.Dynamic(func() style.Attr {
								h := float32(paperBodyHeightForLines(spec.lineCount(), true))
								return style.Of(
									style.Height(h),
									style.MinHeight(h),
									style.MaxHeight(capsulePaperEditMaxVisibleH),
								)
							}),
						).
						OnKey(func(ev ui.KeyEvent) bool {
							if ta.Composing() {
								return false
							}
							if ev.Key == ui.KeyEscape {
								pe.finishEdit(true)
								return true
							}
							if ev.Key == ui.KeyEnter && (ev.Mods&ui.Cmd != 0) {
								pe.finishEdit(true)
								return true
							}
							return false
						}).
						Focus()
					return
				}

				ui.ScrollView().
					Label(func() string {
						return translatePaperText(spec.tr, spec.lang(), "capsule.paper.editAction", "编辑上文", "Edit paper")
					}).
					TrackScroll(scrollState).
					OnClick(startEditing).
					Style(
						style.Align(style.Stretch),
						style.Dynamic(func() style.Attr {
							h := float32(paperBodyHeightForLines(spec.lineCount(), false))
							attrs := []style.Attr{
								style.Height(h),
								style.MaxHeight(capsulePaperMaxVisibleH),
							}
							if spec.editable() {
								attrs = append(attrs, style.Cursor(style.CursorText))
							}
							return style.Of(attrs...)
						}),
					).
					Children(func() {
						ui.Column().Style(
							style.Align(style.Stretch),
							style.Gap(1),
							style.Padding(1, 10, 1, 0),
						).Children(spec.renderContent)
					})
			})
		})
}

func renderPlainPaperLines(linesFn func() []domain.TypewriterLine) {
	lineIndices := ui.NewMemoFunc(func() []int {
		n := len(linesFn())
		out := make([]int, n)
		for i := range n {
			out[i] = i
		}
		return out
	}, slices.Equal[[]int])

	ui.For(lineIndices, func(idx int) int { return idx }, func(idx int) {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Height(capsulePaperLineH-1),
			style.Gap(2),
			style.NoShrink(true),
		).Children(func() {
			lineText := func() string {
				lines := linesFn()
				if idx < len(lines) {
					return lines[idx].Text
				}
				return ""
			}
			ui.DynamicOn(func() bool {
				return strings.Contains(lineText(), "[img_")
			}, func(hasMarker bool) {
				if !hasMarker {
					ui.Text(lineText).Style(
						style.FontSize(13),
						style.LineHeight(1.48),
						style.TextColor(colorPaperText),
						style.SingleLine(true),
						style.MaxLines(1),
						style.Ellipsis("…"),
						style.Shrink(1),
					)
					return
				}
				renderInlineMarkerSegments(lineText(), 13, colorPaperText)
			})
		})
	})
}
