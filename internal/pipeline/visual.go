package pipeline

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
)

const visualThumbMaxWidth = 120

var visualMarkerTokenRe = regexp.MustCompile(`\[img_\d+\]`)

type visualAnchorState struct {
	seq           int
	marker        string
	anchorAtMS    int64
	anchorRawFull string
	segID         string
}

type VisualCaptureCollector struct {
	mu       sync.Mutex
	started  time.Time
	nextSeq  int
	images   []domain.ImageAttachment
	anchors  []visualAnchorState
	maxBytes int
}

func NewVisualCaptureCollector(started time.Time) *VisualCaptureCollector {
	return &VisualCaptureCollector{started: started, nextSeq: 1, maxBytes: 12 << 20}
}

func (c *VisualCaptureCollector) Add(data []byte, mime string, width, height int, at time.Time) bool {
	var anchor domain.VisualAnchor
	if c != nil {
		ms := at.Sub(c.started).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		anchor = domain.VisualAnchor{AnchorAtMS: ms, Captured: true}
	}
	_, ok := c.AddWithAnchor(data, mime, width, height, at, anchor)
	return ok
}

func (c *VisualCaptureCollector) AddWithAnchor(data []byte, mime string, width, height int, at time.Time, anchor domain.VisualAnchor) (domain.ImageAttachment, bool) {
	if c == nil || len(data) == 0 {
		return domain.ImageAttachment{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.images) >= domain.MaxVisualCaptures {
		return domain.ImageAttachment{}, false
	}
	used := 0
	for _, img := range c.images {
		used += len(img.Data)
	}
	if used+len(data) > c.maxBytes {
		return domain.ImageAttachment{}, false
	}
	if len(c.images) == 0 && c.nextSeq <= 0 {
		c.nextSeq = 1
	}
	seq := c.nextSeq
	if seq <= 0 {
		seq = 1
	}
	c.nextSeq = seq + 1

	copyData := append([]byte(nil), data...)
	ms := at.Sub(c.started).Milliseconds()
	if ms < 0 {
		ms = 0
	}
	anchorMS := anchor.AnchorAtMS
	if !anchor.Captured || anchorMS < 0 {
		anchorMS = ms
	}
	marker := domain.VisualMarker(seq)
	thumb := makeThumbnailJPEG(copyData, visualThumbMaxWidth)
	att := domain.ImageAttachment{
		Seq:          seq,
		Marker:       marker,
		CapturedAtMS: ms,
		AnchorAtMS:   anchorMS,
		MIME:         mime,
		Width:        width,
		Height:       height,
		Data:         copyData,
		ThumbJPEG:    thumb,
	}
	c.images = append(c.images, att)
	c.anchors = append(c.anchors, visualAnchorState{
		seq:           seq,
		marker:        marker,
		anchorAtMS:    anchorMS,
		anchorRawFull: anchor.RawFull,
	})
	return att, true
}

func (c *VisualCaptureCollector) SetAnchorSegID(seq int, segID string) {
	if c == nil || segID == "" {
		return
	}
	c.mu.Lock()
	for i := range c.anchors {
		if c.anchors[i].seq == seq {
			c.anchors[i].segID = segID
			break
		}
	}
	c.mu.Unlock()
}

func (c *VisualCaptureCollector) Remove(seq int) (visualAnchorState, bool) {
	if c == nil {
		return visualAnchorState{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := -1
	for i, img := range c.images {
		if img.Seq == seq {
			idx = i
			break
		}
	}
	if idx < 0 {
		return visualAnchorState{}, false
	}
	var removed visualAnchorState
	if idx < len(c.anchors) {
		removed = c.anchors[idx]
		c.anchors = slices.Delete(c.anchors, idx, idx+1)
	}
	c.images = slices.Delete(c.images, idx, idx+1)
	if len(c.images) == 0 {
		c.nextSeq = 1
	}
	return removed, true
}

func (c *VisualCaptureCollector) Images() []domain.ImageAttachment {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]domain.ImageAttachment, len(c.images))
	for i, img := range c.images {
		out[i] = img
		out[i].Data = append([]byte(nil), img.Data...)
		if img.ThumbJPEG != nil {
			out[i].ThumbJPEG = append([]byte(nil), img.ThumbJPEG...)
		}
	}
	return out
}

func (c *VisualCaptureCollector) Anchors() []visualAnchorState {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.anchors) == 0 {
		return nil
	}
	out := make([]visualAnchorState, len(c.anchors))
	copy(out, c.anchors)
	return out
}

