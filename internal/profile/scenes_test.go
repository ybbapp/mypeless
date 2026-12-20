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
