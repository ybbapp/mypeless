//go:build darwin

package touchbar

import (
	"context"
	"math"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	cfStringEncodingUTF8 = 0x08000100
	cfNumberSInt64Type   = 4

	maxMenuBarDepth       = 2
	maxMenuBarItems       = 6
	maxTopLevelMenus      = 12
	maxMenuItemsPerBranch = 48
	defaultMenuBarBudget  = 30 * time.Millisecond
)

type axMenuAPI struct {
	cfRelease            func(uintptr)
	cfGetTypeID          func(uintptr) uintptr
	cfStringTypeID       func() uintptr
	cfArrayTypeID        func() uintptr
	cfNumberTypeID       func() uintptr
	cfBooleanTypeID      func() uintptr
	cfBooleanValue       func(uintptr) bool
	cfStringCreateBytes  func(uintptr, *byte, int, uint32, bool) uintptr
	cfStringGetLength    func(uintptr) int
	cfStringGetMaxSize   func(int, uint32) int
	cfStringGetCString   func(uintptr, *byte, int, uint32) bool
	cfArrayGetCount      func(uintptr) int
	cfArrayGetValueIndex func(uintptr, int) uintptr
	cfNumberGetValue     func(uintptr, uintptr, unsafe.Pointer) bool

	axTrusted   func() bool
	axCreateApp func(int32) uintptr
	axTimeout   func(uintptr, float32) int32
	axCopy      func(uintptr, uintptr, *uintptr) int32

	attrMenuBar        uintptr
	attrChildren       uintptr
	attrTitle          uintptr
	attrEnabled        uintptr
	attrCmdChar        uintptr
	attrCmdModifiers   uintptr
	attrCmdVirtualKey  uintptr
	stringTypeIDCached uintptr
	arrayTypeIDCached  uintptr
	numberTypeIDCached uintptr
	boolTypeIDCached   uintptr
}

var loadAXMenuAPI = sync.OnceValues(func() (*axMenuAPI, error) {
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	ax, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	a := &axMenuAPI{}
	purego.RegisterLibFunc(&a.cfRelease, cf, "CFRelease")
	purego.RegisterLibFunc(&a.cfGetTypeID, cf, "CFGetTypeID")
	purego.RegisterLibFunc(&a.cfStringTypeID, cf, "CFStringGetTypeID")
	purego.RegisterLibFunc(&a.cfArrayTypeID, cf, "CFArrayGetTypeID")
	purego.RegisterLibFunc(&a.cfNumberTypeID, cf, "CFNumberGetTypeID")
	purego.RegisterLibFunc(&a.cfBooleanTypeID, cf, "CFBooleanGetTypeID")
	purego.RegisterLibFunc(&a.cfBooleanValue, cf, "CFBooleanGetValue")
	purego.RegisterLibFunc(&a.cfStringCreateBytes, cf, "CFStringCreateWithBytes")
	purego.RegisterLibFunc(&a.cfStringGetLength, cf, "CFStringGetLength")
	purego.RegisterLibFunc(&a.cfStringGetMaxSize, cf, "CFStringGetMaximumSizeForEncoding")
	purego.RegisterLibFunc(&a.cfStringGetCString, cf, "CFStringGetCString")
	purego.RegisterLibFunc(&a.cfArrayGetCount, cf, "CFArrayGetCount")
	purego.RegisterLibFunc(&a.cfArrayGetValueIndex, cf, "CFArrayGetValueAtIndex")
	purego.RegisterLibFunc(&a.cfNumberGetValue, cf, "CFNumberGetValue")

	purego.RegisterLibFunc(&a.axTrusted, ax, "AXIsProcessTrusted")
	purego.RegisterLibFunc(&a.axCreateApp, ax, "AXUIElementCreateApplication")
	purego.RegisterLibFunc(&a.axTimeout, ax, "AXUIElementSetMessagingTimeout")
	purego.RegisterLibFunc(&a.axCopy, ax, "AXUIElementCopyAttributeValue")

	a.stringTypeIDCached = a.cfStringTypeID()
	a.arrayTypeIDCached = a.cfArrayTypeID()
	a.numberTypeIDCached = a.cfNumberTypeID()
	a.boolTypeIDCached = a.cfBooleanTypeID()

	a.attrMenuBar = a.makeCFString("AXMenuBar")
	a.attrChildren = a.makeCFString("AXChildren")
	a.attrTitle = a.makeCFString("AXTitle")
	a.attrEnabled = a.makeCFString("AXEnabled")
	a.attrCmdChar = a.makeCFString("AXMenuItemCmdChar")
	a.attrCmdModifiers = a.makeCFString("AXMenuItemCmdModifiers")
	a.attrCmdVirtualKey = a.makeCFString("AXMenuItemCmdVirtualKey")

	return a, nil
})

