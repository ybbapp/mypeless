package canvas

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
)

const defaultAPIMaxToolSteps = 2

// ToolChatCaller abstracts OpenAIClient.ChatTools for testing and wiring.
type ToolChatCaller interface {
	ChatTools(ctx context.Context, config domain.LLMConfig, req llm.ToolChatRequest) (llm.ToolChatResponse, error)
}

// APISession implements DriverSession over OpenAI-compatible Chat Completions
// tool calling with prompt_cache_key reuse and redundant-'ok'-turn elimination.
type APISession struct {
	caller      ToolChatCaller
	config      domain.LLMConfig
	tools       []llm.ToolDefinition
	cacheKey    string
	maxSteps    int
	mu          sync.Mutex
	messages    []llm.ToolMessage
	unsupported bool
	closed      bool
}

// NewAPISession initializes a multi-turn OpenAI-compatible tool-calling session.
func NewAPISession(caller ToolChatCaller, config domain.LLMConfig, init SessionInit) *APISession {
	sysContent := init.BaseInstructions
	if init.DeveloperInstructions != "" {
		sysContent += "\n\n" + init.DeveloperInstructions
	}
	return &APISession{
		caller:   caller,
		config:   config,
		tools:    ToOpenAITools(init.Tools),
		cacheKey: BuildCacheKey(init.BaseInstructions, init.DeveloperInstructions),
		maxSteps: defaultAPIMaxToolSteps,
		messages: []llm.ToolMessage{
			{Role: "system", Content: sysContent},
		},
	}
}

// DriverName returns "api".
func (s *APISession) DriverName() string { return "api" }

// ToolsUnsupported reports whether the remote endpoint rejected tool calling.
func (s *APISession) ToolsUnsupported() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unsupported
}

