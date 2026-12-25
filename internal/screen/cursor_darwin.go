//go:build darwin

package screen

import (
	"sync"

	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

var cursorShapeCache struct {
	once   sync.Once
	shapes []struct {
		cursor objc.ID
		shape  domain.ScreenCursorShape
	}
}

func initCursorShapes() {
	cursorShapeCache.once.Do(func() {
		defer autoreleasePool()()
		_, _ = framework("AppKit")
		nsCursor := class("NSCursor")
		if nsCursor == 0 {
			return
		}
		entries := []struct {
			sel   string
			shape domain.ScreenCursorShape
		}{
			{"arrowCursor", domain.ScreenCursorArrow},
			{"IBeamCursor", domain.ScreenCursorIBeam},
			{"pointingHandCursor", domain.ScreenCursorPointer},
			{"crosshairCursor", domain.ScreenCursorCrosshair},
			{"openHandCursor", domain.ScreenCursorOpenHand},
			{"closedHandCursor", domain.ScreenCursorClosedHand},
		}
		for _, e := range entries {
			if c := send[objc.ID](nsCursor, e.sel); c != 0 {
				cursorShapeCache.shapes = append(cursorShapeCache.shapes, struct {
					cursor objc.ID
					shape  domain.ScreenCursorShape
				}{cursor: send[objc.ID](c, "retain"), shape: e.shape})
			}
		}
	})
}

// currentCursorShape inspects NSCursor.currentSystemCursor and maps known
// system cursors to compact protocol shape tokens, falling back to arrow.
func currentCursorShape() domain.ScreenCursorShape {
	defer autoreleasePool()()
	initCursorShapes()
	nsCursor := class("NSCursor")
	if nsCursor == 0 {
		return domain.ScreenCursorArrow
	}
	cur := send[objc.ID](nsCursor, "currentSystemCursor")
	if cur == 0 {
		return domain.ScreenCursorArrow
	}
	for _, entry := range cursorShapeCache.shapes {
		if cur == entry.cursor {
			return entry.shape
		}
	}
	// Compare image references when system wraps cursor instances.
	curImg := send[objc.ID](cur, "image")
	if curImg != 0 {
		for _, entry := range cursorShapeCache.shapes {
			if send[objc.ID](entry.cursor, "image") == curImg {
				return entry.shape
			}
		}
	}
	return domain.ScreenCursorArrow
}
