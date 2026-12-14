package native

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	winUnicodeText = 13
	winFileDrop    = 15
)

func withClipboard(run func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("STATIC")
	owner, _, err := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, ^uintptr(2), 0, 0, 0)
	if owner == 0 {
		return err
	}
	defer user32.NewProc("DestroyWindow").Call(owner)
	open := user32.NewProc("OpenClipboard")
	for attempt := 0; ; attempt++ {
		ok, _, err := open.Call(owner)
		if ok != 0 {
			break
		}
		if attempt >= 10 {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer user32.NewProc("CloseClipboard").Call()
	return run()
}

func (*winDesktop) clipboardChange() int {
	sequence, _, _ := user32.NewProc("GetClipboardSequenceNumber").Call()
	return int(sequence)
}

func readWinText() ([]byte, error) {
	available, _, _ := user32.NewProc("IsClipboardFormatAvailable").Call(winUnicodeText)
	if available == 0 {
		return nil, nil
	}
	handle, _, err := user32.NewProc("GetClipboardData").Call(winUnicodeText)
	if handle == 0 {
		return nil, err
	}
	size, _, _ := kernel32.NewProc("GlobalSize").Call(handle)
	if size < 2 || size > 64<<20 {
		return nil, errors.New("invalid clipboard text size")
	}
	address, _, err := kernel32.NewProc("GlobalLock").Call(handle)
	if address == 0 {
		return nil, err
	}
	defer kernel32.NewProc("GlobalUnlock").Call(handle)
	data := make([]byte, size)
	kernel32.NewProc("RtlMoveMemory").Call(uintptr(unsafe.Pointer(&data[0])), address, size)
	return data, nil
}

func (*winDesktop) clipboardRead() (string, error) {
	var data []byte
	err := withClipboard(func() error { var err error; data, err = readWinText(); return err })
	if err != nil {
		return "", err
	}
	units := make([]uint16, 0, len(data)/2)
	for len(data) >= 2 {
		unit := binary.LittleEndian.Uint16(data)
		if unit == 0 {
			break
		}
		units = append(units, unit)
		data = data[2:]
	}
	return string(utf16.Decode(units)), nil
}

func (desk *winDesktop) clipboardSnapshot() (clipboardSnapshot, error) {
	var snapshot clipboardSnapshot
	err := withClipboard(func() error {
		data, err := readWinText()
		if err != nil {
			return err
		}
		if data != nil {
			snapshot.items = [][]clipboardFlavor{{{kind: "CF_UNICODETEXT", data: data}}}
		}
		snapshot.change = desk.clipboardChange()
		return nil
	})
	return snapshot, err
}

func (desk *winDesktop) replaceClipboard(format uintptr, data []byte, expected *int) (*int, error) {
	var change *int
	err := withClipboard(func() error {
		if expected != nil && *expected != desk.clipboardChange() {
			return errClipboardChanged
		}
		var handle uintptr
		if len(data) > 0 {
			memory, _, err := kernel32.NewProc("GlobalAlloc").Call(0x42, uintptr(len(data)))
			if memory == 0 {
				return err
			}
			handle = memory
			defer func() {
				if handle != 0 {
					kernel32.NewProc("GlobalFree").Call(handle)
				}
			}()
			address, _, err := kernel32.NewProc("GlobalLock").Call(handle)
			if address == 0 {
				return err
			}
			kernel32.NewProc("RtlMoveMemory").Call(address, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
			kernel32.NewProc("GlobalUnlock").Call(handle)
		}
		ok, _, err := user32.NewProc("EmptyClipboard").Call()
		if ok == 0 {
			return err
		}
		defer func() { sequence := desk.clipboardChange(); change = &sequence }()
		if handle != 0 {
			ok, _, err = user32.NewProc("SetClipboardData").Call(format, handle)
			if ok == 0 {
				return err
			}
			handle = 0
		}
		return nil
	})
	return change, err
}

func (desk *winDesktop) clipboardWrite(text string, expected *int, _ bool) (*int, error) {
	if strings.ContainsRune(text, 0) {
		return nil, domain.ErrInvalidConfig
	}
	return desk.replaceClipboard(winUnicodeText, winTextBytes(text), expected)
}

func (desk *winDesktop) clipboardRestore(snapshot clipboardSnapshot, expected int) error {
	var data []byte
	if len(snapshot.items) > 0 {
		data = snapshot.items[0][0].data
	}
	_, err := desk.replaceClipboard(winUnicodeText, data, &expected)
	if errors.Is(err, errClipboardChanged) {
		return nil
	}
	return err
}

func (host *bridge) PasteFile(ctx context.Context, path, _ string) (err error) {
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return domain.ErrInvalidConfig
	}
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return domain.ErrInvalidConfig
	}
	host.inject.Lock()
	defer host.inject.Unlock()
	backend, err := host.backend(ctx)
	if err != nil {
		return err
	}
	desk, ok := backend.(*winDesktop)
	if !ok {
		return errors.ErrUnsupported
	}
	snapshot, err := desk.clipboardSnapshot()
	if err != nil {
		return err
	}
	if previous := host.restore; previous != nil && previous.change == snapshot.change {
		snapshot.items = previous.snapshot.items
	}
	change, err := desk.replaceClipboard(winFileDrop, winDropFiles(path), &snapshot.change)
	if change == nil {
		return err
	}
	if host.restore != nil {
		host.restore.timer.Stop()
		host.restore = nil
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, desk.clipboardRestore(snapshot, *change))
		} else {
			host.scheduleClipboardRestoreAfter(desk, snapshot, *change, 600*time.Millisecond)
		}
	}()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if desk.clipboardChange() != *change {
		return errClipboardChanged
	}
	return desk.paste(0)
}
