package overlay

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	canvasCorrFadeIn    = 180 * time.Millisecond
	canvasCorrTotal     = 1200 * time.Millisecond
	canvasCorrReduced   = 500 * time.Millisecond
	canvasCueFadeIn     = 120 * time.Millisecond
	canvasCueHoldEnd    = 1150 * time.Millisecond
	canvasCueTotal      = 1600 * time.Millisecond
	canvasAnimFrameStep = 33 * time.Millisecond
)

// Canvas metadata row tokens: keep the left activity badge as the sole accent
// anchor while rendering Codex session telemetry in calm, two-tier neutral ink.
var (
	colorCanvasTagIdleBg   = style.LightDark(style.RGBA(79, 70, 229, 0.055), style.RGBA(129, 140, 248, 0.10))
	colorCanvasTagIdleBdr  = style.LightDark(style.RGBA(79, 70, 229, 0.14), style.RGBA(129, 140, 248, 0.20))
	colorCanvasTagIdleFg   = style.LightDark(style.Hex("#4F46E5"), style.Hex("#A5B4FC"))
	colorCanvasHUDBg       = style.LightDark(style.RGBA(15, 23, 42, 0.036), style.RGBA(255, 255, 255, 0.055))
	colorCanvasHUDBdr      = style.LightDark(style.RGBA(15, 23, 42, 0.09), style.RGBA(255, 255, 255, 0.11))
	colorCanvasHUDIdentity = style.LightDark(style.Hex("#334155"), style.Hex("#DCE4F0"))
	colorCanvasHUDMetric   = style.LightDark(style.Hex("#5B687C"), style.Hex("#94A3B8"))
	colorCanvasHUDSep      = style.LightDark(style.RGBA(15, 23, 42, 0.34), style.RGBA(255, 255, 255, 0.32))
	colorCanvasHUDDivider  = style.LightDark(style.RGBA(15, 23, 42, 0.16), style.RGBA(255, 255, 255, 0.18))
)

func hasCanvasContent(canvas *domain.SubtitleCanvas) bool {
	if canvas == nil {
		return false
	}
	for _, seg := range canvas.Segments {
		if seg.State == domain.SegmentDeleted {
			continue
		}
		if strings.TrimSpace(seg.DisplayText) != "" || strings.TrimSpace(seg.RawText) != "" {
			return true
		}
		for _, sp := range seg.Spans {
			if strings.TrimSpace(sp.Text) != "" {
				return true
			}
		}
	}
	return false
}

func flattenCanvasSpans(canvas *domain.SubtitleCanvas) []domain.CanvasSpan {
	if canvas == nil {
		return nil
	}
	var out []domain.CanvasSpan
	for _, seg := range canvas.Segments {
		if seg.State == domain.SegmentDeleted {
			continue
		}
		if len(seg.Spans) > 0 {
			out = append(out, seg.Spans...)
			continue
		}
		text := seg.DisplayText
		if text == "" {
			text = seg.RawText
		}
		if text == "" {
			continue
		}
		kind := "text"
		if seg.State == domain.SegmentListening {
			kind = "raw"
		}
		if seg.Kind == "visual_marker" {
			kind = "visual_marker"
		}
		out = append(out, domain.CanvasSpan{
			Text: text,
			Kind: kind,
		})
	}
	return out
}

func canvasPlainText(canvas *domain.SubtitleCanvas) string {
	var b strings.Builder
	for _, sp := range flattenCanvasSpans(canvas) {
		b.WriteString(sp.Text)
	}
	return b.String()
}

type styledRune struct {
	r    rune
	span domain.CanvasSpan
}

// wrapCanvasSpans wraps styled CanvasSpans into fixed-column visual lines while
// reusing visualRuneWidth (CJK=2, ASCII=1), preserving explicit newlines,
// keeping English/ASCII tokens intact mid-word, and preserving every span's
// style metadata across line breaks.
func wrapCanvasSpans(spans []domain.CanvasSpan, maxCols int) [][]domain.CanvasSpan {
	if len(spans) == 0 {
		return nil
	}

	// Flatten into styled runes grouped by explicit paragraphs.
	var paragraphs [][]styledRune
	var curPara []styledRune
	for _, sp := range spans {
		if sp.Text == "" {
			continue
		}
		norm := strings.ReplaceAll(sp.Text, "\r\n", "\n")
		norm = strings.ReplaceAll(norm, "\r", "\n")
		for _, r := range norm {
			if r == '\n' {
				if len(curPara) > 0 {
					paragraphs = append(paragraphs, curPara)
					curPara = nil
				}
				continue
			}
			curPara = append(curPara, styledRune{r: r, span: sp})
		}
	}
	if len(curPara) > 0 {
		paragraphs = append(paragraphs, curPara)
	}

	var allLines [][]domain.CanvasSpan
	for _, para := range paragraphs {
		lines := wrapStyledRunes(para, maxCols)
		allLines = append(allLines, lines...)
	}
	return allLines
}

func sameSpanStyle(a, b domain.CanvasSpan) bool {
	return a.Kind == b.Kind &&
		a.Source == b.Source &&
		a.Original == b.Original &&
		a.OpSeq == b.OpSeq &&
		a.CreatedMS == b.CreatedMS
}

func compactStyledRunes(items []styledRune) []domain.CanvasSpan {
	if len(items) == 0 {
		return nil
	}
	var out []domain.CanvasSpan
	var b strings.Builder
	cur := items[0].span
	for _, it := range items {
		if !sameSpanStyle(cur, it.span) {
			if b.Len() > 0 {
				sp := cur
				sp.Text = b.String()
				out = append(out, sp)
				b.Reset()
			}
			cur = it.span
		}
		b.WriteRune(it.r)
	}
	if b.Len() > 0 {
		sp := cur
		sp.Text = b.String()
		out = append(out, sp)
	}
	return out
}

