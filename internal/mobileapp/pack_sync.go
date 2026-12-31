package mobileapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
)

type packState struct {
	Source, Epoch, Rev, SHA string
	Base                    int
}

type packBinding struct {
	Link, Source string
	Epoch        uint64
}

type packLink struct {
	link, code string
	send       func(string) error
	next       uint32
}

type packJob struct {
	op, link string
	peer     *packLink
	msg      imepack.Message
	frame    []byte
}

// One worker owns the transfer, source binding, and all native writes.
type packSync struct {
	call              func(context.Context, string, any, any) error
	save              func(packBinding) error
	status            func(string)
	binding           packBinding
	installed         packState
	peer              *packLink
	suppressed        *packLink
	id                uint32
	info              imepack.Message
	data              []byte
	deadline          time.Time
	explicit, retried bool
	uploadID          uint32
	pending           []domain.IMELearnEntry
	lastDomainsRev    string
	pendingRefresh    bool
}

func (h *packSync) Refresh(explicit bool) {
	h.start(h.peer, explicit)
}

func (h *packSync) syncUserDomains(domainsRev string) {
	if h.call == nil {
		return
	}
	call := h.call
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), imepack.Idle)
		defer cancel()
		_ = call(ctx, "imeSyncUserDomains", map[string]any{"domainsRev": domainsRev}, nil)
	}()
}

func (h *packSync) handleUpdated(peer *packLink, m imepack.Message) {
	if peer == nil || m.Source == "" {
		return
	}
	if h.binding.Source != "" && (m.Source != h.binding.Source || peer.link != h.binding.Link) {
		return
	}
	if h.binding.Link != "" && peer.link != h.binding.Link {
		return
	}
	if m.Rev != "" && m.Rev != h.installed.Rev {
		if h.id == 0 {
			h.Refresh(false)
		} else if h.suppressed != peer {
			h.pendingRefresh = true
		}
	}
	if m.DomainsRev != "" && m.DomainsRev != h.lastDomainsRev {
		h.lastDomainsRev = m.DomainsRev
		h.syncUserDomains(m.DomainsRev)
	}
}

func decimal(n uint64) string { return strconv.FormatUint(n, 10) }
func number(s string) (uint64, bool) {
	n, e := strconv.ParseUint(s, 10, 64)
	return n, e == nil && decimal(n) == s
}

func (h *packSync) native(method string, in, out any) bool {
	ctx, cancel := context.WithTimeout(context.Background(), imepack.Idle)
	defer cancel()
	return h.call(ctx, method, in, out) == nil
}

func (h *packSync) read() bool {
	var state packState
	if !h.native("imePackState", map[string]any{}, &state) {
		return false
	}
	if state.Epoch == "" && state.Source == "" {
		state.Epoch = "0"
	}
	epoch, ok := number(state.Epoch)
	if !ok || state.Source != "" && !imepack.Hex(state.Source, 16) {
		return false
	}
	if state.Source != "" {
		rev, ok := number(state.Rev)
		if !ok || rev > 0 && !imepack.Hex(state.SHA, 32) {
			return false
		}
	}
	h.binding.Epoch = max(epoch, h.binding.Epoch)
	h.installed = state
	return true
}

func (h *packSync) change(op, link, source string) bool {
	next := packBinding{Link: link, Source: source, Epoch: h.binding.Epoch + 1}
	if next.Epoch == 0 {
		return false
	}
	if op == "remove" {
		next.Source = ""
		next.Link = ""
	}
	// Reserve the epoch before invoking the plugin, even if the callback is lost.
	reserved := next
	if op == "remove" {
		// A crash between the reservation and the callback must leave a
		// durable removal request, never an automatically refreshing binding.
		reserved.Source = source
	}
	if h.save(reserved) != nil {
		return false
	}
	h.binding = reserved
	if !h.native("applyIMEPack", map[string]any{"op": op, "source": source, "epoch": decimal(next.Epoch)}, nil) {
		return false
	}
	h.binding = next
	h.installed = packState{Source: next.Source, Epoch: decimal(next.Epoch), Rev: "0"}
	if h.save(next) != nil {
		return false
	}
	if op == "select" {
		return h.read() && h.installed.Source == source && h.installed.Epoch == decimal(next.Epoch)
	}
	return true
}

func (h *packSync) stop(status string) {
	h.uploadID = 0
	h.pending = nil
	h.id = 0
	h.data = nil
	h.info = imepack.Message{}
	h.deadline = time.Time{}
	h.status(status)
}

func (h *packSync) remove() {
	h.suppressed = h.peer
	h.stop("")
	source := h.binding.Source
	if h.installed.Source != "" {
		source = h.installed.Source
	}
	if source != "" && !h.change("remove", "", source) {
		h.status("failed")
	}
}

