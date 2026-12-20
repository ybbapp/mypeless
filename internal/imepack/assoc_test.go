package imepack

import (
	"bytes"
	"testing"
)

func TestSidecarValidationAndFallback(t *testing.T) {
	b, err := EncodeAssoc(map[string][]Edge{"今天": {{"晚上", 20}, {"下午", 10}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{6, 12, 16, 20, 24, 32, 64, 68, 70, 74, 76, 80, 90} {
		bad := bytes.Clone(b)
		bad[offset] ^= 255
		if offset != 32 {
			copy(bad[32:], assocHash(bad))
		}
		if _, err := ParseAssoc(bad); err == nil {
			t.Fatalf("accepted corruption at %d", offset)
		}
	}
	a, err := ParseAssoc(b)
	if err != nil {
		t.Fatal(err)
	}
	w := sample("北京", "bei jing", 5)
	w.Edges = []Edge{{"大学", 4}}
	data, base := mustPack(t, false, 1, []Word{w, sample("大学", "da xue", 10)})
	d := Decoder{Base: base, Assoc: a}
	if got := d.Next("北京", 5); len(got) != 1 || got[0].Target != "大学" {
		t.Fatal(got)
	}
	for range MaxDomains {
		if err := d.AddDomain(data); err != nil {
			t.Fatal(err)
		}
	}
	if d.AddDomain(data) == nil || len(d.Domains) != 4 {
		t.Fatal("domain limit")
	}
	if _, err := ParseEnglish(data); err == nil {
		t.Fatal("accepted pinyin as English")
	}
}