func (c *VisualCaptureCollector) Thumbs() []domain.VisualThumb {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.images) == 0 {
		return nil
	}
	out := make([]domain.VisualThumb, len(c.images))
	for i, img := range c.images {
		marker := img.Marker
		if marker == "" {
			marker = domain.VisualMarker(img.Seq)
		}
		var thumb []byte
		if len(img.ThumbJPEG) > 0 {
			thumb = append([]byte(nil), img.ThumbJPEG...)
		}
		out[i] = domain.VisualThumb{
			Seq:       img.Seq,
			Marker:    marker,
			Width:     img.Width,
			Height:    img.Height,
			ThumbJPEG: thumb,
		}
	}
	return out
}

func (c *VisualCaptureCollector) LastSeq() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.images) == 0 {
		return 0
	}
	return c.images[len(c.images)-1].Seq
}

func (c *VisualCaptureCollector) Count() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.images)
}

func VisualMarkers(images []domain.ImageAttachment) string {
	out := ""
	for _, img := range images {
		if out != "" {
			out += " "
		}
		out += "[image-" + itoa(img.Seq) + " at " + formatSeconds(img.CapturedAtMS) + "s]"
	}
	return out
}

// ProjectMarkersIntoTranscript deterministically inserts each anchor's [img_N]
// marker into rawText using a 3-layer monotonic alignment:
//  1. Exact prefix match on anchorRawFull
//  2. Normalized sliding tail-window / bounded LCS match (reusing canvas normalizer)
//  3. Audio time ratio with safe word-boundary snapping (never splits English words)
func ProjectMarkersIntoTranscript(rawText string, totalAudioMS int64, anchors []visualAnchorState) string {
	if len(anchors) == 0 {
		return rawText
	}
	rawRunes := []rune(rawText)
	rawLen := len(rawRunes)
	tNorm, tPos := canvas.NormalizeForAnchor(rawRunes)

	type placement struct {
		pos    int
		marker string
	}
	placements := make([]placement, 0, len(anchors))
	cursor := 0
	normCursor := 0

	for _, a := range anchors {
		marker := a.marker
		if marker == "" {
			marker = domain.VisualMarker(a.seq)
		}
		pos := -1

		if strings.TrimSpace(a.anchorRawFull) != "" {
			anchorRunes := []rune(a.anchorRawFull)
			// Level 1: exact rune prefix match from the start of rawText.
			if rawLen >= len(anchorRunes) && slices.Equal(rawRunes[:len(anchorRunes)], anchorRunes) {
				pos = len(anchorRunes)
			}
			// Level 1b: exact normalized prefix match.
			if pos < 0 {
				aNorm, _ := canvas.NormalizeForAnchor(anchorRunes)
				if len(aNorm) == 0 {
					pos = cursor
				} else if len(tNorm) >= len(aNorm) && slices.Equal(tNorm[:len(aNorm)], aNorm) {
					pos = tPos[len(aNorm)-1] + 1
				} else {
					// Level 2: normalized sliding tail-window suffix match.
					pos, normCursor = findNormalizedAnchorEnd(aNorm, tNorm, tPos, normCursor, rawLen)
					if pos < 0 {
						// Level 2b: bounded LCS alignment fallback for simultaneous edits/homophones.
						if endIdx := findBoundedLCSEnd(aNorm, tNorm, normCursor); endIdx >= normCursor && endIdx < len(tPos) {
							pos = tPos[endIdx] + 1
							normCursor = endIdx + 1
						}
					}
				}
			}
		}

		// Level 3: audio time ratio + safe word-boundary snapping (batch/cloud STT).
		if pos < 0 {
			if totalAudioMS > 0 && a.anchorAtMS > 0 && rawLen > 0 {
				ratio := float64(a.anchorAtMS) / float64(totalAudioMS)
				if ratio < 0 {
					ratio = 0
				}
				if ratio > 1 {
					ratio = 1
				}
				approx := int(math.Round(ratio * float64(rawLen)))
				pos = snapToWordBoundary(rawRunes, approx, cursor)
			} else if strings.TrimSpace(a.anchorRawFull) == "" && a.anchorAtMS <= 0 {
				pos = cursor
			} else {
				pos = rawLen
			}
		}

		if pos < cursor {
			pos = cursor
		}
		if pos > rawLen {
			pos = rawLen
		}
		cursor = pos
		for normCursor < len(tPos) && tPos[normCursor] < cursor {
			normCursor++
		}
		placements = append(placements, placement{pos: pos, marker: marker})
	}

	var b strings.Builder
	b.Grow(len(rawText) + len(placements)*10)
	prev := 0
	for _, p := range placements {
		seg := string(rawRunes[prev:p.pos])
		if seg != "" {
			b.WriteString(seg)
		}
		writeInlineMarker(&b, p.marker, p.pos < rawLen, rawRunes, p.pos)
		prev = p.pos
	}
	if prev < rawLen {
		b.WriteString(string(rawRunes[prev:]))
	}
	return strings.TrimSpace(b.String())
}

