package buildinfo

import (
	"fmt"
	"strings"
)

// BuildTimeLayout is the Go time layout matching shell `date "+%y%m%d-%H%M"`
// (for example, "261227-1743").
const BuildTimeLayout = "060102-1504"

var (
	// BuildMode is "debug" or "release" (injected via -ldflags -X).
	// Unset builds default to "debug" so local runs retain diagnostic footers.
	BuildMode = "debug"
	// BuildTime is the local build timestamp formatted with BuildTimeLayout.
	BuildTime = ""
	// Version optionally overrides hardcoded fallback version constants.
	Version = ""
	// GitCommit is the short git commit SHA injected at build time.
	GitCommit = ""
)

// IsRelease reports whether this binary was built in release mode.
func IsRelease() bool {
	return strings.EqualFold(strings.TrimSpace(BuildMode), "release")
}

// IsDebug reports whether this binary should display debug diagnostics.
func IsDebug() bool {
	return !IsRelease()
}

// ResolveVersion returns Version when injected, otherwise the first non-empty candidate.
func ResolveVersion(candidates ...string) string {
	if v := strings.TrimSpace(Version); v != "" {
		return v
	}
	for _, c := range candidates {
		if v := strings.TrimSpace(c); v != "" {
			return v
		}
	}
	return ""
}

// FormatDebugMemoryMB formats memory usage compactly for the single-line debug footer.
// Values >= 1024 MB use one decimal gigabyte ("1.4G"); smaller values use megabytes ("620M").
func FormatDebugMemoryMB(mb int) string {
	if mb <= 0 {
		return ""
	}
	if mb >= 1024 {
		return fmt.Sprintf("%.1fG", float64(mb)/1024.0)
	}
	return fmt.Sprintf("%dM", mb)
}

// FormatDebugModelName shortens verbose Qwen3-ASR identifiers for compact footer display.
func FormatDebugModelName(model string) string {
	name := strings.TrimSpace(model)
	if name == "" {
		return ""
	}
	if size, ok := strings.CutPrefix(name, "Qwen3-ASR-"); ok {
		size, _, _ = strings.Cut(size, "-")
		if size != "" {
			return "Qwen3-ASR " + size
		}
	}
	return name
}

// FormatDebugFooter formats the minimal single-line debug footer:
//
//	<model> · <mem> · <latency> · <version> · <buildTime>
//
// Missing inference fields degrade gracefully to "[model · ]<version> · <buildTime>".
func FormatDebugFooter(model string, memMB int, latencyMS int64, version string) string {
	var parts []string
	if m := FormatDebugModelName(model); m != "" {
		parts = append(parts, m)
	}
	if mem := FormatDebugMemoryMB(memMB); mem != "" {
		parts = append(parts, mem)
	}
	if latencyMS > 0 {
		parts = append(parts, fmt.Sprintf("%dms", latencyMS))
	}
	ver := strings.TrimLeft(strings.TrimSpace(version), "vV")
	if ver == "" {
		ver = strings.TrimLeft(strings.TrimSpace(Version), "vV")
	}
	if ver != "" {
		parts = append(parts, ver)
	}
	if bt := strings.TrimSpace(BuildTime); bt != "" {
		parts = append(parts, bt)
	}
	return strings.Join(parts, " · ")
}
