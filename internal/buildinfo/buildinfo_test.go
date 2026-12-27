package buildinfo

import (
	"testing"
	"time"
)

func saveBuildVars(t *testing.T) {
	t.Helper()
	origMode, origTime, origVer, origCommit := BuildMode, BuildTime, Version, GitCommit
	t.Cleanup(func() {
		BuildMode, BuildTime, Version, GitCommit = origMode, origTime, origVer, origCommit
	})
}

func TestBuildModeHelpers(t *testing.T) {
	saveBuildVars(t)
	if !IsDebug() || IsRelease() {
		t.Fatalf("default mode should be debug, got %q", BuildMode)
	}
	BuildMode = "release"
	if IsDebug() || !IsRelease() {
		t.Fatalf("expected release mode for %q", BuildMode)
	}
	BuildMode = " RELEASE "
	if IsDebug() || !IsRelease() {
		t.Fatalf("expected release mode for %q", BuildMode)
	}
	BuildMode = "debug"
	if !IsDebug() || IsRelease() {
		t.Fatalf("expected debug mode for %q", BuildMode)
	}
	BuildMode = ""
	if !IsDebug() || IsRelease() {
		t.Fatalf("empty BuildMode should safely default to debug")
	}
}

func TestBuildTimeLayout(t *testing.T) {
	ts := time.Date(2026, 12, 27, 17, 43, 0, 0, time.UTC)
	if got := ts.Format(BuildTimeLayout); got != "261227-1743" {
		t.Fatalf("BuildTimeLayout formatted %q, want 261227-1743", got)
	}
}

func TestResolveVersion(t *testing.T) {
	saveBuildVars(t)
	Version = ""
	if got := ResolveVersion("", "0.3.104", "0.3.100"); got != "0.3.104" {
		t.Fatalf("ResolveVersion fallback = %q, want 0.3.104", got)
	}
	Version = "0.3.105"
	if got := ResolveVersion("0.3.104"); got != "0.3.105" {
		t.Fatalf("ResolveVersion injected = %q, want 0.3.105", got)
	}
}

func TestFormatDebugMemoryMB(t *testing.T) {
	cases := []struct {
		mb   int
		want string
	}{
		{-10, ""},
		{0, ""},
		{620, "620M"},
		{1023, "1023M"},
		{1024, "1.0G"},
		{1434, "1.4G"},
		{1454, "1.4G"},
		{2048, "2.0G"},
	}
	for _, tc := range cases {
		if got := FormatDebugMemoryMB(tc.mb); got != tc.want {
			t.Errorf("FormatDebugMemoryMB(%d) = %q, want %q", tc.mb, got, tc.want)
		}
	}
}

func TestFormatDebugFooter(t *testing.T) {
	saveBuildVars(t)
	BuildTime = "261227-1743"
	Version = "0.3.104"

	if got := FormatDebugFooter("Qwen3-ASR-1.7B-4bit", 1454, 142, "v0.3.104"); got != "Qwen3-ASR 1.7B · 1.4G · 142ms · 0.3.104 · 261227-1743" {
		t.Fatalf("full footer = %q", got)
	}
	if got := FormatDebugFooter("WhisperKit", 620, 165, "0.3.104"); got != "WhisperKit · 620M · 165ms · 0.3.104 · 261227-1743" {
		t.Fatalf("MB footer = %q", got)
	}
	if got := FormatDebugFooter("Qwen3-ASR-1.7B-4bit", 0, 0, "0.3.104"); got != "Qwen3-ASR 1.7B · 0.3.104 · 261227-1743" {
		t.Fatalf("model-only degrade = %q", got)
	}
	if got := FormatDebugFooter("", 0, 0, ""); got != "0.3.104 · 261227-1743" {
		t.Fatalf("no-inference degrade = %q", got)
	}
	BuildTime = ""
	if got := FormatDebugFooter("", 0, 0, "0.3.104"); got != "0.3.104" {
		t.Fatalf("no-build-time degrade = %q", got)
	}
}
