package native

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

type macAPI struct {
	retain         func(uintptr) uintptr
	release        func(uintptr)
	equal          func(uintptr, uintptr) bool
	typeID         func(uintptr) uintptr
	stringTypeID   func() uintptr
	urlTypeID      func() uintptr
	urlGetString   func(uintptr) uintptr
	numberTypeID   func() uintptr
	numberValue    func(uintptr, uintptr, unsafe.Pointer) bool
	cfArrayTypeID  func() uintptr
	cfArrayCount   func(uintptr) int
	cfArrayValueAt func(uintptr, int) uintptr

	axTrusted          func() bool
	axRequest          func(uintptr) bool
	axPromptKey        objc.ID
	axCreateApp        func(int32) uintptr
	axTimeout          func(uintptr, float32) int32
	axCopy             func(uintptr, objc.ID, *uintptr) int32
	axSet              func(uintptr, objc.ID, uintptr) int32
	axPerform          func(uintptr, objc.ID) int32
	cfTrue             uintptr
	axValueTypeID      func() uintptr
	axValueDecode      func(uintptr, uint32, *axRange) bool
	axValueCreate      func(uint32, *axRange) uintptr
	axMarkerTypeID     func() uintptr
	axMarkerStart      func(uintptr) uintptr
	axMarkerEnd        func(uintptr) uintptr
	axMarkerBytePtr    func(uintptr) *byte
	axMarkerLength     func(uintptr) int
	preflightListen    func() bool
	preflightPost      func() bool
	preflightScreen    func() bool
	requestScreen      func() bool
	requestListen      func() bool
	createSource       func(int32) uintptr
	sourceFlagsState   func(int32) uint64
	createKey          func(uintptr, uint16, bool) uintptr
	getEventType       func(uintptr) uint32
	setEventType       func(uintptr, uint32)
	setFlags           func(uintptr, uint64)
	setInt             func(uintptr, uint32, int64)
	setUnicode         func(uintptr, uintptr, *uint16)
	postToPID          func(int32, uintptr)
	postEvent          func(uint32, uintptr)
	isSecureEventInput func() bool
	foundationLoaded   bool
	speechLoaded       bool
}

func loadFramework(name string) (uintptr, error) {
	return purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_LAZY|purego.RTLD_LOCAL)
}

