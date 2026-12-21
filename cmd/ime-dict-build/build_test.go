package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"unicode/utf16"

	"github.com/ybbapp/mypeless/internal/imepack"
)

func TestBuild(t *testing.T) {
	raw := "\ufeff北 1.5 1 bei\r\n京 0.2 0 jing\n北京 9.7 0 bei jing\n行 2 1 hang\n行 3.4 0 xing\n女 1 0 nǚ\n"
	data, _ := binary.Append(nil, binary.LittleEndian, utf16.Encode([]rune(raw)))
	a, e := compile(data)
	if e != nil {
		t.Fatal(e)
	}
	b, e := compile(data)
	if e != nil {
		t.Fatal(e)
	}
	for name, content := range a {
		if !bytes.Equal(content, b[name]) {
			t.Fatal(name)
		}
	}
	p, e := imepack.Parse(a["base-zh.pack"])
	if e != nil {
		t.Fatal(e)
	}
	d := imepack.Decoder{Base: p}
	if links := d.Next("北", 1); len(links) != 1 || links[0].Weight != 1024 || links[0].Target != "京" {
		t.Fatal(links)
	}
	if len(p.Words) != 5 || !bytes.Contains(a["readings.tsv"], []byte("行\txing\t3\n行\thang\t2\n")) || d.Lookup("nv", "")[0].Text != "女" {
		t.Fatal(string(a["readings.tsv"]))
	}
	for _, bad := range [][]byte{data[2:], data[:5], {255, 254, 65, 0}} {
		if _, e := compile(bad); e == nil {
			t.Fatal("bad UTF-16")
		}
	}
}

func TestSingleCharFilterAndPolyphones(t *testing.T) {
	zi := map[string]map[string]int{
		"的": {"de": 48288412, "di": 1041},
		"不": {"bu": 510341, "fou": 25},
		"了": {"le": 5521194, "liao": 26264},
		"和": {"he": 6631425, "hu": 516, "huo": 1322},
		"提": {"ti": 103432, "di": 1045},
		"内": {"nei": 144635, "na": 1949},
		"戏": {"xi": 2503, "hu": 30},
		"核": {"he": 6965, "hu": 508},
		"给": {"gei": 590951, "ji": 666},
		"給": {"gei": 73869},
		"长": {"zhang": 49072, "chang": 36122},
		"行": {"xing": 92900, "hang": 16419, "heng": 101},
		"重": {"zhong": 54918, "chong": 13395},
		"乐": {"le": 690149, "yue": 6767, "lao": 21},
		"还": {"hai": 647066, "huan": 57765},
		"得": {"de": 6434089, "dei": 99368},
		"着": {"zhe": 65672, "zhao": 2820, "zhuo": 2910},
		"没": {"mei": 189122, "mo": 693},
		"都": {"dou": 1228468, "du": 2757},
		"会": {"hui": 1032027, "kuai": 3390},
		"觉": {"jue": 6663, "jiao": 647},
		"调": {"diao": 13289, "tiao": 9061, "zhou": 34},
		"差": {"cha": 61463, "chai": 2730, "ci": 528},
		"𤊻": {"fou": 100}, // Ext-B (> U+9FFF) must be dropped
		"妚": {"fou": 556}, // Rare archaic variant must be dropped
		"否": {"fou": 3394},
	}
	jichuChars := map[rune]bool{'的': true, '不': true, '了': true, '和': true, '给': true, '否': true}
	entries := filterSingleChars(zi, jichuChars, nil)
	got := map[string][]string{}
	for _, e := range entries {
		got[e.text] = append(got[e.text], e.key.Full)
	}
	// Hijacking rare secondary readings must be absent.
	for _, bad := range [][2]string{
		{"的", "di"}, {"不", "fou"}, {"了", "liao"}, {"和", "hu"}, {"和", "huo"},
		{"提", "di"}, {"内", "na"}, {"戏", "hu"}, {"核", "hu"}, {"给", "ji"},
		{"行", "heng"}, {"调", "zhou"}, {"乐", "lao"},
	} {
		if slices.Contains(got[bad[0]], bad[1]) {
			t.Fatalf("unexpected rare reading %s -> %s in %v", bad[0], bad[1], got[bad[0]])
		}
	}
	// Ext-B, traditional duplicate 給, and rare 妚 must be absent.
	for _, dropped := range []string{"給", "𤊻", "妚"} {
		if len(got[dropped]) > 0 {
			t.Fatalf("expected %s to be filtered out, got %v", dropped, got[dropped])
		}
	}
	// Balanced polyphones must be preserved.
	for _, want := range [][2]string{
		{"长", "chang"}, {"长", "zhang"},
		{"行", "xing"}, {"行", "hang"},
		{"重", "zhong"}, {"重", "chong"},
		{"乐", "le"}, {"乐", "yue"},
		{"还", "hai"}, {"还", "huan"},
		{"得", "de"}, {"得", "dei"},
		{"着", "zhe"}, {"着", "zhao"},
		{"没", "mei"}, {"没", "mo"},
		{"都", "dou"}, {"都", "du"},
		{"会", "hui"}, {"会", "kuai"},
		{"觉", "jue"}, {"觉", "jiao"},
		{"调", "tiao"}, {"调", "diao"},
		{"差", "cha"}, {"差", "chai"},
		{"否", "fou"},
	} {
		if !slices.Contains(got[want[0]], want[1]) {
			t.Fatalf("missing balanced reading %s -> %s in %v", want[0], want[1], got[want[0]])
		}
	}
}

