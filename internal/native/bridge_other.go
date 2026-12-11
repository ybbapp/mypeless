//go:build !darwin

package native

import "errors"

func newDesktop() (desktop, error) {
	return nil, errors.ErrUnsupported
}
