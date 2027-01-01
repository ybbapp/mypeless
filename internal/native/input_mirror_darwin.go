//go:build darwin && !ios

package native

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

var (
	_ domain.RemoteInputMirrorController = (*bridge)(nil)

	errInputMirrorReadOnly = domain.ErrInputMirrorReadOnly
)

const (
	axFocusedUIElementAttr = "AXFocusedUIElement"
	axPlaceholderValueAttr = "AXPlaceholderValue"
	axDOMClassListAttr     = "AXDOMClassList"
	axDOMIdentifierAttr    = "AXDOMIdentifier"
	axMirrorTimeoutSeconds = 0.3
)

type inputMirrorAPI struct {
	axCreateSystemWide func() uintptr
	axIsSettable       func(uintptr, objc.ID, *uint8) int32
	axGetPid           func(uintptr, *int32) int32
}

var loadInputMirrorAPI = sync.OnceValues(func() (*inputMirrorAPI, error) {
	ax, err := loadFramework("ApplicationServices")
	if err != nil {
		return nil, err
	}
	api := new(inputMirrorAPI)
	purego.RegisterLibFunc(&api.axCreateSystemWide, ax, "AXUIElementCreateSystemWide")
	purego.RegisterLibFunc(&api.axIsSettable, ax, "AXUIElementIsAttributeSettable")
	purego.RegisterLibFunc(&api.axGetPid, ax, "AXUIElementGetPid")
	return api, nil
})

type sessionAPI struct {
	copyCurrentDictionary func() uintptr
}

var loadSessionAPI = sync.OnceValues(func() (*sessionAPI, error) {
	cg, err := loadFramework("CoreGraphics")
	if err != nil {
		return nil, err
	}
	api := new(sessionAPI)
	purego.RegisterLibFunc(&api.copyCurrentDictionary, cg, "CGSessionCopyCurrentDictionary")
	return api, nil
})

func isSessionScreenLockedWith(api *macAPI, sAPI *sessionAPI) bool {
	locked, _, _ := cgLocked(api, sAPI)
	return locked
}

func cgLocked(api *macAPI, sAPI *sessionAPI) (bool, bool, bool) {
	if sAPI == nil || sAPI.copyCurrentDictionary == nil || api == nil || api.release == nil {
		return false, false, false
	}
	defer autoreleasePool()()
	dict := sAPI.copyCurrentDictionary()
	if dict == 0 {
		return false, false, false
	}
	defer api.release(dict)
	val := send[objc.ID](objc.ID(dict), "objectForKey:", nsString("CGSSessionScreenIsLocked"))
	if val == 0 {
		return false, false, true
	}
	return send[bool](val, "boolValue"), true, true
}

func isSessionScreenLocked(api *macAPI) bool {
	sAPI, err := loadSessionAPI()
	if err != nil {
		return false
	}
	return isSessionScreenLockedWith(api, sAPI)
}

type inputMirrorAX interface {
	axTrusted() bool
	screenLocked() bool
	createSystemWide() uintptr
	frontmostApp() (pid int32, appName, bundleID string)
	appInfoForPID(pid int32) (appName, bundleID string)
	createApp(pid int32) uintptr
	setTimeout(elem uintptr, seconds float32)
	copyFocusedElement(parent uintptr) (uintptr, int32)
	elementPID(elem uintptr) (int32, bool)
	stringAttr(elem uintptr, attr string) (string, bool)
	hasAttr(elem uintptr, attr string) bool
	isAttrSettable(elem uintptr, attr string) bool
	inEditableRegion(elem uintptr) bool
	selectionRange(elem uintptr) (axRange, bool)
	setStringAttr(elem uintptr, attr, value string) int32
	setSelectionRange(elem uintptr, r axRange) int32
	release(ref uintptr)
}

type macInputMirrorAX struct {
	api    *macAPI
	mirror *inputMirrorAPI
}

func (m macInputMirrorAX) axTrusted() bool {
	return m.api != nil && m.api.axTrusted != nil && m.api.axTrusted()
}

func (m macInputMirrorAX) screenLocked() bool {
	return isSessionScreenLocked(m.api)
}

func (m macInputMirrorAX) createSystemWide() uintptr {
	if m.mirror == nil || m.mirror.axCreateSystemWide == nil {
		return 0
	}
	return m.mirror.axCreateSystemWide()
}

