package phonemic

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/personal"
)

func TestIMEChannel(t *testing.T) {
	loop := newLoopbackWithKeepalive(t, 25*time.Second)
	data, err := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("ab", 16)
	revokes := make(chan func(), 1)
	codes := make(chan string, 1)
	loop.svc.mu.Lock()
	loop.svc.ime = &imeProvider{snapshot: func() (string, []byte, personal.Report, error) {
		return source, data, personal.Report{RecommendedPacks: []imepack.Recommendation{{ID: "tech-ai-dev", Rev: "1", SHA: strings.Repeat("a", 64), Bytes: 500, URL: "https://example.org/dev.pack"}}}, nil
	}, confirm: func(ctx context.Context, code string, _ personal.Report, revoke func()) bool {
		codes <- code
		revokes <- revoke
		return true
	}}
	loop.svc.mu.Unlock()
	phone := loop.joinPhone(t, "one", "a")
	phone.wait(t, 1, "a", "")
	messages := make(chan imepack.Message, 16)
	frames := make(chan []byte, 16)
	phone.control.OnMessage(func(m webrtc.DataChannelMessage) {
		if !m.IsString {
			frames <- m.Data
		} else if msg, ok := imepack.Text(m.Data); ok {
			messages <- msg
		}
	})
	request := func(m imepack.Message) imepack.Message {
		phone.send(t, m.JSON())
		got := receive(t, loop.ctx, messages)
		if got.ID != m.ID {
			t.Fatal(got)
		}
		return got
	}
	get := imepack.Message{Type: "ime-get", ID: 1, Source: source, Base: 1, Rev: "1"}
	if request(get).Code != "denied" {
		t.Fatal("unapproved")
	}
	info := request(imepack.Message{Type: "ime-meta", ID: 2, Format: 1, Base: 1})
	if len(info.RecommendedPacks) != 1 || info.RecommendedPacks[0].ID != "tech-ai-dev" || info.Type != "ime-info" || info.Bytes != len(data) || receive(t, loop.ctx, codes) != imepack.Code(phone.pc.RemoteDescription().SDP, phone.pc.LocalDescription().SDP) {
		t.Fatal(info)
	}
	get.ID = 3
	if request(get).Code != "stale" {
		t.Fatal("stale")
	}
	get.ID = 4
	get.SHA = info.SHA
	if request(get).Type != "ime-end" {
		t.Fatal("end")
	}
	b, ok := imepack.AppendFrame(nil, receive(t, loop.ctx, frames), 4, len(data))
	if !ok || !bytes.Equal(b, data) {
		t.Fatal("bytes")
	}
	receive(t, loop.ctx, revokes)()
	if msg := receive(t, loop.ctx, messages); msg.ID != 0 || msg.Type != "ime-revoke" || msg.Source != source {
		t.Fatal(msg)
	}
	get.ID = 5
	if request(get).Code != "denied" {
		t.Fatal("revoked")
	}
	if request(imepack.Message{Type: "ime-counts", ID: 6}).Code != "unsupported" {
		t.Fatal("feedback")
	}
}

type captureIME struct {
	frames  [][]byte
	pending uint64
}

func (c *captureIME) Send(b []byte) error    { c.frames = append(c.frames, b); return nil }
func (c *captureIME) BufferedAmount() uint64 { return c.pending }
func TestIMEChunks(t *testing.T) {
	data := make([]byte, 17000)
	c := &captureIME{}
	if sendChunks(t.Context(), c, 1, data, func() bool { return len(c.frames) < 2 }) || len(c.frames) != 2 {
		t.Fatal("revocation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.pending = 65537
	if sendChunks(ctx, c, 1, data, func() bool { return true }) {
		t.Fatal("backpressure")
	}
	if _, ok := imepack.AppendFrame(nil, c.frames[1], 1, len(data)); ok {
		t.Fatal("gap")
	}
}
