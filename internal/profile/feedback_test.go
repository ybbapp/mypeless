package profile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile/syncpath"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

func cardStore(t *testing.T) (*Store, *stt.Vocabulary) {
	t.Helper()
	store := NewStore(t.TempDir())
	words, err := stt.OpenVocabulary(filepath.Join(store.dir, "vocabulary.json"))
	check(t, err)
	check(t, store.EnsureInitialized("", words, nil))
	return store, words
}

func TestFlagHistory(t *testing.T) {
	store, words := cardStore(t)
	db, err := storage.NewSQLiteStore(filepath.Join(store.dir, "mypeless.db"))
	check(t, err)
	defer db.Close()
	ctx := t.Context()
	padding := strings.Repeat("汉", 40)
	for i := range 5 {
		entry := domain.HistoryEntry{AppName: "微信", RawText: "AxxB", ProcessedText: padding + "A%B" + padding}
		if i == 4 {
			entry.ProcessedText = ""
		}
		_, err := db.CreateHistory(ctx, entry)
		check(t, err)
	}
	hits, err := db.FindHistorySnippetsForWord(ctx, "a%b", 10)
	check(t, err)
	if len(hits) != 3 || hits[0].ID != 4 || len([]rune(hits[0].Text)) != 63 {
		t.Fatal(hits)
	}
	check(t, words.FlagWord("A%B"))
	data, err := store.ReadVocabFeedback()
	check(t, err)
	if len(data.YellowCards) != 1 || !slices.Equal(data.YellowCards[0].HistoryIDs, []int64{4, 3, 2}) || !strings.HasPrefix(data.YellowCards[0].Snippets[0], "微信: ") || len([]rune(words.Words()[0].FlagContext)) > 160 {
		t.Fatal(data)
	}
	files, err := store.SyncableFiles()
	check(t, err)
	if len(files[syncpath.VocabFeedback]) == 0 {
		t.Fatal("missing feedback")
	}
	data.YellowCards[0].Word = strings.Repeat("x", syncpath.MaxBytes)
	if store.WriteVocabFeedback(data) == nil {
		t.Fatal("accepted oversize feedback")
	}
	check(t, words.RejectWord("A%B"))
	data, err = store.ReadVocabFeedback()
	check(t, err)
	if len(data.YellowCards) != 0 || len(data.RedCards) != 1 || data.RedCards[0].RejectedBy != "user" {
		t.Fatal(data)
	}
}

func TestFeedbackResolution(t *testing.T) {
	store, words := cardStore(t)
	for _, word := range []string{"A", "B", "C", "D"} {
		check(t, words.FlagWord(word))
	}
	if store.Summary().PendingYellowCount != 4 || !strings.Contains(store.AgentMaintenancePrompt(domain.LanguageChinese), "最高优先级") {
		t.Fatal(store.Summary())
	}
	path := filepath.Join(store.dir, "vocabulary.md")
	check(t, os.WriteFile(path, []byte("## 纠错映射\n- A -> Alpha\n## 屏蔽词\n- B\n## 固定词表\n- C\n## 待排查\n- D\n"), 0600))
	summary, err := store.Reload()
	check(t, err)
	got := words.LastResolution()
	if got == nil || len(got.Items) != 4 || got.Items[0].Target != "Alpha" || summary.PendingYellowCount != 1 || summary.RedCardCount != 1 {
		t.Fatal(got, summary)
	}
	for i, want := range []string{"corrected", "removed", "kept_valid", "kept_yellow"} {
		if got.Items[i].Action != want {
			t.Fatal(got)
		}
	}
	data, err := store.ReadVocabFeedback()
	check(t, err)
	if data.YellowCards[0].ContextHint != "no_recent_match" {
		t.Fatal(data)
	}
	data.LastResolution = &domain.VocabResolution{RunID: "agent", ResolvedAt: time.Now().UTC(), Items: []domain.VocabResolutionItem{{Word: "D", Action: "kept_valid", Note: "confirmed"}}}
	check(t, store.WriteVocabFeedback(data))
	check(t, os.WriteFile(path, []byte("## 固定词表\n- D\n"), 0600))
	_, err = store.Reload()
	check(t, err)
	if got := words.LastResolution(); got.RunID != "agent" {
		t.Fatal(got)
	}
}

func TestFeedbackArrivesBeforeMarkdown(t *testing.T) {
	source, a := cardStore(t)
	target, b := cardStore(t)
	check(t, b.SetWord("MyGo", true))
	check(t, a.RejectWord("MyGo"))
	check(t, a.FlagWord("API"))
	files, err := source.SyncableFiles()
	check(t, err)
	check(t, target.ApplySyncedFile(syncpath.VocabFeedback, files[syncpath.VocabFeedback]))
	if len(b.ListBlocked()) != 1 || slices.Contains(b.Hints(domain.ActiveAppContext{}), "API") {
		t.Fatal(b.ExportSnapshot())
	}
	check(t, target.ApplySyncedFile("vocabulary.md", files["vocabulary.md"]))
	check(t, target.ApplySyncedFile("vocabulary.md", []byte("## 固定词表\n- MyGo\n")))
	if len(b.ListBlocked()) != 1 || b.ListBlocked()[0].RejectedBy != "user" {
		t.Fatal(b.ExportSnapshot())
	}
}

func TestFeedbackPreservesPreviousGroup(t *testing.T) {
	store, words := cardStore(t)
	path := filepath.Join(store.dir, "vocabulary.md")
	at := time.Now().UTC()
	check(t, store.WriteVocabFeedback(VocabFeedback{RedCards: []RedCard{
		{Word: "API", RejectedAt: at, RejectedBy: "agent", PrevGroup: "learned"},
	}}))
	check(t, os.WriteFile(path, []byte("## 屏蔽词\n- API\n"), 0600))
	check(t, words.SyncFromMarkdown())
	if got := words.ListBlocked(); len(got) != 1 || got[0].PrevGroup != "learned" || got[0].RejectedBy != "agent" || got[0].RejectedAt != at.UnixNano() {
		t.Fatal(got)
	}
	check(t, words.UpdateWordMeta("API", nil, "开发"))
	data, err := store.ReadVocabFeedback()
	check(t, err)
	if len(data.RedCards) != 1 || data.RedCards[0].PrevGroup != "learned" || !data.RedCards[0].RejectedAt.Equal(at) {
		t.Fatal(data)
	}
}
