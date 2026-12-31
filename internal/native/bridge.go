// Package native implements the desktop services used by the controller.
package native

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

type clipboardFlavor struct {
	kind string
	data []byte
}

type clipboardSnapshot struct {
	change int
	items  [][]clipboardFlavor
}

type desktop interface {
	activeApp(capture bool) (domain.ActiveAppContext, error)
	selectedText(domain.ActiveAppContext) (string, error)
	prepare(domain.InjectionRequest) error
	typeText(pid int, units []uint16) error
	paste(pid int) error

	clipboardRead() (string, error)
	clipboardWrite(text string, expected *int, transient bool) (*int, error)
	clipboardSnapshot() (clipboardSnapshot, error)
	clipboardChange() int
	clipboardRestore(clipboardSnapshot, int) error

	permission(domain.Permission) domain.PermissionState
	requestPermission(context.Context, domain.Permission) (domain.PermissionState, error)
	openSettings(domain.Permission) error
}

type softNewlineTyper interface {
	typeSoftNewline(pid int) error
}

type bridge struct {
	platform                 func() (desktop, error)
	pasteDelay               time.Duration
	interleavedPasteWait     time.Duration
	interleavedRestoreWait   time.Duration
	terminalImagePasteWait   time.Duration
	terminalImageRestoreWait time.Duration
	terminalFilePasteSpacing time.Duration
	verifyTimeout            time.Duration
	verifyInterval           time.Duration
	postPasteDelay           time.Duration
	clockNow                 func() time.Time
	stageMultimodalPNG       func(pngData []byte) (string, error)
	inject                   sync.Mutex
	restore                  *pendingClipboardRestore
	lastFilePasteAt          time.Time
}

type pendingClipboardRestore struct {
	snapshot clipboardSnapshot
	change   int
	timer    *time.Timer
}

// NewNativeBridge creates a bridge to foreground apps and macOS services.
func NewNativeBridge() domain.NativeBridge {
	return &bridge{
		platform:                 sync.OnceValues(newDesktop),
		pasteDelay:               250 * time.Millisecond,
		interleavedPasteWait:     defaultInterleavedPasteWait,
		interleavedRestoreWait:   defaultInterleavedRestoreWait,
		terminalImagePasteWait:   defaultTerminalImagePasteWait,
		terminalImageRestoreWait: defaultTerminalImageRestoreWait,
		terminalFilePasteSpacing: defaultTerminalFilePasteSpacing,
		verifyTimeout:            defaultPasteVerifyTimeout,
		verifyInterval:           defaultPasteVerifyInterval,
		postPasteDelay:           defaultPostPasteDelay,
	}
}

func (b *bridge) getTerminalImagePasteWait() time.Duration {
	if b.terminalImagePasteWait > 0 {
		return b.terminalImagePasteWait
	}
	return defaultTerminalImagePasteWait
}

func (b *bridge) getTerminalImageRestoreWait() time.Duration {
	if b.terminalImageRestoreWait > 0 {
		return b.terminalImageRestoreWait
	}
	return defaultTerminalImageRestoreWait
}

func (b *bridge) getTerminalFilePasteSpacing() time.Duration {
	if b.terminalFilePasteSpacing > 0 {
		return b.terminalFilePasteSpacing
	}
	return defaultTerminalFilePasteSpacing
}

func (b *bridge) backend(ctx context.Context) (desktop, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return b.platform()
}

var (
	_ domain.ActiveAppPeeker      = (*bridge)(nil)
	_ domain.AppActivator         = (*bridge)(nil)
	_ domain.ProcessActivator     = (*bridge)(nil)
	_ domain.ImageClipboardWriter = (*bridge)(nil)
	_ domain.MultimodalInjector   = (*bridge)(nil)
)

func (b *bridge) ActiveApp(ctx context.Context) (domain.ActiveAppContext, error) {
	d, err := b.backend(ctx)
	if err != nil {
		return domain.ActiveAppContext{}, err
	}
	return d.activeApp(true)
}

// PeekActiveApp returns the current frontmost application without overwriting
// the saved focus token captured by ActiveApp.
func (b *bridge) PeekActiveApp(ctx context.Context) (domain.ActiveAppContext, error) {
	d, err := b.backend(ctx)
	if err != nil {
		return domain.ActiveAppContext{}, err
	}
	return d.activeApp(false)
}

