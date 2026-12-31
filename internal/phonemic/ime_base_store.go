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
	DefaultIMEBasePrimaryRemoteURL = "https://github.com/ybbapp/mypeless/releases/download/ime-packs-latest"
	DefaultIMEBaseRemoteURL        = "https://github.com/ybbapp/mypeless/releases/latest/download"
	defaultIMEBaseBackoff          = 2 * time.Second
	defaultIMEBaseMaxRetries       = 4
	defaultIMEBaseCooldown         = 30 * time.Second
	defaultIMEBaseRefreshInterval  = 24 * time.Hour
	imeBaseLastCheckFile           = "ime-last-check.json"
	imeBaseMinFullZhBytes          = 5 << 20
	imeBaseCopyBufSize             = 64 << 10
	imeBaseManifestFetchLimit      = 64 << 10
	imeBaseMaxConcurrentDownloads  = 4
)

// IMEBasePackStoreOption configures an IMEBasePackStore.
type IMEBasePackStoreOption func(*IMEBasePackStore)

// WithIMEBaseStoreDir overrides the local persistent store directory.
func WithIMEBaseStoreDir(dir string) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.storeDir = strings.TrimSpace(dir) }
}

// WithIMEBaseRemoteURL overrides the remote release base URL (used for testing).
// Passing an empty string disables remote downloads completely.
func WithIMEBaseRemoteURL(base string) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) {
		s.remoteBase = strings.TrimRight(strings.TrimSpace(base), "/")
		s.remoteBaseSet = true
	}
}

// WithIMEBaseFallbackRemoteURL overrides the fallback remote release base URL.
func WithIMEBaseFallbackRemoteURL(base string) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) {
		s.fallbackRemoteBase = strings.TrimRight(strings.TrimSpace(base), "/")
		s.fallbackRemoteSet = true
	}
}

// WithIMEBaseRefreshInterval overrides the periodic cloud refresh interval (default 24h).
func WithIMEBaseRefreshInterval(d time.Duration) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.refreshInterval = d }
}

// WithIMEBaseNow overrides the clock source (used for testing).
func WithIMEBaseNow(fn func() time.Time) IMEBasePackStoreOption {
	return func(s *IMEBasePackStore) { s.now = fn }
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
	storeDir           string
	remoteBase         string
	remoteBaseSet      bool
	fallbackRemoteBase string
	fallbackRemoteSet  bool
	localDirs          []string
	hasLocalDirs       bool
	client             *http.Client
	backoff            time.Duration
	cooldown           time.Duration
	refreshInterval    time.Duration
	maxRetries         int
	disableRemote      bool
	baseCtx            context.Context
	now                func() time.Time

	updateMu       sync.Mutex
	mu             sync.RWMutex
	ready          bool
	manifest       *imepack.BaseManifest
	manifestJSON   []byte
	entries        map[string]imepack.BasePackEntry
	syncing        bool
	syncDone       chan struct{}
	retryAfter     time.Time
	refreshStarted bool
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
		storeDir:           DefaultIMEBaseStoreDir(),
		remoteBase:         DefaultIMEBasePrimaryRemoteURL,
		fallbackRemoteBase: DefaultIMEBaseRemoteURL,
		backoff:            defaultIMEBaseBackoff,
		cooldown:           defaultIMEBaseCooldown,
		refreshInterval:    defaultIMEBaseRefreshInterval,
		maxRetries:         defaultIMEBaseMaxRetries,
		now:                time.Now,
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
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

func (s *IMEBasePackStore) remoteURLs() []string {
	if s.disableRemote {
		return nil
	}
	if s.remoteBaseSet {
		if s.remoteBase == "" {
			return nil
		}
		out := []string{s.remoteBase}
		if s.fallbackRemoteSet && s.fallbackRemoteBase != "" && s.fallbackRemoteBase != s.remoteBase {
			out = append(out, s.fallbackRemoteBase)
		}
		return out
	}
	out := []string{DefaultIMEBasePrimaryRemoteURL}
	fallback := DefaultIMEBaseRemoteURL
	if s.fallbackRemoteSet {
		fallback = s.fallbackRemoteBase
	}
	if fallback != "" && fallback != DefaultIMEBasePrimaryRemoteURL {
		out = append(out, fallback)
	}
	return out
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
	entries := make(map[string]imepack.BasePackEntry, len(norm.Packs)+len(norm.OptionalPacks))
	for _, e := range norm.Packs {
		entries[e.ID] = e
	}
	for _, e := range norm.OptionalPacks {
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

// Start remembers ctx as the lifecycle context and kicks off non-blocking
// readiness checks and periodic 24h cloud update checks.
func (s *IMEBasePackStore) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	s.baseCtx = ctx
	s.mu.Unlock()
	s.EnsureAsync()
	s.startPeriodicRefresh(ctx)
}

// EnsureAsync triggers a non-blocking background sync if the store is not ready
// and no sync is currently running.
func (s *IMEBasePackStore) EnsureAsync() {
	s.mu.Lock()
	if s.ready || s.syncing || (!s.retryAfter.IsZero() && s.now().Before(s.retryAfter)) {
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
		if len(s.remoteURLs()) == 0 {
			return
		}
		if err := s.syncRemoteWithRetry(ctx); err != nil {
			s.mu.Lock()
			if !s.ready && s.cooldown > 0 {
				s.retryAfter = s.now().Add(s.cooldown)
			}
			s.mu.Unlock()
		}
	}()
}

// CheckForUpdatesNow synchronously checks remote lexicon releases (primary
// ime-packs-latest URL with automatic fallback to releases/latest/download) and
// downloads any updated core or optional packs (such as lm-zh.pack).
func (s *IMEBasePackStore) CheckForUpdatesNow(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(s.remoteURLs()) == 0 {
		return errors.New("remote IME base URL disabled")
	}
	return s.syncRemoteOnce(ctx)
}

func (s *IMEBasePackStore) startPeriodicRefresh(ctx context.Context) {
	if len(s.remoteURLs()) == 0 || s.refreshInterval <= 0 || ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	if s.refreshStarted {
		s.mu.Unlock()
		return
	}
	s.refreshStarted = true
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.refreshStarted = false
			s.mu.Unlock()
		}()

		// Wait for any in-flight startup EnsureAsync to settle first so we don't
		// duplicate the initial download.
		s.mu.RLock()
		done := s.syncDone
		syncing := s.syncing
		s.mu.RUnlock()
		if syncing && done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return
			}
		}

		for {
			if ctx.Err() != nil {
				return
			}
			lastCheck := s.readLastCheck()
			var wait time.Duration
			if !lastCheck.IsZero() {
				elapsed := s.now().Sub(lastCheck)
				if elapsed < s.refreshInterval {
					wait = s.refreshInterval - elapsed
				}
			}
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			if ctx.Err() != nil {
				return
			}
			if err := s.CheckForUpdatesNow(ctx); err != nil {
				retryWait := s.cooldown
				if retryWait <= 0 {
					retryWait = s.refreshInterval
				}
				if retryWait > s.refreshInterval {
					retryWait = s.refreshInterval
				}
				if retryWait < 50*time.Millisecond {
					retryWait = 50 * time.Millisecond
				}
				timer := time.NewTimer(retryWait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}
	}()
}

