package phonemic

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack/importer"
)

func TestComputeIMEDomainsManifestAndDownload(t *testing.T) {
	dir := t.TempDir()
	rawStore, err := importer.NewUserDomainStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}

	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	service.SetIMEUserDomainsStore(rawStore)
	// Domain serving must work even with nil compute backend.
	handler := service.computeHandler(room, nil)
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))

	// 1. Unauthenticated requests -> 401.
	for _, p := range []string{"/api/compute/ime/domains/manifest", "/api/compute/ime/domains/user-demo.pack"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s: got %d, want 401", p, rec.Code)
		}
	}

	// 2. Empty manifest -> 200 with schema=1, revision="empty", packs=[] (non-null).
	req := httptest.NewRequest(http.MethodGet, "/api/compute/ime/domains/manifest", nil)
	req.Header.Set("Authorization", bearer)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty manifest: got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"packs":[]`) {
		t.Fatalf("expected empty JSON array packs:[], got %s", rec.Body.String())
	}
	var emptyManifest IMEUserDomainManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyManifest); err != nil {
		t.Fatal(err)
	}
	if emptyManifest.Schema != 1 || emptyManifest.Revision != "empty" || len(emptyManifest.Packs) != 0 {
		t.Fatalf("unexpected empty manifest: %+v", emptyManifest)
	}

	// HEAD manifest -> 200 with empty body.
	req = httptest.NewRequest(http.MethodHead, "/api/compute/ime/domains/manifest", nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD manifest: got %d len=%d", rec.Code, rec.Body.Len())
	}

	// POST manifest -> 405.
	req = httptest.NewRequest(http.MethodPost, "/api/compute/ime/domains/manifest", nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST manifest: got %d, want 405", rec.Code)
	}

	// 3. Import a user dictionary via domain.UserDictionaryManager wrapper.
	mgr := NewIMEUserDomainsStore(rawStore)
	txtPath := filepath.Join(t.TempDir(), "medical.txt")
	if err := os.WriteFile(txtPath, []byte("心肌梗塞\txin ji geng se\t9000\n肺栓塞\tfei shuan se\t8000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := mgr.ImportUserDictionary(txtPath)
	if err != nil {
		t.Fatalf("ImportUserDictionary: %v", err)
	}
	if !strings.HasPrefix(info.ID, "user-") || info.Words != 2 || info.SourceFormat != "txt" {
		t.Fatalf("unexpected imported info: %+v", info)
	}

	// Manifest now includes the pack with name, words, bytes, sha256, and canonical path.
	req = httptest.NewRequest(http.MethodGet, "/api/compute/ime/domains/manifest", nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("populated manifest: got %d", rec.Code)
	}
	var gotManifest IMEUserDomainManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &gotManifest); err != nil {
		t.Fatal(err)
	}
	if gotManifest.Schema != 1 || !strings.HasPrefix(gotManifest.Revision, "u-") || len(gotManifest.Packs) != 1 {
		t.Fatalf("unexpected populated manifest: %+v", gotManifest)
	}
	entry := gotManifest.Packs[0]
	if entry.ID != info.ID || entry.File != info.ID+".pack" || entry.Name != "medical" || entry.Words != 2 || entry.Bytes != info.Bytes || entry.SHA256 != info.SHA256 || entry.Path != "/api/compute/ime/domains/"+info.ID+".pack" {
		t.Fatalf("unexpected manifest entry: %+v", entry)
	}

	// 4. Traversal, non-user prefix, uppercase, missing suffix -> 404.
	for _, bad := range []string{
		"/api/compute/ime/domains/../../etc/passwd",
		"/api/compute/ime/domains/%2e%2e/" + entry.File,
		"/api/compute/ime/domains/tech-ai-dev.pack",
		"/api/compute/ime/domains/user-UPPER.pack",
		"/api/compute/ime/domains/user-missing.pack",
		"/api/compute/ime/domains/" + info.ID,
		"/api/compute/ime/domains/" + entry.File + "/extra",
		"/api/compute/ime/domains/user-" + strings.Repeat("a", 49) + ".pack",
	} {
		req = httptest.NewRequest(http.MethodGet, bad, nil)
		req.Header.Set("Authorization", bearer)
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("bad domain path %s: got %d, want 404", bad, rec.Code)
		}
	}

	// 5. Full download, HEAD, Range 206, If-None-Match 304.
	packPath, _, ok := rawStore.PackFile(info.ID)
	if !ok {
		t.Fatal("missing pack file on disk")
	}
	wantBytes, err := os.ReadFile(packPath)
	if err != nil {
		t.Fatal(err)
	}
	wantETag := `"` + entry.SHA256 + `"`

	req = httptest.NewRequest(http.MethodGet, entry.Path, nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), wantBytes) {
		t.Fatalf("full download: got %d len=%d want=%d", rec.Code, rec.Body.Len(), len(wantBytes))
	}
	if rec.Header().Get("ETag") != wantETag || rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("unexpected headers: %v", rec.Header())
	}

	// HEAD pack -> 200 with ETag and empty body.
	req = httptest.NewRequest(http.MethodHead, entry.Path, nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("ETag") != wantETag {
		t.Fatalf("HEAD pack: got %d len=%d etag=%q", rec.Code, rec.Body.Len(), rec.Header().Get("ETag"))
	}

	// Range -> 206.
	req = httptest.NewRequest(http.MethodGet, entry.Path, nil)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("Range", "bytes=0-31")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), wantBytes[:32]) {
		t.Fatalf("Range pack: got %d len=%d", rec.Code, rec.Body.Len())
	}

	// If-None-Match -> 304.
	req = httptest.NewRequest(http.MethodGet, entry.Path, nil)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("If-None-Match", wantETag)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("304 pack: got %d len=%d", rec.Code, rec.Body.Len())
	}

	// 6. Desktop imeDecoderCache loads installed user-*.pack and refreshes on delete.
	cache := &imeDecoderCache{packDirs: []string{t.TempDir()}}
	avail, hits := cache.decodeWithDomains(nil, service.imeUserDomainsStore(), imeDecodeCommand{
		Gen: 1, Mode: "zh", Raw: "xinjigengse", Limit: 8,
	})
	if !avail || len(hits) == 0 || hits[0].Text != "心肌梗塞" {
		t.Fatalf("expected desktop decoder to surface user domain word 心肌梗塞, got avail=%v hits=%+v", avail, hits)
	}

	// Delete removes it from manifest, HTTP 404, and desktop decoder cache.
	if err := mgr.DeleteUserDictionary(info.ID); err != nil {
		t.Fatal(err)
	}
	avail, hits = cache.decodeWithDomains(nil, service.imeUserDomainsStore(), imeDecodeCommand{
		Gen: 2, Mode: "zh", Raw: "xinjigengse", Limit: 8,
	})
	if avail || len(hits) != 0 {
		t.Fatalf("expected deleted domain word gone from decoder cache, got avail=%v hits=%+v", avail, hits)
	}
	req = httptest.NewRequest(http.MethodGet, entry.Path, nil)
	req.Header.Set("Authorization", bearer)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted pack should 404, got %d", rec.Code)
	}
}

func TestIMEUserDomainsManagerLimitError(t *testing.T) {
	rawStore, err := importer.NewUserDomainStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewIMEUserDomainsStore(rawStore)
	srcDir := t.TempDir()
	for i := 1; i <= domain.MaxUserDictionaries; i++ {
		p := filepath.Join(srcDir, fmt.Sprintf("dict%d.txt", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("测试词\tce shi ci\t%d\n", 1000+i)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.ImportUserDictionary(p); err != nil {
			t.Fatalf("import %d: %v", i, err)
		}
	}
	if got := len(mgr.ListUserDictionaries()); got != domain.MaxUserDictionaries {
		t.Fatalf("list len = %d, want %d", got, domain.MaxUserDictionaries)
	}
	p5 := filepath.Join(srcDir, "dict5.txt")
	if err := os.WriteFile(p5, []byte("超限词\tchao xian ci\t100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ImportUserDictionary(p5); !errors.Is(err, domain.ErrUserDictionaryLimitReached) {
		t.Fatalf("5th import err = %v, want ErrUserDictionaryLimitReached", err)
	}
}
