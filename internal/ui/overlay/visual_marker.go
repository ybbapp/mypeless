package overlay

import (
	"regexp"
	"strings"
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const capsuleThumbStripHeight = 38

var (
	inlineVisualMarkerRe = regexp.MustCompile(`\[img_\d+\]`)

	colorMarkerBadgeBg     = style.LightDark(style.RGBA(14, 165, 233, 0.14), style.RGBA(56, 189, 248, 0.16))
	colorMarkerBadgeBorder = style.LightDark(style.RGBA(14, 165, 233, 0.42), style.RGBA(56, 189, 248, 0.48))
	colorMarkerBadgeFg     = style.LightDark(style.Hex("#0369A1"), style.Hex("#7DD3FC"))
	colorThumbCardBg       = style.LightDark(style.RGBA(15, 23, 42, 0.06), style.RGBA(255, 255, 255, 0.08))
	colorThumbCardBorder   = style.LightDark(style.RGBA(15, 23, 42, 0.14), style.RGBA(255, 255, 255, 0.16))
	colorThumbLabelBg      = style.RGBA(15, 23, 42, 0.72)
	colorThumbRemoveBg     = style.RGBA(15, 23, 42, 0.80)
)

type thumbCacheKey struct {
	seq  int
	size int
}

type thumbBitmapCache struct {
	mu    sync.Mutex
	items map[thumbCacheKey]*ui.Bitmap
}

func newThumbBitmapCache() *thumbBitmapCache {
	return &thumbBitmapCache{items: make(map[thumbCacheKey]*ui.Bitmap)}
}

func (c *thumbBitmapCache) getOrDecode(seq int, data []byte) *ui.Bitmap {
	if len(data) == 0 {
		return nil
	}
	key := thumbCacheKey{seq: seq, size: len(data)}
	c.mu.Lock()
	if bm, ok := c.items[key]; ok {
		c.mu.Unlock()
		return bm
	}
	c.mu.Unlock()

	bm, err := ui.DecodeBitmapScaled(data, 96)
	if err != nil || bm == nil {
		return nil
	}
	c.mu.Lock()
	if len(c.items) > 12 {
		clear(c.items)
	}
	c.items[key] = bm
	c.mu.Unlock()
	return bm
}

func markerBadgeDisplay(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\u00A0", ""))
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if s == "" {
		return "img"
	}
	return s
}

func renderVisualMarkerBadge(labelFn func() string, isOldFn func() bool) {
	ui.Row().
		Label(func() string {
			raw := strings.TrimSpace(strings.ReplaceAll(labelFn(), "\u00A0", ""))
			if raw == "" {
				return "[img]"
			}
			return raw
		}).
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(3),
			style.Height(18),
			style.Padding(0, 5),
			style.Radius(4),
			style.Background(colorMarkerBadgeBg),
			style.BorderWidth(1),
			style.BorderColor(colorMarkerBadgeBorder),
			style.NoShrink(true),
		).
		Children(func() {
			drawIcon(iconImage, 10, colorMarkerBadgeFg)
			ui.Text(func() string {
				return markerBadgeDisplay(labelFn())
			}).Style(
				style.FontSize(11),
				style.FontWeight(style.Semibold),
				style.NoWrap(true),
				style.MaxLines(1),
				style.Dynamic(func() style.Attr {
					if isOldFn != nil && isOldFn() {
						return style.TextColor(colorMarkerBadgeFg.Alpha(0.65))
					}
					return style.TextColor(colorMarkerBadgeFg)
				}),
			)
		})
}

func renderInlineMarkerSegments(text string, fontSize float32, textColor style.Color) {
	matches := inlineVisualMarkerRe.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		ui.Text(text).Style(
			style.FontSize(fontSize),
			style.LineHeight(1.38),
			style.TextColor(textColor),
			style.SingleLine(true),
			style.MaxLines(1),
		)
		return
	}
	cursor := 0
	for _, m := range matches {
		if m[0] > cursor {
			chunk := renderSpanDisplayText(text[cursor:m[0]])
			ui.Text(chunk).Style(
				style.FontSize(fontSize),
				style.LineHeight(1.38),
				style.TextColor(textColor),
				style.SingleLine(true),
				style.MaxLines(1),
			)
		}
		tok := text[m[0]:m[1]]
		renderVisualMarkerBadge(func() string { return tok }, nil)
		cursor = m[1]
	}
	if cursor < len(text) {
		chunk := renderSpanDisplayText(text[cursor:])
		ui.Text(chunk).Style(
			style.FontSize(fontSize),
			style.LineHeight(1.38),
			style.TextColor(textColor),
			style.SingleLine(true),
			style.MaxLines(1),
		)
	}
}

