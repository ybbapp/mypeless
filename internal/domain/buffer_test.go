package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSettingsBufferFlagsLegacyCompatibility(t *testing.T) {
	// Legacy JSON without buffer fields must default both flags to false.
	s := DefaultSettings()
	if err := json.Unmarshal([]byte(`{"autoInject":true}`), &s); err != nil {
		t.Fatalf("unmarshal legacy settings: %v", err)
	}
	if s.VoiceBufferMode || s.BufferKeepOpenAfterSend {
		t.Fatalf("legacy settings flags = (%v, %v), want (false, false)", s.VoiceBufferMode, s.BufferKeepOpenAfterSend)
	}

	// Default zero values should be omitted when serialized.
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal default settings: %v", err)
	}
	if strings.Contains(string(raw), "voiceBufferMode") || strings.Contains(string(raw), "bufferKeepOpenAfterSend") {
		t.Fatalf("expected buffer flags omitted when false, got %s", raw)
	}

	// Explicit true values round-trip cleanly.
	s.VoiceBufferMode = true
	s.BufferKeepOpenAfterSend = true
	raw, err = json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal enabled settings: %v", err)
	}
	var got Settings
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal enabled settings: %v", err)
	}
	if !got.VoiceBufferMode || !got.BufferKeepOpenAfterSend {
		t.Fatalf("round-tripped flags = (%v, %v), want (true, true)", got.VoiceBufferMode, got.BufferKeepOpenAfterSend)
	}
}

func TestBufferSnapshotCloneIsolation(t *testing.T) {
	orig := BufferSnapshot{
		SessionID: "sess-1",
		Phase:     BufferEditing,
		Visible:   true,
		DraftRev:  3,
		DraftText: "方案 B",
		DiffHighlights: []CanvasSpan{
			{Text: "方案 B", Kind: "correction", Original: "方案 A"},
		},
		Conflict: &BufferConflict{
			BaseRev:   2,
			Proposed:  "方案 B（新）",
			Summary:   "方案 A 改为方案 B",
			NewSpeech: "改成方案 B",
		},
		Message: Message{Key: "buffer.merged", Args: []any{"Cursor"}},
	}

	cloned := orig.Clone()
	cloned.DraftText = "mutated"
	cloned.DiffHighlights[0].Text = "mutated span"
	cloned.Conflict.Proposed = "mutated conflict"
	cloned.Message.Args[0] = "Slack"

	if orig.DraftText != "方案 B" {
		t.Fatalf("orig.DraftText = %q, want %q", orig.DraftText, "方案 B")
	}
	if orig.DiffHighlights[0].Text != "方案 B" {
		t.Fatalf("orig.DiffHighlights mutated to %q", orig.DiffHighlights[0].Text)
	}
	if orig.Conflict.Proposed != "方案 B（新）" {
		t.Fatalf("orig.Conflict mutated to %q", orig.Conflict.Proposed)
	}
	if orig.Message.Args[0] != "Cursor" {
		t.Fatalf("orig.Message.Args mutated to %v", orig.Message.Args[0])
	}

	// Nil slices/pointers remain nil after Clone.
	var empty BufferSnapshot
	emptyClone := empty.Clone()
	if emptyClone.DiffHighlights != nil || emptyClone.Conflict != nil || emptyClone.Message.Args != nil {
		t.Fatalf("empty clone unexpectedly allocated: %+v", emptyClone)
	}
}

func TestAppSnapshotCloneIsolation(t *testing.T) {
	orig := AppSnapshot{
		Revision: 7,
		Sync: SyncSnapshot{
			LastErrorArgs: []any{"disk"},
		},
		Capsule: CapsuleState{
			Levels:       []float32{0.1, 0.5},
			Message:      Message{Key: "capsule.ok", Args: []any{"ok"}},
			LiveRevision: &LiveRevision{Revision: 2, OldText: "a", NewText: "b"},
		},
		Buffer: BufferSnapshot{
			SessionID:      "sess-2",
			Phase:          BufferMerging,
			DiffHighlights: []CanvasSpan{{Text: "hi", Kind: "term"}},
			Conflict:       &BufferConflict{BaseRev: 1, Proposed: "next"},
			Message:        Message{Key: "buffer.merging", Args: []any{1}},
		},
	}

	cloned := orig.Clone()
	cloned.Sync.LastErrorArgs[0] = "net"
	cloned.Capsule.Levels[0] = 0.9
	cloned.Capsule.Message.Args[0] = "changed"
	cloned.Capsule.LiveRevision.NewText = "z"
	cloned.Buffer.DiffHighlights[0].Text = "bye"
	cloned.Buffer.Conflict.Proposed = "other"
	cloned.Buffer.Message.Args[0] = 99

	if orig.Sync.LastErrorArgs[0] != "disk" ||
		orig.Capsule.Levels[0] != 0.1 ||
		orig.Capsule.Message.Args[0] != "ok" ||
		orig.Capsule.LiveRevision.NewText != "b" ||
		orig.Buffer.DiffHighlights[0].Text != "hi" ||
		orig.Buffer.Conflict.Proposed != "next" ||
		orig.Buffer.Message.Args[0] != 1 {
		t.Fatalf("AppSnapshot.Clone leaked mutation into original: %+v", orig)
	}
}
