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
	if parsed := ParseVocabularyMarkdown(string(data)); parsed.Categories["pinned000"] != word.Category ||
		!slices.Equal(parsed.Tags["pinned000"], []string{word.Category}) ||
		!strings.Contains(string(data), tagsLine([]string{word.Category})) ||
		v.ExportSnapshot().Markdown(string(data)) != string(data) {
		t.Fatal("tags round trip changed the file")
	}
	// Replacing with legacy <!-- category: "..." --> comment remains fully compatible.
	checkVocab(t, os.WriteFile(md, []byte(strings.Replace(string(data), tagsLine([]string{word.Category}), categoryLine("办公"), 1)), 0600))
	checkVocab(t, v.SyncFromMarkdown())
	stale := v.ExportSnapshot()
	if entry := stale.Terms["pinned000"]; entry.Category != "办公" || !slices.Equal(entry.Tags, []string{"办公"}) || entry.Aliases[0] != "AliasA" {
		t.Fatal(entry)
	}
	checkVocab(t, v.UpdateWordMeta("Pinned000", nil, ""))
	checkVocab(t, v.ImportAndMerge(stale))
	if got := v.ExportSnapshot().Terms["pinned000"]; got.Category != "" || len(got.Tags) != 0 || len(got.Aliases) != 0 || !got.TagsLocked {
		t.Fatal("stale sync restored cleared metadata", got)
	}
}

func TestVocabularyMultiTagMarkdownAndLegacyCompat(t *testing.T) {
	// 1. Legacy file with <!-- category: "..." --> preserves untouched annotation verbatim.
	original := "# 个人词库\n\n## 固定词表\n<!-- category: \"开发\" -->\n- AlphaSDK\n<!-- tags: [\"开发\", \"Mypeless\"] -->\n- BetaLib\n- PlainWord\n\n## 纠错映射\n\n## 待排查\n\n## 屏蔽词\n\n## 自动学习\n"
	v, md := managementVocabulary(t, original)
	parsed := ParseVocabularyMarkdown(original)
	if !slices.Equal(parsed.Tags["alphasdk"], []string{"开发"}) || parsed.Categories["alphasdk"] != "开发" {
		t.Fatalf("legacy category parse failed: %+v", parsed)
	}
	if !slices.Equal(parsed.Tags["betalib"], []string{"开发", "Mypeless"}) || parsed.Categories["betalib"] != "开发" {
		t.Fatalf("multi-tag parse failed: %+v", parsed)
	}
	if len(parsed.Tags["plainword"]) != 0 || parsed.Categories["plainword"] != "" {
		t.Fatalf("plain word should remain untagged: %+v", parsed)
	}
	if got := v.ExportSnapshot().Markdown(original); got != original {
		t.Fatalf("round-trip modified markdown:\ngot:\n%s\nwant:\n%s", got, original)
	}

	// 2. Updating a legacy single-category term to multi-tag writes <!-- tags: [...] -->.
	checkVocab(t, v.UpdateWordTags("AlphaSDK", nil, []string{" 开发 ", "项目X", "开发"}))
	data, err := os.ReadFile(md)
	checkVocab(t, err)
	if !strings.Contains(string(data), `<!-- tags: ["开发", "项目X"] -->`) {
		t.Fatalf("expected multi-tag comment, got:\n%s", string(data))
	}
	if strings.Contains(string(data), "PlainWord\n<!--") || strings.Contains(string(data), "<!-- tags: []") {
		t.Fatalf("untagged word emitted unexpected comment:\n%s", string(data))
	}

	// 3. Clearing tags removes comment entirely and leaves PlainWord clean.
	checkVocab(t, v.UpdateWordTags("AlphaSDK", nil, nil))
	data, err = os.ReadFile(md)
	checkVocab(t, err)
	if strings.Contains(string(data), "项目X") || strings.Contains(string(data), "<!-- category:") {
		t.Fatalf("cleared tag comment persisted:\n%s", string(data))
	}

	// 4. Tagged term is protected from >500 eviction.
	v2, _ := managementVocabulary(t, "# 个人词库\n")
	checkVocab(t, v2.Learn("", "KeepTaggedWord"))
	checkVocab(t, v2.UpdateWordTags("KeepTaggedWord", nil, []string{"项目Y"}))
	snap := v2.ExportSnapshot()
	item := snap.Terms["keeptaggedword"]
	item.Count = 1
	item.Last = 1
	snap.Terms["keeptaggedword"] = item
	checkVocab(t, v2.ImportAndMerge(snap))
	var bulk strings.Builder
	for i := range 520 {
		fmt.Fprintf(&bulk, " BulkTerm%03d", i)
	}
	checkVocab(t, v2.Learn("", bulk.String()))
	if _, ok := v2.ExportSnapshot().Terms["keeptaggedword"]; !ok {
		t.Fatal("tagged term was evicted past 500-word cap")
	}
}

