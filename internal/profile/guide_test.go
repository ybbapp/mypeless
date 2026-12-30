package profile

import (
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestMaintenanceGuideAndPromptMentionMultiTags(t *testing.T) {
	g := maintenanceGuide()
	for _, want := range []string{
		`<!-- tags: ["开发", "Mypeless"] -->`,
		`<!-- category: "开发" -->`,
		"独占一行",
		"双引号 JSON 数组",
		"禁止",
		"错误：- 词 <!-- tags: [开发] -->",
		"宁缺毋滥",
		"不得覆盖或删除",
	} {
		if !strings.Contains(g, want) {
			t.Fatalf("guide missing %q", want)
		}
	}

	zh := AgentMaintenancePrompt(domain.LanguageChinese)
	for _, want := range []string{"<!-- tags: [...] -->", "独占一行", "双引号 JSON 数组", "禁止行尾内联", "通用词留空", "不得覆盖或删除"} {
		if !strings.Contains(zh, want) {
			t.Fatalf("zh prompt missing %q: %s", want, zh)
		}
	}

	en := AgentMaintenancePrompt(domain.LanguageEnglish)
	for _, want := range []string{"<!-- tags: [...] -->", "own line", "double-quoted JSON", "never inline", "untagged", "never overwrite or remove"} {
		if !strings.Contains(en, want) {
			t.Fatalf("en prompt missing %q: %s", want, en)
		}
	}
}
