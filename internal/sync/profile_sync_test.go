package sync

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

func attachProfile(test *testing.T, device *Engine) (*profile.Store, *stt.Vocabulary) {
	test.Helper()
	store := profile.NewStore(test.TempDir())
	words, err := stt.OpenVocabulary(filepath.Join(test.TempDir(), "words.json"))
	must(test, err)
	must(test, store.EnsureInitialized("default", words, nil))
	device.SetProfile(store)
	return store, words
}

func profileText(test *testing.T, store *profile.Store, rel string) string {
	test.Helper()
	data, err := os.ReadFile(filepath.Join(store.Dir(), rel))
	must(test, err)
	return string(data)
}

func TestProfileEncryptedRoundTrip(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	first, _ := attachProfile(test, left)
	second, words := attachProfile(test, right)
	files := map[string]string{
		"polish.md":        "private-marker\n第二行\n",
		"vocabulary.md":    "## 固定词表\n- NewWord\n",
		"scenes/wechat.md": "---\nscene: social_reply\n---\n微信规则\n",
	}
	for rel, body := range files {
		must(test, os.WriteFile(filepath.Join(first.Dir(), rel), []byte(body), 0600))
	}
	must(test, os.WriteFile(filepath.Join(second.Dir(), "AGENTS.md"), []byte("local guide"), 0600))
	must(test, os.WriteFile(filepath.Join(second.Dir(), "scenes/local.md"), []byte("local scene"), 0600))
	cycle(test, left)
	must(test, left.SetSyncPassphrase(ctx, "shared"))
	cycle(test, right)
	if profileText(test, second, "polish.md") != "default" {
		test.Fatal("received while locked")
	}
	paths, err := left.transport.List(ctx)
	must(test, err)
	for _, path := range paths {
		data, err := left.transport.Read(ctx, path)
		must(test, err)
		if strings.HasSuffix(path, ".gz") {
			reader, err := gzip.NewReader(bytes.NewReader(data))
			must(test, err)
			data, err = io.ReadAll(reader)
			must(test, err)
			must(test, reader.Close())
		}
		for _, marker := range []string{"private-marker", "NewWord", "wechat.md", "微信规则", "AGENTS.md"} {
			if bytes.Contains(data, []byte(marker)) {
				test.Fatalf("plaintext %q in %s", marker, path)
			}
		}
	}
	must(test, right.UnlockSyncSecrets(ctx, "shared"))
	if !slices.Contains(words.Hints(domain.ActiveAppContext{}), "NewWord") {
		test.Fatal("vocabulary not reloaded")
	}
	for rel, body := range files {
		if profileText(test, second, rel) != body {
			test.Fatal(rel)
		}
	}
	if profileText(test, second, "AGENTS.md") != "local guide" {
		test.Fatal("guide overwritten")
	}
	must(test, os.WriteFile(filepath.Join(second.Dir(), "polish.md"), []byte("updated"), 0600))
	must(test, os.Remove(filepath.Join(second.Dir(), "scenes/wechat.md")))
	cycle(test, right, left, right)
	if profileText(test, first, "polish.md") != "updated" || profileText(test, first, "scenes/local.md") != "local scene" || profileText(test, first, "AGENTS.md") == "local guide" {
		test.Fatal("reverse sync failed")
	}
	if _, err := os.Stat(filepath.Join(first.Dir(), "scenes/wechat.md")); !errors.Is(err, os.ErrNotExist) {
		test.Fatal("scene not deleted", err)
	}
	before := infoOf(test, left).Seq
	cycle(test, left)
	if infoOf(test, left).Seq != before {
		test.Fatal("remote changes echoed back")
	}
}

func TestProfileConcurrentUpdates(test *testing.T) {
	ctx := test.Context()
	left, right := mac(test, test.TempDir()), mac(test, test.TempDir())
	first, _ := attachProfile(test, left)
	second, _ := attachProfile(test, right)
	must(test, left.SetSyncPassphrase(ctx, "shared"))
	mirror(test, left, right)
	must(test, right.UnlockSyncSecrets(ctx, "shared"))
	mergeRound(test, left, right)
	must(test, os.WriteFile(filepath.Join(first.Dir(), "polish.md"), []byte("left"), 0600))
	must(test, os.WriteFile(filepath.Join(second.Dir(), "polish.md"), []byte("right"), 0600))
	cycle(test, left, right)
	want := "left"
	if infoOf(test, right).Device > infoOf(test, left).Device {
		want = "right"
	}
	mergeRound(test, right, left)
	for _, store := range []*profile.Store{first, second} {
		if got := profileText(test, store, "polish.md"); got != want {
			test.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestProfileValidation(test *testing.T) {
	ctx := test.Context()
	device := mac(test, test.TempDir())
	store, _ := attachProfile(test, device)
	for _, rel := range []string{"../evil.md", "AGENTS.md", "/tmp/x.md", "scenes/../evil.md", "scenes/.md", "scenes/.hide.md", `scenes/a\b.md`, "scenes/a/b.md", "polish.md"} {
		data := []byte("x")
		if rel == "polish.md" {
			data = bytes.Repeat(data, (64<<10)+1)
		}
		if store.ApplySyncedFile(rel, data) == nil || store.DeleteSyncedFile(rel) == nil {
			test.Fatal(rel)
		}
		raw, err := json.Marshal(map[string]string{"content": string(data)})
		must(test, err)
		event := storage.Event{Kind: "profile_put", Key: rel, Data: raw, Counter: 1, Device: "remote"}
		if _, err = device.store.Receive(ctx, "remote", 1, "hash", event, false); !errors.Is(err, ErrInvalid) {
			test.Fatalf("accepted %q: %v", rel, err)
		}
	}
	link := "scenes/link.md"
	must(test, os.Symlink(filepath.Join(store.Dir(), "polish.md"), filepath.Join(store.Dir(), link)))
	if _, err := store.SyncableFiles(); err == nil || store.ApplySyncedFile(link, nil) == nil || store.DeleteSyncedFile(link) == nil {
		test.Fatal("accepted symlink")
	}
}
