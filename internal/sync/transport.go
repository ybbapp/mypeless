package sync

import (
	"context"
	"errors"
)

var ErrDownloading = errors.New("iCloud download pending")
var ErrInvalid = errors.New("invalid sync data")
var ErrUnavailable = errors.New("sync unavailable")

type Transport interface {
	RootPath() string
	List(context.Context) ([]string, error)
	Read(context.Context, string) ([]byte, error)
	Publish(context.Context, string, []byte) error
}
