package domain

import "testing"

func TestMatchUILanguage(t *testing.T) {
	cases := []struct {
		name string
		tags []string
		want Language
	}{
		{name: "empty", want: LanguageEnglish},
		{name: "english", tags: []string{"en"}, want: LanguageEnglish},
		{name: "english region", tags: []string{"en-US"}, want: LanguageEnglish},
		{name: "english posix", tags: []string{"en_US.UTF-8"}, want: LanguageEnglish},
		{name: "chinese", tags: []string{"zh"}, want: LanguageChinese},
		{name: "hans", tags: []string{"zh-Hans"}, want: LanguageChinese},
		{name: "hant", tags: []string{"zh-Hant"}, want: LanguageChinese},
		{name: "zh cn underscore", tags: []string{"zh_CN"}, want: LanguageChinese},
		{name: "zh cn hyphen", tags: []string{"zh-CN"}, want: LanguageChinese},
		{name: "hans region", tags: []string{"zh-Hans-CN"}, want: LanguageChinese},
		{name: "japanese", tags: []string{"ja-JP"}, want: LanguageEnglish},
		{name: "french", tags: []string{"fr-FR"}, want: LanguageEnglish},
		{name: "german", tags: []string{"de"}, want: LanguageEnglish},
		{name: "first tag wins", tags: []string{"ja-JP", "zh-CN"}, want: LanguageEnglish},
		{name: "skip blank then chinese", tags: []string{"", "C", "zh-Hant"}, want: LanguageChinese},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchUILanguage(tc.tags...); got != tc.want {
				t.Fatalf("MatchUILanguage(%q) = %q, want %q", tc.tags, got, tc.want)
			}
		})
	}
}

func TestApplyInstallLanguageRespectsSavedPreference(t *testing.T) {
	saved := DefaultSettings()
	saved.Language = LanguageEnglish
	got := ApplyInstallLanguage(saved, true, []string{"zh-Hans"})
	if got.Language != LanguageEnglish {
		t.Fatalf("saved English was replaced with %q", got.Language)
	}

	saved.Language = LanguageChinese
	got = ApplyInstallLanguage(saved, true, []string{"en-US"})
	if got.Language != LanguageChinese {
		t.Fatalf("saved Chinese was replaced with %q", got.Language)
	}

	fresh := DefaultSettings()
	got = ApplyInstallLanguage(fresh, false, []string{"zh_CN"})
	if got.Language != LanguageChinese {
		t.Fatalf("new install = %q, want zh", got.Language)
	}
	got = ApplyInstallLanguage(fresh, false, []string{"ja-JP"})
	if got.Language != LanguageEnglish {
		t.Fatalf("unsupported install = %q, want en", got.Language)
	}

	missing := DefaultSettings()
	missing.Language = ""
	got = ApplyInstallLanguage(missing, true, []string{"zh-Hant"})
	if got.Language != LanguageChinese {
		t.Fatalf("empty stored language = %q, want zh", got.Language)
	}
}