func writeInlineMarker(b *strings.Builder, marker string, hasAfter bool, rawRunes []rune, pos int) {
	if b.Len() > 0 {
		lastRune, _ := utf8.DecodeLastRuneInString(b.String())
		if !unicode.IsSpace(lastRune) {
			b.WriteByte(' ')
		}
	}
	b.WriteString(marker)
	if hasAfter && pos < len(rawRunes) && !unicode.IsSpace(rawRunes[pos]) {
		b.WriteByte(' ')
	}
}

func findNormalizedAnchorEnd(aNorm, tNorm []rune, tPos []int, normCursor, rawLen int) (int, int) {
	flen := len(aNorm)
	tlen := len(tNorm)
	if flen == 0 || tlen == 0 || normCursor >= tlen {
		return -1, normCursor
	}
	minAnchor := min(4, flen)
	maxAnchor := min(16, flen)
	for k := maxAnchor; k >= minAnchor; k-- {
		anchor := aNorm[flen-k:]
		expected := flen - k
		winStart := max(normCursor, expected-48)
		winEnd := min(tlen, flen+48)
		if k < 6 {
			winStart = max(normCursor, expected-16)
			winEnd = min(tlen, flen+16)
		}
		bestPos := -1
		bestDist := 0
		for i := winStart; i+k <= winEnd; i++ {
			if slices.Equal(tNorm[i:i+k], anchor) {
				dist := i - expected
				if dist < 0 {
					dist = -dist
				}
				if bestPos < 0 || dist < bestDist {
					bestPos = i
					bestDist = dist
				}
			}
		}
		if bestPos >= 0 {
			endIdx := bestPos + k - 1
			if endIdx < len(tPos) {
				return tPos[endIdx] + 1, endIdx + 1
			}
			return rawLen, tlen
		}
	}
	return -1, normCursor
}

func findBoundedLCSEnd(aNorm, tNorm []rune, normCursor int) int {
	flen := len(aNorm)
	tlen := len(tNorm)
	if flen == 0 || tlen == 0 || normCursor >= tlen {
		return -1
	}
	m := min(40, flen)
	tail := aNorm[flen-m:]
	winStart := max(normCursor, flen-m-20)
	winEnd := min(tlen, flen+40)
	if winEnd <= winStart {
		return -1
	}
	win := tNorm[winStart:winEnd]
	n := len(win)
	prev := make([]int, n+1)
	curr := make([]int, n+1)
	for i := 1; i <= m; i++ {
		curr[0] = -2 * i
		fr := tail[i-1]
		for j := 1; j <= n; j++ {
			diag := prev[j-1]
			if fr == win[j-1] {
				diag += 2
			} else {
				diag -= 1
			}
			up := prev[j] - 2
			left := curr[j-1] - 2
			best := diag
			if up > best {
				best = up
			}
			if left > best {
				best = left
			}
			curr[j] = best
		}
		prev, curr = curr, prev
	}
	bestScore := prev[1]
	bestJ := 1
	for j := 2; j <= n; j++ {
		if prev[j] >= bestScore {
			bestScore = prev[j]
			bestJ = j
		}
	}
	if bestScore < max(4, (m*3)/4) {
		return -1
	}
	return winStart + bestJ - 1
}

func isASCIIWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
}

