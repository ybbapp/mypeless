package profile

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/profile/syncpath"
)

func TestMaintenanceCycleDedup(t *testing.T) {
	now := time.Date(2026, 12, 17, 22, 5, 0, 0, time.UTC)
	peer := MaintenanceStamp{LastMaintainedAt: now.Add(-30 * time.Minute), LastMaintainedBy: "other-mac"}
	if !peer.Covers("daily", now) || !peer.Covers("", now) {
		t.Fatal("recent peer run should cover the daily cycle")
	}
	if peer.Covers("daily", now.Add(25*time.Hour)) {
		t.Fatal("daily cycle should reopen after 24h")
	}
	if !peer.Covers("every_3_days", now.Add(70*time.Hour)) || peer.Covers("every_3_days", now.Add(73*time.Hour)) {
		t.Fatal("3-day window")
	}
	week := MaintenanceStamp{LastMaintainedAt: now.Add(-6 * 24 * time.Hour), LastMaintainedBy: "studio"}
	if !week.Covers("weekly", now) || week.Covers("weekly", now.Add(2*24*time.Hour)) {
		t.Fatal("weekly window")
	}
	if (MaintenanceStamp{}).Covers("daily", now) {
		t.Fatal("missing stamp must not skip")
	}
	if peer.Covers("daily", time.Time{}) {
		t.Fatal("zero now")
	}
	skewed := MaintenanceStamp{LastMaintainedAt: now.Add(30 * time.Minute), LastMaintainedBy: "other-mac"}
	if !skewed.Covers("daily", now) {
		t.Fatal("small clock skew should still count as covered")
	}
	if (MaintenanceStamp{LastMaintainedAt: now.Add(2 * time.Hour)}).Covers("daily", now) {
		t.Fatal("far-future stamp is not a completed cycle")
	}
}

func TestMaintenanceStampSyncRoundTrip(t *testing.T) {
	store := NewStore(t.TempDir())
	at := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	check(t, store.RecordMaintenance(at, "mac-a"))
	check(t, store.RecordAgentPreference("codex"))
	stamp, err := store.MaintenanceStamp()
	check(t, err)
	if !stamp.LastMaintainedAt.Equal(at) || stamp.LastMaintainedBy != "mac-a" || stamp.PreferredAgent != "codex" {
		t.Fatal(stamp)
	}
	files, err := store.SyncableFiles()
	check(t, err)
	raw := files[syncpath.MaintenanceState]
	if len(raw) == 0 || files["polish.md"] != nil && len(files["polish.md"]) == 0 {
		t.Fatal("stamp must be syncable")
	}
	other := NewStore(t.TempDir())
	check(t, other.ApplySyncedFile(syncpath.MaintenanceState, raw))
	got, err := other.MaintenanceStamp()
	check(t, err)
	if !got.LastMaintainedAt.Equal(at) || got.LastMaintainedBy != "mac-a" || got.PreferredAgent != "codex" {
		t.Fatal(got)
	}
	if !got.Covers("daily", at.Add(time.Hour)) {
		t.Fatal("synced stamp should skip the peer cycle")
	}
	info, err := os.Stat(filepath.Join(store.Dir(), syncpath.MaintenanceState))
	check(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	check(t, store.RecordAgentPreference("auto"))
	stamp, err = store.MaintenanceStamp()
	check(t, err)
	if stamp.PreferredAgent != "codex" || stamp.LastMaintainedBy != "mac-a" {
		t.Fatal("auto must not wipe the stamp")
	}
}
