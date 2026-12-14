// Package i18n provides the English and Simplified Chinese UI catalogs.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

//go:embed locales/en.json locales/zh-CN.json
var localeFiles embed.FS

var catalogs = map[domain.Language]map[string]string{
	domain.LanguageEnglish: loadCatalog("en"),
	domain.LanguageChinese: loadCatalog("zh-CN"),
}

func loadCatalog(lang string) map[string]string {
	path := "locales/" + lang + ".json"
	data, err := localeFiles.ReadFile(path)
	if err != nil {
		panic(err)
	}
	var catalog map[string]string
	if err := json.Unmarshal(data, &catalog); err != nil {
		panic(fmt.Errorf("decode %s: %w", path, err))
	}
	return catalog
}

// Translator is stateless and safe for concurrent use. Its zero value is ready
// to use. Pick the language per call so different windows can share it.
type Translator struct{}

// T resolves a dot-separated key. Regional tags select their base language.
// Unsupported languages and missing translations fall back to English. An
// unknown key is returned unchanged. Catalogs use %[1]v, %[2]v, and so on for
// positional arguments, so each language can order the values naturally.
func (Translator) T(lang domain.Language, key string, args ...any) string {
	base, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(string(lang), "_", "-")), "-")
	message, ok := catalogs[domain.Language(base)][key]
	if !ok {
		message, ok = catalogs[domain.LanguageEnglish][key]
		if !ok {
			return key
		}
	}
	if len(args) == 0 {
		return message
	}
	return fmt.Sprintf(message, args...)
}

// T translates using the shared catalogs.
func T(lang domain.Language, key string, args ...any) string {
	return (Translator{}).T(lang, key, args...)
}
