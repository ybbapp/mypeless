package agentcli

import (
	"slices"
	"testing"
	"time"
)

func TestMaintenanceDiff(t *testing.T) {
	before := map[string][]byte{"polish.md": []byte("- keep\n- old"), "vocabulary.md": []byte("- one\n- a -> b"), "same.md": nil}
	after := map[string][]byte{"polish.md": []byte("# title\n- new\n- keep"), "scenes/chat.md": []byte("- hello\n- world"), "vocabulary.md": []byte("- a -> c\n- one\n- two"), "same.md": nil, "other.md": []byte("- ignored")}
	diff := diffFiles(before, after)
	if diff.RulesChanged != 3 || diff.WordsChanged != 2 || !slices.Equal(diff.ChangedFiles, []string{"other.md", "polish.md", "scenes/chat.md", "vocabulary.md"}) {
		t.Fatal(diff)
	}
}

func TestHistoryRetention(t *testing.T) {
	runner, _, _ := scriptRunner(t, "")
	for index := range 22 {
		runner.record(RunState{StartedAt: time.Unix(int64(index), 0), WordsChanged: index})
	}
	reopened := NewRunner(nil)
	reopened.HistoryPath = runner.HistoryPath
	records := reopened.History()
	if len(records) != 20 || records[0].WordsChanged != 21 || records[19].WordsChanged != 2 || records[0].ID == records[1].ID {
		t.Fatal(records)
	}
}

func TestDiffHook(t *testing.T) {
	runner, cfg, req := scriptRunner(t, "echo changed > polish.md")
	runner.DiffHook = func(before, after map[string][]byte) MaintenanceDiff {
		if len(before) == 0 && string(after["polish.md"]) == "changed\n" {
			return MaintenanceDiff{RulesChanged: 9}
		}
		return MaintenanceDiff{}
	}
	done := make(chan RunState, 1)
	runner.Start(t.Context(), cfg, req, "manual", func(state RunState) { done <- state })
	if state := nextState(t, done); state.RulesChanged != 9 || runner.History()[0].RulesChanged != 9 {
		t.Fatal(state)
	}
}
