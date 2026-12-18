package buildinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChannelDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MYPELESS_STREAM_URL", "")
	t.Setenv("MYPELESS_DB_PATH", "")
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	check := func(beta bool, name, profile, label, port, url string) {
		t.Helper()
		db, err := DefaultDBPath()
		if err != nil || db != filepath.Join(config, name, "mypeless.db") {
			t.Fatalf("database: %q, %v", db, err)
		}
		if IsBeta() != beta || AppName != name || LaunchAgentLabel() != label || DefaultStreamURL() != url || OMLXDefaultPort != port {
			t.Fatalf("unexpected channel: %s %s %s %s %s", Channel, AppName, LaunchAgentLabel(), DefaultStreamURL(), OMLXDefaultPort)
		}
		if DefaultProfileDir() != filepath.Join(home, profile) || DefaultOMLXDir(home) != filepath.Join(home, "Library", "Application Support", name, "omlx") {
			t.Fatalf("directories: %q %q", DefaultProfileDir(), DefaultOMLXDir(home))
		}
	}
	if Channel != "stable" {
		t.Fatal(Channel)
	}
	check(false, "Mypeless", ".mypeless", "dev.ybbapp.mypeless", "18765", "https://mypeless.ybbapp.com")
	set := func(target *string, value string) {
		old := *target
		t.Cleanup(func() { *target = old })
		*target = value
	}
	set(&Channel, "beta")
	set(&AppName, "Mypeless Beta")
	set(&DataDirName, AppName)
	set(&ProfileDirName, ".mypeless-beta")
	set(&BundleID, "dev.ybbapp.mypeless.beta")
	set(&OMLXDefaultPort, "18766")
	set(&StreamURL, "https://mypeless-beta.ybbapp.com")
	check(true, "Mypeless Beta", ".mypeless-beta", "dev.ybbapp.mypeless.beta", "18766", "https://mypeless-beta.ybbapp.com")
	t.Setenv("MYPELESS_STREAM_URL", "http://localhost:9999")
	t.Setenv("MYPELESS_DB_PATH", "custom.db")
	if db, err := DefaultDBPath(); err != nil || db != "custom.db" || DefaultStreamURL() != "http://localhost:9999" {
		t.Fatalf("overrides: %s %v %s", db, err, DefaultStreamURL())
	}
}
