//go:build !darwin && !windows

package phonemic

import "context"

func registerBonjour(string, int) func() { return func() {} }

func browseBonjour(context.Context, func(bonjourBrowseEvent)) {}