func wrapStyledRunes(para []styledRune, maxCols int) [][]domain.CanvasSpan {
	// Trim leading and trailing whitespace inside the paragraph.
	start := 0
	for start < len(para) && (para[start].r == ' ' || para[start].r == '\t') {
		start++
	}
	end := len(para)
	for end > start && (para[end-1].r == ' ' || para[end-1].r == '\t') {
		end--
	}
	if start >= end {
		return nil
	}
	para = para[start:end]

	var lines [][]domain.CanvasSpan
	var cur []styledRune
	var pendingSpace []styledRune
	curCols := 0

	flush := func() {
		if len(cur) > 0 {
			lines = append(lines, compactStyledRunes(cur))
			cur = nil
		}
		pendingSpace = nil
		curCols = 0
	}

	for i := 0; i < len(para); {
		it := para[i]
		if it.r == ' ' || it.r == '\t' {
			spaceStart := i
			for i < len(para) && (para[i].r == ' ' || para[i].r == '\t') {
				i++
			}
			if curCols > 0 {
				pendingSpace = []styledRune{{r: ' ', span: para[spaceStart].span}}
			}
			continue
		}

		w := visualRuneWidth(it.r)
		if w > 1 {
			i++
			need := w
			if len(pendingSpace) > 0 {
				need++
			}
			if maxCols > 0 && curCols > 0 && curCols+need > maxCols {
				flush()
			}
			if len(pendingSpace) > 0 {
				cur = append(cur, pendingSpace...)
				curCols++
				pendingSpace = nil
			}
			cur = append(cur, it)
			curCols += w
			continue
		}

		// Collect contiguous narrow non-space token regardless of internal span boundaries
		// so English words stay intact across line breaks even if styled across segments.
		tokStart := i
		for i < len(para) && para[i].r != ' ' && para[i].r != '\t' && visualRuneWidth(para[i].r) == 1 {
			i++
		}
		token := para[tokStart:i]
		tokW := len(token)

		if maxCols <= 0 {
			if len(pendingSpace) > 0 {
				cur = append(cur, pendingSpace...)
				curCols++
				pendingSpace = nil
			}
			cur = append(cur, token...)
			curCols += tokW
			continue
		}

		if tokW <= maxCols {
			spaceW := 0
			if len(pendingSpace) > 0 {
				spaceW = 1
			}
			if curCols > 0 && curCols+spaceW+tokW > maxCols {
				flush()
			}
			if len(pendingSpace) > 0 {
				cur = append(cur, pendingSpace...)
				curCols++
				pendingSpace = nil
			}
			cur = append(cur, token...)
			curCols += tokW
			continue
		}

		// Oversized token: split deterministically at maxCols.
		if curCols > 0 {
			flush()
		}
		for k := 0; k < tokW; k += maxCols {
			chunkEnd := min(k+maxCols, tokW)
			if chunkEnd < tokW {
				lines = append(lines, compactStyledRunes(token[k:chunkEnd]))
			} else {
				cur = append(cur[:0], token[k:chunkEnd]...)
				curCols = chunkEnd - k
			}
		}
	}

	if len(cur) > 0 {
		lines = append(lines, compactStyledRunes(cur))
	}
	return lines
}

// correctionHighlightState returns the normalized glow intensity (0..1),
// text color blend toward warm amber (0..1), reduced-motion underline alpha (0..1),
// and whether the animation is still active.
func correctionHighlightState(age time.Duration, reduceMotion bool) (bg, fg, underline float32, active bool) {
	if age < 0 {
		age = 0
	}
	if reduceMotion {
		if age >= canvasCorrReduced {
			return 0, 0, 0, false
		}
		return 0, 0, 1, true
	}
	if age >= canvasCorrTotal {
		return 0, 0, 0, false
	}
	if age <= canvasCorrFadeIn {
		t := float32(age) / float32(canvasCorrFadeIn)
		// Smooth ease-out fade in to peak.
		p := 1 - (1-t)*(1-t)
		return p, p, 0, true
	}
	rem := float32(age-canvasCorrFadeIn) / float32(canvasCorrTotal-canvasCorrFadeIn)
	// Cubic ease-out to zero.
	ease := float32(math.Pow(float64(1-rem), 3))
	return ease, ease, 0, true
}

func cueOpacityForAge(age time.Duration, reduceMotion bool) (float32, bool) {
	if age < 0 {
		age = 0
	}
	if age >= canvasCueTotal {
		return 0, false
	}
	if reduceMotion {
		return 1, true
	}
	if age <= canvasCueFadeIn {
		return float32(age) / float32(canvasCueFadeIn), true
	}
	if age <= canvasCueHoldEnd {
		return 1, true
	}
	rem := float32(age-canvasCueHoldEnd) / float32(canvasCueTotal-canvasCueHoldEnd)
	return max(0, 1-rem), true
}

func latestCorrectionCue(canvas *domain.SubtitleCanvas) (domain.CanvasDiffEvent, bool) {
	if canvas == nil {
		return domain.CanvasDiffEvent{}, false
	}
	for i := len(canvas.RecentDiffs) - 1; i >= 0; i-- {
		ev := canvas.RecentDiffs[i]
		if ev.OldText != "" && ev.NewText != "" && ev.OldText != ev.NewText &&
			(ev.Op == "replace" || ev.Kind == "correction" || ev.Kind == "term_fix") {
			return ev, true
		}
	}
	return domain.CanvasDiffEvent{}, false
}

func blendColor(a, b style.Color, t float32) style.Color {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	inv := 1 - t
	ch := func(x, y uint8) uint8 {
		v := float32(x)*inv + float32(y)*t
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(math.Round(float64(v)))
	}
	return style.Color{
		R: ch(a.R, b.R),
		G: ch(a.G, b.G),
		B: ch(a.B, b.B),
		A: ch(a.A, b.A),
	}
}

type canvasAnimTracker struct {
	epoch   uint64
	spanAt  map[uint64]time.Time
	cueAt   map[uint64]time.Time
	rawRev  *Revealer
	lastRaw string
	lastNow time.Time
}

func newCanvasAnimTracker() *canvasAnimTracker {
	return &canvasAnimTracker{
		spanAt: make(map[uint64]time.Time),
		cueAt:  make(map[uint64]time.Time),
		rawRev: NewRevealer(),
	}
}

