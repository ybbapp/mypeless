package sync

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
)

func mirror(test *testing.T, from, to *Engine) {
	test.Helper()
	ctx := test.Context()
	files, err := from.transport.List(ctx)
	must(test, err)
	for _, path := range files {
		data, err := from.transport.Read(ctx, path)
		must(test, err)
		other, err := to.transport.Read(ctx, path)
		if errors.Is(err, os.ErrNotExist) {
			must(test, to.transport.Publish(ctx, path, data))
			continue
		}
		must(test, err)
		if !bytes.Equal(data, other) {
			test.Fatalf("conflicting file %s", path)
		}
	}
}

func mergeRound(test *testing.T, left, right *Engine) {
	test.Helper()
	mirror(test, left, right)
	mirror(test, right, left)
	cycle(test, left, right)
}

func infoOf(test *testing.T, device *Engine) storage.SyncInfo {
	test.Helper()
	info, err := device.store.SyncInfo(test.Context())
	must(test, err)
	return info
}

func TestIsolatedFirstLaunchMerge(test *testing.T) {
	ctx := test.Context()
	left, right := mac(test, test.TempDir()), mac(test, test.TempDir())
	first, second := config(test, left), config(test, right)
	first.Theme = domain.ThemeDark
	second.Language = domain.LanguageChinese
	must(test, left.store.SaveSettings(ctx, first))
	must(test, right.store.SaveSettings(ctx, second))
	record(test, left, "left")
	record(test, right, "right")
	for _, device := range []*Engine{left, right} {
		_, err := device.store.SaveScene(ctx, domain.Scene{Name: "custom", Prompt: "prompt"})
		must(test, err)
		_, err = device.store.SaveAppStyleRule(ctx, domain.AppStyleRule{BundleID: "same", Instructions: history(test, device)[0].RawText})
		must(test, err)
	}
	cycle(test, left, right)
	originals := map[*Engine]storage.SyncInfo{left: infoOf(test, left), right: infoOf(test, right)}
	canonical := min(originals[left].Vault, originals[right].Vault)
	record(test, left, "pending left")
	record(test, right, "pending right")
	for range 2 {
		mergeRound(test, left, right)
	}
	var winner string
	for device, old := range originals {
		current := infoOf(test, device)
		settings := config(test, device)
		if current.Vault != canonical || len(history(test, device)) != 4 || settings.Theme != first.Theme || settings.Language != second.Language {
			test.Fatal(current, settings, history(test, device))
		}
		if old.Vault != canonical {
			backups, err := filepath.Glob(filepath.Join(filepath.Dir(device.store.AudioDir()), "pre-sync-*", "restore.db"))
			must(test, err)
			if len(backups) != 2 || current.Device == old.Device {
				test.Fatal("missing migration backup or writer rotation")
			}
		}
		scenes, err := device.store.ListScenes(ctx)
		must(test, err)
		custom := 0
		for _, scene := range scenes {
			if !scene.Builtin {
				custom++
			}
		}
		rules, err := device.store.ListAppStyleRules(ctx)
		must(test, err)
		if custom != 2 || len(rules) != 2 || winner != "" && winner != rules[0].Instructions {
			test.Fatal(scenes, rules)
		}
		winner = rules[0].Instructions
	}
}

func TestConcurrentPassphrases(test *testing.T) {
	for _, other := range []string{"shared", "different"} {
		test.Run(other, func(test *testing.T) {
			ctx := test.Context()
			left, right := mac(test, test.TempDir()), mac(test, test.TempDir())
			cycle(test, left)
			mirror(test, left, right)
			cycle(test, right)
			must(test, left.secrets.Set(ctx, "llm.api_key", []byte("left")))
			must(test, right.secrets.Set(ctx, "stt.openai", []byte("right")))
			must(test, left.SetSyncPassphrase(ctx, "shared"))
			must(test, right.SetSyncPassphrase(ctx, other))
			mergeRound(test, left, right)
			if other != "shared" {
				for _, device := range []*Engine{left, right} {
					candidates, err := device.store.Candidates(ctx)
					must(test, err)
					if len(candidates) != 1 || device.Snapshot().CredentialState != domain.CredentialSyncNeedsUnlock {
						test.Fatal("lost locked candidate")
					}
				}
				must(test, left.UnlockSyncSecrets(ctx, other))
				must(test, right.UnlockSyncSecrets(ctx, "shared"))
			}
			mergeRound(test, left, right)
			for _, device := range []*Engine{left, right} {
				for slot, want := range map[string]string{"llm.api_key": "left", "stt.openai": "right"} {
					value, err := device.secrets.Get(ctx, slot)
					must(test, err)
					if string(value) != want {
						test.Fatal(slot)
					}
				}
				changes, err := device.store.Credentials(ctx)
				must(test, err)
				headers, err := filepath.Glob(filepath.Join(device.transport.RootPath(), "v1/crypto/*.json"))
				must(test, err)
				if len(headers) != 2 || device.Snapshot().CredentialState != domain.CredentialSyncUnlocked {
					test.Fatal(headers)
				}
				for _, change := range changes {
					if change.KeyID+".json" != filepath.Base(headers[0]) {
						test.Fatal("noncanonical credential")
					}
				}
			}
		})
	}
}