// RunTurn sends the coalesced <canvas_delta> message, executes returned tool
// calls synchronously, and exits immediately once all batch segments are
// applied without conflict (saving a redundant second HTTP round-trip).
func (s *APISession) RunTurn(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return TurnMeta{Driver: "api"}, context.Canceled
	}
	if s.unsupported {
		s.mu.Unlock()
		return TurnMeta{Driver: "api"}, llm.ErrToolsUnsupported
	}
	checkpoint := len(s.messages)
	var turnImages []domain.ImageAttachment
	if turn.Final && len(turn.Images) > 0 {
		turnImages = turn.Images
	}
	s.messages = append(s.messages, llm.ToolMessage{
		Role:    "user",
		Content: FormatDeltaEnvelope(turn),
		Images:  turnImages,
	})
	msgs := cloneToolMessages(s.messages)
	s.mu.Unlock()

	startedAt := time.Now()
	batchSet := make(map[string]bool, len(turn.Segments))
	allAlreadyEdited := len(turn.Segments) > 0
	for _, seg := range turn.Segments {
		batchSet[seg.ID] = true
		if seg.State != domain.SegmentEdited {
			allAlreadyEdited = false
		}
	}
	allowCleanNoOp := turn.Final && allAlreadyEdited
	appliedSet := make(map[string]bool, len(turn.Segments))

	var totalIn, totalCached, totalCacheWrite, totalOut int64
	earlyExit := false
	requestFullASR := false
	temp := 0.0

	for step := 0; step < s.maxSteps; step++ {
		resp, err := s.caller.ChatTools(ctx, s.config, llm.ToolChatRequest{
			Messages:       msgs,
			Tools:          s.tools,
			ToolChoice:     "auto",
			PromptCacheKey: s.cacheKey,
			Temperature:    &temp,
		})
		if err != nil && step == 0 && len(turnImages) > 0 && isCanvasImageUnsupportedError(err) {
			// Graceful text-only degradation when the configured model rejects image_url.
			turnImages = nil
			msgs = cloneToolMessages(msgs)
			if checkpoint < len(msgs) {
				msgs[checkpoint].Images = nil
			}
			s.mu.Lock()
			if checkpoint < len(s.messages) {
				s.messages[checkpoint].Images = nil
			}
			s.mu.Unlock()
			resp, err = s.caller.ChatTools(ctx, s.config, llm.ToolChatRequest{
				Messages:       msgs,
				Tools:          s.tools,
				ToolChoice:     "auto",
				PromptCacheKey: s.cacheKey,
				Temperature:    &temp,
			})
		}
		if err != nil {
			s.mu.Lock()
			if errors.Is(err, llm.ErrToolsUnsupported) {
				s.unsupported = true
			}
			// Roll back uncommitted partial turn messages to keep history valid.
			if checkpoint <= len(s.messages) {
				s.messages = s.messages[:checkpoint]
			}
			s.mu.Unlock()
			return TurnMeta{
				Driver:           "api",
				Model:            s.config.Model,
				InputTokens:      totalIn,
				CachedTokens:     totalCached,
				CacheWriteTokens: totalCacheWrite,
				OutputTokens:     totalOut,
				DurationMS:       time.Since(startedAt).Milliseconds(),
			}, err
		}

		totalIn += resp.Usage.InputTokens
		totalCached += resp.Usage.CacheReadTokens
		totalCacheWrite += resp.Usage.CacheWriteTokens
		totalOut += resp.Usage.OutputTokens

		msgs = append(msgs, resp.Message)
		if len(resp.Message.ToolCalls) == 0 {
			break
		}

		needsRetry := false
		cleanPatch := false
		for _, tc := range resp.Message.ToolCalls {
			rawArgs := json.RawMessage(tc.Function.Arguments)
			if len(rawArgs) == 0 {
				rawArgs = json.RawMessage(`{}`)
			}
			toolResp, _ := onTool(ctx, tc.Function.Name, rawArgs)
			if len(toolResp) == 0 {
				toolResp = json.RawMessage(`{"ok":false}`)
			}
			msgs = append(msgs, llm.ToolMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Content:    string(toolResp),
			})
			if tc.Function.Name == "subtitle_patch" {
				parsed, appliedCount, ok := recordAppliedSegs(toolResp, appliedSet)
				if hasRetryablePatchError(toolResp) {
					needsRetry = true
				} else if ok && parsed.OK && parsed.RequestFullASR {
					requestFullASR = true
					cleanPatch = true
				} else if ok && parsed.OK && (appliedCount > 0 || (allowCleanNoOp && len(parsed.Results) == 0)) {
					cleanPatch = true
				}
			}
		}

		// Tail 'ok' elimination: once every segment in this batch is updated (or a
		// clean patch succeeded) with no retryable conflicts, return immediately
		// without another HTTP turn.
		if !needsRetry && (allBatchSegsApplied(batchSet, appliedSet) || cleanPatch) {
			earlyExit = true
			break
		}
	}

	s.mu.Lock()
	if !s.closed {
		s.messages = msgs
	}
	s.mu.Unlock()

	patched := make([]string, 0, len(appliedSet))
	for id := range appliedSet {
		patched = append(patched, id)
	}

	return TurnMeta{
		Driver:           "api",
		Model:            s.config.Model,
		EarlyExit:        earlyExit,
		InputTokens:      totalIn,
		CachedTokens:     totalCached,
		CacheWriteTokens: totalCacheWrite,
		OutputTokens:     totalOut,
		DurationMS:       time.Since(startedAt).Milliseconds(),
		PatchedSegIDs:    patched,
		RequestFullASR:   requestFullASR,
	}, nil
}

// Interrupt is a no-op for the stateless HTTP API driver (cancellation flows via ctx).
func (s *APISession) Interrupt() error { return nil }

// Close marks the session closed and releases message history.
func (s *APISession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.messages = nil
	s.mu.Unlock()
	return nil
}

func hasRetryablePatchError(respJSON json.RawMessage) bool {
	var parsed PatchResponse
	if json.Unmarshal(respJSON, &parsed) != nil {
		return false
	}
	for _, r := range parsed.Results {
		if !r.Applied && (r.Error == ErrCodeRevisionConflict || r.Error == ErrCodeSegmentLiveLocked || r.Error == ErrCodeTruncatedDraft || r.Error == ErrCodeReplaceAllNotFinal) {
			return true
		}
	}
	return false
}

func cloneToolMessages(in []llm.ToolMessage) []llm.ToolMessage {
	out := make([]llm.ToolMessage, len(in))
	for i, m := range in {
		cp := m
		if len(m.Images) > 0 {
			cp.Images = make([]domain.ImageAttachment, len(m.Images))
			copy(cp.Images, m.Images)
		}
		if len(m.ToolCalls) > 0 {
			cp.ToolCalls = make([]llm.ToolCall, len(m.ToolCalls))
			copy(cp.ToolCalls, m.ToolCalls)
		}
		out[i] = cp
	}
	return out
}

func isCanvasImageUnsupportedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, token := range []string{
		"image_url",
		"does not support image",
		"not support image",
		"image input",
		"images are not supported",
		"multimodal",
		"vision is not supported",
		"vision not supported",
		"unsupported content type",
		"invalid content type",
		"unknown variant `image`",
		"no endpoints found that support image",
	} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return false
}
