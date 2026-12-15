package profile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
	"github.com/ybbapp/mypeless/internal/stt"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	check(t, err)
	return string(data)
}

func TestMigration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := NewStore("")
	if store.Dir() != filepath.Join(home, ".mypeless") {
		t.Fatal(store.Dir())
	}
	path := filepath.Join(home, "vocabulary.json")
	words, err := stt.OpenVocabulary(path)
	check(t, err)
	check(t, words.SetWord("MyGo", true))
	check(t, words.SetWord("Noise", false))
	check(t, words.SetCorrection("剪切吧", "剪贴板", true))
	words, err = stt.OpenVocabulary(path)
	check(t, err)
	legacy := []domain.AppStyleRule{{ID: 7, AppName: "MailBox", SceneID: "email", Instructions: "legacy style", Enabled: true}}
	check(t, store.EnsureInitialized("legacy polish", words, legacy))
	summary := store.Summary()
	if len(summary.SceneFiles) != 5 || summary.PinnedCount != 1 || summary.BlockedCount != 1 || summary.CorrectionCount != 1 || summary.LearnedCount != 1 || !summary.PolishActive {
		t.Fatal(summary)
	}
	_, inst, source := store.ResolvePolish(domain.ActiveAppContext{AppName: "mailbox"}, "", nil, nil, true)
	if inst != "legacy polish\n\nlegacy style" || source != "scenes/mailbox-7.md" {
		t.Fatal(inst, source)
	}
	for _, name := range []string{"AGENTS.md", "polish.md", "vocabulary.md", source, "scenes/email.md"} {
		path := filepath.Join(store.Dir(), name)
		if read(t, path) == "" {
			t.Fatal(name)
		}
		check(t, os.WriteFile(path, []byte("edited"), 0600))
		check(t, store.EnsureInitialized("replacement", words, legacy))
		if read(t, path) != "edited" {
			t.Fatal(name)
		}
	}
}

func TestVocabularyReload(t *testing.T) {
	store := NewStore(t.TempDir())
	words, err := stt.OpenVocabulary(filepath.Join(store.Dir(), "words.json"))
	check(t, err)
	check(t, store.EnsureInitialized("", words, nil))
	path := filepath.Join(store.Dir(), "vocabulary.md")
	text := `# 标题
<!-- keep -->
## 固定词表
- MyWord
说明文字
## 纠错映射
- 甲 -> 乙
- 丙 → 丁
- 戊 => 己
## 屏蔽词
- GitHub
## 自动学习
- OldTerm
`
	check(t, os.WriteFile(path, []byte(text), 0600))
	summary, err := store.Reload()
	check(t, err)
	if summary.CorrectionCount != 3 || summary.LearnedCount != 1 || summary.BlockedCount != 1 || summary.PinnedCount != 1 || !store.Summary().LoadedAt.Equal(summary.LoadedAt) {
		t.Fatal(summary)
	}
	hints := words.Hints(domain.ActiveAppContext{})
	if !slices.Contains(hints, "MyWord") || !slices.Contains(hints, "乙") || slices.Contains(hints, "GitHub") || words.ApplyCorrections("甲丙戊") != "乙丁己" {
		t.Fatal(hints)
	}
	check(t, os.WriteFile(path, []byte(strings.ReplaceAll(text, "MyWord", "NewOne")), 0600))
	stamp := time.Now().Add(time.Second)
	check(t, os.Chtimes(path, stamp, stamp))
	check(t, words.SyncFromMarkdown())
	hints = words.Hints(domain.ActiveAppContext{})
	if slices.Contains(hints, "MyWord") || !slices.Contains(hints, "NewOne") {
		t.Fatal(hints)
	}
	check(t, words.SetWord("NewOne", false))
	check(t, words.SetWord("Pinned", true))
	check(t, words.Learn("", "OpenAI"))
	updated := read(t, path)
	for _, part := range []string{"# 标题", "<!-- keep -->", "说明文字", "- Pinned", "- OpenAI", "- 丙 → 丁"} {
		if !strings.Contains(updated, part) {
			t.Fatal(updated)
		}
	}
	if summary := store.Summary(); summary.BlockedCount != 2 || summary.LearnedCount != 2 {
		t.Fatal(summary)
	}
}

func TestRouting(t *testing.T) {
	store := NewStore(t.TempDir())
	check(t, store.EnsureInitialized("global", nil, nil))
	for name, text := range map[string]string{
		"a": "apps: [COM.Test, Other]\nscene: email\ninherit_global: false",
		"b": "apps: com.test",
		"c": "apps:\n  - Test\npriority: 20",
		"d": "titles: [GitHub, 飞书文档]\npriority: 100",
		"e": "apps: Test\npriority: 21",
	} {
		check(t, os.WriteFile(filepath.Join(store.Dir(), "scenes", name+".md"), []byte("---\n"+text+"\n---\n"+name), 0600))
	}
	for _, test := range []struct{ bundle, app, title, source, inst string }{
		{"com.test", "TEST", "github", "scenes/a.md", "a"},
		{"", "test", "github", "scenes/e.md", "global\n\ne"},
		{"", "Xcode", "my GitHub page", "scenes/d.md", "global\n\nd"},
		{"", "Xcode", "", "scenes/code_comment.md", "global\n\n保留代码标识符和路径。"},
		{"", "Unknown", "", "polish.md", "global"},
	} {
		scene, inst, source := store.ResolvePolish(domain.ActiveAppContext{BundleID: test.bundle, AppName: test.app, WindowTitle: test.title}, "", scenes.Builtins(), nil, true)
		if source != test.source || inst != test.inst || test.bundle != "" && scene.Kind != domain.SceneEmail {
			t.Fatal(scene.ID, inst, source)
		}
	}
}
