package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	defaultInterleavedPasteWait     = 180 * time.Millisecond
	defaultInterleavedRestoreWait   = 600 * time.Millisecond
	defaultTerminalImagePasteWait   = 900 * time.Millisecond
	defaultTerminalImageRestoreWait = 1200 * time.Millisecond
	defaultTerminalFilePasteSpacing = 350 * time.Millisecond

	multimodalDropDirName    = "mypeless-drops"
	multimodalDropFilePrefix = "mypeless-img-"
	multimodalDropTTL        = 30 * time.Minute
)

var (
	imgMarkerRe        = regexp.MustCompile(`\[img_(\d+)\]`)
	multiInlineSpaceRe = regexp.MustCompile(`[ \t]{2,}`)
	multimodalDropSeq  atomic.Uint64
)

// imageClipboardDesktop is implemented by platform desktops that support
// writing raw PNG image bytes directly to the system clipboard.
type imageClipboardDesktop interface {
	clipboardWritePNG(pngData []byte, expected *int, transient bool) (*int, error)
}

// fileImageClipboardDesktop is an optional capability implemented by platform
// desktops that can write both public.file-url (pointing to a staged PNG file)
// and raw public.png bytes to the clipboard in a single pasteboard item.
type fileImageClipboardDesktop interface {
	clipboardWritePNGAndFile(pngData []byte, filePath string, expected *int, transient bool) (*int, error)
}

func stageMultimodalDropPNG(pngData []byte) (string, error) {
	dir := filepath.Join(os.TempDir(), multimodalDropDirName)
	return stageMultimodalDropPNGInDir(dir, time.Now(), pngData)
}

