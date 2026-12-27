package mobileapp

import "math"

// fullscreenDockMode selects how controls surround the Mac desktop viewport in
// fullscreen mode so the video stays unobscured across iPhone, iPad, Android,
// and unfolded foldable (Duo / Fold) devices in both orientations.
type fullscreenDockMode string

const (
	fullscreenDockCollapsed fullscreenDockMode = "collapsed"
	fullscreenDockDualWing  fullscreenDockMode = "dual-wing"
	fullscreenDockTopStage  fullscreenDockMode = "top-stage"
	fullscreenDockSideRail  fullscreenDockMode = "side-rail"
)

// fullscreenBottomStripMode selects whether leftover vertical letterbox slack
// under the center Mac stage hosts the 2-row OLED App Switcher + Touch Bar
// deck, a merged 1-row OLED bar, or stays hidden when the video fills vertically.
type fullscreenBottomStripMode string

const (
	fullscreenStripNone   fullscreenBottomStripMode = "none"
	fullscreenStripSingle fullscreenBottomStripMode = "single"
	fullscreenStripDual   fullscreenBottomStripMode = "dual"
)

type fullscreenLayoutInput struct {
	ViewportW        float32
	ViewportH        float32
	SafeTop          float32
	SafeBottom       float32
	SafeLeft         float32
	SafeRight        float32
	StreamW          int
	StreamH          int
	KeyboardOpen     bool
	BuiltinKeyboardH float32
	Collapsed        bool
	MirrorHand       bool
	FoldSplitY       float32 // optional horizontal hinge/crease Y in window dp (0 = auto)
}

type fullscreenLayout struct {
	Mode          fullscreenDockMode
	MirrorHand    bool
	FoldCrease    bool
	PadTop        float32 // effective outer top inset (safe area)
	PadRight      float32 // effective outer right inset (safe area / asymmetric bezel cushion)
	PadBottom     float32 // effective outer bottom inset (safe area / home indicator)
	PadLeft       float32 // effective outer left inset (safe area / asymmetric bezel cushion)
	TopBarHeight  float32
	StageHeight   float32 // explicit top-stage height (>0 in top-stage mode)
	LeftWingW     float32 // >0 in dual-wing or mirrored side-rail
	RightWingW    float32 // >0 in dual-wing or default side-rail
	WingCols      int     // 1 = compact single column, 2 = spacious two-column control grid
	BottomStrip   fullscreenBottomStripMode
	BottomDeckH          float32 // remaining height under top bar + stage + crease gap
	CreaseGap            float32 // safe clearance across horizontal fold crease
	ShowTrackpad         bool    // dedicated bottom trackpad surface in top-stage mode
	CompactChrome        bool    // compact spacing for short landscape phones (e.g. iPhone SE 375pt)
	TightWing            bool    // tighter 1-col wing button spacing when usable height < 350pt
	StageFlexible        bool    // elastic Grow(1)/Basis(0)/MinHeight(120) stage above NoShrink bottom deck
	PadLandscapeKeyboard bool    // iPad landscape single-row 48pt unified keyboard bar
}

const (
	defaultStreamAspect        float32 = 16.0 / 10.0
	fullscreenTopBarH          float32 = 40
	fullscreenCreaseGap        float32 = 12
	fullscreenMinTrackpadH     float32 = 72
	fullscreenNonIslandEdgePad float32 = 10
)

// fullscreenOuterInsets resolves the effective outer padding for the fullscreen
// viewport from raw window safe-area insets.
//   - All non-zero safe-area insets (Dynamic Island, notch, status bar, and
//     21pt/34pt Home Indicator) are strictly preserved without clamping.
//   - On landscape phones with an asymmetric cutout (e.g. iPhone 17 left-flip
//     Left=59, Right=0 or right-flip Left=0, Right=59), the non-island side gets
//     a compact 10pt edge cushion instead of either hugging the curved corner at
//     0pt or mirroring a wasteful 59pt black bar.
//   - On zero-side-inset phones (iPhone SE) and tablets (iPad), zero side insets
//     remain 0 for zero regression.
func fullscreenOuterInsets(winW, winH, safeTop, safeRight, safeBottom, safeLeft float32) (top, right, bottom, left float32) {
	top = max(float32(0), safeTop)
	right = max(float32(0), safeRight)
	bottom = max(float32(0), safeBottom)
	left = max(float32(0), safeLeft)
	if winW > winH && min(winW, winH) < 560 {
		if left > 0 && right < fullscreenNonIslandEdgePad {
			right = fullscreenNonIslandEdgePad
		} else if right > 0 && left < fullscreenNonIslandEdgePad {
			left = fullscreenNonIslandEdgePad
		}
	}
	return top, right, bottom, left
}

