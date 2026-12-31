package imepack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	BaseManifestSchema   = 1
	BaseManifestFileName = "ime-base-manifest.json"
	BasePackPathPrefix   = "/api/compute/ime/packs/"
	baseManifestMaxBytes = 64 << 10
	baseHashBufSize      = 64 << 10
)

type basePackSpec struct {
	id        string
	file      string
	format    string
	magic     string
	minHeader int64
	maxBytes  int64
}

var basePackSpecs = []basePackSpec{
	{id: "base-zh", file: "base-zh.pack", format: "mpy1", magic: "MPY1", minHeader: Header, maxBytes: 48 << 20},
	{id: "base-en", file: "base-en.pack", format: "mpy1", magic: "MPY1", minHeader: Header, maxBytes: 16 << 20},
	{id: "assoc-zh", file: "assoc-zh.pack", format: "mpa1", magic: "MPA1", minHeader: 64, maxBytes: 16 << 20},
}

var optionalPackSpecs = []basePackSpec{
	{id: "lm-zh", file: "lm-zh.pack", format: "mlm1", magic: MLM1Magic, minHeader: MLM1Header, maxBytes: MaxLM},
}

var basePackSpecByID = map[string]basePackSpec{
	"base-zh":  basePackSpecs[0],
	"base-en":  basePackSpecs[1],
	"assoc-zh": basePackSpecs[2],
}

var optionalPackSpecByID = map[string]basePackSpec{
	"lm-zh": optionalPackSpecs[0],
}

var basePackSpecByFile = map[string]basePackSpec{
	"base-zh.pack":  basePackSpecs[0],
	"base-en.pack":  basePackSpecs[1],
	"assoc-zh.pack": basePackSpecs[2],
	"lm-zh.pack":    optionalPackSpecs[0],
}

func anyPackSpecByID(id string) (basePackSpec, bool) {
	if spec, ok := basePackSpecByID[id]; ok {
		return spec, true
	}
	spec, ok := optionalPackSpecByID[id]
	return spec, ok
}

// BasePackEntry describes a single immutable dictionary pack file in ime-base-manifest.json.
type BasePackEntry struct {
	ID     string `json:"id"`
	File   string `json:"file"`
	Format string `json:"format"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Path   string `json:"path,omitempty"`
}

// BaseManifest describes the shared base dictionary pack bundle (schema = 1).
// Packs always contains the 3 required core packs (base-zh, base-en, assoc-zh),
// and Version is derived strictly from Packs for backward compatibility.
// OptionalPacks holds optional sidecars such as lm-zh.
type BaseManifest struct {
	Schema        int             `json:"schema"`
	Version       string          `json:"version"`
	Tier          string          `json:"tier,omitempty"`
	Packs         []BasePackEntry `json:"packs"`
	OptionalPacks []BasePackEntry `json:"optional_packs,omitempty"`
}

// OptionalEntry returns the optional pack entry matching id, if present.
func (m *BaseManifest) OptionalEntry(id string) (BasePackEntry, bool) {
	if m == nil {
		return BasePackEntry{}, false
	}
	for _, entry := range m.OptionalPacks {
		if entry.ID == id {
			return entry, true
		}
	}
	return BasePackEntry{}, false
}

// AllEntries returns all core Packs followed by any OptionalPacks.
func (m *BaseManifest) AllEntries() []BasePackEntry {
	if m == nil {
		return nil
	}
	out := make([]BasePackEntry, 0, len(m.Packs)+len(m.OptionalPacks))
	out = append(out, m.Packs...)
	out = append(out, m.OptionalPacks...)
	return out
}

// BasePackIDByFile returns the canonical pack ID for an exact whitelisted pack filename.
func BasePackIDByFile(file string) (string, bool) {
	spec, ok := basePackSpecByFile[file]
	if !ok {
		return "", false
	}
	return spec.id, true
}

// BasePackPath returns the canonical LAN HTTP path for a pack filename.
func BasePackPath(file string) string {
	return BasePackPathPrefix + file
}

// NormalizeBaseManifest returns a deep copy with canonical HTTP paths on every entry.
func NormalizeBaseManifest(m *BaseManifest) *BaseManifest {
	if m == nil {
		return nil
	}
	out := &BaseManifest{
		Schema:  m.Schema,
		Version: m.Version,
		Tier:    m.Tier,
		Packs:   make([]BasePackEntry, len(m.Packs)),
	}
	for i, p := range m.Packs {
		p.Path = BasePackPath(p.File)
		out.Packs[i] = p
	}
	if len(m.OptionalPacks) > 0 {
		out.OptionalPacks = make([]BasePackEntry, len(m.OptionalPacks))
		for i, p := range m.OptionalPacks {
			p.Path = BasePackPath(p.File)
			out.OptionalPacks[i] = p
		}
	}
	return out
}

func hasPathTraversal(s string) bool {
	return strings.Contains(s, "..") || strings.ContainsAny(s, `/\`) || strings.ContainsRune(s, 0)
}

func validManifestVersion(v string) bool {
	if v == "" || len(v) > 128 || strings.TrimSpace(v) != v || hasPathTraversal(v) {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] <= 0x20 || v[i] == 0x7f {
			return false
		}
	}
	return true
}

func validatePackEntryWithSpec(entry BasePackEntry, spec basePackSpec) error {
	if hasPathTraversal(entry.File) || filepath.Base(entry.File) != entry.File || entry.File != spec.file {
		return fmt.Errorf("invalid base pack file %q for %s", entry.File, entry.ID)
	}
	if entry.Format != spec.format {
		return fmt.Errorf("invalid base pack format %q for %s", entry.Format, entry.ID)
	}
	if entry.Bytes < spec.minHeader || entry.Bytes > spec.maxBytes {
		return fmt.Errorf("invalid base pack size %d for %s", entry.Bytes, entry.ID)
	}
	if !Hex(entry.SHA256, 32) {
		return fmt.Errorf("invalid base pack sha256 for %s", entry.ID)
	}
	if entry.Path != "" {
		wantPath := BasePackPath(spec.file)
		if strings.Contains(entry.Path, "..") || strings.ContainsAny(entry.Path, `\?#`) || strings.ContainsRune(entry.Path, 0) || entry.Path != wantPath {
			return fmt.Errorf("invalid base pack path %q for %s", entry.Path, entry.ID)
		}
	}
	return nil
}

