//go:build !darwin || ios

package native

import (
	"context"
	"errors"
)

// CurrentAppName returns fallback on non-macOS platforms.
func CurrentAppName(fallback string) string {
	return fallback
}

// ShowPermissionDragGuide is only implemented on macOS.
func ShowPermissionDragGuide(context.Context, PermissionDragGuideOptions) (bool, error) {
	return false, errors.ErrUnsupported
}
