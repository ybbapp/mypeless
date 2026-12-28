package canvas

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
)

var (
	// ErrCodexUnavailable indicates the codex binary is missing, unauthenticated, or failed to start.
	ErrCodexUnavailable = codexrpc.ErrCodexUnavailable
	// ErrCodexIsolationFailed indicates thread/start did not confirm isolated dynamic tools mode.
	ErrCodexIsolationFailed = codexrpc.ErrCodexIsolationFailed
	// ErrCodexThreadDirty indicates the underlying thread has an unsettled turn and must be replaced.
	ErrCodexThreadDirty = codexrpc.ErrCodexThreadDirty
)

// CodexConfig aliases the shared codexrpc process pool configuration.
type CodexConfig = codexrpc.CodexConfig

// CodexPool aliases the shared persistent codex app-server --stdio pool.
type CodexPool = codexrpc.CodexPool

// NewCodexPool creates a reusable pool for codex app-server --stdio.
func NewCodexPool(cfg CodexConfig) *CodexPool {
	return codexrpc.NewCodexPool(cfg)
}

// CodexSession implements DriverSession over one isolated ephemeral codexrpc.Thread.
type CodexSession struct {
	thread *codexrpc.Thread
}

// OpenCodexSession opens a new isolated ephemeral canvas session from pool
// using smart auto-selection for model and reasoning effort.
func OpenCodexSession(ctx context.Context, pool *CodexPool, init SessionInit) (*CodexSession, error) {
	return OpenCodexSessionWithOptions(ctx, pool, init, "", "")
}

// OpenCodexSessionWithOptions opens a new isolated ephemeral canvas session from
// pool with optional explicit model and reasoning effort overrides (empty uses
// smart auto-selection).
func OpenCodexSessionWithOptions(ctx context.Context, pool *CodexPool, init SessionInit, model, effort string) (*CodexSession, error) {
	if pool == nil {
		return nil, ErrCodexUnavailable
	}
	tools := init.Tools
	if tools == nil {
		tools = []ToolSpec{}
	}
	thread, err := pool.OpenThread(ctx, codexrpc.ThreadInit{RotationReason: init.RotationReason,
		BaseInstructions:      init.BaseInstructions,
		DeveloperInstructions: init.DeveloperInstructions,
		Tools:                 tools,
		Model:                 model,
		ReasoningEffort:       effort,
	})
	if err != nil {
		return nil, err
	}
	return &CodexSession{thread: thread}, nil
}

// DriverName returns "codex".
func (s *CodexSession) DriverName() string { return "codex" }

// ThreadID returns the ephemeral thread identifier.
func (s *CodexSession) ThreadID() string { return s.thread.ID() }

// Model returns the active model reported by thread/start or model/list.
func (s *CodexSession) Model() string { return s.thread.Model() }

// ModelDisplayName returns the human-readable model label for overlay display.
func (s *CodexSession) ModelDisplayName() string {
	return codexrpc.FormatModelDisplayName(s.thread.Model(), "")
}

// Effort returns the automatically selected lowest reasoning effort.
func (s *CodexSession) Effort() string { return s.thread.Effort() }

// ProcessPID returns the PID of the shared app-server subprocess.
func (s *CodexSession) ProcessPID() int { return s.thread.ProcessPID() }

// Dirty reports whether the underlying Codex thread has an unsettled or
// interrupted turn and must be replaced before starting another turn.
func (s *CodexSession) Dirty() bool {
	if s == nil || s.thread == nil {
		return true
	}
	return s.thread.Dirty()
}

// Healthy reports whether the underlying Codex thread is clean and reusable.
func (s *CodexSession) Healthy() bool {
	if s == nil || s.thread == nil {
		return false
	}
	return s.thread.Healthy()
}

