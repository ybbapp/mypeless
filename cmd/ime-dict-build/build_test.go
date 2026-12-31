package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/klauspost/compress/zstd"
	"github.com/ybbapp/mypeless/internal/imepack"
	"golang.org/x/text/unicode/norm"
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

func TestModernSupplementAndTermsValidation(t *testing.T) {
	entries, floors, err := parseModernSupplement(modernSupplementTSV)
	if err != nil {
		t.Fatalf("parseModernSupplement failed: %v", err)
	}
	if len(entries) < 800 {
		t.Fatalf("expected >= 800 supplement entries, got %d", len(entries))
	}
	seenSupp := make(map[string]bool, len(entries))
	for _, x := range entries {
		if seenSupp[x.text] {
			t.Fatalf("duplicate supplement word %q", x.text)
		}
		seenSupp[x.text] = true
		if !imepack.Letters(x.key.Full) || !imepack.Letters(x.key.Short) {
			t.Fatalf("invalid MPY1 reading for %q: %+v", x.text, x.key)
		}
		if !norm.NFC.IsNormalString(x.text) {
			t.Fatalf("non-NFC word %q", x.text)
		}
	}

	rawTerms, err := os.ReadFile(filepath.Join("..", "..", "third_party", "tech-glossary", "terms.tsv"))
	if err != nil {
		t.Fatalf("read terms.tsv: %v", err)
	}
	seenTerms := map[string]bool{}
	termCount := 0
	for lineNo, line := range strings.Split(string(rawTerms), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		f := strings.Split(trimmed, "\t")
		if len(f) < 3 || len(f) > 4 {
			t.Fatalf("terms.tsv:%d invalid column count %d: %q", lineNo+1, len(f), line)
		}
		if f[0] != "common" && f[0] != "tech-ai-dev" && f[0] != "tech-semi-ee" {
			t.Fatalf("terms.tsv:%d unexpected domain %q", lineNo+1, f[0])
		}
		if f[1] != "base" && f[1] != "extra" {
			t.Fatalf("terms.tsv:%d unexpected scope %q", lineNo+1, f[1])
		}
		if !norm.NFC.IsNormalString(f[2]) {
			t.Fatalf("terms.tsv:%d non-NFC text %q", lineNo+1, f[2])
		}
		if seenTerms[f[2]] {
			t.Fatalf("terms.tsv:%d duplicate term %q", lineNo+1, f[2])
		}
		seenTerms[f[2]] = true
		if len(f) == 3 {
			x := english(f[2], 1)
			if !imepack.Letters(x.key.Full) || !imepack.Letters(x.key.Short) {
				t.Fatalf("terms.tsv:%d invalid English MPY1 key for %q: %+v", lineNo+1, f[2], x.key)
			}
		} else {
			x, err := chinese(f[2], f[3], 1)
			if err != nil || !imepack.Letters(x.key.Full) || !imepack.Letters(x.key.Short) {
				t.Fatalf("terms.tsv:%d invalid reading for %q (%q): %v", lineNo+1, f[2], f[3], err)
			}
			for _, part := range strings.Split(f[3], " ") {
				if !imepack.Letters(part) {
					t.Fatalf("terms.tsv:%d non-MPY1 syllable %q for %q", lineNo+1, part, f[2])
				}
			}
		}
		termCount++
	}
	if termCount < 300 {
		t.Fatalf("expected >= 300 tech glossary terms, got %d", termCount)
	}

	// Verify all 32 R74 missing words (31 Han + citywalk) and 28 R74 low-freq words.
	r74Missing := []string{
		"松弛感", "情绪价值", "搭子", "显眼包", "班味", "提示词", "向量数据库", "灰度发布",
		"压测", "大模型应用", "推理加速", "冒烟测试", "新能源汽车", "扫地机器人", "轻食", "citywalk",
		"具身智能", "低空经济", "智驾", "闪充", "私域", "公域", "整挺好", "掉键",
		"防误触", "快打", "邻键", "模糊音", "简拼", "全拼", "候选词", "上屏",
	}
	for _, w := range r74Missing {
		if !seenSupp[w] && !seenTerms[w] {
			t.Fatalf("missing R74 required word %q in supplement/terms", w)
		}
		if seenSupp[w] && floors[w] < 20000 {
			t.Fatalf("R74 word %q floor too low: %d", w, floors[w])
		}
	}
	r74Low := []string{
		"联调", "剪贴板", "抓手", "容错", "智能体", "词库", "排期", "润色",
		"摆烂", "卡顿", "大模型", "工作流", "上下文", "提示工程", "微服务", "热更新",
		"冷启动", "高并发", "低延迟", "端到端", "自回归", "多模态", "语音识别", "快捷键",
		"悬浮窗", "触控板", "自适应", "分辨率",
	}
	for _, w := range r74Low {
		if !seenSupp[w] || floors[w] < 20000 {
			t.Fatalf("R74 low-freq word %q missing or floor too low (%d)", w, floors[w])
		}
	}
}

