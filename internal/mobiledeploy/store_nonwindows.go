//go:build !windows

package mobiledeploy

import "os"

func replaceDeployFile(oldPath, path string) error { return os.Rename(oldPath, path) }

func restrictDeployDirectory(string) error { return nil }
