//go:build !darwin

package sync

import "os"

func publishExclusive(dir *os.Root, tmp, name string) error { return dir.Link(tmp, name) }
