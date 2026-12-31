package phonemic

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"weak"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/importer"
)

const (
	imeDomainsManifestPath = "/api/compute/ime/domains/manifest"
	imeDomainsEmptyRev     = "empty"
)

// IMEUserDomainManifestEntry describes a single user-imported domain pack
// served over LAN HTTP at /api/compute/ime/domains/manifest.
type IMEUserDomainManifestEntry struct {
	ID     string `json:"id"`
	File   string `json:"file"`
	Name   string `json:"name,omitempty"`
	Words  int    `json:"words,omitempty"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Path   string `json:"path"`
}

// IMEUserDomainManifest is the LAN HTTP manifest for user-imported domain packs.
type IMEUserDomainManifest struct {
	Schema   int                          `json:"schema"`
	Revision string                       `json:"revision"`
	Packs    []IMEUserDomainManifestEntry `json:"packs"`
}

// IMEUserDomainsStore wraps importer.UserDomainStore for LAN HTTP serving,
// desktop decoder loading, and desktop UI management via domain.UserDictionaryManager.
type IMEUserDomainsStore struct {
	store *importer.UserDomainStore
}

var _ domain.UserDictionaryManager = (*IMEUserDomainsStore)(nil)

// NewIMEUserDomainsStore wraps an importer.UserDomainStore.
func NewIMEUserDomainsStore(store *importer.UserDomainStore) *IMEUserDomainsStore {
	if store == nil {
		return nil
	}
	return &IMEUserDomainsStore{store: store}
}

// Raw returns the underlying importer.UserDomainStore.
func (u *IMEUserDomainsStore) Raw() *importer.UserDomainStore {
	if u == nil {
		return nil
	}
	return u.store
}

// Revision returns the current deterministic domains revision ("empty" or "u-<12hex>").
func (u *IMEUserDomainsStore) Revision() string {
	if u == nil || u.store == nil {
		return imeDomainsEmptyRev
	}
	rev := u.store.Revision()
	if rev == "" {
		return imeDomainsEmptyRev
	}
	return rev
}

// Manifest builds the LAN HTTP manifest with name, words, bytes, sha256, and canonical path.
func (u *IMEUserDomainsStore) Manifest() (*IMEUserDomainManifest, []byte) {
	if u == nil || u.store == nil {
		m := &IMEUserDomainManifest{
			Schema:   importer.UserDomainSchema,
			Revision: imeDomainsEmptyRev,
			Packs:    []IMEUserDomainManifestEntry{},
		}
		raw, _ := json.Marshal(m)
		raw = append(raw, '\n')
		return m, raw
	}
	entries := u.store.List()
	packs := make([]IMEUserDomainManifestEntry, 0, len(entries))
	for _, e := range entries {
		file := e.ID + ".pack"
		packs = append(packs, IMEUserDomainManifestEntry{
			ID:     e.ID,
			File:   file,
			Name:   e.Name,
			Words:  e.Words,
			Bytes:  e.Bytes,
			SHA256: e.SHA256,
			Path:   importer.UserDomainPathPrefix + file,
		})
	}
	m := &IMEUserDomainManifest{
		Schema:   importer.UserDomainSchema,
		Revision: u.Revision(),
		Packs:    packs,
	}
	raw, _ := json.Marshal(m)
	raw = append(raw, '\n')
	return m, raw
}

// PackFile resolves id to a verified on-disk regular pack file and entry.
func (u *IMEUserDomainsStore) PackFile(id string) (string, importer.UserDomainManifestEntry, bool) {
	if u == nil || u.store == nil {
		return "", importer.UserDomainManifestEntry{}, false
	}
	return u.store.PackFile(id)
}

// LoadPacks loads all installed user-*.pack MPY1 packs for desktop decoding.
func (u *IMEUserDomainsStore) LoadPacks() []*imepack.Pack {
	if u == nil || u.store == nil {
		return nil
	}
	return u.store.LoadPacks()
}

// ListUserDictionaries implements domain.UserDictionaryManager.
func (u *IMEUserDomainsStore) ListUserDictionaries() []domain.UserDictionaryInfo {
	if u == nil || u.store == nil {
		return nil
	}
	entries := u.store.List()
	out := make([]domain.UserDictionaryInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, domain.UserDictionaryInfo{
			ID:           e.ID,
			Name:         e.Name,
			SourceFormat: string(e.SourceFormat),
			Words:        e.Words,
			Bytes:        e.Bytes,
			SHA256:       e.SHA256,
			CreatedAt:    e.CreatedAt,
		})
	}
	return out
}

// ImportUserDictionary implements domain.UserDictionaryManager.
func (u *IMEUserDomainsStore) ImportUserDictionary(path string) (domain.UserDictionaryInfo, error) {
	if u == nil || u.store == nil {
		return domain.UserDictionaryInfo{}, errors.New("user dictionary store unavailable")
	}
	res, err := u.store.Import(path)
	if err != nil {
		if errors.Is(err, importer.ErrMaxPacksReached) {
			return domain.UserDictionaryInfo{}, domain.ErrUserDictionaryLimitReached
		}
		return domain.UserDictionaryInfo{}, err
	}
	return domain.UserDictionaryInfo{
		ID:           res.ID,
		Name:         res.Name,
		SourceFormat: string(res.Format),
		Words:        res.Words,
		Bytes:        int64(res.PackBytes),
		SHA256:       res.SHA256,
		Skipped:      res.Skipped,
		Truncated:    res.Truncated,
	}, nil
}

// DeleteUserDictionary implements domain.UserDictionaryManager.
func (u *IMEUserDomainsStore) DeleteUserDictionary(id string) error {
	if u == nil || u.store == nil {
		return errors.New("user dictionary store unavailable")
	}
	return u.store.Delete(id)
}

var (
	imeUserDomainsMu     sync.RWMutex
	imeUserDomainsBySvc  = make(map[weak.Pointer[Service]]*IMEUserDomainsStore)
)

// SetIMEUserDomainsStore binds a UserDomainStore to s for LAN HTTP serving
// (/api/compute/ime/domains/*), desktop IME decoding, and ime-updated push revisions.
func (s *Service) SetIMEUserDomainsStore(store *importer.UserDomainStore) {
	if s == nil {
		return
	}
	wp := weak.Make(s)
	wrapped := NewIMEUserDomainsStore(store)
	imeUserDomainsMu.Lock()
	if wrapped == nil {
		delete(imeUserDomainsBySvc, wp)
	} else {
		_, existed := imeUserDomainsBySvc[wp]
		imeUserDomainsBySvc[wp] = wrapped
		if !existed {
			runtime.AddCleanup(s, func(key weak.Pointer[Service]) {
				imeUserDomainsMu.Lock()
				delete(imeUserDomainsBySvc, key)
				imeUserDomainsMu.Unlock()
			}, wp)
		}
	}
	imeUserDomainsMu.Unlock()
}

func (s *Service) imeUserDomainsStore() *IMEUserDomainsStore {
	if s == nil {
		return nil
	}
	wp := weak.Make(s)
	imeUserDomainsMu.RLock()
	store := imeUserDomainsBySvc[wp]
	imeUserDomainsMu.RUnlock()
	return store
}

// IMEUserDomainsRevision returns the current user domain packs revision
// ("empty" when none or unbound, or "u-<12hex>").
func (s *Service) IMEUserDomainsRevision() string {
	return s.imeUserDomainsStore().Revision()
}

func (s *Service) handleIMEDomainManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusMethodNotAllowed)})
		return
	}
	_, raw := s.imeUserDomainsStore().Manifest()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(raw)
	}
}

func (s *Service) handleIMEDomainFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusMethodNotAllowed)})
		return
	}
	name := strings.TrimPrefix(r.URL.Path, importer.UserDomainPathPrefix)
	if r.URL.EscapedPath() != importer.UserDomainPathPrefix+name {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
		return
	}
	if !strings.HasSuffix(name, ".pack") {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
		return
	}
	id := strings.TrimSuffix(name, ".pack")
	if !importer.ValidUserDomainID(id) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
		return
	}
	store := s.imeUserDomainsStore()
	path, entry, ok := store.PackFile(id)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
		return
	}
	f, err := os.Open(path)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.Bytes {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": http.StatusText(http.StatusNotFound)})
		return
	}
	w.Header().Set("ETag", `"`+entry.SHA256+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, entry.File, info.ModTime(), f)
}
