package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ybbapp/mypeless/internal/imepack"
)

const (
	imeBaseManifestSchema = 1
	imeBaseManifestFile   = "ime-base-manifest.json"
	imeBasePackPathPrefix = "/api/compute/ime/packs/"

	profileFull = "full"
	profileSeed = "seed"

	seedBaseLimit    = 2306867 // int(2.2 * 1024 * 1024)
	seedEnglishLimit = 576716  // int(0.55 * 1024 * 1024)
	seedAssocLimit   = 262144  // 0.25 MiB (256 KiB)
	seedTotalLimit   = 3 << 20 // 3.0 MiB (3145728)

	seedBaseMultiCharCap = 24000
	seedBaseEdgeReserve  = 180 << 10
	seedBaseMaxEdges     = 32000
	seedEnglishMaxWords  = 8000
	seedAssocMaxEdges    = 4500
	seedAssocMinEdges    = 1000
)

type imeBasePackSpec struct {
	ID     string `json:"id"`
	File   string `json:"file"`
	Format string `json:"format"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
	Path   string `json:"path"`
}

type imeBaseManifest struct {
	Schema        int               `json:"schema"`
	Version       string            `json:"version"`
	Tier          string            `json:"tier"`
	Packs         []imeBasePackSpec `json:"packs"`
	OptionalPacks []imeBasePackSpec `json:"optional_packs,omitempty"`
}

var basePackCatalog = []struct {
	id     string
	file   string
	format string
	magic  string
}{
	{id: "base-zh", file: "base-zh.pack", format: "mpy1", magic: "MPY1"},
	{id: "base-en", file: "base-en.pack", format: "mpy1", magic: "MPY1"},
	{id: "assoc-zh", file: "assoc-zh.pack", format: "mpa1", magic: "MPA1"},
}

var optionalPackCatalog = []struct {
	id        string
	file      string
	format    string
	magic     string
	minHeader int
}{
	{id: "lm-zh", file: "lm-zh.pack", format: "mlm1", magic: imepack.MLM1Magic, minHeader: imepack.MLM1Header},
}

func validateProfile(profile string) error {
	switch profile {
	case profileFull, profileSeed:
		return nil
	default:
		return fmt.Errorf("unknown profile %q (expected %q or %q)", profile, profileFull, profileSeed)
	}
}

func buildIMEBaseManifest(tier string, files map[string][]byte) (imeBaseManifest, error) {
	if err := validateProfile(tier); err != nil {
		return imeBaseManifest{}, err
	}
	var packs []imeBasePackSpec
	var hashJoin strings.Builder
	for _, spec := range basePackCatalog {
		data, ok := files[spec.file]
		if !ok || len(data) == 0 {
			continue
		}
		if len(data) < 4 || string(data[:4]) != spec.magic {
			return imeBaseManifest{}, fmt.Errorf("%s: invalid magic (expected %s)", spec.file, spec.magic)
		}
		sha := digest(data)
		hashJoin.WriteString(sha)
		packs = append(packs, imeBasePackSpec{
			ID:     spec.id,
			File:   spec.file,
			Format: spec.format,
			Bytes:  len(data),
			SHA256: sha,
			Path:   imeBasePackPathPrefix + spec.file,
		})
	}
	if len(packs) == 0 {
		return imeBaseManifest{}, fmt.Errorf("no base packs present for %s", imeBaseManifestFile)
	}
	var optionalPacks []imeBasePackSpec
	if tier == profileFull {
		for _, spec := range optionalPackCatalog {
			data, ok := files[spec.file]
			if !ok || len(data) == 0 {
				continue
			}
			if len(data) < spec.minHeader || string(data[:4]) != spec.magic {
				return imeBaseManifest{}, fmt.Errorf("%s: invalid magic (expected %s)", spec.file, spec.magic)
			}
			optionalPacks = append(optionalPacks, imeBasePackSpec{
				ID:     spec.id,
				File:   spec.file,
				Format: spec.format,
				Bytes:  len(data),
				SHA256: digest(data),
				Path:   imeBasePackPathPrefix + spec.file,
			})
		}
	}
	combined := digest([]byte(hashJoin.String()))
	return imeBaseManifest{
		Schema:        imeBaseManifestSchema,
		Version:       "v2-" + combined[:12],
		Tier:          tier,
		Packs:         packs,
		OptionalPacks: optionalPacks,
	}, nil
}

func encodeIMEBaseManifest(tier string, files map[string][]byte) ([]byte, error) {
	m, err := buildIMEBaseManifest(tier, files)
	if err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func verifyIMEBaseManifest(data []byte, wantTier string, files map[string][]byte) error {
	var got imeBaseManifest
	if err := json.Unmarshal(data, &got); err != nil {
		return fmt.Errorf("parse %s: %w", imeBaseManifestFile, err)
	}
	want, err := buildIMEBaseManifest(wantTier, files)
	if err != nil {
		return err
	}
	wantRaw, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		return err
	}
	if !bytes.Equal(bytes.TrimSpace(data), wantRaw) {
		return fmt.Errorf("%s mismatch against expected %s manifest", imeBaseManifestFile, wantTier)
	}
	if len(want.Packs) == len(basePackCatalog) {
		var shared imepack.BaseManifest
		if err := json.Unmarshal(data, &shared); err != nil {
			return fmt.Errorf("parse %s as BaseManifest: %w", imeBaseManifestFile, err)
		}
		if err := imepack.ValidateBaseManifest(&shared); err != nil {
			return fmt.Errorf("validate %s: %w", imeBaseManifestFile, err)
		}
	}
	return nil
}