func (tr *canvasAnimTracker) syncEpoch(epoch uint64) {
	if epoch != tr.epoch {
		tr.epoch = epoch
		clear(tr.spanAt)
		clear(tr.cueAt)
		tr.rawRev.Reset()
		tr.lastRaw = ""
		tr.lastNow = time.Time{}
	}
}

func (tr *canvasAnimTracker) spanAge(opSeq uint64, now time.Time) time.Duration {
	key := opSeq
	if key == 0 {
		key = 1 << 62
	}
	start, ok := tr.spanAt[key]
	if !ok {
		start = now
		tr.spanAt[key] = start
	}
	return now.Sub(start)
}

func (tr *canvasAnimTracker) cueAge(opSeq uint64, now time.Time) time.Duration {
	key := opSeq
	if key == 0 {
		key = 1 << 62
	}
	start, ok := tr.cueAt[key]
	if !ok {
		start = now
		tr.cueAt[key] = start
	}
	return now.Sub(start)
}

// paceRawTail applies Revealer pacing only to trailing raw spans so edited/term
// spans never re-type or jump when finalized text arrives.
func (tr *canvasAnimTracker) paceRawTail(spans []domain.CanvasSpan, now time.Time, live bool) ([]domain.CanvasSpan, bool) {
	if len(spans) == 0 {
		tr.rawRev.Reset()
		tr.lastRaw = ""
		tr.lastNow = now
		return nil, false
	}
	rawStart := len(spans)
	for rawStart > 0 && spans[rawStart-1].Kind == "raw" {
		rawStart--
	}
	if rawStart == len(spans) {
		tr.rawRev.Reset()
		tr.lastRaw = ""
		tr.lastNow = now
		return spans, false
	}

	var rawBuf strings.Builder
	for _, sp := range spans[rawStart:] {
		rawBuf.WriteString(sp.Text)
	}
	fullRaw := rawBuf.String()
	dt := now.Sub(tr.lastNow)
	if tr.lastNow.IsZero() {
		tr.rawRev.SetImmediate(fullRaw, live)
	} else {
		tr.rawRev.Set(fullRaw, live)
		if dt > 0 {
			tr.rawRev.Advance(dt)
		}
	}
	tr.lastRaw = fullRaw
	tr.lastNow = now

	vis := tr.rawRev.Visible()
	pending := tr.rawRev.Pending()
	if !pending {
		return spans, false
	}
	out := make([]domain.CanvasSpan, 0, rawStart+1)
	out = append(out, spans[:rawStart]...)
	if vis != "" {
		sp := spans[rawStart]
		sp.Text = vis
		out = append(out, sp)
	}
	return out, true
}

func renderCanvasDivider(busy func() bool) {
	el := ui.Box().Style(
		style.Height(1.5),
		style.Margin(0, 14),
		style.Background(colorDivider),
	)
	active := false
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if !active || r.W <= 0 || r.H <= 0 {
			return
		}
		accent := p.Theme().Resolve(colorCanvasShimmerAccent)
		if p.ReduceMotion() {
			p.Fill(r, accent.Alpha(0.45), r.H/2)
			return
		}
		p.AnimationFrame()
		phase := float64(p.Now().UnixMilli()%1500) / 1500.0
		// Smooth sweep band width = 34% of divider width.
		bandW := r.W * 0.34
		travel := r.W + bandW
		x := r.X - bandW + float32(phase)*travel
		clipX := max(r.X, x)
		clipEnd := min(r.X+r.W, x+bandW)
		if clipEnd <= clipX {
			return
		}
		shimmerRect := ui.Rect{X: clipX, Y: r.Y, W: clipEnd - clipX, H: r.H}
		p.FillGradient(shimmerRect, ui.LinearGradient{
			From:  accent.Alpha(0.05),
			To:    accent.Alpha(0.65),
			Angle: 90,
		}, r.H/2)
	})
	ui.Effect(func() {
		active = busy()
		el.Repaint()
	})
}

func formatTokenCountCompact(n int) string {
	if n <= 0 {
		return ""
	}
	if n < 1000 {
		return strconv.Itoa(n)
	}
	s := fmt.Sprintf("%.1fk", float64(n)/1000.0)
	return strings.ReplaceAll(s, ".0k", "k")
}

type codexHUDData struct {
	Provider string
	Model    string
	Turns    string
	Tokens   string
	CachePct string
	Full     string
	CanReset bool
	Active   bool
}

func (d codexHUDData) hasMetrics() bool {
	return d.Turns != "" || d.Tokens != "" || d.CachePct != ""
}