func snapToWordBoundary(runes []rune, idx, minIdx int) int {
	n := len(runes)
	if idx <= minIdx {
		return minIdx
	}
	if idx >= n {
		return n
	}
	// If already at a safe boundary (outside the middle of an ASCII word), keep it.
	if !(isASCIIWordRune(runes[idx-1]) && isASCIIWordRune(runes[idx])) {
		return idx
	}
	// Prefer a punctuation/space boundary within ±6 runes.
	for delta := 1; delta <= 6; delta++ {
		if right := idx + delta; right <= n && (right == n || !isASCIIWordRune(runes[right])) {
			return right
		}
		if left := idx - delta; left >= minIdx && (left == minIdx || !isASCIIWordRune(runes[left-1])) {
			return left
		}
	}
	// Still inside a long English word: walk forward to end of word so we never split it.
	for idx < n && isASCIIWordRune(runes[idx]) {
		idx++
	}
	return idx
}

// EnsureVisualMarkersPreserved restores any [img_N] markers that an LLM
// accidentally dropped during polishing, preserving their relative positions.
func EnsureVisualMarkersPreserved(sourceText, polished string, images []domain.ImageAttachment) string {
	if len(images) == 0 || strings.TrimSpace(polished) == "" {
		return polished
	}
	srcRunes := []rune(sourceText)
	srcLen := len(srcRunes)
	out := polished
	for _, img := range images {
		marker := img.Marker
		if marker == "" {
			marker = domain.VisualMarker(img.Seq)
		}
		if strings.Contains(out, marker) {
			continue
		}
		ratio := 1.0
		if idx := strings.Index(sourceText, marker); idx >= 0 && srcLen > 0 {
			runeIdx := utf8.RuneCountInString(sourceText[:idx])
			ratio = float64(runeIdx) / float64(srcLen)
		}
		outRunes := []rune(out)
		insertAt := int(math.Round(ratio * float64(len(outRunes))))
		insertAt = snapToWordBoundary(outRunes, insertAt, 0)
		var b strings.Builder
		b.WriteString(string(outRunes[:insertAt]))
		writeInlineMarker(&b, marker, insertAt < len(outRunes), outRunes, insertAt)
		b.WriteString(string(outRunes[insertAt:]))
		out = strings.TrimSpace(b.String())
	}
	return out
}

// StripVisualMarkerTokens removes inline [img_N] placeholders for restricted
// secure fields where image pasting is blocked.
func StripVisualMarkerTokens(text string) string {
	if text == "" || !strings.Contains(text, "[img_") {
		return text
	}
	cleaned := visualMarkerTokenRe.ReplaceAllString(text, "")
	for strings.Contains(cleaned, "  ") {
		cleaned = strings.ReplaceAll(cleaned, "  ", " ")
	}
	return strings.TrimSpace(cleaned)
}

func makeThumbnailJPEG(data []byte, maxWidth int) []byte {
	if len(data) == 0 || maxWidth <= 0 {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}
	dw, dh := sw, sh
	if sw > maxWidth {
		scale := float64(maxWidth) / float64(sw)
		dw = maxWidth
		dh = max(1, int(math.Round(float64(sh)*scale)))
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		sy := sb.Min.Y + int(float64(y)*float64(sh)/float64(dh))
		if sy >= sb.Max.Y {
			sy = sb.Max.Y - 1
		}
		for x := 0; x < dw; x++ {
			sx := sb.Min.X + int(float64(x)*float64(sw)/float64(dw))
			if sx >= sb.Max.X {
				sx = sb.Max.X - 1
			}
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 72}); err != nil {
		return nil
	}
	return buf.Bytes()
}

// CombineScreenContext merges image timestamp markers and OCR text into a
// single compact ScreenContext string.
func CombineScreenContext(visualMarkers, ocrText string) string {
	vm := strings.TrimSpace(visualMarkers)
	ocr := strings.TrimSpace(ocrText)
	switch {
	case vm != "" && ocr != "":
		return vm + "\n" + ocr
	case vm != "":
		return vm
	default:
		return ocr
	}
}

// IsImageUnsupportedError reports whether an LLM or harness error indicates
// the target model/endpoint does not accept image attachments.
func IsImageUnsupportedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, token := range []string{
		"image_url",
		"does not support image",
		"not support image",
		"image input",
		"images are not supported",
		"multimodal",
		"vision is not supported",
		"vision not supported",
		"unsupported content type",
		"invalid content type",
		"unknown variant `image`",
		"no endpoints found that support image",
	} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return false
}

var _ domain.VisualCaptureController = (*Controller)(nil)

// SnapshotVisualAnchor captures the current pure-speech transcript and elapsed
// recording timestamp so a box selection pins its [img_N] marker at MouseDown.
func (c *Controller) SnapshotVisualAnchor() domain.VisualAnchor {
	return c.snapshotVisualAnchor(nil)
}

