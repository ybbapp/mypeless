package screen

import "errors"

var ErrCaptureUnavailable = errors.New("screen capture unavailable")

func CaptureRect(rect Rect) ([]byte, int, int, error)         { return nil, 0, 0, ErrCaptureUnavailable }
func CaptureAroundCursor(size Rect) ([]byte, int, int, error) { return CaptureRect(size) }