type imeBaseLastCheckRecord struct {
	LastCheck int64 `json:"lastCheck"`
}

func (s *IMEBasePackStore) readLastCheck() time.Time {
	data, err := os.ReadFile(filepath.Join(s.storeDir, imeBaseLastCheckFile))
	if err != nil {
		return time.Time{}
	}
	var rec imeBaseLastCheckRecord
	if json.Unmarshal(data, &rec) != nil || rec.LastCheck <= 0 {
		return time.Time{}
	}
	return time.Unix(rec.LastCheck, 0).UTC()
}

func (s *IMEBasePackStore) writeLastCheck(at time.Time) {
	if err := os.MkdirAll(s.storeDir, 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(imeBaseLastCheckRecord{LastCheck: at.UTC().Unix()})
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	tmp := filepath.Join(s.storeDir, imeBaseLastCheckFile+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return
	}
	_ = f.Sync()
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return
	}
	_ = os.Rename(tmp, filepath.Join(s.storeDir, imeBaseLastCheckFile))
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
	// Optional packs (e.g. lm-zh) never block core pack readiness if missing or corrupt.
	if len(m.OptionalPacks) > 0 {
		verifiedOpt := make([]imepack.BasePackEntry, 0, len(m.OptionalPacks))
		for _, entry := range m.OptionalPacks {
			if imepack.VerifyBasePackFile(filepath.Join(s.storeDir, entry.File), entry) == nil {
				verifiedOpt = append(verifiedOpt, entry)
			}
		}
		m.OptionalPacks = verifiedOpt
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
		installed, err := s.installFromLocalDir(dir, m)
		if err == nil {
			if s.setReady(installed) == nil {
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

func (s *IMEBasePackStore) installFromLocalDir(srcDir string, m *imepack.BaseManifest) (*imepack.BaseManifest, error) {
	if err := os.MkdirAll(s.storeDir, 0o755); err != nil {
		return nil, err
	}
	installEntry := func(entry imepack.BasePackEntry) error {
		src := filepath.Join(srcDir, entry.File)
		dst := filepath.Join(s.storeDir, entry.File)
		if sameFile(src, dst) {
			if imepack.VerifyBasePackFile(dst, entry) == nil {
				return nil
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
		return nil
	}
	for _, entry := range m.Packs {
		if err := installEntry(entry); err != nil {
			return nil, err
		}
	}
	installed := imepack.NormalizeBaseManifest(m)
	var installedOpt []imepack.BasePackEntry
	for _, entry := range installed.OptionalPacks {
		if err := installEntry(entry); err == nil {
			installedOpt = append(installedOpt, entry)
		}
	}
	installed.OptionalPacks = installedOpt
	if err := writeBaseManifestAtomic(s.storeDir, installed); err != nil {
		return nil, err
	}
	return installed, nil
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

func joinRemoteURL(base, name string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", errors.New("invalid IME base remote URL")
	}
	return u.JoinPath(name).String(), nil
}

func (s *IMEBasePackStore) isAlreadyUpToDate(remote *imepack.BaseManifest) bool {
	s.mu.RLock()
	cur := s.manifest
	ready := s.ready
	s.mu.RUnlock()
	if !ready || cur == nil || cur.Version != remote.Version {
		return false
	}
	for _, entry := range remote.Packs {
		if imepack.VerifyBasePackFile(filepath.Join(s.storeDir, entry.File), entry) != nil {
			return false
		}
	}
	if len(cur.OptionalPacks) != len(remote.OptionalPacks) {
		return false
	}
	for _, entry := range remote.OptionalPacks {
		existing, ok := cur.OptionalEntry(entry.ID)
		if !ok || existing.SHA256 != entry.SHA256 || existing.Bytes != entry.Bytes {
			return false
		}
		if imepack.VerifyBasePackFile(filepath.Join(s.storeDir, entry.File), entry) != nil {
			return false
		}
	}
	return true
}

func (s *IMEBasePackStore) syncRemoteOnce(ctx context.Context) error {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()

	bases := s.remoteURLs()
	if len(bases) == 0 {
		return errors.New("remote IME base URL disabled")
	}
	if err := os.MkdirAll(s.storeDir, 0o755); err != nil {
		return err
	}
	var lastErr error
	for _, base := range bases {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := s.syncRemoteFromBase(ctx, base)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func (s *IMEBasePackStore) syncRemoteFromBase(ctx context.Context, base string) error {
	manifestURL, err := joinRemoteURL(base, imepack.BaseManifestFileName)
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
	if s.isAlreadyUpToDate(norm) {
		s.writeLastCheck(s.now())
		return nil
	}
	installedOpt, err := s.downloadManifestPacksParallel(ctx, base, norm)
	if err != nil {
		return err
	}
	norm.OptionalPacks = installedOpt
	if err := writeBaseManifestAtomic(s.storeDir, norm); err != nil {
		return err
	}
	if err := s.setReady(norm); err != nil {
		return err
	}
	s.writeLastCheck(s.now())
	return nil
}

func (s *IMEBasePackStore) downloadManifestPacksParallel(ctx context.Context, base string, norm *imepack.BaseManifest) ([]imepack.BasePackEntry, error) {
	waveCtx, cancelWave := context.WithCancel(ctx)
	defer cancelWave()

	sem := make(chan struct{}, imeBaseMaxConcurrentDownloads)
	var (
		wg        sync.WaitGroup
		coreErrMu sync.Mutex
		coreErr   error
	)
	recordCoreErr := func(err error) {
		coreErrMu.Lock()
		if coreErr == nil {
			coreErr = err
		}
		coreErrMu.Unlock()
		cancelWave()
	}

	// Download all required core packs concurrently; any core failure cancels
	// sibling downloads immediately so bandwidth is not wasted.
	for _, entry := range norm.Packs {
		entry := entry
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-waveCtx.Done():
				return
			}
			if err := s.downloadPack(waveCtx, base, entry); err != nil {
				recordCoreErr(err)
			}
		}()
	}

	// Download optional packs (e.g. lm-zh.pack) concurrently in the same wave
	// with isolated error handling so optional failures never cancel or block
	// core 3-pack commitment.
	optOK := make([]bool, len(norm.OptionalPacks))
	for i, entry := range norm.OptionalPacks {
		i, entry := i, entry
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-waveCtx.Done():
				return
			}
			if err := s.downloadPack(waveCtx, base, entry); err == nil {
				optOK[i] = true
			}
		}()
	}

	wg.Wait()
	if coreErr != nil {
		return nil, coreErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var installedOpt []imepack.BasePackEntry
	for i, entry := range norm.OptionalPacks {
		if optOK[i] {
			installedOpt = append(installedOpt, entry)
		}
	}
	return installedOpt, nil
}

func (s *IMEBasePackStore) downloadPack(ctx context.Context, base string, entry imepack.BasePackEntry) error {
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

	packURL, err := joinRemoteURL(base, entry.File)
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
