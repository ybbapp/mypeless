//go:build !darwin

package native

import (
	"context"
	"errors"
)

func WarmLocalNetwork(context.Context) error { return errors.ErrUnsupported }