func (m macInputMirrorAX) frontmostApp() (int32, string, string) {
	app := send[objc.ID](workspace(), "frontmostApplication")
	if app == 0 {
		return 0, "", ""
	}
	pid := send[int32](app, "processIdentifier")
	if pid <= 0 {
		return 0, "", ""
	}
	return pid, goString(send[objc.ID](app, "localizedName")), goString(send[objc.ID](app, "bundleIdentifier"))
}

func (m macInputMirrorAX) appInfoForPID(pid int32) (string, string) {
	if pid <= 0 {
		return "", ""
	}
	app := send[objc.ID](class("NSRunningApplication"), "runningApplicationWithProcessIdentifier:", pid)
	if app == 0 {
		return "", ""
	}
	return goString(send[objc.ID](app, "localizedName")), goString(send[objc.ID](app, "bundleIdentifier"))
}

func (m macInputMirrorAX) createApp(pid int32) uintptr {
	if pid <= 0 || m.api == nil || m.api.axCreateApp == nil {
		return 0
	}
	return m.api.axCreateApp(pid)
}

func (m macInputMirrorAX) setTimeout(elem uintptr, seconds float32) {
	if elem != 0 && m.api != nil && m.api.axTimeout != nil {
		m.api.axTimeout(elem, seconds)
	}
}

func (m macInputMirrorAX) copyFocusedElement(parent uintptr) (uintptr, int32) {
	if parent == 0 || m.api == nil {
		return 0, axNoValue
	}
	return m.api.copyAX(parent, axFocusedUIElementAttr)
}

func (m macInputMirrorAX) elementPID(elem uintptr) (int32, bool) {
	if elem == 0 || m.mirror == nil || m.mirror.axGetPid == nil {
		return 0, false
	}
	var pid int32
	if m.mirror.axGetPid(elem, &pid) != 0 || pid <= 0 {
		return 0, false
	}
	return pid, true
}

func (m macInputMirrorAX) stringAttr(elem uintptr, attr string) (string, bool) {
	if elem == 0 || m.api == nil {
		return "", false
	}
	return m.api.axStringPresent(elem, attr)
}

func (m macInputMirrorAX) hasAttr(elem uintptr, attr string) bool {
	if elem == 0 || m.api == nil {
		return false
	}
	ref, status := m.api.copyAX(elem, attr)
	if status != 0 || ref == 0 {
		return false
	}
	m.api.release(ref)
	return true
}

func (m macInputMirrorAX) isAttrSettable(elem uintptr, attr string) bool {
	if elem == 0 || m.mirror == nil || m.mirror.axIsSettable == nil {
		return false
	}
	var settable uint8
	if m.mirror.axIsSettable(elem, nsString(attr), &settable) != 0 {
		return false
	}
	return settable != 0
}

func (m macInputMirrorAX) inEditableRegion(elem uintptr) bool {
	if elem == 0 || m.api == nil {
		return false
	}
	return m.api.inEditableRegion(elem)
}

func (m macInputMirrorAX) selectionRange(elem uintptr) (axRange, bool) {
	if elem == 0 || m.api == nil {
		return axRange{}, false
	}
	return m.api.selectionRange(elem)
}

func (m macInputMirrorAX) setStringAttr(elem uintptr, attr, value string) int32 {
	if elem == 0 || m.api == nil || m.api.axSet == nil {
		return axNotImplemented
	}
	return m.api.axSet(elem, nsString(attr), uintptr(nsString(value)))
}

func (m macInputMirrorAX) setSelectionRange(elem uintptr, r axRange) int32 {
	if elem == 0 || m.api == nil || m.api.axValueCreate == nil || m.api.axSet == nil {
		return axNotImplemented
	}
	val := m.api.axValueCreate(axRangeType, &r)
	if val == 0 {
		return axNoValue
	}
	defer m.api.release(val)
	return m.api.axSet(elem, nsString(axSelectedRange), val)
}

func (m macInputMirrorAX) release(ref uintptr) {
	if ref != 0 && m.api != nil && m.api.release != nil {
		m.api.release(ref)
	}
}

type inputMirrorKind int

const (
	inputMirrorNone inputMirrorKind = iota
	inputMirrorSecure
	inputMirrorEditable
	inputMirrorReadOnly
)

