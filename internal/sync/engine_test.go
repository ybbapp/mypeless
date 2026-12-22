package sync

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
)

func must(test *testing.T, err error) {
	test.Helper()
	if err != nil {
		test.Fatal(err)
	}
}
func mac(test *testing.T, root string) *Engine {
	store, err := storage.NewSQLiteStore(filepath.Join(test.TempDir(), "local.db"))
	must(test, err)
	test.Cleanup(func() { store.Close() })
	return NewEngine(store, NewFS(root), native.NewMemorySecretStore())
}
func cycle(test *testing.T, devices ...*Engine) {
	test.Helper()
	for _, device := range devices {
		must(test, device.TriggerSyncNow(test.Context()))
	}
}
func config(test *testing.T, device *Engine) domain.Settings {
	settings, err := device.store.LoadSettings(test.Context())
	must(test, err)
	return settings
}
func history(test *testing.T, device *Engine) []domain.HistoryEntry {
	page, err := device.store.SearchHistory(test.Context(), domain.HistoryQuery{})
	must(test, err)
	return page.Entries
}
func record(test *testing.T, device *Engine, text string) domain.HistoryEntry {
	entry, err := device.store.CreateHistory(test.Context(), domain.HistoryEntry{RawText: text, AudioPath: "local.m4a"})
	must(test, err)
	return entry
}

func TestFirstJoinAndConcurrentSettings(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	settings := config(test, left)
	settings.Theme = domain.ThemeDark
	settings.Language = domain.LanguageChinese
	settings.AudioDeviceID = "local"
	settings.OpenAtLogin = true
	settings.LLM = domain.LLMConfig{BaseURL: "http://127.0.0.1:11434", CachedModel: "local"}
	must(test, left.store.SaveSettings(ctx, settings))
	record(test, left, "first")
	cycle(test, left, right, left)
	remote := config(test, right)
	if remote.Theme != settings.Theme || remote.Language != settings.Language || remote.AudioDeviceID != "" || remote.OpenAtLogin || !reflect.DeepEqual(remote.LLM, domain.LLMConfig{}) {
		test.Fatal(remote)
	}
	if entries := history(test, right); len(entries) != 1 || entries[0].AudioPath != "" {
		test.Fatal(entries)
	}
	settings.AutoPolish = true
	remote.ProtectClipboard = false
	must(test, left.store.SaveSettings(ctx, settings))
	must(test, right.store.SaveSettings(ctx, remote))
	cycle(test, right, left, right)
	for _, device := range []*Engine{left, right} {
		got := config(test, device)
		if !got.AutoPolish || got.ProtectClipboard {
			test.Fatal(got)
		}
	}
	settings = config(test, left)
	remote = config(test, right)
	settings.Theme = domain.ThemeLight
	remote.Theme = domain.ThemeSystem
	must(test, left.store.SaveSettings(ctx, settings))
	must(test, right.store.SaveSettings(ctx, remote))
	cycle(test, left, right, left)
	if config(test, left).Theme != config(test, right).Theme {
		test.Fatal("diverged")
	}
}

func TestUnionScenesRulesAndClear(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	for _, device := range []*Engine{left, right} {
		record(test, device, "old")
		_, err := device.store.SaveScene(ctx, domain.Scene{Name: "Custom", Prompt: "prompt"})
		must(test, err)
		_, err = device.store.SaveAppStyleRule(ctx, domain.AppStyleRule{AppName: "App"})
		must(test, err)
	}
	cycle(test, left, right, left)
	for _, device := range []*Engine{left, right} {
		scenes, err := device.store.ListScenes(ctx)
		must(test, err)
		count := 0
		for _, scene := range scenes {
			if !scene.Builtin {
				count++
			}
		}
		rules, err := device.store.ListAppStyleRules(ctx)
		must(test, err)
		if count != 2 || len(rules) != 2 || len(history(test, device)) != 2 {
			test.Fatal("union failed")
		}
		backups, err := filepath.Glob(filepath.Join(filepath.Dir(device.store.AudioDir()), "pre-sync-*", "restore.db"))
		must(test, err)
		if len(backups) != 1 {
			test.Fatal(backups)
		}
	}
	record(test, right, "offline one")
	record(test, right, "offline two")
	must(test, left.store.ClearHistory(ctx))
	cycle(test, left, right, left)
	for _, device := range []*Engine{left, right} {
		if len(history(test, device)) != 0 {
			test.Fatal("resurrected")
		}
	}
	record(test, right, "new")
	cycle(test, right, left, right)
	for _, device := range []*Engine{left, right, mac(test, root)} {
		cycle(test, device)
		entries := history(test, device)
		if len(entries) != 1 || entries[0].RawText != "new" {
			test.Fatal(entries)
		}
	}
}

