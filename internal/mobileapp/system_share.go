package mobileapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

type shareFile struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	MIME   string `json:"mime"`
	Size   int64  `json:"size"`
	Image  *bool  `json:"isImage"`
	digest [32]byte
}

type shareBatch struct {
	Version int         `json:"version"`
	ID      string      `json:"batchId"`
	Created int64       `json:"createdAtMs"`
	Text    string      `json:"text"`
	Files   []shareFile `json:"files"`
	root    string
}

func (b shareBatch) count() int { return max(1, len(b.Files)) }

var errInvalidShare = errors.New("invalid share")

// The plugin owns the root. Open each component relative to a pinned directory,
// then compare the opened inode to lstat before reading any bytes.
func (b shareBatch) readFile(f shareFile) ([]byte, error) {
	root, err := os.OpenRoot(b.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(b.ID)
	if err != nil || !info.IsDir() {
		return nil, errInvalidShare
	}
	dir, err := root.OpenRoot(b.ID)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	before, err := dir.Lstat(f.Path)
	if err != nil || !before.Mode().IsRegular() {
		return nil, errInvalidShare
	}
	file, err := dir.Open(f.Path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !os.SameFile(before, stat) || stat.Size() != f.Size {
		return nil, errInvalidShare
	}
	// Stat_t.Nlink differs across mobile OSes and is absent on Windows.
	links := reflect.Indirect(reflect.ValueOf(stat.Sys())).FieldByName("Nlink")
	if !links.IsValid() || !links.CanUint() || links.Uint() != 1 {
		return nil, errInvalidShare
	}
	data, err := io.ReadAll(io.LimitReader(file, f.Size+1))
	if err != nil || int64(len(data)) != f.Size {
		return nil, errInvalidShare
	}
	return data, nil
}

func shareName(raw string) string {
	name := filepath.Base(strings.ReplaceAll(raw, "\\", "/"))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == ':' || r == '/' {
			return -1
		}
		return r
	}, name))
	if name == "." || name == ".." {
		return ""
	}
	if name == "" {
		name = "attachment"
	}
	ext := filepath.Ext(name)
	if len(ext) > 16 {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for len(stem)+len(ext) > 180 {
		_, n := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-n]
	}
	return stem + ext
}

func (f *shareFile) classify(data []byte) {
	kind := http.DetectContentType(data)
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		switch string(data[8:12]) {
		case "heic", "heix":
			kind = "image/heic"
		case "mif1":
			kind = "image/heif"
		}
	}
	extKind := mime.TypeByExtension(filepath.Ext(f.Name))
	if *f.Image || strings.HasPrefix(kind, "image/") || strings.HasPrefix(f.MIME, "image/") || strings.HasPrefix(extKind, "image/") {
		*f.Image = strings.HasPrefix(kind, "image/") && kind == f.MIME && (extKind == "" || extKind == kind)
		if !*f.Image {
			f.MIME = "application/octet-stream"
			f.Name = shareName(strings.TrimSuffix(f.Name, filepath.Ext(f.Name)) + ".bin")
		}
	}
	f.digest = sha256.Sum256(data)
}

func decodeShare(root string, raw json.RawMessage) (shareBatch, string) {
	b := shareBatch{root: root}
	var keys map[string]json.RawMessage
	if len(raw) > 512<<10 || jsonv2.Unmarshal(raw, &keys) != nil {
		return b, "invalid"
	}
	_ = json.Unmarshal(keys["batchId"], &b.ID)
	if !domain.ValidShareID(b.ID) || !filepath.IsAbs(root) || jsonv2.Unmarshal(raw, &b, jsonv2.RejectUnknownMembers(true)) != nil || b.Version != 1 || b.Created <= 0 || b.Created > time.Now().Add(5*time.Minute).UnixMilli() {
		return b, "invalid"
	}
	if time.Since(time.UnixMilli(b.Created)) >= 24*time.Hour {
		return b, "expired"
	}
	if keys["text"] != nil {
		if keys["files"] != nil {
			return b, "mixed_content"
		}
		if len(b.Text) > 65536 {
			return b, "too_large"
		}
		if scheme, _, ok := strings.Cut(strings.TrimSpace(b.Text), "://"); ok && !strings.ContainsAny(scheme, " /\n\t") {
			u, err := url.Parse(strings.TrimSpace(b.Text))
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return b, "invalid"
			}
		}
		if strings.TrimSpace(b.Text) == "" || strings.ContainsRune(b.Text, 0) {
			return b, "invalid"
		}
		return b, ""
	}
	if len(b.Files) == 0 {
		return b, "empty"
	}
	if len(b.Files) > maxBatchFiles {
		return b, "too_many"
	}
	seen := map[string]bool{}
	var total int64
	for i := range b.Files {
		f := &b.Files[i]
		p := f.Path
		if len(p) != 6 || p[0] != '0' || p[1] < '1' || p[1] > '9' || p[2:] != ".bin" || seen[p] || f.Size < 1 || f.Image == nil || f.Name == "" || utf8.RuneCountInString(f.Name) > 180 || len(f.MIME) < 3 || len(f.MIME) > 127 {
			return b, "invalid"
		}
		seen[p] = true
		total += f.Size
		if total > maxBatchTotalBytes || f.Size > maxDropFileBytes {
			return b, "too_large"
		}
		kind, _, err := mime.ParseMediaType(f.MIME)
		f.MIME = kind
		f.Name = shareName(f.Name)
		if err != nil || !strings.Contains(kind, "/") || f.Name == "" {
			return b, "invalid"
		}
		data, err := b.readFile(*f)
		if err != nil {
			return b, "unreadable"
		}
		f.classify(data)
	}
	return b, ""
}

