package native

import (
	"context"
	"errors"
	"syscall"
	"unsafe"

	"github.com/ybbapp/mypeless/internal/domain"
)

func openWinSettings(page string) error {
	uri, err := syscall.UTF16PtrFromString("ms-settings:" + page)
	if err != nil {
		return err
	}
	result, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW").Call(0, 0, uintptr(unsafe.Pointer(uri)), 0, 0, 1)
	if result <= 32 {
		return errors.New("Windows settings unavailable")
	}
	return nil
}

func OpenSoundSettings() error     { return openWinSettings("sound") }
func OpenBluetoothSettings() error { return openWinSettings("bluetooth") }
func (*winDesktop) openSettings(permission domain.Permission) error {
	if permission == domain.PermissionMicrophone {
		return openWinSettings("privacy-microphone")
	}
	return openWinSettings("privacy")
}

func (*winDesktop) permission(permission domain.Permission) domain.PermissionState {
	switch permission {
	case domain.PermissionAccessibility, domain.PermissionInputMonitoring, domain.PermissionScreenRecording:
		return domain.PermissionGranted
	default:
		return domain.PermissionUnavailable
	}
}

func (desk *winDesktop) requestPermission(ctx context.Context, permission domain.Permission) (domain.PermissionState, error) {
	return desk.permission(permission), ctx.Err()
}
