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
		"宁缺毋滥",
		"不得覆盖或删除",
	} {
		if !strings.Contains(g, want) {
			t.Fatalf("guide missing %q", want)
		}
	}

	zh := AgentMaintenancePrompt(domain.LanguageChinese)
	for _, want := range []string{"<!-- tags: [...] -->", "通用词留空", "不得覆盖或删除"} {
		if !strings.Contains(zh, want) {
			t.Fatalf("zh prompt missing %q: %s", want, zh)
		}
	}

	en := AgentMaintenancePrompt(domain.LanguageEnglish)
	for _, want := range []string{"<!-- tags: [...] -->", "untagged", "never overwrite or remove"} {
		if !strings.Contains(en, want) {
			t.Fatalf("en prompt missing %q: %s", want, en)
		}
	}
}
