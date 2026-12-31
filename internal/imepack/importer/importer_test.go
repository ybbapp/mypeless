package importer

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf16"

	"github.com/ybbapp/mypeless/internal/imepack"
)

func testReadings(t *testing.T) *imepack.ReadingTable {
	t.Helper()
	tsv := strings.Join([]string{
		"王\twang\t1000",
		"李\tli\t1000",
		"陈\tchen\t1000",
		"张\tzhang\t1000",
		"伟\twei\t1000",
		"驱动\tqu dong\t500",
		"语言\tyu yan\t500",
		"医学\tyi xue\t500",
		"术语\tshu yu\t500",
		"测试\tce shi\t500",
		"你好\tni hao\t500",
		"词库\tci ku\t500",
	}, "\n") + "\n"
	tbl, err := imepack.LoadReadingTable([]byte(tsv))
	if err != nil {
		t.Fatalf("LoadReadingTable: %v", err)
	}
	return tbl
}

func encodeUTF16LE(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(out[2*i:], v)
	}
	return out
}

func encodeUTF16BE(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, len(u)*2)
	for i, v := range u {
		binary.BigEndian.PutUint16(out[2*i:], v)
	}
	return out
}

type scelGroup struct {
	pyIndices []uint16
	words     []scelWord
}

type scelWord struct {
	text   string
	freq   uint16
	extLen int // dynamic extLen (can be 0, 2, 4, 12, 20, etc.)
}

func buildSyntheticSCEL(t *testing.T, v2 bool, name string, pyEntries []struct {
	idx uint16
	py  string
}, groups []scelGroup) []byte {
	t.Helper()
	buf := make([]byte, scelWordStart)
	copy(buf[0:4], scelMagicHeader)
	if v2 {
		copy(buf[4:8], scelVersion2)
	} else {
		copy(buf[4:8], scelVersion1)
	}
	copy(buf[8:12], scelHeaderTail)
	copy(buf[scelMetaNameStart:scelMetaNameEnd], encodeUTF16LE(name))

	copy(buf[scelPyTableStart:scelPyDataStart], scelPyMagic)
	pos := scelPyDataStart
	for _, pe := range pyEntries {
		b := encodeUTF16LE(pe.py)
		binary.LittleEndian.PutUint16(buf[pos:], pe.idx)
		binary.LittleEndian.PutUint16(buf[pos+2:], uint16(len(b)))
		copy(buf[pos+4:], b)
		pos += 4 + len(b)
	}

	var tail bytes.Buffer
	writeU16 := func(v uint16) {
		var tmp [2]byte
		binary.LittleEndian.PutUint16(tmp[:], v)
		tail.Write(tmp[:])
	}
	for _, g := range groups {
		writeU16(uint16(len(g.words)))
		writeU16(uint16(len(g.pyIndices) * 2))
		for _, idx := range g.pyIndices {
			writeU16(idx)
		}
		for _, w := range g.words {
			wb := encodeUTF16LE(w.text)
			writeU16(uint16(len(wb)))
			tail.Write(wb)
			writeU16(uint16(w.extLen))
			ext := make([]byte, w.extLen)
			if w.extLen >= 2 {
				binary.LittleEndian.PutUint16(ext[0:2], w.freq)
			}
			tail.Write(ext)
		}
	}
	return append(buf, tail.Bytes()...)
}

func TestSCELParserV1V2AndDynamicExtLen(t *testing.T) {
	pyEntries := []struct {
		idx uint16
		py  string
	}{
		{0, "yi"},
		{1, "xue"},
		{2, "lv"},
		{3, "sè"},
		{4, "nü"},
	}

	for _, tc := range []struct {
		label string
		v2    bool
	}{
		{"v1", false},
		{"v2", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			raw := buildSyntheticSCEL(t, tc.v2, "医学词库", pyEntries, []scelGroup{
				{
					pyIndices: []uint16{0, 1},
					words: []scelWord{
						{text: "医学", freq: 3200, extLen: 12},
						{text: "艺学", freq: 0, extLen: 0},  // non-12 extLen=0 -> default freq 1000
						{text: "易学", freq: 450, extLen: 4}, // non-12 extLen=4
					},
				},
				{
					pyIndices: []uint16{4, 3}, // nü + sè -> nv + se
					words: []scelWord{
						{text: "女色", freq: 900, extLen: 20}, // non-12 extLen=20
					},
				},
				{
					pyIndices: []uint16{999}, // unknown pinyin idx -> skipped cleanly
					words: []scelWord{
						{text: "无效", freq: 10, extLen: 6},
					},
				},
			})

			res, err := ImportBytes("fallback.scel", FormatAuto, raw, nil)
			if err != nil {
				t.Fatalf("ImportBytes(%s): %v", tc.label, err)
			}
			if res.Format != FormatSCEL || res.Name != "医学词库" {
				t.Fatalf("unexpected metadata: format=%q name=%q", res.Format, res.Name)
			}
			if res.Words != 4 || res.Skipped != 1 || res.Truncated != 0 {
				t.Fatalf("unexpected counts: %+v", res)
			}
			p, err := imepack.Parse(res.Pack)
			if err != nil {
				t.Fatalf("Parse MPY1: %v", err)
			}
			d := imepack.Decoder{Domains: []*imepack.Pack{p}}
			if got := d.Lookup("yixue", ""); len(got) < 3 || got[0].Text != "医学" {
				t.Fatalf("unexpected yixue lookup: %+v", got)
			}
			if got := d.Lookup("nvse", ""); len(got) == 0 || got[0].Text != "女色" {
				t.Fatalf("expected ü->v normalization for 女色, got %+v", got)
			}
		})
	}
}