func TestVocabularyTagsLWWSync(t *testing.T) {
	a := openTestVocabulary(t, filepath.Join(t.TempDir(), "a.json"))
	b := openTestVocabulary(t, filepath.Join(t.TempDir(), "b.json"))
	checkVocab(t, a.SetWord("Herdr", true))
	checkVocab(t, a.UpdateWordTags("Herdr", nil, []string{"开发", "Mypeless"}))

	// Legacy peer with older Category timestamp must NOT clobber newer multi-tags.
	legacyOld := a.ExportSnapshot()
	entry := legacyOld.Terms["herdr"]
	entry.Tags = nil
	entry.TagsUpdatedAt = 0
	entry.TagsLocked = false
	entry.Category = "开发"
	entry.CategoryUpdatedAt = entry.CategoryUpdatedAt - 10
	legacyOld.Terms["herdr"] = entry
	checkVocab(t, b.ImportAndMerge(a.ExportSnapshot()))
	checkVocab(t, b.ImportAndMerge(legacyOld))
	if got := b.ExportSnapshot().Terms["herdr"]; !slices.Equal(got.Tags, []string{"开发", "Mypeless"}) || got.Category != "开发" {
		t.Fatalf("stale legacy peer clobbered multi-tags: %+v", got)
	}

	// Legacy peer with NEWER Category timestamp MUST win cleanly.
	legacyNew := b.ExportSnapshot()
	entry = legacyNew.Terms["herdr"]
	entry.Tags = nil
	entry.TagsUpdatedAt = 0
	entry.Category = "产品"
	entry.CategoryUpdatedAt = entry.CategoryUpdatedAt + 100
	legacyNew.Terms["herdr"] = entry
	checkVocab(t, a.ImportAndMerge(legacyNew))
	if got := a.ExportSnapshot().Terms["herdr"]; !slices.Equal(got.Tags, []string{"产品"}) || got.Category != "产品" {
		t.Fatalf("newer legacy category did not win LWW: %+v", got)
	}

	// Explicit clear propagates TagsLocked and beats older incoming tags.
	stale := a.ExportSnapshot()
	checkVocab(t, b.UpdateWordTags("Herdr", nil, nil))
	checkVocab(t, a.ImportAndMerge(b.ExportSnapshot()))
	checkVocab(t, a.ImportAndMerge(stale))
	if got := a.ExportSnapshot().Terms["herdr"]; len(got.Tags) != 0 || got.Category != "" || !got.TagsLocked {
		t.Fatalf("cleared+locked tags not preserved: %+v", got)
	}
}

