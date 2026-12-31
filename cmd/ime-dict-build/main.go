package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/imepack"
)

const vendorDir = "third_party/aosp-pinyinime"

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func publish(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ime-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Chmod(0644), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func fetch(cache, input string) ([]byte, error) {
	var lock struct{ URL, SHA256 string }
	raw, err := os.ReadFile(filepath.Join(vendorDir, "lock.json"))
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &lock); err != nil {
		return nil, err
	}
	name := "rawdict_utf16_65105_freq.txt"
	path := filepath.Join(cache, name)
	if input != "" {
		path = input
	}
	data, err := os.ReadFile(path)
	download := input == "" && os.IsNotExist(err)
	if download {
		client := http.Client{Timeout: 60 * time.Second}
		res, e := client.Get(lock.URL)
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return nil, errors.New(res.Status)
		}
		data, err = io.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, res.Body), 16<<20))
	}
	if err != nil {
		return nil, err
	}
	if digest(data) != lock.SHA256 {
		return nil, fmt.Errorf("%s: unexpected SHA-256 %s", path, digest(data))
	}
	if download {
		err = publish(cache, name, data)
	}
	return data, err
}

func checkRanking(decoder imepack.Decoder) error {
	for _, test := range []struct{ key, want string }{
		{"nihao", "你好"}, {"beijing", "北京"}, {"bei'jing", "北京"},
		{"bjdx", "北京大学"}, {"beijingdaxue", "北京大学"}, {"jintiantianqi", "今天天气"},
	} {
		got := decoder.Decode(test.key, "")
		if len(got) == 0 || got[0].Text != test.want || got[0].Consumed != len(test.key) {
			return fmt.Errorf("expected %s first for %s, got %v", test.want, test.key, got)
		}
		fmt.Println(test.key, got[0].Text)
	}
	return nil
}

