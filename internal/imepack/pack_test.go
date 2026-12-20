package imepack

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func sample(text, key string, freq int) Word {
	r, err := Syllables(strings.Fields(key))
	if err != nil {
		panic(err)
	}
	return Word{Text: text, Freq: freq, Readings: []Reading{r}}
}

func mustPack(t *testing.T, personal bool, rev uint64, words []Word) ([]byte, *Pack) {
	t.Helper()
	b, e := Encode(personal, rev, words)
	if e != nil {
		t.Fatal(e)
	}
	p, e := Parse(b)
	if e != nil {
		t.Fatal(e)
	}
	return b, p
}

func golden(t *testing.T, name string, b []byte) {
	t.Helper()
	file := "../../testdata/ime/" + name
	if os.Getenv("UPDATE_IME_VECTORS") == "1" {
		if err := os.WriteFile(file, b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	old, e := os.ReadFile(file)
	if e != nil || !bytes.Equal(old, b) {
		t.Fatal(name, e)
	}
}

func TestVectors(t *testing.T) {
	words := []Word{sample("你", "ni", 300),
		sample("好", "hao", 200),
		sample("你好", "ni hao", 900),
		sample("北", "bei", 70),
		sample("京", "jing", 90),
		sample("北京", "bei jing", 700),
		sample("大学", "da xue", 500),
		sample("行", "xing", 10),
		sample("重庆", "zhong qing", 20),
		sample("泥好", "ni hao", 1),
		sample("北京大学", "bei jing da xue", 1500)}
	words[5].Edges = []Edge{{"大学", 1024}}
	words[7].Readings = append(words[7].Readings, Reading{"hang", "h"})
	_, split := mustPack(t, false, 1, words[:10])
	if got := (Decoder{Base: split}).Decode("beijingdaxue", "")[0]; got.Text != "北京大学" || got.Last != "大学" {
		t.Fatal(got)
	}
	for i := range 520 {
		words = append(words, sample(fmt.Sprintf("测试%03d", i), "ce shi", i+1))
	}
	b, base := mustPack(t, false, 1, words)
	personal := []Word{sample("重庆", "chong qing", 100),
		sample("Go语言", "go yu yan", 50),
		sample("泥好", "ni hao", 1)}
	personal[2].Pinned = true
	p, private := mustPack(t, true, 1, personal)
	empty, _ := mustPack(t, true, 2, nil)
	if len(empty) != 96 {
		t.Fatal(len(empty))
	}
	golden(t, "base-sample.pack", b)
	golden(t, "personal-sample.pack", p)
	golden(t, "personal-empty.pack", empty)
	d := Decoder{Base: base, Personal: private, Generation: 42}
	if links := d.Next("北京", 20); len(links) != 1 || links[0].Target != "大学" {
		t.Fatal(links)
	}
	cases := map[string]string{"nihao": "泥好", "nh": "泥好", "beij": "北京", "bjdx": "北京大学", "bei'jing": "北京", "chongqing": "重庆", "gyy": "Go语言", "hang": "行", "xing": "行", "ceshi": "测试511", "nihaobeijing": "泥好北京"}
	results := map[string]any{}
	for raw, want := range cases {
		got := d.Decode(raw, "")
		if len(got) == 0 || got[0].Text != want || got[0].Consumed != len(raw) {
			t.Fatalf("%s: %+v", raw, got)
		}
		results[raw] = got
	}
	if first := d.Decode("bjdx", "")[0]; first.Last != "北京大学" {
		t.Fatalf("expected a single word despite the strong 北京 → 大学 transition: %+v", first)
	}
	if len(d.Lookup("ceshi", "")) != 32 {
		t.Fatal("block top")
	}
	if (Decoder{Base: base}).Decode("nihao", "")[0].Text != "你好" {
		t.Fatal("base")
	}
	bad := map[string]int{"base": 8, "reserved": 40, "offset": 96, "flags": 102, "order": 96 + 24, "best": 96 + 24*len(words) + 16*len(base.rows) + 4, "overflow": 27, "sha": 65, "utf8": len(b) - int(le.Uint32(b[36:]))}
	for name, at := range bad {
		x := bytes.Clone(b)
		x[at] ^= 255
		if name != "sha" {
			clear(x[64:96])
			sum := sha256.Sum256(x)
			copy(x[64:], sum[:])
		}
		if _, e := Parse(x); e == nil {
			t.Fatal(name)
		}
	}
	if _, e := Parse(b[:len(b)-1]); e == nil {
		t.Fatal("truncated")
	}
	indexStart := Header + 24*len(words) + 16*len(base.rows)
	swapped := bytes.Clone(b)
	for i := range 4 {
		a := indexStart + i
		swapped[a], swapped[a+8] = swapped[a+8], swapped[a]
	}
	clear(swapped[64:96])
	swappedSum := sha256.Sum256(swapped)
	copy(swapped[64:], swappedSum[:])
	if _, err := Parse(swapped); err == nil {
		t.Fatal("unordered index")
	}
	source := "0123456789abcdef0123456789abcdef"
	sha := hex.EncodeToString(p[64:96])
	frame := le.AppendUint32([]byte("IMEB"), 2)
	frame = le.AppendUint32(frame, 0)
	frame = append(frame, p...)
	type obj = map[string]any
	for _, limit := range []int{32, 64, 100} {
		if got := len(d.Decode("ceshi", "", limit)); got != limit {
			t.Fatal(limit, got)
		}
	}
	english := sample("GitHub", "github", 400)
	english.Readings[0].Short = "github"
	en, _ := mustPack(t, false, 1, []Word{english})
	domain, _ := mustPack(t, false, 1, []Word{sample("光刻胶", "guang ke jiao", 500)})
	assoc, err := EncodeAssoc(map[string][]Edge{"北京": {{"天气", 65000}, {"大学", 200}}, "微信": {{"群", 456}}})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "base-en-sample.pack", en)
	golden(t, "domain-tech-sample.pack", domain)
	golden(t, "assoc-sample.pack", assoc)
	multi := d
	multi.English, err = ParseEnglish(en)
	if err != nil {
		t.Fatal(err)
	}
	multi.Assoc, err = ParseAssoc(assoc)
	if err != nil {
		t.Fatal(err)
	}
	if multi.AddDomain(domain) != nil || multi.Next("北京", 1)[0].Target != "天气" {
		t.Fatal("overlay")
	}
	overlay := obj{}
	for raw, want := range map[string]string{"gith": "GitHub", "githbu": "GitHub", "guangkejiao": "光刻胶", "nihaogithub": "泥好GitHub"} {
		got := multi.Decode(raw, "")
		if len(got) == 0 || got[0].Text != want {
			t.Fatal(raw, got)
		}
		overlay[raw] = got
	}
	hash := sha256.Sum256(domain)
	packs := []Recommendation{{ID: "tech-semi-ee", Rev: "1", Bytes: len(domain), SHA: hex.EncodeToString(hash[:]), URL: "https://example.org/pack-tech-semi-ee.pack"}}
	vectors := obj{
		"multiDecode": overlay, "assocNext": obj{"北京": multi.Next("北京", 5), "微信": multi.Next("微信", 5)},
		"decode":               results,
		"swapUint32ThenRehash": []int{indexStart, indexStart + 8},
		"editing": []obj{
			{"keys": "ceshi", "pageSize": 5, "page": 1, "first": d.Decode("ceshi", "")[5].Text},
			{"keys": "nihaobeijing", "select": "泥好", "consumed": 5, "remaining": "beijing", "backspace": "nihaobeijing"},
		},
		"next": obj{"北京": d.Next("北京", 16)}, "baseOnly": obj{"nihao": "你好", "nh": "你好"}, "without北京大学": obj{"beijingdaxue": "北京大学", "last": "大学"},
		"corruptXor255ThenRehashExceptSha": bad, "truncateBytes": 1,
		"rpc": []obj{{"type": "ime-meta", "id": 1, "format": 1, "base": 1},
			{"type": "ime-info", "id": 1, "source": source, "format": 1, "base": 1, "rev": "1", "bytes": len(p), "sha": sha, "recommendedPacks": packs},
			{"type": "ime-get", "id": 2, "source": source, "base": 1, "rev": "1", "sha": sha}, {"binaryBase64": base64.StdEncoding.EncodeToString(frame)},
			{"type": "ime-end", "id": 2, "bytes": len(p), "sha": sha, "recommendedPacks": packs},
			{"type": "ime-revoke", "id": 0, "source": source}},
		"applyIMEPack": []obj{{"op": "select", "source": source, "epoch": "1"},
			{"op": "recommend", "source": source, "epoch": "1", "packs": packs},
			{"op": "install", "source": source, "epoch": "1", "base": 1, "rev": "1", "sha": sha, "data": base64.StdEncoding.EncodeToString(p)},
			{"op": "remove", "source": source, "epoch": "2"}},
		"imePackState": obj{"source": source, "epoch": "1", "rev": "1", "base": 1, "sha": sha},
	}
	data, _ := json.MarshalIndent(vectors, "", "  ")
	golden(t, "vectors.json", append(data, 10))
	sum := sha256.Sum256(b)
	data, _ = json.MarshalIndent(obj{"format": 1, "baseVersion": 1, "bytes": len(b), "sha256": hex.EncodeToString(sum[:])}, "", "  ")
	golden(t, "manifest.json", append(data, 10))
}