var loadMacAPI = sync.OnceValues(func() (*macAPI, error) {
	if _, err := loadFramework("AppKit"); err != nil {
		return nil, err
	}
	cf, err := loadFramework("CoreFoundation")
	if err != nil {
		return nil, err
	}
	ax, err := loadFramework("ApplicationServices")
	if err != nil {
		return nil, err
	}
	cg, err := loadFramework("CoreGraphics")
	if err != nil {
		return nil, err
	}
	carbon, err := loadFramework("Carbon")
	if err != nil {
		return nil, err
	}
	promptKey, err := purego.Dlsym(ax, "kAXTrustedCheckOptionPrompt")
	if err != nil {
		return nil, err
	}
	trueValue, err := purego.Dlsym(cf, "kCFBooleanTrue")
	if err != nil {
		return nil, err
	}
	a := &macAPI{axPromptKey: **(**objc.ID)(unsafe.Pointer(&promptKey)), cfTrue: **(**uintptr)(unsafe.Pointer(&trueValue))}
	_, avErr := loadFramework("AVFoundation")
	_, speechErr := loadFramework("Speech")
	a.foundationLoaded = avErr == nil
	a.speechLoaded = speechErr == nil

	purego.RegisterLibFunc(&a.retain, cf, "CFRetain")
	purego.RegisterLibFunc(&a.release, cf, "CFRelease")
	purego.RegisterLibFunc(&a.equal, cf, "CFEqual")
	purego.RegisterLibFunc(&a.typeID, cf, "CFGetTypeID")
	purego.RegisterLibFunc(&a.stringTypeID, cf, "CFStringGetTypeID")
	purego.RegisterLibFunc(&a.urlTypeID, cf, "CFURLGetTypeID")
	purego.RegisterLibFunc(&a.urlGetString, cf, "CFURLGetString")
	purego.RegisterLibFunc(&a.numberTypeID, cf, "CFNumberGetTypeID")
	purego.RegisterLibFunc(&a.numberValue, cf, "CFNumberGetValue")
	purego.RegisterLibFunc(&a.cfArrayTypeID, cf, "CFArrayGetTypeID")
	purego.RegisterLibFunc(&a.cfArrayCount, cf, "CFArrayGetCount")
	purego.RegisterLibFunc(&a.cfArrayValueAt, cf, "CFArrayGetValueAtIndex")
	purego.RegisterLibFunc(&a.axTrusted, ax, "AXIsProcessTrusted")
	purego.RegisterLibFunc(&a.axRequest, ax, "AXIsProcessTrustedWithOptions")
	purego.RegisterLibFunc(&a.axCreateApp, ax, "AXUIElementCreateApplication")
	purego.RegisterLibFunc(&a.axTimeout, ax, "AXUIElementSetMessagingTimeout")
	purego.RegisterLibFunc(&a.axCopy, ax, "AXUIElementCopyAttributeValue")
	purego.RegisterLibFunc(&a.axSet, ax, "AXUIElementSetAttributeValue")
	purego.RegisterLibFunc(&a.axPerform, ax, "AXUIElementPerformAction")
	purego.RegisterLibFunc(&a.axValueTypeID, ax, "AXValueGetTypeID")
	purego.RegisterLibFunc(&a.axValueDecode, ax, "AXValueGetValue")
	purego.RegisterLibFunc(&a.axValueCreate, ax, "AXValueCreate")
	purego.RegisterLibFunc(&a.axMarkerTypeID, ax, "AXTextMarkerRangeGetTypeID")
	purego.RegisterLibFunc(&a.axMarkerStart, ax, "AXTextMarkerRangeCopyStartMarker")
	purego.RegisterLibFunc(&a.axMarkerEnd, ax, "AXTextMarkerRangeCopyEndMarker")
	purego.RegisterLibFunc(&a.axMarkerBytePtr, ax, "AXTextMarkerGetBytePtr")
	purego.RegisterLibFunc(&a.axMarkerLength, ax, "AXTextMarkerGetLength")
	purego.RegisterLibFunc(&a.preflightListen, cg, "CGPreflightListenEventAccess")
	purego.RegisterLibFunc(&a.preflightPost, cg, "CGPreflightPostEventAccess")
	purego.RegisterLibFunc(&a.preflightScreen, cg, "CGPreflightScreenCaptureAccess")
	purego.RegisterLibFunc(&a.requestScreen, cg, "CGRequestScreenCaptureAccess")
	purego.RegisterLibFunc(&a.requestListen, cg, "CGRequestListenEventAccess")
	purego.RegisterLibFunc(&a.createSource, cg, "CGEventSourceCreate")
	purego.RegisterLibFunc(&a.sourceFlagsState, cg, "CGEventSourceFlagsState")
	purego.RegisterLibFunc(&a.createKey, cg, "CGEventCreateKeyboardEvent")
	purego.RegisterLibFunc(&a.getEventType, cg, "CGEventGetType")
	purego.RegisterLibFunc(&a.setEventType, cg, "CGEventSetType")
	purego.RegisterLibFunc(&a.setFlags, cg, "CGEventSetFlags")
	purego.RegisterLibFunc(&a.setInt, cg, "CGEventSetIntegerValueField")
	purego.RegisterLibFunc(&a.setUnicode, cg, "CGEventKeyboardSetUnicodeString")
	purego.RegisterLibFunc(&a.postToPID, cg, "CGEventPostToPid")
	purego.RegisterLibFunc(&a.postEvent, cg, "CGEventPost")
	purego.RegisterLibFunc(&a.isSecureEventInput, carbon, "IsSecureEventInputEnabled")
	return a, nil
})

