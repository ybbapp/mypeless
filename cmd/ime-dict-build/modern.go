package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"golang.org/x/text/unicode/norm"
)

type sources map[string][]byte

func (src sources) load(cache, dir string) error {
	var lock struct {
		Files map[string]struct{ URL, SHA256 string }
	}
	b, err := os.ReadFile(filepath.Join("third_party", dir, "lock.json"))
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &lock); err != nil {
		return err
	}
	for id, f := range lock.Files {
		name := filepath.Base(f.URL)
		data, err := os.ReadFile(filepath.Join(cache, name))
		download := os.IsNotExist(err)
		if download {
			client := http.Client{Timeout: 5 * time.Minute}
			res, e := client.Get(f.URL)
			if e != nil {
				return e
			}
			if res.StatusCode != 200 {
				res.Body.Close()
				return fmt.Errorf("%s: %s", name, res.Status)
			}
			data, err = io.ReadAll(io.LimitReader(res.Body, 100<<20))
			res.Body.Close()
		}
		if err != nil {
			return err
		}
		if digest(data) != f.SHA256 {
			return fmt.Errorf("%s: unexpected SHA-256 %s", name, digest(data))
		}
		if download {
			if err = publish(cache, name, data); err != nil {
				return err
			}
		}
		src[id] = data
	}
	return nil
}

func english(text string, freq int) entry {
	key := strings.ToLower(strings.ReplaceAll(text, " ", ""))
	return entry{text, key, float64(freq), imepack.Reading{Full: key, Short: key}}
}

func chinese(text, spelling string, freq int) (entry, error) {
	spelling = strings.Map(func(c rune) rune {
		switch c {
		case 'ü', 'ǖ', 'ǘ', 'ǚ', 'ǜ':
			return 'v'
		case '\'':
			return ' '
		}
		if c > 127 {
			return []rune(norm.NFD.String(string(c)))[0]
		}
		return c
	}, strings.ToLower(spelling))
	parts := strings.Fields(spelling)
	key, err := imepack.Syllables(parts)
	return entry{text, strings.Join(parts, " "), float64(freq), key}, err
}

func han(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return !unicode.Is(unicode.Han, r) }) < 0
}

// Rank compact raw rows before allocating readings for the retained quota.
func (src sources) entries(aosp []entry) ([]entry, []entry, map[string][]entry, error) {
	var zh, en []entry
	for _, x := range aosp {
		if utf8.RuneCountInString(x.text) == 1 {
			zh = append(zh, x)
		}
	}
	type row struct {
		text, code string
		freq       int
	}
	for _, id := range []string{"zi", "mixed", "jichu", "en"} {
		var rows []row
		for line := range strings.Lines(string(src[id])) {
			text, tail, ok := strings.Cut(strings.TrimSpace(line), "\t")
			if !ok || strings.HasPrefix(text, "#") || len(text) > 144 || !norm.NFC.IsNormalString(text) {
				continue
			}
			code, weight, _ := strings.Cut(tail, "\t")
			freq, err := strconv.Atoi(weight)
			if id == "mixed" {
				freq = 1500
			} else if err != nil {
				continue
			}
			if id == "en" {
				x := english(text, max(1, freq))
				if imepack.Letters(x.key.Full) {
					en = append(en, x)
				}
				continue
			}
			rows = append(rows, row{text, code, max(1, freq)})
		}
		if id == "jichu" {
			slices.SortFunc(rows, func(a, b row) int {
				return cmp.Or(cmp.Compare(b.freq, a.freq), strings.Compare(a.text, b.text), strings.Compare(a.code, b.code))
			})
			rows = rows[:min(len(rows), 265000)]
		}
		for _, r := range rows {
			x, e := chinese(r.text, r.code, r.freq)
			if e == nil {
				zh = append(zh, x)
			}
		}
	}
	domains := map[string][]entry{}
	for line := range strings.Lines(string(src["terms"])) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) < 3 || len(f) > 4 {
			return nil, nil, nil, fmt.Errorf("invalid term %q", line)
		}
		x := english(f[2], 500000)
		if len(f) == 4 {
			var err error
			x, err = chinese(f[2], f[3], 500000)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("invalid term %q", line)
			}
		}
		if f[1] == "base" {
			zh = append(zh, x)
			if len(f) == 3 {
				en = append(en, x)
			}
		}
		if f[0] != "common" {
			x.freq = 1000000
			domains[f[0]] = append(domains[f[0]], x)
		}
	}
	return zh, en, domains, nil
}

func sorted(entries []entry) []entry {
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(strings.Compare(a.text, b.text), cmp.Compare(b.freq, a.freq), strings.Compare(a.spelling, b.spelling))
	})
	return entries
}

func (src sources) build(aosp []byte, host string) (map[string][]byte, error) {
	old, err := parse(aosp)
	if err != nil {
		return nil, err
	}
	zh, en, domains, err := src.entries(old)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	words := dictionary(sorted(zh), imepack.MaxBase)
	files["base-zh.pack"], err = imepack.Encode(false, 1, words)
	if err != nil {
		return nil, err
	}
	// The desktop resolves Latin runs directly and expects one syllable per Han rune.
	var tsv bytes.Buffer
	seen := map[imepack.Reading]bool{}
	prev := ""
	rows := 0
	for _, x := range zh {
		if !han(x.text) || strings.Count(x.spelling, " ")+1 != utf8.RuneCountInString(x.text) {
			continue
		}
		if prev != x.text {
			clear(seen)
			prev = x.text
		}
		if seen[x.key] {
			continue
		}
		seen[x.key] = true
		fmt.Fprintf(&tsv, "%s\t%s\t%d\n", x.text, x.spelling, rounded(x.freq))
		rows++
	}
	files["readings.tsv"] = tsv.Bytes()
	files["base-en.pack"], err = imepack.Encode(false, 1, dictionary(sorted(en), imepack.MaxEnglish))
	if err != nil {
		return nil, err
	}
	var packs []imepack.Recommendation
	for _, id := range []string{"tech-ai-dev", "tech-semi-ee"} {
		name := "pack-" + id + ".pack"
		b, e := imepack.Encode(false, 1, dictionary(sorted(domains[id]), imepack.MaxDomain))
		if e != nil {
			return nil, e
		}
		files[name] = b
		packs = append(packs, imepack.Recommendation{ID: id, Rev: "1", Bytes: len(b), SHA: digest(b), URL: strings.TrimRight(host, "/") + "/" + name})
	}
	if !imepack.ValidRecommendations(packs) {
		return nil, fmt.Errorf("invalid domain URL %q", host)
	}
	files["domains-manifest.json"], err = json.MarshalIndent(map[string]any{"packs": packs}, "", "  ")
	if err != nil {
		return nil, err
	}
	if src["lm"] != nil {
		files["assoc-zh.pack"], err = associations(src["lm"], words)
		if err != nil {
			return nil, fmt.Errorf("association build (use --no-assoc to skip): %w", err)
		}
	}
	hashes := map[string]any{}
	for name, b := range files {
		hashes[name] = map[string]any{"sha256": digest(b), "bytes": len(b)}
	}
	base := files["base-zh.pack"]
	files["manifest.json"], err = json.MarshalIndent(map[string]any{
		"format": 1, "baseVersion": 1, "words": len(words), "rows": rows,
		"bytes": len(base), "sha256": digest(base),
		"readingsSha256": digest(tsv.Bytes()), "files": hashes,
	}, "", "  ")
	return files, err
}
