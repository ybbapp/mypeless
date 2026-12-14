package sync

import (
	"context"

	"github.com/ybbapp/mypeless/internal/domain"
)

var ErrDownloading = domain.ErrSyncDownloading
var ErrInvalid = domain.ErrSyncInvalidData
var ErrUnavailable = domain.ErrSyncUnavailable
var ErrPassphrase = domain.ErrSyncPassphrase

type Transport interface {
	RootPath() string
	List(context.Context) ([]string, error)
	Read(context.Context, string) ([]byte, error)
	Publish(context.Context, string, []byte) error
}
