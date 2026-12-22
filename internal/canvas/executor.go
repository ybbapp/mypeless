package canvas

import (
	"context"
	"encoding/json"
	"strings"
)

// ToolExecutor dispatches dynamic tool calls (subtitle_patch, subtitle_status,
// subtitle_read) directly against a SubtitleDocument.
type ToolExecutor struct {
	doc                *SubtitleDocument
	epoch              uint64
	batchSegIDs        []string
	allowFullASRReplay bool
	isFinal            bool
}

// NewToolExecutor creates a ToolExecutor scoped to doc.
func NewToolExecutor(doc *SubtitleDocument, _ string) *ToolExecutor {
	return &ToolExecutor{
		doc: doc,
	}
}

// WithBatch updates the active turn's epoch and batch segment IDs (for is_back_edit detection).
func (e *ToolExecutor) WithBatch(epoch uint64, segIDs []string) {
	e.epoch = epoch
	e.batchSegIDs = segIDs
}

// WithReplayAllowed controls whether subtitle_patch may honor request_full_asr=true.
func (e *ToolExecutor) WithReplayAllowed(allow bool) {
	e.allowFullASRReplay = allow
}

// WithFinal marks whether the active turn is the whole-draft finalization pass.
func (e *ToolExecutor) WithFinal(isFinal bool) {
	e.isFinal = isFinal
}

type statusArgs struct {
	Phase       string `json:"phase"`
	TargetSegID string `json:"target_seg_id"`
	Note        string `json:"note"`
}

// Execute runs a single tool call and returns its JSON result and ok flag.
func (e *ToolExecutor) Execute(_ context.Context, tool string, rawArgs json.RawMessage) (json.RawMessage, bool) {
	switch tool {
	case "subtitle_patch":
		var args struct {
			Ops            []PatchOp `json:"ops"`
			RequestFullASR bool      `json:"request_full_asr,omitempty"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return marshalToolJSON(map[string]any{
				"ok":    false,
				"error": "invalid_arguments: " + err.Error(),
			}), false
		}
		if args.RequestFullASR {
			if e.allowFullASRReplay {
				if e.epoch != 0 && e.epoch != e.doc.Epoch() {
					return marshalToolJSON(PatchResponse{
						OK:         false,
						Error:      ErrCodeEpochMismatch,
						Epoch:      e.doc.Epoch(),
						DocVersion: e.doc.DocVersion(),
					}), false
				}
				return marshalToolJSON(PatchResponse{
					OK:             true,
					RequestFullASR: true,
					Epoch:          e.doc.Epoch(),
					DocVersion:     e.doc.DocVersion(),
					Results:        []PatchResult{},
				}), true
			}
			if len(args.Ops) == 0 {
				return marshalToolJSON(map[string]any{
					"ok":    false,
					"error": "full_asr_replay_not_allowed",
				}), false
			}
		}
		resp := e.doc.ApplyPatch(PatchRequest{
			Epoch:       e.epoch,
			Ops:         args.Ops,
			BatchSegIDs: e.batchSegIDs,
			IsFinal:     e.isFinal,
		})
		return marshalToolJSON(resp), resp.OK

	case "subtitle_status":
		var args statusArgs
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return marshalToolJSON(map[string]any{
				"ok":    false,
				"error": "invalid_arguments: " + err.Error(),
			}), false
		}
		busy := args.Phase == "editing" || args.Phase == "translating"
		labelKey := ""
		if busy {
			labelKey = "capsule.canvasCalibrating"
		}
		e.doc.setActivity(e.epoch, busy, strings.TrimSpace(args.TargetSegID), labelKey)
		return marshalToolJSON(map[string]any{
			"ok":          true,
			"doc_version": e.doc.DocVersion(),
			"status":      args,
		}), true

	case "subtitle_read":
		var args ReadRequest
		if len(rawArgs) > 0 {
			_ = json.Unmarshal(rawArgs, &args)
		}
		resp := e.doc.Read(args)
		return marshalToolJSON(resp), true

	default:
		return marshalToolJSON(map[string]any{
			"ok":    false,
			"error": "unknown_tool:" + tool,
		}), false
	}
}

func marshalToolJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{"ok":false,"error":"marshal_failed"}`)
	}
	return data
}
