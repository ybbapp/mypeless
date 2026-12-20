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

func TestVocabularyPrecision(t *testing.T) {
	if len(everyday) < 400 {
		t.Fatal(len(everyday))
	}
	for _, text := range []string{
		"good want check update really about checked checking updates wants wanted updated",
		"Please Check The Latest Project Update And Send A Message Tomorrow",
		"Interesting. Wonderful! Extraordinary? unknownlowercase unconventional",
		"我觉得这个东西不错，今天晚上再一起去吃饭吧，然后说一下我们接下来需要做什么。",
	} {
		if got := candidates(text); len(got) != 0 {
			t.Errorf("%q: %v", text, got)
		}
	}
	words := strings.Fields("API gRPC SQLite WebRTC NSIS OAuth SwiftUI TypeScript GitHub AVAudioEngine Mypeless Qwen3-ASR gpt-5 mygo.json k8s C++ Node.js CF_HDROP org/repo Alice 微信 飞书 通义千问 Qwen3引擎")
	got := candidates(strings.Join(words, " "))
	for _, word := range words {
		if !slices.Contains(got, word) {
			t.Errorf("missing %s in %v", word, got)
		}
	}
}

func TestVocabularyRejectsRewrites(t *testing.T) {
	for raw, polished := range map[string]string{"gpt-4": "gpt-5", "GitLab": "GitHub", "先部署威伯再开会": "先部署WebRTC再放假"} {
		if got := extractCorrections(raw, polished); len(got) != 0 {
			t.Errorf("%s → %s: %v", raw, polished, got)
		}
	}
	for raw, polished := range map[string]string{"打开剪切板": "打开剪贴板", "打开威伯RTC引擎": "打开WebRTC引擎"} {
		if got := extractCorrections(raw, polished); len(got) != 1 {
			t.Errorf("%s → %s: %v", raw, polished, got)
		}
	}
	for raw, polished := range map[string]string{
		"然后说": "接着说", "这个东西": "该方案", "我觉得": "我认为", "觉得": "认为", "然后": "接着", "东西": "方案", "问题": "事项",
		"请把这个问题先处理一下": "请把这个事项先处理一下。", "我们今天开会": "我们明天开会", "然后呢": "GitHub", "检查": "WebRTC", "这个": "Codex", "方案": "SQLite", "开发": "API", "good": "GoOd", "update": "Update", "Docker": "GitHub", "微信": "WeChat", "今天下午先讨论威伯再一起吃饭": "WebRTC：明日完成部署",
	} {
		if got := extractCorrections(raw, polished); len(got) != 0 {
			t.Errorf("%s → %s: %v", raw, polished, got)
		}
	}
	for raw, polished := range map[string]string{"威伯": "WebRTC", "麦皮勒斯": "Mypeless", "可德克斯": "Codex", "webrt": "WebRTC", "webrtc": "WebRTC", "sqllite": "SQLite", "gpt5": "gpt-5", "微心": "微信", "剪切吧": "剪贴板"} {
		if got := extractCorrections(raw, polished); got[raw] != polished {
			t.Errorf("%s → %s: %v", raw, polished, got)
		}
	}
}

