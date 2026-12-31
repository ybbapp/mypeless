package imepack

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestLoadReadingTableAndPronounce(t *testing.T) {
	tsv := strings.Join([]string{
		"语\tyu\t2",
		"语言\tyu yan\t8",
		"语言\tyu an\t1",
		"编程\tbian cheng\t10",
		"驱动\tqu dong\t20",
		"重庆\tchong qing\t15",
		"重庆\tzhong qing\t5",
		"王\twang\t100",
		"李\tli\t100",
		"陈\tchen\t100",
	}, "\n") + "\n"

	tbl, err := LoadReadingTable([]byte(tsv))
	if err != nil {
		t.Fatalf("LoadReadingTable: %v", err)
	}

	// Multi-reading exact Han hit returns highest-frequency reading first.
	prons, ok := tbl.Pronounce("重庆")
	if !ok || len(prons) != 2 {
		t.Fatalf("Pronounce(重庆) = %v, %v; want 2 readings", prons, ok)
	}
	if !slices.Equal(prons[0], []string{"chong", "qing"}) || !slices.Equal(prons[1], []string{"zhong", "qing"}) {
		t.Fatalf("unexpected 重庆 readings order: %v", prons)
	}

	// Multi-segment + derived single char + FallbackCharReadings + ASCII/mixed.
	cases := []struct {
		text string
		want []string
	}{
		{"Go语言", []string{"go", "yu", "yan"}},
		{"AI-驱动", []string{"ai", "qu", "dong"}},
		{"Qwen3-ASR", []string{"qwen", "asr"}},
		{"Agent Loop", []string{"agent", "loop"}},
		{"王喆", []string{"wang", "zhe"}},
		{"李淼", []string{"li", "miao"}},
		{"陈睿", []string{"chen", "rui"}},
		{"程堃", []string{"cheng", "kun"}},
		{"編程", nil}, // '編' not in table/fallback
		{"12345", nil},
		{"   ", nil},
		{"bad!word", nil},
	}
	for _, tc := range cases {
		got, ok := tbl.Pronounce(tc.text)
		if tc.want == nil {
			if ok || len(got) != 0 {
				t.Fatalf("Pronounce(%q) = %v, %v; want failure", tc.text, got, ok)
			}
			continue
		}
		if !ok || len(got) == 0 || !slices.Equal(got[0], tc.want) {
			t.Fatalf("Pronounce(%q) = %v, %v; want %v", tc.text, got, ok, tc.want)
		}
	}

	// Nil ReadingTable still resolves ASCII and FallbackCharReadings.
	var nilTbl *ReadingTable
	if got, ok := nilTbl.Pronounce("喆淼睿"); !ok || !slices.Equal(got[0], []string{"zhe", "miao", "rui"}) {
		t.Fatalf("nil Pronounce(喆淼睿) = %v, %v", got, ok)
	}
	if got, ok := nilTbl.Pronounce("Qwen3-ASR"); !ok || !slices.Equal(got[0], []string{"qwen", "asr"}) {
		t.Fatalf("nil Pronounce(Qwen3-ASR) = %v, %v", got, ok)
	}
}

func TestLoadReadingTableValidation(t *testing.T) {
	invalid := []string{
		"",
		"badline",
		"你好\tni\t10",       // syllable count mismatch
		"你好\tni hao\t0",   // freq < 1
		"你好\tni hao\t-1",  // negative freq
		"你好\tni1 hao\t10", // invalid letters
	}
	for _, raw := range invalid {
		if _, err := LoadReadingTable([]byte(raw)); err == nil {
			t.Fatalf("expected error for invalid table %q", raw)
		}
	}
}

func TestUnitsAndValidReading(t *testing.T) {
	if got := Units("AI-驱动 2026"); !slices.Equal(got, []string{"AI", "驱", "动"}) {
		t.Fatalf("Units = %v", got)
	}
	if !HasHan(Units("AI-驱动")) {
		t.Fatalf("expected HasHan true")
	}
	if HasHan(Units("Qwen3-ASR")) {
		t.Fatalf("expected HasHan false")
	}
	if !ValidReading("Go语言", []string{"go", "yu", "yan"}) {
		t.Fatalf("expected ValidReading true")
	}
	if ValidReading("Go语言", []string{"rust", "yu", "yan"}) {
		t.Fatalf("expected ValidReading false for mismatched ASCII")
	}
}

