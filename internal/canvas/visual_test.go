package canvas

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
)

type fakeVisualToolCaller struct {
	reqs []llm.ToolChatRequest
	fail bool
}

func (f *fakeVisualToolCaller) ChatTools(_ context.Context, _ domain.LLMConfig, req llm.ToolChatRequest) (llm.ToolChatResponse, error) {
	f.reqs = append(f.reqs, req)
	last := req.Messages[len(req.Messages)-1]
	if f.fail && len(last.Images) > 0 {
		return llm.ToolChatResponse{}, errors.New("400 model does not support image input")
	}
	return llm.ToolChatResponse{
		Message: llm.ToolMessage{
			Role:    "assistant",
			Content: "ok",
		},
	}, nil
}

func TestAPISessionSendsImagesOnlyOnFinalAndDegrades(t *testing.T) {
	baseBefore := BaseInstructions()
	img := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}

	// 1. Live turn MUST omit Images to save tokens.
	caller := &fakeVisualToolCaller{}
	sess := NewAPISession(caller, domain.LLMConfig{Model: "vision-model"}, SessionInit{
		BaseInstructions: baseBefore,
		Tools:            DefaultTools(),
	})
	_, err := sess.RunTurn(context.Background(), DeltaTurn{
		Epoch:    1,
		Final:    false,
		Images:   []domain.ImageAttachment{img},
		Segments: []domain.SubtitleSegment{{ID: "s1", RawText: "hello", State: domain.SegmentDraft}},
	}, func(context.Context, string, json.RawMessage) (json.RawMessage, bool) {
		return json.RawMessage(`{"ok":true}`), true
	})
	if err != nil {
		t.Fatalf("live turn failed: %v", err)
	}
	if len(caller.reqs) != 1 || len(caller.reqs[0].Messages[len(caller.reqs[0].Messages)-1].Images) != 0 {
		t.Fatalf("expected live turn to omit images, got %+v", caller.reqs)
	}

	// 2. Final turn MUST attach Images and emit visual_marker hint in <context> (without touching BaseInstructions).
	caller.fail = true
	_, err = sess.RunTurn(context.Background(), DeltaTurn{
		Epoch:         1,
		Final:         true,
		Images:        []domain.ImageAttachment{img},
		ScreenContext: "[image-1 at 1.0s]\nError line",
		Segments: []domain.SubtitleSegment{
			{ID: "s1", RawText: "check", State: domain.SegmentDraft},
			{ID: "s2", Kind: "visual_marker", RawText: "[img_1]", DisplayText: "[img_1]", State: domain.SegmentCommitted},
		},
	}, func(context.Context, string, json.RawMessage) (json.RawMessage, bool) {
		return json.RawMessage(`{"ok":true}`), true
	})
	if err != nil {
		t.Fatalf("final turn graceful image fallback failed: %v", err)
	}
	if len(caller.reqs) != 3 {
		t.Fatalf("expected 3 total requests (live + final-with-image + final-text-only-retry), got %d", len(caller.reqs))
	}
	withImgMsg := caller.reqs[1].Messages[len(caller.reqs[1].Messages)-1]
	if len(withImgMsg.Images) != 1 {
		t.Fatalf("expected final turn first attempt to carry 1 image, got %d", len(withImgMsg.Images))
	}
	if !strings.Contains(withImgMsg.Content, `kind="visual_marker"`) || !strings.Contains(withImgMsg.Content, "[img_1]") {
		t.Fatalf("expected visual_marker segment and preservation hint in envelope: %s", withImgMsg.Content)
	}
	retryMsg := caller.reqs[2].Messages[len(caller.reqs[2].Messages)-1]
	if len(retryMsg.Images) != 0 {
		t.Fatalf("expected retry to drop images after image-unsupported error, got %d", len(retryMsg.Images))
	}
	if BaseInstructions() != baseBefore {
		t.Fatal("BaseInstructions must remain byte-identical for prompt cache")
	}
}
