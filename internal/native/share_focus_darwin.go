package native

import (
	"context"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

type shareFocus struct {
	b        *bridge
	desk     *macDesktop
	target   appFocus
	terminal bool
}

func (b *bridge) CaptureShareFocus(ctx context.Context) (domain.ShareFocus, error) {
	b.inject.Lock()
	defer b.inject.Unlock()
	defer autoreleasePool()()
	d, err := b.remote(ctx)
	if err != nil {
		return nil, err
	}
	app, target, err := d.frontFocus(false)
	if err != nil {
		return nil, err
	}
	f := &shareFocus{b, d, target, isTerminalAllowlistBundle(app.BundleID)}
	if !f.valid() {
		f.Close()
		return nil, errRemote
	}
	return f, nil
}

func (f *shareFocus) Close() { f.desk.api.releaseFocus(f.target); f.target = appFocus{} }

func (f *shareFocus) valid() bool {
	d := f.desk
	if f.target.window == 0 || d.isScreenLocked() || d.isSecureInput() || d.heldModifiersMask() != 0 || d.physicalFlags()&(cgFlagMaskCommand|cgFlagMaskControl|cgFlagMaskShift|cgFlagMaskOption) != 0 {
		return false
	}
	app, cur, err := d.frontFocus(false)
	defer d.api.releaseFocus(cur)
	if err != nil || !d.api.sameFocus(f.target, cur) {
		return false
	}
	api, err := loadInputMirrorAPI()
	if err != nil {
		return false
	}
	ax := macInputMirrorAX{api: d.api, mirror: api}
	pid, ok := ax.elementPID(cur.element)
	if !ok || int(pid) != cur.pid {
		return false
	}
	role, _ := d.api.axString(cur.element, "AXRole")
	subrole, _ := d.api.axString(cur.element, "AXSubrole")
	if role == "" || role == axSecureTextField || subrole == axSecureTextField {
		return false
	}
	if f.terminal {
		return isTerminalAllowlistBundle(app.BundleID) && role == "AXTextArea"
	}
	return ax.isAttrSettable(cur.element, "AXValue") && !isTerminalBundleID(app.BundleID)
}

func shareNeedsPaste(text string) bool { return strings.ContainsAny(text, "\r\n\t") }

func (f *shareFocus) Send(ctx context.Context, text, path, mime string, authorized func() bool) (err error) {
	b, d := f.b, f.desk
	b.inject.Lock()
	defer b.inject.Unlock()
	defer autoreleasePool()()
	check := func() bool { return ctx.Err() == nil && f.valid() && authorized() }
	if !check() {
		return errRemote
	}
	if path != "" {
		return b.pasteFileLocked(ctx, path, mime, check)
	}
	if !shareNeedsPaste(text) {
		// Recheck each logical frame during long keyboard injections.
		runes := []rune(text)
		for len(runes) > 0 {
			if !check() {
				return errRemote
			}
			n := min(len(runes), 512)
			if err := d.typeRemoteText(ctx, string(runes[:n])); err != nil {
				return err
			}
			runes = runes[n:]
		}
		return nil
	}
	if f.terminal {
		return errRemote
	}
	return b.pasteShareTextLocked(d, text, check)
}

func (b *bridge) pasteShareTextLocked(d desktop, text string, check func() bool) (err error) {
	snapshot, err := d.clipboardSnapshot()
	if err != nil {
		return err
	}
	if prev := b.restore; prev != nil && prev.change == snapshot.change {
		snapshot.items = prev.snapshot.items
	}
	change, err := d.clipboardWrite(text, &snapshot.change, true)
	if change == nil {
		return errRemote
	}
	if b.restore != nil {
		b.restore.timer.Stop()
		b.restore = nil
	}
	defer func() {
		if err != nil {
			_ = d.clipboardRestore(snapshot, *change)
		} else {
			b.scheduleClipboardRestoreAfter(d, snapshot, *change, b.pasteDelay)
		}
	}()
	if err != nil {
		return err
	}
	if !check() || d.clipboardChange() != *change {
		return errRemote
	}
	return d.paste(0)
}
