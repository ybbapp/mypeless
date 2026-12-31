package phonemic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/imepack"
)

const (
	DefaultIMEBaseRemoteURL   = "https://github.com/ybbapp/mypeless/releases/latest/download"
	defaultIMEBaseBackoff     = 2 * time.Second
	defaultIMEBaseMaxRetries  = 4
	defaultIMEBaseCooldown    = 30 * time.Second
	imeBaseMinFullZhBytes     = 5 << 20
	imeBaseCopyBufSize        = 64 << 10
	imeBaseManifestFetchLimit = 64 << 10
)

// IMEBasePackStoreOption configures an IMEBasePackStore.
type IMEBasePackStoreOption func(*IMEBasePackStore)

// WithIMEBaseStoreDir overrides the local persistent store directory.
func WithIMEBaseStoreDir(dir string) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.storeDir = strings.TrimSpace(dir) }
}

// WithIMEBaseRemoteURL overrides the remote release base URL (used for testing).
func WithIMEBaseRemoteURL(base string) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.remoteBase = strings.TrimRight(strings.TrimSpace(base), "/") }
}

// WithIMEBaseLocalDirs overrides the candidate local seed directories checked in tier 2.
func WithIMEBaseLocalDirs(dirs []string) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) {
		s.localDirs = slices.Clone(dirs)
		s.hasLocalDirs = true
	}
}

// WithIMEBaseHTTPClient overrides the HTTP client used for remote downloads.
func WithIMEBaseHTTPClient(client *http.Client) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.client = client }
}

// WithIMEBaseBackoff overrides the initial exponential retry backoff duration.
func WithIMEBaseBackoff(d time.Duration) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.backoff = d }
}

// WithIMEBaseCooldown overrides the cooldown after a failed full retry cycle.
func WithIMEBaseCooldown(d time.Duration) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.cooldown = d }
}

// WithIMEBaseContext sets the default lifecycle context used by EnsureAsync.
func WithIMEBaseContext(ctx context.Context) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.baseCtx = ctx }
}

// IMEBasePackStore manages the full desktop IME dictionary packs with a 3-tier
// non-blocking readiness flow: existing store cache -> local full pack seed ->
// resumable remote download with SHA-256 verification.
type IMEBasePackStore struct {
	storeDir      string
	remoteBase    string
	localDirs     []string
	hasLocalDirs  bool
	client        *http.Client
	backoff       time.Duration
	cooldown      time.Duration
	maxRetries    int
	disableRemote bool
	baseCtx       context.Context

	mu           sync.RWMutex
	ready        bool
	manifest     *imepack.BaseManifest
	manifestJSON []byte
	entries      map[string]imepack.BasePackEntry
	syncing      bool
	syncDone     chan struct{}
	retryAfter   time.Time
}

// DefaultIMEBaseStoreDir returns the default persistent directory for full IME base packs.
func DefaultIMEBaseStoreDir() string {
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "Mypeless", "ime", "full")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "Library", "Application Support", "Mypeless", "ime", "full")
	}
	return filepath.Join(".", "ime", "full")
}

func defaultIMEBaseLocalDirs() []string {
	var dirs []string
	if env := strings.TrimSpace(os.Getenv("IME_FULL_DIST")); env != "" {
		dirs = append(dirs, env)
	}
	if env := strings.TrimSpace(os.Getenv("IME_DIST")); env != "" {
		dirs = append(dirs, env)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			filepath.Join(home, "Library", "Caches", "mypeless", "ime", "v2"),
		)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
		dirs = append(dirs, filepath.Join(xdg, "mypeless", "ime", "v2"))
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".cache", "mypeless", "ime", "v2"))
	}
	return dirs
}

// NewIMEBasePackStore constructs a store without performing any disk or network I/O.
func NewIMEBasePackStore(opts ...IMEBasePackStoreOption) *IMEBasePackStore {
	s := &IMEBasePackStore{
		storeDir:   DefaultIMEBaseStoreDir(),
		remoteBase: DefaultIMEBaseRemoteURL,
		backoff:    defaultIMEBaseBackoff,
		cooldown:   defaultIMEBaseCooldown,
		maxRetries: defaultIMEBaseMaxRetries,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		opt(s)
	}
	if s.storeDir == "" {
		s.storeDir = DefaultIMEBaseStoreDir()
	}
	if s.client == nil {
		s.client = &http.Client{Timeout: 5 * time.Minute}
	}
	if s.maxRetries <= 0 {
		s.maxRetries = defaultIMEBaseMaxRetries
	}
	if s.baseCtx == nil {
		s.baseCtx = context.Background()
	}
	return s
}

