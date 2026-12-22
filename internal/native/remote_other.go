//go:build !darwin && !windows

package native

import (
	"context"
	"errors"

	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.RemoteDesktop = (*bridge)(nil)
var _ domain.RemoteModifierController = (*bridge)(nil)

func (*bridge) MoveMouse(context.Context, float64, float64) error   { return errors.ErrUnsupported }
func (*bridge) ScrollWheel(context.Context, float64, float64) error { return errors.ErrUnsupported }
func (*bridge) MouseClick(context.Context, domain.RemoteMouseButton, int) error {
	return errors.ErrUnsupported
}
func (*bridge) MouseDown(context.Context, domain.RemoteMouseButton) error {
	return errors.ErrUnsupported
}
func (*bridge) MouseUp(context.Context, domain.RemoteMouseButton) error { return errors.ErrUnsupported }
func (*bridge) ReleaseMouseButtons(context.Context) error               { return errors.ErrUnsupported }
func (*bridge) SetRemoteModifiers(context.Context, []domain.RemoteModifier) ([]domain.RemoteModifier, error) {
	return nil, errors.ErrUnsupported
}
func (*bridge) ReleaseRemoteModifiers(context.Context) error { return errors.ErrUnsupported }
func (*bridge) PressKey(context.Context, string, []domain.RemoteModifier) error {
	return errors.ErrUnsupported
}
func (*bridge) TypeRemoteText(context.Context, string) error { return errors.ErrUnsupported }
func (*bridge) PasteFile(context.Context, string, string) error {
	return errors.ErrUnsupported
}
func (*bridge) SendMediaKey(context.Context, domain.RemoteMediaAction) error {
	return errors.ErrUnsupported
}
func (*bridge) ListRunningApps(context.Context) ([]domain.RemoteAppInfo, error) {
	return nil, errors.ErrUnsupported
}
func (*bridge) ActivateApp(context.Context, int, string) error { return errors.ErrUnsupported }
func (*bridge) ActivateProcess(context.Context, int) error       { return errors.ErrUnsupported }
