package domain

import "testing"

func TestHistoryEntryEffectivePolishStatus(t *testing.T) {
	cases := []struct {
		name  string
		entry HistoryEntry
		want  PolishStatus
	}{
		{
			name:  "explicit none",
			entry: HistoryEntry{PolishStatus: PolishNone, RawText: "a", ProcessedText: "b"},
			want:  PolishNone,
		},
		{
			name:  "explicit fast path",
			entry: HistoryEntry{PolishStatus: PolishFastPath, RawText: "hi", ProcessedText: "hi"},
			want:  PolishFastPath,
		},
		{
			name:  "explicit skipped",
			entry: HistoryEntry{PolishStatus: PolishSkipped, RawText: "raw", ProcessedText: "raw"},
			want:  PolishSkipped,
		},
		{
			name:  "explicit failed",
			entry: HistoryEntry{PolishStatus: PolishFailed, RawText: "raw", ProcessedText: "raw"},
			want:  PolishFailed,
		},
		{
			name:  "legacy modified text derives polished",
			entry: HistoryEntry{RawText: "um hello", ProcessedText: "Hello."},
			want:  PolishDone,
		},
		{
			name:  "legacy scene id derives polished even when text unchanged",
			entry: HistoryEntry{RawText: "Hello.", ProcessedText: "Hello.", SceneID: string(ScenePolish)},
			want:  PolishDone,
		},
		{
			name:  "legacy llm provider derives polished",
			entry: HistoryEntry{RawText: "Hello.", ProcessedText: "Hello.", LLMProvider: "openai"},
			want:  PolishDone,
		},
		{
			name: "legacy zero-token failed polish without scene or provider derives failed",
			entry: HistoryEntry{
				RawText:       "呃我记得之前是有一个接口",
				ProcessedText: "呃我记得之前是有一个接口",
				LLMFeature:    UsageFeaturePolish,
			},
			want: PolishFailed,
		},
		{
			name: "legacy pure dictation derives none",
			entry: HistoryEntry{
				RawText:       "明天上午十点开会",
				ProcessedText: "明天上午十点开会",
			},
			want: PolishNone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.entry.EffectivePolishStatus(); got != tc.want {
				t.Fatalf("EffectivePolishStatus() = %q, want %q", got, tc.want)
			}
		})
	}
}
