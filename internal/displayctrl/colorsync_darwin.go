//go:build darwin && !ios

package displayctrl

import (
	"github.com/ebitengine/purego"
	"net/url"
	"os"
	"slices"
)

var (
	displayClass  = constant(cs, "kColorSyncDisplayDeviceClass")
	factoryKey    = constant(cs, "kColorSyncFactoryProfiles")
	customKey     = constant(cs, "kColorSyncCustomProfiles")
	defaultKey    = constant(cs, "kColorSyncDeviceDefaultProfileID")
	factoryURL    = constant(cs, "kColorSyncDeviceProfileURL")
	deviceName    = constant(cs, "kColorSyncDeviceDescription")
	profileURL    = constant(cs, "kColorSyncProfileURL")
	waitKey       = constant(cs, "kColorSyncWaitForCacheReply")
	deviceInfo    = bind[func(uintptr, uintptr) uintptr](cs, "ColorSyncDeviceCopyDeviceInfo")
	effective     = bind[func(uint32) uintptr](cs, "ColorSyncProfileCreateWithDisplayID")
	location      = bind[func(uintptr, uintptr) uintptr](cs, "ColorSyncProfileGetURL")
	urlString     = bind[func(uintptr) uintptr](cf, "CFURLGetString")
	createURL     = bind[func(uintptr, uintptr, uintptr) uintptr](cf, "CFURLCreateWithString")
	setCustom     = bind[func(uintptr, uintptr, uintptr) bool](cs, "ColorSyncDeviceSetCustomProfiles")
	iterate       = bind[func(uintptr, *uint32, uintptr, uintptr, *uintptr)](cs, "ColorSyncIterateInstalledProfilesWithOptions")
	createProfile = bind[func(uintptr, uintptr) uintptr](cs, "ColorSyncProfileCreateWithURL")
	verify        = bind[func(uintptr, uintptr, uintptr) bool](cs, "ColorSyncProfileVerify")
	collect       = purego.NewCallback(func(info, token uintptr) bool {
		if f, ok := callbacks.Load(token); ok {
			f.(func(uintptr))(get(info, profileURL))
		}
		return true
	})
)

func urlOf(v uintptr) string {
	if v == 0 || v == nullCF {
		return ""
	}
	raw := str(urlString(v))
	u, _, e := canonical(raw)
	if e != nil {
		return raw
	}
	return u
}

func installed() []string {
	if iterate == nil || verify == nil || createProfile == nil {
		return nil
	}
	opts := dict(waitKey, trueCF)
	defer release(opts)
	var urls []string
	token := register(func(v uintptr) {
		raw := urlOf(v)
		u, e := url.Parse(raw)
		if e != nil || u.Scheme != "file" {
			return
		}
		data, e := os.ReadFile(u.Path)
		if e != nil || len(data) < 128 || string(data[12:20]) != "mntrRGB " {
			return
		}
		p := createProfile(v, 0)
		if p != 0 {
			defer release(p)
			if verify(p, 0, 0) {
				urls = append(urls, raw)
			}
		}
	})
	defer callbacks.Delete(token)
	var seed uint32
	var failure uintptr
	iterate(collect, &seed, token, opts, &failure)
	release(failure)
	slices.Sort(urls)
	return slices.Compact(urls)
}

func readProfiles(d *Display, urls []string) {
	if displayClass == 0 || deviceInfo == nil || effective == nil || location == nil {
		return
	}
	uid := createUUID(d.ID)
	if uid == 0 {
		return
	}
	defer release(uid)
	info := deviceInfo(displayClass, uid)
	defer release(info)
	d.Name = str(get(info, deviceName))
	factory := get(info, factoryKey)
	slot := get(factory, defaultKey)
	d.Slot = str(slot)
	d.FactoryURL = urlOf(get(get(factory, slot), factoryURL))
	p := effective(d.ID)
	if p != 0 {
		defer release(p)
		d.ProfileURL = urlOf(location(p, 0))
	}
	d.Profiles = slices.Clone(urls)
	for _, u := range []string{d.FactoryURL, d.ProfileURL} {
		if u != "" && !slices.Contains(d.Profiles, u) {
			d.Profiles = append(d.Profiles, u)
		}
	}
}

func (n *native) profile(d Display, raw string) error {
	if displayClass == 0 || setCustom == nil || deviceInfo == nil || uuid(d.ID) != d.UUID {
		return ErrUnsupported
	}
	uid := createUUID(d.ID)
	if uid == 0 {
		return ErrDisplay
	}
	defer release(uid)
	info := deviceInfo(displayClass, uid)
	defer release(info)
	slot := get(get(info, factoryKey), defaultKey)
	if slot == 0 || str(slot) != d.Slot {
		return ErrDisplay
	}
	old := get(get(info, customKey), slot)
	if old == 0 {
		old = nullCF
	}
	v := nullCF
	want := d.FactoryURL
	if raw != "" {
		s := makeString(0, raw, utf8)
		defer release(s)
		v = createURL(0, s, 0)
		defer release(v)
		want = raw
	}
	write := func(value uintptr) bool {
		mapping := dict(slot, value)
		defer release(mapping)
		return mapping != 0 && setCustom(displayClass, uid, mapping)
	}
	if !write(v) {
		return ErrVerify
	}
	var after Display
	after.ID = d.ID
	readProfiles(&after, nil)
	if after.Slot != d.Slot || after.ProfileURL != want {
		write(old)
		return ErrVerify
	}
	return nil
}
