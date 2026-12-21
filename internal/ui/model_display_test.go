package ui

import (
	"context"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestResolveHomeModelBadgeFormalNames(t *testing.T) {
	cases := []struct {
		name      string
		snap      domain.AppSnapshot
		wantLabel string
		wantIsAI  bool
	}{
		{
			name: "codex vendor prefixed model",
			snap: domain.AppSnapshot{
				Settings: domain.Settings{AutoPolish: true},
				Capsule: domain.CapsuleState{
					Phase:      domain.CapsulePolishing,
					AIProvider: "codex",
					AIModel:    "happeny/gpt-6-luna",
					STTModel:   "Apple Speech",
				},
			},
			wantLabel: "GPT-6 Luna · Codex",
			wantIsAI:  true,
		},
		{
			name: "custom provider infers gateway prefix",
			snap: domain.AppSnapshot{
				Settings: domain.Settings{AutoPolish: true},
				Capsule: domain.CapsuleState{
					Phase:      domain.CapsuleListening,
					AIProvider: "custom",
					AIModel:    "happeny/gpt-6-luna",
				},
			},
			wantLabel: "GPT-6 Luna · Happeny",
			wantIsAI:  true,
		},
		{
			name: "openai formal model and provider",
			snap: domain.AppSnapshot{
				Settings: domain.Settings{AutoPolish: true},
				Capsule: domain.CapsuleState{
					Phase:      domain.CapsulePolishing,
					AIProvider: "openai",
					AIModel:    "gpt-4o-mini",
				},
			},
			wantLabel: "GPT-4o Mini · OpenAI",
			wantIsAI:  true,
		},
		{
			name: "pure dictation falls back to STT",
			snap: domain.AppSnapshot{
				Settings: domain.Settings{AutoPolish: false},
				Capsule: domain.CapsuleState{
					Phase:    domain.CapsuleListening,
					AIModel:  "gpt-4o-mini",
					STTModel: "Apple Speech",
				},
			},
			wantLabel: "Apple Speech",
			wantIsAI:  false,
		},
	}

	for _, tc := range cases {
		lbl, isAI := resolveHomeModelBadge(tc.snap)
		if lbl != tc.wantLabel || isAI != tc.wantIsAI {
			t.Errorf("%s: resolveHomeModelBadge = (%q, %v), want (%q, %v)", tc.name, lbl, isAI, tc.wantLabel, tc.wantIsAI)
		}
	}
}

func TestCodexModelSelectOptionsAndDuplicateDisambiguation(t *testing.T) {
	tr := &i18n.Translator{}

	// 1. Unique formal names stay clean without raw vendor prefixes.
	uniqueCat := codexrpc.ModelCatalog{
		Models: []codexrpc.ModelOption{
			{ID: "happeny/gpt-6-luna", DisplayName: "happeny/gpt-6-luna"},
			{ID: "gpt-5.4-mini", DisplayName: "GPT-5.4 Mini"},
			{ID: "my-proxy/custom-default", DisplayName: "my-proxy/custom-default"},
		},
		SelectedModel:       "happeny/gpt-6-luna",
		SelectedDisplayName: "happeny/gpt-6-luna",
	}
	if got := codexDisplayNameForModel(uniqueCat, ""); got != "GPT-6 Luna" {
		t.Fatalf("auto display name = %q, want GPT-6 Luna", got)
	}
	if got := codexDisplayNameForModel(uniqueCat, "happeny/gpt-6-luna"); got != "GPT-6 Luna" {
		t.Fatalf("explicit display name = %q, want GPT-6 Luna", got)
	}
	opts := codexModelSelectOptions(tr, domain.LanguageChinese, uniqueCat, "")
	wantLabels := []string{"自动推荐（GPT-6 Luna）", "GPT-6 Luna", "GPT-5.4 Mini", "custom-default"}
	if len(opts) != len(wantLabels) {
		t.Fatalf("unique opts len = %d, want %d: %+v", len(opts), len(wantLabels), opts)
	}
	for i, want := range wantLabels {
		if opts[i].Label != want {
			t.Errorf("unique opts[%d].Label = %q, want %q", i, opts[i].Label, want)
		}
	}

	// 2. Duplicate formal model names from different gateway prefixes disambiguate with "· Provider".
	dupCat := codexrpc.ModelCatalog{
		Models: []codexrpc.ModelOption{
			{ID: "happeny/gpt-6-luna", DisplayName: ""},
			{ID: "openai/gpt-6-luna", DisplayName: ""},
			{ID: "gpt-5.4-mini", DisplayName: "GPT-5.4 Mini"},
		},
		SelectedModel:       "happeny/gpt-6-luna",
		SelectedDisplayName: "GPT-6 Luna",
	}
	if got := codexDisplayNameForModel(dupCat, "happeny/gpt-6-luna"); got != "GPT-6 Luna · Happeny" {
		t.Fatalf("dup happeny display name = %q, want GPT-6 Luna · Happeny", got)
	}
	if got := codexDisplayNameForModel(dupCat, "openai/gpt-6-luna"); got != "GPT-6 Luna · OpenAI" {
		t.Fatalf("dup openai display name = %q, want GPT-6 Luna · OpenAI", got)
	}
	dupOpts := codexModelSelectOptions(tr, domain.LanguageChinese, dupCat, "")
	wantDupLabels := []string{"自动推荐（GPT-6 Luna · Happeny）", "GPT-6 Luna · Happeny", "GPT-6 Luna · OpenAI", "GPT-5.4 Mini"}
	if len(dupOpts) != len(wantDupLabels) {
		t.Fatalf("dup opts len = %d, want %d: %+v", len(dupOpts), len(wantDupLabels), dupOpts)
	}
	for i, want := range wantDupLabels {
		if dupOpts[i].Label != want {
			t.Errorf("dup opts[%d].Label = %q, want %q", i, dupOpts[i].Label, want)
		}
	}
}

func TestUsageRecentListFormatsFormalModelWithProvider(t *testing.T) {
	tr := &i18n.Translator{}
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	opts := newTestOptions(ctrl, PageHistory, nil)
	opts.UsageSummary = func(ctx context.Context, now time.Time, limit int) (domain.UsageSummary, error) {
		return domain.UsageSummary{
			TotalCalls30d: 2,
			TotalTokens:   2400,
			Recent: []domain.UsageEvent{
				{
					ID:           1,
					CreatedAt:    time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC),
					Feature:      domain.UsageFeaturePolish,
					Provider:     "codex",
					Model:        "happeny/gpt-6-luna",
					InputTokens:  800,
					OutputTokens: 200,
					DurationMS:   420,
				},
				{
					ID:           2,
					CreatedAt:    time.Date(2026, 12, 21, 10, 25, 0, 0, time.UTC),
					Feature:      domain.UsageFeaturePolish,
					Provider:     "openrouter",
					Model:        "anthropic/claude-3.7-sonnet-20250219",
					InputTokens:  1000,
					OutputTokens: 400,
					DurationMS:   680,
				},
			},
		}, nil
	}

	view := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 860)
	syncClick(t, view, "用量与费用")
	waitFor(t, view, "usage recent toggle visible", func() bool {
		return view.HasText("最近 20 条消耗明细")
	})
	syncClick(t, view, "最近 20 条消耗明细")
	waitFor(t, view, "recent usage shows formal model + provider", func() bool {
		return view.HasText("GPT-6 Luna · Codex") &&
			view.HasText("Claude 3.7 Sonnet · OpenRouter") &&
			!view.HasText("happeny/gpt-6-luna")
	})
	assertNoReactiveBugs(t, view)
}
