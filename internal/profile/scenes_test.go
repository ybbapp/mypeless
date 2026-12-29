package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

func TestHerdrProfileRetainsDevelopmentTemplate(t *testing.T) {
	for _, id := range []string{"dev_agent", "unknown_scene"} {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "scenes"), 0700); err != nil {
			t.Fatal(err)
		}
		const body = "保留所有命令行参数。"
		rule := "---\nscene: " + id + "\napps: [Herdr, dev.herdr.app]\n---\n" + body
		if err := os.WriteFile(filepath.Join(dir, "scenes", "dev_agent.md"), []byte(rule), 0600); err != nil {
			t.Fatal(err)
		}
		store := NewStore(dir)
		for _, app := range []domain.ActiveAppContext{{AppName: "Herdr"}, {BundleID: "dev.herdr.app"}} {
			res := store.ResolvePolishStructured(app, "polish", nil, nil, true)
			guidance := scenes.ToolGuidance(domain.PolishRequest{Scene: res.Scene, ActiveRuleID: res.ActiveRuleID, StaticSceneRules: res.StaticRules})
			if res.Scene.ID != "code_comment" || !strings.Contains(guidance, "split into paragraphs") || !strings.Contains(guidance, body) {
				t.Errorf("%s: %s", id, guidance)
			}
		}
	}
}

func TestSummaryExtractsGlobalPromptAndSceneRules(t *testing.T) {
	dir := t.TempDir()
	scenesDir := filepath.Join(dir, "scenes")
	if err := os.Mkdir(scenesDir, 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"polish.md": "保留原意，简洁自然。\n不添加多余感叹号。\n",
		"scenes/wechat.md": `---
scene: social_reply
apps: [微信, com.tencent.xinWeChat]
priority: 20
inherit_global: false
---
保持自然口语，少用句号。
`,
		"scenes/notes.md": `---
scene: meeting_notes
apps:
  - Notion
priority: 5
---
按要点整理。
`,
		"scenes/github.md": `---
scene: code_comment
titles:
  - GitHub
priority: 15
---
直奔重点，保留代码标识符。
`,
		"scenes/email.md": "段落清楚，礼貌简洁。\n",
		"scenes/legacy.md": `---
scene: email
apps: [Mail]
enabled: false
---
旧邮件规则，已停用。
`,
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	store := NewStore(dir)
	sum := store.Summary()
	if !sum.PolishActive {
		t.Fatal("expected PolishActive")
	}
	if want := "保留原意，简洁自然。\n不添加多余感叹号。"; sum.GlobalPrompt != want {
		t.Fatalf("GlobalPrompt = %q, want %q", sum.GlobalPrompt, want)
	}
	if len(sum.SceneFiles) != 5 {
		t.Fatalf("SceneFiles len = %d, want 5 (%v)", len(sum.SceneFiles), sum.SceneFiles)
	}
	if len(sum.SceneRules) != 5 {
		t.Fatalf("SceneRules len = %d, want 5", len(sum.SceneRules))
	}

	wantOrder := []string{"wechat.md", "notes.md", "github.md", "email.md", "legacy.md"}
	for i, wantFile := range wantOrder {
		if sum.SceneRules[i].File != wantFile {
			t.Fatalf("SceneRules[%d].File = %q, want %q (all: %+v)", i, sum.SceneRules[i].File, wantFile, sum.SceneRules)
		}
		if sum.SceneRules[i].Path != "scenes/"+wantFile {
			t.Fatalf("SceneRules[%d].Path = %q, want %q", i, sum.SceneRules[i].Path, "scenes/"+wantFile)
		}
	}

	wechat := sum.SceneRules[0]
	if wechat.Scene != "social_reply" || wechat.Priority != 20 || wechat.InheritGlobal || !wechat.Enabled {
		t.Fatalf("unexpected wechat rule: %+v", wechat)
	}
	if len(wechat.Apps) != 2 || wechat.Apps[0] != "微信" || wechat.Apps[1] != "com.tencent.xinWeChat" {
		t.Fatalf("unexpected wechat apps: %+v", wechat.Apps)
	}
	if wechat.Prompt != "保持自然口语，少用句号。" {
		t.Fatalf("unexpected wechat prompt: %q", wechat.Prompt)
	}

	email := sum.SceneRules[3]
	if email.Scene != "" || email.Priority != 10 || !email.InheritGlobal || !email.Enabled || email.Prompt != "段落清楚，礼貌简洁。" {
		t.Fatalf("unexpected no-frontmatter email rule: %+v", email)
	}

	legacy := sum.SceneRules[4]
	if legacy.Enabled || legacy.Prompt != "旧邮件规则，已停用。" {
		t.Fatalf("unexpected disabled legacy rule: %+v", legacy)
	}

	// Mutating returned slices must not corrupt cached Summary.
	sum.SceneRules[0].Apps[0] = "MUTATED"
	again := store.Summary()
	if again.SceneRules[0].Apps[0] != "微信" {
		t.Fatalf("cache mutated: %+v", again.SceneRules[0].Apps)
	}
}
