//go:build !darwin

package audio

import (
	"context"
	"time"
)

func scanContinuityDevices(ctx context.Context) (ContinuityScanReport, error) {
	if err := ctx.Err(); err != nil {
		return ContinuityScanReport{}, err
	}
	return ContinuityScanReport{ScannedAt: time.Now()}, nil
}