func TestValidateProfile(t *testing.T) {
	if err := validateProfile("full"); err != nil {
		t.Fatalf("expected full valid: %v", err)
	}
	if err := validateProfile("seed"); err != nil {
		t.Fatalf("expected seed valid: %v", err)
	}
	for _, bad := range []string{"", "mini", "FULL", "Seed"} {
		if err := validateProfile(bad); err == nil {
			t.Fatalf("expected invalid profile %q to fail", bad)
		}
	}
}

func TestIMEBaseManifestDeterministicAndVerified(t *testing.T) {
	zh, err := imepack.Encode(false, 1, []imepack.Word{
		{Text: "你", Freq: 100, Readings: []imepack.Reading{{Full: "ni", Short: "n"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	en, err := imepack.Encode(false, 1, []imepack.Word{
		{Text: "hello", Freq: 100, Readings: []imepack.Reading{{Full: "hello", Short: "hello"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assoc, err := imepack.EncodeAssoc(map[string][]imepack.Edge{
		"今天": {{Target: "天气", Weight: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"base-zh.pack":  zh,
		"base-en.pack":  en,
		"assoc-zh.pack": assoc,
	}
	a, err := encodeIMEBaseManifest("seed", files)
	if err != nil {
		t.Fatal(err)
	}
	b, err := encodeIMEBaseManifest("seed", files)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatalf("manifest not deterministic:\n%s\n---\n%s", a, b)
	}
	var m imeBaseManifest
	if err := json.Unmarshal(a, &m); err != nil {
		t.Fatal(err)
	}
	combinedSum := sha256.Sum256([]byte(digest(zh) + digest(en) + digest(assoc)))
	wantVersion := fmt.Sprintf("v2-%x", combinedSum)[:15]
	if m.Schema != 1 || m.Tier != "seed" || m.Version != wantVersion {
		t.Fatalf("unexpected manifest header: %+v (want version %s)", m, wantVersion)
	}
	if len(m.Packs) != 3 ||
		m.Packs[0].ID != "base-zh" || m.Packs[0].Format != "mpy1" || m.Packs[0].Path != "/api/compute/ime/packs/base-zh.pack" ||
		m.Packs[1].ID != "base-en" || m.Packs[1].Format != "mpy1" || m.Packs[1].Path != "/api/compute/ime/packs/base-en.pack" ||
		m.Packs[2].ID != "assoc-zh" || m.Packs[2].Format != "mpa1" || m.Packs[2].Path != "/api/compute/ime/packs/assoc-zh.pack" {
		t.Fatalf("unexpected packs: %+v", m.Packs)
	}
	if err := verifyIMEBaseManifest(a, "seed", files); err != nil {
		t.Fatalf("verifyIMEBaseManifest failed: %v", err)
	}
	if err := verifyIMEBaseManifest(a, "full", files); err == nil {
		t.Fatalf("expected tier mismatch to fail")
	}
	tampered := bytes.Clone(a)
	tampered = bytes.Replace(tampered, []byte("base-zh.pack"), []byte("bad-zh.pack"), 1)
	if err := verifyIMEBaseManifest(tampered, "seed", files); err == nil {
		t.Fatalf("expected tampered manifest to fail")
	}

	// Verify optional packs are cleanly omitted (--no-assoc / aosp).
	onlyZH := map[string][]byte{"base-zh.pack": zh}
	rawOnly, err := encodeIMEBaseManifest("full", onlyZH)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyIMEBaseManifest(rawOnly, "full", onlyZH); err != nil {
		t.Fatalf("verify single-pack manifest failed: %v", err)
	}

	// Verify full profile emits optional_packs:[lm-zh] without changing Packs or Version,
	// while seed profile omits optional_packs completely.
	lmPack, err := imepack.EncodeLM(imepack.LMInput{
		UnkProb: -6.272,
		Unigrams: []imepack.LMUnigram{
			{Text: "今天", Prob: -2.0, BO: -0.4},
			{Text: "天气", Prob: -2.5, BO: -0.3},
		},
		Bigrams: []imepack.LMBigram{
			{W1: 0, W2: 1, Prob: -1.0, BO: 0.0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fullWithLM := map[string][]byte{
		"base-zh.pack":  zh,
		"base-en.pack":  en,
		"assoc-zh.pack": assoc,
		"lm-zh.pack":    lmPack,
	}
	rawFullNoLM, err := encodeIMEBaseManifest("full", files)
	if err != nil {
		t.Fatal(err)
	}
	rawFullWithLM, err := encodeIMEBaseManifest("full", fullWithLM)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawFullNoLM, []byte("optional_packs")) {
		t.Fatalf("manifest without lm-zh should omit optional_packs:\n%s", rawFullNoLM)
	}
	var mNoLM, mWithLM imeBaseManifest
	if err := json.Unmarshal(rawFullNoLM, &mNoLM); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawFullWithLM, &mWithLM); err != nil {
		t.Fatal(err)
	}
	if mWithLM.Version != mNoLM.Version || len(mWithLM.Packs) != 3 {
		t.Fatalf("optional lm-zh changed core Version/Packs: %+v vs %+v", mWithLM, mNoLM)
	}
	if len(mWithLM.OptionalPacks) != 1 ||
		mWithLM.OptionalPacks[0].ID != "lm-zh" ||
		mWithLM.OptionalPacks[0].File != "lm-zh.pack" ||
		mWithLM.OptionalPacks[0].Format != "mlm1" ||
		mWithLM.OptionalPacks[0].Bytes != len(lmPack) ||
		mWithLM.OptionalPacks[0].SHA256 != digest(lmPack) ||
		mWithLM.OptionalPacks[0].Path != "/api/compute/ime/packs/lm-zh.pack" {
		t.Fatalf("unexpected optional_packs: %+v", mWithLM.OptionalPacks)
	}
	if err := verifyIMEBaseManifest(rawFullWithLM, "full", fullWithLM); err != nil {
		t.Fatalf("verifyIMEBaseManifest with lm-zh failed: %v", err)
	}
	// Seed tier must omit optional_packs even if lm-zh.pack is present in map.
	rawSeedWithLM, err := encodeIMEBaseManifest("seed", fullWithLM)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawSeedWithLM, []byte("optional_packs")) {
		t.Fatalf("seed manifest must omit optional_packs:\n%s", rawSeedWithLM)
	}
}

func TestDictionaryWithBudgetAndCap(t *testing.T) {
	entries := []entry{
		{text: "你", spelling: "ni", freq: 100, key: imepack.Reading{Full: "ni", Short: "n"}},
		{text: "好", spelling: "hao", freq: 90, key: imepack.Reading{Full: "hao", Short: "h"}},
		{text: "我", spelling: "wo", freq: 80, key: imepack.Reading{Full: "wo", Short: "w"}},
		{text: "们", spelling: "men", freq: 70, key: imepack.Reading{Full: "men", Short: "m"}},
		{text: "你好", spelling: "ni hao", freq: 500, key: imepack.Reading{Full: "nihao", Short: "nh"}},
		{text: "我们", spelling: "wo men", freq: 400, key: imepack.Reading{Full: "women", Short: "wm"}},
		{text: "今天", spelling: "jin tian", freq: 300, key: imepack.Reading{Full: "jintian", Short: "jt"}},
	}
	lm := &languageModel{
		tokens:   []string{"你好", "我们", "今天"},
		index:    map[string]uint32{"你好": 0, "我们": 1, "今天": 2},
		unigrams: []float32{-2.0, -2.1, -2.5},
		bigrams:  []lmBigram{{from: 0, to: 1, prob: -1.0}, {from: 1, to: 2, prob: -1.1}},
	}
	words := dictionaryWithBudget(sorted(entries), 1024, lm, 2, 16, 16, false)
	singles := 0
	multis := 0
	for _, w := range words {
		if len([]rune(w.Text)) == 1 {
			singles++
		} else {
			multis++
		}
	}
	if singles != 4 || multis != 2 {
		t.Fatalf("expected 4 single + 2 multi words, got single=%d multi=%d (%v)", singles, multis, words)
	}
	data, err := imepack.Encode(false, 1, words)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 1024 {
		t.Fatalf("encoded pack %d exceeds budget 1024", len(data))
	}
	// Edge reserve should keep at least one edge for 你好 -> 我们.
	p, err := imepack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	d := imepack.Decoder{Base: p}
	if links := d.Next("你好", 1); len(links) == 0 || links[0].Target != "我们" {
		t.Fatalf("expected reserved edge 你好 -> 我们, got %v", links)
	}

	// Test English word cap.
	en := []entry{
		english("alpha", 500),
		english("beta", 400),
		english("gamma", 300),
		english("delta", 200),
	}
	enWords := dictionaryWithCap(sorted(en), 4096, 2)
	if len(enWords) != 2 || enWords[0].Text != "alpha" || enWords[1].Text != "beta" {
		t.Fatalf("unexpected capped English words: %+v", enWords)
	}
}

func TestAssociationsFromLMBudget(t *testing.T) {
	words := []imepack.Word{
		{Text: "今天", Freq: 1000},
		{Text: "天气", Freq: 900},
		{Text: "晚上", Freq: 800},
		{Text: "下午", Freq: 700},
		{Text: "工作", Freq: 600},
	}
	lm := &languageModel{
		tokens:   []string{"今天", "天气", "晚上", "下午", "工作"},
		index:    map[string]uint32{"今天": 0, "天气": 1, "晚上": 2, "下午": 3, "工作": 4},
		unigrams: []float32{-2.0, -2.5, -2.7, -2.8, -2.4},
		bigrams: []lmBigram{
			{from: 0, to: 1, prob: -1.5},
			{from: 0, to: 2, prob: -1.6},
			{from: 0, to: 3, prob: -1.7},
			{from: 0, to: 4, prob: -1.8},
		},
	}
	data, err := associationsFromLMBudget(lm, words, 3, 2, 256)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 256 {
		t.Fatalf("assoc pack %d exceeds 256 byte budget", len(data))
	}
	a, err := imepack.ParseAssoc(data)
	if err != nil {
		t.Fatal(err)
	}
	links := a.Next("今天", 5)
	if len(links) != 3 || links[0].Target != "天气" || links[1].Target != "晚上" || links[2].Target != "下午" {
		t.Fatalf("unexpected budgeted associations: %v", links)
	}
}

func makeSyntheticARPATarZst(t *testing.T, arpa string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	body := []byte(arpa)
	if err := tw.WriteHeader(&tar.Header{
		Name: "lm_sc.arpa",
		Mode: 0o644,
		Size: int64(len(body)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLoadARPA3GramAndBuildLMPack(t *testing.T) {
	arpa := strings.Join([]string{
		`\data\`,
		`ngram 1=6`,
		`ngram 2=4`,
		`ngram 3=2`,
		``,
		`\1-grams:`,
		`-6.271928	<unk>	0`,
		`-2.0	今天	-0.4`,
		`-2.5	天气	-0.3`,
		`-3.2	真好	-0.1`,
		`-4.0	真号	0`,
		`-3.5	词外	-0.2`,
		``,
		`\2-grams:`,
		`-1.0	今天 天气	-0.5`,
		`-1.5	天气 真好	0`,
		`-3.8	天气 真号	-0.1`,
		`-1.2	今天 词外	-0.2`,
		``,
		`\3-grams:`,
		`-0.3	今天 天气 真好`,
		`-0.4	今天 词外 真好`,
		``,
		`\end\`,
		``,
	}, "\n")

	archive := makeSyntheticARPATarZst(t, arpa)
	lm, err := loadLanguageModel(archive)
	if err != nil {
		t.Fatalf("loadLanguageModel failed: %v", err)
	}
	if !lm.hasUnkProb || lm.unkProb > -6.27 || lm.unkProb < -6.28 {
		t.Fatalf("unexpected unkProb: has=%v val=%v", lm.hasUnkProb, lm.unkProb)
	}
	if len(lm.tokens) != 5 || len(lm.bigrams) != 4 || len(lm.trigrams) != 2 {
		t.Fatalf("unexpected ARPA counts: V=%d B=%d T=%d", len(lm.tokens), len(lm.bigrams), len(lm.trigrams))
	}

	// Intersect with base-zh vocabulary excluding "词外" and including a non-Han English word.
	words := []imepack.Word{
		{Text: "今天", Freq: 1000},
		{Text: "天气", Freq: 900},
		{Text: "真好", Freq: 800},
		{Text: "真号", Freq: 100},
		{Text: "GitHub", Freq: 500},
	}
	raw1, err := buildLMPack(lm, words)
	if err != nil {
		t.Fatalf("buildLMPack failed: %v", err)
	}
	raw2, err := buildLMPack(lm, words)
	if err != nil {
		t.Fatalf("buildLMPack second run failed: %v", err)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Fatal("buildLMPack output is not deterministic")
	}

	opened, err := imepack.OpenLM(raw1, true)
	if err != nil {
		t.Fatalf("OpenLM failed: %v", err)
	}
	if err := opened.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if opened.UnigramCount() != 4 || opened.BigramCount() != 3 || opened.TrigramParentCount() != 2 || opened.TrigramCount() != 1 {
		t.Fatalf("unexpected MLM1 counts: V=%d B=%d P=%d T=%d",
			opened.UnigramCount(), opened.BigramCount(), opened.TrigramParentCount(), opened.TrigramCount())
	}
	if _, ok := opened.WordID("词外"); ok {
		t.Fatal("out-of-vocabulary word 词外 should have been filtered out")
	}
	wToday, _ := opened.WordID("今天")
	wWeather, _ := opened.WordID("天气")
	wGood, _ := opened.WordID("真好")
	wBad, _ := opened.WordID("真号")
	if got := opened.Score3Q(wToday, wWeather, wGood); got != -900 {
		t.Fatalf("Score3Q(今天, 天气, 真好) = %d, want -900", got)
	}
	if got := opened.TrigramDelta(wToday, wWeather, wGood); got != 254 {
		t.Fatalf("TrigramDelta(今天, 天气, 真好) = %d, want 254", got)
	}
	if got := opened.TrigramDelta(wToday, wWeather, wBad); got != -106 {
		t.Fatalf("TrigramDelta backoff(今天, 天气, 真号) = %d, want -106", got)
	}
}
