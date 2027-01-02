package mobiledeploy

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func setupHelperProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}

func terminateHelperProcess(cmd *exec.Cmd, force bool) { _ = cmd.Process.Kill() }