func TestSparseDeliveryDeletionAndRetention(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	cycle(test, left, right)
	for index := range 9 {
		record(test, left, strings.Repeat("x", index+1))
	}
	cycle(test, left)
	paths, err := filepath.Glob(filepath.Join(root, "v1/devices/*/8-8-*"))
	must(test, err)
	if len(paths) != 1 {
		test.Fatal(paths)
	}
	path := paths[0]
	hidden := filepath.Join(root, "hidden")
	must(test, os.Rename(path, hidden))
	cycle(test, right, right)
	if len(history(test, right)) != 8 {
		test.Fatal("sparse failed")
	}
	must(test, os.Rename(hidden, path))
	cycle(test, right, right)
	if len(history(test, right)) != 9 {
		test.Fatal("gap skipped")
	}
	entry := history(test, right)[0]
	entry.RawText = "edited"
	_, err = right.store.UpdateHistory(ctx, entry)
	must(test, err)
	must(test, left.store.DeleteHistory(ctx, history(test, left)[0].ID))
	cycle(test, left, right, left)
	if len(history(test, left)) != 8 || len(history(test, right)) != 8 {
		test.Fatal("tombstone failed")
	}
	_, err = left.store.PruneHistory(ctx, domain.HistoryRetention{Enabled: true, MaxEntries: 1})
	must(test, err)
	cycle(test, left, right)
	if len(history(test, left)) != 1 || len(history(test, right)) != 8 {
		test.Fatal("prune propagated")
	}
}

func TestCredentialsAndController(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	controller := func(device *Engine) *pipeline.Controller {
		return pipeline.NewController(pipeline.Deps{Store: device.store, Secrets: device.secrets, OnOpenAtLoginChanged: func(bool) error { test.Fatal("login hook"); return nil }}, pipeline.WithSyncEngine(device))
	}
	sender, receiver := controller(left), controller(right)
	must(test, sender.SetTheme(ctx, domain.ThemeDark))
	record(test, left, "text")
	for _, name := range []string{"stt.openai", "llm.api_key", "phonemic.machine_secret"} {
		must(test, sender.SetCredential(ctx, name, []byte("private-marker")))
	}
	pass := domain.RecoveryCode()
	must(test, sender.SetSyncPassphrase(ctx, pass))
	cycle(test, right)
	snapshot := receiver.Snapshot()
	if snapshot.Sync.CredentialState != domain.CredentialSyncNeedsUnlock || snapshot.Settings.Theme != domain.ThemeDark || snapshot.LibraryRevision == 0 || len(history(test, right)) != 1 {
		test.Fatal(snapshot)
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
			reader.Close()
		}
		for _, forbidden := range []string{"private-marker", "phonemic.machine_secret", pass, "local.m4a"} {
			if bytes.Contains(data, []byte(forbidden)) {
				test.Fatal(path)
			}
		}
	}
	if !errors.Is(receiver.UnlockSyncSecrets(ctx, "wrong"), ErrPassphrase) {
		test.Fatal("bad password accepted")
	}
	if ok, _ := receiver.HasCredential(ctx, "stt.openai"); ok {
		test.Fatal("unlocked")
	}
	must(test, receiver.UnlockSyncSecrets(ctx, pass))
	for _, name := range []string{"stt.openai", "llm.api_key"} {
		value, err := right.secrets.Get(ctx, name)
		must(test, err)
		if string(value) != "private-marker" {
			test.Fatal(name)
		}
	}
	must(test, receiver.LockSyncSecrets(ctx))
	must(test, sender.DeleteCredential(ctx, "llm.api_key"))
	cycle(test, left, right)
	must(test, receiver.UnlockSyncSecrets(ctx, pass))
	if ok, _ := receiver.HasCredential(ctx, "llm.api_key"); ok {
		test.Fatal("delete not applied")
	}
}