type macDesktop struct {
	mouse          mouseState
	api            *macAPI
	focus          *focusState
	appSwitch      *appSwitcher
	board          sync.Mutex
	screenLockedFn func() bool
	secureInputFn  func() bool
}

func newDesktop() (desktop, error) {
	a, err := loadMacAPI()
	if err != nil {
		return nil, err
	}
	d := &macDesktop{api: a, focus: &focusState{}, appSwitch: newMacAppSwitcher(a)}
	type desktopCleanup struct {
		focus     *focusState
		appSwitch *appSwitcher
		mouse     *mouseState
	}
	runtime.AddCleanup(d, func(c desktopCleanup) {
		if c.appSwitch != nil {
			_ = c.appSwitch.Cancel()
		}
		if c.mouse != nil {
			c.mouse.mu.Lock()
			if c.mouse.source != 0 && a.release != nil {
				a.release(c.mouse.source)
				c.mouse.source = 0
			}
			c.mouse.mu.Unlock()
		}
		c.focus.mu.Lock()
		defer c.focus.mu.Unlock()
		a.releaseFocus(c.focus.saved)
	}, desktopCleanup{focus: d.focus, appSwitch: d.appSwitch, mouse: &d.mouse})
	return d, nil
}

func send[T any](object objc.ID, selector string, args ...any) T {
	return objc.Send[T](object, objc.RegisterName(selector), args...)
}

func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func autoreleasePool() func() {
	runtime.LockOSThread()
	pool := send[objc.ID](class("NSAutoreleasePool"), "new")
	return func() {
		send[objc.ID](pool, "drain")
		runtime.UnlockOSThread()
	}
}

func nsString(s string) objc.ID {
	const nsUTF8 = 4
	str := send[objc.ID](class("NSString"), "alloc")
	str = send[objc.ID](str, "initWithBytes:length:encoding:", unsafe.StringData(s), len(s), nsUTF8)
	runtime.KeepAlive(s)
	return send[objc.ID](str, "autorelease")
}

func goString(str objc.ID) string {
	const nsUTF8 = 4
	data := send[objc.ID](str, "dataUsingEncoding:", nsUTF8)
	size := send[int](data, "length")
	if size == 0 {
		return ""
	}
	return string(unsafe.Slice(send[*byte](data, "bytes"), size))
}

func workspace() objc.ID {
	return send[objc.ID](class("NSWorkspace"), "sharedWorkspace")
}

const (
	axRangeType               = 4
	cfNumberSInt64Type        = 4
	axSelectedRange           = "AXSelectedTextRange"
	axSelectedText            = "AXSelectedText"
	axSelectedTextMarkerRange = "AXSelectedTextMarkerRange"
	axRole                    = "AXRole"
	axSubrole                 = "AXSubrole"
	axSecureTextField         = "AXSecureTextField"
	axEditableAncestor        = "AXEditableAncestor"
	axValue                   = "AXValue"
	axNumberOfCharacters      = "AXNumberOfCharacters"
	axParent                  = "AXParent"
	axChildren                = "AXChildren"
	axURL                     = "AXURL"
	axDocument                = "AXDocument"
	axWebArea                 = "AXWebArea"
	axTextField               = "AXTextField"
	axDescription             = "AXDescription"
	axRoleDescription         = "AXRoleDescription"
	axIdentifier              = "AXIdentifier"
	axMaxWebAreaDepth         = 12
	axMaxAddressBarNodes      = 24
	axMaxAddressBarDepth      = 5
	axHostQueryBudget         = 15 * time.Millisecond
	axNoValue                 = -25212
	axUnsupportedAttr         = -25205
	axNotImplemented          = -25208
)

type axRange struct{ location, length int }

type appFocus struct {
	pid        int
	window     uintptr
	element    uintptr
	selection  axRange
	knownRange bool
	token      string
}

