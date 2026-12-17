package i18n

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestTranslate(t *testing.T) {
	for _, tc := range []struct {
		lang domain.Language
		key  string
		args []any
		want string
	}{
		{lang: domain.LanguageEnglish, key: "nav.history", want: "History"},
		{lang: "zh-Hans", key: "nav.history", want: "历史记录"},
		{lang: "ZH_CN", key: "capsule.duration", args: []any{"0:07"}, want: "录音时长：0:07"},
		{lang: "es", key: "capsule.duration", args: []any{"0:07"}, want: "Recording time: 0:07"},
		{lang: domain.LanguageChinese, key: "missing.key", want: "missing.key"},
	} {
		t.Run(string(tc.lang)+"/"+tc.key, func(t *testing.T) {
			if got := T(tc.lang, tc.key, tc.args...); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCatalogParity(t *testing.T) {
	placeholder := regexp.MustCompile(`%\[\d+\]v`)
	formatArgs := func(message string) []string {
		args := placeholder.FindAllString(message, -1)
		slices.Sort(args)
		return slices.Compact(args)
	}
	for key, en := range catalogs[domain.LanguageEnglish] {
		zh := catalogs[domain.LanguageChinese][key]
		if strings.TrimSpace(en) == "" || strings.TrimSpace(zh) == "" {
			t.Errorf("%s needs a value in both languages", key)
		}
		if !slices.Equal(formatArgs(en), formatArgs(zh)) {
			t.Errorf("%s uses different format arguments in English and Chinese", key)
		}
	}
	for key := range catalogs[domain.LanguageChinese] {
		if _, ok := catalogs[domain.LanguageEnglish][key]; !ok {
			t.Errorf("%s is missing from English", key)
		}
	}
}

func TestCapsulePhaseMessages(t *testing.T) {
	for _, phase := range []domain.CapsulePhase{
		domain.CapsuleIdle, domain.CapsuleListening, domain.CapsuleTranscribing,
		domain.CapsulePolishing, domain.CapsuleInjecting, domain.CapsuleSuccess,
		domain.CapsuleError, domain.CapsuleCancelled,
	} {
		key := "capsule." + string(phase)
		for _, lang := range []domain.Language{domain.LanguageEnglish, domain.LanguageChinese} {
			if catalogs[lang][key] == "" {
				t.Errorf("missing %s in %s", key, lang)
			}
		}
	}
}

func TestCLIDiagnosticsNameSettingsPages(t *testing.T) {
	for _, lang := range []domain.Language{domain.LanguageChinese, domain.LanguageEnglish} {
		for check, pages := range map[string][]string{
			"llm_missing":  {"nav.polish"},
			"omlx_missing": {"nav.sound"},
			"omlx_config":  {"nav.sound"},
			"missing_key":  {"nav.sound", "nav.polish"},
		} {
			message := T(lang, "cli.check."+check)
			for _, page := range pages {
				if !strings.Contains(message, T(lang, page)) {
					t.Errorf("%s should link to %s: %s", check, page, message)
				}
			}
		}
	}
}
