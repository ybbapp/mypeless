package stt

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func legacyManagementMarkdown(pinned, learned, blocked int) string {
	var md strings.Builder
	md.WriteString("# 个人词库\n\n说明与注释。\n\n## 固定词表\n")
	for i := range pinned {
		fmt.Fprintf(&md, "- Pinned%03d\n", pinned-1-i)
	}
	md.WriteString("\n## 纠错映射\n")
	for i := range 203 {
		fmt.Fprintf(&md, "- 错词%03d %s Pinned000\n", i, correctionSeparators[i%len(correctionSeparators)])
	}
	md.WriteString("\n## 待排查\n\n## 屏蔽词\n")
	for i := range blocked {
		fmt.Fprintf(&md, "- Blocked%03d\n", i)
	}
	md.WriteString("\n## 自动学习\n")
	for i := range learned {
		fmt.Fprintf(&md, "- Learned%03d\n", i)
	}
	return md.String()
}

func managementVocabulary(t *testing.T, original string) (*Vocabulary, string) {
	t.Helper()
	dir := t.TempDir()
	md := filepath.Join(dir, "vocabulary.md")
	checkVocab(t, os.WriteFile(md, []byte(original), 0600))
	v := openTestVocabulary(t, filepath.Join(dir, "vocabulary.json"))
	checkVocab(t, v.BindMarkdown(md))
	return v, md
}

func TestVocabularyManagementDoesNotChangePromptSelection(t *testing.T) {
	v, _ := managementVocabulary(t, legacyManagementMarkdown(154, 151, 71))
	var counts [3]int
	for _, word := range v.ListWords() {
		switch {
		case word.Pinned:
			counts[0]++
		case strings.HasPrefix(word.Text, "Learned"):
			counts[1]++
		case word.Card == domain.VocabCardRed:
			counts[2]++
		}
	}
	if counts != [3]int{154, 151, 71} {
		t.Fatal(counts)
	}
	target := domain.ActiveAppContext{AppName: "TransientSDK"}
	var want []string
	for i := range maxWords {
		want = append(want, fmt.Sprintf("Pinned%03d", i))
	}
	baseline := v.PromptGlossary(560)
	for range 5 {
		if got := v.Hints(target); !slices.Equal(got, want) || len(v.Words()) != maxWords || v.PromptGlossary(560) != baseline {
			t.Fatal("prompt selection changed", got)
		}
	}
	checkVocab(t, v.UpdateWordMeta("Pinned001", []string{"Missed"}, "开发"))
	if got := v.PromptGlossary(560); got != baseline || !slices.Equal(v.Hints(target), want) {
		t.Fatal("metadata edit changed prompt selection")
	}
	checkVocab(t, v.FlagWord("Pinned153"))
	checkVocab(t, v.SetWord("NewPinned", true))
	if !slices.ContainsFunc(v.ListWords(), func(w domain.VocabularyWord) bool {
		return w.Text == "Pinned153" && w.Card == domain.VocabCardYellow && w.PrevGroup == "pinned"
	}) {
		t.Fatal("management list is missing a yellow card beyond the hint limit")
	}
}

func TestVocabularyManagementLegacyAndMetadataRoundTrip(t *testing.T) {
	original := legacyManagementMarkdown(154, 150, 71)
	v, md := managementVocabulary(t, original)
	if got := v.ExportSnapshot().Markdown(original); got != original || len(v.Corrections()) != 203 {
		t.Fatal("legacy round trip changed the file")
	}
	snap := v.ExportSnapshot()
	item := snap.Terms["pinned000"]
	item.Count, item.Last, item.DeviceID = 11, 91, "phone"
	item.UpdatedAt++
	snap.Terms["pinned000"] = item
	checkVocab(t, v.ImportAndMerge(snap))
	checkVocab(t, v.FlagWord("Pinned000"))
	checkVocab(t, v.RejectWord("Pinned000"))
	checkVocab(t, v.UpdateWordMeta("pinned000", []string{"AliasB", " AliasA ", "AliasA"}, `开发 "A" -->`))
	prior := v.ExportSnapshot()
	v = openTestVocabulary(t, v.path)
	checkVocab(t, v.BindMarkdown(md))
	got := v.ListBlocked()
	idx := slices.IndexFunc(got, func(w domain.VocabularyWord) bool { return w.Text == "Pinned000" })
	if idx < 0 {
		t.Fatal("missing red card")
	}
	word := got[idx]
	if word.Count != 11 || !word.LastUsed.Equal(time.Unix(0, 91)) || word.DeviceID != v.deviceID ||
		word.PrevGroup != "pinned" || word.RejectedBy != "user" || !word.Pinned || word.Category != `开发 "A" -->` ||
		!slices.Equal(word.Aliases, []string{"AliasA", "AliasB"}) || !reflect.DeepEqual(v.ExportSnapshot(), prior) {
		t.Fatal(word)
	}
	word.Aliases[0] = "modified"
	data, err := os.ReadFile(md)
	checkVocab(t, err)
	if parsed := ParseVocabularyMarkdown(string(data)); parsed.Categories["pinned000"] != word.Category || v.ExportSnapshot().Markdown(string(data)) != string(data) {
		t.Fatal("category round trip changed the file")
	}
	checkVocab(t, os.WriteFile(md, []byte(strings.Replace(string(data), categoryLine(word.Category), categoryLine("办公"), 1)), 0600))
	checkVocab(t, v.SyncFromMarkdown())
	stale := v.ExportSnapshot()
	if entry := stale.Terms["pinned000"]; entry.Category != "办公" || entry.Aliases[0] != "AliasA" {
		t.Fatal(entry)
	}
	checkVocab(t, v.UpdateWordMeta("Pinned000", nil, ""))
	checkVocab(t, v.ImportAndMerge(stale))
	if got := v.ExportSnapshot().Terms["pinned000"]; got.Category != "" || len(got.Aliases) != 0 {
		t.Fatal("stale sync restored cleared metadata", got)
	}
}