func isTerminalBundleID(bundleID string) bool {
	switch bundleID {
	case "com.apple.Terminal",
		"com.googlecode.iterm2",
		"com.mitchellh.ghostty",
		"net.kovidgoyal.kitty",
		"org.alacritty",
		"io.alacritty",
		"com.github.wez.wezterm",
		"dev.warp.Warp-Stable",
		"co.zeit.hyper":
		return true
	default:
		return false
	}
}

func isExcludedMirrorRole(role, subrole string) bool {
	if subrole == "AXTerminal" {
		return true
	}
	switch role {
	case "AXStaticText",
		"AXButton",
		"AXCheckBox",
		"AXRadioButton",
		"AXPopUpButton",
		"AXMenuButton",
		"AXMenuItem",
		"AXDisclosureTriangle",
		"AXSlider",
		"AXIncrementor",
		"AXScrollBar",
		"AXProgressIndicator",
		"AXBusyIndicator",
		"AXLevelIndicator",
		"AXRelevanceIndicator",
		"AXWindow",
		"AXApplication",
		"AXMenu",
		"AXMenuBar",
		"AXToolbar",
		"AXTabGroup",
		"AXTable",
		"AXOutline",
		"AXList",
		"AXImage",
		"AXLink",
		"AXSplitter",
		"AXScrollArea",
		"AXTerminal":
		return true
	default:
		return false
	}
}

func isStandardTextRole(role, subrole string) bool {
	switch role {
	case "AXTextField", "AXTextArea", "AXComboBox", "AXSearchField":
		return true
	}
	return subrole == "AXSearchField"
}

func hasTextRoleSemantics(role string, editableRegion bool) bool {
	if editableRegion {
		return true
	}
	switch role {
	case "AXWebArea", "AXText", "AXDocument":
		return true
	}
	return strings.Contains(role, "Text") || strings.Contains(role, "Edit")
}

func isRichTextMirrorUnsafeBundleID(bundleID string) bool {
	switch bundleID {
	case "com.electron.lark",
		"com.bytedance.feishu",
		"com.tinyspeck.slackmacgap",
		"notion.id",
		"com.hnc.Discord",
		"com.tencent.xinWeChat",
		"com.alibaba.DingTalkMac",
		"com.tencent.qq",
		"ru.keepcoder.Telegram",
		"com.microsoft.VSCode",
		"com.microsoft.VSCodeInsiders",
		"com.todesktop.230313mzl4w4u92":
		return true
	}
	return strings.HasPrefix(bundleID, "com.larksuite.") ||
		strings.HasPrefix(bundleID, "com.feishu.") ||
		strings.HasPrefix(bundleID, "com.electron.")
}

func isDOMBackedElement(ax inputMirrorAX, elem uintptr) bool {
	return ax.hasAttr(elem, axDOMClassListAttr) || ax.hasAttr(elem, axDOMIdentifierAttr)
}

func classifyInputMirrorElement(role, subrole, bundleID string, valueSettable, editableRegion, domBacked bool) inputMirrorKind {
	if subrole == axSecureTextField || role == axSecureTextField {
		return inputMirrorSecure
	}
	if isExcludedMirrorRole(role, subrole) {
		return inputMirrorNone
	}
	// Chromium/WebKit/Electron rich-text editors (e.g. Feishu/Lark, Slack, Notion, web contenteditable)
	// serialize placeholder DOM nodes and block newlines into AXValue and corrupt editor state on AXSet.
	// Exclude them so typing falls back cleanly to direct keystroke/text injection.
	if role == "AXWebArea" || domBacked || isRichTextMirrorUnsafeBundleID(bundleID) {
		return inputMirrorNone
	}
	if role == "AXTextArea" && !valueSettable && isTerminalBundleID(bundleID) {
		return inputMirrorNone
	}
	if isStandardTextRole(role, subrole) {
		if valueSettable {
			return inputMirrorEditable
		}
		return inputMirrorReadOnly
	}
	if valueSettable && hasTextRoleSemantics(role, editableRegion) {
		return inputMirrorEditable
	}
	return inputMirrorNone
}

func truncateMirrorText(text string, maxRunes int) (string, bool) {
	if maxRunes <= 0 {
		if text == "" {
			return "", false
		}
		return "", true
	}
	if len(text) <= maxRunes {
		return text, false
	}
	count := 0
	for i := range text {
		if count == maxRunes {
			return text[:i], true
		}
		count++
	}
	return text, false
}