type shareJob struct {
	batch                         shareBatch
	attempted, expanded, scanning bool
	target, phase, reason         string
	generation, confirmed         int
	peer                          *client
	requested, ownDial, marked    bool
	transfer                      string
	cancel                        context.CancelFunc
	worker                        chan struct{}
	timer                         *time.Timer
}

type shareInbox struct {
	foreground                          bool
	queue                               []*shareJob
	seen                                map[string]bool
	pulling, dirty, closed, remoteState bool
	events                              []shareEnvelope
	startup                             func()
	call                                func(context.Context, string, any, any) error
}

type shareEnvelope struct {
	Root         string
	Batch        json.RawMessage
	Batches      []json.RawMessage
	AttemptedIDs []string
}

func (a *app) share() *shareJob {
	if len(a.shares.queue) == 0 {
		return nil
	}
	return a.shares.queue[0]
}

func (a *app) shareBusy() bool {
	v := a.voiceControls()
	return v.recording || v.starting || v.busy || a.stopTransfer != nil || a.isPickingAttachment() || len(a.dropQueue) > 0
}

func (a *app) shareVisible() bool {
	j := a.share()
	return j != nil && !j.scanning && (j.phase != "" || !a.shareBusy())
}

func (a *app) shareStartup() {
	s := &a.shares
	start := s.startup
	s.startup = nil
	if start != nil && !s.closed && a.share() == nil && !a.connecting && !a.connected && !a.userDisconnected {
		start()
	}
}

func (a *app) listenShares(start func()) func() {
	plugin := mygo.Native("remoteinput")
	s := &a.shares
	s.call = plugin.Call
	s.startup = start
	off := plugin.On("system-share", func(raw []byte) {
		var e shareEnvelope
		if json.Unmarshal(raw, &e) == nil {
			s.events = append(s.events, e)
		}
		a.pullShares()
	})
	offErr := plugin.On("system-share-error", func(raw []byte) {
		var e struct{ BatchID, Code string }
		_ = json.Unmarshal(raw, &e)
		switch e.Code {
		case "too_large", "too_many", "empty", "unreadable", "no_space", "expired", "mixed_content", "invalid", "no_group":
		default:
			e.Code = "invalid"
		}
		j := &shareJob{reason: e.Code, phase: "done"}
		if domain.ValidShareID(e.BatchID) {
			j.batch.ID = e.BatchID
		}
		a.queueShare(j)
	})
	a.pullShares()
	time.AfterFunc(800*time.Millisecond, func() { a.window.Update(a.shareStartup) })
	return func() { s.closed = true; off(); offErr() }
}

func (a *app) queueShare(j *shareJob) {
	s := &a.shares
	id := j.batch.ID
	if s.closed {
		return
	}
	if id != "" {
		if s.seen == nil {
			s.seen = map[string]bool{}
		}
		if s.seen[id] {
			for _, old := range s.queue {
				if old.batch.ID == id && j.attempted && !old.attempted && old.phase == "" {
					old.attempted = true
					a.refresh()
				}
			}
			return
		}
		s.seen[id] = true
	}
	s.queue = append(s.queue, j)
	if a.retry != nil {
		a.retry.Stop()
		a.retry = nil
	}
	if j.reason != "" && domain.ValidShareID(id) {
		outcome := "failed"
		if j.reason == "expired" {
			outcome = "expired"
		}
		a.cleanupShare(j, outcome)
	}
	if a.shareVisible() {
		a.dismissKeyboard()
	}
	a.refresh()
}

