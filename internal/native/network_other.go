//go:build !darwin

package native

import (
	"context"
	"errors"

	"github.com/ybbapp/mypeless/internal/domain"
)

func WarmLocalNetwork(context.Context) error { return errors.ErrUnsupported }

func ProbeLocalNetwork(context.Context) (domain.PermissionState, error) {
	return domain.PermissionUnavailable, errors.ErrUnsupported
}
