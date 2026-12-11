//go:build !darwin

package hotkey

import (
	"context"
	"errors"
)

func openEventTap(context.Context, func(keyEvent) bool, func()) (eventTap, error) {
	return nil, errors.ErrUnsupported
}
