package imepack

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSentenceTypoToleranceSynthetic(t *testing.T) {
	base, err := Encode(false, 1, []Word{
		{Text: "今天", Freq: 80000, Readings: []Reading{{Full: "jintian", Short: "jt"}}, Edges: []Edge{{Target: "天气", Weight: 900}}},
		{Text: "天气", Freq: 70000, Readings: []Reading{{Full: "tianqi", Short: "tq"}}, Edges: []Edge{{Target: "真好", Weight: 800}}},
		{Text: "真好", Freq: 50000, Readings: []Reading{{Full: "zhenhao", Short: "zh"}}},
		{Text: "我们", Freq: 90000, Readings: []Reading{{Full: "women", Short: "wm"}}, Edges: []Edge{{Target: "都", Weight: 700}}},
		{Text: "都", Freq: 60000, Readings: []Reading{{Full: "dou", Short: "d"}}, Edges: []Edge{{Target: "喜欢", Weight: 700}}},
		{Text: "喜欢", Freq: 65000, Readings: []Reading{{Full: "xihuan", Short: "xh"}}},
		{Text: "这个", Freq: 90000, Readings: []Reading{{Full: "zhege", Short: "zg"}}, Edges: []Edge{{Target: "时候", Weight: 850}}},
		{Text: "时候", Freq: 75000, Readings: []Reading{{Full: "shihou", Short: "sh"}}},
		{Text: "四", Freq: 20000, Readings: []Reading{{Full: "si", Short: "s"}}},
		{Text: "后", Freq: 20000, Readings: []Reading{{Full: "hou", Short: "h"}}},
		{Text: "可以", Freq: 85000, Readings: []Reading{{Full: "keyi", Short: "ky"}}, Edges: []Edge{{Target: "吗", Weight: 800}}},
		{Text: "吗", Freq: 60000, Readings: []Reading{{Full: "ma", Short: "m"}}},
		{Text: "进", Freq: 10000, Readings: []Reading{{Full: "jin", Short: "j"}}},
		{Text: "太", Freq: 10000, Readings: []Reading{{Full: "tai", Short: "t"}}},
		{Text: "那", Freq: 10000, Readings: []Reading{{Full: "na", Short: "n"}}},
		{Text: "我", Freq: 40000, Readings: []Reading{{Full: "wo", Short: "w"}}},
		{Text: "肯", Freq: 8000, Readings: []Reading{{Full: "ken", Short: "k"}}},
		{Text: "去", Freq: 40000, Readings: []Reading{{Full: "qu", Short: "q"}}},
		{Text: "怎", Freq: 9000, Readings: []Reading{{Full: "zen", Short: "z"}}},
		{Text: "好", Freq: 30000, Readings: []Reading{{Full: "hao", Short: "h"}}},
		{Text: "北京大学", Freq: 50000, Readings: []Reading{{Full: "beijingdaxue", Short: "bjdx"}}},
	})
	if err != nil {
		t.Fatalf("encode base: %v", err)
	}
	pack, err := Parse(base)
	if err != nil {
		t.Fatalf("parse base: %v", err)
	}
	dec := Decoder{Base: pack}

	cases := []struct {
		raw  string
		want string
	}{
		{"jintaintianqi", "今天天气"},
		{"jintizntianqi", "今天天气"},
		{"jintiantianqizenhao", "今天天气真好"},
		{"jintaintianqizenhao", "今天天气真好"},
		{"womnedouxihuan", "我们都喜欢"},
		{"wommendouxihuan", "我们都喜欢"},
		{"zhegesihou", "这个时候"},
		{"kyeima", "可以吗"},
		{"wokenqu", "我们去"},
		{"bjdx", "北京大学"},
	}
	for _, tc := range cases {
		cands := dec.Decode(tc.raw, "", 16)
		if len(cands) == 0 || cands[0].Text != tc.want {
			var top []string
			for i := 0; i < min(5, len(cands)); i++ {
				top = append(top, cands[i].Text)
			}
			t.Errorf("Decode(%q): want top=%q, got %v", tc.raw, tc.want, top)
		}
	}
}

func TestSentenceTypoToleranceRealV2Packs(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	v2 := filepath.Join(home, "Library", "Caches", "mypeless", "ime", "v2")
	baseBytes, err := os.ReadFile(filepath.Join(v2, "base-zh.pack"))
	if err != nil {
		t.Skip("v2 base-zh.pack not present")
	}
	base, err := Parse(baseBytes)
	if err != nil {
		t.Fatalf("parse v2 base: %v", err)
	}
	var en *Pack
	if enBytes, err := os.ReadFile(filepath.Join(v2, "base-en.pack")); err == nil {
		en, _ = Parse(enBytes)
	}
	var assoc *Assoc
	if aBytes, err := os.ReadFile(filepath.Join(v2, "assoc-zh.pack")); err == nil {
		assoc, _ = ParseAssoc(aBytes)
	}
	dec := Decoder{Base: base, English: en, Assoc: assoc}

	cases := []struct {
		raw  string
		want string
	}{
		{"jintaintianqi", "今天天气"},
		{"jintaintianqizhenhao", "今天天气真好"},
		{"jintiantianqizenhao", "今天天气真好"},
		{"womnedouhenxihuan", "我们都很喜欢"},
		{"wommendouhenxihuan", "我们都很喜欢"},
		{"zhegesihou", "这个时候"},
		{"kyeima", "可以吗"},
		{"jintizntianqi", "今天天气"},
		{"womemdouqu", "我们都去"},
		{"niihaoma", "你好吗"},
		{"mingtinwanshang", "明天晚上"},
	}
	for _, tc := range cases {
		start := time.Now()
		cands := dec.Decode(tc.raw, "", 32)
		elapsed := time.Since(start)
		found := -1
		for i := 0; i < min(3, len(cands)); i++ {
			if cands[i].Text == tc.want && cands[i].Consumed == len(tc.raw) {
				found = i
				break
			}
		}
		if found < 0 {
			var top []string
			for i := 0; i < min(5, len(cands)); i++ {
				top = append(top, cands[i].Text)
			}
			t.Errorf("v2 Decode(%q): want %q in top 3, got %v (took %v)", tc.raw, tc.want, top, elapsed)
		} else {
			t.Logf("v2 Decode(%q) -> #%d %q in %v", tc.raw, found+1, tc.want, elapsed)
		}
		if elapsed > 20*time.Millisecond {
			t.Errorf("v2 Decode(%q) too slow: %v", tc.raw, elapsed)
		}
	}
}