// RunTurn dispatches a DeltaTurn, handles synchronous item/tool/call callbacks,
// tracks token usage, and exits early on both live and final turns once
// subtitle_patch cleanly applies changes (skipping the tail 'ok' round-trip).
func (s *CodexSession) RunTurn(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
	var raw strings.Builder
	batchSet := make(map[string]bool, len(turn.Segments))
	allAlreadyEdited := len(turn.Segments) > 0
	for _, seg := range turn.Segments {
		batchSet[seg.ID] = true
		raw.WriteString(seg.RawText)
		if seg.State != domain.SegmentEdited {
			allAlreadyEdited = false
		}
	}
	allowCleanNoOp := turn.Final && allAlreadyEdited
	appliedSet := make(map[string]bool, len(turn.Segments))
	requestFullASR := false

	kind := "live_canvas"
	if turn.Final {
		kind = "final_canvas"
	}
	var turnImages []domain.ImageAttachment
	if turn.Final && len(turn.Images) > 0 {
		turnImages = turn.Images
	}
	res, err := s.thread.RunToolTurn(ctx, codexrpc.ToolTurnOptions{
		Input:          FormatDeltaEnvelope(turn),
		Images:         turnImages,
		Kind:           kind,
		RawInput:       raw.String(),
		ContextSummary: turn.Context,
		SceneID:        turn.SceneID,
		OutputText:     turn.outputText,
		RejectDirty:    true,
		EarlyExit: func(tool string, respJSON json.RawMessage) bool {
			if tool == "subtitle_patch" {
				if parsed, _, ok := recordAppliedSegs(respJSON, appliedSet); ok && parsed.OK && parsed.RequestFullASR {
					requestFullASR = true
					return true
				}
				return shouldEarlyExitPatch(respJSON, batchSet, appliedSet, allowCleanNoOp)
			}
			return false
		},
	}, func(ctx context.Context, tool string, args json.RawMessage) (json.RawMessage, bool) {
		if onTool == nil {
			return nil, false
		}
		return onTool(ctx, tool, args)
	})

	patched := make([]string, 0, len(appliedSet))
	for id := range appliedSet {
		patched = append(patched, id)
	}
	return TurnMeta{
		Driver:           "codex",
		Model:            s.ModelDisplayName(),
		EarlyExit:        res.EarlyExit,
		ContextTokens:    res.ContextTokens,
		CacheUnknown:     res.CacheUnknown,
		EstimatedTokens:  res.EstimatedTokens,
		InputTokens:      res.InputTokens,
		CachedTokens:     res.CachedTokens,
		CacheWriteTokens: res.CacheWriteTokens,
		OutputTokens:     res.OutputTokens,
		ReasoningTokens:  res.ReasoningTokens,
		DurationMS:       res.DurationMS,
		PatchedSegIDs:    patched,
		RequestFullASR:   requestFullASR,
	}, err
}

// Interrupt sends turn/interrupt to the active thread without killing the shared process.
func (s *CodexSession) Interrupt() error {
	return s.thread.Interrupt()
}

// Close ends this session reference (leaving the pooled app-server process alive for reuse).
func (s *CodexSession) Close() error {
	return s.thread.Close()
}

func recordAppliedSegs(respJSON json.RawMessage, applied map[string]bool) (PatchResponse, int, bool) {
	var parsed PatchResponse
	if json.Unmarshal(respJSON, &parsed) != nil {
		return PatchResponse{}, 0, false
	}
	appliedCount := 0
	for _, r := range parsed.Results {
		if r.Applied {
			appliedCount++
			if r.SegID != "" {
				applied[r.SegID] = true
			}
			if r.MergedInto != "" {
				applied[r.MergedInto] = true
			}
		}
	}
	return parsed, appliedCount, true
}

func shouldEarlyExitPatch(respJSON json.RawMessage, batchSet, appliedSet map[string]bool, allowCleanNoOp bool) bool {
	parsed, appliedCount, ok := recordAppliedSegs(respJSON, appliedSet)
	if !ok {
		return false
	}
	if !parsed.OK || hasRetryablePatchError(respJSON) {
		return false
	}
	if parsed.RequestFullASR {
		return true
	}
	if allowCleanNoOp && len(parsed.Results) == 0 {
		return true
	}
	return allBatchSegsApplied(batchSet, appliedSet) || appliedCount > 0
}

func allBatchSegsApplied(batch, applied map[string]bool) bool {
	if len(batch) == 0 {
		return false
	}
	for id := range batch {
		if !applied[id] {
			return false
		}
	}
	return true
}
