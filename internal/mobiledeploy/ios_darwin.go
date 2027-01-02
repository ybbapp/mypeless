//go:build darwin && !ios

package mobiledeploy

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

type iosInstallOps struct {
	installed func(context.Context, Job, string) (string, int, error)
	scan      func(context.Context) ([]profile, error)
	refresh   func(context.Context, Job, string) error
	resign    func(context.Context, string, Artifact, Channel, plan) (string, error)
	devices   func(context.Context) ([]Device, error)
	verify    func(context.Context, Job, Artifact, string, string) error
}

func installIOS(ctx context.Context, j Job, a Artifact) (Receipt, error) {
	return (iosInstallOps{installedIOS, scanProfiles, refresh, resign, iosDevices, installAndVerifyIOS}).install(ctx, j, a)
}

func (ops iosInstallOps) install(ctx context.Context, j Job, a Artifact) (Receipt, error) {
	var empty Receipt
	d := j.Device
	phone := d
	watch := j.Companion
	if d.Role == "watch" {
		if j.Companion == nil || !paired(*j.Companion, d) {
			return empty, ErrDenied
		}
		phone = *j.Companion
		watch = &d
	}
	if phone.Binding == nil || !phone.Binding.valid(j.Channel) {
		return empty, ErrIdentity
	}
	b := *phone.Binding
	id := b.BaseBundleID
	if d.Role == "watch" {
		id += suffix["watch"]
	}
	version, build, e := ops.installed(ctx, j, id)
	if e != nil {
		return empty, e
	}
	if (build > 0 && olderVersion(a.Version, version)) || build > a.Build || build == a.Build && version != a.Version {
		return empty, ErrArtifact
	}
	old := d.Installed
	same := build == a.Build
	if same && (old.EffectiveExpiry.IsZero() || old.AppID != id || old.Build != build || old.Version != version) && !j.Manual {
		return empty, ErrIdentity
	}
	renew := renewalDue(j)
	if same && !renew && !old.EffectiveExpiry.IsZero() {
		return empty, nil
	}
	ps, e := ops.scan(ctx)
	if e != nil {
		return empty, e
	}
	p, matchErr := match(ps, b, phone, j.Channel, a.Components, j.Now())
	var refreshErr error
	if d.Role != "watch" && (matchErr != nil || renew && !extends(p, old)) {
		for _, name := range []string{"host", "keyboard"} {
			if profile, ok := p.parts[name]; ok && profile.Expires.After(old.ProfileExpiry) && profile.Expires.After(j.Now().Add(48*time.Hour)) {
				continue
			}
			refreshErr = ops.refresh(ctx, j, name)
			if refreshErr != nil {
				break
			}
			ps, e = ops.scan(ctx)
			if e != nil {
				return empty, e
			}
			p, matchErr = match(ps, b, phone, j.Channel, a.Components, j.Now())
			if matchErr == nil && extends(p, old) {
				break
			}
		}
	}
	if matchErr == nil && renew && d.Role != "watch" && !extends(p, old) {
		// A stale optional extension must not prevent a later host/keyboard renewal.
		kept := slices.DeleteFunc(slices.Clone(a.Components), func(name string) bool {
			return name != "host" && name != "keyboard" && !p.parts[name].Expires.After(old.ProfileExpiry)
		})
		if minimal, err := match(ps, b, phone, j.Channel, kept, j.Now()); err == nil && extends(minimal, old) {
			p = minimal
			refreshErr = nil
		}
	}
	if matchErr != nil {
		if refreshErr != nil {
			return empty, refreshErr
		}
		return empty, matchErr
	}
	if old.Storage != "" && p.Binding.Storage != old.Storage {
		return empty, ErrIdentity
	}
	if watch != nil && slices.Contains(a.Components, "watch") {
		p.addWatch(ps, phone, *watch, j.Now())
	}
	if d.Role == "watch" {
		part, ok := p.parts["watch"]
		if !ok {
			return empty, ErrIdentity
		}
		p.ProfileExpiry = part.Expires
		p.EarliestExpiry = earlier(part.Expires, part.CertExpiry)
	}
	if renew && !extends(p, old) {
		if refreshErr == nil {
			refreshErr = ErrExpiry
		}
		if same {
			return empty, refreshErr
		}
	}
	dir, e := os.MkdirTemp("", "sign-")
	if e != nil {
		return empty, e
	}
	defer os.RemoveAll(dir)
	root, e := ops.resign(ctx, dir, a, j.Channel, p)
	if e != nil {
		return empty, e
	}
	devices, e := ops.devices(ctx)
	if e != nil || !slices.ContainsFunc(devices, func(v Device) bool { return v.ID == d.ID && v.Transport == d.Transport && v.Online }) {
		return empty, ErrOffline
	}
	if _, ok := p.parts["watch"]; ok {
		if !slices.ContainsFunc(devices, func(v Device) bool {
			return v.ID == watch.ID && v.Transport == watch.Transport && v.Online && v.PairedPhoneID == watch.PairedPhoneID && paired(phone, *watch)
		}) {
			return empty, ErrOffline
		}
	}
	if d.Role == "watch" {
		root = filepath.Join(root, paths["watch"])
	}
	if j.Authorize(true) != nil || !p.EarliestExpiry.After(j.Now()) {
		return empty, ErrDenied
	}
	if e = ops.verify(ctx, j, a, root, id); e != nil {
		return empty, e
	}
	r := Receipt{ProfileUUIDs: p.UUIDs, Storage: p.Binding.Storage, AppID: id, Version: a.Version, Build: a.Build, SHA256: a.SHA256, VerifiedAt: j.Now(), ProfileExpiry: p.ProfileExpiry, EffectiveExpiry: p.EarliestExpiry, Components: map[string]time.Time{}}
	for name, part := range p.parts {
		r.Components[name] = part.Expires
	}
	return r, refreshErr
}

func installAndVerifyIOS(ctx context.Context, j Job, a Artifact, root, id string) error {
	var installData struct {
		Result struct {
			InstalledApplications []struct {
				BundleID               string
				BundleVersion, Version *string
			}
		}
	}
	if e := deviceJSON(ctx, &installData, "device", "install", "app", "--device", j.Device.Transport, root); e != nil {
		return e
	}
	version, build, e := installedIOS(ctx, j, id)
	if e != nil {
		return ErrCommand
	}
	if version == a.Version && build == a.Build {
		return nil
	}
	if version == "" && build == 0 {
		for _, app := range installData.Result.InstalledApplications {
			if app.BundleID != id || app.Version != nil && *app.Version != a.Version {
				continue
			}
			if app.BundleVersion != nil {
				confirmed, err := strconv.Atoi(*app.BundleVersion)
				if err != nil || confirmed != a.Build {
					continue
				}
			}
			return nil
		}
	}
	return ErrCommand
}
