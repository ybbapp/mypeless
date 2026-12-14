package stt

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

func openTestVocabulary(t *testing.T, path string) *Vocabulary {
	t.Helper()
	vocab, err := OpenVocabulary(path)
	if err != nil {
		t.Fatal(err)
	}
	return vocab
}

func checkVocab(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestVocabularyLegacy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vocab.json")
	checkVocab(t, os.WriteFile(path, []byte(`{"terms":{"Text":"Terms","Last":51,"Count":7,"Pinned":true},"api":{"Text":"API","Last":52,"Blocked":true}}`), 0600))
	vocab := openTestVocabulary(t, path)
	checkVocab(t, vocab.Learn("", "Qwen3-ASR CF_HDROP WebRTC mygo"))
	vocab = openTestVocabulary(t, path)
	snap := vocab.ExportSnapshot()
	if item := snap.Terms["terms"]; item.Count != 7 || item.Last != 51 || !item.Pinned || !snap.Terms["api"].Blocked {
		t.Fatal(snap)
	}
	for _, word := range []string{"Qwen3-ASR", "CF_HDROP", "WebRTC", "mygo"} {
		if !slices.Contains(vocab.Hints(domain.ActiveAppContext{}), word) {
			t.Fatal(word, snap)
		}
	}
}

func TestVocabularyLocalDiff(t *testing.T) {
	vocab := openTestVocabulary(t, filepath.Join(t.TempDir(), "vocab.json"))
	for raw, processed := range map[string]string{
		"自动进入剪切吧": "自动进入剪贴板。",
		"多看一些绘画":  "多开一些会话",
		"迈派莱斯":    "Mypeless",
		"使用扣温引擎":  "使用Qwen3引擎",
		"今天要去吃饭":  "明天安排团队会议。",
		"你好，世界":   "你好世界！",
		"这个就是":    "那个然后",
	} {
		checkVocab(t, vocab.Learn(raw, processed))
	}
	snap := vocab.ExportSnapshot()
	if _, ok := snap.Terms["qwen3引擎"]; !ok {
		t.Fatal("missing mixed term")
	}
	want := map[string]string{"剪切吧": "剪贴板", "绘画": "会话", "多看": "多开", "迈派莱斯": "Mypeless", "扣温": "Qwen3"}
	if len(snap.Corrections) != len(want) {
		t.Fatal(snap.Corrections)
	}
	for from, to := range want {
		if entry := snap.Corrections[from]; entry.To != to || entry.Count != 1 || !slices.Contains(snap.Terms[strings.ToLower(to)].Aliases, from) {
			t.Fatal(from, snap)
		}
	}
}

func TestVocabularyCorrectionConfidence(t *testing.T) {
	vocab := openTestVocabulary(t, filepath.Join(t.TempDir(), "vocab.json"))
	if vocab.PromptGlossary(200) != "" {
		t.Fatal("seed leakage")
	}
	for range 2 {
		checkVocab(t, vocab.Learn("剪切吧", "剪贴板"))
	}
	if got := vocab.ApplyCorrections("剪切吧"); got != "剪切吧" {
		t.Fatal(got)
	}
	const prompt = "个人词库与纠错偏好：剪切吧→剪贴板"
	limit := utf8.RuneCountInString(prompt)
	if got := vocab.PromptGlossary(limit); got != prompt {
		t.Fatal(got)
	}
	for size := 0; size < limit; size++ {
		if utf8.RuneCountInString(vocab.PromptGlossary(size)) > size {
			t.Fatal(size)
		}
	}
	checkVocab(t, vocab.Learn("剪切吧", "剪贴板"))
	checkVocab(t, vocab.SetCorrection("剪切", "剪辑", true))
	checkVocab(t, vocab.SetCorrection("剪贴板", "不可递归", true))
	if got := vocab.ApplyCorrections("剪切吧和剪切"); got != "剪贴板和剪辑" {
		t.Fatal(got)
	}
	checkVocab(t, vocab.BlockCorrection("剪切"))
	checkVocab(t, vocab.BlockCorrection("剪切吧"))
	checkVocab(t, vocab.Learn("剪切吧", "剪贴板"))
	if vocab.ApplyCorrections("剪切吧") != "剪切吧" || strings.Contains(vocab.PromptGlossary(200), "剪切吧→") {
		t.Fatal(vocab.ExportSnapshot())
	}
}

