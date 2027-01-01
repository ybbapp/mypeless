package displayctrl

import "errors"

var (
	ErrUnsupported       = errors.New("display control unavailable")
	ErrLastActiveDisplay = errors.New("last active physical display: use SetDimToZero to keep the desktop")
	ErrDisplay           = errors.New("missing or ambiguous display")
	ErrModeSwitch        = errors.New("invalid or expired mode switch")
	ErrVerify            = errors.New("display change could not be verified")
	ErrInvalid           = errors.New("invalid display setting")
	ErrClosed            = errors.New("display service closed or not started")
)
