//go:build darwin && !ios

package displayctrl

import "math"

var (
	canChange     = bind[func(uint32) bool](ds, "DisplayServicesCanChangeBrightness")
	getBrightness = bind[func(uint32, *float32) int32](ds, "DisplayServicesGetBrightness")
	setBrightness = bind[func(uint32, float32) int32](ds, "DisplayServicesSetBrightness")
	capacity      = bind[func(uint32) uint32](cg, "CGDisplayGammaTableCapacity")
	readTable     = bind[func(uint32, uint32, *float32, *float32, *float32, *uint32) int32](cg, "CGGetDisplayTransferByTable")
	writeTable    = bind[func(uint32, uint32, *float32, *float32, *float32) int32](cg, "CGSetDisplayTransferByTable")
)

func appleBrightness(id uint32) (float32, bool) {
	v := float32(-1)
	if canChange == nil || getBrightness == nil || setBrightness == nil || !canChange(id) {
		return v, false
	}
	code := getBrightness(id, &v)
	return v, validBrightness(code, v)
}

func (n *native) readBrightness(d *Display, probeDDC bool) {
	var av uintptr
	if !d.Builtin {
		av, d.Physical = channel(d.ID)
		defer release(av)
	}
	if !d.Active || d.Asleep {
		return
	}
	if v, ok := appleBrightness(d.ID); ok {
		d.BrightnessSource = "DisplayServices"
		d.Brightness = v
		return
	}
	if av != 0 && probeDDC {
		if v, limit, e := query(av); e == nil {
			d.Brightness = float32(v) / float32(limit)
			d.BrightnessSource = "DDC/CI"
			return
		}
	}
	if n.tables[d.UUID] != nil {
		d.BrightnessSource = "gamma"
		d.Brightness = 0.05
	}
}

func (n *native) brightness(d Display, value float32) error {
	if uuid(d.ID) != d.UUID {
		return ErrDisplay
	}
	switch d.BrightnessSource {
	case "DisplayServices":
		if _, ok := appleBrightness(d.ID); !ok || setBrightness(d.ID, value) != 0 {
			return ErrVerify
		}
		if v, ok := appleBrightness(d.ID); !ok || math.Abs(float64(v-value)) > 0.02 {
			return ErrVerify
		}
		return nil
	case "DDC/CI":
		av, _ := channel(d.ID)
		if av == 0 {
			return ErrUnsupported
		}
		defer release(av)
		_, limit, e := query(av)
		if e != nil {
			return e
		}
		if uuid(d.ID) != d.UUID {
			return ErrDisplay
		}
		target := uint16(math.Round(float64(value) * float64(limit)))
		if e = send(av, request(&target)); e != nil {
			return e
		}
		v, _, e := query(av)
		if e != nil || v != target {
			return ErrVerify
		}
		return nil
	}
	return ErrUnsupported
}

type table [3][]float32

func (n *native) gamma(d Display, scale float32) error {
	if capacity == nil || readTable == nil || writeTable == nil || uuid(d.ID) != d.UUID {
		return ErrUnsupported
	}
	base := n.tables[d.UUID]
	if base == nil {
		if scale == 1 {
			return nil
		}
		size := capacity(d.ID)
		if size == 0 {
			return ErrUnsupported
		}
		base = &table{}
		for i := range base {
			base[i] = make([]float32, size)
		}
		var count uint32
		if readTable(d.ID, size, &base[0][0], &base[1][0], &base[2][0], &count) != 0 || count == 0 || count > size {
			return ErrVerify
		}
		for i := range base {
			base[i] = base[i][:count]
		}
		n.tables[d.UUID] = base
	}
	var scaled table
	for i, row := range base {
		scaled[i] = make([]float32, len(row))
		for j, v := range row {
			scaled[i][j] = v * scale
		}
	}
	if writeTable(d.ID, uint32(len(scaled[0])), &scaled[0][0], &scaled[1][0], &scaled[2][0]) != 0 {
		return ErrVerify
	}
	if scale == 1 {
		delete(n.tables, d.UUID)
	}
	return nil
}