func TestCompileDomainPackDeterminismEdgesAndBudget(t *testing.T) {
	inputsA := []WordInput{
		{Text: "人工", Syllables: []string{"ren", "gong"}, Freq: 2000},
		{Text: "智能", Syllables: []string{"zhi", "neng"}, Freq: 2500},
		{Text: "人工智能", Syllables: []string{"ren", "gong", "zhi", "neng"}, Freq: 5000},
		{Text: "人工智能", Syllables: []string{"ren", "gong", "zhi", "neng"}, Freq: 3000}, // lower-freq dup
		{Text: "重庆", Syllables: []string{"chong", "qing"}, Freq: 1000},
		{Text: "重庆", Syllables: []string{"zhong", "qing"}, Freq: 1200}, // alternate reading
		{Text: "Qwen3-ASR", Syllables: []string{"qwen", "asr"}, Freq: 8000},
	}
	// Reverse input order to verify deterministic output.
	inputsB := slices.Clone(inputsA)
	slices.Reverse(inputsB)

	packA, statsA, err := CompileDomainPack(inputsA)
	if err != nil {
		t.Fatalf("CompileDomainPack A: %v", err)
	}
	packB, statsB, err := CompileDomainPack(inputsB)
	if err != nil {
		t.Fatalf("CompileDomainPack B: %v", err)
	}
	if !bytes.Equal(packA, packB) || statsA != statsB {
		t.Fatalf("non-deterministic compile: statsA=%+v statsB=%+v", statsA, statsB)
	}
	if statsA.Words != 5 || statsA.Truncated != 0 || statsA.Bytes != len(packA) || !Hex(statsA.SHA256, 32) {
		t.Fatalf("unexpected stats: %+v", statsA)
	}

	p, err := Parse(packA)
	if err != nil {
		t.Fatalf("Parse compiled pack: %v", err)
	}
	if p.Personal {
		t.Fatalf("domain pack must have Personal=false")
	}

	// Verify compound-split internal edge 人工 -> 智能 was emitted.
	foundEdge := false
	for _, w := range p.Words {
		if w.Text == "人工" {
			for _, e := range w.Edges {
				if e.Target == "智能" && e.Weight == 1024 {
					foundEdge = true
				}
			}
		}
		if w.Text == "人工智能" && w.Freq != 5000 {
			t.Fatalf("expected max freq 5000 for 人工智能, got %d", w.Freq)
		}
		if w.Text == "重庆" && len(w.Readings) != 2 {
			t.Fatalf("expected 2 merged readings for 重庆, got %+v", w.Readings)
		}
	}
	if !foundEdge {
		t.Fatalf("expected compound-split edge 人工 -> 智能")
	}

	// Verify pure-ASCII Qwen3-ASR does not hijack 2-letter short key "qa".
	d := Decoder{Domains: []*Pack{p}}
	if got := d.Lookup("qwenasr", ""); len(got) == 0 || got[0].Text != "Qwen3-ASR" {
		t.Fatalf("expected Qwen3-ASR on qwenasr, got %+v", got)
	}
	if got := d.Lookup("qa", ""); len(got) != 0 {
		t.Fatalf("expected no short-key hijack for qa, got %+v", got)
	}

	// Verify strict byte budget truncation keeps highest-frequency words first.
	var many []WordInput
	for i := range 200 {
		many = append(many, WordInput{
			Text:      fmt.Sprintf("词条%04d", i),
			Syllables: []string{"ci", "tiao"},
			Freq:      10000 - i,
		})
	}
	budget := 2048
	smallPack, smallStats, err := CompileDomainPackWithLimit(many, budget)
	if err != nil {
		t.Fatalf("CompileDomainPackWithLimit: %v", err)
	}
	if len(smallPack) > budget || smallStats.Truncated == 0 || smallStats.Words+smallStats.Truncated != 200 {
		t.Fatalf("unexpected truncated stats: len=%d stats=%+v", len(smallPack), smallStats)
	}
	parsedSmall, err := Parse(smallPack)
	if err != nil {
		t.Fatalf("Parse truncated pack: %v", err)
	}
	if parsedSmall.find("词条0000") < 0 {
		t.Fatalf("highest-frequency word must survive truncation")
	}
	if parsedSmall.find("词条0199") >= 0 {
		t.Fatalf("lowest-frequency word should have been pruned")
	}
}
