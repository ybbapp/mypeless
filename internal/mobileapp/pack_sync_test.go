package mobileapp

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
)

func TestAutoSyncOnConnectAndIncrementalUpdate(t *testing.T) {
	data1, err := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if err != nil {
		t.Fatal(err)
	}
	pack1, err := imepack.Parse(data1)
	if err != nil {
		t.Fatal(err)
	}
	data2, err := imepack.Encode(true, 2, pack1.Words)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("ab", 16)
	sha1 := hex.EncodeToString(data1[64:96])
	sha2 := hex.EncodeToString(data2[64:96])

	state := packState{Epoch: "0", Rev: "0"}
	var stored packBinding
	var status string
	var writes []map[string]any
	h := packSync{
		save:   func(b packBinding) error { stored = b; return nil },
		status: func(s string) { status = s },
		call: func(_ context.Context, method string, in, out any) error {
			args := in.(map[string]any)
			switch method {
			case "imePackState":
				*out.(*packState) = state
			case "applyIMEPack":
				writes = append(writes, args)
				switch args["op"] {
				case "select":
					state = packState{Source: args["source"].(string), Epoch: args["epoch"].(string), Rev: "0"}
				case "install":
					state.Base = 1
					state.Rev = args["rev"].(string)
					state.SHA = args["sha"].(string)
				case "remove":
					state = packState{Epoch: args["epoch"].(string), Rev: "0"}
				default:
					t.Fatal(args)
				}
			default:
				t.Fatal(method)
			}
			return nil
		},
	}

	var sent imepack.Message
	send := func(s string) error { return json.Unmarshal([]byte(s), &sent) }
	deliver := func(p *packLink, m imepack.Message) { m.ID = h.id; h.handle(packJob{peer: p, msg: m}) }
	frame := func(p *packLink, id uint32, data []byte) {
		j, ok := packMessage(imepack.Frame(id, 0, data), false)
		if !ok {
			t.Fatal("frame")
		}
		j.peer = p
		h.handle(j)
	}

	// First connection with no prior binding and no verification code auto-syncs silently.
	firstPeer := &packLink{link: "A", send: send}
	h.handle(packJob{op: "refresh", peer: firstPeer})
	if sent.Type != "ime-meta" || sent.ID != 1 || status != "syncing" {
		t.Fatalf("expected auto ime-meta on first connect: sent=%+v status=%q", sent, status)
	}
	info1 := imepack.Message{Type: "ime-info", Source: source, Rev: "1", Base: 1, Format: 1, SHA: sha1, Bytes: len(data1)}
	deliver(firstPeer, info1)
	if sent.Type != "ime-get" || sent.ID != 2 || stored.Link != "A" || stored.Source != source || stored.Epoch != 1 {
		t.Fatalf("expected auto select + ime-get: sent=%+v stored=%+v", sent, stored)
	}
	frame(firstPeer, h.id, data1)
	deliver(firstPeer, imepack.Message{Type: "ime-end", Bytes: len(data1), SHA: sha1})
	if status != "synced" || state.Rev != "1" || len(writes) != 2 {
		t.Fatalf("expected installed rev 1: status=%q state=%+v writes=%d", status, state, len(writes))
	}

	// Reconnect with same revision skips download.
	reconnected := &packLink{link: "A", send: send}
	h.handle(packJob{op: "disconnect", peer: firstPeer})
	h.handle(packJob{op: "refresh", peer: reconnected})
	deliver(reconnected, info1)
	if status != "synced" || len(writes) != 2 {
		t.Fatalf("same revision should not rewrite pack: status=%q writes=%d", status, len(writes))
	}

	// Desktop revision bump pulls only the new pack without re-selecting.
	h.handle(packJob{op: "refresh", peer: reconnected})
	info2 := imepack.Message{Type: "ime-info", Source: source, Rev: "2", Base: 1, Format: 1, SHA: sha2, Bytes: len(data2)}
	deliver(reconnected, info2)
	if sent.Type != "ime-get" || sent.Rev != "2" || len(writes) != 2 {
		t.Fatalf("expected direct ime-get for rev 2: sent=%+v writes=%d", sent, len(writes))
	}
	frame(reconnected, h.id, data2)
	deliver(reconnected, imepack.Message{Type: "ime-end", Bytes: len(data2), SHA: sha2})
	if status != "synced" || state.Rev != "2" || len(writes) != 3 {
		t.Fatalf("expected rev 2 installed: status=%q state=%+v writes=%d", status, state, len(writes))
	}

	// Manual clear removes local pack and suppresses auto-refresh for the current peer
	// until manual Sync Now or a fresh reconnection.
	h.handle(packJob{op: "remove"})
	if stored.Link != "" || state.Source != "" || status != "" {
		t.Fatalf("expected cleared binding: stored=%+v state=%+v status=%q", stored, state, status)
	}
	h.handle(packJob{op: "refresh", peer: reconnected})
	if h.id != 0 {
		t.Fatal("auto-refresh should not immediately undo manual clear on the same peer")
	}
	h.handle(packJob{op: "select", peer: reconnected})
	if h.id == 0 || status != "syncing" {
		t.Fatalf("manual Sync Now should re-sync after clear: id=%d status=%q", h.id, status)
	}
	deliver(reconnected, imepack.Message{Type: "ime-error", Code: "denied"})
	if status != "denied" || h.id != 0 {
		t.Fatalf("legacy desktop denied should surface denied status: status=%q id=%d", status, h.id)
	}
}