func TestSCELBoundsAndMalformedInputs(t *testing.T) {
	valid := buildSyntheticSCEL(t, false, "测试", []struct {
		idx uint16
		py  string
	}{{0, "ce"}, {1, "shi"}}, []scelGroup{{
		pyIndices: []uint16{0, 1},
		words:     []scelWord{{text: "测试", freq: 500, extLen: 12}},
	}})

	// 1. Truncated at various offsets (including mid-extLen and mid-word).
	for _, cut := range []int{10, 0x1540, 0x2627, len(valid) - 1, len(valid) - 5, len(valid) - 14} {
		if _, err := ImportBytes("bad.scel", FormatSCEL, valid[:cut], nil); err == nil {
			t.Fatalf("expected error for truncated scel cut=%d", cut)
		}
	}

	// 2. Bad header magic.
	badMagic := bytes.Clone(valid)
	badMagic[0] = 0xFF
	if _, err := ImportBytes("bad.scel", FormatSCEL, badMagic, nil); err == nil {
		t.Fatalf("expected error for bad header magic")
	}

	// 3. Bad pinyin table magic.
	badPyMagic := bytes.Clone(valid)
	badPyMagic[scelPyTableStart] = 0x00
	if _, err := ImportBytes("bad.scel", FormatSCEL, badPyMagic, nil); err == nil {
		t.Fatalf("expected error for bad pinyin magic")
	}

	// 4. Out-of-bounds extLen exceeding EOF.
	badExt := bytes.Clone(valid)
	// extLen is 14 bytes before EOF in our single-word fixture (2 bytes extLen + 12 bytes ext).
	binary.LittleEndian.PutUint16(badExt[len(badExt)-14:], 999)
	if _, err := ImportBytes("bad.scel", FormatSCEL, badExt, nil); err == nil {
		t.Fatalf("expected error for out-of-bounds extLen")
	}

	// 5. Out-of-bounds pinyin entry byteLen.
	badPyLen := bytes.Clone(valid)
	binary.LittleEndian.PutUint16(badPyLen[scelPyDataStart+2:], 0x4000)
	if _, err := ImportBytes("bad.scel", FormatSCEL, badPyLen, nil); err == nil {
		t.Fatalf("expected error for out-of-bounds pinyin byteLen")
	}
}