func (a *app) pullShares() {
	s := &a.shares
	if s.closed || s.call == nil {
		return
	}
	if s.pulling {
		s.dirty = true
		return
	}
	s.pulling = true
	seen := make(map[string]bool, len(s.seen))
	for id := range s.seen {
		seen[id] = true
	}
	events := s.events
	s.events = nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var pull shareEnvelope
		err := s.call(ctx, "consumePendingShare", struct{}{}, &pull)
		var jobs []*shareJob
		add := func(root string, raw json.RawMessage) {
			var header struct{ BatchID string }
			if json.Unmarshal(raw, &header) == nil && domain.ValidShareID(header.BatchID) {
				if seen[header.BatchID] {
					return
				}
				seen[header.BatchID] = true
			}
			b, why := decodeShare(root, raw)
			j := &shareJob{batch: b, attempted: err != nil || slices.Contains(pull.AttemptedIDs, b.ID), reason: why}
			if why != "" {
				j.phase = "done"
			}
			jobs = append(jobs, j)
		}
		if err == nil {
			for _, raw := range pull.Batches {
				add(pull.Root, raw)
			}
		}
		for _, e := range events {
			add(e.Root, e.Batch)
		}
		slices.SortStableFunc(jobs, func(x, y *shareJob) int {
			if x.batch.Created < y.batch.Created {
				return -1
			}
			if x.batch.Created > y.batch.Created {
				return 1
			}
			return strings.Compare(x.batch.ID, y.batch.ID)
		})
		a.dispatchTransferUI(func() {
			s.pulling = false
			for _, j := range jobs {
				a.queueShare(j)
			}
			if !s.closed {
				for _, j := range s.queue {
					if j.phase == "" && !j.attempted && slices.Contains(pull.AttemptedIDs, j.batch.ID) {
						j.attempted = true
						a.refresh()
					}
				}
			}
			if s.dirty {
				s.dirty = false
				a.pullShares()
			} else {
				a.shareStartup()
				if s.foreground && !s.closed && !a.backgrounded {
					s.foreground = false
					a.handleForegroundHostsAndReconnect(a.dial)
				}
			}
		})
	}()
}

func (a *app) shareURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "mypeless-remote") || !strings.EqualFold(u.Hostname(), "share") {
		return false
	}
	a.pullShares()
	return true
}

func (s *shareInbox) rpc(method string, args map[string]string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var res struct{ OK bool }
	return s.call != nil && s.call(ctx, method, args, &res) == nil && res.OK
}

func (a *app) cleanupShare(j *shareJob, outcome string) {
	id, done := j.batch.ID, j.worker
	if a.shares.call == nil || !domain.ValidShareID(id) {
		return
	}
	go func() {
		if done != nil {
			<-done
		}
		for i := range 3 {
			if a.shares.rpc("finishPendingShare", map[string]string{"batchId": id, "outcome": outcome}) {
				return
			}
			time.Sleep(time.Second << i)
		}
	}()
}

func (j *shareJob) active() bool { return j != nil && j.phase != "" && j.phase != "done" }

func (a *app) finishShare(outcome, reason string) {
	j := a.share()
	if j == nil || j.phase == "done" {
		return
	}
	if j.requested && a.control.IsRequester && j.peer == a.peer && a.connected {
		a.requestControl(a.now())
	}
	if j.cancel != nil {
		j.cancel()
	}
	if j.timer != nil {
		j.timer.Stop()
		j.timer = nil
	}
	if j.transfer != "" && reason != "rejected" && reason != "attached" {
		reason = "unknown"
	}
	j.phase, j.reason = "done", reason
	a.cleanupShare(j, outcome)
	if j.ownDial && j.generation == a.generation && (!a.connected || a.reconnecting) && (a.connecting || a.reconnecting) {
		a.disconnect()
	}
	a.refresh()
}

func (a *app) interruptShare() {
	if a.share().active() {
		a.finishShare("failed", "interrupted")
	}
}

func (a *app) dismissShare() {
	j := a.share()
	if j == nil {
		return
	}
	if j.phase != "done" {
		a.finishShare("cancelled", "cancelled")
		if j.transfer != "" || j.confirmed > 0 {
			return
		}
	}
	a.shares.queue[0] = nil
	a.shares.queue = a.shares.queue[1:]
	if a.share() == nil && a.reconnecting && a.retry == nil && !a.backgrounded && !a.userDisconnected {
		a.dial()
	}
	a.refresh()
}

