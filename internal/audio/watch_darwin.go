//go:build darwin

package audio

import (
	"context"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
)

type watchAPI struct {
	addListener    func(uint32, *propertyAddress, uintptr, uintptr) int32
	removeListener func(uint32, *propertyAddress, uintptr, uintptr) int32
}

var getWatchAPI = sync.OnceValues(func() (*watchAPI, error) {
	ca, err := purego.Dlopen("/System/Library/Frameworks/CoreAudio.framework/CoreAudio", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	w := &watchAPI{}
	purego.RegisterLibFunc(&w.addListener, ca, "AudioObjectAddPropertyListener")
	purego.RegisterLibFunc(&w.removeListener, ca, "AudioObjectRemovePropertyListener")
	return w, nil
})

var (
	deviceWatchers   sync.Map
	deviceWatcherIDs atomic.Uintptr
	deviceWatchCB    = sync.OnceValue(func() uintptr { return purego.NewCallback(onAudioHardwareChanged) })
)

func onAudioHardwareChanged(_ uint32, _ uint32, _ unsafe.Pointer, clientData uintptr) int32 {
	if v, ok := deviceWatchers.Load(clientData); ok {
		ch := v.(chan struct{})
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return 0
}

// WatchDevices returns a channel that receives a signal whenever macOS audio
// input devices are added, removed, or the default input changes (such as when
// an iPhone Continuity microphone connects or disconnects). The channel closes
// when ctx is cancelled.
func WatchDevices(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{}, 1)
	api, err := getWatchAPI()
	if err != nil {
		go func() {
			<-ctx.Done()
			close(ch)
		}()
		return ch
	}

	id := deviceWatcherIDs.Add(1)
	deviceWatchers.Store(id, ch)

	devAddr := propertyAddress{selector: deviceList, scope: scopeGlobal}
	defAddr := propertyAddress{selector: defaultInput, scope: scopeGlobal}
	cb := deviceWatchCB()
	_ = api.addListener(systemObject, &devAddr, cb, id)
	_ = api.addListener(systemObject, &defAddr, cb, id)

	go func() {
		<-ctx.Done()
		_ = api.removeListener(systemObject, &devAddr, cb, id)
		_ = api.removeListener(systemObject, &defAddr, cb, id)
		deviceWatchers.Delete(id)
		close(ch)
	}()

	return ch
}