func (s *IMEBasePackStore) setReady(m *imepack.BaseManifest) error {
	norm := imepack.NormalizeBaseManifest(m)
	if err := imepack.ValidateBaseManifest(norm); err != nil {
		return err
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return err
	}
	entries := make(map[string]imepack.BasePackEntry, len(norm.Packs))
	for _, e := range norm.Packs {
		entries[e.ID] = e
	}
	s.mu.Lock()
	s.manifest = norm
	s.manifestJSON = raw
	s.entries = entries
	s.ready = true
	s.retryAfter = time.Time{}
	s.mu.Unlock()
	return nil
}

// Manifest returns a copy of the validated manifest, its normalized JSON bytes, and readiness flag.
func (s *IMEBasePackStore) Manifest() (*imepack.BaseManifest, []byte, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.ready || s.manifest == nil {
		return nil, nil, false
	}
	return imepack.NormalizeBaseManifest(s.manifest), slices.Clone(s.manifestJSON), true
}

// PackFile returns the verified local file path and manifest entry for a whitelisted pack id.
func (s *IMEBasePackStore) PackFile(id string) (path string, entry imepack.BasePackEntry, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.ready {
		return "", imepack.BasePackEntry{}, false
	}
	e, found := s.entries[id]
	if !found {
		return "", imepack.BasePackEntry{}, false
	}
	return filepath.Join(s.storeDir, e.File), e, true
}

// Start remembers ctx as the lifecycle context and kicks off non-blocking readiness checks.
func (s *IMEBasePackStore) Start(ctx context.Context) {
	if ctx != nil {
		s.mu.Lock()
		s.baseCtx = ctx
		s.mu.Unlock()
	}
	s.EnsureAsync()
}

// EnsureAsync triggers a non-blocking background sync if the store is not ready
// and no sync is currently running.
func (s *IMEBasePackStore) EnsureAsync() {
	s.mu.Lock()
	if s.ready || s.syncing || (!s.retryAfter.IsZero() && time.Now().Before(s.retryAfter)) {
		s.mu.Unlock()
		return
	}
	ctx := s.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	done := make(chan struct{})
	s.syncing = true
	s.syncDone = done
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.syncing = false
			close(done)
			s.mu.Unlock()
		}()
		if s.TryLocalSeed() {
			return
		}
		if s.disableRemote || s.remoteBase == "" {
			return
		}
		if err := s.syncRemoteWithRetry(ctx); err != nil {
			s.mu.Lock()
			if !s.ready && s.cooldown > 0 {
				s.retryAfter = time.Now().Add(s.cooldown)
			}
			s.mu.Unlock()
		}
	}()
}

// Wait blocks until the current background sync finishes (if any) or ctx is done.
func (s *IMEBasePackStore) Wait(ctx context.Context) bool {
	for {
		s.mu.RLock()
		if s.ready {
			s.mu.RUnlock()
			return true
		}
		if !s.syncing || s.syncDone == nil {
			s.mu.RUnlock()
			return false
		}
		done := s.syncDone
		s.mu.RUnlock()
		select {
		case <-done:
		case <-ctx.Done():
			return false
		}
	}
}

// TryLocalSeed executes tier 1 (existing cache) and tier 2 (local full pack seeding) synchronously.
func (s *IMEBasePackStore) TryLocalSeed() bool {
	if s.tryLoadExistingCache() {
		return true
	}
	return s.trySeedFromLocalDirs()
}

func (s *IMEBasePackStore) tryLoadExistingCache() bool {
	manifestPath := filepath.Join(s.storeDir, imepack.BaseManifestFileName)
	m, err := imepack.ReadBaseManifestFile(manifestPath)
	if err != nil {
		return false
	}
	if m.Tier != "" && m.Tier != "full" {
		return false
	}
	for _, entry := range m.Packs {
		if imepack.VerifyBasePackFile(filepath.Join(s.storeDir, entry.File), entry) != nil {
			return false
		}
	}
	return s.setReady(m) == nil
}

func isSeedDir(dir string) bool {
	clean := filepath.Clean(dir)
	for _, seg := range strings.Split(clean, string(filepath.Separator)) {
		if strings.EqualFold(seg, "seed") {
			return true
		}
	}
	return false
}

