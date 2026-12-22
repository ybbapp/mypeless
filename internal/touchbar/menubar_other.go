//go:build !darwin

package touchbar

import (
	"context"

	"github.com/ybbapp/mypeless/internal/domain"
)

// ProbeMenuBar is a no-op on non-macOS platforms and returns an empty slice.
func ProbeMenuBar(_ context.Context, _ int) []domain.TouchBarItem {
	return []domain.TouchBarItem{}
}