func resolveFullscreenLayout(in fullscreenLayoutInput) fullscreenLayout {
	winW := max(float32(1), in.ViewportW)
	winH := max(float32(1), in.ViewportH)
	padTop, padRight, padBottom, padLeft := fullscreenOuterInsets(winW, winH, in.SafeTop, in.SafeRight, in.SafeBottom, in.SafeLeft)
	vw := max(float32(1), winW-padLeft-padRight)
	vh := max(float32(1), winH-padTop-padBottom)

	if in.Collapsed && !in.KeyboardOpen {
		return fullscreenLayout{
			Mode:       fullscreenDockCollapsed,
			MirrorHand: in.MirrorHand,
			PadTop:     padTop,
			PadRight:   padRight,
			PadBottom:  padBottom,
			PadLeft:    padLeft,
		}
	}

	streamAspect := defaultStreamAspect
	if in.StreamW > 0 && in.StreamH > 0 {
		streamAspect = float32(in.StreamW) / float32(in.StreamH)
		streamAspect = min(float32(2.4), max(float32(1.0), streamAspect))
	}

	aspect := winW / winH
	shortEdge := min(winW, winH)

	// Near-square unfolded foldables (iPhone Duo / Galaxy Z Fold / Pixel Fold /
	// Oppo Find N) have 0.82 <= W/H <= 1.28 with a generous short edge >= 520dp,
	// or supply an explicit horizontal FoldSplitY crease coordinate.
	hasExplicitFold := in.FoldSplitY > 120 && in.FoldSplitY < winH-120
	isNearSquareFold := hasExplicitFold || (aspect >= 0.82 && aspect <= 1.28 && shortEdge >= 520)

	// 1. Keyboard open, portrait, or unfolded foldable -> top-docked Mac stage
	// with a full non-overlapping interactive deck underneath.
	if in.KeyboardOpen || winH >= winW || isNearSquareFold {
		out := fullscreenLayout{
			Mode:          fullscreenDockTopStage,
			MirrorHand:    in.MirrorHand,
			FoldCrease:    isNearSquareFold,
			PadTop:        padTop,
			PadRight:      padRight,
			PadBottom:     padBottom,
			PadLeft:       padLeft,
			TopBarHeight:  fullscreenTopBarH,
			CompactChrome: vh < 520,
		}
		availH := max(float32(80), vh-out.TopBarHeight)
		idealStageH := vw / streamAspect

		if in.KeyboardOpen {
			// Use an elastic stage (Grow(1), Basis(0), MinHeight(120)) above a
			// NoShrink(true) bottom deck so controls are never clipped regardless
			// of secure banners, multiline input, or built-in keyboard height.
			padLandscape := shortEdge >= 560 && winW > winH
			out.PadLandscapeKeyboard = padLandscape
			out.StageFlexible = true
			out.ShowTrackpad = false

			deckChrome := float32(182)
			if padLandscape {
				deckChrome = 56
			}
			totalBottom := deckChrome + max(float32(0), in.BuiltinKeyboardH)
			maxStage := max(min(float32(120), availH*0.36), availH-totalBottom)
			if isNearSquareFold {
				out.CreaseGap = fullscreenCreaseGap
				splitWindowY := winH * 0.50
				if hasExplicitFold {
					splitWindowY = in.FoldSplitY
				}
				splitContentY := splitWindowY - max(float32(0), in.SafeTop)
				creaseMaxStage := splitContentY - out.TopBarHeight - out.CreaseGap/2 - 4
				if creaseMaxStage >= 120 {
					maxStage = min(maxStage, creaseMaxStage)
				}
			}
			minStage := min(float32(120), maxStage)
			out.StageHeight = float32(math.Round(float64(min(maxStage, max(minStage, idealStageH)))))
			out.BottomDeckH = max(float32(0), availH-out.StageHeight-out.CreaseGap)
			return out
		}

		// Reserve comfortable space for the bottom action deck (and dedicated
		// trackpad whenever vertical slack permits).
		minDeck := float32(196)
		if vh < 560 {
			minDeck = 148
		}
		maxStage := max(min(float32(180), availH*0.42), availH-minDeck)

		if isNearSquareFold {
			out.CreaseGap = fullscreenCreaseGap
			splitWindowY := winH * 0.50
			if hasExplicitFold {
				splitWindowY = in.FoldSplitY
			}
			// Convert physical window hinge Y into content coordinates below SafeTop.
			splitContentY := splitWindowY - max(float32(0), in.SafeTop)
			creaseMaxStage := splitContentY - out.TopBarHeight - out.CreaseGap/2 - 4
			if creaseMaxStage >= 140 {
				maxStage = min(maxStage, creaseMaxStage)
			}
		}

		minStage := min(float32(170), maxStage)
		out.StageHeight = float32(math.Round(float64(min(maxStage, max(minStage, idealStageH)))))
		out.BottomDeckH = max(float32(0), availH-out.StageHeight-out.CreaseGap)
		// Remote actions + spacing take ~128pt; mount dedicated trackpad when
		// at least fullscreenMinTrackpadH remains cleanly above it.
		out.ShowTrackpad = out.BottomDeckH >= 128+fullscreenMinTrackpadH
		return out
	}

	resolveBottomStrip := func(stageW float32, alwaysAtLeastSingle bool) fullscreenBottomStripMode {
		if stageW <= 0 || streamAspect <= 0 {
			return fullscreenStripNone
		}
		videoH := stageW / streamAspect
		slack := vh - videoH
		switch {
		case slack >= 72:
			return fullscreenStripDual
		case slack >= 28 || alwaysAtLeastSingle:
			return fullscreenStripSingle
		default:
			return fullscreenStripNone
		}
	}

	// Landscape with W > H and not near-square:
	// Distinguish tablets (iPad / Android tablet landscape, shortEdge >= 560dp)
	// from wide phones (iPhone SE / iPhone 17 / Android phone landscape).
	if shortEdge >= 560 {
		// Tablets have generous horizontal canvas; use a spacious 2-column side
		// rail (~108-128dp) so high-frequency controls, arrows, modifiers,
		// clipboard, quality, and shortcuts sit directly under the thumb.
		railW := float32(math.Round(float64(min(float32(128), max(float32(108), vw*0.102)))))
		out := fullscreenLayout{
			Mode:        fullscreenDockSideRail,
			MirrorHand:  in.MirrorHand,
			PadTop:      padTop,
			PadRight:    padRight,
			PadBottom:   padBottom,
			PadLeft:     padLeft,
			WingCols:    2,
			BottomStrip: resolveBottomStrip(vw-railW, true),
		}
		if in.MirrorHand {
			out.LeftWingW = railW
		} else {
			out.RightWingW = railW
		}
		return out
	}

	// Wide phone landscape -> centered Mac stage + symmetric left/right thumb wings.
	// On tall 20:9 / 21:9 phones (e.g. iPhone 17, OnePlus 7 Pro, Meizu 21 Pro),
	// reclaim the abundant side slack for a 2-column control grid instead of
	// leaving dead side margins with only 5-6 sparse buttons.
	fitW := vh * streamAspect
	halfSlack := max(float32(0), (vw-fitW)/2)
	maxTwoColWing := vw * 0.185
	if halfSlack >= 94 || (vw >= 720 && maxTwoColWing >= 104) {
		wingW := float32(math.Round(float64(min(max(float32(104), maxTwoColWing), min(float32(136), max(float32(104), halfSlack))))))
		return fullscreenLayout{
			Mode:          fullscreenDockDualWing,
			MirrorHand:    in.MirrorHand,
			PadTop:        padTop,
			PadRight:      padRight,
			PadBottom:     padBottom,
			PadLeft:       padLeft,
			LeftWingW:     wingW,
			RightWingW:    wingW,
			WingCols:      2,
			BottomStrip:   resolveBottomStrip(vw-2*wingW, vh >= 310),
			CompactChrome: vh < 430,
			TightWing:     vh < 350,
		}
	}

	targetWing := min(float32(84), max(float32(60), halfSlack))
	maxWing := max(float32(54), (vw-vw*0.58)/2)
	wingW := float32(math.Round(float64(min(targetWing, maxWing))))

	return fullscreenLayout{
		Mode:          fullscreenDockDualWing,
		MirrorHand:    in.MirrorHand,
		PadTop:        padTop,
		PadRight:      padRight,
		PadBottom:     padBottom,
		PadLeft:       padLeft,
		LeftWingW:     wingW,
		RightWingW:    wingW,
		WingCols:      1,
		BottomStrip:   resolveBottomStrip(vw-2*wingW, false),
		CompactChrome: vh < 430,
		TightWing:     vh < 350,
	}
}
