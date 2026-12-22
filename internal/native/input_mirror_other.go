//go:build !darwin

package native

import (
	"context"
	"errors"

	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.RemoteInputMirrorController = (*bridge)(nil)

func (*bridge) ReadFocusedInput(context.Context) (domain.InputMirrorSnapshot, error) {
	return domain.InputMirrorSnapshot{}, errors.ErrUnsupported
}

func (*bridge) WriteFocusedInput(context.Context, domain.InputMirrorEdit) (domain.InputMirrorSnapshot, error) {
	return domain.InputMirrorSnapshot{}, errors.ErrUnsupported
}