type focusState struct {
	mu       sync.Mutex
	saved    appFocus
	sequence uint64
}

func (a *macAPI) releaseFocus(f appFocus) {
	if f.window != 0 {
		a.release(f.window)
	}
	if f.element != 0 {
		a.release(f.element)
	}
}

func (a *macAPI) copyAX(element uintptr, attribute string) (uintptr, int32) {
	if element == 0 {
		return 0, axNoValue
	}
	var value uintptr
	status := a.axCopy(element, nsString(attribute), &value)
	return value, status
}

func (a *macAPI) axString(element uintptr, attribute string) (string, error) {
	ref, status := a.copyAX(element, attribute)
	if status == axNoValue || status == axUnsupportedAttr || status == axNotImplemented {
		return "", nil
	}
	if status != 0 {
		return "", fmt.Errorf("accessibility %s: AXError %d", attribute, status)
	}
	if ref == 0 {
		return "", nil
	}
	defer a.release(ref)
	if a.typeID(ref) != a.stringTypeID() {
		return "", nil
	}
	return goString(objc.ID(ref)), nil
}

func (a *macAPI) selectionRange(element uintptr) (axRange, bool) {
	var r axRange
	if ref, status := a.copyAX(element, axSelectedRange); status == 0 && ref != 0 {
		defer a.release(ref)
		if a.typeID(ref) == a.axValueTypeID() && a.axValueDecode(ref, axRangeType, &r) &&
			r.location >= 0 && r.length >= 0 && r.location+r.length >= r.location {
			return r, true
		}
	}
	return axRange{}, false
}

func (d *macDesktop) frontFocus(describe bool) (domain.ActiveAppContext, appFocus, error) {
	app := send[objc.ID](workspace(), "frontmostApplication")
	pid := send[int32](app, "processIdentifier")
	if app == 0 || pid <= 0 {
		return domain.ActiveAppContext{}, appFocus{}, domain.ErrNotFound
	}
	actual := domain.ActiveAppContext{
		ProcessID: int(pid),
		BundleID:  goString(send[objc.ID](app, "bundleIdentifier")),
		AppName:   goString(send[objc.ID](app, "localizedName")),
	}
	f := appFocus{pid: int(pid)}
	a := d.api
	if a.axTrusted() {
		if ref := a.axCreateApp(pid); ref != 0 {
			defer a.release(ref)
			a.axTimeout(ref, 0.3)
			f.element, _ = a.copyAX(ref, "AXFocusedUIElement")
			f.window, _ = a.copyAX(ref, "AXFocusedWindow")
			for _, element := range [...]uintptr{f.element, f.window} {
				if element != 0 {
					a.axTimeout(element, 0.3)
				}
			}
			if describe {
				actual.WindowTitle, _ = a.axString(f.window, "AXTitle")
				f.selection, f.knownRange = a.selectionRange(f.element)
				actual.Host = a.focusedHost(actual.BundleID, f.element, f.window)
			}
		}
	}
	return actual, f, nil
}

func (a *macAPI) sameFocus(left, right appFocus) bool {
	if left.pid != right.pid || left.element == 0 || right.element == 0 || !a.equal(left.element, right.element) {
		return false
	}
	if left.window == 0 || right.window == 0 {
		return left.window == right.window
	}
	return a.equal(left.window, right.window)
}

func (d *macDesktop) activeApp(capture bool) (domain.ActiveAppContext, error) {
	defer autoreleasePool()()
	defer runtime.KeepAlive(d)
	actual, f, err := d.frontFocus(capture)
	if err != nil {
		return actual, err
	}

	s := d.focus
	s.mu.Lock()
	defer s.mu.Unlock()
	same := d.api.sameFocus(f, s.saved)
	if !capture {
		defer d.api.releaseFocus(f)
		if same {
			actual.TargetToken = s.saved.token
		}
		return actual, nil
	}

	if f.element != 0 {
		if same && f.knownRange == s.saved.knownRange && f.selection == s.saved.selection {
			f.token = s.saved.token
		} else {
			s.sequence++
			f.token = strconv.FormatUint(s.sequence, 10)
		}
		actual.TargetToken = f.token
	}
	d.api.releaseFocus(s.saved)
	s.saved = f
	return actual, nil
}