func formatCodexHUD(tr *i18n.Translator, lang domain.Language, snap domain.AppSnapshot, width float32) codexHUDData {
	cv := snap.Capsule.Canvas
	if cv == nil {
		return codexHUDData{}
	}
	isCodex := strings.EqualFold(strings.TrimSpace(cv.AgentStatus.Driver), string(domain.LLMCodex)) ||
		(cv.AgentStatus.Driver == "" && snap.Settings.LLM.IsCodex())
	if !isCodex {
		return codexHUDData{}
	}

	fitsWidth := func(s string) bool {
		if width <= 0 {
			return true
		}
		return float32(visualTextCols(s))*5.6 <= width
	}

	status := cv.AgentStatus
	out := codexHUDData{
		Provider: "Codex",
		Active:   true,
	}
	for _, candidate := range []string{status.Model, snap.Capsule.AIModel, snap.Settings.LLM.Model, snap.Settings.LLM.CachedModel} {
		model := strings.TrimSpace(candidate)
		if model != "" && !strings.EqualFold(model, "codex") {
			out.Model = domain.FormatModelDisplayName(model, "")
			break
		}
	}
	if strings.EqualFold(out.Model, out.Provider) {
		out.Model = ""
	}

	identityWithProv := out.Provider
	if out.Model != "" {
		identityWithProv = out.Model + " · " + out.Provider
	}

	if status.TurnCount < 1 {
		if out.Model != "" && !fitsWidth(identityWithProv) {
			out.Provider = ""
			out.Full = out.Model
			return out
		}
		out.Full = identityWithProv
		return out
	}

	out.CanReset = true
	if buildinfo.IsRelease() && !snap.Settings.DevMode {
		if out.Model != "" {
			out.Provider = ""
			out.Full = out.Model
			return out
		}
		out.Full = out.Provider
		return out
	}
	turns := tr.T(lang, "capsule.canvasTurns", status.TurnCount)
	if status.TurnCount == 1 {
		turns = tr.T(lang, "capsule.canvasTurnOne")
	}
	tok := formatTokenCountCompact(status.ContextTokens)
	var pct string
	if status.CacheHitPct >= 0 && status.ContextTokens > 0 {
		pct = strconv.Itoa(status.CacheHitPct) + "%"
		if status.PreviousUsage {
			pct = tr.T(lang, "capsule.canvasPreviousUsage", pct)
		}
	}

	joinMetrics := func(head string) string {
		parts := []string{head, turns}
		if tok != "" {
			parts = append(parts, tok)
		}
		if pct != "" {
			parts = append(parts, pct)
		}
		return strings.Join(parts, " · ")
	}

	// Tier 1 (wide): "GPT-6 Luna · Codex · 3 轮 · 1.4k · 96%"
	full := joinMetrics(identityWithProv)
	if fitsWidth(full) {
		out.Turns = turns
		out.Tokens = tok
		out.CachePct = pct
		out.Full = full
		return out
	}

	// Tier 2 (medium-narrow): drop "· Codex" first -> "GPT-6 Luna · 3 轮 · 1.4k · 96%"
	if out.Model != "" {
		noProv := joinMetrics(out.Model)
		if fitsWidth(noProv) {
			out.Provider = ""
			out.Turns = turns
			out.Tokens = tok
			out.CachePct = pct
			out.Full = noProv
			return out
		}
	}

	// Tier 3 (narrow): keep model (or provider fallback) + cache pct -> "GPT-6 Luna · 96%"
	base := out.Model
	if base != "" {
		out.Provider = ""
	} else {
		base = out.Provider
	}
	if pct != "" {
		compact := base + " · " + pct
		if fitsWidth(compact) {
			out.CachePct = pct
			out.Full = compact
			return out
		}
	}

	// Tier 4 (very narrow): model name only -> "GPT-6 Luna"
	out.Full = base
	return out
}

// formatCodexHUDLabel formats the compact Codex session indicator shown on the
// right side of the capsule's secondary metadata row. It hides turn/cache
// counters before the first completed turn and suppresses fake 0% cache hits
// when CacheHitPct is negative.
func formatCodexHUDLabel(tr *i18n.Translator, lang domain.Language, snap domain.AppSnapshot, width float32) (label string, canReset bool, active bool) {
	hud := formatCodexHUD(tr, lang, snap, width)
	return hud.Full, hud.CanReset, hud.Active
}