func TestRimeDictYAMLParser(t *testing.T) {
	tbl := testReadings(t)
	content := "\xEF\xBB\xBF" + strings.Join([]string{
		"# Rime dictionary",
		"---",
		"name: \"万象测试词库\"",
		"version: \"1.0\"",
		"sort: by_weight",
		"...",
		"# comment line",
		"你好\tni;xx hao;nv\t8000",
		"绿色\tlǜ sè\t5%",
		"医学\tyi1 xue2\t100%",
		"词库",           // bare word resolved via ReadingTable
		"王喆\t12000",    // bare word + explicit weight resolved via ReadingTable + FallbackCharReadings
		"未知字𠀀",        // unpronounceable -> skipped
		"非法拼音\t!!!\t1", // invalid pinyin -> skipped
	}, "\n") + "\n"

	res, err := ImportBytes("sample.dict.yaml", FormatAuto, []byte(content), tbl)
	if err != nil {
		t.Fatalf("ImportBytes rime: %v", err)
	}
	if res.Format != FormatRime || res.Name != "万象测试词库" {
		t.Fatalf("unexpected format/name: %+v", res)
	}
	if res.Words != 5 || res.Skipped != 2 {
		t.Fatalf("expected Words=5 Skipped=2, got %+v", res)
	}

	p, err := imepack.Parse(res.Pack)
	if err != nil {
		t.Fatalf("Parse rime MPY1: %v", err)
	}
	d := imepack.Decoder{Domains: []*imepack.Pack{p}}
	for _, tc := range [][2]string{
		{"nihao", "你好"},
		{"lvse", "绿色"},
		{"yixue", "医学"},
		{"ciku", "词库"},
		{"wangzhe", "王喆"},
	} {
		got := d.Lookup(tc[0], "")
		if len(got) == 0 || got[0].Text != tc[1] {
			t.Fatalf("lookup %q: want %q, got %+v", tc[0], tc[1], got)
		}
	}

	// Verify percentage scaling: 5% -> 500, 100% -> 10000.
	freqs := map[string]int{}
	for _, w := range p.Words {
		freqs[w.Text] = w.Freq
	}
	if freqs["绿色"] != 500 || freqs["医学"] != 10000 || freqs["王喆"] != 12000 {
		t.Fatalf("unexpected rime freqs: %+v", freqs)
	}

	// Invalid UTF-8 rejected.
	if _, err := ImportBytes("bad.dict.yaml", FormatRime, []byte{0xff, 0xfe, 0xfd}, tbl); err == nil {
		t.Fatalf("expected error for invalid UTF-8 in rime")
	}
}

func TestTextParserRareNamesMixedAndUTF16(t *testing.T) {
	tbl := testReadings(t)
	lines := strings.Join([]string{
		"# Colleague & domain terms",
		"// comment line",
		"王喆",
		"李淼",
		"陈睿",
		"Qwen3-ASR",
		"AI-驱动",
		"Apple TV",
		"张伟\tzhang wei\t9000",
		"医学术语,yi xue shu yu,7500",
		"测试词库 ce shi ci ku 6000",
		"不能发音𠀀",
	}, "\r\n") + "\r\n"

	// Test UTF-8, UTF-16LE BOM, and UTF-16BE BOM all produce byte-identical MPY1 packs.
	utf16LE := append([]byte{0xFF, 0xFE}, encodeUTF16LE(lines)...)
	utf16BE := append([]byte{0xFE, 0xFF}, encodeUTF16BE(lines)...)

	var baseline []byte
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"utf8", []byte(lines)},
		{"utf16le", utf16LE},
		{"utf16be", utf16BE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ImportBytes("names.txt", FormatAuto, tc.data, tbl)
			if err != nil {
				t.Fatalf("ImportBytes(%s): %v", tc.name, err)
			}
			if res.Format != FormatText || res.Name != "names" {
				t.Fatalf("unexpected format/name: %+v", res)
			}
			if res.Words != 9 || res.Skipped != 1 {
				t.Fatalf("expected Words=9 Skipped=1, got %+v", res)
			}
			if baseline == nil {
				baseline = res.Pack
			} else if !bytes.Equal(baseline, res.Pack) {
				t.Fatalf("%s produced different MPY1 bytes than UTF-8", tc.name)
			}

			p, err := imepack.Parse(res.Pack)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			d := imepack.Decoder{Domains: []*imepack.Pack{p}}
			for _, check := range [][2]string{
				{"wangzhe", "王喆"},
				{"limiao", "李淼"},
				{"chenrui", "陈睿"},
				{"qwenasr", "Qwen3-ASR"},
				{"aiqudong", "AI-驱动"},
				{"aqd", "AI-驱动"},
				{"appletv", "Apple TV"},
				{"zhangwei", "张伟"},
				{"yixueshuyu", "医学术语"},
				{"ceshiciku", "测试词库"},
			} {
				got := d.Lookup(check[0], "")
				if len(got) == 0 || got[0].Text != check[1] {
					t.Fatalf("lookup %q: want %q, got %+v", check[0], check[1], got)
				}
			}
			// Pure-ASCII entries must not hijack 2-letter short keys.
			if got := d.Lookup("qa", ""); len(got) != 0 {
				t.Fatalf("Qwen3-ASR hijacked short key qa: %+v", got)
			}
			if got := d.Lookup("at", ""); len(got) != 0 {
				t.Fatalf("Apple TV hijacked short key at: %+v", got)
			}
		})
	}
}