func (h *packSync) request(msg imepack.Message) {
	if h.peer.next == ^uint32(0) {
		h.stop("failed")
		return
	}
	h.peer.next++
	msg.ID = h.peer.next
	h.id = msg.ID
	h.deadline = time.Now().Add(imepack.Idle)
	if h.peer.send(msg.JSON()) != nil {
		h.stop("failed")
	}
}

func (h *packSync) meta() {
	h.stop("syncing")
	h.request(imepack.Message{Type: "ime-meta", Base: 1, Format: 1})
}

func (h *packSync) start(peer *packLink, explicit bool) {
	if peer == nil || peer.link == "" {
		return
	}
	if explicit {
		h.suppressed = nil
	} else if h.suppressed == peer {
		return
	}
	if (h.id != 0 && h.peer == peer) || (!explicit && ((h.binding.Link != "" && h.binding.Link != peer.link) || h.id != 0)) {
		return
	}
	h.peer = peer
	h.explicit = explicit
	h.retried = false
	h.meta()
}

func (h *packSync) accept(m imepack.Message) {
	if m.Base != 1 || m.Format != 1 {
		if h.binding.Link == h.peer.link {
			h.remove()
		}
		h.stop("update")
		return
	}
	rev, ok := number(m.Rev)
	if !ok || rev == 0 || !imepack.Hex(m.SHA, 32) || !imepack.Hex(m.Source, 16) || m.Bytes < imepack.Header || m.Bytes > imepack.MaxPersonal {
		h.stop("failed")
		return
	}
	if !h.read() {
		h.stop("failed")
		return
	}
	bound := h.binding.Link == h.peer.link && h.binding.Source == m.Source && h.installed.Source == m.Source && h.installed.Epoch == decimal(h.binding.Epoch)
	if !bound {
		autoBind := h.binding.Link == "" || h.binding.Link == h.peer.link
		if (!h.explicit && !autoBind) || !h.change("select", h.peer.link, m.Source) {
			h.stop("failed")
			return
		}
	}
	old, _ := number(h.installed.Rev)
	if old > 0 && h.installed.Base != 1 {
		h.remove()
		h.stop("update")
		return
	}
	if rev < old || rev == old && m.SHA != h.installed.SHA {
		h.stop("failed")
		return
	}
	// Recommendations can change independently of the personal revision.
	// Older native plugins may reject this optional operation.
	if m.RecommendedPacks != nil && imepack.ValidRecommendations(m.RecommendedPacks) {
		h.native("applyIMEPack", map[string]any{"op": "recommend", "source": m.Source, "epoch": h.installed.Epoch, "packs": m.RecommendedPacks}, nil)
	}
	if rev == old {
		h.synced(m)
		return
	}
	h.info = m
	h.data = make([]byte, 0, m.Bytes)
	h.request(imepack.Message{Type: "ime-get", Source: m.Source, Base: 1, Rev: m.Rev, SHA: m.SHA})
}

func (h *packSync) finish(m imepack.Message) {
	info := h.info
	pack, err := imepack.Parse(h.data)
	if err != nil || !pack.Personal || decimal(pack.Revision) != info.Rev || len(h.data) != info.Bytes || m.Bytes != info.Bytes || m.SHA != info.SHA || hex.EncodeToString(h.data[64:96]) != info.SHA || h.binding.Source != info.Source || h.binding.Link != h.peer.link || h.installed.Epoch != decimal(h.binding.Epoch) {
		h.stop("failed")
		return
	}
	args := map[string]any{"op": "install", "source": info.Source, "epoch": h.installed.Epoch, "base": 1, "rev": info.Rev, "sha": info.SHA, "data": base64.StdEncoding.EncodeToString(h.data)}
	if !h.native("applyIMEPack", args, nil) {
		h.stop("failed")
		return
	}
	h.installed.Rev = info.Rev
	h.installed.SHA = info.SHA
	h.installed.Base = 1
	h.synced(info)
}

// Keep uploads separate from download status. Missing acknowledgements
// leave the batch pending for the next refresh.
func (h *packSync) synced(info imepack.Message) {
	h.stop("synced")
	if h.pendingRefresh {
		h.pendingRefresh = false
		h.Refresh(false)
		return
	}
	if info.Code != domain.IMELearnCapability || h.peer.next == ^uint32(0) {
		return
	}
	var batch struct{ Entries []domain.IMELearnEntry }
	if !h.native("imeLearnPending", map[string]any{"limit": domain.IMELearnLimit}, &batch) || len(batch.Entries) == 0 || len(batch.Entries) > domain.IMELearnLimit {
		return
	}
	for _, e := range batch.Entries {
		if !e.Valid() || e.Count < 2 {
			return
		}
	}
	h.peer.next++
	data, err := json.Marshal(map[string]any{"type": "ime-learn", "id": h.peer.next, "source": info.Source, "entries": batch.Entries})
	if err == nil && len(data) <= 4096 && h.peer.send(string(data)) == nil {
		h.uploadID = h.peer.next
		h.pending = batch.Entries
		h.deadline = time.Now().Add(imepack.Idle)
	}
}