func (a *app) shareTimeout(j *shareJob, d time.Duration) {
	if j.timer != nil {
		j.timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(d, func() {
		a.dispatchTransferUI(func() {
			if a.share() == j && j.timer == timer && j.active() {
				a.finishShare("failed", "timeout")
			}
		})
	})
	j.timer = timer
}

func (a *app) confirmShare(link string) {
	j := a.share()
	if j == nil || j.phase != "" || a.backgrounded || a.shareBusy() || !slices.Contains(a.recent, link) {
		return
	}
	room, err := parsePairing(link)
	if err != nil {
		return
	}
	if time.Since(time.UnixMilli(j.batch.Created)) >= 24*time.Hour {
		a.finishShare("expired", "expired")
		return
	}
	j.target = room.canonicalLink()
	j.ownDial = !room.sameRoom(a.room) || a.reconnecting || (!a.connected && !a.connecting)
	if j.ownDial {
		a.openPairing(link)
	}
	j.generation, j.phase = a.generation, "connecting"
	a.shareTimeout(j, 30*time.Second)
	a.advanceShare()
	a.refresh()
}

func (a *app) advanceShare() {
	j := a.share()
	if !j.active() {
		return
	}
	if a.backgrounded || a.generation != j.generation || a.currentRoomLink() != j.target || a.reconnecting || j.peer != nil && j.peer != a.peer || a.shareBusy() {
		a.interruptShare()
		return
	}
	if !a.connected || a.peer == nil {
		if j.peer != nil {
			a.interruptShare()
		}
		return
	}
	if j.peer == nil {
		j.peer = a.peer
		j.phase = "waiting"
		a.shareTimeout(j, time.Minute)
		a.refresh()
	}
	if a.info.Type == "host-info" && !slices.Contains(a.info.Caps, domain.ShareFocusCapability) {
		a.finishShare("failed", "upgrade")
		return
	}
	if a.control.Type == "control-state" && !a.control.IsController && !a.control.IsRequester && !j.requested && j.phase == "waiting" {
		j.requested = true
		a.requestControl(a.now())
	}
	open := func(dc *webrtc.DataChannel) bool { return dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen }
	ready := a.control.Type == "control-state" && a.control.IsController && a.shares.remoteState && a.remoteEnabled && a.remoteAccessibility && a.info.Type == "host-info" && open(j.peer.control) && open(j.peer.file)
	if !ready {
		if j.phase != "waiting" {
			a.interruptShare()
		}
		return
	}
	if j.transfer != "" || j.phase == "marking" {
		return
	}
	if !j.marked {
		j.phase = "marking"
		a.refresh()
		done := make(chan struct{})
		j.worker = done
		go func() {
			ok := a.shares.rpc("markShareAttempt", map[string]string{"batchId": j.batch.ID})
			close(done)
			a.dispatchTransferUI(func() {
				if a.share() != j || j.phase != "marking" {
					return
				}
				if !ok {
					a.finishShare("failed", "unreadable")
					return
				}
				j.marked = true
				j.phase = "sending"
				a.advanceShare()
			})
		}()
		return
	}
	a.sendShareItem(j)
}

func sendShareText(ctx context.Context, send func(string) error, id string, b shareBatch) error {
	runes := []rune(b.Text)
	count := (len(runes) + 511) / 512
	for i := range count {
		// Leave room in the peer's 60 commands/s budget for session traffic.
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(25 * time.Millisecond):
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		frame, _ := json.Marshal(map[string]any{"type": "share-text", "id": id, "batchId": b.ID, "index": i, "count": count, "text": string(runes[i*512 : min(len(runes), (i+1)*512)])})
		if err := send(string(frame)); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) sendShareItem(j *shareJob) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	id, peer, b, i := rand.Text(), j.peer, j.batch, j.confirmed
	done := make(chan struct{})
	j.transfer, j.cancel, j.worker = id, cancel, done
	a.shareTimeout(j, 90*time.Second)
	a.refresh()
	go func() {
		var err error
		if b.Text != "" {
			err = sendShareText(ctx, peer.control.SendText, id, b)
		} else {
			f := b.Files[i]
			data, e := b.readFile(f)
			if e != nil || sha256.Sum256(data) != f.digest {
				err = errInvalidShare
			} else {
				err = sendFileFrames(ctx, peer.file, id, f.Name, data, f.MIME, b.ID, i, len(b.Files))
			}
		}
		close(done)
		if err != nil {
			a.dispatchTransferUI(func() {
				if a.share() == j && j.active() && j.transfer == id {
					if errors.Is(err, errInvalidShare) {
						j.transfer = ""
						a.finishShare("failed", "unreadable")
					} else {
						a.interruptShare()
					}
				}
			})
		}
	}()
}

func (a *app) shareResult(m event) {
	j := a.share()
	if !j.active() || j.transfer == "" || m.ID != j.transfer || j.peer != a.peer || j.generation != a.generation || a.currentRoomLink() != j.target || (m.Type == "share-result") != (j.batch.Text != "") {
		return
	}
	j.cancel()
	if m.AttachedVisual {
		a.finishShare("failed", "attached")
		return
	}
	if !m.OK {
		a.finishShare("failed", "rejected")
		return
	}
	j.confirmed++
	j.transfer = ""
	if j.confirmed == j.batch.count() {
		a.finishShare("sent", "sent")
		return
	}
	a.advanceShare()
}