func run() error {
	input := flag.String("input", "", "offline copy of the locked UTF-16 file")
	only := flag.Bool("fetch", false, "only cache the source")
	check := flag.Bool("check", false, "repeat compilation and verify")
	out := flag.String("out", os.Getenv("IME_DIST"), "absolute output directory")
	source := flag.String("source", "modern", "modern or aosp")
	profile := flag.String("profile", profileFull, "full or seed")
	noAssoc := flag.Bool("no-assoc", false, "omit the independent LGPL model")
	noLMDefault := os.Getenv("IME_NO_LM") == "1" || strings.EqualFold(os.Getenv("IME_NO_LM"), "true")
	noLM := flag.Bool("no-lm", noLMDefault, "omit the independent LGPL 3-gram language model sidecar")
	wanxiangGramPath := flag.String("wanxiang-gram", os.Getenv("IME_WANXIANG_GRAM"), "path to wanxiang-lts-zh-hans.gram (defaults to cache download)")
	noWanxiangGramDefault := os.Getenv("IME_NO_WANXIANG_GRAM") == "1" || strings.EqualFold(os.Getenv("IME_NO_WANXIANG_GRAM"), "true")
	noWanxiangGram := flag.Bool("no-wanxiang-gram", noWanxiangGramDefault, "omit Wanxiang .gram distillation into lm-zh.pack")
	host := flag.String("domain-url", "https://github.com/ybbapp/mypeless/releases/download/ime-domains", "HTTPS directory for hosted domain packs")
	flag.Parse()
	if err := validateProfile(*profile); err != nil {
		return err
	}
	if *source == "aosp" && *profile == profileSeed {
		return errors.New("profile=seed is only supported with source=modern")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	cache = filepath.Join(cache, "mypeless", "ime")
	if *out == "" {
		*out = filepath.Join(cache, "v2")
		if *source == "aosp" {
			*out = filepath.Join(cache, "v1")
		} else if *profile == profileSeed {
			*out = filepath.Join(cache, "v2", "seed")
		}
	}
	if !filepath.IsAbs(*out) {
		return errors.New("IME_DIST must be absolute")
	}
	data, err := fetch(cache, *input)
	if err != nil {
		return err
	}
	build := func(data []byte) (map[string][]byte, error) {
		files, err := compile(data)
		if err != nil {
			return nil, err
		}
		files[imeBaseManifestFile], err = encodeIMEBaseManifest(*profile, files)
		return files, err
	}
	dirs := []string{"tech-glossary", "wanxiang"}
	switch *source {
	case "aosp":
		dirs = nil
	case "modern":
		src := sources{}
		if err = src.load(cache, "wanxiang"); err != nil {
			return err
		}
		if !*noAssoc {
			if err = src.load(cache, "libime-lm"); err != nil {
				return fmt.Errorf("model fetch (use --no-assoc to skip): %w", err)
			}
			dirs = append(dirs, "libime-lm")
		}
		var wxGram *wanxiangGram
		if !*noAssoc && !*noLM && !*noWanxiangGram && (*profile == profileFull || *only) {
			gramFile, err := fetchWanxiangGram(cache, *wanxiangGramPath)
			if err != nil {
				return fmt.Errorf("wanxiang-gram fetch (use --no-wanxiang-gram to skip): %w", err)
			}
			if !*only {
				rawGram, err := os.ReadFile(gramFile)
				if err != nil {
					return fmt.Errorf("read wanxiang-gram %s: %w", gramFile, err)
				}
				wxGram, err = openWanxiangGram(rawGram)
				if err != nil {
					return fmt.Errorf("open wanxiang-gram %s: %w", gramFile, err)
				}
			}
			dirs = append(dirs, "wanxiang-gram")
		}
		src["terms"], err = os.ReadFile("third_party/tech-glossary/terms.tsv")
		if err != nil {
			return err
		}
		build = func(data []byte) (map[string][]byte, error) {
			prev := activeWanxiangGram
			activeWanxiangGram = wxGram
			defer func() { activeWanxiangGram = prev }()
			return src.buildProfileWithOptions(data, *host, *profile, *noLM)
		}
	default:
		return fmt.Errorf("unknown source %q", *source)
	}
	if *only {
		return nil
	}
	files, err := build(data)
	if err != nil {
		return err
	}
	if *check {
		again, err := build(data)
		if err != nil {
			return err
		}
		if len(again) != len(files) {
			return errors.New("unstable file set")
		}
		for name, b := range files {
			if !bytes.Equal(b, again[name]) {
				return fmt.Errorf("unstable %s", name)
			}
		}
	}
	pack, err := imepack.Parse(files["base-zh.pack"])
	if err != nil {
		return err
	}
	decoder := imepack.Decoder{Base: pack}
	if *check {
		if *source == "aosp" {
			if len(pack.Words) != 64406 || bytes.Count(files["readings.tsv"], []byte{10}) != 65105 {
				return errors.New("unexpected AOSP dictionary size")
			}
			if err = verifyIMEBaseManifest(files[imeBaseManifestFile], *profile, files); err != nil {
				return err
			}
		} else if *profile == profileSeed {
			if err = checkSeed(files, decoder); err != nil {
				return err
			}
		} else {
			if err = checkModern(files, decoder); err != nil {
				return err
			}
			if err = verifyIMEBaseManifest(files[imeBaseManifestFile], *profile, files); err != nil {
				return err
			}
		}
		fmt.Printf("double build identical (%s): %d words, SHA-256 %s\n", *profile, len(pack.Words), digest(files["base-zh.pack"]))
		if *profile != profileSeed {
			if err := checkRanking(decoder); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{"NOTICE", "LICENSE", "CHANGES", "lock.json"} {
		files[name], err = os.ReadFile(filepath.Join(vendorDir, name))
		if err != nil {
			return err
		}
	}
	for _, dir := range dirs {
		entries, e := os.ReadDir(filepath.Join("third_party", dir))
		if e != nil {
			return e
		}
		for _, entry := range entries {
			if entry.Name() == "terms.tsv" {
				continue
			}
			name := dir + "-" + entry.Name()
			files[name], err = os.ReadFile(filepath.Join("third_party", dir, entry.Name()))
			if err != nil {
				return err
			}
		}
	}
	// Keep existing packaging scripts that copy only NOTICE and LICENSE complete.
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if strings.HasSuffix(name, "-NOTICE") {
			files["NOTICE"] = append(append(files["NOTICE"], 10), files[name]...)
		}
		if strings.HasSuffix(name, "-LICENSE") || strings.HasSuffix(name, "-MIT") || strings.HasSuffix(name, "-CC0") {
			files["LICENSE"] = append(append(files["LICENSE"], 10), files[name]...)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if name == "manifest.json" {
			continue
		}
		if err = publish(*out, name, files[name]); err != nil {
			return err
		}
		fmt.Println(filepath.Join(*out, name), len(files[name]))
	}
	for _, name := range []string{"assoc-zh.pack", "lm-zh.pack", "base-en.pack", "pack-tech-ai-dev.pack", "pack-tech-semi-ee.pack", "domains-manifest.json"} {
		if files[name] == nil {
			if err = os.Remove(filepath.Join(*out, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	fmt.Println(filepath.Join(*out, "manifest.json"), len(files["manifest.json"]))
	return publish(*out, "manifest.json", files["manifest.json"])
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
