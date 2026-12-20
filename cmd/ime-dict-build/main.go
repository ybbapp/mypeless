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
	"net/http"
	"os"
	"path/filepath"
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
	flag.Parse()
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	cache = filepath.Join(cache, "mypeless", "ime")
	if *out == "" {
		*out = filepath.Join(cache, "v1")
	}
	if !filepath.IsAbs(*out) {
		return errors.New("IME_DIST must be absolute")
	}
	data, err := fetch(cache, *input)
	if err != nil || *only {
		return err
	}
	files, err := compile(data)
	if err != nil {
		return err
	}
	if *check {
		again, err := compile(data)
		if err != nil {
			return err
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
		if len(pack.Words) != 64406 || bytes.Count(files["readings.tsv"], []byte{'\n'}) != 65105 {
			return errors.New("unexpected AOSP dictionary size")
		}
		fmt.Printf("%d words, 65105 rows, SHA-256 %s\n", len(pack.Words), digest(files["base-zh.pack"]))
		if err := checkRanking(decoder); err != nil {
			return err
		}
	}
	for _, name := range []string{"NOTICE", "LICENSE", "CHANGES", "lock.json"} {
		files[name], err = os.ReadFile(filepath.Join(vendorDir, name))
		if err != nil {
			return err
		}
	}
	for _, name := range []string{"NOTICE", "LICENSE", "CHANGES", "lock.json", "base-zh.pack", "readings.tsv", "manifest.json"} {
		if err = publish(*out, name, files[name]); err != nil {
			return err
		}
		fmt.Println(filepath.Join(*out, name), len(files[name]))
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