func (b *bridge) SelectedText(ctx context.Context, target domain.ActiveAppContext) (string, error) {
	d, err := b.backend(ctx)
	if err != nil {
		return "", err
	}
	return d.selectedText(target)
}

func hasTarget(target domain.ActiveAppContext) bool {
	return target.ProcessID > 0 || target.BundleID != "" || target.TargetToken != ""
}

func validateTarget(target, actual domain.ActiveAppContext) error {
	if (target.ProcessID > 0 && target.ProcessID != actual.ProcessID) ||
		(target.BundleID != "" && target.BundleID != actual.BundleID) ||
		(target.TargetToken != "" && target.TargetToken != actual.TargetToken) {
		return domain.ErrTargetChanged
	}
	return nil
}

func liveTarget(d desktop, target domain.ActiveAppContext) (domain.ActiveAppContext, error) {
	actual, err := d.activeApp(false)
	if err != nil {
		if hasTarget(target) {
			return actual, errors.Join(domain.ErrTargetChanged, err)
		}
		return actual, err
	}
	return actual, validateTarget(target, actual)
}

const maxAutoKeyboardUTF16Units = 1200

func isOpenCodeTarget(contexts ...domain.ActiveAppContext) bool {
	for _, app := range contexts {
		if strings.Contains(strings.ToLower(app.AppName), "opencode") ||
			strings.Contains(strings.ToLower(app.BundleID), "opencode") ||
			strings.Contains(strings.ToLower(app.WindowTitle), "opencode") {
			return true
		}
	}
	return false
}

func normalizeSoftNewlineText(text string) (string, bool) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	units := 0
	hasNewline := false
	for _, c := range normalized {
		if c == '\n' {
			hasNewline = true
			units++
		} else if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' {
			return "", false
		} else if c > 0xffff {
			units += 2
		} else {
			units++
		}
		if units > maxAutoKeyboardUTF16Units {
			return "", false
		}
	}
	if !hasNewline {
		return "", false
	}
	return normalized, true
}

func outputMethod(method domain.OutputMethod, text string) (domain.OutputMethod, error) {
	switch method {
	case "", domain.OutputAuto:
		units := 0
		for _, c := range text {
			if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' {
				return domain.OutputClipboardPaste, nil
			}
			if c > 0xffff {
				units += 2
			} else {
				units++
			}
			if units > maxAutoKeyboardUTF16Units {
				return domain.OutputClipboardPaste, nil
			}
		}
		return domain.OutputKeyboard, nil
	case domain.OutputClipboardOnly, domain.OutputClipboardPaste, domain.OutputKeyboard:
		return method, nil
	default:
		return "", domain.ErrInvalidConfig
	}
}

func failedOutput(err error, partial bool) (domain.InjectionResult, error) {
	status := domain.OutputFailed
	if partial {
		status = domain.OutputPartial
	}
	key := "errors.output_failed"
	switch {
	case errors.Is(err, domain.ErrTargetChanged):
		key = "errors.target_changed"
	case errors.Is(err, domain.ErrPermissionRequired):
		key = "errors.permission_required"
	case errors.Is(err, domain.ErrInvalidConfig):
		key = "errors.invalid_config"
	case errors.Is(err, domain.ErrSecureField):
		key = "errors.secure_field"
	case errors.Is(err, domain.ErrSecureInput):
		key = "errors.secure_input"
	case errors.Is(err, domain.ErrPasteUnconfirmed):
		key = "errors.paste_unconfirmed"
	case errors.Is(err, domain.ErrNoEditableField):
		key = "errors.no_editable_field"
	}
	return domain.InjectionResult{Status: status, Message: domain.Message{Key: key}}, err
}

