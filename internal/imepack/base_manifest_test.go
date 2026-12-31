package imepack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeFakePack(magic string, bodyLen int) ([]byte, string) {
	data := make([]byte, len(magic)+bodyLen)
	copy(data, magic)
	for i := len(magic); i < len(data); i++ {
		data[i] = byte(i * 31)
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func writeFakeFullDir(t *testing.T, dir string) (map[string][]byte, map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]struct {
		magic string
		size  int
	}{
		"base-zh.pack":  {"MPY1", 256},
		"base-en.pack":  {"MPY1", 192},
		"assoc-zh.pack": {"MPA1", 128},
	}
	contents := make(map[string][]byte, len(files))
	hashes := make(map[string]string, len(files))
	for name, spec := range files {
		data, sum := makeFakePack(spec.magic, spec.size)
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
		contents[name] = data
		hashes[name] = sum
	}
	return contents, hashes
}

func TestValidateBaseManifest(t *testing.T) {
	valid := &BaseManifest{
		Schema:  1,
		Version: "v2-abcdef012345",
		Tier:    "full",
		Packs: []BasePackEntry{
			{ID: "base-zh", File: "base-zh.pack", Format: "mpy1", Bytes: 128, SHA256: strings.Repeat("a", 64), Path: "/api/compute/ime/packs/base-zh.pack"},
			{ID: "base-en", File: "base-en.pack", Format: "mpy1", Bytes: 128, SHA256: strings.Repeat("b", 64), Path: "/api/compute/ime/packs/base-en.pack"},
			{ID: "assoc-zh", File: "assoc-zh.pack", Format: "mpa1", Bytes: 128, SHA256: strings.Repeat("c", 64), Path: "/api/compute/ime/packs/assoc-zh.pack"},
		},
	}
	if err := ValidateBaseManifest(valid); err != nil {
		t.Fatalf("expected valid manifest, got %v", err)
	}

	clone := func(fn func(*BaseManifest)) *BaseManifest {
		b, _ := json.Marshal(valid)
		var m BaseManifest
		_ = json.Unmarshal(b, &m)
		fn(&m)
		return &m
	}

	cases := []struct {
		name string
		m    *BaseManifest
	}{
		{"nil", nil},
		{"bad schema", clone(func(m *BaseManifest) { m.Schema = 2 })},
		{"empty version", clone(func(m *BaseManifest) { m.Version = "" })},
		{"version traversal", clone(func(m *BaseManifest) { m.Version = "../v2" })},
		{"bad tier", clone(func(m *BaseManifest) { m.Tier = "hack" })},
		{"missing pack", clone(func(m *BaseManifest) { m.Packs = m.Packs[:2] })},
		{"duplicate id", clone(func(m *BaseManifest) { m.Packs[2].ID = "base-zh"; m.Packs[2].File = "base-zh.pack"; m.Packs[2].Format = "mpy1" })},
		{"unknown id", clone(func(m *BaseManifest) { m.Packs[0].ID = "evil" })},
		{"file traversal", clone(func(m *BaseManifest) { m.Packs[0].File = "../base-zh.pack" })},
		{"file mismatch", clone(func(m *BaseManifest) { m.Packs[0].File = "base-en.pack" })},
		{"format mismatch", clone(func(m *BaseManifest) { m.Packs[2].Format = "mpy1" })},
		{"base-zh too large", clone(func(m *BaseManifest) { m.Packs[0].Bytes = (48 << 20) + 1 })},
		{"base-en too large", clone(func(m *BaseManifest) { m.Packs[1].Bytes = (16 << 20) + 1 })},
		{"assoc-zh too large", clone(func(m *BaseManifest) { m.Packs[2].Bytes = (16 << 20) + 1 })},
		{"bytes too small", clone(func(m *BaseManifest) { m.Packs[0].Bytes = 10 })},
		{"uppercase sha", clone(func(m *BaseManifest) { m.Packs[0].SHA256 = strings.Repeat("A", 64) })},
		{"short sha", clone(func(m *BaseManifest) { m.Packs[0].SHA256 = "abcd" })},
		{"bad path traversal", clone(func(m *BaseManifest) { m.Packs[0].Path = "/api/compute/ime/packs/../secret" })},
		{"bad path mismatch", clone(func(m *BaseManifest) { m.Packs[0].Path = "/api/compute/ime/packs/base-en.pack" })},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateBaseManifest(tc.m); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestVerifyBasePackFile(t *testing.T) {
	dir := t.TempDir()
	data, sum := makeFakePack("MPY1", 70<<10) // larger than 64 KiB buffer to test multi-chunk streaming
	path := filepath.Join(dir, "base-zh.pack")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	entry := BasePackEntry{
		ID:     "base-zh",
		File:   "base-zh.pack",
		Format: "mpy1",
		Bytes:  int64(len(data)),
		SHA256: sum,
	}
	if err := VerifyBasePackFile(path, entry); err != nil {
		t.Fatalf("expected valid pack, got %v", err)
	}

	badSHA := entry
	badSHA.SHA256 = strings.Repeat("0", 64)
	if err := VerifyBasePackFile(path, badSHA); err == nil {
		t.Fatal("expected sha256 mismatch error")
	}

	badSize := entry
	badSize.Bytes--
	if err := VerifyBasePackFile(path, badSize); err == nil {
		t.Fatal("expected size mismatch error")
	}

	badMagicData, badMagicSum := makeFakePack("BAD!", 128)
	badMagicPath := filepath.Join(dir, "bad.pack")
	if err := os.WriteFile(badMagicPath, badMagicData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyBasePackFile(badMagicPath, BasePackEntry{
		ID:     "base-zh",
		File:   "base-zh.pack",
		Format: "mpy1",
		Bytes:  int64(len(badMagicData)),
		SHA256: badMagicSum,
	}); err == nil {
		t.Fatal("expected magic mismatch error")
	}

	assocData, assocSum := makeFakePack("MPA1", 128)
	assocPath := filepath.Join(dir, "assoc-zh.pack")
	if err := os.WriteFile(assocPath, assocData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyBasePackFile(assocPath, BasePackEntry{
		ID:     "assoc-zh",
		File:   "assoc-zh.pack",
		Format: "mpa1",
		Bytes:  int64(len(assocData)),
		SHA256: assocSum,
	}); err != nil {
		t.Fatalf("expected valid assoc pack, got %v", err)
	}
}

func TestBuildBaseManifestFromDirDeterministicAndReuse(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	writeFakeFullDir(t, dir1)
	writeFakeFullDir(t, dir2)

	m1, err := BuildBaseManifestFromDir(dir1, "full")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := BuildBaseManifestFromDir(dir2, "full")
	if err != nil {
		t.Fatal(err)
	}
	if m1.Version != m2.Version || !strings.HasPrefix(m1.Version, "v2-") || len(m1.Version) != len("v2-")+12 {
		t.Fatalf("non-deterministic or invalid version: %q vs %q", m1.Version, m2.Version)
	}
	if err := ValidateBaseManifest(m1); err != nil {
		t.Fatalf("built manifest invalid: %v", err)
	}
	for _, p := range m1.Packs {
		if p.Path != BasePackPathPrefix+p.File {
			t.Fatalf("unexpected path %q", p.Path)
		}
	}

	// Existing valid manifest with custom version is reused when files match.
	reused := *m1
	reused.Version = "v2-customreuse"
	raw, err := json.Marshal(&reused)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir1, BaseManifestFileName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	mReused, err := BuildBaseManifestFromDir(dir1, "full")
	if err != nil {
		t.Fatal(err)
	}
	if mReused.Version != "v2-customreuse" {
		t.Fatalf("expected manifest reuse, got %q", mReused.Version)
	}

	// Tampered file invalidates reuse and recomputes manifest.
	zhPath := filepath.Join(dir1, "base-zh.pack")
	b, _ := os.ReadFile(zhPath)
	b[len(b)-1] ^= 0xff
	if err := os.WriteFile(zhPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	mRebuilt, err := BuildBaseManifestFromDir(dir1, "full")
	if err != nil {
		t.Fatal(err)
	}
	if mRebuilt.Version == "v2-customreuse" || mRebuilt.Version == m1.Version {
		t.Fatalf("expected recomputed version after tamper, got %q", mRebuilt.Version)
	}
}
