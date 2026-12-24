package pipeline

import (
	"github.com/ybbapp/mypeless/internal/domain"
	"sync"
	"time"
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
func (c *VisualCaptureCollector) Count() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.images) }
func VisualMarkers(images []domain.ImageAttachment) string {
	out := ""
	for _, img := range images {
		if out != "" {
			out += " "
		}
		out += "[image-" + itoa(img.Seq) + " at " + formatSeconds(img.CapturedAtMS) + "]"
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
func formatSeconds(ms int64) string { return itoa(int(ms/1000)) + "." + itoa(int((ms%1000)/100)) }
