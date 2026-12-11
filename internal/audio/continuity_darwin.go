//go:build darwin

package audio

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const nsUTF8StringEncoding = 4

type continuityFrameworks struct {
	avLoaded   bool
	wifiLoaded bool
}

var loadContinuityFrameworks = sync.OnceValue(func() continuityFrameworks {
	const root = "/System/Library/Frameworks/"
	var f continuityFrameworks
	if _, err := purego.Dlopen(root+"AVFoundation.framework/AVFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL); err == nil {
		f.avLoaded = true
	}
	if _, err := purego.Dlopen(root+"CoreWLAN.framework/CoreWLAN", purego.RTLD_LAZY|purego.RTLD_LOCAL); err == nil {
		f.wifiLoaded = true
	}
	return f
})

func sel(name string) objc.SEL { return objc.RegisterName(name) }

func withAutoreleasePool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(sel("new"))
	defer pool.Send(sel("drain"))
	fn()
}

func makeNSString(s string) objc.ID {
	v := objc.ID(objc.GetClass("NSString")).Send(sel("alloc")).
		Send(sel("initWithBytes:length:encoding:"), unsafe.StringData(s), uintptr(len(s)), uintptr(nsUTF8StringEncoding))
	runtime.KeepAlive(s)
	return v.Send(sel("autorelease"))
}

func readNSString(v objc.ID) string {
	if v == 0 {
		return ""
	}
	data := objc.Send[*byte](v, sel("UTF8String"))
	if data == nil {
		return ""
	}
	n := objc.Send[int](v, sel("lengthOfBytesUsingEncoding:"), uintptr(nsUTF8StringEncoding))
	if n <= 0 {
		return ""
	}
	return string(unsafe.Slice(data, n))
}

func makeNSArray(items ...objc.ID) objc.ID {
	arr := objc.ID(objc.GetClass("NSMutableArray")).Send(sel("arrayWithCapacity:"), uintptr(len(items)))
	for _, it := range items {
		if it != 0 {
			arr.Send(sel("addObject:"), it)
		}
	}
	return arr
}

func scanContinuityDevices(ctx context.Context) (ContinuityScanReport, error) {
	if err := ctx.Err(); err != nil {
		return ContinuityScanReport{}, err
	}
	fw := loadContinuityFrameworks()

	var (
		btOn    *bool
		wifiOn  *bool
		avAudio []ContinuityDevice
		avVideo []ContinuityDevice
		btDevs  []ContinuityDevice
	)

	withAutoreleasePool(func() {
		if fw.avLoaded {
			avAudio = probeAVContinuityAudio()
			avVideo = probeAVContinuityVideo()
		}
		if fw.wifiLoaded {
			wifiOn = probeWiFiPower()
		}
	})

	btOn, btDevs = probeBluetoothContinuity(ctx)
	coreAudioDevs, _ := listDevices(ctx)
	usbDevs := probeUSBAppleDevices(ctx)

	return mergeContinuityReport(time.Now(), btOn, wifiOn, coreAudioDevs, avAudio, avVideo, usbDevs, btDevs), nil
}

func probeAVContinuityAudio() []ContinuityDevice {
	cls := objc.GetClass("AVCaptureDeviceDiscoverySession")
	if cls == 0 {
		return nil
	}
	types := makeNSArray(
		makeNSString("AVCaptureDeviceTypeMicrophone"),
		makeNSString("AVCaptureDeviceTypeExternal"),
		makeNSString("AVCaptureDeviceTypeContinuityCamera"),
	)
	session := objc.ID(cls).Send(
		sel("discoverySessionWithDeviceTypes:mediaType:position:"),
		types,
		makeNSString("soun"),
		uintptr(0), // AVCaptureDevicePositionUnspecified
	)
	if session == 0 {
		return nil
	}
	devices := session.Send(sel("devices"))
	if devices == 0 {
		return nil
	}
	count := objc.Send[uintptr](devices, sel("count"))
	var out []ContinuityDevice
	for i := uintptr(0); i < count; i++ {
		dev := devices.Send(sel("objectAtIndex:"), i)
		if dev == 0 {
			continue
		}
		uid := readNSString(dev.Send(sel("uniqueID")))
		name := readNSString(dev.Send(sel("localizedName")))
		model := readNSString(dev.Send(sel("modelID")))
		connected := objc.Send[bool](dev, sel("isConnected"))
		suspended := objc.Send[bool](dev, sel("isSuspended"))

		lowerModel := strings.ToLower(model)
		lowerName := strings.ToLower(name)
		if strings.Contains(lowerModel, "iphone") || strings.Contains(lowerModel, "ipad") ||
			strings.Contains(lowerModel, "continuity") || strings.Contains(lowerName, "iphone") ||
			strings.Contains(lowerName, "continuity") {
			out = append(out, ContinuityDevice{
				ID:        uid,
				Name:      name,
				Model:     model,
				Status:    ContinuityReady,
				Transport: "continuity",
				Connected: connected,
				Suspended: suspended,
			})
		}
	}
	return out
}

func probeAVContinuityVideo() []ContinuityDevice {
	cls := objc.GetClass("AVCaptureDeviceDiscoverySession")
	if cls == 0 {
		return nil
	}
	types := makeNSArray(makeNSString("AVCaptureDeviceTypeContinuityCamera"))
	session := objc.ID(cls).Send(
		sel("discoverySessionWithDeviceTypes:mediaType:position:"),
		types,
		makeNSString("vide"),
		uintptr(0),
	)
	if session == 0 {
		return nil
	}
	devices := session.Send(sel("devices"))
	if devices == 0 {
		return nil
	}
	count := objc.Send[uintptr](devices, sel("count"))
	var out []ContinuityDevice
	for i := uintptr(0); i < count; i++ {
		dev := devices.Send(sel("objectAtIndex:"), i)
		if dev == 0 {
			continue
		}
		uid := readNSString(dev.Send(sel("uniqueID")))
		name := readNSString(dev.Send(sel("localizedName")))
		model := readNSString(dev.Send(sel("modelID")))
		connected := objc.Send[bool](dev, sel("isConnected"))
		suspended := objc.Send[bool](dev, sel("isSuspended"))
		out = append(out, ContinuityDevice{
			ID:        uid,
			Name:      name,
			Model:     model,
			Status:    ContinuityCameraOnly,
			Transport: "continuity",
			Connected: connected,
			Suspended: suspended,
		})
	}
	return out
}

// probeBluetoothContinuity reads Bluetooth controller state and known Apple
// mobile devices via system_profiler instead of IOBluetooth.framework so GUI
// .app bundles never trigger Bluetooth TCC crashes or permission popups.
func probeBluetoothContinuity(ctx context.Context) (*bool, []ContinuityDevice) {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, "/usr/sbin/system_profiler", "SPBluetoothDataType", "-json").Output()
	if err != nil {
		return nil, nil
	}
	return parseSystemProfilerBluetooth(out)
}

func probeWiFiPower() *bool {
	cls := objc.GetClass("CWWiFiClient")
	if cls == 0 {
		return nil
	}
	client := objc.ID(cls).Send(sel("sharedWiFiClient"))
	if client == 0 {
		return nil
	}
	iface := client.Send(sel("interface"))
	if iface == 0 {
		return nil
	}
	on := objc.Send[bool](iface, sel("powerOn"))
	return &on
}

func probeUSBAppleDevices(ctx context.Context) []ContinuityDevice {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, "/usr/sbin/ioreg", "-p", "IOUSB", "-l", "-w", "0").Output()
	if err != nil {
		return nil
	}
	return parseIORegUSBAppleDevices(string(out))
}