func (c *Controller) snapshotVisualAnchor(expected *recordingSession) domain.VisualAnchor {
	c.mu.Lock()
	rec := c.rec
	if rec == nil || rec.stopping || rec.cancelled || rec.visual == nil || (expected != nil && rec != expected) {
		c.mu.Unlock()
		return domain.VisualAnchor{}
	}
	ms := c.now().Sub(rec.visual.started).Milliseconds()
	if ms < 0 {
		ms = 0
	}
	raw := rec.lastRaw
	if raw == "" {
		raw = rec.partial.Text
	}
	c.mu.Unlock()
	return domain.VisualAnchor{
		AnchorAtMS: ms,
		RawFull:    raw,
		Captured:   true,
	}
}

// AddVisualCapture attaches a captured image to the currently active recording
// session without interrupting audio capture.
func (c *Controller) AddVisualCapture(data []byte, mime string, width, height int) bool {
	return c.AddVisualCaptureWithAnchor(data, mime, width, height, c.SnapshotVisualAnchor())
}

// AddVisualCaptureWithAnchor attaches a captured image together with a locked
// speech anchor, pinning [img_N] into the live canvas or non-canvas subtitle stream.
func (c *Controller) AddVisualCaptureWithAnchor(data []byte, mime string, width, height int, anchor domain.VisualAnchor) bool {
	return c.addVisualCaptureWithAnchor(context.Background(), nil, data, mime, width, height, anchor)
}

func (c *Controller) addVisualCaptureWithAnchor(ctx context.Context, expected *recordingSession, data []byte, mime string, width, height int, anchor domain.VisualAnchor) bool {
	c.mu.Lock()
	rec := c.rec
	if rec == nil || rec.stopping || rec.cancelled || rec.visual == nil || (expected != nil && rec != expected) || ctx.Err() != nil {
		c.mu.Unlock()
		return false
	}
	if !anchor.Captured {
		ms := c.now().Sub(rec.visual.started).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		raw := rec.lastRaw
		if raw == "" {
			raw = rec.partial.Text
		}
		anchor = domain.VisualAnchor{AnchorAtMS: ms, RawFull: raw, Captured: true}
	}
	att, ok := rec.visual.AddWithAnchor(data, mime, width, height, c.now(), anchor)
	if !ok {
		c.mu.Unlock()
		return false
	}
	cs := rec.canvas
	c.snapshot.Capsule.VisualCount = rec.visual.Count()
	c.snapshot.Capsule.VisualThumbs = rec.visual.Thumbs()
	c.snapshot.Capsule.VisualNotice = domain.Message{}
	if cs == nil {
		c.applyPartialLocked(rec)
	}
	c.publishLocked()
	c.mu.Unlock()

	if cs != nil {
		cs.feedMu.Lock()
		segID := cs.feed.InsertVisualMarker(att.Seq, att.Marker, anchor.RawFull, c.now())
		cs.feedMu.Unlock()
		rec.visual.SetAnchorSegID(att.Seq, segID)
	}
	return true
}

// RemoveVisualCapture removes a screenshot attachment and its corresponding
// inline [img_N] marker from the active recording session.
func (c *Controller) RemoveVisualCapture(seq int) bool {
	c.mu.Lock()
	rec := c.rec
	if rec == nil || rec.stopping || rec.cancelled || rec.visual == nil {
		c.mu.Unlock()
		return false
	}
	removed, ok := rec.visual.Remove(seq)
	if !ok {
		c.mu.Unlock()
		return false
	}
	cs := rec.canvas
	c.snapshot.Capsule.VisualCount = rec.visual.Count()
	c.snapshot.Capsule.VisualThumbs = rec.visual.Thumbs()
	if cs == nil {
		c.applyPartialLocked(rec)
	}
	c.publishLocked()
	c.mu.Unlock()

	if cs != nil {
		cs.doc.RemoveVisualMarker(removed.segID, removed.marker)
	}
	return true
}

// VisualSelection keeps asynchronous selection work tied to its original recording.
type VisualSelection struct {
	ctrl *Controller
	rec  *recordingSession
}

func (c *Controller) VisualSelection() *VisualSelection {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec == nil || c.rec.stopping || c.rec.cancelled || c.rec.visual == nil {
		return nil
	}
	return &VisualSelection{ctrl: c, rec: c.rec}
}