func (b *bridge) InjectText(ctx context.Context, req domain.InjectionRequest) (domain.InjectionResult, error) {
	b.inject.Lock()
	defer b.inject.Unlock()

	d, err := b.backend(ctx)
	if err != nil {
		return failedOutput(err, false)
	}
	method, err := outputMethod(req.Method, req.Text)
	if err != nil {
		return failedOutput(err, false)
	}
	if !utf8.ValidString(req.Text) {
		return failedOutput(domain.ErrInvalidConfig, false)
	}
	if req.Mode == "" {
		req.Mode = domain.InjectAtCursor
	}
	if method != domain.OutputClipboardOnly && req.Mode != domain.InjectAtCursor && req.Mode != domain.InjectReplaceSelection {
		return failedOutput(domain.ErrInvalidConfig, false)
	}

	if req.Text == "" {
		return domain.InjectionResult{Status: domain.OutputSkipped}, nil
	}
	if method == domain.OutputClipboardOnly {
		if hasTarget(req.Target) {
			if _, err := liveTarget(d, req.Target); err != nil {
				return failedOutput(err, false)
			}
		}
		if _, err := d.clipboardWrite(req.Text, nil, false); err != nil {
			return failedOutput(err, false)
		}
		return domain.InjectionResult{Status: domain.OutputCopied}, nil
	}

	actual, err := liveTarget(d, req.Target)
	if err != nil {
		return failedOutput(err, false)
	}
	// Even when the caller has no captured identity, keep every part of
	// this insertion in the app that was frontmost when it began.
	req.Target.ProcessID = actual.ProcessID
	if d.permission(domain.PermissionAccessibility) != domain.PermissionGranted {
		return failedOutput(domain.ErrPermissionRequired, false)
	}
	if method == domain.OutputClipboardPaste && (req.Method == "" || req.Method == domain.OutputAuto) {
		if typer, ok := d.(softNewlineTyper); ok && isOpenCodeTarget(req.Target, actual) {
			if normalized, ok := normalizeSoftNewlineText(req.Text); ok {
				req.Text = normalized
				return typeTextWithSoftNewlines(ctx, d, typer, req)
			}
		}
	}
	if method == domain.OutputClipboardPaste {
		return b.pasteText(ctx, d, req)
	}
	return typeText(ctx, d, req)
}

func typeText(ctx context.Context, d desktop, req domain.InjectionRequest) (domain.InjectionResult, error) {
	return typeTextWithSoftNewlines(ctx, d, nil, req)
}

func typeTextWithSoftNewlines(ctx context.Context, d desktop, typer softNewlineTyper, req domain.InjectionRequest) (domain.InjectionResult, error) {
	const maxUnicodeUnits = 20
	if err := ctx.Err(); err != nil {
		return failedOutput(err, false)
	}
	v, _ := d.(pasteVerifier)
	if v != nil {
		target := v.capturePasteTarget(req.Target.ProcessID)
		defer v.releasePasteTarget(target)
		if target.secureField {
			return failedOutput(domain.ErrSecureField, false)
		}
		if !isEditablePasteTarget(target) {
			return failedOutput(domain.ErrNoEditableField, false)
		}
	}
	handleTypeErr := func(err error, sent bool) (domain.InjectionResult, error) {
		if v != nil && isSecureInputDiagnosticErr(err) && v.secureInputEnabled() {
			status := domain.OutputFailed
			if sent {
				status = domain.OutputPartial
			}
			return domain.InjectionResult{
				Status:      status,
				Message:     domain.Message{Key: "errors.secure_input"},
				SecureInput: true,
			}, errors.Join(domain.ErrSecureInput, err)
		}
		return failedOutput(err, sent)
	}
	if err := d.prepare(req); err != nil {
		return handleTypeErr(err, false)
	}
	segments := []string{req.Text}
	if typer != nil {
		segments = strings.Split(req.Text, "\n")
	}
	sent := false
	for i, segment := range segments {
		if segment != "" {
			units := utf16.Encode([]rune(segment))
			for len(units) != 0 {
				if err := ctx.Err(); err != nil {
					return failedOutput(err, sent)
				}
				if _, err := liveTarget(d, req.Target); err != nil {
					return failedOutput(err, sent)
				}
				n := min(maxUnicodeUnits, len(units))
				if units[n-1] >= 0xd800 && units[n-1] <= 0xdbff {
					n--
				}
				if err := d.typeText(req.Target.ProcessID, units[:n]); err != nil {
					return handleTypeErr(err, sent)
				}
				sent, units = true, units[n:]
			}
		}
		if i < len(segments)-1 {
			if err := ctx.Err(); err != nil {
				return failedOutput(err, sent)
			}
			if _, err := liveTarget(d, req.Target); err != nil {
				return failedOutput(err, sent)
			}
			if err := typer.typeSoftNewline(req.Target.ProcessID); err != nil {
				return handleTypeErr(err, sent)
			}
			sent = true
		}
	}
	return domain.InjectionResult{Status: domain.OutputInserted}, nil
}

func isSecureInputDiagnosticErr(err error) bool {
	return err != nil &&
		!errors.Is(err, domain.ErrTargetChanged) &&
		!errors.Is(err, domain.ErrPermissionRequired) &&
		!errors.Is(err, domain.ErrInvalidConfig) &&
		!errors.Is(err, context.Canceled)
}

