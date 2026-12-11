//go:build !darwin

package audio

import (
	"context"
	"errors"

	"github.com/ybbapp/mypeless/internal/domain"
)

func openMicrophone(context.Context, string, func([]float32)) (capture, error) {
	return nil, errors.ErrUnsupported
}

func listDevices(ctx context.Context) ([]domain.AudioDevice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errors.ErrUnsupported
}