// ValidateBasePackEntry validates a single core entry against the strict pack whitelist and size limits.
func ValidateBasePackEntry(entry BasePackEntry) error {
	spec, ok := basePackSpecByID[entry.ID]
	if !ok {
		return fmt.Errorf("invalid base pack id %q", entry.ID)
	}
	return validatePackEntryWithSpec(entry, spec)
}

// ValidateOptionalPackEntry validates a single optional pack entry against the strict optional whitelist and size limits.
func ValidateOptionalPackEntry(entry BasePackEntry) error {
	spec, ok := optionalPackSpecByID[entry.ID]
	if !ok {
		return fmt.Errorf("invalid optional pack id %q", entry.ID)
	}
	return validatePackEntryWithSpec(entry, spec)
}

// ValidateBaseManifest validates schema, version, tier, whitelist membership, and absence of path traversal.
func ValidateBaseManifest(m *BaseManifest) error {
	if m == nil {
		return errors.New("nil base manifest")
	}
	if m.Schema != BaseManifestSchema {
		return fmt.Errorf("unsupported base manifest schema %d", m.Schema)
	}
	if !validManifestVersion(m.Version) {
		return fmt.Errorf("invalid base manifest version %q", m.Version)
	}
	if m.Tier != "" && m.Tier != "full" && m.Tier != "seed" {
		return fmt.Errorf("invalid base manifest tier %q", m.Tier)
	}
	if len(m.Packs) != len(basePackSpecs) {
		return fmt.Errorf("base manifest must contain %d packs, got %d", len(basePackSpecs), len(m.Packs))
	}
	seen := make(map[string]struct{}, len(basePackSpecs))
	for _, entry := range m.Packs {
		if err := ValidateBasePackEntry(entry); err != nil {
			return err
		}
		if _, dup := seen[entry.ID]; dup {
			return fmt.Errorf("duplicate base pack id %q", entry.ID)
		}
		seen[entry.ID] = struct{}{}
	}
	seenOpt := make(map[string]struct{}, len(m.OptionalPacks))
	for _, entry := range m.OptionalPacks {
		if err := ValidateOptionalPackEntry(entry); err != nil {
			return err
		}
		if _, dup := seenOpt[entry.ID]; dup {
			return fmt.Errorf("duplicate optional pack id %q", entry.ID)
		}
		seenOpt[entry.ID] = struct{}{}
	}
	return nil
}

// VerifyBasePackFile streams the file in 64 KiB chunks to verify exact size, header magic, and SHA-256.
// It supports both core base packs and whitelisted optional packs.
func VerifyBasePackFile(path string, entry BasePackEntry) error {
	spec, ok := anyPackSpecByID(entry.ID)
	if !ok {
		return fmt.Errorf("invalid base pack id %q", entry.ID)
	}
	if err := validatePackEntryWithSpec(entry, spec); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("base pack %s is not a regular file", entry.ID)
	}
	if info.Size() != entry.Bytes {
		return fmt.Errorf("base pack %s size mismatch: got %d, want %d", entry.ID, info.Size(), entry.Bytes)
	}

	size, magic, sum, err := hashBasePackStream(f, entry.Bytes)
	if err != nil {
		return err
	}
	if size != entry.Bytes {
		return fmt.Errorf("base pack %s read size mismatch: got %d, want %d", entry.ID, size, entry.Bytes)
	}
	if magic != spec.magic {
		return fmt.Errorf("base pack %s magic mismatch: got %q, want %q", entry.ID, magic, spec.magic)
	}
	if sum != entry.SHA256 {
		return fmt.Errorf("base pack %s sha256 mismatch: got %s, want %s", entry.ID, sum, entry.SHA256)
	}
	return nil
}

