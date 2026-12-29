package overlay

import (
	"math"
	"slices"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestMarkerBadgeDisplayMapping(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"[img_1]", "[Image #1]"},
		{"[img_2]", "[Image #2]"},
		{"[img_12]", "[Image #12]"},
		{"\u00A0[img_3]\u00A0", "[Image #3]"},
		{"  [img_4]  ", "[Image #4]"},
		{"[Image #5]", "[Image #5]"},
		{"", "[Image]"},
		{"[img]", "[Image]"},
	}
	for _, tc := range cases {
		if got := markerBadgeDisplay(tc.raw); got != tc.want {
			t.Errorf("markerBadgeDisplay(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestInlineMultipleImagePlaceholdersAndSquareThumbs(t *testing.T) {
	baseCtrl := newFakeController(domain.AppSnapshot{
		Settings: domain.Settings{Language: domain.LanguageChinese},
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			VisualCount: 2,
			VisualThumbs: []domain.VisualThumb{
				{Seq: 1, Marker: "[img_1]", Width: 640, Height: 360},
				{Seq: 2, Marker: "[img_2]", Width: 300, Height: 600},
			},
			Canvas: &domain.SubtitleCanvas{
				SessionID:  "s-multi",
				Epoch:      1,
				DocVersion: 1,
				Segments: []domain.SubtitleSegment{
					{ID: "s1", State: domain.SegmentDraft, DisplayText: "想法：", Spans: []domain.CanvasSpan{{Text: "想法：", Kind: "text"}}},
					{ID: "s2", Kind: "visual_marker", State: domain.SegmentCommitted, DisplayText: "[img_1]", Spans: []domain.CanvasSpan{{Text: "[img_1]", Kind: "visual_marker"}}},
					{ID: "s3", State: domain.SegmentDraft, DisplayText: " 和 ", Spans: []domain.CanvasSpan{{Text: " 和 ", Kind: "text"}}},
					{ID: "s4", Kind: "visual_marker", State: domain.SegmentCommitted, DisplayText: "[img_2]", Spans: []domain.CanvasSpan{{Text: "[img_2]", Kind: "visual_marker"}}},
					{ID: "s5", State: domain.SegmentListening, DisplayText: " 现在这个样子的", Spans: []domain.CanvasSpan{{Text: " 现在这个样子的", Kind: "raw"}}},
				},
			},
		},
	})
	ctrl := &fakeVisualController{fakeController: baseCtrl}

	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight+capsuleThumbStripHeight)

	for _, want := range []string{"[Image #1]", "[Image #2]"} {
		if !tester.HasText(want) {
			t.Fatalf("expected inline cyan placeholder %q, got texts=%v", want, tester.Texts())
		}
	}
	for _, unwanted := range []string{"img_1", "img_2"} {
		if slices.Contains(tester.Texts(), unwanted) {
			t.Fatalf("unexpected corner pill/old badge text %q in texts=%v", unwanted, tester.Texts())
		}
	}

	// Thumbnail cards must be square and keep accessible labels without corner index overlays.
	for _, label := range []string{"[img_1]", "[img_2]"} {
		rect, ok := tester.Find(label)
		if !ok {
			t.Fatalf("expected thumbnail accessible label %q to exist, got texts=%v", label, tester.Texts())
		}
		if rect.W != rect.H {
			t.Fatalf("expected square thumbnail for %q, got width=%v height=%v", label, rect.W, rect.H)
		}
		if rect.W != capsuleThumbSize {
			t.Fatalf("expected thumbnail size %v for %q, got %v", capsuleThumbSize, label, rect.W)
		}
	}

	// Plain inline text mixing via renderInlineMarkerSegments.
	inlineTester := ui.NewTester(func() {
		ui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center)).Children(func() {
			renderInlineMarkerSegments("对比 [img_1] 和 [img_2] 细节", 13.5, style.Hex("#FFFFFF"))
		})
	}, 420, 40)
	for _, want := range []string{"对比\u00A0", "[Image #1]", "\u00A0和\u00A0", "[Image #2]", "\u00A0细节"} {
		if !inlineTester.HasText(want) {
			t.Fatalf("renderInlineMarkerSegments missing %q, got texts=%v", want, inlineTester.Texts())
		}
	}
}

func relativeLuminance(c style.Color) float64 {
	lin := func(v uint8) float64 {
		u := float64(v) / 255.0
		if u <= 0.03928 {
			return u / 12.92
		}
		return math.Pow((u+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

func contrastRatio(a, b style.Color) float64 {
	l1 := relativeLuminance(a)
	l2 := relativeLuminance(b)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func TestMarkerPlaceholderColorContrast(t *testing.T) {
	lightFg, darkFg, ok := colorMarkerBadgeFg.Pair()
	if !ok {
		t.Fatalf("expected colorMarkerBadgeFg to be a LightDark color pair")
	}

	lightRatio := contrastRatio(lightFg, style.Hex("#FFFFFF"))
	if lightRatio < 4.5 {
		t.Fatalf("light mode cyan placeholder contrast %.2f < 4.5 (fg=%+v)", lightRatio, lightFg)
	}
	darkRatio := contrastRatio(darkFg, style.Hex("#18181B"))
	if darkRatio < 4.5 {
		t.Fatalf("dark mode ice-cyan placeholder contrast %.2f < 4.5 (fg=%+v)", darkRatio, darkFg)
	}
}
