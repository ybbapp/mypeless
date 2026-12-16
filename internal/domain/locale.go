package domain

import "strings"

// MatchUILanguage maps a preferred-language list to a supported UI language.
// The first concrete tag wins: Chinese variants (zh, zh-Hans, zh-Hant, zh_CN)
// select Chinese. English and every unsupported tag, including ja-JP and
// fr-FR, fall back to English. An empty list is English.
func MatchUILanguage(tags ...string) Language {
	for _, tag := range tags {
		base := localeBase(tag)
		if base == "" {
			continue
		}
		if base == "zh" {
			return LanguageChinese
		}
		return LanguageEnglish
	}
	return LanguageEnglish
}

// ApplyInstallLanguage keeps a language the user already saved. A new
// installation, or a stored row with an empty language, takes the preferred
// tags. Callers pass stored=true only when a settings row exists.
func ApplyInstallLanguage(settings Settings, stored bool, tags []string) Settings {
	if stored && settings.Language != "" {
		return settings
	}
	settings.Language = MatchUILanguage(tags...)
	return settings
}

func localeBase(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" || tag == "C" || tag == "POSIX" {
		return ""
	}
	if i := strings.IndexAny(tag, ".@"); i >= 0 {
		tag = tag[:i]
	}
	tag = strings.ReplaceAll(tag, "_", "-")
	base, _, _ := strings.Cut(strings.ToLower(tag), "-")
	return base
}