func acquireFocusedElement(ax inputMirrorAX) (elem uintptr, appName, bundleID string) {
	frontPID, frontName, frontBundle := ax.frontmostApp()

	if sysWide := ax.createSystemWide(); sysWide != 0 {
		defer ax.release(sysWide)
		ax.setTimeout(sysWide, axMirrorTimeoutSeconds)
		if focused, status := ax.copyFocusedElement(sysWide); status == 0 && focused != 0 {
			ax.setTimeout(focused, axMirrorTimeoutSeconds)
			if pid, ok := ax.elementPID(focused); ok && pid != frontPID {
				name, bundle := ax.appInfoForPID(pid)
				if name != "" || bundle != "" {
					return focused, name, bundle
				}
			}
			return focused, frontName, frontBundle
		}
	}

	if frontPID > 0 {
		if appRef := ax.createApp(frontPID); appRef != 0 {
			defer ax.release(appRef)
			ax.setTimeout(appRef, axMirrorTimeoutSeconds)
			if focused, status := ax.copyFocusedElement(appRef); status == 0 && focused != 0 {
				ax.setTimeout(focused, axMirrorTimeoutSeconds)
				return focused, frontName, frontBundle
			}
		}
	}

	return 0, frontName, frontBundle
}

func readInputMirrorElement(ax inputMirrorAX, elem uintptr, appName, bundleID string) domain.InputMirrorSnapshot {
	if elem == 0 {
		return domain.InputMirrorSnapshot{
			Active:   false,
			AppName:  appName,
			BundleID: bundleID,
		}
	}

	role, _ := ax.stringAttr(elem, axRole)
	subrole, _ := ax.stringAttr(elem, axSubrole)

	// Security invariant: never read AXValue or selection from password fields.
	if subrole == axSecureTextField || role == axSecureTextField {
		return domain.InputMirrorSnapshot{
			Active:   true,
			Editable: true,
			Secure:   true,
			Text:     "",
			SelStart: 0,
			SelEnd:   0,
			AppName:  appName,
			BundleID: bundleID,
			Role:     role,
		}
	}

	valueSettable := ax.isAttrSettable(elem, axValue)
	domBacked := isDOMBackedElement(ax, elem)
	editableRegion := false
	if valueSettable && !domBacked && !isStandardTextRole(role, subrole) && !isExcludedMirrorRole(role, subrole) {
		editableRegion = ax.inEditableRegion(elem)
	}

	kind := classifyInputMirrorElement(role, subrole, bundleID, valueSettable, editableRegion, domBacked)
	if kind == inputMirrorNone {
		return domain.InputMirrorSnapshot{
			Active:   false,
			Editable: false,
			AppName:  appName,
			BundleID: bundleID,
			Role:     role,
		}
	}

	rawText, _ := ax.stringAttr(elem, axValue)
	if placeholder, ok := ax.stringAttr(elem, axPlaceholderValueAttr); ok && placeholder != "" {
		if strings.TrimSpace(rawText) == strings.TrimSpace(placeholder) {
			rawText = ""
		}
	}
	text, truncated := truncateMirrorText(rawText, domain.MaxInputMirrorRunes)

	selStart, selEnd := utf8.RuneCountInString(text), utf8.RuneCountInString(text)
	if r, ok := ax.selectionRange(elem); ok {
		selStart, selEnd = domain.UTF16RangeToRuneRange(text, r.location, r.length)
	}

	return domain.InputMirrorSnapshot{
		Active:    true,
		Editable:  kind == inputMirrorEditable,
		Text:      text,
		SelStart:  selStart,
		SelEnd:    selEnd,
		AppName:   appName,
		BundleID:  bundleID,
		Role:      role,
		Truncated: truncated,
	}
}

func readFocusedInputWithAX(ctx context.Context, ax inputMirrorAX) (domain.InputMirrorSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return domain.InputMirrorSnapshot{}, err
	}
	if !ax.axTrusted() {
		return domain.InputMirrorSnapshot{}, domain.ErrPermissionRequired
	}
	locked := ax.screenLocked()
	elem, appName, bundleID := acquireFocusedElement(ax)
	if elem != 0 {
		defer ax.release(elem)
	}
	snap := readInputMirrorElement(ax, elem, appName, bundleID)
	snap.ScreenLocked = locked
	return snap, nil
}