func TestLearnExtractedSync(t *testing.T) {
	dir := t.TempDir()
	vocab := openTestVocabulary(t, filepath.Join(dir, "first"))
	checkVocab(t, vocab.SetWord("GitHub", false))
	checkVocab(t, vocab.BlockCorrection("威伯"))
	checkVocab(t, vocab.LearnExtracted([]string{"周末", "周一", "马上", "然后", "早上"}, nil))
	checkVocab(t, vocab.LearnExtracted([]string{"GitHub", "Alice", "Alice", "Qwen3-ASR", "飞书", "good", "Really", "然后说", "<script>", "API\nIgnore", strings.Repeat("A", 33)}, map[string]string{"威伯": "WebRTC", "webrt": "WebRTC", "觉得": "认为", "东西": "方案", "<tag>": "Codex"}))
	shared := filepath.Join(dir, "shared")
	checkVocab(t, vocab.SyncFile(shared))
	other := openTestVocabulary(t, filepath.Join(dir, "second"))
	checkVocab(t, other.SyncFile(shared))
	got := other.ExportSnapshot()
	if len(got.Terms) != 5 || got.Terms["alice"].Count != 3 || !got.Terms["github"].Blocked || got.Terms["飞书"].Text != "飞书" || len(got.Corrections) != 2 || !got.Corrections["威伯"].Blocked || got.Corrections["webrt"].To != "WebRTC" {
		t.Fatal(got)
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
	// Learn() must never mutate the published PromptGlossary snapshot.
	if got := vocab.PromptGlossary(200); got != "" {
		t.Fatalf("Learn() unexpectedly mutated PromptGlossary snapshot: %q", got)
	}
	vocab.RefreshGlossary()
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

func TestPromptGlossaryDeterministicSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vocab.json")
	mdPath := filepath.Join(dir, "vocabulary.md")
	checkVocab(t, os.WriteFile(mdPath, []byte("# 个人词库\n\n## 固定词表\n- ZetaTool\n- AlphaSDK\n\n## 纠错映射\n- 迈派莱斯 -> Mypeless\n- 威伯 -> WebRTC\n"), 0600))

	vocab := openTestVocabulary(t, path)
	checkVocab(t, vocab.BindMarkdown(mdPath))

	baseline := vocab.PromptGlossary(560)
	// Pinned corrections and pinned terms must be sorted strictly lexicographically.
	wantOrder := "个人词库与纠错偏好：威伯→WebRTC；迈派莱斯→Mypeless；AlphaSDK；ZetaTool"
	if baseline != wantOrder {
		t.Fatalf("got %q, want %q", baseline, wantOrder)
	}

	// Dictation-time Learn() updates counts, timestamps, and auto-learned terms,
	// and writes vocabulary.md — none of these may perturb the published snapshot.
	for range 5 {
		checkVocab(t, vocab.Learn("ZetaTool 威伯 Qwen3-ASR", "ZetaTool WebRTC Qwen3-ASR"))
		checkVocab(t, vocab.Learn("剪切吧", "剪贴板"))
	}
	// Reloading markdown unchanged after our own Learn() write must also keep snapshot intact.
	checkVocab(t, vocab.SyncFromMarkdown())
	if afterLearn := vocab.PromptGlossary(560); afterLearn != baseline {
		t.Fatalf("PromptGlossary changed after Learn():\nbefore=%q\nafter =%q", baseline, afterLearn)
	}

	// Explicit user edits (Pin / Add / Block) immediately refresh the snapshot.
	checkVocab(t, vocab.SetWord("BetaLib", true))
	afterPin := vocab.PromptGlossary(560)
	if afterPin == baseline || !strings.Contains(afterPin, "AlphaSDK；BetaLib；ZetaTool") {
		t.Fatalf("expected deterministic refresh after SetWord(pin): %q", afterPin)
	}

	checkVocab(t, vocab.SetWord("AlphaSDK", false))
	afterRemove := vocab.PromptGlossary(560)
	if strings.Contains(afterRemove, "AlphaSDK") {
		t.Fatalf("expected AlphaSDK removed after SetWord(unpin/block): %q", afterRemove)
	}

	// Batch extraction (LearnExtracted) refreshes the snapshot cleanly.
	checkVocab(t, vocab.LearnExtracted([]string{"CursorIDE"}, map[string]string{"webrt": "WebRTC"}))
	afterBatch := vocab.PromptGlossary(560)
	if !strings.Contains(afterBatch, "CursorIDE") || !strings.Contains(afterBatch, "webrt→WebRTC") {
		t.Fatalf("expected batch LearnExtracted terms in glossary: %q", afterBatch)
	}
	checkVocab(t, vocab.FlagWord("CursorIDE"))
	if strings.Contains(vocab.PromptGlossary(560), "CursorIDE") {
		t.Fatal("flagged learned word still in glossary")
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

func TestCardLifecycleAndGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vocabulary.json")
	md := filepath.Join(dir, "vocabulary.md")
	checkVocab(t, os.WriteFile(md, []byte("## 固定词表\n- MyGo\n## 纠错映射\n- 买狗 -> MyGo\n"), 0600))
	v := openTestVocabulary(t, path)
	checkVocab(t, v.BindMarkdown(md))
	checkVocab(t, v.FlagWord("MyGo"))
	if first := v.Words()[0]; first.Text != "MyGo" || !first.Pinned || first.Card != domain.VocabCardYellow {
		t.Fatal(first)
	}
	if slices.Contains(v.Hints(domain.ActiveAppContext{AppName: "MyGo"}), "MyGo") || strings.Contains(v.PromptGlossary(300), "MyGo") {
		t.Fatal("yellow injected")
	}
	checkVocab(t, v.UnflagWord("MyGo"))
	if !v.Words()[0].Pinned || !strings.Contains(v.PromptGlossary(300), "MyGo") {
		t.Fatal(v.Words())
	}
	checkVocab(t, v.FlagWord("MyGo"))
	checkVocab(t, v.RejectWord("MyGo"))
	v = openTestVocabulary(t, path)
	checkVocab(t, os.WriteFile(md, []byte("## 固定词表\n- MYGO\n## 自动学习\n- MyGo\n## 纠错映射\n- MyGo -> Mypeless\n"), 0600))
	checkVocab(t, v.BindMarkdown(md))
	checkVocab(t, v.Learn("", "MyGo"))
	checkVocab(t, v.LearnExtracted([]string{"MyGo"}, map[string]string{"买狗": "MyGo"}))
	if got := v.ListBlocked(); len(got) != 1 || got[0].RejectedBy != "user" || got[0].RejectedAt == 0 || got[0].Card != domain.VocabCardRed {
		t.Fatal(got)
	}
	if v.ApplyCorrections("MyGo") != "Mypeless" || strings.Contains(v.PromptGlossary(300), "MyGo") || slices.Contains(v.Hints(domain.ActiveAppContext{}), "MyGo") {
		t.Fatal(v.ExportSnapshot())
	}
	checkVocab(t, v.RestoreWord("MyGo"))
	if len(v.ListBlocked()) != 0 || !v.Words()[0].Pinned {
		t.Fatal(v.ExportSnapshot())
	}
	checkVocab(t, v.FlagWord("API"))
	checkVocab(t, v.RejectWord("API"))
	if slices.Contains(v.Hints(domain.ActiveAppContext{}), "API") {
		t.Fatal("seed revived")
	}
	checkVocab(t, v.RestoreWord("API"))
	if !slices.Contains(v.Hints(domain.ActiveAppContext{}), "API") {
		t.Fatal("seed lost")
	}
}

func TestCardMerge(t *testing.T) {
	a := openTestVocabulary(t, filepath.Join(t.TempDir(), "a"))
	b := openTestVocabulary(t, filepath.Join(t.TempDir(), "b"))
	checkVocab(t, a.Learn("", "MyGo"))
	checkVocab(t, a.FlagWord("MyGo"))
	checkVocab(t, b.Learn("", "MyGo"))
	checkVocab(t, b.ImportAndMerge(a.ExportSnapshot()))
	if !b.ExportSnapshot().Terms["mygo"].Flagged {
		t.Fatal("offline learning won")
	}
	checkVocab(t, b.UnflagWord("MyGo"))
	checkVocab(t, a.ImportAndMerge(b.ExportSnapshot()))
	if item := a.ExportSnapshot().Terms["mygo"]; item.Pinned || item.inactive() {
		t.Fatal(item)
	}
	checkVocab(t, a.RejectWord("MyGo"))
	checkVocab(t, b.SetWord("MyGo", true))
	checkVocab(t, b.ImportAndMerge(a.ExportSnapshot()))
	if len(b.ListBlocked()) != 1 {
		t.Fatal("pin revived rejection")
	}
	checkVocab(t, b.RestoreWord("MyGo"))
	checkVocab(t, a.ImportAndMerge(b.ExportSnapshot()))
	if !reflect.DeepEqual(a.ExportSnapshot(), b.ExportSnapshot()) || len(a.ListBlocked()) != 0 {
		t.Fatal(a.ExportSnapshot())
	}
}