func renderCanvasTranscriptPane(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	paperState *paperEditState,
	lang func() domain.Language,
	onReset func(),
) {
	c := ui.Current()
	tracker := newCanvasAnimTracker()
	animTick := ui.NewSignal(0)

	var cancelTimer func()
	stopTimer := func() {
		if cancelTimer != nil {
			cancelTimer()
			cancelTimer = nil
		}
	}
	scheduleTimer := func() {
		if cancelTimer != nil {
			return
		}
		cancelTimer = c.After(canvasAnimFrameStep, func() {
			cancelTimer = nil
			animTick.Set(animTick.Get() + 1)
		})
	}
	ui.OnCleanup(stopTimer)

	canvasFn := func() *domain.SubtitleCanvas {
		return snapSig.Get().Capsule.Canvas
	}
	rawPlainFn := func() string {
		return canvasPlainText(snapSig.Get().Capsule.Canvas)
	}
	if paperState != nil {
		paperState.setLatestDocSource(func() string {
			return canvasPlainText(snapSig.Peek().Capsule.Canvas)
		})
		ui.Watch(rawPlainFn, func(doc, _ string) {
			paperState.reconcileBackendDoc(doc)
		})
	}
	isFinalizingStage := func() bool {
		return snapSig.Get().Capsule.Stage == domain.StageCanvasFinalizing
	}
	isBusy := func() bool {
		cv := canvasFn()
		return (cv != nil && cv.AgentStatus.Busy) || isFinalizingStage()
	}
	reduceMotion := false
	motionProbe := ui.Box().Style(style.Width(0), style.Height(0))
	motionProbe.Draw(func(p *ui.Painter, _ ui.Rect) {
		rm := p.ReduceMotion()
		if rm != reduceMotion {
			reduceMotion = rm
			c.Post(func() { animTick.Set(animTick.Get() + 1) })
		}
	})

	// Memoized line spans + animation-active flag.
	type canvasFrame struct {
		lines      [][]domain.CanvasSpan
		plainText  string
		cueText    string
		cueOpacity float32
		animActive bool
	}

	frameMemo := ui.NewMemoFunc(func() canvasFrame {
		_ = animTick.Get()
		cv := canvasFn()
		if cv == nil {
			return canvasFrame{}
		}
		tracker.syncEpoch(cv.Epoch)
		now := c.Now()
		reduced := reduceMotion

		rawSpans := flattenCanvasSpans(cv)
		livePhase := snapSig.Get().Capsule.Phase == domain.CapsuleListening
		pacedSpans, rawPending := tracker.paceRawTail(rawSpans, now, livePhase)

		active := rawPending
		for _, sp := range pacedSpans {
			if sp.Kind == "correction" {
				age := tracker.spanAge(sp.OpSeq, now)
				if _, _, _, still := correctionHighlightState(age, reduced); still {
					active = true
				}
			}
		}

		var cueText string
		var cueOp float32
		if diff, ok := latestCorrectionCue(cv); ok {
			age := tracker.cueAge(diff.OpSeq, now)
			if op, still := cueOpacityForAge(age, reduced); still {
				active = true
				if op > 0 {
					cueText = tr.T(lang(), "capsule.canvasCorrected", diff.OldText, diff.NewText)
					cueOp = op
				}
			}
		}

		lines := wrapCanvasSpans(pacedSpans, capsuleTranscriptMaxCols)
		return canvasFrame{
			lines:      lines,
			plainText:  canvasPlainText(cv),
			cueText:    cueText,
			cueOpacity: cueOp,
			animActive: active,
		}
	}, func(a, b canvasFrame) bool {
		if a.plainText != b.plainText || a.cueText != b.cueText || a.cueOpacity != b.cueOpacity || a.animActive != b.animActive || len(a.lines) != len(b.lines) {
			return false
		}
		for i := range a.lines {
			if len(a.lines[i]) != len(b.lines[i]) {
				return false
			}
			for j := range a.lines[i] {
				if a.lines[i][j] != b.lines[i][j] {
					return false
				}
			}
		}
		return true
	})

	ui.Effect(func() {
		_ = animTick.Get()
		f := frameMemo.Get()
		if f.animActive {
			scheduleTimer()
		} else {
			stopTimer()
		}
	})

	// Partition the unified canvas lines into upper Paper Sheet (lines[:split])
	// and bottom Live 3-Line Carriage (lines[split:]) with zero duplication.
	// While an edit or optimistic pending commit is active, derive plain lines
	// from paperState so user edits are protected and never flicker.
	usePlainOverride := func() bool {
		if paperState == nil {
			return false
		}
		_ = paperState.overrideRev.Get()
		if paperState.editing.Get() {
			return true
		}
		if paperState.hasPendingCommit {
			raw := domain.NormalizeTypewriterText(rawPlainFn())
			pending := domain.NormalizeTypewriterText(paperState.pendingPaper)
			if raw == paperState.pendingEditedText || (pending != "" && strings.HasPrefix(raw, pending)) {
				return false
			}
			return true
		}
		return false
	}

	overrideViewMemo := ui.NewMemoFunc(func() domain.TypewriterDocumentView {
		if paperState == nil {
			return domain.TypewriterDocumentView{}
		}
		return domain.SplitTypewriterDocument(paperState.effectiveText(rawPlainFn()), capsuleTranscriptMaxCols, capsuleTranscriptMaxLines)
	}, func(a, b domain.TypewriterDocumentView) bool {
		return a.FullText == b.FullText &&
			a.PaperActive == b.PaperActive &&
			a.TotalLines == b.TotalLines &&
			a.SplitByte == b.SplitByte
	})

	showPaper := func() bool {
		if paperState != nil && paperState.editing.Get() {
			return true
		}
		if usePlainOverride() {
			return overrideViewMemo.Get().PaperActive
		}
		return len(frameMemo.Get().lines) > capsuleTranscriptMaxLines
	}

	paperCanvasLineIndices := ui.NewMemoFunc(func() []int {
		n := len(frameMemo.Get().lines)
		if n <= capsuleTranscriptMaxLines {
			return nil
		}
		count := n - capsuleTranscriptMaxLines
		out := make([]int, count)
		for i := range count {
			out[i] = i
		}
		return out
	}, func(a, b []int) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	})

	carriageLineCount := func() int {
		if usePlainOverride() {
			if paperState != nil && paperState.editing.Get() {
				tail := paperState.effectiveLiveTail(rawPlainFn())
				return len(domain.SplitTypewriterDocument(tail, capsuleTranscriptMaxCols, capsuleTranscriptMaxLines).CarriageLines)
			}
			return len(overrideViewMemo.Get().CarriageLines)
		}
		return min(len(frameMemo.Get().lines), capsuleTranscriptMaxLines)
	}

	carriageIndices := ui.NewMemoFunc(func() []int {
		n := carriageLineCount()
		out := make([]int, n)
		for i := range n {
			out[i] = i
		}
		return out
	}, func(a, b []int) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	})

	// Hairline divider with optional 1.5px micro-shimmer while Agent is busy.
	renderCanvasDivider(isBusy)

	ui.Column().
		Label(func() string {
			if paperState != nil {
				return paperState.effectiveText(rawPlainFn())
			}
			return frameMemo.Get().plainText
		}).
		Style(
			style.Align(style.Stretch),
			style.Padding(7, 14, 11, 14),
			style.Gap(6),
		).Children(func() {
		// Measure the whole row so collapsing counters cannot change its own budget.
		row := ui.Row()
		rowSize := row.Size()
		row.Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
		).Children(func() {
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Height(20),
				style.Gap(4),
				style.Padding(0, 7.5),
				style.Radius(6),
				style.BorderWidth(1),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					if isBusy() {
						return style.Of(
							style.Background(colorCanvasTagBg),
							style.BorderColor(colorCanvasTagBdr),
						)
					}
					return style.Of(
						style.Background(colorCanvasTagIdleBg),
						style.BorderColor(colorCanvasTagIdleBdr),
					)
				}),
			).Children(func() {
				ui.DynamicOn(isBusy, func(busy bool) {
					if busy {
						drawIcon(iconSparkle, 9.5, colorCanvasTagFg)
						return
					}
					drawIcon(iconSparkle, 9.5, colorCanvasTagIdleFg)
				})
				ui.Text(func() string {
					if isBusy() {
						cv := canvasFn()
						if isFinalizingStage() || (cv != nil && cv.AgentStatus.LabelKey == "capsule.canvasFinalizing") {
							return tr.T(lang(), "capsule.canvasFinalizing")
						}
						return tr.T(lang(), "capsule.canvasCalibrating")
					}
					return tr.T(lang(), "capsule.canvasTag")
				}).Style(
					style.FontSize(10),
					style.FontWeight(style.Semibold),
					style.NoWrap(true),
					style.MaxLines(1),
					style.Dynamic(func() style.Attr {
						if isBusy() {
							return style.TextColor(colorCanvasTagFg)
						}
						return style.TextColor(colorCanvasTagIdleFg)
					}),
				)
			})

			showCue := func() bool { return frameMemo.Get().cueText != "" && frameMemo.Get().cueOpacity > 0 }
			codexHUDBudget := func() float32 {
				width := float32(rowSize.Get().Width)
				if width <= 0 {
					// Expanded capsule inner width (MaxWidth 480 minus 14px padding on each side).
					width = 452
				}
				if showCue() {
					width -= 176
				}
				// Reserve the activity badge, row gaps, chip padding and reset button.
				return min(295, max(1, width-134))
			}
			codexHUDMemo := ui.NewMemo(func() codexHUDData {
				return formatCodexHUD(tr, lang(), snapSig.Get(), codexHUDBudget())
			})
			ui.Show(showCue, func() {
				ui.Row().Style(
					style.Align(style.Center),
					style.Height(20),
					style.Padding(0, 7.5),
					style.Radius(999),
					style.BorderWidth(1),
					style.Shrink(1),
					style.Background(colorCanvasCueBg),
					style.BorderColor(colorCanvasCueBdr),
					style.Dynamic(func() style.Attr {
						return style.Opacity(frameMemo.Get().cueOpacity)
					}),
				).Children(func() {
					ui.Text(func() string { return frameMemo.Get().cueText }).Style(
						style.FontSize(10.5),
						style.FontWeight(style.Semibold),
						style.TextColor(colorCanvasCueFg),
						style.SingleLine(true),
						style.MaxLines(1),
						style.MaxWidth(245),
						style.Shrink(1),
						style.Ellipsis("…"),
					)
				})
			})

			ui.Show(func() bool {
				hud := codexHUDMemo.Get()
				return hud.Active && hud.Full != ""
			}, func() {
				renderDot := func() {
					ui.Text("·").Style(
						style.FontSize(10),
						style.FontWeight(style.Semibold),
						style.TextColor(colorCanvasHUDSep),
						style.NoWrap(true),
						style.MaxLines(1),
						style.NoShrink(true),
					)
				}
				renderMetric := func(textFn func() string) {
					ui.Text(textFn).Style(
						style.FontSize(10),
						style.FontWeight(style.Medium),
						style.FontFeatures("tnum"),
						style.TextColor(colorCanvasHUDMetric),
						style.NoWrap(true),
						style.MaxLines(1),
						style.NoShrink(true),
					)
				}

				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(4),
					style.Shrink(1),
				).Children(func() {
					ui.Row().
						Label(func() string { return codexHUDMemo.Get().Full }).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Height(20),
							style.Gap(4),
							style.Padding(0, 8.5),
							style.Radius(999),
							style.BorderWidth(1),
							style.Background(colorCanvasHUDBg),
							style.BorderColor(colorCanvasHUDBdr),
							style.Shrink(1),
							style.Dynamic(func() style.Attr {
								if showCue() {
									return style.MaxWidth(220)
								}
								return style.MaxWidth(320)
							}),
						).Children(func() {
						ui.Show(func() bool { return codexHUDMemo.Get().Model != "" }, func() {
							ui.Text(func() string { return codexHUDMemo.Get().Model }).Style(
								style.FontSize(10.5),
								style.FontWeight(style.Medium),
								style.TextColor(colorCanvasHUDIdentity),
								style.SingleLine(true),
								style.MaxLines(1),
								style.Shrink(1),
								style.Ellipsis("…"),
							)
						})
						ui.Show(func() bool { return codexHUDMemo.Get().Provider != "" }, func() {
							ui.Show(func() bool { return codexHUDMemo.Get().Model != "" }, renderDot)
							ui.Text(func() string { return codexHUDMemo.Get().Provider }).Style(
								style.FontSize(10.5),
								style.FontWeight(style.Medium),
								style.TextColor(colorCanvasHUDIdentity),
								style.NoWrap(true),
								style.MaxLines(1),
								style.NoShrink(true),
							)
						})
						ui.Show(func() bool { return codexHUDMemo.Get().hasMetrics() }, func() {
							ui.Box().Style(
								style.Width(1),
								style.Height(9),
								style.Margin(0, 2),
								style.Background(colorCanvasHUDDivider),
								style.NoShrink(true),
							)
							ui.Row().Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Gap(3.5),
								style.NoShrink(true),
							).Children(func() {
								ui.Show(func() bool { return codexHUDMemo.Get().Turns != "" }, func() {
									renderMetric(func() string { return codexHUDMemo.Get().Turns })
								})
								ui.Show(func() bool { return codexHUDMemo.Get().Tokens != "" }, func() {
									ui.Show(func() bool { return codexHUDMemo.Get().Turns != "" }, renderDot)
									renderMetric(func() string { return codexHUDMemo.Get().Tokens })
								})
								ui.Show(func() bool { return codexHUDMemo.Get().CachePct != "" }, func() {
									ui.Show(func() bool {
										h := codexHUDMemo.Get()
										return h.Turns != "" || h.Tokens != ""
									}, renderDot)
									renderMetric(func() string { return codexHUDMemo.Get().CachePct })
								})
							})
						})
					})
					ui.Show(func() bool {
						return codexHUDMemo.Get().CanReset && onReset != nil
					}, func() {
						ui.ButtonBase().
							Label(func() string { return tr.T(lang(), "capsule.canvasResetContext") }).
							OnClick(onReset).
							Style(
								style.Width(20),
								style.Height(20),
								style.Radius(10),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.Background(colorCanvasHUDBg),
								style.BorderWidth(1),
								style.BorderColor(colorCanvasHUDBdr),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(colorChipHover)),
								style.Pressed(style.Background(colorChipPressed)),
								style.NoShrink(true),
							).
							Children(func() {
								drawIcon(iconReset, 10, colorCanvasHUDMetric)
							})
					})
				})
			})

			modelFn := func() (string, bool) {
				width := float32(rowSize.Get().Width)
				if width <= 0 {
					width = 452
				}
				return resolveCapsuleModelBadgeFit(snapSig.Get(), min(220, max(64, width-140)))
			}
			ui.Show(func() bool {
				lbl, _ := modelFn()
				return !codexHUDMemo.Get().Active && lbl != "" && !showCue()
			}, func() {
				capsuleModelBadge(modelFn)
			})
		})

		// Upper Typewriter Paper Sheet (only mounted when total lines > 3).
		if paperState != nil {
			ui.Show(showPaper, func() {
				renderTypewriterPaperSheet(typewriterPaperSheetSpec{
					tr:       tr,
					lang:     lang,
					state:    paperState,
					editable: func() bool { return canEditCapsulePaper(snapSig.Get().Capsule) },
					lineCount: func() int {
						if paperState.editing.Get() {
							n := len(domain.WrapTypewriterLines(paperState.editDraft.Get(), capsuleTranscriptMaxCols))
							if n < 1 {
								return 1
							}
							return n
						}
						if usePlainOverride() {
							return len(overrideViewMemo.Get().PaperLines)
						}
						return max(0, len(frameMemo.Get().lines)-capsuleTranscriptMaxLines)
					},
					viewFn: func() domain.TypewriterDocumentView {
						return domain.SplitTypewriterDocument(paperState.effectiveText(rawPlainFn()), capsuleTranscriptMaxCols, capsuleTranscriptMaxLines)
					},
					renderContent: func() {
						ui.DynamicOn(usePlainOverride, func(plain bool) {
							if plain {
								renderPlainPaperLines(func() []domain.TypewriterLine {
									return overrideViewMemo.Get().PaperLines
								})
								return
							}
							ui.For(paperCanvasLineIndices, func(idx int) int { return idx }, func(idx int) {
								renderCanvasPaperLine(func() []domain.CanvasSpan {
									lines := frameMemo.Get().lines
									split := len(lines) - capsuleTranscriptMaxLines
									if idx < split {
										return lines[idx]
									}
									return nil
								})
							})
						})
					},
				})
			})
		}

		// Bottom Live 3-Line Carriage viewport (always <= 3 lines, crisp active ink).
		ui.Box().Style(
			style.Overflow(style.Clip),
			style.Align(style.Stretch),
			style.Dynamic(func() style.Attr {
				n := min(carriageLineCount(), capsuleTranscriptMaxLines)
				if n <= 0 {
					return style.Height(0)
				}
				return style.Height(float32(n)*capsuleTranscriptLineH + float32(n-1)*capsuleTranscriptLineGap)
			}),
		).Children(func() {
			ui.DynamicOn(usePlainOverride, func(plain bool) {
				if plain {
					ui.Column().Style(
						style.Align(style.Stretch),
						style.Gap(capsuleTranscriptLineGap),
					).Children(func() {
						ui.For(carriageIndices, func(idx int) int { return idx }, func(idx int) {
							ui.Row().Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Height(capsuleTranscriptLineH),
								style.NoShrink(true),
							).Children(func() {
								ui.Text(func() string {
									var lines []domain.TypewriterLine
									if paperState != nil && paperState.editing.Get() {
										tail := paperState.effectiveLiveTail(rawPlainFn())
										lines = domain.SplitTypewriterDocument(tail, capsuleTranscriptMaxCols, capsuleTranscriptMaxLines).CarriageLines
									} else {
										lines = overrideViewMemo.Get().CarriageLines
									}
									if idx < len(lines) {
										return lines[idx].Text
									}
									return ""
								}).Style(
									style.FontSize(13.5),
									style.LineHeight(1.38),
									style.TextColor(style.Palette.Text),
									style.SingleLine(true),
									style.MaxLines(1),
									style.Ellipsis("…"),
									style.Shrink(1),
								)
							})
						})
					})
					return
				}

				ui.Column().Style(
					style.Align(style.Stretch),
					style.Gap(capsuleTranscriptLineGap),
				).Children(func() {
					ui.For(carriageIndices, func(idx int) int { return idx }, func(idx int) {
						renderCanvasLine(c, animTick.Get, func() ([]domain.CanvasSpan, bool) {
							lines := frameMemo.Get().lines
							start := max(0, len(lines)-capsuleTranscriptMaxLines)
							lineIdx := start + idx
							if lineIdx >= len(lines) {
								return nil, false
							}
							return lines[lineIdx], false
						}, tracker, func() bool { return reduceMotion })
					})
				})
			})
		})
	})
}

