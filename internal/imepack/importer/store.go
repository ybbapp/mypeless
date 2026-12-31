package importer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/imepack"
)

const (
	UserDomainSchema     = 1
	UserDomainIndexFile  = "user-domains.json"
	UserDomainPathPrefix = "/api/compute/ime/domains/"
	userDomainEmptyRev   = "empty"
	userDomainIndexLimit = 64 << 10
)

var userDomainIDPattern = regexp.MustCompile(`^user-[a-z0-9-]{1,48}$`)

// ValidUserDomainID reports whether id matches the strict ^user-[a-z0-9-]{1,48}$ contract.
func ValidUserDomainID(id string) bool {
	if !userDomainIDPattern.MatchString(id) {
		return false
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return false
	}
	return true
}

// UserDomainEntry stores desktop metadata for an installed user dictionary pack.
type UserDomainEntry struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	SourceFormat Format `json:"sourceFormat"`
	Words        int    `json:"words"`
	Bytes        int64  `json:"bytes"`
	SHA256       string `json:"sha256"`
	CreatedAt    int64  `json:"createdAt"`
}

// UserDomainIndex is the on-disk schema=1 user-domains.json index.
type UserDomainIndex struct {
	Schema   int               `json:"schema"`
	Revision string            `json:"revision"`
	Packs    []UserDomainEntry `json:"packs"`
}

