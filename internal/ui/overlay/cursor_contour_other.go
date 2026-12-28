//go:build !darwin

package overlay

func captureSystemCursorMask() (cursorAlphaMask, bool) {
	return cursorAlphaMask{}, false
}

func captureSystemCursorSprite(lookup func(sig uint64) (*cursorGlowSprite, bool)) (*cursorGlowSprite, cursorAlphaMask, uint64, bool) {
	_ = lookup
	return nil, cursorAlphaMask{}, 0, false
}

func captureNamedSystemCursorMask(selector string) (cursorAlphaMask, bool) {
	_ = selector
	return cursorAlphaMask{}, false
}

func prepareVisualSelectWindow(handle uintptr) {
	_ = handle
}