func (b *bridge) pasteText(ctx context.Context, d desktop, req domain.InjectionRequest) (result domain.InjectionResult, err error) {
	v, _ := d.(pasteVerifier)
	var target pasteTarget
	if v != nil {
		target = v.capturePasteTarget(req.Target.ProcessID)
		defer v.releasePasteTarget(target)
		if target.secureField {
			return failedOutput(domain.ErrSecureField, false)
		}
		if !isEditablePasteTarget(target) {
			return failedOutput(domain.ErrNoEditableField, false)
		}
	}
	var snapshot clipboardSnapshot
	var expected *int
	if req.ProtectClipboard {
		snapshot, err = d.clipboardSnapshot()
		if err != nil {
			return failedOutput(err, false)
		}
		expected = &snapshot.change
		if previous := b.restore; previous != nil && snapshot.change == previous.change {
			snapshot.items = previous.snapshot.items
		}
	}
	if err := ctx.Err(); err != nil {
		return failedOutput(err, false)
	}
	change, err := d.clipboardWrite(req.Text, expected, true)
	if change != nil && b.restore != nil {
		b.restore.timer.Stop()
		b.restore = nil
	}
	restoreWait := b.pasteDelay
	if req.ProtectClipboard && change != nil {
		defer func() {
			if err != nil {
				err = errors.Join(err, d.clipboardRestore(snapshot, *change))
			} else {
				b.scheduleClipboardRestoreAfter(d, snapshot, *change, restoreWait)
			}
		}()
	}
	if err != nil {
		return failedOutput(err, false)
	}
	if err := ctx.Err(); err != nil {
		return failedOutput(err, false)
	}
	failedPasteStatus := func() domain.OutputStatus {
		if req.ProtectClipboard {
			return domain.OutputFailed
		}
		return domain.OutputCopied
	}
	if err := d.prepare(req); err != nil {
		if v != nil && isSecureInputDiagnosticErr(err) && v.secureInputEnabled() {
			return domain.InjectionResult{
				Status:           failedPasteStatus(),
				Message:          domain.Message{Key: "errors.secure_input"},
				PostPasteSkipped: len(req.PostPasteKeys) > 0,
				SecureInput:      true,
			}, errors.Join(domain.ErrSecureInput, err)
		}
		return failedOutput(err, false)
	}
	if _, err := liveTarget(d, req.Target); err != nil {
		return failedOutput(err, false)
	}
	if change == nil || d.clipboardChange() != *change {
		return failedOutput(errClipboardChanged, false)
	}
	if err := ctx.Err(); err != nil {
		return failedOutput(err, false)
	}
	secureInput := false
	if v != nil {
		secureInput = v.secureInputEnabled()
	}
	if err := d.paste(req.Target.ProcessID); err != nil {
		if v != nil && isSecureInputDiagnosticErr(err) && (secureInput || v.secureInputEnabled()) {
			return domain.InjectionResult{
				Status:           failedPasteStatus(),
				Message:          domain.Message{Key: "errors.secure_input"},
				PostPasteSkipped: len(req.PostPasteKeys) > 0,
				SecureInput:      true,
			}, errors.Join(domain.ErrSecureInput, err)
		}
		return failedOutput(err, false)
	}
	if v == nil {
		return domain.InjectionResult{Status: domain.OutputInserted}, nil
	}

	postedAt := b.now()
	verifyTimeout := req.VerifyTimeout
	if verifyTimeout <= 0 {
		verifyTimeout = b.verifyTimeout
	}
	if verifyTimeout <= 0 {
		verifyTimeout = defaultPasteVerifyTimeout
	}
	outcome, last, secureInput, elapsed := b.verifyPaste(ctx, v, target, postedAt, verifyTimeout, secureInput)
	if outcome == pasteCheckUnchanged {
		skipped := len(req.PostPasteKeys) > 0
		if secureInput {
			return domain.InjectionResult{
				Status:           failedPasteStatus(),
				Message:          domain.Message{Key: "errors.secure_input"},
				PostPasteSkipped: skipped,
				SecureInput:      true,
			}, domain.ErrSecureInput
		}
		return domain.InjectionResult{
			Status:           failedPasteStatus(),
			Message:          domain.Message{Key: "errors.paste_unconfirmed"},
			PostPasteSkipped: skipped,
		}, domain.ErrPasteUnconfirmed
	}

	if len(req.PostPasteKeys) > 0 {
		postDelay := b.postPasteDelay
		if postDelay <= 0 {
			postDelay = defaultPostPasteDelay
		}
		if wait := postDelay - elapsed; wait > 0 {
			_ = b.sleepCtx(ctx, wait)
		}
		for _, k := range req.PostPasteKeys {
			if err := v.postKeyPress(req.Target.ProcessID, k); err != nil {
				slog.Warn("could not send post-paste key", "keyCode", k.KeyCode, "error", err)
			}
		}
		elapsed = max(elapsed, b.now().Sub(postedAt))
	}
	if req.ProtectClipboard {
		restoreWait = restoreWaitDuration(target.before, last, elapsed, verifyTimeout, b.pasteDelay)
	}
	return domain.InjectionResult{Status: domain.OutputInserted, SecureInput: secureInput}, nil
}

