package canvas

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

// ToolExecutor dispatches dynamic tool calls (subtitle_patch, subtitle_status,
// subtitle_read) directly against a SubtitleDocument.
type ToolExecutor struct {
	doc         *SubtitleDocument
	driverName  string
	epoch       uint64
	batchSegIDs []string
}

// NewToolExecutor creates a ToolExecutor scoped to doc.
func NewToolExecutor(doc *SubtitleDocument, driverName string) *ToolExecutor {
	return &ToolExecutor{
		doc:        doc,
		driverName: driverName,
	}
}

// WithBatch updates the active turn's epoch and batch segment IDs (for is_back_edit detection).
func (e *ToolExecutor) WithBatch(epoch uint64, segIDs []string) {
	e.epoch = epoch
	e.batchSegIDs = segIDs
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
			Ops []PatchOp `json:"ops"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return marshalToolJSON(map[string]any{
				"ok":    false,
				"error": "invalid_arguments: " + err.Error(),
			}), false
		}
		resp := e.doc.ApplyPatch(PatchRequest{
			Epoch:       e.epoch,
			Ops:         args.Ops,
			BatchSegIDs: e.batchSegIDs,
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
		e.doc.SetAgentStatus(domain.AgentCanvasStatus{
			Busy:      busy,
			Driver:    e.driverName,
			TargetSeg: strings.TrimSpace(args.TargetSegID),
			LabelKey:  labelKey,
		})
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