func TestLockedCredentialCandidates(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	for _, slot := range []string{"stt.openai", "stt.aliyun", "llm.api_key"} {
		must(test, left.secrets.Set(ctx, slot, []byte("remote")))
	}
	must(test, right.secrets.Set(ctx, "stt.openai", []byte("existing")))
	must(test, left.SetSyncPassphrase(ctx, "pass"))
	cycle(test, right)
	pending, err := right.store.Candidates(ctx)
	must(test, err)
	if len(pending) != 3 {
		test.Fatal(len(pending))
	}
	bad := pending[0]
	bad.Key = "llm.api_key"
	bad.Counter += 500
	bad.Data, _ = json.Marshal(make([]byte, 50))
	_, err = right.store.Receive(ctx, uuid.NewString(), 1, "invalid", bad, false)
	must(test, err)
	if !errors.Is(right.UnlockSyncSecrets(ctx, "pass"), ErrInvalid) {
		test.Fatal("bad ciphertext not isolated")
	}
	for slot, want := range map[string]string{"stt.openai": "existing", "stt.aliyun": "remote", "llm.api_key": "remote"} {
		value, err := right.secrets.Get(ctx, slot)
		must(test, err)
		if string(value) != want {
			test.Fatal(slot)
		}
	}
	changes, err := right.store.Credentials(ctx)
	must(test, err)
	if changes[bad.Key].Stamp >= bad.Order() {
		test.Fatal("forged version advanced")
	}
	for _, slot := range []string{"sync.vault_key", "phonemic.machine_secret", "llm.other", "stt.unregistered"} {
		if storage.CredentialName.MatchString(slot) {
			test.Fatal(slot)
		}
	}
}

func TestMissingCryptoHeader(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	must(test, left.secrets.Set(ctx, "llm.api_key", []byte("sample")))
	must(test, left.SetSyncPassphrase(ctx, "pass"))
	paths, err := filepath.Glob(filepath.Join(root, "v1/crypto/*.json"))
	must(test, err)
	must(test, os.Rename(paths[0], filepath.Join(root, "waiting")))
	if !errors.Is(right.SetSyncPassphrase(ctx, "new"), ErrDownloading) {
		test.Fatal("created a replacement header")
	}
	files, err := os.ReadDir(filepath.Dir(paths[0]))
	must(test, err)
	if len(files) != 0 {
		test.Fatal(files)
	}
}

func TestLocalClearCannotEscape(test *testing.T) {
	for _, mode := range []string{"before-join", "paused", "paused-after-join"} {
		test.Run(mode, func(test *testing.T) {
			ctx := test.Context()
			root := test.TempDir()
			left, right := mac(test, root), mac(test, root)
			cycle(test, left)
			if mode == "paused-after-join" {
				cycle(test, right)
			}
			record(test, left, "keep")
			cycle(test, left)
			next := config(test, right)
			next.Sync.Enabled = mode == "before-join"
			must(test, right.store.SaveSettings(ctx, next))
			must(test, right.store.ClearHistory(ctx))
			record(test, right, "local")
			must(test, right.store.ClearHistory(ctx))
			next.Sync.Enabled = true
			must(test, right.store.SaveSettings(ctx, next))
			cycle(test, right, left, right)
			for _, device := range []*Engine{left, right} {
				if rows := history(test, device); len(rows) != 1 || rows[0].RawText != "keep" {
					test.Fatal(rows)
				}
			}
		})
	}
}

func TestRedactedOutboxAndConcurrentClear(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	cycle(test, left, right)
	deleted := record(test, left, "never-upload-delete")
	must(test, left.store.DeleteHistory(ctx, deleted.ID))
	cycle(test, left)
	record(test, left, "never-upload-clear")
	must(test, left.store.ClearHistory(ctx))
	must(test, right.store.ClearHistory(ctx))
	record(test, left, "new-left")
	record(test, right, "new-right")
	cycle(test, left, right, left)
	for _, device := range []*Engine{left, right} {
		if len(history(test, device)) != 2 {
			test.Fatal(history(test, device))
		}
	}
	paths, err := left.transport.List(ctx)
	must(test, err)
	noops := 0
	for _, path := range paths {
		if !strings.HasSuffix(path, ".gz") {
			continue
		}
		data, err := left.transport.Read(ctx, path)
		must(test, err)
		reader, err := gzip.NewReader(bytes.NewReader(data))
		must(test, err)
		raw, err := io.ReadAll(reader)
		must(test, err)
		must(test, reader.Close())
		if bytes.Contains(raw, []byte("never-upload")) {
			test.Fatal(path)
		}
		if bytes.Contains(raw, []byte(`"noop"`)) {
			noops++
		}
	}
	if noops != 2 {
		test.Fatal(noops)
	}
}

func TestDelayedBaselineAfterOnboarding(test *testing.T) {
	ctx := test.Context()
	left, right := mac(test, test.TempDir()), mac(test, test.TempDir())
	settings := config(test, left)
	settings.STT = domain.STTConfig{Provider: domain.STTDeepgram, Language: "fr"}
	must(test, left.store.SaveSettings(ctx, settings))
	cycle(test, left)
	declaration := vaultDir + infoOf(test, left).Vault + ".json"
	data, err := left.transport.Read(ctx, declaration)
	must(test, err)
	must(test, right.transport.Publish(ctx, declaration, data))
	cycle(test, right)
	ctrl := pipeline.NewController(pipeline.Deps{Store: right.store}, pipeline.WithSyncEngine(right))
	base := ctrl.Snapshot().Settings
	draft := base
	draft.OnboardingComplete = true
	must(test, ctrl.UpdateSettingsDraft(ctx, base, draft))
	mergeRound(test, left, right)
	mergeRound(test, left, right)
	for _, device := range []*Engine{left, right} {
		if !reflect.DeepEqual(config(test, device).STT, settings.STT) {
			test.Fatal(config(test, device).STT)
		}
	}
}
