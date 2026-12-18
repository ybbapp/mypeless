package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

const DefaultSourceURL = "https://models.dev/api.json"

type CatalogStatus struct {
	SourceURL  string
	ModelCount int
	UpdatedAt  time.Time
	FromCache  bool
	entries    []entry
}
type Catalog struct {
	path    string
	client  *http.Client
	mu      sync.RWMutex
	current CatalogStatus
}

func NewCatalog(path string, client *http.Client) *Catalog {
	if path == "" {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, "Library", "Application Support", buildinfo.DataDirName, "pricing-cache.json")
		}
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	return &Catalog{path: path, client: client}
}
func (catalog *Catalog) Lookup(provider, model string) (ModelPrice, string, bool) {
	catalog.mu.RLock()
	status := catalog.current
	catalog.mu.RUnlock()
	return status.Lookup(provider, model)
}
func (catalog *Catalog) EnsureLoaded(ctx context.Context, source string) (CatalogStatus, error) {
	return catalog.load(ctx, source, false)
}
func (catalog *Catalog) Refresh(ctx context.Context, source string) (CatalogStatus, error) {
	return catalog.load(ctx, source, true)
}

type diskCache struct {
	SourceURL string
	UpdatedAt time.Time
	Data      json.RawMessage
}

func (catalog *Catalog) load(ctx context.Context, source string, force bool) (CatalogStatus, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		source = DefaultSourceURL
	}
	catalog.mu.RLock()
	status := catalog.current
	catalog.mu.RUnlock()
	if status.SourceURL != source {
		status = CatalogStatus{SourceURL: source}
		var disk diskCache
		if data, err := os.ReadFile(catalog.path); err == nil && json.Unmarshal(data, &disk) == nil && disk.SourceURL == source {
			status.entries, _ = parse(disk.Data)
			status.ModelCount = len(status.entries)
			status.UpdatedAt = disk.UpdatedAt
		}
	}
	status.FromCache = true
	if force || status.ModelCount == 0 || time.Since(status.UpdatedAt) >= 24*time.Hour {
		data, err := catalog.fetch(ctx, source)
		var entries []entry
		if err == nil {
			entries, err = parse(data)
			if len(entries) == 0 && err == nil {
				err = errors.New("empty price catalog")
			}
		}
		if err != nil {
			if force || status.ModelCount == 0 {
				return status, err
			}
		} else {
			status = CatalogStatus{source, len(entries), time.Now(), false, entries}
			catalog.mu.Lock()
			defer catalog.mu.Unlock()
			catalog.current = status
			if catalog.path != "" {
				err = save(catalog.path, diskCache{source, status.UpdatedAt, data})
			}
			return status, err
		}
	}
	catalog.mu.Lock()
	catalog.current = status
	catalog.mu.Unlock()
	return status, nil
}
func (catalog *Catalog) fetch(ctx context.Context, source string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	resp, err := catalog.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}
func save(path string, disk diskCache) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "pricing-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(disk)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}