func TestHardLimitsAnd8MiBTruncation(t *testing.T) {
	// 1. > 32 MiB input rejected immediately.
	oversized := make([]byte, MaxInputBytes+1)
	if _, err := ImportBytes("huge.txt", FormatText, oversized, nil); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge, got %v", err)
	}

	// 2. > 250,000 raw entries rejected immediately.
	var tooMany strings.Builder
	tooMany.Grow(260_000 * 10)
	for i := range MaxRawEntries + 1 {
		fmt.Fprintf(&tooMany, "a%d\ta\n", i)
	}
	if _, err := ImportBytes("many.txt", FormatText, []byte(tooMany.String()), nil); !errors.Is(err, ErrTooManyEntries) {
		t.Fatalf("expected ErrTooManyEntries, got %v", err)
	}

	// 3. Real 8 MiB MPY1 truncation test (< 250k entries, > 8 MiB uncompressed MPY1).
	// Each entry with 40-char ASCII word + 40-char reading costs ~176 bytes in MPY1,
	// so 55,000 entries ≈ 9.7 MiB -> auto-pruned cleanly to <= 8 MiB!
	const totalEntries = 55_000
	var big strings.Builder
	big.Grow(totalEntries * 92)
	prefix := strings.Repeat("a", 34)
	for i := range totalEntries {
		// Unique 40-byte word and 40-byte pinyin, strictly descending frequency.
		fmt.Fprintf(&big, "%s%06d\t%s\t%d\n", prefix, i, prefix, totalEntries-i+100)
	}
	res, err := ImportBytes("big-domain.txt", FormatText, []byte(big.String()), nil)
	if err != nil {
		t.Fatalf("ImportBytes 8MiB truncation: %v", err)
	}
	if res.PackBytes > MaxPackBytes || len(res.Pack) > MaxPackBytes {
		t.Fatalf("compiled pack exceeded 8 MiB: %d", res.PackBytes)
	}
	if res.Truncated <= 0 || res.Words+res.Truncated != totalEntries {
		t.Fatalf("expected truncation, got words=%d truncated=%d", res.Words, res.Truncated)
	}
	p, err := imepack.Parse(res.Pack)
	if err != nil {
		t.Fatalf("Parse 8MiB truncated pack: %v", err)
	}
	if len(p.Words) != res.Words {
		t.Fatalf("parsed word count mismatch: %d vs %d", len(p.Words), res.Words)
	}
	// Verify highest-frequency entry survived and lowest-frequency entry was pruned.
	d := imepack.Decoder{Domains: []*imepack.Pack{p}}
	if got := d.Lookup(prefix, ""); len(got) == 0 || got[0].Text != fmt.Sprintf("%s%06d", prefix, 0) {
		t.Fatalf("expected highest-freq entry first, got %+v", got[:min(3, len(got))])
	}
}

