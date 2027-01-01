package mobileapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const shareTestID = "163abe3e-118f-4000-9000-123456789abc"
const shareLink = "https://example.org/m#123456789abcdef0123456789abcdef0"

func shareFixture() shareBatch {
	return shareBatch{ID: shareTestID, Version: 1, Created: time.Now().UnixMilli(), Text: "a\nb"}
}

func TestSystemShareValidate(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, shareTestID)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "01.bin")
	if err := os.WriteFile(name, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf(`{"version":1,"batchId":%q,"createdAtMs":%d,"files":[{"path":"01.bin","name":"../image.jpg","mime":"image/jpeg","size":3,"isImage":true}]}`, shareTestID, time.Now().UnixMilli())
	decode := func(v string) string { _, why := decodeShare(root, []byte(v)); return why }
	b, why := decodeShare(root, []byte(raw))
	if why != "" || b.Files[0].Name != "image.bin" || *b.Files[0].Image {
		t.Fatal(b, why)
	}
	for _, bad := range []string{strings.Replace(raw, "01.bin", "../bin", 1), strings.Replace(raw, "\"files\"", "\"text\":\"\",\"files\"", 1), strings.Replace(raw, "\"size\":3", "\"size\":2", 1)} {
		if decode(bad) == "" {
			t.Fatal(bad)
		}
	}
	if err := os.Link(name, name+"2"); err != nil {
		t.Fatal(err)
	}
	if decode(raw) == "" {
		t.Fatal("hardlink accepted")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(name+"2", name); err != nil {
		t.Fatal(err)
	}
	if decode(raw) == "" {
		t.Fatal("symlink accepted")
	}
}

func TestSystemShareSingleFlightAndTombstone(t *testing.T) {
	a := newApp(nil, nil)
	posts := make(chan func(), 4)
	a.transferState().dispatchUI = func(f func()) { posts <- f }
	raw := json.RawMessage(fmt.Sprintf(`{"version":1,"batchId":%q,"createdAtMs":%d,"text":"hello"}`, shareTestID, time.Now().UnixMilli()))
	pulls := 0
	a.shares.call = func(ctx context.Context, method string, args, reply any) error {
		if method == "consumePendingShare" {
			pulls++
			*reply.(*shareEnvelope) = shareEnvelope{Root: "/tmp", Batches: []json.RawMessage{raw}, AttemptedIDs: []string{shareTestID}}
		}
		return nil
	}
	a.pullShares()
	a.handleOpenURL("mypeless-remote://share?id="+shareTestID, nil)
	a.pullShares()
	next := func() {
		select {
		case f := <-posts:
			f()
		case <-time.After(time.Second):
			t.Fatal("no UI callback")
		}
	}
	next()
	if len(a.shares.queue) != 1 || !a.share().attempted || a.connecting {
		t.Fatal("expected one manual reconfirmation")
	}
	a.dismissShare()
	next()
	if a.share() != nil || pulls != 2 {
		t.Fatal("late pull revived batch", pulls)
	}
}

func TestSystemShareWrongPeer(t *testing.T) {
	a := newApp(nil, nil)
	a.room, _ = parsePairing(shareLink)
	a.connected = true
	a.peer = &client{}
	j := &shareJob{batch: shareFixture(), phase: "sending", peer: &client{}, target: shareLink, transfer: "id"}
	a.shares.queue = []*shareJob{j}
	a.receive(event{Type: "share-result", ID: "id", OK: true})
	if j.confirmed != 0 || j.reason != "unknown" {
		t.Fatal(j)
	}
}

func TestSystemShareTextFrames(t *testing.T) {
	b := shareFixture()
	b.Text = strings.Repeat("你", 512) + "\n"
	var got string
	err := sendShareText(context.Background(), func(raw string) error {
		var f struct {
			Index, Count int
			Text         string
		}
		if json.Unmarshal([]byte(raw), &f) != nil || f.Count != 2 || len([]rune(f.Text)) > 512 {
			t.Fatal(raw)
		}
		got += f.Text
		return nil
	}, "id", b)
	if err != nil || got != b.Text {
		t.Fatal(err)
	}
}

func TestSystemShareConfirmationIsolation(t *testing.T) {
	a := newApp(nil, nil)
	a.recent = []string{shareLink}
	a.room, _ = parsePairing(shareLink)
	a.connected = true
	a.peer = &client{}
	j := &shareJob{batch: shareFixture()}
	a.shares.queue = []*shareJob{j}
	a.confirmShare(shareLink)
	timer := j.timer
	a.confirmShare(shareLink)
	if j.phase != "waiting" || timer == nil || timer != j.timer || j.marked || j.peer != a.peer {
		t.Fatal("optimistic control or duplicate confirmation")
	}
	a.info = event{Type: "host-info"}
	a.advanceShare()
	if j.reason != "upgrade" || j.marked {
		t.Fatal("old host must fail closed")
	}
}

func TestSystemSharePartialReceipt(t *testing.T) {
	a := newApp(nil, nil)
	a.room, _ = parsePairing(shareLink)
	a.connected = true
	a.peer = &client{}
	j := &shareJob{batch: shareBatch{Files: make([]shareFile, 4)}, phase: "sending", target: shareLink, peer: a.peer, marked: true, confirmed: 2, transfer: "third", cancel: func() {}}
	a.shares.queue = []*shareJob{j}
	a.shareResult(event{Type: "file-result", ID: "second", OK: true})
	if j.phase != "sending" {
		t.Fatal("stale receipt")
	}
	a.shareResult(event{Type: "file-result", ID: "third", OK: true, AttachedVisual: true})
	if j.reason != "attached" || j.confirmed != 2 || j.phase != "done" {
		t.Fatal("dictation receipt counted as focus paste")
	}
}
