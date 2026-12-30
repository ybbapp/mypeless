package personal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestWhitelistAndRestart(t *testing.T) {
	dir := t.TempDir()
	put := func(name, value string) string {
		path := filepath.Join(dir, name)
		if e := os.WriteFile(path, []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
		return path
	}
	var s stt.VocabularySnapshot
	if e := json.Unmarshal([]byte(`{"Version":2,"Terms":{"a":{"Text":"Go语言","Pinned":true,"Count":5,"FlagContext":"historySentinel","Aliases":["aliasSentinel"],"DeviceID":"deviceSentinel"},"b":{"Text":"重庆"},"c":{"Text":"BlockedSentinel","Blocked":true},"d":{"Text":"FlagSentinel","Flagged":true},"e":{"Text":"RejectedSentinel","RejectedBy":"ai"},"f":{"Text":"CorrectionSentinel"},"g":{"Text":"未知"},"h":{"Text":"Privacy!Sentinel"}},"Corrections":{"x":{"From":"correctionsentinel","To":"TargetSentinel"}}}`), &s); e != nil {
		t.Fatal(e)
	}
	c := &Compiler{Dir: dir, Table: put("readings.tsv", "语\tyu\t2\n语言\tyu yan\t8\n语言\tyu an\t1\n重庆\tzhong qing\t1\n"), Export: func() stt.VocabularySnapshot { return s }}
	put("ime-readings.json", `{"重庆":["chong","qing"]}`)
	source, data, report, e := c.Snapshot()
	if e != nil || !imepack.Hex(source, 16) || strings.Join(report.Missing, "") != "未知" || bytes.Contains(bytes.ToLower(data), []byte("sentinel")) {
		t.Fatal(e, report)
	}
	p, e := imepack.Parse(data)
	if e != nil || p.Revision != 1 || len(p.Words) != 2 {
		t.Fatal(e, p)
	}
	d := imepack.Decoder{Personal: p}
	if !d.Lookup("gyy", "")[0].Pinned || d.Lookup("chongqing", "")[0].Text != "重庆" {
		t.Fatal("readings")
	}
	restarted := &Compiler{Dir: dir, Table: c.Table, Export: c.Export}
	id, b, _, e := restarted.Snapshot()
	if e != nil || id != source || !bytes.Equal(data, b) {
		t.Fatal("restart", e)
	}
	clear(s.Terms)
	id, b, _, e = c.Snapshot()
	if e != nil || len(b) != 96 || id != source {
		t.Fatal("empty", e)
	}
	p, e = imepack.Parse(b)
	if e != nil || p.Revision != 2 {
		t.Fatal(e, p)
	}
	if err := os.Remove(filepath.Join(dir, "personal-ime.json")); err != nil {
		t.Fatal(err)
	}
	id, _, _, e = c.Snapshot()
	if e != nil || id == source {
		t.Fatal("lost counter")
	}
	put("ime-readings.json", `{"重庆":["bad"]}`)
	if _, _, _, e = c.Snapshot(); e == nil {
		t.Fatal("invalid override")
	}
}

func mustSnap(t *testing.T, terms map[string]map[string]any) stt.VocabularySnapshot {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"Version":     2,
		"Terms":       terms,
		"Corrections": map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	var s stt.VocabularySnapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEnglishPhrasesMixedAndFallback(t *testing.T) {
	dir := t.TempDir()
	tablePath := filepath.Join(dir, "readings.tsv")
	// "编" and "程" appear only inside the multi-char row "编程" (no standalone row),
	// "驱动" appears as a word, and "堃" relies on fallbackCharReadings.
	tsv := "编程\tbian cheng\t10\n驱动\tqu dong\t20\n"
	if err := os.WriteFile(tablePath, []byte(tsv), 0600); err != nil {
		t.Fatal(err)
	}
	s := mustSnap(t, map[string]map[string]any{
		"1": {"Text": "Agent Loop", "Count": 5},
		"2": {"Text": "Apple TV", "Count": 4},
		"3": {"Text": "Qwen3-ASR", "Count": 6},
		"4": {"Text": "AI-驱动", "Count": 3},
		"5": {"Text": "编排", "Count": 2},
		"6": {"Text": "程堃", "Count": 2},
		"7": {"Text": "12345", "Count": 1},
		"8": {"Text": "   ", "Count": 1},
	})
	c := &Compiler{Dir: dir, Table: tablePath, Export: func() stt.VocabularySnapshot { return s }}
	_, data, report, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	// "排" is missing everywhere, so "编排" lands in Missing; "程堃" succeeds via
	// derived char "程" + fallbackCharReadings "堃".
	if len(report.Missing) != 1 || report.Missing[0] != "编排" {
		t.Fatalf("unexpected Missing: %v", report.Missing)
	}
	p, err := imepack.Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(p.Words) != 5 {
		t.Fatalf("expected 5 words, got %d: %+v", len(p.Words), p.Words)
	}
	d := imepack.Decoder{Personal: p}
	for _, tc := range [][2]string{
		{"agentloop", "Agent Loop"},
		{"appletv", "Apple TV"},
		{"qwenasr", "Qwen3-ASR"},
		{"aiqudong", "AI-驱动"},
		{"aqd", "AI-驱动"},
		{"chengkun", "程堃"},
	} {
		got := d.Lookup(tc[0], "")
		if len(got) == 0 || got[0].Text != tc[1] {
			t.Fatalf("%s: want %q first, got %+v", tc[0], tc[1], got)
		}
	}
	// Pure-ASCII phrases must not hijack 2-letter short keys.
	if got := d.Lookup("at", ""); len(got) != 0 {
		t.Fatalf("Apple TV unexpectedly matched short key 'at': %+v", got)
	}
}

func TestCapacityAnd512KiBLimit(t *testing.T) {
	dir := t.TempDir()
	tablePath := filepath.Join(dir, "readings.tsv")
	if err := os.WriteFile(tablePath, []byte("测\tce\t10\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// 1) 1200 words (well past the old 500 cap) must all sync with Truncated == 0.
	terms := make(map[string]map[string]any, 1200)
	for i := range 1200 {
		terms[fmt.Sprintf("k%04d", i)] = map[string]any{"Text": fmt.Sprintf("Alpha%04d", i), "Count": 1200 - i}
	}
	s := mustSnap(t, terms)
	c := &Compiler{Dir: dir, Table: tablePath, Export: func() stt.VocabularySnapshot { return s }}
	_, data, report, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot 1200: %v", err)
	}
	if report.Truncated != 0 {
		t.Fatalf("expected Truncated=0 for 1200 words, got %d", report.Truncated)
	}
	p, err := imepack.Parse(data)
	if err != nil || len(p.Words) != 1200 {
		t.Fatalf("expected 1200 words parsed, got len=%d err=%v", len(p.Words), err)
	}

	// 2) 2050 words must truncate cleanly at 2000 and stay within 512 KiB (> 128 KiB old cap).
	terms2 := make(map[string]map[string]any, 2050)
	for i := range 2050 {
		terms2[fmt.Sprintf("m%04d", i)] = map[string]any{"Text": fmt.Sprintf("PersonalTermLongWord%04d", i), "Count": 2050 - i}
	}
	s = mustSnap(t, terms2)
	_, data2, report2, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot 2050: %v", err)
	}
	if len(data2) <= 128<<10 || len(data2) > imepack.MaxPersonal {
		t.Fatalf("expected pack size in (128KiB, 512KiB], got %d", len(data2))
	}
	if report2.Truncated != 50 {
		t.Fatalf("expected Truncated=50, got %d", report2.Truncated)
	}
	p2, err := imepack.Parse(data2)
	if err != nil || len(p2.Words) != 2000 {
		t.Fatalf("expected 2000 words parsed, got len=%d err=%v", len(p2.Words), err)
	}

	// 3) 1900 long 44-byte terms stay cleanly under 512 KiB while exceeding the old 128 KiB cap.
	terms3 := make(map[string]map[string]any, 1900)
	prefix := strings.Repeat("a", 40)
	for i := range 1900 {
		terms3[fmt.Sprintf("b%04d", i)] = map[string]any{"Text": fmt.Sprintf("%s%04d", prefix, i), "Count": 1900 - i}
	}
	s = mustSnap(t, terms3)
	_, data3, report3, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot 1900 long: %v", err)
	}
	if len(data3) <= 128<<10 || len(data3) > imepack.MaxPersonal {
		t.Fatalf("expected pack size in (128KiB, 512KiB], got %d", len(data3))
	}
	if report3.Truncated != 0 {
		t.Fatalf("expected Truncated=0 for 1900 44-byte terms, got %d", report3.Truncated)
	}
}