func (a *axMenuAPI) makeCFString(s string) uintptr {
	if s == "" {
		return 0
	}
	ref := a.cfStringCreateBytes(0, unsafe.StringData(s), len(s), cfStringEncodingUTF8, false)
	runtime.KeepAlive(s)
	return ref
}

func (a *axMenuAPI) readCFString(ref uintptr) string {
	if ref == 0 || a.cfGetTypeID(ref) != a.stringTypeIDCached {
		return ""
	}
	length := a.cfStringGetLength(ref)
	if length <= 0 || length > 1024 {
		return ""
	}
	maxSize := a.cfStringGetMaxSize(length, cfStringEncodingUTF8) + 1
	if maxSize <= 1 || maxSize > 4096 {
		return ""
	}
	buf := make([]byte, maxSize)
	if !a.cfStringGetCString(ref, &buf[0], maxSize, cfStringEncodingUTF8) {
		return ""
	}
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

func (a *axMenuAPI) copyAttr(elem, attr uintptr) (uintptr, bool) {
	if elem == 0 || attr == 0 {
		return 0, false
	}
	var val uintptr
	if a.axCopy(elem, attr, &val) != 0 || val == 0 {
		return 0, false
	}
	return val, true
}

func (a *axMenuAPI) copyString(elem, attr uintptr) string {
	ref, ok := a.copyAttr(elem, attr)
	if !ok {
		return ""
	}
	defer a.cfRelease(ref)
	return a.readCFString(ref)
}

func (a *axMenuAPI) copyInt64(elem, attr uintptr) (int64, bool) {
	ref, ok := a.copyAttr(elem, attr)
	if !ok {
		return 0, false
	}
	defer a.cfRelease(ref)
	if a.cfGetTypeID(ref) != a.numberTypeIDCached {
		return 0, false
	}
	var out int64
	if !a.cfNumberGetValue(ref, cfNumberSInt64Type, unsafe.Pointer(&out)) {
		return 0, false
	}
	return out, true
}

func (a *axMenuAPI) isEnabled(elem uintptr) bool {
	ref, ok := a.copyAttr(elem, a.attrEnabled)
	if !ok {
		return true
	}
	defer a.cfRelease(ref)
	if a.cfGetTypeID(ref) != a.boolTypeIDCached {
		return true
	}
	return a.cfBooleanValue(ref)
}

// ProbeMenuBar safely inspects the foreground application's public macOS
// AXMenuBar via ApplicationServices to extract up to 6 high-value enabled
// shortcut actions within a strict 30ms budget and maximum depth of 2.
// If Accessibility permission is missing, the PID is invalid, or probing fails,
// it returns an empty slice immediately without blocking.
func ProbeMenuBar(ctx context.Context, pid int) []domain.TouchBarItem {
	return probeMenuBarWithBudget(ctx, pid, defaultMenuBarBudget)
}

func probeMenuBarWithBudget(ctx context.Context, pid int, budget time.Duration) []domain.TouchBarItem {
	if pid <= 0 || pid > math.MaxInt32 || pid == os.Getpid() {
		return []domain.TouchBarItem{}
	}
	if ctx != nil && ctx.Err() != nil {
		return []domain.TouchBarItem{}
	}
	if budget <= 0 || budget > defaultMenuBarBudget {
		budget = defaultMenuBarBudget
	}

	api, err := loadAXMenuAPI()
	if err != nil || api == nil || !api.axTrusted() {
		return []domain.TouchBarItem{}
	}

	deadline := time.Now().Add(budget)
	appElem := api.axCreateApp(int32(pid))
	if appElem == 0 {
		return []domain.TouchBarItem{}
	}
	defer api.cfRelease(appElem)

	api.setRemainingTimeout(appElem, deadline)

	menuBar, ok := api.copyAttr(appElem, api.attrMenuBar)
	if !ok {
		return []domain.TouchBarItem{}
	}
	defer api.cfRelease(menuBar)

	api.setRemainingTimeout(menuBar, deadline)

	topMenus, ok := api.copyAttr(menuBar, api.attrChildren)
	if !ok {
		return []domain.TouchBarItem{}
	}
	defer api.cfRelease(topMenus)
	if api.cfGetTypeID(topMenus) != api.arrayTypeIDCached {
		return []domain.TouchBarItem{}
	}

	count := api.cfArrayGetCount(topMenus)
	if count > maxTopLevelMenus {
		count = maxTopLevelMenus
	}

	out := make([]domain.TouchBarItem, 0, maxMenuBarItems)
	seenSig := make(map[string]struct{}, maxMenuBarItems)

	for i := 0; i < count && len(out) < maxMenuBarItems; i++ {
		if probeExpired(ctx, deadline) {
			break
		}
		barItem := api.cfArrayGetValueIndex(topMenus, i)
		if barItem == 0 {
			continue
		}
		topTitle := api.copyString(barItem, api.attrTitle)
		if i == 0 && (topTitle == "" || shouldSkipTopMenuTitle(topTitle)) {
			continue
		}
		if shouldSkipTopMenuTitle(topTitle) {
			continue
		}
		api.scanMenuContainer(ctx, barItem, 1, deadline, seenSig, &out)
	}
	return out
}

func (a *axMenuAPI) setRemainingTimeout(elem uintptr, deadline time.Time) {
	rem := time.Until(deadline)
	if rem < 5*time.Millisecond {
		rem = 5 * time.Millisecond
	}
	if rem > defaultMenuBarBudget {
		rem = defaultMenuBarBudget
	}
	a.axTimeout(elem, float32(rem.Seconds()))
}

func (a *axMenuAPI) scanMenuContainer(
	ctx context.Context,
	parent uintptr,
	depth int,
	deadline time.Time,
	seenSig map[string]struct{},
	out *[]domain.TouchBarItem,
) {
	if depth > maxMenuBarDepth || len(*out) >= maxMenuBarItems || probeExpired(ctx, deadline) {
		return
	}
	a.setRemainingTimeout(parent, deadline)

	// A menu bar item or submenu item exposes an AXMenu inside AXChildren.
	menusRef, ok := a.copyAttr(parent, a.attrChildren)
	if !ok {
		return
	}
	defer a.cfRelease(menusRef)
	if a.cfGetTypeID(menusRef) != a.arrayTypeIDCached {
		return
	}

	menuCount := a.cfArrayGetCount(menusRef)
	if menuCount <= 0 {
		return
	}
	// Only inspect the first AXMenu child of a menu item.
	menuElem := a.cfArrayGetValueIndex(menusRef, 0)
	if menuElem == 0 {
		return
	}
	a.setRemainingTimeout(menuElem, deadline)

	itemsRef, ok := a.copyAttr(menuElem, a.attrChildren)
	if !ok {
		return
	}
	defer a.cfRelease(itemsRef)
	if a.cfGetTypeID(itemsRef) != a.arrayTypeIDCached {
		return
	}

	itemCount := a.cfArrayGetCount(itemsRef)
	if itemCount > maxMenuItemsPerBranch {
		itemCount = maxMenuItemsPerBranch
	}

	for i := 0; i < itemCount && len(*out) < maxMenuBarItems; i++ {
		if probeExpired(ctx, deadline) {
			return
		}
		itemElem := a.cfArrayGetValueIndex(itemsRef, i)
		if itemElem == 0 || !a.isEnabled(itemElem) {
			continue
		}

		cmdChar := a.copyString(itemElem, a.attrCmdChar)
		vkey, hasVKey := a.copyInt64(itemElem, a.attrCmdVirtualKey)
		key, hasKey := decodeAXMenuKey(cmdChar, vkey, hasVKey)

		if hasKey {
			modMask, _ := a.copyInt64(itemElem, a.attrCmdModifiers)
			mods := decodeAXMenuModifiers(uint32(modMask))
			title := a.copyString(itemElem, a.attrTitle)
			if item, ok := buildMenuBarItem(title, key, mods); ok {
				sig := touchBarItemSignature(item)
				if _, dup := seenSig[sig]; !dup {
					seenSig[sig] = struct{}{}
					*out = append(*out, item)
				}
			}
			continue
		}

		if depth < maxMenuBarDepth {
			a.scanMenuContainer(ctx, itemElem, depth+1, deadline, seenSig, out)
		}
	}
}

func probeExpired(ctx context.Context, deadline time.Time) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return !time.Now().Before(deadline)
}