func (s *IMEBasePackStore) trySeedFromLocalDirs() bool {
	dirs := s.localDirs
	if !s.hasLocalDirs {
		dirs = defaultIMEBaseLocalDirs()
	}
	cleanStore := filepath.Clean(s.storeDir)
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" || isSeedDir(dir) {
			continue
		}
		if filepath.Clean(dir) == cleanStore {
			continue
		}
		m, ok := inspectFullLocalDir(dir)
		if !ok {
			continue
		}
		if err := s.installFromLocalDir(dir, m); err == nil {
			if s.setReady(m) == nil {
				return true
			}
		}
	}
	return false
}

func inspectFullLocalDir(dir string) (*imepack.BaseManifest, bool) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, false
	}
	existingFull := false
	if existing, err := imepack.ReadBaseManifestFile(filepath.Join(dir, imepack.BaseManifestFileName)); err == nil {
		if existing.Tier != "" && existing.Tier != "full" {
			return nil, false
		}
		existingFull = existing.Tier == "full"
	}
	if !existingFull {
		zhInfo, err := os.Stat(filepath.Join(dir, "base-zh.pack"))
		if err != nil || !zhInfo.Mode().IsRegular() || zhInfo.Size() <= imeBaseMinFullZhBytes {
			return nil, false
		}
	}
	m, err := imepack.BuildBaseManifestFromDir(dir, "full")
	if err != nil {
		return nil, false
	}
	return m, true
}

func (s *IMEBasePackStore) installFromLocalDir(srcDir string, m *imepack.BaseManifest) error {
	if err := os.MkdirAll(s.storeDir, 0o755); err != nil {
		return err
	}
	for _, entry := range m.Packs {
		src := filepath.Join(srcDir, entry.File)
		dst := filepath.Join(s.storeDir, entry.File)
		if sameFile(src, dst) {
			if imepack.VerifyBasePackFile(dst, entry) == nil {
				continue
			}
		}
		tmp := filepath.Join(s.storeDir, entry.File+".seed.tmp")
		_ = os.Remove(tmp)
		if err := os.Link(src, tmp); err != nil {
			if copyErr := copyFileStreaming(src, tmp); copyErr != nil {
				_ = os.Remove(tmp)
				return copyErr
			}
		}
		if err := imepack.VerifyBasePackFile(tmp, entry); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return writeBaseManifestAtomic(s.storeDir, m)
}

func sameFile(a, b string) bool {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

func copyFileStreaming(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	buf := make([]byte, imeBaseCopyBufSize)
	if _, err := io.CopyBuffer(out, in, buf); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func writeBaseManifestAtomic(storeDir string, m *imepack.BaseManifest) error {
	norm := imepack.NormalizeBaseManifest(m)
	raw, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp := filepath.Join(storeDir, imepack.BaseManifestFileName+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(storeDir, imepack.BaseManifestFileName)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *IMEBasePackStore) syncRemoteWithRetry(ctx context.Context) error {
	var lastErr error
	wait := s.backoff
	for attempt := 0; attempt < s.maxRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := s.syncRemoteOnce(ctx)
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt+1 >= s.maxRetries {
			break
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			wait *= 2
		}
	}
	return lastErr
}

func (s *IMEBasePackStore) remoteURL(name string) (string, error) {
	u, err := url.Parse(s.remoteBase)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", errors.New("invalid IME base remote URL")
	}
	return u.JoinPath(name).String(), nil
}

func (s *IMEBasePackStore) syncRemoteOnce(ctx context.Context) error {
	if err := os.MkdirAll(s.storeDir, 0o755); err != nil {
		return err
	}
	manifestURL, err := s.remoteURL(imepack.BaseManifestFileName)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, imeBaseManifestFetchLimit+1))
	_ = resp.Body.Close()
	if readErr != nil {
		return readErr
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch base manifest: unexpected status %d", resp.StatusCode)
	}
	if len(body) > imeBaseManifestFetchLimit {
		return errors.New("remote base manifest exceeds size limit")
	}
	var m imepack.BaseManifest
	if err := json.Unmarshal(body, &m); err != nil {
		return err
	}
	if err := imepack.ValidateBaseManifest(&m); err != nil {
		return err
	}
	if m.Tier != "" && m.Tier != "full" {
		return fmt.Errorf("unexpected remote base manifest tier %q", m.Tier)
	}
	norm := imepack.NormalizeBaseManifest(&m)
	for _, entry := range norm.Packs {
		if err := s.downloadPack(ctx, entry); err != nil {
			return err
		}
	}
	if err := writeBaseManifestAtomic(s.storeDir, norm); err != nil {
		return err
	}
	return s.setReady(norm)
}

