//go:build darwin && !ios

package mobiledeploy

import (
	"context"
	"os"
	"syscall"
	"time"

	"github.com/ybbapp/mypeless/internal/native"
)

type macBackend struct{}
type darwinADB struct{}

func platform(path string, h *headlessBackend) (Backend, func(), error) {
	f, e := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, nil, e
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, nil, ErrBusy
	}
	backend := compositeBackend{pro: macBackend{}, adb: darwinADB{}}
	if h != nil && h.s.opts.Secrets != nil {
		backend.headless, backend.state = h, h.s.Snapshot
		if h.s.opts.USBMuxProbe != nil {
			backend.usbMux = func(ctx context.Context) bool { return h.s.probeUSBMux(ctx, nil) }
		}
	}
	return backend, func() { f.Close() }, nil
}

func (macBackend) Discover(ctx context.Context, c Channel) ([]Device, error) {
	devices, iosErr := iosDevices(ctx)
	if len(devices) > 0 {
		now := time.Now()
		active, historical, certs := scanDiscoveryProfiles(ctx, now)
		for i, d := range devices {
			if d.Role != "watch" {
				devices[i].Candidates = discoverCandidates(active, historical, certs, d, c, now)
			}
		}
	}
	return devices, iosErr
}

func (macBackend) Deploy(ctx context.Context, j Job) (Receipt, error) {
	if !j.Device.Managed || !j.Device.Online || !validDevice(j.Device.Platform, j.Device.ID) || j.Authorize(true) != nil {
		return Receipt{}, ErrDenied
	}
	a, e := j.Source.Fetch(ctx, j.Device.Platform, j.Channel, j.Device.Installed)
	if e != nil {
		return Receipt{}, e
	}
	if j.SessionState == nil {
		j.SessionState = native.SessionState
	}
	return installIOS(ctx, j, a)
}

func (darwinADB) Discover(ctx context.Context, c Channel) ([]Device, error) {
	return adbList(ctx, findADB(ctx))
}

func (darwinADB) Deploy(ctx context.Context, j Job) (Receipt, error) {
	a, err := fetchAndroid(ctx, j)
	if err != nil {
		return Receipt{}, err
	}
	return installAndroid(ctx, j, a)
}
