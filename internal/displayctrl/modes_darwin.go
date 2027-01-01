//go:build darwin && !ios

package displayctrl

import "slices"

type dimension func(uintptr) uintptr

var (
	allModes    = bind[func(uint32, uintptr) uintptr](cg, "CGDisplayCopyAllDisplayModes")
	duplicates  = constant(cg, "kCGDisplayShowDuplicateLowResolutionModes")
	currentMode = bind[func(uint32) uintptr](cg, "CGDisplayCopyDisplayMode")
	countModes  = bind[func(uintptr) int64](cf, "CFArrayGetCount")
	at          = bind[func(uintptr, int64) uintptr](cf, "CFArrayGetValueAtIndex")
	usable      = bind[func(uintptr) bool](cg, "CGDisplayModeIsUsableForDesktopGUI")
	width       = bind[dimension](cg, "CGDisplayModeGetWidth")
	height      = bind[dimension](cg, "CGDisplayModeGetHeight")
	pixelWidth  = bind[dimension](cg, "CGDisplayModeGetPixelWidth")
	pixelHeight = bind[dimension](cg, "CGDisplayModeGetPixelHeight")
	modeID      = bind[func(uintptr) int32](cg, "CGDisplayModeGetIODisplayModeID")
	flags       = bind[func(uintptr) uint32](cg, "CGDisplayModeGetIOFlags")
	hz          = bind[func(uintptr) float64](cg, "CGDisplayModeGetRefreshRate")
	setMode     = bind[func(uint32, uintptr, uintptr) int32](cg, "CGDisplaySetDisplayMode")
)

func describe(ref uintptr) Mode {
	w, p := int(width(ref)), int(pixelWidth(ref))
	return Mode{modeID(ref), w, int(height(ref)), p, int(pixelHeight(ref)), p > w, float64(p) / float64(max(w, 1)), hz(ref), flags(ref)}
}

func eachMode(id uint32, visit func(uintptr, Mode) bool) {
	opts := dict(duplicates, trueCF)
	defer release(opts)
	arr := allModes(id, opts)
	if arr == 0 {
		return
	}
	defer release(arr)
	for i := range countModes(arr) {
		ref := at(arr, i)
		if usable(ref) && visit(ref, describe(ref)) {
			return
		}
	}
}

func readModes(d *Display) {
	ref := currentMode(d.ID)
	if ref == 0 {
		return
	}
	defer release(ref)
	d.Mode = describe(ref)
	eachMode(d.ID, func(_ uintptr, m Mode) bool { d.Modes = append(d.Modes, m); return false })
	if !slices.Contains(d.Modes, d.Mode) {
		d.Modes = append(d.Modes, d.Mode)
	}
}

func (n *native) mode(d Display, want Mode) error {
	err := ErrVerify
	eachMode(d.ID, func(ref uintptr, m Mode) bool {
		if m != want {
			return false
		}
		if uuid(d.ID) == d.UUID && setMode(d.ID, ref, 0) == 0 {
			err = nil
		}
		return true
	})
	return err
}

func (n *native) prepare(d Display) (*modeTrial, error) {
	original := currentMode(d.ID)
	if original == 0 {
		return nil, ErrUnsupported
	}
	if describe(original) != d.Mode || uuid(d.ID) != d.UUID {
		release(original)
		return nil, ErrDisplay
	}
	return &modeTrial{
		restore: func() {
			if uuid(d.ID) == d.UUID {
				setMode(d.ID, original, 0)
			}
		},
		release: func() { release(original) },
	}, nil
}