func TestVocabularyAutoTagging(t *testing.T) {
	v, _ := managementVocabulary(t, "# 个人词库\n")
	cursor := domain.ActiveAppContext{AppName: "Cursor", BundleID: "com.todesktop.230313mzl4w4u92"}
	checkVocab(t, v.LearnWithContext("", "CF_HDROP AVAudioEngine sglang-omni Qwen3-ASR mygo.json PDF GitHub macOS iOS Alice 飞书 Mypeless 语音引擎 PRD OKR", cursor))

	snap := v.ExportSnapshot()
	// Simulate an unlocked untagged lowercase code term (e.g. from prior extraction)
	// receiving context-aware auto-tagging in Cursor.
	snap.Terms["purego"] = term{Text: "purego", Count: 2, Last: time.Now().UnixNano(), UpdatedAt: time.Now().UnixNano()}
	checkVocab(t, v.ImportAndMerge(snap))
	checkVocab(t, v.TagAutoLearned(map[string]domain.ActiveAppContext{"purego": cursor}))
	snap = v.ExportSnapshot()

	wantTags := map[string][]string{
		"cf_hdrop":      {"开发"},
		"avaudioengine": {"开发"},
		"sglang-omni":   {"开发"},
		"qwen3-asr":     {"开发"},
		"mygo.json":     {"开发"},
		"purego":        {"开发"},
		"prd":           {"产品"},
		"okr":           {"产品"},
	}
	for key, want := range wantTags {
		got, ok := snap.Terms[key]
		if !ok {
			t.Fatalf("missing auto-learned term %q", key)
		}
		if !slices.Equal(got.Tags, want) || got.Category != want[0] || got.TagsLocked {
			t.Fatalf("term %q: got tags=%v cat=%q locked=%v, want %v", key, got.Tags, got.Category, got.TagsLocked, want)
		}
	}
	for _, untagged := range []string{"pdf", "github", "macos", "ios", "alice", "飞书", "mypeless"} {
		if got, ok := snap.Terms[untagged]; ok && (len(got.Tags) > 0 || got.Category != "") {
			t.Fatalf("universal term %q should stay untagged, got %+v", untagged, got)
		}
	}

	// Same identifier without IDE context stays untagged (restrained).
	if got := inferAutoTags("purego", domain.ActiveAppContext{}); len(got) != 0 {
		t.Fatalf("expected neutral purego to stay untagged, got %v", got)
	}
	// Plain Chinese/English names stay untagged even in IDE.
	if got := inferAutoTags("Alice", cursor); len(got) != 0 {
		t.Fatalf("expected Alice to stay untagged even in IDE, got %v", got)
	}

	// Never overwrite user manual tag edits, including explicit clears.
	checkVocab(t, v.UpdateWordTags("purego", nil, []string{"核心"}))
	checkVocab(t, v.UpdateWordTags("AVAudioEngine", nil, nil))
	checkVocab(t, v.LearnWithContext("", "AVAudioEngine", cursor))
	checkVocab(t, v.TagAutoLearned(map[string]domain.ActiveAppContext{
		"purego":        cursor,
		"AVAudioEngine": cursor,
	}))
	snap = v.ExportSnapshot()
	if !slices.Equal(snap.Terms["purego"].Tags, []string{"核心"}) || !snap.Terms["purego"].TagsLocked {
		t.Fatalf("auto-tagging overwrote manual tag: %+v", snap.Terms["purego"])
	}
	if len(snap.Terms["avaudioengine"].Tags) != 0 || !snap.Terms["avaudioengine"].TagsLocked {
		t.Fatalf("auto-tagging overwrote explicit clear: %+v", snap.Terms["avaudioengine"])
	}
}