func TestNativePackContract(t *testing.T) {
	data, e := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if e != nil {
		t.Fatal(e)
	}
	source := strings.Repeat("ab", 16)
	sha := hex.EncodeToString(data[64:96])
	state := packState{Epoch: "0", Rev: "0"}
	var stored packBinding
	var status string
	var writes []map[string]any
	fail := false
	h := packSync{save: func(b packBinding) error { stored = b; return nil }, status: func(s string) { status = s }, call: func(_ context.Context, method string, in, out any) error {
		args := in.(map[string]any)
		switch method {
		case "imePackState":
			if len(args) != 0 {
				t.Fatal(args)
			}
			*out.(*packState) = state
		case "applyIMEPack":
			writes = append(writes, args)
			if fail {
				return errors.New("storage")
			}
			switch args["op"] {
			case "select":
				state = packState{Source: args["source"].(string), Epoch: args["epoch"].(string), Rev: "0"}
			case "recommend":
				return nil
			case "install":
				state.Base = 1
				state.Rev = args["rev"].(string)
				state.SHA = args["sha"].(string)
			case "remove":
				state = packState{Epoch: args["epoch"].(string), Rev: "0"}
			default:
				t.Fatal(args)
			}
		default:
			t.Fatal(method)
		}
		return nil
	}}
	var sent imepack.Message
	send := func(s string) error { return json.Unmarshal([]byte(s), &sent) }
	a := &packLink{link: "A", code: "12345678", send: send}
	b := &packLink{link: "B", code: "87654321", send: send}
	if !h.read() {
		t.Fatal("startup")
	}
	h.start(a, true)
	if sent.Type != "ime-meta" || sent.ID != 1 || sent.Base != 1 || sent.Format != 1 {
		t.Fatal(sent)
	}
	info := imepack.Message{Type: "ime-info", ID: 1, Source: source, Rev: "1", Base: 1, Format: 1, SHA: sha, Bytes: len(data)}
	deliver := func(p *packLink, m imepack.Message) { m.ID = h.id; h.handle(packJob{peer: p, msg: m}) }
	deliver(a, info)
	if sent.Type != "ime-get" || sent.ID != 2 || stored.Link != "A" || !reflect.DeepEqual(writes[0], map[string]any{"op": "select", "epoch": "1", "source": source}) {
		t.Fatal(sent, stored, writes)
	}
	deliver(a, imepack.Message{Type: "ime-error", Code: "stale"})
	if sent.Type != "ime-meta" || sent.ID != 3 {
		t.Fatal(sent)
	}
	deliver(a, info)
	frame := func(p *packLink, id uint32, offset int, data []byte) {
		j, ok := packMessage(imepack.Frame(id, offset, data), false)
		if !ok {
			t.Fatal("frame")
		}
		j.peer = p
		h.handle(j)
	}
	frame(a, h.id, 1, data)
	if h.id != 0 || status != "failed" || len(writes) != 1 {
		t.Fatal("gap")
	}
	install := func() {
		h.start(a, false)
		deliver(a, info)
		frame(a, h.id, 0, data)
		deliver(a, imepack.Message{Type: "ime-end", Bytes: len(data), SHA: sha})
	}
	fail = true
	install()
	if h.installed.Rev != "0" || status != "failed" {
		t.Fatal("failed callback")
	}
	fail = false
	install()
	if status != "synced" || !reflect.DeepEqual(writes[2], map[string]any{"op": "install", "source": source, "epoch": "1", "rev": "1", "sha": sha, "base": 1, "data": base64.StdEncoding.EncodeToString(data)}) {
		t.Fatal(writes, status)
	}
	h.start(a, false)
	deliver(a, info)
	if status != "synced" || len(writes) != 3 {
		t.Fatal("same version")
	}
	info.RecommendedPacks = []imepack.Recommendation{{ID: "tech-ai-dev", Rev: "1", Bytes: 500, SHA: sha, URL: "https://example.org/dev.pack"}}
	h.start(a, false)
	deliver(a, info)
	if status != "synced" || len(writes) != 4 || !reflect.DeepEqual(writes[3], map[string]any{"op": "recommend", "epoch": "1", "source": source, "packs": info.RecommendedPacks}) {
		t.Fatal(writes, status)
	}
	info.RecommendedPacks = nil
	info.SHA = strings.Repeat("a", 64)
	h.start(a, false)
	deliver(a, info)
	if status != "failed" || h.id != 0 {
		t.Fatal("conflict")
	}
	state.Rev = "2"
	h.start(a, false)
	deliver(a, info)
	if status != "failed" || h.id != 0 {
		t.Fatal("rollback")
	}
	h.start(b, false)
	if h.id != 0 {
		t.Fatal("voice switch selected another source")
	}
	h.start(b, true)
	info.Source = strings.Repeat("cd", 16)
	deliver(b, info)
	late := h.id
	if stored.Link != "B" || stored.Epoch != 2 {
		t.Fatal(stored)
	}
	revoke := imepack.Message{Type: "ime-revoke", Source: info.Source}
	h.handle(packJob{peer: a, msg: revoke})
	if h.id == 0 {
		t.Fatal("foreign revoke")
	}
	h.handle(packJob{peer: b, msg: revoke})
	frame(b, late, 0, data)
	if stored.Link != "" || len(writes) != 6 || !reflect.DeepEqual(writes[5], map[string]any{"op": "remove", "source": info.Source, "epoch": "3"}) {
		t.Fatal(stored, writes)
	}
	h.start(a, true)
	h.deadline = time.Now().Add(-time.Second)
	deliver(a, info)
	if h.id != 0 || status != "" || len(writes) != 6 {
		t.Fatal("old peer timeout")
	}
	if _, ok := packMessage([]byte(`{"type":"caption"}`), true); ok {
		t.Fatal("caption diverted")
	}
}