func TestDictionaryWithLMFusesEdges(t *testing.T) {
	entries := sorted([]entry{
		{text: "今天", spelling: "jin tian", freq: 1000, key: imepack.Reading{Full: "jintian", Short: "jt"}},
		{text: "天气", spelling: "tian qi", freq: 1000, key: imepack.Reading{Full: "tianqi", Short: "tq"}},
		{text: "真好", spelling: "zhen hao", freq: 1000, key: imepack.Reading{Full: "zhenhao", Short: "zh"}},
	})
	lm := &languageModel{
		tokens:   []string{"今天", "天气", "真好"},
		index:    map[string]uint32{"今天": 0, "天气": 1, "真好": 2},
		unigrams: []float32{-2.5, -3.0, -3.2},
		bigrams: []lmBigram{
			{from: 0, to: 1, prob: -1.1},
			{from: 1, to: 2, prob: -1.5},
		},
	}
	words := dictionaryWithLM(entries, imepack.MaxBase, lm)
	data, err := imepack.Encode(false, 1, words)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := imepack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	d := imepack.Decoder{Base: pack}
	links := d.Next("今天", 5)
	if len(links) == 0 || links[0].Target != "天气" || links[0].Weight < 350 || links[0].Weight > 512 {
		t.Fatalf("expected fused LM edge 今天 -> 天气 (350..512), got %v", links)
	}
	res := d.Decode("jintiantianqizhenhao", "")
	if len(res) == 0 || res[0].Text != "今天天气真好" {
		t.Fatalf("expected 今天天气真好, got %v", res)
	}
}

func TestBaseRanking(t *testing.T) {
	dir := os.Getenv("IME_DIST")
	if dir == "" {
		t.Skip("set IME_DIST to the output of make ime-check")
	}
	data, err := os.ReadFile(filepath.Join(dir, "base-zh.pack"))
	if err != nil {
		t.Fatal(err)
	}
	pack, err := imepack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	d := imepack.Decoder{Base: pack}
	if enBytes, err := os.ReadFile(filepath.Join(dir, "base-en.pack")); err == nil {
		d.English, err = imepack.ParseEnglish(enBytes)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := checkRanking(d); err != nil {
		t.Fatal(err)
	}
	singleCount, edgeCount := 0, 0
	for _, w := range pack.Words {
		if len([]rune(w.Text)) == 1 {
			singleCount++
		}
		edgeCount += len(w.Edges)
	}
	t.Logf("words=%d singleChars=%d baseEdges=%d", len(pack.Words), singleCount, edgeCount)
	if singleCount < 7000 || singleCount > 10000 {
		t.Fatalf("unexpected single-char count %d (want 7000..10000)", singleCount)
	}
	if edgeCount < 200000 {
		t.Fatalf("expected fused LM edges in base-zh.pack, got %d", edgeCount)
	}

	for _, tc := range []struct {
		key    string
		first  string
		forbid []string
	}{
		{"di", "地", []string{"的", "di", "提"}},
		{"fou", "否", []string{"不", "妚", "紑"}},
		{"liao", "聊", []string{"了"}},
		{"hu", "户", []string{"和", "戏", "核"}},
		{"na", "那", []string{"Na", "内", "南"}},
		{"he", "和", []string{"He", "he"}},
		{"gei", "给", []string{"給"}},
	} {
		got := d.Decode(tc.key, "", 5)
		if len(got) == 0 || got[0].Text != tc.first {
			t.Fatalf("%s: want first %s, got %v", tc.key, tc.first, got)
		}
		for _, bad := range tc.forbid {
			if slices.ContainsFunc(got, func(c imepack.Candidate) bool { return c.Text == bad }) {
				t.Fatalf("%s: top-5 hijacked by %s: %v", tc.key, bad, got)
			}
		}
	}
	for _, tc := range [][2]string{
		{"yingai", "应该"}, {"zidao", "知道"}, {"sihou", "时候"},
		{"nhiao", "你好"}, {"womne", "我们"}, {"shenem", "什么"},
		{"buhaoyis", "不好意思"}, {"niihao", "你好"}, {"kyei", "可以"},
		{"woken", "我们"}, {"jintiantianqizhenhao", "今天天气真好"},
	} {
		got := d.Decode(tc[0], "", 5)
		if !slices.ContainsFunc(got, func(c imepack.Candidate) bool { return c.Text == tc[1] && c.Consumed == len(tc[0]) }) {
			t.Fatalf("%s: missing %s in top-5: %v", tc[0], tc[1], got)
		}
	}
}