func renderCanvasPaperLine(lineFn func() []domain.CanvasSpan) {
	spansMemo := ui.NewMemoFunc(func() []indexedCanvasSpan {
		spans := lineFn()
		out := make([]indexedCanvasSpan, len(spans))
		for i, sp := range spans {
			out[i] = indexedCanvasSpan{idx: i, span: sp}
		}
		return out
	}, func(a, b []indexedCanvasSpan) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i].idx != b[i].idx || a[i].span != b[i].span {
				return false
			}
		}
		return true
	})

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Height(capsulePaperLineH-1),
		style.Gap(0),
		style.NoShrink(true),
	).Children(func() {
		ui.For(spansMemo, func(it indexedCanvasSpan) string {
			return it.span.Kind + ":" + string(it.span.Source) + ":" + strconv.Itoa(it.idx)
		}, func(it indexedCanvasSpan) {
			spanAt := func() domain.CanvasSpan {
				spans := lineFn()
				if it.idx >= len(spans) {
					return domain.CanvasSpan{}
				}
				return spans[it.idx]
			}
			spanText := func() string {
				return renderSpanDisplayText(spanAt().Text)
			}
			if it.span.Kind == "term" {
				el := ui.Box().Style(
					style.Align(style.Center),
					style.Justify(style.Center),
				)
				el.Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W <= 0 || r.H <= 0 {
						return
					}
					sp := spanAt()
					lineToken := colorCanvasTermLineVocab
					if sp.Source == domain.TermSourceInferred {
						lineToken = colorCanvasTermLineInferred
					}
					col := p.Theme().Resolve(lineToken).Alpha(0.75)
					p.Fill(ui.Rect{X: r.X + 0.5, Y: r.Y + r.H - 1.5, W: max(0, r.W-1), H: 1}, col, 0.5)
				})
				el.Children(func() {
					ui.Text(spanText).Style(
						style.FontSize(13),
						style.LineHeight(1.48),
						style.TextColor(colorCanvasTermFg),
						style.SingleLine(true),
						style.MaxLines(1),
					)
				})
				return
			}
			ui.Text(spanText).Style(
				style.FontSize(13),
				style.LineHeight(1.48),
				style.TextColor(colorPaperText),
				style.SingleLine(true),
				style.MaxLines(1),
			)
		})
	})
}

