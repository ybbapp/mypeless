//go:build !darwin

package screen

import "image"

func HasScreenCapturePermission() bool { return false }

func CursorLocation() (Point, bool) { return Point{}, false }

func DisplayBoundsAt(Point) Rect { return Rect{} }

func VirtualScreenBounds() Rect { return Rect{} }

func CaptureRectImage(Rect) (*image.RGBA, error) { return nil, ErrCaptureUnavailable }

func CaptureRect(Rect) ([]byte, int, int, error) { return nil, 0, 0, ErrCaptureUnavailable }

func CaptureAroundCursor(Rect) ([]byte, int, int, error) { return nil, 0, 0, ErrCaptureUnavailable }
