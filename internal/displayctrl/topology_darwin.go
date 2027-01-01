//go:build darwin && !ios

package displayctrl

import (
	"github.com/ebitengine/purego"
	"slices"
)

type listFunc func(uint32, *uint32, *uint32) int32
type flagFunc func(uint32) uint32
type enableFunc func(uintptr, uint32, bool) int32

var (
	online     = bind[listFunc](cg, "CGGetOnlineDisplayList")
	active     = bind[listFunc](cg, "CGGetActiveDisplayList")
	builtin    = bind[flagFunc](cg, "CGDisplayIsBuiltin")
	mirrored   = bind[flagFunc](cg, "CGDisplayIsInMirrorSet")
	asleep     = bind[flagFunc](cg, "CGDisplayIsAsleep")
	mainID     = bind[func() uint32](cg, "CGMainDisplayID")
	createUUID = func() func(uint32) uintptr {
		f := bind[func(uint32) uintptr](cs, "CGDisplayCreateUUIDFromDisplayID")
		if f == nil {
			f = bind[func(uint32) uintptr](framework("", "ApplicationServices"), "CGDisplayCreateUUIDFromDisplayID")
		}
		return f
	}()
	begin     = bind[func(*uintptr) int32](cg, "CGBeginDisplayConfiguration")
	configure = func() enableFunc {
		f := bind[enableFunc](cg, "CGSConfigureDisplayEnabled")
		if f == nil {
			f = bind[enableFunc](framework("Private", "SkyLight"), "SLSConfigureDisplayEnabled")
		}
		return f
	}()
	complete       = bind[func(uintptr, uint32) int32](cg, "CGCompleteDisplayConfiguration")
	cancel         = bind[func(uintptr) int32](cg, "CGCancelDisplayConfiguration")
	addCallback    = bind[func(uintptr, uintptr) int32](cg, "CGDisplayRegisterReconfigurationCallback")
	removeCallback = bind[func(uintptr, uintptr) int32](cg, "CGDisplayRemoveReconfigurationCallback")
	change         = purego.NewCallback(func(_ uint32, flags uint32, id uintptr) {
		if f, ok := callbacks.Load(id); ok && flags&1 == 0 {
			f.(func())()
		}
	})
)

func (n *native) subscribe(notify func()) (func(), error) {
	if addCallback == nil || removeCallback == nil {
		return nil, ErrUnsupported
	}
	id := register(notify)
	if addCallback(change, id) != 0 {
		callbacks.Delete(id)
		return nil, ErrUnsupported
	}
	return func() { callbacks.Delete(id); removeCallback(change, id) }, nil
}

func ids(f listFunc) ([]uint32, error) {
	for range 3 {
		var count, got uint32
		if f(0, nil, &count) != 0 {
			continue
		}
		out := make([]uint32, count+1)
		if f(count+1, &out[0], &got) == 0 && got == count {
			return out[:got], nil
		}
	}
	return nil, ErrVerify
}

func uuid(id uint32) string {
	ref := createUUID(id)
	if ref == 0 {
		return ""
	}
	defer release(ref)
	v := uuidString(0, ref)
	defer release(v)
	return str(v)
}

func (n *native) list(probeDDC bool) ([]Display, error) {
	available, e := ids(online)
	if e != nil {
		return nil, e
	}
	live, e := ids(active)
	if e != nil {
		return nil, e
	}
	profiles := installed()
	var out []Display
	for _, id := range available {
		d := Display{
			ID: id, UUID: uuid(id), Online: true, Active: slices.Contains(live, id),
			Main: id == mainID(), Builtin: builtin(id) != 0,
			Mirrored: mirrored(id) != 0, Asleep: asleep(id) != 0,
		}
		if d.UUID == "" {
			return nil, ErrDisplay
		}
		d.Physical = d.Builtin
		readProfiles(&d, profiles)
		readModes(&d)
		n.readBrightness(&d, probeDDC)
		out = append(out, d)
	}
	// Inventory (including DDC replies) can span a hotplug. Discard stale IDs.
	final, e := ids(active)
	if e != nil || !slices.Equal(final, live) {
		return nil, ErrVerify
	}
	for _, d := range out {
		if uuid(d.ID) != d.UUID {
			return nil, ErrDisplay
		}
	}
	return out, nil
}

func (n *native) enable(d Display, on bool) error {
	if configure == nil || begin == nil || complete == nil || cancel == nil {
		return ErrUnsupported
	}
	if current := uuid(d.ID); current != d.UUID && (!on || current != "") {
		return ErrDisplay
	}
	var cfg uintptr
	if begin(&cfg) != 0 {
		return ErrVerify
	}
	if configure(cfg, d.ID, on) != 0 {
		cancel(cfg)
		return ErrVerify
	}
	if complete(cfg, 1) != 0 {
		return ErrVerify
	}
	return nil
}