func (d *macDesktop) checkedFocus(target domain.ActiveAppContext) (appFocus, appFocus, error) {
	actual, f, err := d.frontFocus(false)
	if err != nil {
		if hasTarget(target) {
			err = errors.Join(domain.ErrTargetChanged, err)
		}
		return f, appFocus{}, err
	}
	s := d.focus
	s.mu.Lock()
	defer s.mu.Unlock()
	var captured appFocus
	if d.api.sameFocus(f, s.saved) {
		actual.TargetToken = s.saved.token
		captured = s.saved
	}
	return f, captured, validateTarget(target, actual)
}

func (d *macDesktop) selectedText(target domain.ActiveAppContext) (string, error) {
	defer autoreleasePool()()
	defer runtime.KeepAlive(d)
	f, _, err := d.checkedFocus(target)
	defer d.api.releaseFocus(f)
	if err != nil {
		return "", err
	}
	return d.api.axString(f.element, axSelectedText)
}

func (d *macDesktop) prepare(req domain.InjectionRequest) error {
	defer autoreleasePool()()
	defer runtime.KeepAlive(d)
	a := d.api
	f, captured, err := d.checkedFocus(req.Target)
	defer a.releaseFocus(f)
	if err != nil {
		return err
	}
	r, known := a.selectionRange(f.element)
	if req.Mode == domain.InjectReplaceSelection {
		if req.Target.TargetToken != "" && captured.knownRange && (!known || r != captured.selection) {
			return domain.ErrTargetChanged
		}
		if req.Target.SelectedText != "" {
			selected, err := a.axString(f.element, axSelectedText)
			if err != nil || selected != req.Target.SelectedText {
				return domain.ErrTargetChanged
			}
		}
		return nil
	}
	if known && r.length == 0 {
		return nil
	}
	if known {
		caret := axRange{location: r.location + r.length}
		if value := a.axValueCreate(axRangeType, &caret); value != 0 {
			defer a.release(value)
			if a.axSet(f.element, nsString(axSelectedRange), value) == 0 {
				return nil
			}
		}
	} else {
		text, err := a.axString(f.element, axSelectedText)
		if err != nil {
			return err
		}
		if text == "" {
			return nil
		}
	}
	// Apps that expose the selection but don't let AX set the caret can
	// collapse the selection with the unmodified Right Arrow.
	return d.postKey(f.pid, 124, 0, nil)
}

var _ softNewlineTyper = (*macDesktop)(nil)

func (d *macDesktop) typeText(pid int, units []uint16) error {
	return d.postKey(pid, 0, 0, units)
}

func (d *macDesktop) typeSoftNewline(pid int) error {
	const keyReturn = 36
	const cgEventFlagMaskShift = 1 << 17
	return d.postKey(pid, keyReturn, cgEventFlagMaskShift, nil)
}

func (d *macDesktop) paste(pid int) error {
	const keyV = 9
	const command = 1 << 20
	return d.postKey(pid, keyV, command, nil)
}

func (d *macDesktop) postKey(pid int, key uint16, flags uint64, units []uint16) error {
	return d.postKeyWithTap(cgEventTapHID, pid, key, flags, units)
}

