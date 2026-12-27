//go:build !darwin

package screen

import (
	"context"
	"errors"

	"github.com/ybbapp/mypeless/internal/domain"
)

type unsupported struct{}

func (unsupported) SupportsCodec(domain.ScreenCodec) bool { return false }

func NewStreamer() domain.ScreenStreamer    { return unsupported{} }
func (unsupported) HasPermission() bool     { return false }
func (unsupported) RequestPermission() bool { return false }
func (unsupported) Start(context.Context, domain.ScreenCodec, func(domain.ScreenSample), func(domain.ScreenStreamStatus)) error {
	return errors.ErrUnsupported
}
func (unsupported) Stop() error                          { return errors.ErrUnsupported }
func (unsupported) Status() domain.ScreenStreamStatus    { return domain.ScreenStreamStatus{} }
func (unsupported) RequestKeyframe()                     {}
func (unsupported) UpdateStats(domain.ScreenClientStats) {}
func (unsupported) ApplyBWE(int)                         {}
func (unsupported) SetClientVideoCaps(bool, int)         {}
func (unsupported) SetClientCaps(domain.ScreenClientStats) {}
