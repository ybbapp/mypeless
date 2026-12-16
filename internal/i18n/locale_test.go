package i18n

import (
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