func TestIMELearnAck(t *testing.T) {
	source := strings.Repeat("ab", 16)
	entry := domain.IMELearnEntry{Text: "爬山", Count: 2, LastUsedAt: 1}
	marks, sends := 0, 0
	peer := &packLink{link: "pc", send: func(data string) error {
		var msg struct {
			Type, Source string
			Entries      []domain.IMELearnEntry
		}
		if json.Unmarshal([]byte(data), &msg) != nil || msg.Type != "ime-learn" || msg.Source != source || len(msg.Entries) != 1 || msg.Entries[0] != entry {
			t.Fatal(data)
		}
		sends++
		return nil
	}}
	h := packSync{peer: peer, binding: packBinding{Link: "pc", Source: source}, status: func(s string) {
		if s != "synced" {
			t.Fatal(s)
		}
	}, call: func(_ context.Context, method string, in, out any) error {
		switch method {
		case "imeLearnPending":
			data, _ := json.Marshal(map[string]any{"entries": []domain.IMELearnEntry{entry}})
			return json.Unmarshal(data, out)
		case "imeLearnMark":
			if !reflect.DeepEqual(in, map[string]any{"entries": []domain.IMELearnEntry{entry}}) {
				t.Fatal(in)
			}
			marks++
		default:
			t.Fatal(method)
		}
		return nil
	}}
	info := imepack.Message{Source: source}
	h.synced(info)
	if sends != 0 {
		t.Fatal("legacy peer")
	}
	info.Code = domain.IMELearnCapability
	h.synced(info)
	h.handle(packJob{peer: peer, msg: imepack.Message{Type: "ime-error", ID: 1, Code: "unsupported"}})
	h.synced(info)
	ack := packJob{peer: peer, msg: imepack.Message{Type: "ime-learned", ID: 1, Source: source}}
	h.handle(ack)
	if sends != 2 || marks != 0 {
		t.Fatal(sends, marks)
	}
	ack.msg.ID = 2
	h.handle(ack)
	h.handle(ack)
	if marks != 1 {
		t.Fatal(marks)
	}
}