func (d *macDesktop) postKeyWithTap(tap uint32, pid int, key uint16, flags uint64, units []uint16) error {
	if d.appSwitch != nil && d.appSwitch.Active() {
		return domain.ErrBusy
	}
	a := d.api
	if !a.axTrusted() {
		return domain.ErrPermissionRequired
	}
	down := a.createKey(0, key, true)
	if down == 0 {
		return errors.New("could not create a keyboard down event")
	}
	defer a.release(down)
	up := a.createKey(0, key, false)
	if up == 0 {
		return errors.New("could not create a keyboard up event")
	}
	defer a.release(up)
	a.setFlags(down, flags)
	a.setFlags(up, flags)
	if a.setInt != nil {
		a.setInt(down, cgEventSourceUserData, domain.InjectedEventMarker)
		a.setInt(up, cgEventSourceUserData, domain.InjectedEventMarker)
	}
	if len(units) != 0 {
		a.setUnicode(down, uintptr(len(units)), &units[0])
		a.setUnicode(up, uintptr(len(units)), &units[0])
		runtime.KeepAlive(units)
	}
	if pid > 0 {
		a.postToPID(int32(pid), down)
		a.postToPID(int32(pid), up)
	} else {
		a.postEvent(tap, down)
		a.postEvent(tap, up)
	}
	d.mouse.needsCursorWake.Store(true)
	return nil
}

func (a *macAPI) axURLString(element uintptr, attribute string) string {
	ref, status := a.copyAX(element, attribute)
	if status != 0 || ref == 0 {
		return ""
	}
	defer a.release(ref)
	tid := a.typeID(ref)
	if tid == a.stringTypeID() {
		return goString(objc.ID(ref))
	}
	if a.urlTypeID != nil && a.urlGetString != nil && tid == a.urlTypeID() {
		// CFURLGetString returns a borrowed CFStringRef owned by ref.
		if strRef := a.urlGetString(ref); strRef != 0 {
			return goString(objc.ID(strRef))
		}
	}
	return ""
}

func (a *macAPI) focusedHost(bundleID string, element, window uintptr) string {
	deadline := time.Now().Add(axHostQueryBudget)
	if element != 0 {
		if host := a.webAreaHost(element, deadline); host != "" {
			return host
		}
	}
	if window == 0 || !isBrowserBundle(bundleID) || time.Now().After(deadline) {
		return ""
	}
	if host := parseBrowserURLHost(a.axURLString(window, axDocument)); host != "" {
		return host
	}
	if time.Now().After(deadline) {
		return ""
	}
	return a.addressBarHost(window, deadline)
}

func (a *macAPI) webAreaHost(element uintptr, deadline time.Time) string {
	cur := element
	owned := false
	defer func() {
		if owned && cur != 0 {
			a.release(cur)
		}
	}()
	for range axMaxWebAreaDepth {
		if cur == 0 || time.Now().After(deadline) {
			return ""
		}
		if owned {
			a.axTimeout(cur, 0.05)
		}
		if role, ok := a.axStringPresent(cur, axRole); ok && role == axWebArea {
			if host := parseBrowserURLHost(a.axURLString(cur, axURL)); host != "" {
				return host
			}
		}
		parent, status := a.copyAX(cur, axParent)
		if owned {
			a.release(cur)
		}
		if status != 0 || parent == 0 {
			cur = 0
			owned = false
			return ""
		}
		cur = parent
		owned = true
	}
	return ""
}