type indexedCanvasSpan struct {
	idx  int
	span domain.CanvasSpan
}

func renderSpanDisplayText(text string) string {
	// Keep boundary spaces visible across adjacent ui.Text spans; text shaping
	// collapses trailing ASCII spaces on single-line boxes.
	if strings.HasPrefix(text, " ") {
		text = "\u00A0" + text[1:]
	}
	if strings.HasSuffix(text, " ") {
		text = text[:len(text)-1] + "\u00A0"
	}
	return text
}

func renderCanvasLine(
	c *ui.Context,
	tickFn func() int,
	lineFn func() ([]domain.CanvasSpan, bool),
	tracker *canvasAnimTracker,
	reduceMotion func() bool,
) {
	spansMemo := ui.NewMemoFunc(func() []indexedCanvasSpan {
		spans, _ := lineFn()
		out := make([]indexedCanvasSpan, len(spans))
		for i, sp := range spans {
			out[i] = indexedCanvasSpan{idx: i, span: sp}
		}
		return out
	}, func(a, b []indexedCanvasSpan) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i].idx != b[i].idx || a[i].span != b[i].span {
				return false
			}
		}
		return true
	})

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Height(capsuleTranscriptLineH),
		style.Gap(0),
		style.NoShrink(true),
	).Children(func() {
		ui.For(spansMemo, func(it indexedCanvasSpan) string {
			return it.span.Kind + ":" + string(it.span.Source) + ":" + strconv.Itoa(it.idx)
		}, func(it indexedCanvasSpan) {
			spanAt := func() (domain.CanvasSpan, bool) {
				spans, isOld := lineFn()
				if it.idx >= len(spans) {
					return domain.CanvasSpan{}, isOld
				}
				return spans[it.idx], isOld
			}
			spanText := func() string {
				sp, _ := spanAt()
				return renderSpanDisplayText(sp.Text)
			}

			kind := it.span.Kind
			switch kind {
			case "correction":
				el := ui.Box().Style(
					style.Radius(3),
					style.Padding(0, 1),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Dynamic(func() style.Attr {
						_ = tickFn()
						sp, _ := spanAt()
						age := tracker.spanAge(sp.OpSeq, c.Now())
						bgT, _, _, _ := correctionHighlightState(age, reduceMotion())
						if bgT <= 0 {
							return style.Background(style.Transparent)
						}
						isDark := c.Theme().Dark
						baseBg := colorCanvasCorrBgLight
						if isDark {
							baseBg = colorCanvasCorrBgDark
						}
						return style.Background(baseBg.Alpha(bgT))
					}),
				)
				el.Draw(func(p *ui.Painter, r ui.Rect) {
					if !p.ReduceMotion() {
						return
					}
					sp, _ := spanAt()
					age := tracker.spanAge(sp.OpSeq, p.Now())
					_, _, ul, active := correctionHighlightState(age, true)
					if active && ul > 0 && r.W > 0 {
						col := p.Theme().Resolve(colorCanvasCorrUnderline)
						p.Fill(ui.Rect{X: r.X + 0.5, Y: r.Y + r.H - 1.5, W: max(0, r.W-1), H: 1}, col.Alpha(ul), 0.5)
					}
				})
				el.Children(func() {
					ui.Text(spanText).Style(
						style.FontSize(13.5),
						style.LineHeight(1.38),
						style.SingleLine(true),
						style.MaxLines(1),
						style.Dynamic(func() style.Attr {
							_ = tickFn()
							sp, isOld := spanAt()
							if isOld {
								return style.TextColor(colorTranscriptOld)
							}
							age := tracker.spanAge(sp.OpSeq, c.Now())
							_, fgT, _, _ := correctionHighlightState(age, reduceMotion())
							isDark := c.Theme().Dark
							baseFg := colorCanvasTextLight
							peakFg := colorCanvasCorrFgLight
							if isDark {
								baseFg = colorCanvasTextDark
								peakFg = colorCanvasCorrFgDark
							}
							return style.TextColor(blendColor(baseFg, peakFg, fgT))
						}),
					)
				})

			case "term":
				el := ui.Box().Style(
					style.Align(style.Center),
					style.Justify(style.Center),
				)
				el.Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W <= 0 || r.H <= 0 {
						return
					}
					sp, isOld := spanAt()
					lineToken := colorCanvasTermLineVocab
					if sp.Source == domain.TermSourceInferred {
						lineToken = colorCanvasTermLineInferred
					}
					col := p.Theme().Resolve(lineToken)
					if isOld {
						col = col.Alpha(0.65)
					}
					p.Fill(ui.Rect{X: r.X + 0.5, Y: r.Y + r.H - 1.5, W: max(0, r.W-1), H: 1}, col, 0.5)
				})
				el.Children(func() {
					ui.Text(spanText).Style(
						style.FontSize(13.5),
						style.LineHeight(1.38),
						style.SingleLine(true),
						style.MaxLines(1),
						style.Dynamic(func() style.Attr {
							_, isOld := spanAt()
							if isOld {
								return style.TextColor(colorTranscriptOld)
							}
							return style.TextColor(colorCanvasTermFg)
						}),
					)
				})

			case "visual_marker":
				renderVisualMarkerBadge(spanText, func() bool {
					_, isOld := spanAt()
					return isOld
				})

			case "raw":
				ui.Text(spanText).Style(
					style.FontSize(13.5),
					style.LineHeight(1.38),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Dynamic(func() style.Attr {
						_, isOld := spanAt()
						if isOld {
							return style.TextColor(colorTranscriptSoftOld)
						}
						return style.TextColor(colorCanvasRaw)
					}),
				)

			default:
				ui.Text(spanText).Style(
					style.FontSize(13.5),
					style.LineHeight(1.38),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Dynamic(func() style.Attr {
						_, isOld := spanAt()
						if isOld {
							return style.TextColor(colorTranscriptOld)
						}
						return style.TextColor(style.Palette.Text)
					}),
				)
			}
		})
	})
}