func hashBasePackStream(r io.Reader, maxBytes int64) (size int64, magic string, sum string, err error) {
	h := sha256.New()
	buf := make([]byte, baseHashBufSize)
	var header [4]byte
	var headerLen int
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			size += int64(n)
			if size > maxBytes {
				return size, "", "", fmt.Errorf("base pack exceeds limit %d", maxBytes)
			}
			if headerLen < len(header) {
				copied := copy(header[headerLen:], buf[:n])
				headerLen += copied
			}
			_, _ = h.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return size, "", "", readErr
		}
	}
	if headerLen == len(header) {
		magic = string(header[:])
	}
	return size, magic, hex.EncodeToString(h.Sum(nil)), nil
}

// ReadBaseManifestFile reads and validates ime-base-manifest.json from path.
func ReadBaseManifestFile(path string) (*BaseManifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, baseManifestMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > baseManifestMaxBytes {
		return nil, errors.New("base manifest exceeds size limit")
	}
	var m BaseManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if err := ValidateBaseManifest(&m); err != nil {
		return nil, err
	}
	return NormalizeBaseManifest(&m), nil
}

// BuildBaseManifestFromDir scans dir for the 3 canonical base pack files.
// If a valid ime-base-manifest.json already exists in dir and all files match
// (and tier matches when non-empty), it is reused as-is.
func BuildBaseManifestFromDir(dir, tier string) (*BaseManifest, error) {
	if tier == "" {
		tier = "full"
	}
	if tier != "full" && tier != "seed" {
		return nil, fmt.Errorf("invalid base manifest tier %q", tier)
	}
	manifestPath := filepath.Join(dir, BaseManifestFileName)
	if existing, err := ReadBaseManifestFile(manifestPath); err == nil {
		if existing.Tier == "" || existing.Tier == tier {
			allOK := true
			for _, entry := range existing.AllEntries() {
				if VerifyBasePackFile(filepath.Join(dir, entry.File), entry) != nil {
					allOK = false
					break
				}
			}
			if allOK && tier == "seed" && len(existing.OptionalPacks) > 0 {
				allOK = false
			}
			// If tier is full and a whitelisted optional pack exists on disk that is not
			// yet recorded in the existing manifest, rebuild so it is discovered.
			if allOK && tier == "full" {
				for _, spec := range optionalPackSpecs {
					if _, listed := existing.OptionalEntry(spec.id); listed {
						continue
					}
					if info, statErr := os.Stat(filepath.Join(dir, spec.file)); statErr == nil && info.Mode().IsRegular() {
						allOK = false
						break
					}
				}
			}
			if allOK {
				existing.Tier = tier
				return NormalizeBaseManifest(existing), nil
			}
		}
	}

	inspectPack := func(spec basePackSpec) (BasePackEntry, error) {
		filePath := filepath.Join(dir, spec.file)
		f, err := os.Open(filePath)
		if err != nil {
			return BasePackEntry{}, err
		}
		info, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return BasePackEntry{}, statErr
		}
		if !info.Mode().IsRegular() {
			_ = f.Close()
			return BasePackEntry{}, fmt.Errorf("base pack %s is not a regular file", spec.id)
		}
		if info.Size() < spec.minHeader || info.Size() > spec.maxBytes {
			_ = f.Close()
			return BasePackEntry{}, fmt.Errorf("invalid base pack size %d for %s", info.Size(), spec.id)
		}
		size, magic, fileSHA, hashErr := hashBasePackStream(f, spec.maxBytes)
		_ = f.Close()
		if hashErr != nil {
			return BasePackEntry{}, hashErr
		}
		if size != info.Size() {
			return BasePackEntry{}, fmt.Errorf("base pack %s size changed during read", spec.id)
		}
		if size < spec.minHeader || size > spec.maxBytes {
			return BasePackEntry{}, fmt.Errorf("invalid base pack size %d for %s", size, spec.id)
		}
		if magic != spec.magic {
			return BasePackEntry{}, fmt.Errorf("base pack %s magic mismatch: got %q, want %q", spec.id, magic, spec.magic)
		}
		return BasePackEntry{
			ID:     spec.id,
			File:   spec.file,
			Format: spec.format,
			Bytes:  size,
			SHA256: fileSHA,
			Path:   BasePackPath(spec.file),
		}, nil
	}

	entries := make([]BasePackEntry, 0, len(basePackSpecs))
	combined := sha256.New()
	for _, spec := range basePackSpecs {
		entry, err := inspectPack(spec)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
		_, _ = io.WriteString(combined, entry.ID+"\x00"+strconv.FormatInt(entry.Bytes, 10)+"\x00"+entry.SHA256+"\n")
	}

	var optionalEntries []BasePackEntry
	if tier == "full" {
		for _, spec := range optionalPackSpecs {
			entry, err := inspectPack(spec)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return nil, err
			}
			optionalEntries = append(optionalEntries, entry)
		}
	}

	combinedHex := hex.EncodeToString(combined.Sum(nil))
	return &BaseManifest{
		Schema:        BaseManifestSchema,
		Version:       "v2-" + combinedHex[:12],
		Tier:          tier,
		Packs:         entries,
		OptionalPacks: optionalEntries,
	}, nil
}