func TestVocabularyCorrectionManagementRoundTrip(t *testing.T) {
	original := legacyManagementMarkdown(154, 150, 71)
	v, md := managementVocabulary(t, original)
	before := v.ExportSnapshot()
	checkVocab(t, v.AddCorrection(" 新错词 ", "Pinned001"))
	checkVocab(t, v.AddCorrection("新错词", "Pinned001"))
	checkVocab(t, v.AddCorrection("新错词", "Pinned002"))
	if len(v.Corrections()) != 204 || v.ApplyCorrections("新错词") != "Pinned002" {
		t.Fatal("upsert did not produce a single active correction")
	}
	stale := v.ExportSnapshot()
	if v.UpdateCorrection("新错词", "错词000", "Pinned002") == nil {
		t.Fatal("rename overwrote another mapping")
	}
	checkVocab(t, v.UpdateCorrection("新错词", "另一个错词", "Pinned003"))
	checkVocab(t, v.RemoveCorrection("另一个错词"))
	checkVocab(t, v.RemoveCorrection("另一个错词"))
	checkVocab(t, v.ImportAndMerge(stale))
	if len(v.Corrections()) != 203 || v.ApplyCorrections("新错词 另一个错词") != "新错词 另一个错词" {
		t.Fatal("removed correction was restored")
	}
	v = openTestVocabulary(t, v.path)
	checkVocab(t, v.BindMarkdown(md))
	after := v.ExportSnapshot()
	for key, baseline := range before.Corrections {
		if after.Corrections[key] != baseline {
			t.Fatal("unrelated correction was modified", key)
		}
	}
	if data, err := os.ReadFile(md); err != nil || string(data) != original {
		t.Fatal("unrelated Markdown was modified", err)
	}
	old := after.Corrections["错词001"]
	updated := strings.Replace(original, "错词001 => Pinned000", "错词001 → Pinned003", 1)
	updated = strings.Replace(updated, "- 错词000 -> Pinned000\n", "", 1)
	checkVocab(t, os.WriteFile(md, []byte(updated), 0600))
	checkVocab(t, v.SyncFromMarkdown())
	checkVocab(t, v.ImportAndMerge(after))
	entry := v.ExportSnapshot().Corrections["错词001"]
	if len(v.Corrections()) != 202 || entry.To != "Pinned003" || entry.UpdatedAt <= old.UpdatedAt || v.ApplyCorrections("错词000") != "错词000" {
		t.Fatal("Markdown edit did not persist across sync", entry)
	}
	if got := v.ExportSnapshot().Markdown(updated); got != updated {
		t.Fatal("updated Markdown was not stable")
	}
}

func TestVocabularyCorrectionManagementPreservesUsage(t *testing.T) {
	v, _ := managementVocabulary(t, legacyManagementMarkdown(1, 0, 0))
	snap := v.ExportSnapshot()
	snap.Corrections["Recognised"] = CorrectionEntry{From: "Recognised", To: "Recognized", Count: 7, Last: 92, DeviceID: "phone"}
	checkVocab(t, v.ImportAndMerge(snap))
	get := func(from string) domain.VocabularyCorrection {
		t.Helper()
		rows := v.Corrections()
		i := slices.IndexFunc(rows, func(row domain.VocabularyCorrection) bool { return row.From == from })
		if i < 0 {
			t.Fatal("missing correction", from)
		}
		return rows[i]
	}
	if got := get("Recognised"); got.Source != "learned" || got.DeviceID != "phone" || got.Pinned || got.Blocked {
		t.Fatal(got)
	}
	checkVocab(t, v.UpdateCorrection("Recognised", "Recognised Again", "Recognized"))
	if got := get("Recognised Again"); got.Source != "manual" || got.DeviceID != v.deviceID || !got.Pinned || got.Blocked || got.Count != 7 || !got.LastUsed.Equal(time.Unix(0, 92)) {
		t.Fatal(got)
	}
	checkVocab(t, v.BlockCorrection("Recognised Again"))
	if got := get("Recognised Again"); !got.Blocked || got.Pinned {
		t.Fatal(got)
	}
}
