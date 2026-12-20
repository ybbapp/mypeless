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

	"github.com/ybbapp/mypeless/internal/imepack"
)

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
