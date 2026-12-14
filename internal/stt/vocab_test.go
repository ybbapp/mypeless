package stt

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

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
