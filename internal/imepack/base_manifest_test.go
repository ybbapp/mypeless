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
		{"lm-zh inside required packs", clone(func(m *BaseManifest) {
			m.Packs = append(m.Packs, BasePackEntry{
				ID: "lm-zh", File: "lm-zh.pack", Format: "mlm1", Bytes: 256,
				SHA256: strings.Repeat("d", 64), Path: "/api/compute/ime/packs/lm-zh.pack",
			})
		})},
		{"unknown optional id", clone(func(m *BaseManifest) {
			m.OptionalPacks = []BasePackEntry{{
				ID: "evil-lm", File: "lm-zh.pack", Format: "mlm1", Bytes: 256,
				SHA256: strings.Repeat("d", 64), Path: "/api/compute/ime/packs/lm-zh.pack",
			}}
		})},
		{"core pack inside optional", clone(func(m *BaseManifest) {
			m.OptionalPacks = []BasePackEntry{m.Packs[0]}
		})},
		{"duplicate optional id", clone(func(m *BaseManifest) {
			entry := BasePackEntry{
				ID: "lm-zh", File: "lm-zh.pack", Format: "mlm1", Bytes: 256,
				SHA256: strings.Repeat("d", 64), Path: "/api/compute/ime/packs/lm-zh.pack",
			}
			m.OptionalPacks = []BasePackEntry{entry, entry}
		})},
		{"optional bad file", clone(func(m *BaseManifest) {
			m.OptionalPacks = []BasePackEntry{{
				ID: "lm-zh", File: "other.pack", Format: "mlm1", Bytes: 256,
				SHA256: strings.Repeat("d", 64),
			}}
		})},
		{"optional bad format", clone(func(m *BaseManifest) {
			m.OptionalPacks = []BasePackEntry{{
				ID: "lm-zh", File: "lm-zh.pack", Format: "mpy1", Bytes: 256,
				SHA256: strings.Repeat("d", 64),
			}}
		})},
		{"optional too small", clone(func(m *BaseManifest) {
			m.OptionalPacks = []BasePackEntry{{
				ID: "lm-zh", File: "lm-zh.pack", Format: "mlm1", Bytes: 95,
				SHA256: strings.Repeat("d", 64),
			}}
		})},
		{"optional too large", clone(func(m *BaseManifest) {
			m.OptionalPacks = []BasePackEntry{{
				ID: "lm-zh", File: "lm-zh.pack", Format: "mlm1", Bytes: (68 << 20) + 1,
				SHA256: strings.Repeat("d", 64),
			}}
		})},
		{"optional bad path", clone(func(m *BaseManifest) {
			m.OptionalPacks = []BasePackEntry{{
				ID: "lm-zh", File: "lm-zh.pack", Format: "mlm1", Bytes: 256,
				SHA256: strings.Repeat("d", 64), Path: "/api/compute/ime/packs/base-zh.pack",
			}}
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateBaseManifest(tc.m); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestOptionalPacksManifestHelpersAndBackwardCompat(t *testing.T) {
	lmEntry := BasePackEntry{
		ID:     "lm-zh",
		File:   "lm-zh.pack",
		Format: "mlm1",
		Bytes:  1024,
		SHA256: strings.Repeat("d", 64),
	}
	m := &BaseManifest{
		Schema:  1,
		Version: "v2-abcdef012345",
		Tier:    "full",
		Packs: []BasePackEntry{
			{ID: "base-zh", File: "base-zh.pack", Format: "mpy1", Bytes: 128, SHA256: strings.Repeat("a", 64)},
			{ID: "base-en", File: "base-en.pack", Format: "mpy1", Bytes: 128, SHA256: strings.Repeat("b", 64)},
			{ID: "assoc-zh", File: "assoc-zh.pack", Format: "mpa1", Bytes: 128, SHA256: strings.Repeat("c", 64)},
		},
		OptionalPacks: []BasePackEntry{lmEntry},
	}
	if err := ValidateBaseManifest(m); err != nil {
		t.Fatalf("expected valid manifest with optional lm-zh, got %v", err)
	}
	norm := NormalizeBaseManifest(m)
	gotOpt, ok := norm.OptionalEntry("lm-zh")
	if !ok || gotOpt.Path != "/api/compute/ime/packs/lm-zh.pack" {
		t.Fatalf("OptionalEntry(lm-zh) = %+v, %v", gotOpt, ok)
	}
	if _, ok := norm.OptionalEntry("missing"); ok {
		t.Fatal("expected OptionalEntry(missing) to return false")
	}
	all := norm.AllEntries()
	if len(all) != 4 || all[3].ID != "lm-zh" {
		t.Fatalf("unexpected AllEntries: %+v", all)
	}
	if id, ok := BasePackIDByFile("lm-zh.pack"); !ok || id != "lm-zh" {
		t.Fatalf("BasePackIDByFile(lm-zh.pack) = %q, %v", id, ok)
	}

	// Backward compatibility proof: an old v0.3.215-v0.3.220 3-pack parser ignores optional_packs.
	raw, err := json.Marshal(norm)
	if err != nil {
		t.Fatal(err)
	}
	type legacyBaseManifest struct {
		Schema  int             `json:"schema"`
		Version string          `json:"version"`
		Tier    string          `json:"tier,omitempty"`
		Packs   []BasePackEntry `json:"packs"`
	}
	var legacy legacyBaseManifest
	if err := json.Unmarshal(raw, &legacy); err != nil {
		t.Fatalf("legacy parser failed to unmarshal manifest with optional_packs: %v", err)
	}
	if legacy.Schema != 1 || legacy.Version != norm.Version || len(legacy.Packs) != 3 {
		t.Fatalf("legacy parser got unexpected result: %+v", legacy)
	}
	if legacy.Packs[0].ID != "base-zh" || legacy.Packs[1].ID != "base-en" || legacy.Packs[2].ID != "assoc-zh" {
		t.Fatalf("legacy packs mismatch: %+v", legacy.Packs)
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

	lmData, lmSum := makeFakePack(MLM1Magic, 128)
	lmPath := filepath.Join(dir, "lm-zh.pack")
	if err := os.WriteFile(lmPath, lmData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyBasePackFile(lmPath, BasePackEntry{
		ID:     "lm-zh",
		File:   "lm-zh.pack",
		Format: "mlm1",
		Bytes:  int64(len(lmData)),
		SHA256: lmSum,
	}); err != nil {
		t.Fatalf("expected valid lm-zh pack, got %v", err)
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

	// Adding optional lm-zh.pack in dir2 must preserve the exact core Version
	// while exposing lm-zh under OptionalPacks for tier="full", and omitting it for tier="seed".
	lmData, lmSum := makeFakePack(MLM1Magic, 256)
	if err := os.WriteFile(filepath.Join(dir2, "lm-zh.pack"), lmData, 0o644); err != nil {
		t.Fatal(err)
	}
	mFullWithLM, err := BuildBaseManifestFromDir(dir2, "full")
	if err != nil {
		t.Fatal(err)
	}
	if mFullWithLM.Version != m2.Version {
		t.Fatalf("optional lm-zh must not change top-level Version: got %q, want %q", mFullWithLM.Version, m2.Version)
	}
	if len(mFullWithLM.Packs) != 3 {
		t.Fatalf("expected 3 core packs, got %d", len(mFullWithLM.Packs))
	}
	lmEntry, ok := mFullWithLM.OptionalEntry("lm-zh")
	if !ok || lmEntry.SHA256 != lmSum || lmEntry.Format != "mlm1" || lmEntry.Path != "/api/compute/ime/packs/lm-zh.pack" {
		t.Fatalf("unexpected optional lm-zh entry: %+v (%v)", lmEntry, ok)
	}
	mSeedWithLM, err := BuildBaseManifestFromDir(dir2, "seed")
	if err != nil {
		t.Fatal(err)
	}
	if len(mSeedWithLM.OptionalPacks) != 0 {
		t.Fatalf("seed tier must omit optional_packs, got %+v", mSeedWithLM.OptionalPacks)
	}
}
