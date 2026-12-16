package i18n

import (
	"os"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

// preferredLanguageSource reads the system preferred languages. It stays nil
// in headless tests so ambient LANG does not change results. The desktop
// process installs native.PreferredLanguages before resolving a new install.
var preferredLanguageSource func() []string

// SetPreferredLanguageSource installs the system language reader. Tests leave
// it unset and pass tags to domain.MatchUILanguage directly.
func SetPreferredLanguageSource(fn func() []string) {
	preferredLanguageSource = fn
}

// PreferredLanguageTags returns the tags used to choose the UI language.
// MYPELESS_UI_LANG overrides the system list so tests and launchers can
// inject a locale without reading NSLocale. Without an installed source and
// without that variable, the result is empty: ambient LC_ALL/LANG must not
// leak into headless tests.
func PreferredLanguageTags() []string {
	if tags := localeList(os.Getenv("MYPELESS_UI_LANG")); len(tags) > 0 {
		return tags
	}
	if preferredLanguageSource == nil {
		return nil
	}
	if tags := preferredLanguageSource(); len(tags) > 0 {
		return tags
	}
	return envLocaleTags()
}

// DetectUILanguage resolves the UI language from PreferredLanguageTags.
func DetectUILanguage() domain.Language {
	return domain.MatchUILanguage(PreferredLanguageTags()...)
}

// ApplyInstallLanguage keeps an explicitly saved language and otherwise uses
// the detected system language.
func ApplyInstallLanguage(settings domain.Settings, stored bool) domain.Settings {
	return domain.ApplyInstallLanguage(settings, stored, PreferredLanguageTags())
}

func envLocaleTags() []string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if tags := localeList(os.Getenv(key)); len(tags) > 0 {
			return tags
		}
	}
	return nil
}

func localeList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ':' || r == ' '
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "C" || part == "POSIX" {
			continue
		}
		out = append(out, part)
	}
	return out
}