func TestVocabularyMerge(t *testing.T) {
	first := openTestVocabulary(t, filepath.Join(t.TempDir(), "first.json"))
	second := openTestVocabulary(t, filepath.Join(t.TempDir(), "second.json"))
	checkVocab(t, first.SetWord("会话", true))
	checkVocab(t, first.SetCorrection("绘画", "会话", true))
	old := first.ExportSnapshot()
	checkVocab(t, second.ImportAndMerge(old))
	checkVocab(t, second.SetCorrection("汇划", "会话", true))
	checkVocab(t, second.SetWord("会话", false))
	checkVocab(t, second.BlockCorrection("绘画"))
	latest := second.ExportSnapshot()
	if !old.Merge(latest) || old.Merge(latest) || latest.Merge(first.ExportSnapshot()) || !reflect.DeepEqual(old, latest) {
		t.Fatal(old, latest)
	}
	if !old.Terms["会话"].Blocked || !old.Corrections["绘画"].Blocked || len(old.Terms["会话"].Aliases) != 2 {
		t.Fatal(old)
	}
	old.Terms["会话"].Aliases[0] = "changed"
	if !reflect.DeepEqual(second.ExportSnapshot(), latest) {
		t.Fatal("snapshot shares aliases")
	}
	if !first.Merge(latest) || first.Merge(latest) {
		t.Fatal("non-idempotent in-memory merge")
	}
	checkVocab(t, first.ImportAndMerge(latest))
	if !reflect.DeepEqual(openTestVocabulary(t, first.path).ExportSnapshot(), latest) {
		t.Fatal("lost in-memory merge")
	}
}

func TestVocabularySyncFile(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "personal-vocab.json")
	first := openTestVocabulary(t, filepath.Join(dir, "one.json"))
	second := openTestVocabulary(t, filepath.Join(dir, "two.json"))
	checkVocab(t, first.Learn("绘画", "会话"))
	checkVocab(t, second.SetWord("Qwen3-ASR", true))
	checkVocab(t, first.SyncFile(shared))
	checkVocab(t, second.SyncFile(shared))
	checkVocab(t, first.SyncFile(shared))
	if !reflect.DeepEqual(first.ExportSnapshot(), second.ExportSnapshot()) || first.Hints(domain.ActiveAppContext{})[0] != "Qwen3-ASR" || second.ExportSnapshot().Corrections["绘画"].Count != 1 {
		t.Fatal(first.ExportSnapshot(), second.ExportSnapshot())
	}
	before, err := os.Stat(shared)
	checkVocab(t, err)
	checkVocab(t, second.SyncFile(shared))
	after, err := os.Stat(shared)
	checkVocab(t, err)
	if !os.SameFile(before, after) {
		t.Fatal("rewrote unchanged file")
	}
	checkVocab(t, first.BlockCorrection("绘画"))
	checkVocab(t, first.SetWord("会话", false))
	checkVocab(t, first.SyncFile(shared))
	for range 3 {
		checkVocab(t, second.Learn("绘画", "会话"))
	}
	checkVocab(t, second.SyncFile(shared))
	checkVocab(t, first.SyncFile(shared))
	if second.ApplyCorrections("绘画") != "绘画" || slices.Contains(second.Hints(domain.ActiveAppContext{}), "会话") || !reflect.DeepEqual(first.ExportSnapshot(), second.ExportSnapshot()) {
		t.Fatal("offline learning revived a blocked entry")
	}
	checkVocab(t, os.WriteFile(shared, []byte(`{"Version":99}`), 0600))
	if first.SyncFile(shared) == nil {
		t.Fatal("overwrote unsupported version")
	}
}

func TestVocabulary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vocabulary.json")
	open := func() *Vocabulary {
		words, err := OpenVocabulary(path)
		if err != nil {
			t.Fatal(err)
		}
		return words
	}
	words := open()
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	check(words.SetWord(" COS ", true))
	check(words.SetWord("api", false))
	check(words.Learn("WDGG MyApp MyApp", "WDGT MyApp MyApp"))
	target := domain.ActiveAppContext{AppName: "Xcode", WindowTitle: "API DocKit", SelectedText: "SuperBoard"}
	hints := words.Hints(target)
	if !slices.Equal(hints[:6], []string{"COS", "Xcode", "DocKit", "SuperBoard", "WDGT", "MyApp"}) || slices.Contains(hints, "API") {
		t.Fatal(hints)
	}
	check(words.SetWord("wdgt", false))
	check(words.Learn("WDGG", "WDGT"))
	words = open()
	hints = words.Hints(domain.ActiveAppContext{})
	if hints[0] != "COS" || hints[1] != "MyApp" || slices.Contains(hints, "WDGT") || slices.Contains(hints, "SuperBoard") {
		t.Fatal(hints)
	}
	var text string
	for index := range 120 {
		text += fmt.Sprintf(" Term%d", index)
	}
	check(words.Learn("", text))
	if active := words.Words(); len(active) != 100 || !active[0].Pinned {
		t.Fatal(active)
	}
}