func TestVocabularyHintsSceneWeighting(t *testing.T) {
	v, _ := managementVocabulary(t, legacyManagementMarkdown(154, 0, 0))
	baseline := v.PromptGlossary(560)
	checkVocab(t, v.UpdateWordTags("Pinned135", nil, []string{"开发"}))
	checkVocab(t, v.UpdateWordTags("Pinned140", nil, []string{"开发", "Mypeless"}))
	checkVocab(t, v.UpdateWordTags("Pinned145", nil, []string{"沟通"}))

	// Prompt cache glossary MUST stay byte-identical after tag edits.
	if got := v.PromptGlossary(560); got != baseline {
		t.Fatalf("PromptGlossary changed after tag edit:\nbefore=%q\nafter =%q", baseline, got)
	}

	// In Cursor with Mypeless window title: Pinned140 (scene+title=3) then Pinned135 (scene=1),
	// followed by untagged Pinned000..Pinned097 in exact original order.
	cursorHints := v.Hints(domain.ActiveAppContext{AppName: "Cursor", WindowTitle: "Mypeless — main.go"})
	if len(cursorHints) != maxWords {
		t.Fatalf("len(cursorHints) = %d, want %d", len(cursorHints), maxWords)
	}
	if cursorHints[0] != "Pinned140" || cursorHints[1] != "Pinned135" || cursorHints[2] != "Pinned000" || cursorHints[99] != "Pinned097" {
		t.Fatalf("unexpected cursor hint ordering: head=%v tail=%v", cursorHints[:5], cursorHints[96:])
	}
	if slices.Contains(cursorHints, "Pinned145") {
		t.Fatal("chat-tagged word should not be promoted in IDE")
	}

	// In Slack: Pinned145 (沟通) jumps to front; dev words stay out.
	slackHints := v.Hints(domain.ActiveAppContext{AppName: "Slack"})
	if slackHints[0] != "Pinned145" || slackHints[1] != "Pinned000" || slices.Contains(slackHints, "Pinned135") || slices.Contains(slackHints, "Pinned140") {
		t.Fatalf("unexpected slack hint ordering: head=%v", slackHints[:5])
	}

	// Neutral unknown app with no window title keeps exact original order.
	neutralHints := v.Hints(domain.ActiveAppContext{AppName: "UnknownUtility"})
	if neutralHints[0] != "Pinned000" || neutralHints[99] != "Pinned099" {
		t.Fatalf("neutral app order changed: head=%v tail=%v", neutralHints[:3], neutralHints[97:])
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

func TestVocabularyLenientAndInlineTagsMarkdown(t *testing.T) {
	original := strings.Join([]string{
		"# 个人词库",
		"",
		"## 固定词表",
		"<!-- tags: [AI] -->",
		"- StandaloneUnquoted",
		"<!-- tags: [开发， 歧义] -->",
		"- StandaloneChineseComma",
		"<!--tags:[网络]-->",
		"- StandaloneTight",
		"<!-- tags: ['设计', \"产品\"] -->",
		"- StandaloneMixedQuotes",
		"<!-- category: 运维 -->",
		"- StandalonePlainCategory",
		"- InlineSingle <!-- tags: [AI] -->",
		"- InlineMulti <!-- tags: [开发, 歧义] -->",
		"- InlineChineseComma <!-- tags: [项目， 歧义] -->",
		"- InlineCategory <!-- category: 沟通 -->",
		"- InlineTight <!--tags:[工具]-->",
		"- InlineUnknownComment <!-- note: keep word only -->",
		"<!-- tags: [\"基础\"] -->",
		"- BothTags <!-- tags: [扩展, 基础] -->",
		"- Agent Loop",
		"- Agent Loop <!-- tags: [AI] -->",
		"- BlackHole",
		"- DirtyUnclosed <!-- unclosed",
		"",
		"## 纠错映射",
		"- 错词A -> 正词A <!-- tags: [AI] -->",
		"",
		"## 待排查",
		"",
		"## 屏蔽词",
		"",
		"## 自动学习",
		"- BlackHole <!-- tags: [歧义] -->",
		"- BuilderX <!-- tags: [AI] -->",
		"",
	}, "\n")

	parsed := ParseVocabularyMarkdown(original)
	wantTags := map[string][]string{
		"standaloneunquoted":     {"AI"},
		"standalonechinesecomma": {"开发", "歧义"},
		"standalonetight":        {"网络"},
		"standalonemixedquotes":  {"设计", "产品"},
		"standaloneplaincategory": {"运维"},
		"inlinesingle":           {"AI"},
		"inlinemulti":            {"开发", "歧义"},
		"inlinechinesecomma":     {"项目", "歧义"},
		"inlinecategory":         {"沟通"},
		"inlinetight":            {"工具"},
		"bothtags":               {"基础", "扩展"},
		"agent loop":             {"AI"},
		"blackhole":              {"歧义"},
		"builderx":               {"AI"},
	}
	for key, want := range wantTags {
		if got := parsed.Tags[key]; !slices.Equal(got, want) {
			t.Fatalf("Tags[%q] = %v, want %v", key, got, want)
		}
		if got := parsed.Categories[key]; got != want[0] {
			t.Fatalf("Categories[%q] = %q, want %q", key, got, want[0])
		}
	}
	if len(parsed.Tags["inlineunknowncomment"]) != 0 {
		t.Fatalf("unexpected tags for unknown comment: %v", parsed.Tags["inlineunknowncomment"])
	}
	if got := parsed.Corrections["错词A"]; got != "正词A" {
		t.Fatalf("correction target = %q, want %q", got, "正词A")
	}
	// Agent Loop and BlackHole must each appear only once, with BlackHole kept in Pinned.
	agentLoopCount := 0
	for _, w := range parsed.Pinned {
		if w == "Agent Loop" {
			agentLoopCount++
		}
	}
	if agentLoopCount != 1 {
		t.Fatalf("expected single Agent Loop in Pinned, got %d (%v)", agentLoopCount, parsed.Pinned)
	}
	if !slices.Contains(parsed.Pinned, "BlackHole") || slices.Contains(parsed.Learned, "BlackHole") {
		t.Fatalf("expected BlackHole deduplicated into Pinned: pinned=%v learned=%v", parsed.Pinned, parsed.Learned)
	}
	if slices.ContainsFunc(slices.Concat(parsed.Pinned, parsed.Learned, parsed.Flagged, parsed.Blocked), func(w string) bool {
		return strings.Contains(w, "<!--") || strings.Contains(w, "-->")
	}) {
		t.Fatalf("HTML comment leaked into parsed vocabulary: %+v", parsed)
	}

	// Binding the polluted markdown must heal it and rewrite canonical standalone JSON tags.
	v, md := managementVocabulary(t, original)
	data, err := os.ReadFile(md)
	checkVocab(t, err)
	repairedMD := string(data)
	for _, forbidden := range []string{
		"<!-- tags: [AI] -->",
		"<!-- tags: [开发, 歧义] -->",
		"<!--tags:[工具]-->",
		"<!-- note:",
		"DirtyUnclosed",
	} {
		if strings.Contains(repairedMD, forbidden) {
			t.Fatalf("repaired markdown still contains %q:\n%s", forbidden, repairedMD)
		}
	}
	for _, want := range []string{
		"<!-- tags: [\"AI\"] -->\n- Agent Loop\n",
		"<!-- tags: [\"开发\", \"歧义\"] -->\n- InlineMulti\n",
		"<!-- tags: [\"歧义\"] -->\n- BlackHole\n",
		"<!-- tags: [\"AI\"] -->\n- BuilderX\n",
		"- InlineUnknownComment\n",
		"- 错词A -> 正词A\n",
	} {
		if !strings.Contains(repairedMD, want) {
			t.Fatalf("repaired markdown missing %q:\n%s", want, repairedMD)
		}
	}
	if v.ExportSnapshot().Markdown(repairedMD) != repairedMD {
		t.Fatalf("repaired markdown is not idempotent:\n%s", repairedMD)
	}
	// Idempotent re-sync must not alter state.
	snapBefore := v.ExportSnapshot()
	checkVocab(t, v.SyncFromMarkdown())
	if !reflect.DeepEqual(v.ExportSnapshot(), snapBefore) {
		t.Fatal("re-sync after repair changed snapshot")
	}
}

func TestVocabularySelfHealPollutedJSONAndMerge(t *testing.T) {
	dir := t.TempDir()
	vocabPath := filepath.Join(dir, "vocabulary.json")
	mdPath := filepath.Join(dir, "vocabulary.md")

	// Write a pre-existing polluted vocabulary.json mimicking production corruption.
	pollutedJSON := `{
		"Version": 2,
		"LocalDeviceID": "mac-1",
		"Terms": {
			"agent loop": {"Text": "Agent Loop", "Count": 5, "Last": 500, "Pinned": true, "UpdatedAt": 100},
			"agent loop <!-- tags: [ai] -->": {"Text": "Agent Loop <!-- tags: [AI] -->", "Count": 0, "Last": 0, "Pinned": true, "UpdatedAt": 200},
			"builderx <!-- tags: [ai] -->": {"Text": "BuilderX <!-- tags: [AI] -->", "Count": 2, "Last": 300, "Pinned": false, "UpdatedAt": 250},
			"ca <!-- tags: [开发, 歧义] -->": {"Text": "CA <!-- tags: [开发, 歧义] -->", "Count": 0, "Last": 0, "Pinned": true, "UpdatedAt": 260},
			"blackhole": {"Text": "BlackHole", "Count": 3, "Last": 400, "Pinned": true, "UpdatedAt": 120, "tags": ["音频"], "tagsLocked": true, "TagsUpdatedAt": 130, "category": "音频", "CategoryUpdatedAt": 130},
			"blackhole <!-- tags: [歧义] -->": {"Text": "BlackHole <!-- tags: [歧义] -->", "Count": 8, "Last": 900, "Pinned": false, "UpdatedAt": 270},
			" <!-- tags: [ai] -->": {"Text": " <!-- tags: [AI] -->", "Count": 1, "Last": 100, "Pinned": false, "UpdatedAt": 280}
		},
		"Corrections": {
			"错词 <!-- tags: [ai] -->": {"From": "错词 <!-- tags: [AI] -->", "To": "正词 <!-- tags: [AI] -->", "Count": 2, "Last": 100, "Pinned": true, "UpdatedAt": 300}
		}
	}`
	checkVocab(t, os.WriteFile(vocabPath, []byte(pollutedJSON), 0600))

	// Write matching polluted markdown.
	pollutedMD := "# 个人词库\n\n## 固定词表\n- Agent Loop\n- Agent Loop <!-- tags: [AI] -->\n- BlackHole\n- BlackHole <!-- tags: [歧义] -->\n- CA <!-- tags: [开发, 歧义] -->\n\n## 纠错映射\n- 错词 -> 正词\n\n## 待排查\n\n## 屏蔽词\n\n## 自动学习\n- BuilderX <!-- tags: [AI] -->\n"
	checkVocab(t, os.WriteFile(mdPath, []byte(pollutedMD), 0600))

	v, err := OpenVocabulary(vocabPath)
	checkVocab(t, err)
	snap := v.ExportSnapshot()
	if len(snap.Terms) != 4 {
		t.Fatalf("expected 4 healed terms, got %d: %+v", len(snap.Terms), snap.Terms)
	}
	for key, item := range snap.Terms {
		if strings.Contains(key, "<!--") || strings.Contains(item.Text, "<!--") {
			t.Fatalf("polluted term survived OpenVocabulary: %q -> %+v", key, item)
		}
	}
	if al := snap.Terms["agent loop"]; al.Text != "Agent Loop" || al.Count != 5 || al.Last != 500 || !al.Pinned || !slices.Equal(al.Tags, []string{"AI"}) || !al.TagsLocked {
		t.Fatalf("Agent Loop merge mismatch: %+v", al)
	}
	if bx := snap.Terms["builderx"]; bx.Text != "BuilderX" || bx.Count != 2 || !slices.Equal(bx.Tags, []string{"AI"}) || !bx.TagsLocked {
		t.Fatalf("BuilderX migration mismatch: %+v", bx)
	}
	if ca := snap.Terms["ca"]; ca.Text != "CA" || !ca.Pinned || !slices.Equal(ca.Tags, []string{"开发", "歧义"}) || !ca.TagsLocked {
		t.Fatalf("CA migration mismatch: %+v", ca)
	}
	if bh := snap.Terms["blackhole"]; bh.Text != "BlackHole" || bh.Count != 8 || bh.Last != 900 || !bh.Pinned || !slices.Equal(bh.Tags, []string{"音频", "歧义"}) || !bh.TagsLocked {
		t.Fatalf("BlackHole merge mismatch: %+v", bh)
	}
	if c, ok := snap.Corrections["错词"]; !ok || c.To != "正词" {
		t.Fatalf("correction healing mismatch: %+v", snap.Corrections)
	}

	// On-disk vocabulary.json must already be healed before BindMarkdown.
	rawSaved, err := os.ReadFile(vocabPath)
	checkVocab(t, err)
	if strings.Contains(string(rawSaved), "<!--") {
		t.Fatalf("healed vocabulary.json still contains HTML comment: %s", string(rawSaved))
	}

	// Binding polluted markdown cleans vocabulary.md and keeps BlackHole's existing tag merged.
	checkVocab(t, v.BindMarkdown(mdPath))
	rawMD, err := os.ReadFile(mdPath)
	checkVocab(t, err)
	if strings.Contains(string(rawMD), "- Agent Loop <!--") || strings.Contains(string(rawMD), "CA <!--") {
		t.Fatalf("vocabulary.md still contains inline comments:\n%s", string(rawMD))
	}

	// Cross-device Merge with a polluted snapshot from an older peer must self-heal.
	peer := openTestVocabulary(t, filepath.Join(t.TempDir(), "peer.json"))
	pollutedSnap := VocabularySnapshot{
		Version: vocabularyVersion,
		Terms: map[string]term{
			"antigravity":                     {Text: "Antigravity", Count: 4, Last: 600, Pinned: true, UpdatedAt: 100},
			"antigravity <!-- tags: [ai] -->": {Text: "Antigravity <!-- tags: [AI] -->", Count: 1, Last: 100, Pinned: true, UpdatedAt: 200},
			"adb <!-- tags: [开发] -->":         {Text: "ADB <!-- tags: [开发] -->", Count: 0, Last: 0, Pinned: true, UpdatedAt: 210},
		},
		Corrections: map[string]CorrectionEntry{},
	}
	if !peer.Merge(pollutedSnap) {
		t.Fatal("expected Merge to accept and heal polluted snapshot")
	}
	peerSnap := peer.ExportSnapshot()
	if peerSnap.Terms["antigravity"].Count != 4 || !slices.Equal(peerSnap.Terms["antigravity"].Tags, []string{"AI"}) {
		t.Fatalf("peer antigravity merge mismatch: %+v", peerSnap.Terms["antigravity"])
	}
	if !slices.Equal(peerSnap.Terms["adb"].Tags, []string{"开发"}) {
		t.Fatalf("peer adb migration mismatch: %+v", peerSnap.Terms["adb"])
	}
	if _, dirty := peerSnap.Terms["antigravity <!-- tags: [ai] -->"]; dirty {
		t.Fatal("dirty key survived Merge")
	}

	// SyncFile with polluted shared file heals the shared file on disk.
	sharedPath := filepath.Join(dir, "shared.json")
	checkVocab(t, os.WriteFile(sharedPath, []byte(pollutedJSON), 0600))
	checkVocab(t, peer.SyncFile(sharedPath))
	sharedSaved, err := os.ReadFile(sharedPath)
	checkVocab(t, err)
	if strings.Contains(string(sharedSaved), "<!--") {
		t.Fatalf("shared sync file still polluted after SyncFile: %s", string(sharedSaved))
	}
	if err := peer.ImportAndMerge(pollutedSnap); err != nil {
		t.Fatalf("ImportAndMerge failed on polluted snapshot: %v", err)
	}
}

func TestValidWordRejectsHTMLComments(t *testing.T) {
	badInputs := []string{
		"Foo <!-- tags: [AI] -->",
		"Foo <!-- note -->",
		"Foo <!--",
		"Foo -->",
		"<!-- tags: [AI] -->",
	}
	for _, bad := range badInputs {
		if validWord(bad) {
			t.Fatalf("validWord(%q) = true, want false", bad)
		}
	}
	v, _ := managementVocabulary(t, "# 个人词库\n")
	for _, bad := range badInputs {
		if err := v.SetWord(bad, true); err == nil {
			t.Fatalf("SetWord(%q) succeeded, want error", bad)
		}
		if err := v.AddCorrection(bad, "Clean"); err == nil {
			t.Fatalf("AddCorrection(%q, Clean) succeeded, want error", bad)
		}
		if err := v.AddCorrection("Clean", bad); err == nil {
			t.Fatalf("AddCorrection(Clean, %q) succeeded, want error", bad)
		}
	}
	checkVocab(t, v.LearnExtracted(badInputs, map[string]string{"bad": badInputs[0]}))
	for _, item := range v.ExportSnapshot().Terms {
		if strings.Contains(item.Text, "<!--") || strings.Contains(item.Text, "-->") {
			t.Fatalf("LearnExtracted leaked HTML comment: %+v", item)
		}
	}
}
