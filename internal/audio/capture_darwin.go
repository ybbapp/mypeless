package audio

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	systemObject = 1
	scopeGlobal  = 0x676c6f62 // 'glob'
	scopeInput   = 0x696e7074 // 'inpt'
	deviceList   = 0x64657623 // 'dev#'
	defaultInput = 0x64496e20 // 'dIn '
	deviceName   = 0x6c6e616d // 'lnam'
	deviceUID    = 0x75696420 // 'uid '
	streamConfig = 0x736c6179 // 'slay'
	transportSel = 0x7472616e // 'tran'

	transportContinuityWired    = 0x63637764 // 'ccwd'
	transportContinuityWireless = 0x6363776c // 'ccwl'
	transportContinuityCapture  = 0x63636170 // 'ccap'
	transportContinuityLegacy   = 0x636f6e74 // 'cont'
	transportVirtual            = 0x76697274 // 'virt'
	transportAggregate          = 0x67727570 // 'grup'

	auScopeGlobal = 0
	auScopeInput  = 1
	auScopeOutput = 2
	outputBus     = 0
	inputBus      = 1

	auStreamFormat = 8
	auMaxFrames    = 14
	auDevice       = 2000
	auEnableIO     = 2003
	auInputHandler = 2005
)

type propertyAddress struct {
	selector, scope, element uint32
}

type componentDescription struct {
	kind, subtype, manufacturer, flags, flagsMask uint32
}

type streamDescription struct {
	rate                                              float64
	id, flags, bytesPerPacket, framesPerPacket        uint32
	bytesPerFrame, channels, bitsPerChannel, reserved uint32
}

type audioBuffer struct {
	channels uint32
	size     uint32
	data     unsafe.Pointer
}

type audioBufferList struct {
	count  uint32
	buffer audioBuffer
}

type renderCallback struct {
	function, refcon uintptr
}

type coreAudio struct {
	propertySize func(uint32, *propertyAddress, uint32, unsafe.Pointer, *uint32) int32
	property     func(uint32, *propertyAddress, uint32, unsafe.Pointer, *uint32, unsafe.Pointer) int32
	find         func(uintptr, *componentDescription) uintptr
	create       func(uintptr, *uintptr) int32
	dispose      func(uintptr) int32
	get          func(uintptr, uint32, uint32, uint32, unsafe.Pointer, *uint32) int32
	set          func(uintptr, uint32, uint32, uint32, unsafe.Pointer, uint32) int32
	initialize   func(uintptr) int32
	uninitialize func(uintptr) int32
	start        func(uintptr) int32
	stop         func(uintptr) int32
	render       func(uintptr, *uint32, unsafe.Pointer, uint32, uint32, *audioBufferList) int32
	release      func(uintptr)
	stringLength func(uintptr) int
	stringSize   func(int, uint32) int
	stringCopy   func(uintptr, *byte, int, uint32) bool
}

