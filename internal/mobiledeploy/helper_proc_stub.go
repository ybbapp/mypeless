//go:build !unix && !windows

package mobiledeploy

import "os/exec"

func setupHelperProcess(*exec.Cmd) {}

func terminateHelperProcess(cmd *exec.Cmd, force bool) { _ = cmd.Process.Kill() }
