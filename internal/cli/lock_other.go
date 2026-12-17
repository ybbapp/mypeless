//go:build !darwin && !linux && !freebsd

package cli

import "os"

// Other platforms have separate application entry points. Never expose an
// unprotected socket on a platform without a private runtime directory.
func runtimeDir() string               { return "" }
func checkDir() error                  { return os.ErrNotExist }
func acquire(string) (*os.File, error) { return nil, os.ErrPermission }