func writeFocusedInputWithAX(ctx context.Context, ax inputMirrorAX, edit domain.InputMirrorEdit) (domain.InputMirrorSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return domain.InputMirrorSnapshot{}, err
	}
	if !utf8.ValidString(edit.Text) || strings.ContainsRune(edit.Text, 0) ||
		utf8.RuneCountInString(edit.Text) > domain.MaxInputMirrorRunes {
		return domain.InputMirrorSnapshot{}, errors.Join(domain.ErrInvalidConfig, errRemote)
	}
	if !ax.axTrusted() {
		return domain.InputMirrorSnapshot{}, domain.ErrPermissionRequired
	}
	if ax.screenLocked() {
		return domain.InputMirrorSnapshot{}, errors.Join(domain.ErrScreenLocked, domain.ErrSecureInput)
	}

	elem, appName, bundleID := acquireFocusedElement(ax)
	if elem == 0 {
		return domain.InputMirrorSnapshot{}, errors.Join(domain.ErrInvalidConfig, errRemote)
	}
	defer ax.release(elem)

	role, _ := ax.stringAttr(elem, axRole)
	subrole, _ := ax.stringAttr(elem, axSubrole)
	if subrole == axSecureTextField || role == axSecureTextField {
		return domain.InputMirrorSnapshot{}, errors.Join(domain.ErrSecureField, domain.ErrInvalidConfig)
	}

	valueSettable := ax.isAttrSettable(elem, axValue)
	domBacked := isDOMBackedElement(ax, elem)
	editableRegion := false
	if valueSettable && !domBacked && !isStandardTextRole(role, subrole) && !isExcludedMirrorRole(role, subrole) {
		editableRegion = ax.inEditableRegion(elem)
	}

	kind := classifyInputMirrorElement(role, subrole, bundleID, valueSettable, editableRegion, domBacked)
	switch kind {
	case inputMirrorSecure:
		return domain.InputMirrorSnapshot{}, errors.Join(domain.ErrSecureField, domain.ErrInvalidConfig)
	case inputMirrorReadOnly:
		return domain.InputMirrorSnapshot{}, errInputMirrorReadOnly
	case inputMirrorNone:
		return domain.InputMirrorSnapshot{}, errors.Join(domain.ErrInvalidConfig, errRemote)
	}

	if status := ax.setStringAttr(elem, axValue, edit.Text); status != 0 {
		if status == axUnsupportedAttr || status == axNotImplemented {
			return domain.InputMirrorSnapshot{}, fmt.Errorf("%w: AXError %d", errInputMirrorReadOnly, status)
		}
		return domain.InputMirrorSnapshot{}, fmt.Errorf("accessibility set %s: AXError %d", axValue, status)
	}

	loc, length := domain.RuneRangeToUTF16Range(edit.Text, edit.SelStart, edit.SelEnd)
	_ = ax.setSelectionRange(elem, axRange{location: loc, length: length})

	post := readInputMirrorElement(ax, elem, appName, bundleID)
	if !post.Truncated && post.Text != edit.Text {
		return domain.InputMirrorSnapshot{
			Active:   false,
			Editable: false,
			AppName:  appName,
			BundleID: bundleID,
			Role:     role,
		}, fmt.Errorf("%w: AXValue write not reflected", errInputMirrorReadOnly)
	}
	return post, nil
}

func (b *bridge) inputMirrorAX(ctx context.Context) (*macDesktop, macInputMirrorAX, error) {
	desk, err := b.remote(ctx)
	if err != nil {
		return nil, macInputMirrorAX{}, err
	}
	mirrorAPI, err := loadInputMirrorAPI()
	if err != nil {
		return nil, macInputMirrorAX{}, err
	}
	return desk, macInputMirrorAX{api: desk.api, mirror: mirrorAPI}, nil
}

func (b *bridge) ReadFocusedInput(ctx context.Context) (domain.InputMirrorSnapshot, error) {
	desk, ax, err := b.inputMirrorAX(ctx)
	if err != nil {
		return domain.InputMirrorSnapshot{}, err
	}
	defer autoreleasePool()()
	defer runtime.KeepAlive(desk)
	return readFocusedInputWithAX(ctx, ax)
}

func (b *bridge) WriteFocusedInput(ctx context.Context, edit domain.InputMirrorEdit) (domain.InputMirrorSnapshot, error) {
	desk, ax, err := b.inputMirrorAX(ctx)
	if err != nil {
		return domain.InputMirrorSnapshot{}, err
	}
	defer autoreleasePool()()
	defer runtime.KeepAlive(desk)
	return writeFocusedInputWithAX(ctx, ax, edit)
}
