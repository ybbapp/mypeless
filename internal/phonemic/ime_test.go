package phonemic

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/importer"
	"github.com/ybbapp/mypeless/internal/imepack/personal"
	"github.com/ybbapp/mypeless/internal/stt"
)

func attachIMEClient(phone *controlPhone) (chan imepack.Message, chan []byte) {
	messages := make(chan imepack.Message, 16)
	frames := make(chan []byte, 16)
	phone.control.OnMessage(func(m webrtc.DataChannelMessage) {
		if !m.IsString {
			frames <- m.Data
		} else if msg, ok := imepack.Text(m.Data); ok {
			messages <- msg
		} else {
			var state controlState
			if json.Unmarshal(m.Data, &state) == nil && state.Type == "control-state" {
				phone.states <- state
			}
		}
	})
	return messages, frames
}

func requestIME(t *testing.T, ctx context.Context, phone *controlPhone, messages <-chan imepack.Message, m imepack.Message) imepack.Message {
	t.Helper()
	phone.send(t, m.JSON())
	got := receive(t, ctx, messages)
	if got.ID != m.ID {
		t.Fatalf("unexpected IME reply %+v for request %+v", got, m)
	}
	return got
}

func TestIMEAutoAuthorizeDefault(t *testing.T) {
	svc := NewService()
	defer svc.Close()
	svc.EnableIME(t.TempDir(), func() stt.VocabularySnapshot { return stt.VocabularySnapshot{} })
	svc.mu.Lock()
	if svc.ime == nil || svc.ime.confirm != nil {
		svc.mu.Unlock()
		t.Fatalf("EnableIME should install silent auto-authorization provider, got %+v", svc.ime)
	}
	svc.mu.Unlock()

	loop := newLoopbackWithKeepalive(t, 25*time.Second)
	data, err := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("ab", 16)
	loop.svc.mu.Lock()
	loop.svc.ime = &imeProvider{snapshot: func() (string, []byte, personal.Report, error) {
		return source, data, personal.Report{RecommendedPacks: []imepack.Recommendation{{ID: "tech-ai-dev", Rev: "1", SHA: strings.Repeat("a", 64), Bytes: 500, URL: "https://example.org/dev.pack"}}}, nil
	}}
	loop.svc.mu.Unlock()

	phone := loop.joinPhone(t, "one", "a")
	phone.wait(t, 1, "a", "")
	messages, frames := attachIMEClient(phone)

	get := imepack.Message{Type: "ime-get", ID: 1, Source: source, Base: 1, Rev: "1"}
	if got := requestIME(t, loop.ctx, phone, messages, get); got.Code != "denied" {
		t.Fatalf("expected ime-get before ime-meta to be denied, got %+v", got)
	}
	info := requestIME(t, loop.ctx, phone, messages, imepack.Message{Type: "ime-meta", ID: 2, Format: 1, Base: 1})
	if len(info.RecommendedPacks) != 1 || info.RecommendedPacks[0].ID != "tech-ai-dev" || info.Type != "ime-info" || info.Source != source || info.Bytes != len(data) {
		t.Fatalf("unexpected ime-info: %+v", info)
	}
	get.ID = 3
	if got := requestIME(t, loop.ctx, phone, messages, get); got.Code != "stale" {
		t.Fatalf("expected stale on mismatched SHA, got %+v", got)
	}
	get.ID = 4
	get.SHA = info.SHA
	if got := requestIME(t, loop.ctx, phone, messages, get); got.Type != "ime-end" {
		t.Fatalf("expected ime-end, got %+v", got)
	}
	b, ok := imepack.AppendFrame(nil, receive(t, loop.ctx, frames), 4, len(data))
	if !ok || !bytes.Equal(b, data) {
		t.Fatal("downloaded pack bytes mismatch")
	}
	if got := requestIME(t, loop.ctx, phone, messages, imepack.Message{Type: "ime-counts", ID: 5}); got.Code != "unsupported" {
		t.Fatalf("expected unsupported, got %+v", got)
	}
}