func stageMultimodalDropPNGInDir(dir string, now time.Time, pngData []byte) (string, error) {
	if len(pngData) == 0 {
		return "", errors.New("empty PNG data")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	pruneMultimodalDropDir(dir, now)

	seq := multimodalDropSeq.Add(1)
	name := fmt.Sprintf("%s%d-%d.png", multimodalDropFilePrefix, now.UnixNano(), seq)
	stagedPath := filepath.Join(dir, name)
	f, err := os.OpenFile(stagedPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(pngData); err != nil {
		_ = f.Close()
		_ = os.Remove(stagedPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(stagedPath)
		return "", err
	}
	return stagedPath, nil
}

func pruneMultimodalDropDir(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, multimodalDropFilePrefix) || !strings.HasSuffix(name, ".png") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > multimodalDropTTL {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// InterleavedStep describes one step in a multimodal paste sequence:
// inject Text (which ends with the [img_N] placeholder when Image != nil),
// then write Image as PNG to the clipboard and send Cmd+V.
type InterleavedStep struct {
	Text  string
	Image *domain.ImageAttachment
}

// SplitInterleavedSegments splits text around [img_N] placeholders whose seq
// matches an attached image. Each placeholder stays inside its preceding text
// segment so the target app receives both the placeholder and the pasted image
// right after it. Any attached image not referenced by text is appended as a
// trailing paste-only step so no capture is ever dropped.
func SplitInterleavedSegments(text string, images []domain.ImageAttachment) []InterleavedStep {
	if len(images) == 0 {
		if text == "" {
			return nil
		}
		return []InterleavedStep{{Text: text}}
	}
	bySeq := make(map[int]domain.ImageAttachment, len(images))
	for _, img := range images {
		if img.Seq > 0 && len(img.Data) > 0 {
			bySeq[img.Seq] = img
		}
	}
	if len(bySeq) == 0 {
		if text == "" {
			return nil
		}
		return []InterleavedStep{{Text: text}}
	}

	var steps []InterleavedStep
	used := make(map[int]bool, len(bySeq))
	matches := imgMarkerRe.FindAllStringSubmatchIndex(text, -1)
	cursor := 0
	for _, m := range matches {
		seq, err := strconv.Atoi(text[m[2]:m[3]])
		if err != nil {
			continue
		}
		img, ok := bySeq[seq]
		if !ok {
			continue
		}
		imgCopy := img
		steps = append(steps, InterleavedStep{
			Text:  text[cursor:m[1]],
			Image: &imgCopy,
		})
		used[seq] = true
		cursor = m[1]
	}
	if cursor < len(text) {
		steps = append(steps, InterleavedStep{Text: text[cursor:]})
	}
	for _, img := range images {
		if img.Seq <= 0 || len(img.Data) == 0 || used[img.Seq] {
			continue
		}
		imgCopy := img
		steps = append(steps, InterleavedStep{Image: &imgCopy})
		used[img.Seq] = true
	}
	return steps
}

// StripVisualMarkers removes [img_N] placeholders for restricted password
// fields where image pasting is not allowed.
func StripVisualMarkers(text string) string {
	if text == "" || !strings.Contains(text, "[img_") {
		return text
	}
	cleaned := imgMarkerRe.ReplaceAllString(text, "")
	cleaned = multiInlineSpaceRe.ReplaceAllString(cleaned, " ")
	return strings.TrimSpace(cleaned)
}

// EnsurePNGBytes returns PNG-encoded bytes for img, converting JPEG/GIF payloads
// using pure Go stdlib codecs (zero cgo).
func EnsurePNGBytes(data []byte, mime string) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty image data")
	}
	if strings.Contains(strings.ToLower(mime), "png") || bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return data, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteClipboardImage writes PNG image bytes to the system clipboard.
func (b *bridge) WriteClipboardImage(ctx context.Context, pngData []byte) error {
	b.inject.Lock()
	defer b.inject.Unlock()

	d, err := b.backend(ctx)
	if err != nil {
		return err
	}
	imgDesk, ok := d.(imageClipboardDesktop)
	if !ok {
		return errors.ErrUnsupported
	}
	_, err = imgDesk.clipboardWritePNG(pngData, nil, false)
	if err == nil && b.restore != nil {
		b.restore.timer.Stop()
		b.restore = nil
	}
	return err
}

// InjectMultimodal delivers text containing [img_N] placeholders interleaved
// with real PNG clipboard Cmd+V pastes so target apps that auto-upload pasted
// images receive every attachment, then restores the user's original clipboard.
func (b *bridge) InjectMultimodal(ctx context.Context, req domain.InjectionRequest, images []domain.ImageAttachment) (result domain.InjectionResult, err error) {
	if len(images) == 0 {
		return b.InjectText(ctx, req)
	}
	if req.Method == domain.OutputClipboardOnly {
		return b.InjectText(ctx, req)
	}

	b.inject.Lock()
	defer b.inject.Unlock()

	d, err := b.backend(ctx)
	if err != nil {
		return failedOutput(err, false)
	}
	if !utf8.ValidString(req.Text) {
		return failedOutput(domain.ErrInvalidConfig, false)
	}
	if req.Mode == "" {
		req.Mode = domain.InjectAtCursor
	}
	if req.Mode != domain.InjectAtCursor && req.Mode != domain.InjectReplaceSelection {
		return failedOutput(domain.ErrInvalidConfig, false)
	}

	actual, err := liveTarget(d, req.Target)
	if err != nil {
		return failedOutput(err, false)
	}
	req.Target.ProcessID = actual.ProcessID
	if d.permission(domain.PermissionAccessibility) != domain.PermissionGranted {
		return failedOutput(domain.ErrPermissionRequired, false)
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

	imgDesk, hasImgClip := d.(imageClipboardDesktop)
	fileImgDesk, hasFileImgClip := d.(fileImageClipboardDesktop)
	steps := SplitInterleavedSegments(req.Text, images)
	if len(steps) == 0 {
		return domain.InjectionResult{Status: domain.OutputSkipped}, nil
	}

	isTerminal := isTerminalAllowlistBundle(actual.BundleID)
	pasteWait := b.interleavedPasteWait
	if pasteWait <= 0 {
		pasteWait = defaultInterleavedPasteWait
	}
	restoreWait := b.interleavedRestoreWait
	if restoreWait <= 0 {
		restoreWait = defaultInterleavedRestoreWait
	}
	terminalImagePasteWait := b.getTerminalImagePasteWait()
	terminalImageRestoreWait := b.getTerminalImageRestoreWait()
	imageHold := pasteWait
	if isTerminal {
		imageHold = terminalImagePasteWait
	}

	var snapshot clipboardSnapshot
	haveSnapshot := false
	if snap, snapErr := d.clipboardSnapshot(); snapErr == nil {
		snapshot = snap
		haveSnapshot = true
		if previous := b.restore; previous != nil && snapshot.change == previous.change {
			snapshot.items = previous.snapshot.items
		}
	}
	if b.restore != nil {
		b.restore.timer.Stop()
		b.restore = nil
	}

	var lastChange *int
	var lastImagePasteAt time.Time
	sent := false
	prepared := false
	defer func() {
		if !haveSnapshot || lastChange == nil {
			return
		}
		if err != nil {
			err = errors.Join(err, d.clipboardRestore(snapshot, *lastChange))
			return
		}
		delay := restoreWait
		if isTerminal && !lastImagePasteAt.IsZero() {
			elapsed := max(time.Duration(0), b.now().Sub(lastImagePasteAt))
			if rem := terminalImageRestoreWait - elapsed; rem > delay {
				delay = rem
			}
		}
		b.scheduleClipboardRestoreAfter(d, snapshot, *lastChange, delay)
	}()

	ensurePrepared := func() error {
		if prepared {
			return nil
		}
		if err := d.prepare(req); err != nil {
			return err
		}
		prepared = true
		return nil
	}

	waitForImageHold := func(minHold time.Duration) error {
		if lastImagePasteAt.IsZero() || minHold <= 0 {
			return nil
		}
		rem := minHold - b.now().Sub(lastImagePasteAt)
		if rem <= 0 {
			return nil
		}
		if !b.sleepCtx(ctx, rem) {
			return ctx.Err()
		}
		_, err := liveTarget(d, req.Target)
		return err
	}

	typeSegment := func(text string) error {
		const maxUnicodeUnits = 20
		units := utf16.Encode([]rune(text))
		for len(units) != 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := liveTarget(d, req.Target); err != nil {
				return err
			}
			n := min(maxUnicodeUnits, len(units))
			if units[n-1] >= 0xd800 && units[n-1] <= 0xdbff {
				n--
			}
			if err := d.typeText(req.Target.ProcessID, units[:n]); err != nil {
				return err
			}
			sent = true
			units = units[n:]
		}
		return nil
	}

	pasteTextSegment := func(text string) error {
		if err := waitForImageHold(imageHold); err != nil {
			return err
		}
		change, err := d.clipboardWrite(text, nil, true)
		if change != nil {
			lastChange = change
		}
		if err != nil {
			return err
		}
		if _, err := liveTarget(d, req.Target); err != nil {
			return err
		}
		if err := d.paste(req.Target.ProcessID); err != nil {
			return err
		}
		sent = true
		_ = b.sleepCtx(ctx, pasteWait)
		return nil
	}

	writeImage := func(pngData []byte) (*int, error) {
		if isTerminal && hasFileImgClip {
			stageFn := b.stageMultimodalPNG
			if stageFn == nil {
				stageFn = stageMultimodalDropPNG
			}
			stagedPath, stageErr := stageFn(pngData)
			if stageErr == nil && stagedPath != "" {
				change, writeErr := fileImgDesk.clipboardWritePNGAndFile(pngData, stagedPath, nil, true)
				if writeErr == nil {
					return change, nil
				}
				if change != nil {
					lastChange = change
				}
				slog.Warn("multimodal file+PNG clipboard write failed, falling back to PNG-only", "error", writeErr)
			} else if stageErr != nil {
				slog.Warn("multimodal PNG staging failed, falling back to PNG-only", "error", stageErr)
			}
		}
		return imgDesk.clipboardWritePNG(pngData, nil, true)
	}

	for i, step := range steps {
		if err := ctx.Err(); err != nil {
			return failedOutput(err, sent)
		}
		if _, err := liveTarget(d, req.Target); err != nil {
			return failedOutput(err, sent)
		}
		if err := ensurePrepared(); err != nil {
			return failedOutput(err, sent)
		}

		if step.Text != "" {
			method, mErr := outputMethod(req.Method, step.Text)
			if mErr != nil {
				return failedOutput(mErr, sent)
			}
			if method == domain.OutputClipboardPaste {
				if err := pasteTextSegment(step.Text); err != nil {
					return failedOutput(err, sent)
				}
			} else {
				if err := typeSegment(step.Text); err != nil {
					return failedOutput(err, sent)
				}
			}
		}

		if step.Image != nil && hasImgClip {
			pngData, pngErr := EnsurePNGBytes(step.Image.Data, step.Image.MIME)
			if pngErr != nil {
				return failedOutput(pngErr, sent)
			}
			if err := waitForImageHold(imageHold); err != nil {
				return failedOutput(err, sent)
			}
			change, writeErr := writeImage(pngData)
			if change != nil {
				lastChange = change
			}
			if writeErr != nil {
				return failedOutput(writeErr, sent)
			}
			if _, err := liveTarget(d, req.Target); err != nil {
				return failedOutput(err, sent)
			}
			if err := d.paste(req.Target.ProcessID); err != nil {
				return failedOutput(err, sent)
			}
			sent = true
			lastImagePasteAt = b.now()
			if i < len(steps)-1 {
				_ = b.sleepCtx(ctx, pasteWait)
			}
		}
	}

	return domain.InjectionResult{Status: domain.OutputInserted}, nil
}
