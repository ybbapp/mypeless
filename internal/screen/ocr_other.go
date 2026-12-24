//go:build !darwin

package screen

import (
	"context"
	"errors"
	"image"
)

func RecognizeTextFromImage(context.Context, image.Image, int) (string, error) {
	return "", errors.ErrUnsupported
}

func RecognizeScreenContext(context.Context, string, int) (string, error) {
	return "", errors.ErrUnsupported
}