var getCoreAudio = sync.OnceValues(func() (*coreAudio, error) {
	const root = "/System/Library/Frameworks/"
	ca, err := purego.Dlopen(root+"CoreAudio.framework/CoreAudio", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	au, err := purego.Dlopen(root+"AudioToolbox.framework/AudioToolbox", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	cf, err := purego.Dlopen(root+"CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	a := &coreAudio{}
	purego.RegisterLibFunc(&a.propertySize, ca, "AudioObjectGetPropertyDataSize")
	purego.RegisterLibFunc(&a.property, ca, "AudioObjectGetPropertyData")
	purego.RegisterLibFunc(&a.find, au, "AudioComponentFindNext")
	purego.RegisterLibFunc(&a.create, au, "AudioComponentInstanceNew")
	purego.RegisterLibFunc(&a.dispose, au, "AudioComponentInstanceDispose")
	purego.RegisterLibFunc(&a.get, au, "AudioUnitGetProperty")
	purego.RegisterLibFunc(&a.set, au, "AudioUnitSetProperty")
	purego.RegisterLibFunc(&a.initialize, au, "AudioUnitInitialize")
	purego.RegisterLibFunc(&a.uninitialize, au, "AudioUnitUninitialize")
	purego.RegisterLibFunc(&a.start, au, "AudioOutputUnitStart")
	purego.RegisterLibFunc(&a.stop, au, "AudioOutputUnitStop")
	purego.RegisterLibFunc(&a.render, au, "AudioUnitRender")
	purego.RegisterLibFunc(&a.release, cf, "CFRelease")
	purego.RegisterLibFunc(&a.stringLength, cf, "CFStringGetLength")
	purego.RegisterLibFunc(&a.stringSize, cf, "CFStringGetMaximumSizeForEncoding")
	purego.RegisterLibFunc(&a.stringCopy, cf, "CFStringGetCString")
	return a, nil
})

func audioStatus(operation string, status int32) error {
	if status == 0 {
		return nil
	}
	return fmt.Errorf("Core Audio %s: OSStatus %d", operation, status)
}

func objectProperty[T any](a *coreAudio, object, selector uint32) (T, int32) {
	var value T
	size := uint32(unsafe.Sizeof(value))
	status := a.property(object, &propertyAddress{selector: selector, scope: scopeGlobal},
		0, nil, &size, unsafe.Pointer(&value))
	return value, status
}

func (a *coreAudio) stringProperty(device, selector uint32) string {
	const utf8Encoding = 0x08000100
	str, status := objectProperty[uintptr](a, device, selector)
	if status != 0 || str == 0 {
		return ""
	}
	defer a.release(str)
	capacity := a.stringSize(a.stringLength(str), utf8Encoding)
	if capacity < 0 {
		return ""
	}
	bytes := make([]byte, capacity+1)
	if !a.stringCopy(str, &bytes[0], len(bytes), utf8Encoding) {
		return ""
	}
	for i, b := range bytes {
		if b == 0 {
			return string(bytes[:i])
		}
	}
	return string(bytes)
}

func (a *coreAudio) inputDevices(ctx context.Context) ([]uint32, error) {
	addr := propertyAddress{selector: deviceList, scope: scopeGlobal}
	var size uint32
	if status := a.propertySize(systemObject, &addr, 0, nil, &size); status != 0 {
		return nil, audioStatus("enumerate devices", status)
	}
	if size < 4 {
		return nil, nil
	}
	ids := make([]uint32, size/4)
	if status := a.property(systemObject, &addr, 0, nil, &size, unsafe.Pointer(&ids[0])); status != 0 {
		return nil, audioStatus("read devices", status)
	}
	ids = ids[:size/4]
	inputs := ids[:0]
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if a.hasInput(id) {
			inputs = append(inputs, id)
		}
	}
	return inputs, nil
}

func (a *coreAudio) hasInput(device uint32) bool {
	addr := propertyAddress{selector: streamConfig, scope: scopeInput}
	var size uint32
	const header = unsafe.Offsetof(audioBufferList{}.buffer)
	if a.propertySize(device, &addr, 0, nil, &size) != 0 || uintptr(size) < header {
		return false
	}
	data := make([]uint64, (size+7)/8)
	ptr := unsafe.Pointer(&data[0])
	if a.property(device, &addr, 0, nil, &size, ptr) != 0 || uintptr(size) < header {
		return false
	}
	count := min(uintptr(*(*uint32)(ptr)), (uintptr(size)-header)/unsafe.Sizeof(audioBuffer{}))
	buffers := unsafe.Slice((*audioBuffer)(unsafe.Add(ptr, header)), count)
	for _, buffer := range buffers {
		if buffer.channels != 0 {
			return true
		}
	}
	return false
}

func listDevices(ctx context.Context) ([]domain.AudioDevice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, err := getCoreAudio()
	if err != nil {
		return nil, err
	}
	ids, err := a.inputDevices(ctx)
	if err != nil {
		return nil, err
	}
	current, _ := objectProperty[uint32](a, systemObject, defaultInput)
	devices := make([]domain.AudioDevice, 0, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		uid := a.stringProperty(id, deviceUID)
		if uid == "" {
			continue // A device unplugged during enumeration.
		}
		name := a.stringProperty(id, deviceName)
		transport, _ := objectProperty[uint32](a, id, transportSel)
		cont := isContinuityDevice(transport, uid, name)
		devices = append(devices, domain.AudioDevice{
			ID:         uid,
			Name:       name,
			Default:    id == current,
			Continuity: cont,
			Virtual:    !cont && isVirtualDevice(transport, uid, name),
		})
	}
	return devices, nil
}

func isContinuityDevice(transport uint32, uid, name string) bool {
	switch transport {
	case transportContinuityWired, transportContinuityWireless, transportContinuityCapture, transportContinuityLegacy:
		return true
	}
	lowerName := strings.ToLower(name)
	lowerUID := strings.ToLower(uid)
	return strings.Contains(lowerName, "iphone") ||
		strings.Contains(lowerName, "continuity") ||
		strings.Contains(lowerUID, "continuity") ||
		strings.Contains(lowerUID, "iphone")
}

func isVirtualDevice(transport uint32, uid, name string) bool {
	if transport == transportVirtual {
		return true
	}
	combined := strings.ToLower(uid + " " + name)
	for _, token := range []string{
		"eqmac", "eqmoutput", "blackhole", "soundflower", "loopback",
		"vb-cable", "vbcable", "obs virtual", "zoomaudiodevice",
		"microsoft teams audio", "krisp", "virtual", "existentialaudio",
	} {
		if strings.Contains(combined, token) {
			return true
		}
	}
	return false
}

func (a *coreAudio) device(ctx context.Context, uid string) (uint32, error) {
	if uid == "" {
		id, status := objectProperty[uint32](a, systemObject, defaultInput)
		if status != 0 {
			return 0, audioStatus("get default input", status)
		}
		if id != 0 {
			return id, nil
		}
		return 0, domain.ErrNotFound
	}
	ids, err := a.inputDevices(ctx)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if a.stringProperty(id, deviceUID) == uid {
			return id, nil
		}
	}
	return 0, domain.ErrNotFound
}

type microphone struct {
	api         *coreAudio
	unit        uintptr
	id          uintptr
	initialized bool
	started     bool
	accept      func([]float32)
	pcm         resampler
	input       []float32
	mono        []float32

	// Stop waits on this lock only after stopping the unit. The callback
	// never waits for a preview consumer or the recorder's lifecycle lock.
	mu        sync.Mutex
	closed    bool
	renderErr int32
}

var (
	microphones   sync.Map
	microphoneID  atomic.Uintptr
	inputCallback = sync.OnceValue(func() uintptr { return purego.NewCallback(renderInput) })
)

func openMicrophone(ctx context.Context, deviceID string, accept func([]float32)) (capture, error) {
	a, err := getCoreAudio()
	if err != nil {
		return nil, err
	}
	device, err := a.device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	component := a.find(0, &componentDescription{
		kind: 0x61756f75, subtype: 0x6168616c, manufacturer: 0x6170706c, // 'auou', 'ahal', 'appl'
	})
	if component == 0 {
		return nil, errors.ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m := &microphone{api: a, accept: accept}
	if status := a.create(component, &m.unit); status != 0 {
		return nil, audioStatus("create HAL input unit", status)
	}
	if err := m.configure(device); err != nil {
		return nil, errors.Join(err, m.stop())
	}
	return m, nil
}

func setAUProperty[T any](m *microphone, name string, property, scope, bus uint32, value T) error {
	return audioStatus(name, m.api.set(m.unit, property, scope, bus, unsafe.Pointer(&value), uint32(unsafe.Sizeof(value))))
}

func (m *microphone) configure(device uint32) error {
	if err := setAUProperty(m, "enable input", auEnableIO, auScopeInput, inputBus, uint32(1)); err != nil {
		return err
	}
	if err := setAUProperty(m, "disable output", auEnableIO, auScopeOutput, outputBus, uint32(0)); err != nil {
		return err
	}
	if err := setAUProperty(m, "select input", auDevice, auScopeGlobal, 0, device); err != nil {
		return err
	}
	var hardware streamDescription
	size := uint32(unsafe.Sizeof(hardware))
	status := m.api.get(m.unit, auStreamFormat, auScopeInput, inputBus, unsafe.Pointer(&hardware), &size)
	if status != 0 {
		return audioStatus("read input format", status)
	}
	if hardware.channels == 0 || hardware.rate <= 0 || math.IsNaN(hardware.rate) || math.IsInf(hardware.rate, 0) {
		return fmt.Errorf("Core Audio input has an invalid stream format")
	}
	client := streamDescription{
		rate: hardware.rate, channels: hardware.channels,
		id: 0x6c70636d, flags: 1 | 8, // 'lpcm', native-endian float, packed
		bytesPerPacket: 4 * hardware.channels, framesPerPacket: 1,
		bytesPerFrame: 4 * hardware.channels, bitsPerChannel: 32,
	}
	if err := setAUProperty(m, "set input format", auStreamFormat, auScopeOutput, inputBus, client); err != nil {
		return err
	}
	var maxFrames uint32
	size = uint32(unsafe.Sizeof(maxFrames))
	status = m.api.get(m.unit, auMaxFrames, auScopeGlobal, 0, unsafe.Pointer(&maxFrames), &size)
	if status != 0 {
		return audioStatus("read maximum frames", status)
	}
	maxFrames = max(maxFrames, 4096)
	if err := setAUProperty(m, "set maximum frames", auMaxFrames, auScopeGlobal, 0, maxFrames); err != nil {
		return err
	}
	m.pcm = resampler{channels: int(hardware.channels), inRate: hardware.rate}
	m.input = make([]float32, int(maxFrames)*m.pcm.channels)
	m.mono = make([]float32, 0, int(math.Ceil(float64(maxFrames)*sampleRate/hardware.rate))+1)

	m.id = microphoneID.Add(1)
	microphones.Store(m.id, m)
	if err := setAUProperty(m, "install input callback", auInputHandler, auScopeGlobal, 0,
		renderCallback{function: inputCallback(), refcon: m.id}); err != nil {
		return err
	}
	if status := m.api.initialize(m.unit); status != 0 {
		return audioStatus("initialize input unit", status)
	}
	m.initialized = true
	return nil
}

func (m *microphone) start() error {
	status := m.api.start(m.unit)
	m.started = status == 0
	return audioStatus("start recording", status)
}

func (m *microphone) stop() error {
	var stop, uninit int32
	if m.started {
		stop = m.api.stop(m.unit)
	}
	if m.id != 0 {
		microphones.Delete(m.id)
	}
	m.mu.Lock()
	m.closed = true
	renderErr := m.renderErr
	m.mu.Unlock()
	if m.initialized {
		uninit = m.api.uninitialize(m.unit)
	}
	dispose := m.api.dispose(m.unit)
	return errors.Join(audioStatus("stop recording", stop), audioStatus("render input", renderErr),
		audioStatus("uninitialize input unit", uninit), audioStatus("dispose input unit", dispose))
}

func renderInput(id uintptr, flags *uint32, timestamp unsafe.Pointer, _ uint32, frames uint32, _ unsafe.Pointer) int32 {
	value, ok := microphones.Load(id)
	if !ok {
		return 0
	}
	m := value.(*microphone)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || frames == 0 {
		return 0
	}
	count := int(frames) * m.pcm.channels
	if count > len(m.input) {
		const tooManyFrames = -10874 // kAudioUnitErr_TooManyFramesToProcess
		m.renderErr = tooManyFrames
		return tooManyFrames
	}
	input := audioBufferList{count: 1, buffer: audioBuffer{
		channels: uint32(m.pcm.channels), size: uint32(4 * count), data: unsafe.Pointer(&m.input[0]),
	}}
	status := m.api.render(m.unit, flags, timestamp, inputBus, frames, &input)
	if status != 0 {
		m.renderErr = status
		return status
	}
	// A successful render clears a transient callback failure.
	m.renderErr = 0
	m.mono = m.pcm.appendMono(m.mono[:0], m.input[:min(count, int(input.buffer.size/4))])
	m.accept(m.mono)
	return 0
}