func (s *IMEBasePackStore) downloadPack(ctx context.Context, entry imepack.BasePackEntry) error {
	dst := filepath.Join(s.storeDir, entry.File)
	if imepack.VerifyBasePackFile(dst, entry) == nil {
		return nil
	}
	part := dst + ".part"
	var offset int64
	if info, err := os.Stat(part); err == nil {
		if info.Mode().IsRegular() {
			offset = info.Size()
		} else {
			_ = os.Remove(part)
		}
	}
	if offset > entry.Bytes || offset < 0 {
		_ = os.Remove(part)
		offset = 0
	}
	if offset == entry.Bytes {
		if imepack.VerifyBasePackFile(part, entry) == nil {
			return os.Rename(part, dst)
		}
		_ = os.Remove(part)
		offset = 0
	}

	packURL, err := s.remoteURL(entry.File)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, packURL, nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var f *os.File
	switch resp.StatusCode {
	case http.StatusPartialContent:
		if offset == 0 || !validContentRangeStart(resp.Header.Get("Content-Range"), offset, entry.Bytes) {
			_ = os.Remove(part)
			return fmt.Errorf("download %s: invalid content-range %q", entry.ID, resp.Header.Get("Content-Range"))
		}
		f, err = os.OpenFile(part, os.O_WRONLY|os.O_APPEND, 0o644)
	case http.StatusOK:
		offset = 0
		f, err = os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	case http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(part)
		return fmt.Errorf("download %s: range not satisfiable", entry.ID)
	default:
		return fmt.Errorf("download %s: unexpected status %d", entry.ID, resp.StatusCode)
	}
	if err != nil {
		return err
	}

	remaining := entry.Bytes - offset
	written, copyErr := copyWithContextLimit(ctx, f, resp.Body, remaining)
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil {
		if errors.Is(copyErr, errPackOversize) {
			_ = os.Remove(part)
		}
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written != remaining {
		return fmt.Errorf("download %s: incomplete body (%d/%d bytes)", entry.ID, offset+written, entry.Bytes)
	}
	if err := imepack.VerifyBasePackFile(part, entry); err != nil {
		_ = os.Remove(part)
		return err
	}
	return os.Rename(part, dst)
}

var errPackOversize = errors.New("downloaded pack exceeds manifest size")

func copyWithContextLimit(ctx context.Context, dst io.Writer, src io.Reader, limit int64) (int64, error) {
	buf := make([]byte, imeBaseCopyBufSize)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if total+int64(n) > limit {
				return total, errPackOversize
			}
			w, writeErr := dst.Write(buf[:n])
			total += int64(w)
			if writeErr != nil {
				return total, writeErr
			}
			if w != n {
				return total, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

func validContentRangeStart(header string, wantStart, wantTotal int64) bool {
	prefix := fmt.Sprintf("bytes %d-", wantStart)
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	rest := strings.TrimPrefix(header, prefix)
	_, totalStr, ok := strings.Cut(rest, "/")
	if !ok {
		return false
	}
	if totalStr == "*" {
		return true
	}
	total, err := strconv.ParseInt(totalStr, 10, 64)
	return err == nil && total == wantTotal
}

// Service-to-store registry avoids altering Service struct layout in service.go.
type imeBaseStoreBinding struct {
	explicit bool
	store    *IMEBasePackStore
}

var (
	imeBaseStoresMu sync.Mutex
	imeBaseStores   = make(map[*Service]*imeBaseStoreBinding)
)

// SetIMEBasePackStore binds store to s for /api/compute/ime/packs/* serving.
// Passing nil explicitly disables the endpoints on s (preventing lazy default initialization).
func (s *Service) SetIMEBasePackStore(store *IMEBasePackStore) {
	imeBaseStoresMu.Lock()
	imeBaseStores[s] = &imeBaseStoreBinding{explicit: true, store: store}
	imeBaseStoresMu.Unlock()
	if s.closing != nil {
		go func() {
			<-s.closing
			imeBaseStoresMu.Lock()
			if cur := imeBaseStores[s]; cur != nil && cur.store == store {
				delete(imeBaseStores, s)
			}
			imeBaseStoresMu.Unlock()
		}()
	}
}
