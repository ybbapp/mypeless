package pipeline

import (
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type VisualCaptureCollector struct {
	mu       sync.Mutex
	started  time.Time
	images   []domain.ImageAttachment
	maxBytes int
}

func NewVisualCaptureCollector(started time.Time) *VisualCaptureCollector {
	return &VisualCaptureCollector{started: started, maxBytes: 12 << 20}
}

func (c *VisualCaptureCollector) Add(data []byte, mime string, width, height int, at time.Time) bool {
	if c == nil || len(data) == 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.images) >= 3 {
		return false
	}
	used := 0
	for _, img := range c.images {
		used += len(img.Data)
	}
	if used+len(data) > c.maxBytes {
		return false
	}
	copyData := append([]byte(nil), data...)
	ms := at.Sub(c.started).Milliseconds()
	if ms < 0 {
		ms = 0
	}
	c.images = append(c.images, domain.ImageAttachment{Seq: len(c.images) + 1, CapturedAtMS: ms, MIME: mime, Width: width, Height: height, Data: copyData})
	return true
}

func (c *VisualCaptureCollector) Images() []domain.ImageAttachment {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]domain.ImageAttachment, len(c.images))
	for i, img := range c.images {
		out[i] = img
		out[i].Data = append([]byte(nil), img.Data...)
	}
	return out
}

func (c *VisualCaptureCollector) Count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.images)
}

func VisualMarkers(images []domain.ImageAttachment) string {
	out := ""
	for _, img := range images {
		if out != "" {
			out += " "
		}
		out += "[image-" + itoa(img.Seq) + " at " + formatSeconds(img.CapturedAtMS) + "s]"
	}
	return out
}

// CombineScreenContext merges image timestamp markers and OCR text into a
// single compact ScreenContext string.
func CombineScreenContext(visualMarkers, ocrText string) string {
	vm := strings.TrimSpace(visualMarkers)
	ocr := strings.TrimSpace(ocrText)
	switch {
	case vm != "" && ocr != "":
		return vm + "\n" + ocr
	case vm != "":
		return vm
	default:
		return ocr
	}
}

// IsImageUnsupportedError reports whether an LLM or harness error indicates
// the target model/endpoint does not accept image attachments.
func IsImageUnsupportedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, token := range []string{
		"image_url",
		"does not support image",
		"not support image",
		"image input",
		"images are not supported",
		"multimodal",
		"vision is not supported",
		"vision not supported",
		"unsupported content type",
		"invalid content type",
		"unknown variant `image`",
		"no endpoints found that support image",
	} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return false
}

// AddVisualCapture attaches a captured image to the currently active recording
// session without interrupting audio capture, and publishes the updated
// VisualCount badge on the Capsule.
func (c *Controller) AddVisualCapture(data []byte, mime string, width, height int) bool {
	c.mu.Lock()
	rec := c.rec
	if rec == nil || rec.stopping || rec.cancelled || rec.visual == nil {
		c.mu.Unlock()
		return false
	}
	ok := rec.visual.Add(data, mime, width, height, c.now())
	if !ok {
		c.mu.Unlock()
		return false
	}
	c.snapshot.Capsule.VisualCount = rec.visual.Count()
	c.snapshot.Capsule.VisualNotice = domain.Message{}
	c.publishLocked()
	c.mu.Unlock()
	return true
}

// VisualCaptureCount returns the number of screenshots attached to the active
// recording session.
func (c *Controller) VisualCaptureCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec == nil || c.rec.stopping || c.rec.cancelled || c.rec.visual == nil {
		return 0
	}
	return c.rec.visual.Count()
}

// VisualCaptureFull reports whether the active recording session has already
// reached the per-dictation screenshot limit (3 captures).
func (c *Controller) VisualCaptureFull() bool {
	return c.VisualCaptureCount() >= 3
}

// NotifyVisualNotice displays a transient visual-capture notice (such as limit
// reached or Screen Recording permission failure) on the Capsule during an
// active recording session without interrupting audio capture.
func (c *Controller) NotifyVisualNotice(msg domain.Message) {
	c.mu.Lock()
	if c.rec == nil || c.rec.stopping || c.rec.cancelled {
		c.mu.Unlock()
		return
	}
	rec := c.rec
	c.snapshot.Capsule.VisualNotice = msg
	c.publishLocked()
	c.mu.Unlock()

	if msg.Key == "" {
		return
	}
	time.AfterFunc(3*time.Second, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.rec != rec || c.snapshot.Capsule.VisualNotice.Key != msg.Key {
			return
		}
		c.snapshot.Capsule.VisualNotice = domain.Message{}
		c.publishLocked()
	})
}

// HasActiveRecording reports whether a dictation recording session is currently
// capturing audio.
func (c *Controller) HasActiveRecording() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rec != nil && !c.rec.stopping && !c.rec.cancelled
}

// LastVisualAttachments returns a detached copy of the image attachments
// captured during the most recent completed dictation session.
func (c *Controller) LastVisualAttachments() []domain.ImageAttachment {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.lastVisual) == 0 {
		return nil
	}
	return cloneImageAttachments(c.lastVisual)
}

// ClearLastVisualAttachments releases the retained attachments from the last
// dictation session.
func (c *Controller) ClearLastVisualAttachments() {
	c.mu.Lock()
	c.lastVisual = nil
	c.mu.Unlock()
}

func cloneImageAttachments(images []domain.ImageAttachment) []domain.ImageAttachment {
	out := make([]domain.ImageAttachment, len(images))
	for i, img := range images {
		out[i] = img
		out[i].Data = append([]byte(nil), img.Data...)
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	b := make([]byte, 0, 10)
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func formatSeconds(ms int64) string {
	return itoa(int(ms/1000)) + "." + itoa(int((ms%1000)/100))
}
