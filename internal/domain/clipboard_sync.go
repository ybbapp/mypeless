package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxClipboardSyncBytes caps synced plain-text clipboard payloads at 64 KiB UTF-8.
const MaxClipboardSyncBytes = 64 * 1024

// ClipboardSyncMode controls how clipboard updates are synchronized with peers.
type ClipboardSyncMode string

const (
	ClipboardSyncSmart  ClipboardSyncMode = "smart"  // Default: auto-sync non-Apple peers; non-intrusive offer for Apple peers to avoid Handoff conflicts.
	ClipboardSyncAuto   ClipboardSyncMode = "auto"   // Auto-write across all connected peers with hash dedup and echo suppression.
	ClipboardSyncManual ClipboardSyncMode = "manual" // Sync only on explicit user push/pull.
	ClipboardSyncOff    ClipboardSyncMode = "off"    // Disabled.
)

// Normalized returns a valid ClipboardSyncMode, falling back to ClipboardSyncSmart
// for empty or unrecognized values.
func (m ClipboardSyncMode) Normalized() ClipboardSyncMode {
	switch ClipboardSyncMode(strings.ToLower(strings.TrimSpace(string(m)))) {
	case ClipboardSyncSmart:
		return ClipboardSyncSmart
	case ClipboardSyncAuto:
		return ClipboardSyncAuto
	case ClipboardSyncManual:
		return ClipboardSyncManual
	case ClipboardSyncOff:
		return ClipboardSyncOff
	default:
		return ClipboardSyncSmart
	}
}

// ClipboardSyncSettings holds user-configurable clipboard synchronization preferences.
type ClipboardSyncSettings struct {
	Mode ClipboardSyncMode `json:"mode,omitempty"` // "" normalizes to "smart"
}

// Normalized returns a copy of settings with valid defaults applied.
func (s ClipboardSyncSettings) Normalized() ClipboardSyncSettings {
	return ClipboardSyncSettings{
		Mode: s.Mode.Normalized(),
	}
}

// ClipboardSyncItem represents a single synced plain-text clipboard entry.
type ClipboardSyncItem struct {
	ID             string `json:"id"`
	SHA256         string `json:"sha256"`
	Text           string `json:"text"`
	Preview        string `json:"preview"`
	OriginDeviceID string `json:"originDeviceId"`
	OriginName     string `json:"originName,omitempty"`
	OriginPlatform string `json:"originPlatform,omitempty"` // "macos" | "windows" | "ios" | "android" | "web"
	CreatedAtMs    int64  `json:"createdAtMs"`
	ByteLen        int    `json:"byteLen"`
}

// NormalizeClipboardPlatform canonicalizes platform identifiers reported by peers.
func NormalizeClipboardPlatform(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "macos", "darwin", "osx", "mac":
		return "macos"
	case "windows", "win", "win32":
		return "windows"
	case "ios", "iphone":
		return "ios"
	case "ipados", "ipad":
		return "ipados"
	case "android":
		return "android"
	case "web", "browser":
		return "web"
	default:
		return strings.ToLower(strings.TrimSpace(platform))
	}
}

// ValidClipboardSyncText reports whether text is eligible for cross-device sync:
// non-empty, not whitespace-only, within MaxClipboardSyncBytes, and valid UTF-8.
func ValidClipboardSyncText(text string) bool {
	if text == "" || len(text) > MaxClipboardSyncBytes {
		return false
	}
	if !utf8.ValidString(text) {
		return false
	}
	return strings.TrimSpace(text) != ""
}

// ClipboardPreview builds a single-line compact preview capped to maxRunes runes.
func ClipboardPreview(text string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 120
	}
	var b strings.Builder
	b.Grow(min(len(text), maxRunes*4))
	inSpace := false
	runes := 0
	for _, r := range text {
		if unicode.IsSpace(r) {
			if runes == 0 || inSpace {
				continue
			}
			inSpace = true
			continue
		}
		if inSpace {
			if runes+1 >= maxRunes {
				b.WriteRune('…')
				return b.String()
			}
			b.WriteByte(' ')
			runes++
			inSpace = false
		}
		if runes >= maxRunes {
			b.WriteRune('…')
			return b.String()
		}
		b.WriteRune(r)
		runes++
	}
	return b.String()
}
