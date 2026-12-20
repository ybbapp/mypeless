package phonemic

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestRecommendedPacks(t *testing.T) {
	var snapshot stt.VocabularySnapshot
	if err := json.Unmarshal([]byte(`{"Terms":{"a":{"Text":"Docker","Count":2},"b":{"Text":"芯片设计","Last":1700000000000000000},"c":{"Text":"OpenAI","Pinned":true,"Flagged":true},"d":{"Text":"LLM","Pinned":true}},"Corrections":{"x":{"From":"llm"}}}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	catalog := []imepack.Recommendation{{ID: "tech-ai-dev"}, {ID: "tech-semi-ee"}}
	now := time.Unix(1700000000, 0)
	got := recommendedPacks(snapshot, catalog, now)
	if len(got) != 2 || got[0] != catalog[1] {
		t.Fatal(got)
	}
	delete(snapshot.Terms, "a")
	got = recommendedPacks(snapshot, catalog, now)
	if len(got) != 1 || got[0] != catalog[1] {
		t.Fatal(got)
	}
	delete(snapshot.Terms, "b")
	got = recommendedPacks(snapshot, catalog, now)
	if got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}
