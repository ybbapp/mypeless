package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/personal"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestIMELearnMerge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vocabulary.json")
	words, err := stt.OpenVocabulary(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = words.SetCorrection("爬杉", "登山", true); err != nil {
		t.Fatal(err)
	}
	if err = words.SetWord("好友", true); err != nil {
		t.Fatal(err)
	}
	if err = words.SetWord("屏蔽", false); err != nil {
		t.Fatal(err)
	}
	compiler := personal.Compiler{Dir: dir, Table: filepath.Join(dir, "table"), Export: words.ExportSnapshot}
	if err = os.WriteFile(compiler.Table, []byte("爬山\tpa shan\t1\n好友\thao you\t1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	revision := func() uint64 {
		_, data, _, err := compiler.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		pack, err := imepack.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		return pack.Revision
	}
	before := revision()
	c := &Controller{deps: Deps{Vocabulary: words}}
	entry := func(text string, count int) domain.IMELearnEntry {
		return domain.IMELearnEntry{Text: text, Count: count, LastUsedAt: time.Now().Unix()}
	}
	ctx := context.Background()
	for _, bad := range []string{"", "山", "123", "abc", "爬 山", "爬山!", "爬山\n"} {
		if c.LearnIME(ctx, []domain.IMELearnEntry{entry("半批", 2), entry(bad, 2)}) == nil {
			t.Fatal(bad)
		}
	}
	entries := []domain.IMELearnEntry{entry("爬山", 2), entry("爬山", 3), entry("好友", 4), entry("屏蔽", 4), entry("爬杉", 3), entry("周末", 1), entry("AI助手", 2)}
	for range 2 {
		if err = c.LearnIME(ctx, entries); err != nil {
			t.Fatal(err)
		}
		if got := revision(); got != before+1 {
			t.Fatal(got)
		}
	}
	for range 2 {
		if err := c.LearnIME(ctx, []domain.IMELearnEntry{entry("爬山", 5)}); err != nil {
			t.Fatal(err)
		}
		if got := revision(); got != before+2 {
			t.Fatal(got)
		}
	}
	reopened, err := stt.OpenVocabulary(path)
	if err != nil {
		t.Fatal(err)
	}
	s := reopened.ExportSnapshot()
	if len(s.Terms) != 5 || s.Terms["爬山"].Count != 5 || s.Terms["ai助手"].Count != 2 || !s.Terms["好友"].Pinned || !s.Terms["屏蔽"].Blocked || s.Corrections["爬杉"].To != "登山" {
		t.Fatalf("%+v", s)
	}
}
