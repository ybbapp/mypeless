package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSettingsPauseChunkAndLiveStreamingDefaultsAndMigration(t *testing.T) {
	t.Run("zero-value and DefaultSettings enable pause chunking and disable live streaming", func(t *testing.T) {
		for name, s := range map[string]Settings{
			"zero":    {},
			"default": DefaultSettings(),
		} {
			if !s.PauseChunkASREnabled() {
				t.Fatalf("%s: expected PauseChunkASREnabled true", name)
			}
			if s.LiveStreamingEnabled() || s.LiveCanvasEnabled() {
				t.Fatalf("%s: expected LiveStreamingEnabled/LiveCanvasEnabled false", name)
			}
		}

		s := DefaultSettings()
		s.DisablePauseChunkASR = true
		if s.PauseChunkASREnabled() {
			t.Fatal("expected PauseChunkASREnabled false when DisablePauseChunkASR is true")
		}
		s.LiveStreaming = true
		if !s.LiveStreamingEnabled() || !s.LiveCanvasEnabled() {
			t.Fatal("expected LiveStreamingEnabled and LiveCanvasEnabled true when LiveStreaming is true")
		}
	})

	t.Run("legacy liveCanvas true migrates to liveStreaming true and clears legacy field", func(t *testing.T) {
		var s Settings
		if err := json.Unmarshal([]byte(`{"liveCanvas":true}`), &s); err != nil {
			t.Fatal(err)
		}
		if !s.LiveStreaming || !s.LiveStreamingEnabled() || !s.LiveCanvasEnabled() {
			t.Fatalf("expected migrated LiveStreaming=true, got %+v", s)
		}
		if s.LiveCanvas {
			t.Fatal("expected legacy LiveCanvas cleared after migration")
		}
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"liveCanvas"`) {
			t.Fatalf("re-marshaled settings must omit legacy liveCanvas: %s", data)
		}
		if !strings.Contains(string(data), `"liveStreaming":true`) {
			t.Fatalf("re-marshaled settings missing liveStreaming:true: %s", data)
		}
	})

	t.Run("explicit liveStreaming false overrides legacy liveCanvas true", func(t *testing.T) {
		var s Settings
		if err := json.Unmarshal([]byte(`{"liveCanvas":true,"liveStreaming":false}`), &s); err != nil {
			t.Fatal(err)
		}
		if s.LiveStreaming || s.LiveStreamingEnabled() || s.LiveCanvas {
			t.Fatalf("expected explicit liveStreaming:false to win, got LiveStreaming=%v LiveCanvas=%v", s.LiveStreaming, s.LiveCanvas)
		}
	})

	t.Run("codex legacy codexDisableLiveCanvas false no longer enables live streaming", func(t *testing.T) {
		var s Settings
		if err := json.Unmarshal([]byte(`{"llm":{"provider":"codex"},"codexDisableLiveCanvas":false}`), &s); err != nil {
			t.Fatal(err)
		}
		if s.LiveStreamingEnabled() || s.LiveCanvasEnabled() {
			t.Fatalf("expected Codex default LiveStreamingEnabled false, got %+v", s)
		}
	})
}

func TestAppSnapshotCloneCopiesPreparedChunkCounters(t *testing.T) {
	orig := AppSnapshot{
		Capsule: CapsuleState{
			PreparedChunks:     3,
			PreparedChunkPulse: 5,
		},
	}
	cloned := orig.Clone()
	orig.Capsule.PreparedChunks = 9
	orig.Capsule.PreparedChunkPulse = 10
	if cloned.Capsule.PreparedChunks != 3 || cloned.Capsule.PreparedChunkPulse != 5 {
		t.Fatalf("cloned counters mutated or not copied: %+v", cloned.Capsule)
	}
}