func (b *bridge) scheduleClipboardRestore(d desktop, snapshot clipboardSnapshot, change int) {
	b.scheduleClipboardRestoreAfter(d, snapshot, change, b.pasteDelay)
}

func (b *bridge) scheduleClipboardRestoreAfter(d desktop, snapshot clipboardSnapshot, change int, delay time.Duration) {
	pending := &pendingClipboardRestore{snapshot: snapshot, change: change}
	b.restore = pending
	pending.timer = time.AfterFunc(delay, func() {
		b.inject.Lock()
		defer b.inject.Unlock()
		if b.restore != pending {
			return
		}
		b.restore = nil
		if err := d.clipboardRestore(pending.snapshot, pending.change); err != nil {
			slog.Warn("could not restore clipboard after paste", "error", err)
		}
	})
}

var errClipboardChanged = errors.New("clipboard changed during text output")

func (b *bridge) ClipboardRead(ctx context.Context) (string, error) {
	d, err := b.backend(ctx)
	if err != nil {
		return "", err
	}
	return d.clipboardRead()
}

func (b *bridge) ClipboardWrite(ctx context.Context, text string) error {
	b.inject.Lock()
	defer b.inject.Unlock()

	d, err := b.backend(ctx)
	if err != nil {
		return err
	}
	_, err = d.clipboardWrite(text, nil, false)
	if err == nil && b.restore != nil {
		b.restore.timer.Stop()
		b.restore = nil
	}
	return err
}

func (b *bridge) Permissions(ctx context.Context) (domain.PermissionStatus, error) {
	d, err := b.backend(ctx)
	if err != nil {
		return domain.PermissionStatus{}, err
	}
	return domain.PermissionStatus{
		Microphone:        d.permission(domain.PermissionMicrophone),
		Accessibility:     d.permission(domain.PermissionAccessibility),
		InputMonitoring:   d.permission(domain.PermissionInputMonitoring),
		SpeechRecognition: d.permission(domain.PermissionSpeechRecognition),
		ScreenRecording:   d.permission(domain.PermissionScreenRecording),
	}, ctx.Err()
}

func (b *bridge) RequestPermission(ctx context.Context, p domain.Permission) (domain.PermissionState, error) {
	d, err := b.backend(ctx)
	if err != nil {
		return domain.PermissionUnavailable, err
	}
	if _, ok := privacyPanes[p]; !ok {
		return domain.PermissionUnknown, fmt.Errorf("%w: unknown permission", domain.ErrInvalidConfig)
	}
	return d.requestPermission(ctx, p)
}

var privacyPanes = map[domain.Permission]string{
	domain.PermissionMicrophone:        "Privacy_Microphone",
	domain.PermissionAccessibility:     "Privacy_Accessibility",
	domain.PermissionInputMonitoring:   "Privacy_ListenEvent",
	domain.PermissionSpeechRecognition: "Privacy_SpeechRecognition",
	domain.PermissionLocalNetwork:      "Privacy_LocalNetwork",
	domain.PermissionScreenRecording:   "Privacy_ScreenCapture",
}

func (b *bridge) OpenPermissionSettings(ctx context.Context, p domain.Permission) error {
	d, err := b.backend(ctx)
	if err != nil {
		return err
	}
	if _, ok := privacyPanes[p]; !ok {
		return fmt.Errorf("%w: unknown permission", domain.ErrInvalidConfig)
	}
	return d.openSettings(p)
}