func TestTransportBoundaries(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	device := mac(test, root)
	folder := device.transport
	must(test, os.Mkdir(filepath.Join(root, "v1"), 0700))
	placeholder := filepath.Join(root, "v1/.vault.json.icloud")
	must(test, os.WriteFile(placeholder, nil, 0600))
	record(test, device, "keep")
	if !errors.Is(device.TriggerSyncNow(ctx), ErrDownloading) || len(history(test, device)) != 1 {
		test.Fatal(device.Snapshot())
	}
	must(test, os.Remove(placeholder))
	cycle(test, device)
	files, err := folder.List(ctx)
	must(test, err)
	for _, path := range []string{"../outside", "/tmp/bad", "v1/../bad", files[0]} {
		if folder.Publish(ctx, path, nil) == nil {
			test.Fatal(path)
		}
	}
	must(test, os.Symlink(test.TempDir(), filepath.Join(root, "v1/link")))
	if folder.Publish(ctx, "v1/link/file", nil) == nil {
		test.Fatal("symlink followed")
	}
	paths, err := filepath.Glob(filepath.Join(root, "v1/devices/*/*.gz"))
	must(test, err)
	if len(paths) != 1 {
		test.Fatal(paths)
	}
	data, err := os.ReadFile(paths[0])
	must(test, err)
	info, err := device.store.SyncInfo(ctx)
	must(test, err)
	path, err := filepath.Rel(root, paths[0])
	must(test, err)
	if _, err = decode(path+"bad", info.Vault, data); err == nil {
		test.Fatal("bad hash")
	}
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	_, err = writer.Write(make([]byte, maxBytes+1))
	must(test, err)
	must(test, writer.Close())
	if _, err = decode(path, info.Vault, buf.Bytes()); !errors.Is(err, ErrInvalid) {
		test.Fatal(err)
	}
}

func TestWriterClone(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left := mac(test, root)
	cycle(test, left)
	path := filepath.Join(filepath.Dir(left.store.AudioDir()), "local.db")
	must(test, left.store.Close())
	data, err := os.ReadFile(path)
	must(test, err)
	duplicate := filepath.Join(test.TempDir(), "copy.db")
	must(test, os.WriteFile(duplicate, data, 0600))
	left.store, err = storage.NewSQLiteStore(path)
	must(test, err)
	defer left.store.Close()
	copyStore, err := storage.NewSQLiteStore(duplicate)
	must(test, err)
	defer copyStore.Close()
	right := NewEngine(copyStore, NewFS(root), native.NewMemorySecretStore())
	record(test, left, "left")
	record(test, right, "right")
	cycle(test, left, right, left)
	first, err := left.store.SyncInfo(ctx)
	must(test, err)
	second, err := right.store.SyncInfo(ctx)
	must(test, err)
	if first.Device == second.Device || len(history(test, left)) != 2 {
		test.Fatal(first, second)
	}
}

func TestRetryAfterPublishAndOptOut(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	device := mac(test, root)
	cycle(test, device)
	record(test, device, "once")
	info, err := device.store.SyncInfo(ctx)
	must(test, err)
	seq, event, err := device.store.NextEvent(ctx)
	must(test, err)
	block := Block{1, info.Vault, info.Device, seq, event}
	hash, data, err := encode(block)
	must(test, err)
	must(test, device.transport.Publish(ctx, block.path(hash), data))
	cycle(test, device)
	current, err := device.store.SyncInfo(ctx)
	must(test, err)
	if current.Device != info.Device || current.Pending != 0 || len(history(test, device)) != 1 {
		test.Fatal(current)
	}
	settings := config(test, device)
	settings.Sync.Enabled = false
	must(test, device.store.SaveSettings(ctx, settings))
	record(test, device, "paused")
	cycle(test, device)
	other := mac(test, root)
	cycle(test, other)
	if device.Snapshot().State != domain.SyncDisabled || len(history(test, other)) != 1 {
		test.Fatal("paused device uploaded")
	}
	test.Setenv("MYPELESS_DB_PATH", filepath.Join(test.TempDir(), "test.db"))
	test.Setenv("MYPELESS_SYNC_DIR", "")
	if NewFS("").RootPath() != "" {
		test.Fatal("test db using real drive")
	}
	test.Setenv("MYPELESS_SYNC_DIR", root)
	if NewFS("").RootPath() != root {
		test.Fatal("override ignored")
	}
}

