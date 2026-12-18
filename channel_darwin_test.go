//go:build darwin && !ios

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
	cloudsync "github.com/ybbapp/mypeless/internal/sync"
)

func TestBetaDesktopIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MYPELESS_DB_PATH", "")
	t.Setenv("MYPELESS_SYNC_DIR", "")
	set := func(target *string, value string) {
		old := *target
		t.Cleanup(func() { *target = old })
		*target = value
	}
	set(&buildinfo.Channel, "beta")
	set(&buildinfo.AppName, "Mypeless Beta")
	set(&buildinfo.DataDirName, "Mypeless Beta")
	set(&buildinfo.BundleID, "dev.ybbapp.mypeless.beta")
	set(&buildinfo.ProfileDirName, ".mypeless-beta")
	dir := filepath.Join(home, "Library/Application Support/Mypeless Beta")
	db, err := buildinfo.DefaultDBPath()
	if err != nil || db != filepath.Join(dir, "mypeless.db") {
		t.Fatalf("database: %s %v", db, err)
	}
	store, err := storage.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.AudioDir() != filepath.Join(dir, "audio") {
		t.Fatal(store.AudioDir())
	}
	settings, err := store.LoadSettings(t.Context())
	if err != nil || settings.OpenAtLogin || settings.GlobalDictation != domain.IntentLater || settings.Sync.Enabled || settings.STT.EffectiveOMLXMode() != domain.OMLXModeExternal {
		t.Fatalf("unexpected beta defaults: %+v %v", settings, err)
	}
	settings.GlobalDictation = domain.IntentEnabled
	if err := store.SaveSettings(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	saved, err := store.LoadSettings(t.Context())
	if err != nil || saved.GlobalDictation != domain.IntentEnabled {
		t.Fatal("shortcut opt-in lost", err)
	}
	fs := cloudsync.NewFS("")
	if fs.RootPath() != "" {
		t.Fatal(fs.RootPath())
	}
	t.Setenv("MYPELESS_SYNC_DIR", dir)
	if fs.RootPath() != dir {
		t.Fatal(fs.RootPath())
	}
	label, err := loginAgentPath()
	if err != nil || label != filepath.Join(home, "Library/LaunchAgents/dev.ybbapp.mypeless.beta.plist") {
		t.Fatal(label, err)
	}
	if path := agentcli.NewManager().Runner().HistoryPath; path != filepath.Join(dir, "agent-maintenance-history.json") {
		t.Fatal(path)
	}
	if path := (&stt.OMLXManager{}).ManagedLogPath(); path != filepath.Join(dir, "omlx/logs/mypeless-managed.log") {
		t.Fatal(path)
	}
	rules := profile.NewStore("")
	if err := rules.EnsureInitialized("", nil, nil); err != nil {
		t.Fatal(err)
	}
	guide, err := os.ReadFile(filepath.Join(home, ".mypeless-beta/AGENTS.md"))
	if err != nil || !strings.Contains(string(guide), "Mypeless Beta.app/Contents/MacOS/Mypeless Beta") || strings.Contains(string(guide), "Support/Mypeless/") || !strings.Contains(rules.AgentMaintenancePrompt(domain.LanguageEnglish), "~/.mypeless-beta/") {
		t.Fatal("incorrect maintenance paths", err)
	}
}