func (a *macAPI) addressBarHost(window uintptr, deadline time.Time) string {
	if a.cfArrayTypeID == nil || a.cfArrayCount == nil || a.cfArrayValueAt == nil {
		return ""
	}
	type node struct {
		ref   uintptr
		depth int
		owned bool
	}
	queue := []node{{ref: window, depth: 0, owned: false}}
	defer func() {
		for _, n := range queue {
			if n.owned && n.ref != 0 {
				a.release(n.ref)
			}
		}
	}()
	visited := 0
	for len(queue) > 0 && visited < axMaxAddressBarNodes && !time.Now().After(deadline) {
		n := queue[0]
		queue = queue[1:]
		visited++
		if n.owned {
			a.axTimeout(n.ref, 0.05)
		}
		role, _ := a.axStringPresent(n.ref, axRole)
		if role == axTextField && a.looksLikeAddressBar(n.ref) {
			if host := parseBrowserURLHost(a.axURLString(n.ref, axURL)); host != "" {
				if n.owned {
					a.release(n.ref)
				}
				return host
			}
			if val, ok := a.axStringPresent(n.ref, axValue); ok {
				if host := parseAddressBarHost(val); host != "" {
					if n.owned {
						a.release(n.ref)
					}
					return host
				}
			}
		}
		if n.depth < axMaxAddressBarDepth && role != axWebArea {
			childrenRef, status := a.copyAX(n.ref, axChildren)
			if status == 0 && childrenRef != 0 {
				if a.typeID(childrenRef) == a.cfArrayTypeID() {
					count := a.cfArrayCount(childrenRef)
					for i := 0; i < count && visited+len(queue) < axMaxAddressBarNodes; i++ {
						child := a.cfArrayValueAt(childrenRef, i)
						if child == 0 {
							continue
						}
						a.retain(child)
						queue = append(queue, node{ref: child, depth: n.depth + 1, owned: true})
					}
				}
				a.release(childrenRef)
			}
		}
		if n.owned {
			a.release(n.ref)
		}
	}
	return ""
}

func (a *macAPI) looksLikeAddressBar(element uintptr) bool {
	if raw := a.axURLString(element, axURL); raw != "" {
		return true
	}
	for _, attr := range [...]string{axIdentifier, axDescription, axRoleDescription} {
		val, ok := a.axStringPresent(element, attr)
		if !ok || val == "" {
			continue
		}
		lower := strings.ToLower(val)
		if strings.Contains(lower, "address") || strings.Contains(lower, "location") ||
			strings.Contains(lower, "url") || strings.Contains(val, "地址") || strings.Contains(val, "网址") {
			return true
		}
	}
	return false
}

func (a *macAPI) axStringPresent(element uintptr, attribute string) (string, bool) {
	ref, status := a.copyAX(element, attribute)
	if status != 0 || ref == 0 {
		return "", false
	}
	defer a.release(ref)
	if a.typeID(ref) != a.stringTypeID() {
		return "", false
	}
	return goString(objc.ID(ref)), true
}

func (a *macAPI) axInt(element uintptr, attribute string) (int, bool) {
	if a.numberTypeID == nil || a.numberValue == nil {
		return 0, false
	}
	ref, status := a.copyAX(element, attribute)
	if status != 0 || ref == 0 {
		return 0, false
	}
	defer a.release(ref)
	if a.typeID(ref) != a.numberTypeID() {
		return 0, false
	}
	var n int64
	if !a.numberValue(ref, cfNumberSInt64Type, unsafe.Pointer(&n)) || n < 0 {
		return 0, false
	}
	return int(n), true
}

func (a *macAPI) markerHash(element uintptr) (uint64, bool) {
	if a.axMarkerTypeID == nil || a.axMarkerStart == nil || a.axMarkerEnd == nil ||
		a.axMarkerBytePtr == nil || a.axMarkerLength == nil {
		return 0, false
	}
	ref, status := a.copyAX(element, axSelectedTextMarkerRange)
	if status != 0 || ref == 0 {
		return 0, false
	}
	defer a.release(ref)
	if a.typeID(ref) != a.axMarkerTypeID() {
		return 0, false
	}
	var parts [][]byte
	for _, copyFn := range [...]func(uintptr) uintptr{a.axMarkerStart, a.axMarkerEnd} {
		m := copyFn(ref)
		if m == 0 {
			continue
		}
		n := a.axMarkerLength(m)
		var copied []byte
		if n > 0 {
			if ptr := a.axMarkerBytePtr(m); ptr != nil {
				copied = append([]byte(nil), unsafe.Slice(ptr, n)...)
			}
		}
		a.release(m)
		parts = append(parts, copied)
	}
	return digestMarkerParts(parts)
}

func (a *macAPI) inEditableRegion(element uintptr) bool {
	ref, status := a.copyAX(element, axEditableAncestor)
	if status != 0 || ref == 0 {
		return false
	}
	a.release(ref)
	return true
}

