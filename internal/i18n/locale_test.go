package i18n

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestDetectUILanguageIgnoresAmbientLocale(t *testing.T) {
	prev := preferredLanguageSource
	t.Cleanup(func() { preferredLanguageSource = prev })
	preferredLanguageSource = nil
	t.Setenv("MYPELESS_UI_LANG", "")
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	t.Setenv("LC_MESSAGES", "zh_CN.UTF-8")
	t.Setenv("LANG", "zh_CN.UTF-8")
	if got := DetectUILanguage(); got != domain.LanguageEnglish {
		t.Fatalf("ambient LANG leaked into detection: %q", got)
	}
}

func TestDetectUILanguageSourceAndOverride(t *testing.T) {
	prev := preferredLanguageSource
	t.Cleanup(func() { preferredLanguageSource = prev })
	preferredLanguageSource = func() []string { return []string{"zh-Hans-CN", "en-US"} }
	t.Setenv("MYPELESS_UI_LANG", "")
	if got := DetectUILanguage(); got != domain.LanguageChinese {
		t.Fatalf("system zh = %q", got)
	}

	t.Setenv("MYPELESS_UI_LANG", "en-US")
	if got := DetectUILanguage(); got != domain.LanguageEnglish {
		t.Fatalf("override en = %q", got)
	}
	t.Setenv("MYPELESS_UI_LANG", "ja-JP")
	if got := DetectUILanguage(); got != domain.LanguageEnglish {
		t.Fatalf("override ja = %q", got)
	}
	t.Setenv("MYPELESS_UI_LANG", "fr-FR")
	if got := DetectUILanguage(); got != domain.LanguageEnglish {
		t.Fatalf("override fr = %q", got)
	}
	t.Setenv("MYPELESS_UI_LANG", "zh_CN")
	if got := DetectUILanguage(); got != domain.LanguageChinese {
		t.Fatalf("override zh_CN = %q", got)
	}
}

func TestDetectUILanguageEnvFallbackWhenSourceEmpty(t *testing.T) {
	prev := preferredLanguageSource
	t.Cleanup(func() { preferredLanguageSource = prev })
	preferredLanguageSource = func() []string { return nil }
	t.Setenv("MYPELESS_UI_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "zh-Hant.UTF-8")
	if got := DetectUILanguage(); got != domain.LanguageChinese {
		t.Fatalf("LANG fallback = %q", got)
	}
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	if got := DetectUILanguage(); got != domain.LanguageEnglish {
		t.Fatalf("LC_ALL fallback = %q", got)
	}
}

func TestLocaleCatalogKeysAligned(t *testing.T) {
	readKeys := func(name string) []string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("locales", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		var m map[string]string
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		keys := make([]string, 0, len(m))
		for k, v := range m {
			if v == "" {
				t.Errorf("%s has empty value for key %q", name, k)
			}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return keys
	}
	zh := readKeys("zh.json")
	en := readKeys("en.json")
	for _, k := range zh {
		if !slices.Contains(en, k) {
			t.Errorf("key %q present in zh.json but missing in en.json", k)
		}
	}
	for _, k := range en {
		if !slices.Contains(zh, k) {
			t.Errorf("key %q present in en.json but missing in zh.json", k)
		}
	}
}
