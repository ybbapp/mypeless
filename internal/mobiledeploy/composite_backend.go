package mobiledeploy

import "context"

type compositeBackend struct {
	pro, headless, adb Backend
	state              func() Snapshot
	usbMux             func(context.Context) bool
}

func (b compositeBackend) Discover(ctx context.Context, c Channel) ([]Device, error) {
	var pro, headless, android []Device
	proErr, headlessErr, androidErr := ErrUnsupported, ErrUnsupported, ErrUnsupported
	if b.pro != nil {
		pro, proErr = b.pro.Discover(ctx, c)
	}
	var state Snapshot
	if b.state != nil {
		state = b.state()
	}
	muxAvailable := b.usbMux == nil || b.usbMux(ctx)
	if b.headless != nil && muxAvailable && (proErr != nil || state.Headless.Account != nil || state.Headless.Helper.State == "ready") {
		headless, headlessErr = b.headless.Discover(ctx, c)
	}
	if b.adb != nil {
		android, androidErr = b.adb.Discover(ctx, c)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bound := map[string]string{}
	for _, d := range state.Devices {
		if d.Platform == IOS && d.Binding != nil {
			bound[d.ID] = d.Binding.EffectiveMode()
		}
	}
	combined := make([]Device, 0, len(pro)+len(headless)+len(android))
	positions := map[string]int{}
	for _, d := range pro {
		if _, ok := positions[d.key()]; ok {
			continue
		}
		positions[d.key()] = len(combined)
		if bound[d.ID] == IOSModeHeadless {
			d.Online = false
		}
		combined = append(combined, d)
	}
	for _, d := range headless {
		if index, ok := positions[d.key()]; ok {
			entry := &combined[index]
			entry.Candidates = append(entry.Candidates, d.Candidates...)
			if bound[d.ID] == IOSModeHeadless {
				entry.Online, entry.ErrorKey = d.Online, d.ErrorKey
			}
		} else {
			positions[d.key()] = len(combined)
			if b.pro != nil && bound[d.ID] == IOSModeXcode {
				d.Online = false
			}
			combined = append(combined, d)
		}
	}
	combined = append(combined, android...)
	if len(combined) != 0 || proErr == nil || headlessErr == nil || androidErr == nil || b.headless != nil && state.Headless.Account == nil {
		return combined, nil
	}
	if b.headless != nil && !muxAvailable {
		return nil, ErrUSBMuxUnavailable
	}
	if headlessErr != ErrUnsupported {
		return nil, headlessErr
	}
	return nil, ErrUnsupported
}

func (b compositeBackend) Deploy(ctx context.Context, j Job) (Receipt, error) {
	var backend Backend
	switch j.Device.Platform {
	case Android:
		backend = b.adb
	case IOS:
		if j.Device.Binding == nil {
			return Receipt{}, ErrIdentity
		}
		if j.Device.Binding.EffectiveMode() == IOSModeHeadless {
			backend = b.headless
		} else {
			backend = b.pro
		}
	}
	if backend == nil {
		return Receipt{}, ErrUnsupported
	}
	return backend.Deploy(ctx, j)
}