func (a *macAPI) pasteFieldReading(element uintptr) fieldReading {
	if element == 0 {
		return fieldReading{}
	}
	var out fieldReading
	count, hasCount := a.axInt(element, axNumberOfCharacters)
	if !hasCount || count <= maxPasteValueSampleChars {
		if value, ok := a.axStringPresent(element, axValue); ok {
			out.ValueLen = intPtr(utf16Len(value))
			out.ValueDigest = uint64Ptr(digestString(value))
		} else if hasCount {
			out.ValueLen = intPtr(count)
		}
	} else {
		out.ValueLen = intPtr(count)
	}
	if r, ok := a.selectionRange(element); ok {
		out.SelLocation = intPtr(r.location)
		out.SelLength = intPtr(r.length)
	}
	if mh, ok := a.markerHash(element); ok {
		out.MarkerHash = uint64Ptr(mh)
	}
	return out
}

func (d *macDesktop) secureInputEnabled() bool {
	if d.api.isSecureEventInput == nil {
		return false
	}
	return d.api.isSecureEventInput()
}

func (d *macDesktop) capturePasteTarget(pid int) pasteTarget {
	defer autoreleasePool()()
	defer runtime.KeepAlive(d)
	a := d.api
	var app objc.ID
	if pid <= 0 {
		app = send[objc.ID](workspace(), "frontmostApplication")
		pid = int(send[int32](app, "processIdentifier"))
	} else {
		front := send[objc.ID](workspace(), "frontmostApplication")
		if front != 0 && int(send[int32](front, "processIdentifier")) == pid {
			app = front
		} else {
			app = send[objc.ID](class("NSRunningApplication"), "runningApplicationWithProcessIdentifier:", int32(pid))
		}
	}
	bundleID := ""
	if app != 0 {
		bundleID = goString(send[objc.ID](app, "bundleIdentifier"))
	}
	target := pasteTarget{pid: pid, bundleID: bundleID}
	if pid <= 0 || !a.axTrusted() {
		return target
	}
	appRef := a.axCreateApp(int32(pid))
	if appRef == 0 {
		return target
	}
	defer a.release(appRef)
	a.axTimeout(appRef, 0.25)
	elem, status := a.copyAX(appRef, "AXFocusedUIElement")
	if status != 0 || elem == 0 {
		return target
	}
	a.axTimeout(elem, 0.25)
	target.element = elem
	target.hasElement = true
	target.role, _ = a.axStringPresent(elem, axRole)
	target.subrole, _ = a.axStringPresent(elem, axSubrole)
	target.secureField = target.subrole == axSecureTextField
	target.editableRegion = a.inEditableRegion(elem)
	target.before = a.pasteFieldReading(elem)
	return target
}

func (d *macDesktop) readPasteField(target pasteTarget) fieldReading {
	defer autoreleasePool()()
	defer runtime.KeepAlive(d)
	return d.api.pasteFieldReading(target.element)
}

func (d *macDesktop) pasteFocusMoved(target pasteTarget) bool {
	defer autoreleasePool()()
	defer runtime.KeepAlive(d)
	a := d.api
	if target.element == 0 || target.pid <= 0 || !a.axTrusted() {
		return false
	}
	appRef := a.axCreateApp(int32(target.pid))
	if appRef == 0 {
		return false
	}
	defer a.release(appRef)
	a.axTimeout(appRef, 0.25)
	current, status := a.copyAX(appRef, "AXFocusedUIElement")
	if status != 0 || current == 0 {
		return false
	}
	defer a.release(current)
	return !a.equal(current, target.element)
}

func (d *macDesktop) releasePasteTarget(target pasteTarget) {
	if target.element != 0 {
		d.api.release(target.element)
	}
}

func (d *macDesktop) postKeyPress(pid int, key domain.KeyPress) error {
	return d.postKey(pid, key.KeyCode, key.Flags, nil)
}