func (s *VisualSelection) Progress() (captured, nextSeq int) {
	s.ctrl.mu.Lock()
	defer s.ctrl.mu.Unlock()
	if s.ctrl.rec != s.rec || s.rec.stopping || s.rec.cancelled {
		return 0, 0
	}
	v := s.rec.visual
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.images), v.nextSeq
}

func (s *VisualSelection) Anchor() domain.VisualAnchor {
	return s.ctrl.snapshotVisualAnchor(s.rec)
}

func (s *VisualSelection) Attach(ctx context.Context, data []byte, width, height int, anchor domain.VisualAnchor) bool {
	return s.ctrl.addVisualCaptureWithAnchor(ctx, s.rec, data, "image/jpeg", width, height, anchor)
}

func (s *VisualSelection) Notify(msg domain.Message) {
	s.ctrl.notifyVisualNotice(s.rec, msg)
}

func (s *VisualSelection) SetBanner(banner *domain.VisualSelectBanner) bool {
	c := s.ctrl
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec != s.rec || s.rec.stopping || s.rec.cancelled {
		return false
	}
	current := c.snapshot.Capsule.VisualSelect
	if (current != nil && banner != nil && *current == *banner) || (current == nil && banner == nil) {
		return true
	}
	if banner != nil {
		copy := *banner
		banner = &copy
	}
	c.snapshot.Capsule.VisualSelect = banner
	c.publishLocked()
	return true
}

func (c *Controller) SetVisualSelectExit(fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.exitVisualSelect = fn
}

func (c *Controller) ExitVisualSelect() {
	c.mu.Lock()
	fn := c.exitVisualSelect
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// VisualCaptureCount returns the number of screenshots attached to the active
// recording session.
func (c *Controller) VisualCaptureCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec == nil || c.rec.stopping || c.rec.cancelled || c.rec.visual == nil {
		return 0
	}
	return c.rec.visual.Count()
}

// VisualCaptureFull reports whether the active recording session has already
// reached the per-dictation screenshot limit (3 captures).
func (c *Controller) VisualCaptureFull() bool {
	return c.VisualCaptureCount() >= domain.MaxVisualCaptures
}

// NotifyVisualNotice displays a transient visual-capture notice (such as limit
// reached or Screen Recording permission failure) on the Capsule during an
// active recording session without interrupting audio capture.
func (c *Controller) NotifyVisualNotice(msg domain.Message) {
	c.notifyVisualNotice(nil, msg)
}

func (c *Controller) notifyVisualNotice(expected *recordingSession, msg domain.Message) {
	c.mu.Lock()
	if c.rec == nil || c.rec.stopping || c.rec.cancelled || (expected != nil && c.rec != expected) {
		c.mu.Unlock()
		return
	}
	rec := c.rec
	c.snapshot.Capsule.VisualNotice = msg
	c.publishLocked()
	c.mu.Unlock()

	if msg.Key == "" {
		return
	}
	time.AfterFunc(3*time.Second, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.rec != rec || c.snapshot.Capsule.VisualNotice.Key != msg.Key {
			return
		}
		c.snapshot.Capsule.VisualNotice = domain.Message{}
		c.publishLocked()
	})
}

// HasActiveRecording reports whether a dictation recording session is currently
// capturing audio.
func (c *Controller) HasActiveRecording() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rec != nil && !c.rec.stopping && !c.rec.cancelled
}

// LastVisualAttachments returns a detached copy of the image attachments
// captured during the most recent completed dictation session.
func (c *Controller) LastVisualAttachments() []domain.ImageAttachment {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.lastVisual) == 0 {
		return nil
	}
	return cloneImageAttachments(c.lastVisual)
}

// ClearLastVisualAttachments releases the retained attachments from the last
// dictation session.
func (c *Controller) ClearLastVisualAttachments() {
	c.mu.Lock()
	c.lastVisual = nil
	c.mu.Unlock()
}

func cloneImageAttachments(images []domain.ImageAttachment) []domain.ImageAttachment {
	out := make([]domain.ImageAttachment, len(images))
	for i, img := range images {
		out[i] = img
		out[i].Data = append([]byte(nil), img.Data...)
		if img.ThumbJPEG != nil {
			out[i].ThumbJPEG = append([]byte(nil), img.ThumbJPEG...)
		}
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	b := make([]byte, 0, 10)
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func formatSeconds(ms int64) string {
	return itoa(int(ms/1000)) + "." + itoa(int((ms%1000)/100))
}