func capsuleVisualThumbStrip(
	ctrl domain.Controller,
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	cache := newThumbBitmapCache()
	thumbsMemo := ui.NewMemoFunc(func() []domain.VisualThumb {
		src := snapSig.Get().Capsule.VisualThumbs
		if len(src) == 0 {
			return nil
		}
		out := make([]domain.VisualThumb, len(src))
		copy(out, src)
		return out
	}, func(a, b []domain.VisualThumb) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i].Seq != b[i].Seq || a[i].Marker != b[i].Marker || len(a[i].ThumbJPEG) != len(b[i].ThumbJPEG) {
				return false
			}
		}
		return true
	})

	ui.Show(func() bool {
		return len(snapSig.Get().Capsule.VisualThumbs) > 0
	}, func() {
		ui.Row().
			Label("visual-thumb-strip").
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Height(36),
				style.Gap(8),
				style.Padding(4, 13, 4, 13),
				style.BorderWidth(1, 0, 0, 0),
				style.BorderColor(colorDivider),
				style.NoShrink(true),
			).
			Children(func() {
				ui.For(thumbsMemo, func(th domain.VisualThumb) int { return th.Seq }, func(th domain.VisualThumb) {
					marker := th.Marker
					if marker == "" {
						marker = domain.VisualMarker(th.Seq)
					}
					short := markerBadgeDisplay(marker)
					bm := cache.getOrDecode(th.Seq, th.ThumbJPEG)

					ui.Box().
						Label(marker).
						Style(
							style.Width(48),
							style.Height(28),
							style.Radius(5),
							style.Background(colorThumbCardBg),
							style.BorderWidth(1),
							style.BorderColor(colorThumbCardBorder),
							style.Overflow(style.Clip),
							style.NoShrink(true),
						).
						Children(func() {
							if bm != nil {
								ui.Image(bm).Style(
									style.Position(style.Absolute),
									style.Top(0),
									style.Left(0),
									style.Width(48),
									style.Height(28),
								)
							} else {
								ui.Row().Style(
									style.Width(style.Fill),
									style.Height(style.Fill),
									style.Align(style.Center),
									style.Justify(style.Center),
								).Children(func() {
									drawIcon(iconImage, 12, colorMarkerBadgeFg)
								})
							}

							// Corner index pill (img_1).
							ui.Row().PassThrough(true).Style(
								style.Position(style.Absolute),
								style.Left(2),
								style.Bottom(2),
								style.Padding(0, 3),
								style.Radius(3),
								style.Background(colorThumbLabelBg),
							).Children(func() {
								ui.Text(short).Style(
									style.FontSize(8.5),
									style.FontWeight(style.Semibold),
									style.TextColor(style.RGBA(241, 245, 249, 1)),
									style.NoWrap(true),
								)
							})

							// Remove button (×).
							removeLabel := func() string {
								return tr.T(lang(), "screen.select.removeCapture", marker)
							}
							ui.ButtonBase().
								Label(removeLabel).
								OnClick(func() {
									if vc, ok := ctrl.(domain.VisualCaptureController); ok && vc != nil {
										vc.RemoveVisualCapture(th.Seq)
									}
								}).
								Style(
									style.Position(style.Absolute),
									style.Right(1),
									style.Top(1),
									style.Width(13),
									style.Height(13),
									style.Radius(6.5),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Background(colorThumbRemoveBg),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(style.RGBA(220, 38, 38, 0.92))),
								).
								Children(func() {
									ui.Text("×").Style(
										style.FontSize(9.5),
										style.FontWeight(style.Bold),
										style.TextColor(style.RGBA(255, 255, 255, 0.95)),
										style.NoWrap(true),
									)
								})
						})
				})
			})
	})
}