func TestUserDomainStoreCRUDLimitsPersistenceAndSecurity(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "domains")
	tbl := testReadings(t)
	store, err := NewUserDomainStore(dir, tbl)
	if err != nil {
		t.Fatalf("NewUserDomainStore: %v", err)
	}

	// Empty manifest state.
	if store.Revision() != "empty" {
		t.Fatalf("expected empty revision, got %q", store.Revision())
	}
	m0, raw0 := store.Manifest()
	if m0.Schema != 1 || m0.Revision != "empty" || len(m0.Packs) != 0 || !json.Valid(raw0) {
		t.Fatalf("unexpected empty manifest: %+v raw=%s", m0, raw0)
	}

	// Register OnChange callback that also queries Manifest/List (must not deadlock).
	var changes atomic.Int32
	store.SetOnChange(func() {
		changes.Add(1)
		_ = store.List()
		_, _ = store.Manifest()
	})

	// Import pack #1 from disk file.
	srcFile := filepath.Join(t.TempDir(), "Medical Terms.txt")
	if err := os.WriteFile(srcFile, []byte("王喆\n医学术语\tyi xue shu yu\t8000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r1, err := store.Import(srcFile)
	if err != nil {
		t.Fatalf("Import #1: %v", err)
	}
	if r1.ID != "user-medical-terms" || !ValidUserDomainID(r1.ID) {
		t.Fatalf("unexpected id #1: %q", r1.ID)
	}
	if changes.Load() != 1 {
		t.Fatalf("expected 1 onChange call, got %d", changes.Load())
	}

	// Verify PackFile and deterministic revision "u-<12hex>".
	rev1 := store.Revision()
	if !strings.HasPrefix(rev1, "u-") || len(rev1) != 14 || !imepack.Hex(rev1[2:], 6) {
		t.Fatalf("invalid revision format: %q", rev1)
	}
	packPath, mEntry, ok := store.PackFile(r1.ID)
	if !ok || mEntry.ID != r1.ID || mEntry.SHA256 != r1.SHA256 || mEntry.Path != "/api/compute/ime/domains/"+r1.ID+".pack" {
		t.Fatalf("PackFile failed: ok=%v path=%q entry=%+v", ok, packPath, mEntry)
	}
	if packs := store.LoadPacks(); len(packs) != 1 {
		t.Fatalf("LoadPacks = %d, want 1", len(packs))
	}

	// Import packs #2 (duplicate name -> slug suffix -2), #3 (pure CJK name), #4.
	r2, err := store.ImportBytes("Medical Terms.txt", FormatText, []byte("李淼\n"))
	if err != nil {
		t.Fatalf("Import #2: %v", err)
	}
	if r2.ID != "user-medical-terms-2" {
		t.Fatalf("expected slug dedup user-medical-terms-2, got %q", r2.ID)
	}
	r3, err := store.ImportBytes("法律词库.txt", FormatText, []byte("陈睿\n"))
	if err != nil {
		t.Fatalf("Import #3: %v", err)
	}
	if !ValidUserDomainID(r3.ID) {
		t.Fatalf("pure CJK name produced invalid id: %q", r3.ID)
	}
	r4, err := store.ImportBytes("ai-terms.txt", FormatText, []byte("Qwen3-ASR\n"))
	if err != nil {
		t.Fatalf("Import #4: %v", err)
	}
	if len(store.List()) != 4 {
		t.Fatalf("expected 4 packs, got %d", len(store.List()))
	}

	// 5th pack must fail with ErrMaxPacksReached.
	if _, err := store.ImportBytes("fifth.txt", FormatText, []byte("王喆\n")); !errors.Is(err, ErrMaxPacksReached) {
		t.Fatalf("expected ErrMaxPacksReached on 5th pack, got %v", err)
	}

	// Restart persistence check: reopening from disk preserves all 4 packs & exact revision.
	rev4 := store.Revision()
	reopened, err := NewUserDomainStore(dir, tbl)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	if reopened.Revision() != rev4 || len(reopened.List()) != 4 {
		t.Fatalf("reopen mismatch: rev=%q (want %q), len=%d", reopened.Revision(), rev4, len(reopened.List()))
	}

	// Path traversal & invalid ID rejection on PackFile and Delete.
	badIDs := []string{
		"",
		"base-zh",
		"user-",
		"user-UpperCase",
		"user-../etc/passwd",
		"../user-medical-terms",
		"user-a/b",
		"user-a\\b",
		"user-a\x00b",
		"user-" + strings.Repeat("a", 49),
	}
	for _, bad := range badIDs {
		if ValidUserDomainID(bad) {
			t.Fatalf("ValidUserDomainID(%q) should be false", bad)
		}
		if _, _, ok := store.PackFile(bad); ok {
			t.Fatalf("PackFile(%q) must reject invalid id", bad)
		}
		if err := store.Delete(bad); !errors.Is(err, ErrInvalidPackID) {
			t.Fatalf("Delete(%q) = %v, want ErrInvalidPackID", bad, err)
		}
	}

	// Symlink replacement on disk must be rejected by PackFile.
	target := filepath.Join(t.TempDir(), "fake.pack")
	if err := os.WriteFile(target, r4.Pack, 0o600); err != nil {
		t.Fatal(err)
	}
	r4Path := filepath.Join(dir, r4.ID+".pack")
	if err := os.Remove(r4Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, r4Path); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := store.PackFile(r4.ID); ok {
		t.Fatalf("PackFile must reject symlinked pack file")
	}

	// Delete frees slot and triggers OnChange; subsequent 4th import succeeds.
	beforeDel := changes.Load()
	if err := store.Delete(r4.ID); err != nil {
		t.Fatalf("Delete(%s): %v", r4.ID, err)
	}
	if changes.Load() != beforeDel+1 {
		t.Fatalf("expected onChange on Delete")
	}
	if err := store.Delete(r4.ID); !errors.Is(err, ErrPackNotFound) {
		t.Fatalf("expected ErrPackNotFound on second delete, got %v", err)
	}
	if _, err := store.ImportBytes("replacement.txt", FormatText, []byte("AI-驱动\n")); err != nil {
		t.Fatalf("Import after Delete failed: %v", err)
	}

	// Delete all remaining packs -> revision returns to "empty".
	for _, entry := range store.List() {
		if err := store.Delete(entry.ID); err != nil {
			t.Fatalf("Delete(%s): %v", entry.ID, err)
		}
	}
	if store.Revision() != "empty" || len(store.List()) != 0 {
		t.Fatalf("expected empty store after deleting all packs, got rev=%q len=%d", store.Revision(), len(store.List()))
	}
}