// UserDomainManifestEntry is a single entry served over LAN HTTP /api/compute/ime/domains/manifest.
type UserDomainManifestEntry struct {
	ID     string `json:"id"`
	File   string `json:"file"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Path   string `json:"path"`
}

// UserDomainManifest is the LAN HTTP manifest served to paired mobile clients.
type UserDomainManifest struct {
	Schema   int                       `json:"schema"`
	Revision string                    `json:"revision"`
	Packs    []UserDomainManifestEntry `json:"packs"`
}

// DefaultUserDomainsDir returns ~/Library/Application Support/Mypeless/ime/domains on macOS
// (or the platform user config dir equivalent).
func DefaultUserDomainsDir() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "Mypeless", "ime", "domains"), nil
}

// UserDomainStore manages user-imported MPY1 domain packs and their atomic JSON index.
type UserDomainStore struct {
	dir          string
	readings     *imepack.ReadingTable
	readingsPath string

	mu       sync.RWMutex
	index    UserDomainIndex
	onChange func()
	now      func() time.Time
}

// NewUserDomainStore opens or initializes a UserDomainStore rooted at dir.
// If dir is empty, DefaultUserDomainsDir is used.
func NewUserDomainStore(dir string, readings *imepack.ReadingTable) (*UserDomainStore, error) {
	if dir == "" {
		var err error
		dir, err = DefaultUserDomainsDir()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &UserDomainStore{
		dir:      dir,
		readings: readings,
		index: UserDomainIndex{
			Schema:   UserDomainSchema,
			Revision: userDomainEmptyRev,
			Packs:    []UserDomainEntry{},
		},
		now: time.Now,
	}
	if err := s.loadIndex(); err != nil {
		return nil, err
	}
	return s, nil
}

// NewUserDomainStoreWithReadingsFile opens a UserDomainStore that lazily loads
// readings.tsv from readingsPath if present.
func NewUserDomainStoreWithReadingsFile(dir, readingsPath string) (*UserDomainStore, error) {
	var tbl *imepack.ReadingTable
	if readingsPath != "" {
		if loaded, err := imepack.LoadReadingTableFile(readingsPath); err == nil {
			tbl = loaded
		}
	}
	s, err := NewUserDomainStore(dir, tbl)
	if err != nil {
		return nil, err
	}
	s.readingsPath = readingsPath
	return s, nil
}

// SetOnChange registers a callback invoked asynchronously-safe (outside store lock)
// whenever packs are imported or deleted.
func (s *UserDomainStore) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Dir returns the store root directory.
func (s *UserDomainStore) Dir() string {
	return s.dir
}

// Revision returns the current deterministic revision ("empty" or "u-<12hex>").
func (s *UserDomainStore) Revision() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.index.Revision
}

// List returns a copy of all installed user domain packs.
func (s *UserDomainStore) List() []UserDomainEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.index.Packs)
}

// Import reads, parses, compiles, and installs an external dictionary file.
func (s *UserDomainStore) Import(path string) (ImportResult, error) {
	s.mu.RLock()
	if len(s.index.Packs) >= MaxUserPacks {
		s.mu.RUnlock()
		return ImportResult{}, ErrMaxPacksReached
	}
	tbl := s.resolveReadingsLocked()
	s.mu.RUnlock()

	res, err := ImportFile(path, tbl)
	if err != nil {
		return ImportResult{}, err
	}
	return s.installCompiled(res)
}

// ImportBytes parses, compiles, and installs an external dictionary from memory.
func (s *UserDomainStore) ImportBytes(name string, format Format, data []byte) (ImportResult, error) {
	s.mu.RLock()
	if len(s.index.Packs) >= MaxUserPacks {
		s.mu.RUnlock()
		return ImportResult{}, ErrMaxPacksReached
	}
	tbl := s.resolveReadingsLocked()
	s.mu.RUnlock()

	res, err := ImportBytes(name, format, data, tbl)
	if err != nil {
		return ImportResult{}, err
	}
	return s.installCompiled(res)
}

func (s *UserDomainStore) resolveReadingsLocked() *imepack.ReadingTable {
	if s.readings != nil {
		return s.readings
	}
	if s.readingsPath != "" {
		if loaded, err := imepack.LoadReadingTableFile(s.readingsPath); err == nil {
			return loaded
		}
	}
	return nil
}

func (s *UserDomainStore) installCompiled(res ImportResult) (ImportResult, error) {
	if len(res.Pack) < imepack.Header || len(res.Pack) > MaxPackBytes {
		return ImportResult{}, fmt.Errorf("invalid compiled pack size %d", len(res.Pack))
	}

	var cb func()
	s.mu.Lock()
	if len(s.index.Packs) >= MaxUserPacks {
		s.mu.Unlock()
		return ImportResult{}, ErrMaxPacksReached
	}

	id := s.allocateIDLocked(res.Name)
	packPath := filepath.Join(s.dir, id+".pack")
	if err := writeFileAtomic(packPath, res.Pack); err != nil {
		s.mu.Unlock()
		return ImportResult{}, err
	}

	entry := UserDomainEntry{
		ID:           id,
		Name:         res.Name,
		SourceFormat: res.Format,
		Words:        res.Words,
		Bytes:        int64(len(res.Pack)),
		SHA256:       res.SHA256,
		CreatedAt:    s.now().Unix(),
	}
	nextPacks := append(slices.Clone(s.index.Packs), entry)
	nextIndex := UserDomainIndex{
		Schema:   UserDomainSchema,
		Revision: computeUserDomainsRevision(nextPacks),
		Packs:    nextPacks,
	}
	if err := s.writeIndexLocked(nextIndex); err != nil {
		_ = os.Remove(packPath)
		s.mu.Unlock()
		return ImportResult{}, err
	}
	s.index = nextIndex
	cb = s.onChange
	s.mu.Unlock()

	if cb != nil {
		cb()
	}

	res.ID = id
	return res, nil
}

// Delete removes an installed user domain pack by ID and updates user-domains.json atomically.
func (s *UserDomainStore) Delete(id string) error {
	if !ValidUserDomainID(id) {
		return ErrInvalidPackID
	}

	var cb func()
	s.mu.Lock()
	idx := -1
	for i, p := range s.index.Packs {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return ErrPackNotFound
	}

	nextPacks := make([]UserDomainEntry, 0, len(s.index.Packs)-1)
	nextPacks = append(nextPacks, s.index.Packs[:idx]...)
	nextPacks = append(nextPacks, s.index.Packs[idx+1:]...)
	nextIndex := UserDomainIndex{
		Schema:   UserDomainSchema,
		Revision: computeUserDomainsRevision(nextPacks),
		Packs:    nextPacks,
	}
	// Commit index before removing the pack file so readers never observe a dangling entry.
	if err := s.writeIndexLocked(nextIndex); err != nil {
		s.mu.Unlock()
		return err
	}
	s.index = nextIndex
	packPath := filepath.Join(s.dir, id+".pack")
	_ = os.Remove(packPath)
	cb = s.onChange
	s.mu.Unlock()

	if cb != nil {
		cb()
	}
	return nil
}

// Manifest returns the current LAN HTTP manifest and its JSON encoding.
func (s *UserDomainStore) Manifest() (*UserDomainManifest, []byte) {
	s.mu.RLock()
	packs := make([]UserDomainManifestEntry, 0, len(s.index.Packs))
	for _, p := range s.index.Packs {
		file := p.ID + ".pack"
		packs = append(packs, UserDomainManifestEntry{
			ID:     p.ID,
			File:   file,
			Bytes:  p.Bytes,
			SHA256: p.SHA256,
			Path:   UserDomainPathPrefix + file,
		})
	}
	m := &UserDomainManifest{
		Schema:   UserDomainSchema,
		Revision: s.index.Revision,
		Packs:    packs,
	}
	s.mu.RUnlock()

	raw, _ := json.Marshal(m)
	raw = append(raw, '\n')
	return m, raw
}

// PackFile resolves id to a verified on-disk regular pack file path and manifest entry.
// Any ID failing ^user-[a-z0-9-]{1,48}$ validation (including path traversal) is rejected.
func (s *UserDomainStore) PackFile(id string) (string, UserDomainManifestEntry, bool) {
	if !ValidUserDomainID(id) {
		return "", UserDomainManifestEntry{}, false
	}

	s.mu.RLock()
	var found *UserDomainEntry
	for i := range s.index.Packs {
		if s.index.Packs[i].ID == id {
			e := s.index.Packs[i]
			found = &e
			break
		}
	}
	s.mu.RUnlock()

	if found == nil {
		return "", UserDomainManifestEntry{}, false
	}
	file := found.ID + ".pack"
	fullPath := filepath.Join(s.dir, file)
	// Use Lstat so symlinks are never followed.
	info, err := os.Lstat(fullPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() != found.Bytes {
		return "", UserDomainManifestEntry{}, false
	}
	return fullPath, UserDomainManifestEntry{
		ID:     found.ID,
		File:   file,
		Bytes:  found.Bytes,
		SHA256: found.SHA256,
		Path:   UserDomainPathPrefix + file,
	}, true
}

// LoadPacks parses and returns all valid installed user domain MPY1 packs.
func (s *UserDomainStore) LoadPacks() []*imepack.Pack {
	entries := s.List()
	if len(entries) == 0 {
		return nil
	}
	packs := make([]*imepack.Pack, 0, len(entries))
	for _, e := range entries {
		path, _, ok := s.PackFile(e.ID)
		if !ok {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) > MaxPackBytes {
			continue
		}
		p, err := imepack.Parse(raw)
		if err != nil || p.Personal {
			continue
		}
		packs = append(packs, p)
	}
	return packs
}

func (s *UserDomainStore) loadIndex() error {
	indexPath := filepath.Join(s.dir, UserDomainIndexFile)
	f, err := os.Open(indexPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, userDomainIndexLimit+1))
	if err != nil {
		return err
	}
	if len(raw) > userDomainIndexLimit {
		return errors.New("user-domains.json exceeds size limit")
	}

	var idx UserDomainIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return err
	}
	if idx.Schema != UserDomainSchema {
		return fmt.Errorf("unsupported user-domains.json schema %d", idx.Schema)
	}
	if len(idx.Packs) > MaxUserPacks {
		return ErrMaxPacksReached
	}

	seen := make(map[string]struct{}, len(idx.Packs))
	validPacks := make([]UserDomainEntry, 0, len(idx.Packs))
	for _, p := range idx.Packs {
		if !ValidUserDomainID(p.ID) {
			return fmt.Errorf("%w: %q", ErrInvalidPackID, p.ID)
		}
		if _, dup := seen[p.ID]; dup {
			return fmt.Errorf("duplicate user domain id %q", p.ID)
		}
		if p.Bytes < imepack.Header || p.Bytes > MaxPackBytes || !imepack.Hex(p.SHA256, 32) {
			return fmt.Errorf("invalid user domain metadata for %q", p.ID)
		}
		packPath := filepath.Join(s.dir, p.ID+".pack")
		info, statErr := os.Lstat(packPath)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != p.Bytes {
			continue
		}
		seen[p.ID] = struct{}{}
		validPacks = append(validPacks, p)
	}

	s.index = UserDomainIndex{
		Schema:   UserDomainSchema,
		Revision: computeUserDomainsRevision(validPacks),
		Packs:    validPacks,
	}
	return nil
}

func (s *UserDomainStore) writeIndexLocked(idx UserDomainIndex) error {
	if idx.Packs == nil {
		idx.Packs = []UserDomainEntry{}
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFileAtomic(filepath.Join(s.dir, UserDomainIndexFile), raw)
}

func (s *UserDomainStore) allocateIDLocked(name string) string {
	baseSlug := makeSlug(name)
	existing := make(map[string]struct{}, len(s.index.Packs))
	for _, p := range s.index.Packs {
		existing[p.ID] = struct{}{}
	}
	candidate := "user-" + baseSlug
	if _, used := existing[candidate]; !used && ValidUserDomainID(candidate) {
		return candidate
	}
	for n := 2; ; n++ {
		suffix := "-" + strconv.Itoa(n)
		maxBase := 48 - len(suffix)
		trimmed := baseSlug
		if len(trimmed) > maxBase {
			trimmed = strings.TrimRight(trimmed[:maxBase], "-")
		}
		if trimmed == "" {
			trimmed = "dict"
		}
		candidate = "user-" + trimmed + suffix
		if _, used := existing[candidate]; !used && ValidUserDomainID(candidate) {
			return candidate
		}
	}
}

func makeSlug(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 48 {
		slug = strings.TrimRight(slug[:48], "-")
	}
	if slug == "" {
		sum := sha256.Sum256([]byte(name))
		slug = hex.EncodeToString(sum[:4])
	}
	return slug
}

func computeUserDomainsRevision(packs []UserDomainEntry) string {
	if len(packs) == 0 {
		return userDomainEmptyRev
	}
	sorted := slices.Clone(packs)
	slices.SortFunc(sorted, func(a, b UserDomainEntry) int {
		return strings.Compare(a.ID, b.ID)
	})
	h := sha256.New()
	for _, p := range sorted {
		_, _ = io.WriteString(h, p.ID+"\x00"+strconv.FormatInt(p.Bytes, 10)+"\x00"+p.SHA256+"\n")
	}
	return "u-" + hex.EncodeToString(h.Sum(nil))[:12]
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".user-domain-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
