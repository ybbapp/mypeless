package phonemic

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"hash"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	maxDropFileBytes    int64 = 25 << 20 // 25 MiB per dropped file
	maxDropChunkBytes         = 64 << 10 // 64 KiB per WebRTC binary frame
	dropStagingTTL            = 24 * time.Hour
	dropStagingMaxFiles       = 50
)

type fileControlMessage struct {
	Purpose string `json:"purpose,omitempty"`
	BatchID string `json:"batchId,omitempty"`
	Index   int    `json:"index,omitempty"`
	Count   int    `json:"count,omitempty"`
	Type    string `json:"type"`
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	MIME    string `json:"mime,omitempty"`
	Size    int64  `json:"size,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

type fileResultMessage struct {
	Type           string `json:"type"`
	ID             string `json:"id"`
	OK             bool   `json:"ok"`
	Name           string `json:"name,omitempty"`
	AttachedVisual bool   `json:"attachedVisual,omitempty"`
	Error          string `json:"error,omitempty"`
}

type activeFileTransfer struct {
	focus      fileControlMessage
	id         string
	name       string
	mime       string
	expected   int64
	received   int64
	wantSHA256 string
	hasher     hash.Hash
	path       string
	file       *os.File
}

type fileReceiver struct {
	share   peerShare
	mu      sync.Mutex
	current *activeFileTransfer
}

func (rx *fileReceiver) abortLocked() {
	if rx.current == nil {
		return
	}
	cur := rx.current
	rx.current = nil
	if cur.file != nil {
		_ = cur.file.Close()
	}
	if cur.path != "" {
		_ = os.Remove(cur.path)
	}
}

func (rx *fileReceiver) close() {
	if rx == nil {
		return
	}
	rx.share.cancel("")
	rx.abortFile()
}

func (rx *fileReceiver) abortFile() {
	rx.mu.Lock()
	defer rx.mu.Unlock()
	rx.abortLocked()
}

// WithDropDir overrides the staging directory used for files dropped from a paired phone.
func WithDropDir(dir string) Option {
	return func(s *Service) {
		s.dropDir = strings.TrimSpace(dir)
	}
}

// SetIncomingImageHandler registers a callback invoked when a dropped image
// finishes transfer and passes validation. Returning (true, nil) consumes the
// image (for example, attaching it to an active dictation session) and skips
// pasting it into the foreground window.
func (s *Service) SetIncomingImageHandler(fn func(ctx context.Context, path, mime string) (attached bool, err error)) {
	s.mu.Lock()
	s.onIncomingImage = fn
	s.mu.Unlock()
}

func isDroppedImage(path, mime string) bool {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	if strings.HasPrefix(base, "image/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func (s *Service) resolveDropDir() string {
	if s.dropDir != "" {
		return s.dropDir
	}
	return filepath.Join(os.TempDir(), "mypeless-drops")
}

func sendFileResult(dc *webrtc.DataChannel, res fileResultMessage) {
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	res.Type = "file-result"
	if data, err := json.Marshal(res); err == nil {
		_ = dc.SendText(string(data))
	}
}

func sanitizeDropFilename(rawName, mime string) string {
	clean := strings.TrimSpace(rawName)
	clean = strings.ReplaceAll(clean, "\\", "/")
	clean = filepath.Base(clean)
	if clean == "." || clean == ".." || clean == "/" {
		clean = ""
	}
	var b strings.Builder
	runeCount := 0
	for _, r := range clean {
		if r == 0 || r == '/' || r == '\\' || r == ':' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		runeCount++
		if runeCount >= 120 {
			break
		}
	}
	name := strings.TrimLeft(strings.TrimSpace(b.String()), ".")
	ext := mimeExtension(mime)
	if name == "" {
		if ext != "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/") {
			return "screenshot" + ext
		}
		if ext != "" {
			return "file" + ext
		}
		return "dropped-file"
	}
	if filepath.Ext(name) == "" && ext != "" {
		name += ext
	}
	return name
}

func mimeExtension(mime string) string {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch base {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/heic":
		return ".heic"
	case "image/heif":
		return ".heif"
	case "image/tiff":
		return ".tiff"
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	case "application/zip":
		return ".zip"
	default:
		return ""
	}
}

func pruneDropDir(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type stagedEntry struct {
		path    string
		modTime time.Time
	}
	var kept []stagedEntry
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		if now.Sub(info.ModTime()) > dropStagingTTL {
			_ = os.Remove(full)
			continue
		}
		kept = append(kept, stagedEntry{path: full, modTime: info.ModTime()})
	}
	if len(kept) <= dropStagingMaxFiles {
		return
	}
	slices.SortFunc(kept, func(a, b stagedEntry) int {
		if a.modTime.Before(b.modTime) {
			return -1
		}
		if a.modTime.After(b.modTime) {
			return 1
		}
		return 0
	})
	for _, old := range kept[:len(kept)-dropStagingMaxFiles] {
		_ = os.Remove(old.path)
	}
}

func (s *Service) remoteFileDesktop(room *pairing, p *peer, dc *webrtc.DataChannel) (domain.RemoteDesktop, string) {
	s.mu.Lock()
	active := s.room == room && room.controller == p && p.file == dc && p.ctx.Err() == nil
	s.mu.Unlock()
	if !active {
		return nil, "disconnected"
	}
	s.remote.mu.Lock()
	desk, enabled, accessible := s.remote.desktop, s.remote.enabled, s.remote.accessibility
	s.remote.mu.Unlock()
	if desk == nil || !enabled {
		return nil, "remote_disabled"
	}
	if !accessible {
		return nil, "accessibility_required"
	}
	return desk, ""
}

func (s *Service) receiveFileMessage(room *pairing, p *peer, dc *webrtc.DataChannel, msg webrtc.DataChannelMessage) {
	s.mu.Lock()
	allowed := s.room == room && room.controller == p && p != nil && p.file == dc
	s.mu.Unlock()
	if !allowed || p.fileRx == nil {
		return
	}
	if !msg.IsString {
		s.receiveFileChunk(p, dc, msg.Data)
		return
	}
	if len(msg.Data) > 4096 {
		return
	}
	var ctrl fileControlMessage
	if jsonv2.Unmarshal(msg.Data, &ctrl, jsonv2.RejectUnknownMembers(true)) != nil {
		return
	}
	switch ctrl.Type {
	case "file-start":
		s.handleFileStart(room, p, dc, ctrl)
	case "file-end":
		s.handleFileEnd(room, p, dc, ctrl)
	case "file-cancel":
		batch := ""
		p.fileRx.mu.Lock()
		if p.fileRx.current != nil && (ctrl.ID == "" || p.fileRx.current.id == ctrl.ID) {
			batch = p.fileRx.current.focus.BatchID
			p.fileRx.abortLocked()
		}
		p.fileRx.mu.Unlock()
		if batch != "" {
			p.fileRx.share.cancel(batch)
		}
	}
}

func (s *Service) handleFileStart(room *pairing, p *peer, dc *webrtc.DataChannel, ctrl fileControlMessage) {
	id := strings.TrimSpace(ctrl.ID)
	if id == "" || len(id) > 64 {
		sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: "invalid_transfer"})
		return
	}
	if _, reason := s.remoteFileDesktop(room, p, dc); reason != "" {
		sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: reason})
		return
	}
	if ctrl.Size <= 0 || ctrl.Size > maxDropFileBytes {
		sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: "file_too_large"})
		return
	}
	wantHash := strings.ToLower(strings.TrimSpace(ctrl.SHA256))
	if wantHash != "" {
		if len(wantHash) != sha256.Size*2 {
			sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: "invalid_checksum"})
			return
		}
		if _, err := hex.DecodeString(wantHash); err != nil {
			sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: "invalid_checksum"})
			return
		}
	}

	if ctrl.Purpose != "" || ctrl.BatchID != "" || ctrl.Count != 0 || ctrl.Index != 0 {
		if ctrl.Purpose != "focus" || !domain.ValidShareID(ctrl.BatchID) || ctrl.Count > 9 || ctrl.Index < 0 || ctrl.Index >= ctrl.Count || wantHash == "" || !s.beginFocusFile(room, p, dc, ctrl) {
			sendFileResult(dc, fileResultMessage{ID: id, Error: "focus_unavailable"})
			return
		}
	}
	safeName := sanitizeDropFilename(ctrl.Name, ctrl.MIME)
	dir := s.resolveDropDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: "stage_failed"})
		return
	}
	pruneDropDir(dir, time.Now())

	var token [4]byte
	_, _ = rand.Read(token[:])
	prefix := fmt.Sprintf("%d-%s-", time.Now().UnixMilli(), hex.EncodeToString(token[:]))
	stagedPath := filepath.Join(dir, prefix+safeName)
	f, err := os.OpenFile(stagedPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: "stage_failed"})
		return
	}

	rx := p.fileRx
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room != room || room.controller != p || p.file != dc {
		_ = f.Close()
		_ = os.Remove(stagedPath)
		return
	}
	rx.mu.Lock()
	rx.abortLocked()
	rx.current = &activeFileTransfer{
		focus:      ctrl,
		id:         id,
		name:       safeName,
		mime:       strings.TrimSpace(ctrl.MIME),
		expected:   ctrl.Size,
		wantSHA256: wantHash,
		hasher:     sha256.New(),
		path:       stagedPath,
		file:       f,
	}
	rx.mu.Unlock()
}

func (s *Service) receiveFileChunk(p *peer, dc *webrtc.DataChannel, data []byte) {
	if len(data) == 0 || len(data) > maxDropChunkBytes {
		return
	}
	rx := p.fileRx
	rx.mu.Lock()
	defer rx.mu.Unlock()
	cur := rx.current
	if cur == nil || cur.file == nil {
		return
	}
	if cur.received+int64(len(data)) > cur.expected {
		id := cur.id
		rx.abortLocked()
		sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: "size_mismatch"})
		return
	}
	n, err := cur.file.Write(data)
	if err != nil || n != len(data) {
		id := cur.id
		rx.abortLocked()
		sendFileResult(dc, fileResultMessage{ID: id, OK: false, Error: "write_failed"})
		return
	}
	_, _ = cur.hasher.Write(data)
	cur.received += int64(n)
}

func (s *Service) handleFileEnd(room *pairing, p *peer, dc *webrtc.DataChannel, ctrl fileControlMessage) {
	rx := p.fileRx
	rx.mu.Lock()
	cur := rx.current
	if cur == nil || (ctrl.ID != "" && cur.id != ctrl.ID) {
		rx.mu.Unlock()
		sendFileResult(dc, fileResultMessage{ID: ctrl.ID, OK: false, Error: "no_active_transfer"})
		return
	}
	rx.current = nil
	rx.mu.Unlock()

	closeErr := cur.file.Close()
	cur.file = nil
	if closeErr != nil || cur.received != cur.expected {
		_ = os.Remove(cur.path)
		sendFileResult(dc, fileResultMessage{ID: cur.id, OK: false, Name: cur.name, Error: "size_mismatch"})
		return
	}
	if cur.wantSHA256 != "" {
		gotHash := hex.EncodeToString(cur.hasher.Sum(nil))
		if gotHash != cur.wantSHA256 {
			_ = os.Remove(cur.path)
			sendFileResult(dc, fileResultMessage{ID: cur.id, OK: false, Name: cur.name, Error: "checksum_mismatch"})
			return
		}
	}

	desk, reason := s.remoteFileDesktop(room, p, dc)
	if reason != "" {
		_ = os.Remove(cur.path)
		sendFileResult(dc, fileResultMessage{ID: cur.id, OK: false, Name: cur.name, Error: reason})
		return
	}

	if cur.focus.Purpose == "focus" {
		result := fileResultMessage{ID: cur.id, Name: cur.name, OK: s.pasteFocusFile(room, p, dc, cur)}
		if !result.OK {
			result.Error = "focus_unavailable"
		}
		sendFileResult(dc, result)
		return
	}
	if isDroppedImage(cur.path, cur.mime) {
		s.mu.Lock()
		handler := s.onIncomingImage
		s.mu.Unlock()
		if handler != nil {
			attached, err := handler(p.ctx, cur.path, cur.mime)
			if err != nil {
				log.Printf("phonemic: incoming image handler failed, falling back to paste: %v", err)
			} else if attached {
				_ = os.Remove(cur.path)
				sendFileResult(dc, fileResultMessage{ID: cur.id, OK: true, Name: cur.name, AttachedVisual: true})
				return
			}
		}
	}

	if err := desk.PasteFile(p.ctx, cur.path, cur.mime); err != nil {
		log.Printf("phonemic: paste dropped file failed: %v", err)
		errCode := "paste_failed"
		if errors.Is(err, domain.ErrPermissionRequired) {
			errCode = "accessibility_required"
		}
		sendFileResult(dc, fileResultMessage{ID: cur.id, OK: false, Name: cur.name, Error: errCode})
		return
	}

	sendFileResult(dc, fileResultMessage{ID: cur.id, OK: true, Name: cur.name})
}
