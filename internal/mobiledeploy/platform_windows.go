package mobiledeploy

import (
	"context"
	"net"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const windowsMuxEndpoint = "127.0.0.1:27015"

func probeUSBMuxWindows(ctx context.Context) USBMuxStatus {
	dialer := net.Dialer{Timeout: 300 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", windowsMuxEndpoint)
	if err == nil {
		_ = conn.Close()
	}
	return USBMuxStatus{Checked: true, Available: err == nil, Endpoint: windowsMuxEndpoint}
}

func platform(path string, h *headlessBackend) (Backend, func(), error) {
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, err
	}
	if err = windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped)); err != nil {
		file.Close()
		return nil, nil, ErrBusy
	}
	backend := compositeBackend{adb: windowsADB{}}
	if h != nil {
		if h.s.opts.Secrets != nil {
			backend.headless, backend.state = h, h.s.Snapshot
		}
		backend.usbMux = func(ctx context.Context) bool {
			return h.s.probeUSBMux(ctx, probeUSBMuxWindows)
		}
	}
	return backend, func() { file.Close() }, nil
}

func replaceDeployFile(oldPath, path string) error {
	oldName, err := windows.UTF16PtrFromString(oldPath)
	if err != nil {
		return err
	}
	newName, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(oldName, newName, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func restrictDeployDirectory(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