func (h *packSync) handle(j packJob) {
	switch j.op {
	case "refresh", "select":
		h.start(j.peer, j.op == "select")
		return
	case "remove":
		if j.link == "" || j.link == h.binding.Link {
			h.remove()
		} else if h.peer != nil && h.peer.link == j.link {
			h.stop("")
		}
		return
	case "disconnect":
		if j.peer == h.peer {
			h.peer = nil
			h.lastDomainsRev = ""
			h.pendingRefresh = false
			h.stop("")
		}
		if j.peer == h.suppressed {
			h.suppressed = nil
		}
		return
	}
	if j.peer == nil || j.peer != h.peer {
		return
	}
	m := j.msg
	if m.Type == "ime-revoke" && m.ID == 0 && m.Source != "" && m.Source == h.binding.Source && j.peer.link == h.binding.Link {
		h.remove()
		return
	}
	if m.Type == "ime-updated" && m.ID == 0 {
		h.handleUpdated(j.peer, m)
		return
	}
	if h.uploadID != 0 && m.ID == h.uploadID {
		if m.Type == "ime-learned" && m.Source == h.binding.Source && j.peer.link == h.binding.Link && time.Now().Before(h.deadline) {
			h.native("imeLearnMark", map[string]any{"entries": h.pending}, nil)
		}
		h.uploadID = 0
		h.pending = nil
		return
	}
	if h.id == 0 {
		return
	}
	if time.Now().After(h.deadline) {
		h.stop("")
		return
	}
	if j.frame != nil {
		var ok bool
		h.data, ok = imepack.AppendFrame(h.data, j.frame, h.id, h.info.Bytes)
		if !ok {
			h.stop("failed")
			return
		}
		h.deadline = time.Now().Add(imepack.Idle)
		return
	}
	if m.ID != h.id {
		return
	}
	switch m.Type {
	case "ime-info":
		if h.info.Source == "" {
			h.accept(m)
		} else {
			h.stop("failed")
		}
	case "ime-end":
		h.finish(m)
	case "ime-error":
		switch m.Code {
		case "stale":
			if !h.retried {
				h.retried = true
				h.meta()
				return
			}
			h.stop("failed")
		case "denied", "unavailable":
			h.stop(m.Code)
		case "unsupported":
			h.stop("update")
		default:
			h.stop("failed")
		}
	default:
		h.stop("failed")
	}
}

func (remote *app) packJob(j packJob) {
	if remote.packJobs != nil {
		// A saturated queue must not block the UI while Native.Call waits
		// for the platform main thread. A missing frame invalidates the transfer.
		if j.frame != nil {
			select {
			case remote.packJobs <- j:
			default:
			}
			return
		}
		remote.packJobs <- j
	}
}

func (remote *app) packRefresh(explicit bool) {
	if remote.peer != nil && remote.hasControl() {
		op := "refresh"
		if explicit {
			op = "select"
		}
		remote.packJob(packJob{op: op, peer: remote.peer.pack})
	}
}

func (remote *app) runPacks() {
	const key = "mobile-ime-binding"
	h := packSync{
		call: mygo.Native("remoteinput").Call,
		save: func(b packBinding) error {
			data, err := json.Marshal(b)
			if err != nil {
				return err
			}
			return mygo.Secrets.Set(key, data)
		},
		status: func(s string) {
			remote.window.Update(func() {
				prev := remote.packStatus
				remote.packStatus = s
				if (s == "synced" && prev != "synced") || (s == "" && prev != "") {
					remote.refreshDictStatus()
				}
				remote.refresh()
			})
		},
	}
	raw, err := mygo.Secrets.Get(key)
	if err == nil {
		err = json.Unmarshal(raw, &h.binding)
	}
	if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		h.status("failed")
		for range remote.packJobs {
		}
		return
	}
	if h.read() && h.binding.Link == "" && imepack.Hex(h.binding.Source, 16) {
		h.remove()
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case j := <-remote.packJobs:
			h.handle(j)
		case now := <-ticker.C:
			if h.id != 0 && now.After(h.deadline) {
				h.stop("")
			}
		}
	}
}

func packMessage(data []byte, text bool) (packJob, bool) {
	if !text {
		if bytes.HasPrefix(data, []byte("IMEB")) {
			if len(data) > 12+imepack.Chunk {
				data = data[:4]
			}
			return packJob{frame: bytes.Clone(data)}, true
		}
		return packJob{}, false
	}
	m, ok := imepack.Text(data)
	return packJob{msg: m}, ok
}