func TestIMEUnauthorizedAndBlockedDenied(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "devices.json")
	loop := newLoopbackWithKeepalive(t, 25*time.Second, WithDeviceStore(storePath))
	data, err := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("ab", 16)
	loop.svc.mu.Lock()
	loop.svc.ime = &imeProvider{snapshot: func() (string, []byte, personal.Report, error) {
		return source, data, personal.Report{}, nil
	}}
	loop.svc.mu.Unlock()

	controller := loop.joinPhone(t, "one", "phone-a")
	controller.wait(t, 1, "phone-a", "")
	observer := loop.joinPhone(t, "two", "phone-b")
	observer.wait(t, 2, "phone-a", "")

	ctrlMsgs, _ := attachIMEClient(controller)
	obsMsgs, _ := attachIMEClient(observer)

	// Non-controller device must be denied even with confirm == nil.
	if got := requestIME(t, loop.ctx, observer, obsMsgs, imepack.Message{Type: "ime-meta", ID: 1, Format: 1, Base: 1}); got.Code != "denied" {
		t.Fatalf("non-controller should be denied, got %+v", got)
	}

	// Authorized controller succeeds silently.
	info := requestIME(t, loop.ctx, controller, ctrlMsgs, imepack.Message{Type: "ime-meta", ID: 1, Format: 1, Base: 1})
	if info.Type != "ime-info" || info.Source != source {
		t.Fatalf("expected controller ime-info, got %+v", info)
	}

	// A blocked device must be denied on both ime-meta and ime-get.
	loop.svc.mu.Lock()
	dev := loop.svc.access.find("phone-a")
	if dev == nil {
		loop.svc.mu.Unlock()
		t.Fatal("missing controller device record")
	}
	blocked := *dev
	blocked.Status = Blocked
	if err := loop.svc.access.save(blocked); err != nil {
		loop.svc.mu.Unlock()
		t.Fatal(err)
	}
	loop.svc.mu.Unlock()

	if got := requestIME(t, loop.ctx, controller, ctrlMsgs, imepack.Message{Type: "ime-meta", ID: 2, Format: 1, Base: 1}); got.Code != "denied" {
		t.Fatalf("blocked device ime-meta should be denied, got %+v", got)
	}
	if got := requestIME(t, loop.ctx, controller, ctrlMsgs, imepack.Message{Type: "ime-get", ID: 3, Source: source, Base: 1, Rev: info.Rev, SHA: info.SHA}); got.Code != "denied" {
		t.Fatalf("blocked device ime-get should be denied, got %+v", got)
	}

	// Removing an approved active controller kicks and detaches it while handing control to the remaining peer.
	loop.svc.mu.Lock()
	approved := blocked
	approved.Status = Approved
	if err := loop.svc.access.save(approved); err != nil {
		loop.svc.mu.Unlock()
		t.Fatal(err)
	}
	loop.svc.mu.Unlock()

	if err := loop.svc.RemoveDevice("phone-a"); err != nil {
		t.Fatal(err)
	}
	if got := loop.readSignalType(t, "access"); got.Action != "kicked" {
		t.Fatalf("expected kicked access signal on RemoveDevice, got %+v", got)
	}
	observer.wait(t, 1, "phone-b", "")
	// Now that phone-b is the active paired controller, it auto-authorizes silently.
	if infoB := requestIME(t, loop.ctx, observer, obsMsgs, imepack.Message{Type: "ime-meta", ID: 2, Format: 1, Base: 1}); infoB.Type != "ime-info" || infoB.Source != source {
		t.Fatalf("expected promoted controller to auto-authorize, got %+v", infoB)
	}
}