func TestIMEUpdatedLivePushAndIdempotency(t *testing.T) {
	data1, err := os.ReadFile("../../testdata/ime/personal-sample.pack")
	if err != nil {
		t.Fatal(err)
	}
	pack1, err := imepack.Parse(data1)
	if err != nil {
		t.Fatal(err)
	}
	data2, err := imepack.Encode(true, 2, pack1.Words)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("ab", 16)
	sha1 := hex.EncodeToString(data1[64:96])
	sha2 := hex.EncodeToString(data2[64:96])

	state := packState{Source: source, Epoch: "1", Rev: "1", SHA: sha1, Base: 1}
	domainSyncs := make(chan string, 8)
	var sentMsgs []imepack.Message
	var status string

	h := packSync{
		binding:   packBinding{Link: "A", Source: source, Epoch: 1},
		installed: state,
		save:      func(packBinding) error { return nil },
		status:    func(s string) { status = s },
		call: func(_ context.Context, method string, in, out any) error {
			args := in.(map[string]any)
			switch method {
			case "imePackState":
				*out.(*packState) = state
			case "applyIMEPack":
				if args["op"] == "install" {
					state.Rev = args["rev"].(string)
					state.SHA = args["sha"].(string)
					state.Base = 1
				}
			case "imeSyncUserDomains":
				domainSyncs <- args["domainsRev"].(string)
			default:
				t.Errorf("unexpected native call: %s", method)
			}
			return nil
		},
	}

	peerA := &packLink{link: "A", send: func(raw string) error {
		var m imepack.Message
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return err
		}
		sentMsgs = append(sentMsgs, m)
		return nil
	}}
	peerB := &packLink{link: "B", send: func(string) error { return nil }}
	h.peer = peerA

	// 1. Wire parsing via packMessage recognizes ime-updated (id: 0) with domainsRev.
	job, ok := packMessage([]byte(`{"type":"ime-updated","id":0,"source":"`+source+`","rev":"2","domainsRev":"u-rev-1"}`), true)
	if !ok || job.msg.Type != "ime-updated" || job.msg.ID != 0 || job.msg.Rev != "2" || job.msg.DomainsRev != "u-rev-1" {
		t.Fatalf("packMessage failed for ime-updated: ok=%v msg=%+v", ok, job.msg)
	}
	job.peer = peerA
	h.handle(job)

	// Should immediately trigger personal pack refresh (ime-meta) AND non-blocking imeSyncUserDomains.
	if len(sentMsgs) != 1 || sentMsgs[0].Type != "ime-meta" || status != "syncing" {
		t.Fatalf("expected immediate ime-meta on rev change: sent=%+v status=%q", sentMsgs, status)
	}
	select {
	case rev := <-domainSyncs:
		if rev != "u-rev-1" {
			t.Fatalf("expected domainsRev u-rev-1, got %q", rev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected non-blocking imeSyncUserDomains native call")
	}

	// Complete rev 2 installation.
	info2 := imepack.Message{Type: "ime-info", ID: h.id, Source: source, Rev: "2", Base: 1, Format: 1, SHA: sha2, Bytes: len(data2)}
	h.handle(packJob{peer: peerA, msg: info2})
	frameJob, ok := packMessage(imepack.Frame(h.id, 0, data2), false)
	if !ok {
		t.Fatal("frame")
	}
	frameJob.peer = peerA
	h.handle(frameJob)
	h.handle(packJob{peer: peerA, msg: imepack.Message{Type: "ime-end", ID: h.id, Bytes: len(data2), SHA: sha2}})
	if status != "synced" || h.installed.Rev != "2" {
		t.Fatalf("expected rev 2 synced: status=%q installed=%+v", status, h.installed)
	}

	// 2. Idempotency: duplicate ime-updated with unchanged rev & domainsRev is a complete no-op.
	sentBefore := len(sentMsgs)
	h.handle(packJob{peer: peerA, msg: imepack.Message{Type: "ime-updated", ID: 0, Source: source, Rev: "2", DomainsRev: "u-rev-1"}})
	if len(sentMsgs) != sentBefore || h.id != 0 {
		t.Fatalf("unchanged rev should not trigger refresh: sentBefore=%d sentNow=%d id=%d", sentBefore, len(sentMsgs), h.id)
	}
	select {
	case rev := <-domainSyncs:
		t.Fatalf("unchanged domainsRev should not trigger imeSyncUserDomains, got %q", rev)
	case <-time.After(50 * time.Millisecond):
	}

	// 3. Domain-only update (rev unchanged, domainsRev changed) calls imeSyncUserDomains without ime-meta.
	h.handle(packJob{peer: peerA, msg: imepack.Message{Type: "ime-updated", ID: 0, Source: source, Rev: "2", DomainsRev: "u-rev-2"}})
	if len(sentMsgs) != sentBefore || h.id != 0 {
		t.Fatalf("domain-only push should not trigger ime-meta: sent=%d id=%d", len(sentMsgs), h.id)
	}
	select {
	case rev := <-domainSyncs:
		if rev != "u-rev-2" {
			t.Fatalf("expected domainsRev u-rev-2, got %q", rev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected imeSyncUserDomains for u-rev-2")
	}

	// 4. Foreign source or wrong peer is strictly ignored.
	h.handle(packJob{peer: peerA, msg: imepack.Message{Type: "ime-updated", ID: 0, Source: strings.Repeat("cd", 16), Rev: "3", DomainsRev: "u-rev-3"}})
	h.handle(packJob{peer: peerB, msg: imepack.Message{Type: "ime-updated", ID: 0, Source: source, Rev: "3", DomainsRev: "u-rev-3"}})
	if len(sentMsgs) != sentBefore || h.id != 0 {
		t.Fatalf("foreign ime-updated should be ignored: sent=%d id=%d", len(sentMsgs), h.id)
	}
	select {
	case rev := <-domainSyncs:
		t.Fatalf("foreign ime-updated should not call imeSyncUserDomains, got %q", rev)
	case <-time.After(50 * time.Millisecond):
	}

	// 5. Disconnect resets lastDomainsRev so reconnecting can sync fresh domain state.
	h.handle(packJob{op: "disconnect", peer: peerA})
	if h.lastDomainsRev != "" {
		t.Fatalf("expected lastDomainsRev cleared on disconnect, got %q", h.lastDomainsRev)
	}
}