func TestExplicitWinsBaselineAndLocalProfiles(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	left, right := mac(test, root), mac(test, root)
	cycle(test, left)
	settings := config(test, left)
	settings.Theme = domain.ThemeLight
	settings.LLM = domain.LLMConfig{Provider: "remote", BaseURL: "https://models.example.com", CredentialKey: "llm.api_key", CachedModel: "mac-a"}
	must(test, left.store.SaveSettings(ctx, settings))
	cycle(test, left)
	legacy := config(test, right)
	legacy.Theme = domain.ThemeDark
	legacy.LLM.CachedModel = "mac-b"
	must(test, right.store.SaveSettings(ctx, legacy))
	cycle(test, right, left)
	merged := config(test, right)
	if merged.Theme != domain.ThemeLight || merged.LLM.BaseURL != settings.LLM.BaseURL || merged.LLM.CachedModel != "" {
		test.Fatal(merged)
	}
	merged.LLM.BaseURL = "http://localhost:11434"
	must(test, right.store.SaveSettings(ctx, merged))
	cycle(test, right, left)
	if !reflect.DeepEqual(config(test, left).LLM, settings.LLM) {
		test.Fatal("loopback leaked")
	}
	original, err := left.store.GetScene(ctx, string(domain.ScenePolish))
	must(test, err)
	override := original
	override.Prompt = "override"
	_, err = left.store.SaveScene(ctx, override)
	must(test, err)
	cycle(test, left, right)
	got, err := right.store.GetScene(ctx, original.ID)
	must(test, err)
	if got.Prompt != "override" {
		test.Fatal(got)
	}
	must(test, left.store.DeleteScene(ctx, original.ID))
	cycle(test, left, right)
	got, err = right.store.GetScene(ctx, original.ID)
	must(test, err)
	if got.Prompt != original.Prompt {
		test.Fatal(got)
	}
}

func TestPhoneTrackpadSyncBetweenDevices(test *testing.T) {
	ctx := test.Context()
	root := test.TempDir()
	elo, elm := mac(test, root), mac(test, root)

	// Default on both Macs is TrackpadDragBoth.
	if got := config(test, elo).PhoneTrackpad; got.DragMode != domain.TrackpadDragBoth {
		test.Fatalf("elo default PhoneTrackpad = %+v, want both", got)
	}
	if got := config(test, elm).PhoneTrackpad; got.DragMode != domain.TrackpadDragBoth {
		test.Fatalf("elm default PhoneTrackpad = %+v, want both", got)
	}

	// Configure distinct local-only field on elm to ensure it is not clobbered.
	elmSettings := config(test, elm)
	elmSettings.AudioDeviceID = "elm-local-mic"
	must(test, elm.store.SaveSettings(ctx, elmSettings))
	cycle(test, elo, elm)

	// elo switches to three_finger -> syncs to elm via iCloud.
	eloSettings := config(test, elo)
	eloSettings.PhoneTrackpad = domain.RemoteTrackpadSettings{DragMode: domain.TrackpadDragThreeFinger}
	must(test, elo.store.SaveSettings(ctx, eloSettings))
	cycle(test, elo, elm)

	gotElm := config(test, elm)
	if gotElm.PhoneTrackpad.DragMode != domain.TrackpadDragThreeFinger || gotElm.AudioDeviceID != "elm-local-mic" {
		test.Fatalf("elm after elo update: PhoneTrackpad=%+v AudioDeviceID=%q", gotElm.PhoneTrackpad, gotElm.AudioDeviceID)
	}

	// elm switches to off -> syncs back to elo.
	gotElm.PhoneTrackpad = domain.RemoteTrackpadSettings{DragMode: domain.TrackpadDragOff}
	must(test, elm.store.SaveSettings(ctx, gotElm))
	cycle(test, elm, elo)

	if gotElo := config(test, elo).PhoneTrackpad; gotElo.DragMode != domain.TrackpadDragOff {
		test.Fatalf("elo after elm update: PhoneTrackpad=%+v, want off", gotElo)
	}

	// elo switches to double_tap -> syncs to elm.
	eloSettings = config(test, elo)
	eloSettings.PhoneTrackpad = domain.RemoteTrackpadSettings{DragMode: domain.TrackpadDragDoubleTap}
	must(test, elo.store.SaveSettings(ctx, eloSettings))
	cycle(test, elo, elm)

	if gotElm = config(test, elm); gotElm.PhoneTrackpad.DragMode != domain.TrackpadDragDoubleTap {
		test.Fatalf("elm after double_tap update: PhoneTrackpad=%+v, want double_tap", gotElm.PhoneTrackpad)
	}
}