func TestIMEChannelConfirmHook(t *testing.T) {
	loop := newLoopbackWithKeepalive(t, 25*time.Second)
	data, err := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("ab", 16)
	revokes := make(chan func(), 1)
	codes := make(chan string, 2)
	var allow atomic.Bool
	loop.svc.mu.Lock()
	loop.svc.ime = &imeProvider{snapshot: func() (string, []byte, personal.Report, error) {
		return source, data, personal.Report{RecommendedPacks: []imepack.Recommendation{{ID: "tech-ai-dev", Rev: "1", SHA: strings.Repeat("a", 64), Bytes: 500, URL: "https://example.org/dev.pack"}}}, nil
	}, confirm: func(ctx context.Context, code string, _ personal.Report, revoke func()) bool {
		codes <- code
		if !allow.Load() {
			return false
		}
		revokes <- revoke
		return true
	}}
	loop.svc.mu.Unlock()
	phone := loop.joinPhone(t, "one", "a")
	phone.wait(t, 1, "a", "")
	messages, frames := attachIMEClient(phone)

	if got := requestIME(t, loop.ctx, phone, messages, imepack.Message{Type: "ime-meta", ID: 1, Format: 1, Base: 1}); got.Code != "denied" {
		t.Fatalf("expected denied when confirm hook rejects, got %+v", got)
	}
	if receive(t, loop.ctx, codes) != imepack.Code(phone.pc.RemoteDescription().SDP, phone.pc.LocalDescription().SDP) {
		t.Fatal("verification code mismatch on reject")
	}
	get := imepack.Message{Type: "ime-get", ID: 2, Source: source, Base: 1, Rev: "1"}
	if got := requestIME(t, loop.ctx, phone, messages, get); got.Code != "denied" {
		t.Fatalf("expected denied after rejected confirm, got %+v", got)
	}

	allow.Store(true)
	info := requestIME(t, loop.ctx, phone, messages, imepack.Message{Type: "ime-meta", ID: 3, Format: 1, Base: 1})
	if len(info.RecommendedPacks) != 1 || info.RecommendedPacks[0].ID != "tech-ai-dev" || info.Type != "ime-info" || info.Bytes != len(data) || receive(t, loop.ctx, codes) != imepack.Code(phone.pc.RemoteDescription().SDP, phone.pc.LocalDescription().SDP) {
		t.Fatal(info)
	}
	get.ID = 4
	get.SHA = info.SHA
	if requestIME(t, loop.ctx, phone, messages, get).Type != "ime-end" {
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
	if requestIME(t, loop.ctx, phone, messages, get).Code != "denied" {
		t.Fatal("revoked")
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

type imeBackend struct {
	testCompute
	calls atomic.Int32
}

func (b *imeBackend) LearnIME(_ context.Context, entries []domain.IMELearnEntry) error {
	if len(entries) != 1 || entries[0].Text != "爬山" {
		return domain.ErrInvalidConfig
	}
	b.calls.Add(1)
	return nil
}

func TestIMELearnControl(t *testing.T) {
	loop := newLoopbackWithKeepalive(t, 25*time.Second)
	backend := &imeBackend{}
	loop.svc.SetCompute(backend)
	data, err := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("ab", 16)
	loop.svc.mu.Lock()
	loop.svc.ime = &imeProvider{snapshot: func() (string, []byte, personal.Report, error) { return source, data, personal.Report{}, nil }}
	loop.svc.mu.Unlock()
	phone := loop.joinPhone(t, "one", "a")
	phone.wait(t, 1, "a", "")
	messages, _ := attachIMEClient(phone)
	send := func(id int, text string) imepack.Message {
		body, _ := json.Marshal(map[string]any{"type": "ime-learn", "id": id, "source": source, "entries": []domain.IMELearnEntry{{Text: text, Count: 2, LastUsedAt: 1}}})
		phone.send(t, string(body))
		return receive(t, loop.ctx, messages)
	}
	if got := send(1, "爬山"); got.Code != "denied" {
		t.Fatal(got)
	}
	info := requestIME(t, loop.ctx, phone, messages, imepack.Message{Type: "ime-meta", ID: 2, Format: 1, Base: 1})
	if info.Code != domain.IMELearnCapability {
		t.Fatal(info)
	}
	if got := send(3, "山"); got.Code != "invalid" {
		t.Fatal(got)
	}
	if got := send(4, "爬山"); got.Type != "ime-learned" || got.ID != 4 || got.Source != source {
		t.Fatal(got)
	}
	loop.svc.mu.Lock()
	loop.svc.access.find("a").Status = Blocked
	loop.svc.mu.Unlock()
	if got := send(5, "爬山"); got.Code != "denied" || backend.calls.Load() != 1 {
		t.Fatal(got)
	}
}

func TestIMENotifyUpdatedDebouncedPush(t *testing.T) {
	loop := newLoopbackWithKeepalive(t, 25*time.Second)
	data, err := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("ab", 16)
	var snapCalls atomic.Int32
	loop.svc.mu.Lock()
	loop.svc.ime = &imeProvider{snapshot: func() (string, []byte, personal.Report, error) {
		snapCalls.Add(1)
		return source, data, personal.Report{}, nil
	}}
	loop.svc.mu.Unlock()

	rawDomains, err := importer.NewUserDomainStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rawDomains.SetOnChange(loop.svc.NotifyIMEUpdated)
	loop.svc.SetIMEUserDomainsStore(rawDomains)

	phone := loop.joinPhone(t, "one", "a")
	phone.wait(t, 1, "a", "")
	messages, _ := attachIMEClient(phone)

	// Before ime-meta authorization, NotifyIMEUpdated must NOT send a push frame.
	loop.svc.NotifyIMEUpdated()
	select {
	case msg := <-messages:
		t.Fatalf("unexpected push before ime-meta auth: %+v", msg)
	case <-time.After(450 * time.Millisecond):
	}

	// Authorize IME via ime-meta.
	info := requestIME(t, loop.ctx, phone, messages, imepack.Message{Type: "ime-meta", ID: 1, Format: 1, Base: 1})
	if info.Type != "ime-info" || info.DomainsRev != "empty" {
		t.Fatalf("unexpected ime-info: %+v", info)
	}
	callsBefore := snapCalls.Load()

	// Burst 5 rapid NotifyIMEUpdated calls -> debounced (300ms) into a single snapshot + push.
	for range 5 {
		loop.svc.NotifyIMEUpdated()
		time.Sleep(20 * time.Millisecond)
	}

	pushed := receive(t, loop.ctx, messages)
	if pushed.Type != "ime-updated" || pushed.ID != 0 || pushed.Source != source || pushed.Rev != info.Rev || pushed.DomainsRev != "empty" {
		t.Fatalf("unexpected ime-updated push: %+v", pushed)
	}
	// Ensure no duplicate second push fires.
	select {
	case extra := <-messages:
		t.Fatalf("expected coalesced single push, got extra: %+v", extra)
	case <-time.After(450 * time.Millisecond):
	}
	if gotCalls := snapCalls.Load() - callsBefore; gotCalls != 1 {
		t.Fatalf("expected 1 coalesced snapshot call, got %d", gotCalls)
	}

	// Importing a user domain triggers SetOnChange -> NotifyIMEUpdated with updated domainsRev.
	txtPath := filepath.Join(t.TempDir(), "bio.txt")
	if err := os.WriteFile(txtPath, []byte("线粒体\txian li ti\t5000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rawDomains.Import(txtPath); err != nil {
		t.Fatal(err)
	}
	pushed2 := receive(t, loop.ctx, messages)
	if pushed2.Type != "ime-updated" || pushed2.ID != 0 || pushed2.Source != source || !strings.HasPrefix(pushed2.DomainsRev, "u-") {
		t.Fatalf("unexpected domain update push: %+v", pushed2)
	}
}
