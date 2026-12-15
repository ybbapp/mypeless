package agentcli

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceDiff(t *testing.T) {
	before := map[string][]byte{"polish.md": []byte("- keep\n- old"), "vocabulary.md": []byte("- one\n- a -> b"), "same.md": nil}
	after := map[string][]byte{"polish.md": []byte("# title\n- new\n- keep"), "scenes/chat.md": []byte("- hello\n- world"), "vocabulary.md": []byte("- a -> c\n- one\n- two"), "same.md": nil, "other.md": []byte("- ignored")}
	diff := diffFiles(before, after)
	if diff.RulesChanged != 4 || diff.WordsChanged != 3 || !slices.Equal(diff.ChangedFiles, []string{"other.md", "polish.md", "scenes/chat.md", "vocabulary.md"}) {
		t.Fatal(diff)
	}
}

func TestFileDiffDetails(t *testing.T) {
	before := map[string][]byte{"scenes/old.md": []byte("---\nname: old\n---\nrule one\n\nrule two"), "vocabulary.md": []byte("- keep\n- old\n- next")}
	after := map[string][]byte{"polish.md": []byte("new rule"), "vocabulary.md": []byte("- keep\n- new\n- next")}
	diff := diffFiles(before, after)
	if diff.RulesAdded != 1 || diff.RulesRemoved != 2 || diff.WordsAdded != 1 || diff.WordsRemoved != 1 || len(diff.Diffs) != 3 {
		t.Fatal(diff)
	}
	added, deleted, modified := diff.Diffs[0], diff.Diffs[1], diff.Diffs[2]
	if added.Status != "added" || added.Lines[0] != "+ new rule" || deleted.Status != "deleted" || deleted.Removed != 6 || !slices.Contains(deleted.Lines, "- rule two") || modified.Status != "modified" || !slices.Equal(modified.Lines, []string{"  - keep", "- - old", "+ - new", "  - next"}) {
		t.Fatal(diff)
	}
	runner, _, _ := scriptRunner(t, "")
	now := time.Now()
	logs := make([]string, 15)
	logs[3] = "first kept"
	runner.record(RunState{StartedAt: now, FinishedAt: now.Add(8200 * time.Millisecond), LogLines: logs, Diffs: diff.Diffs, RulesRemoved: diff.RulesRemoved})
	record := runner.History()[0]
	if record.DurationMS != 8200 || record.RulesRemoved != 2 || len(record.LogTail) != 12 || record.LogTail[0] != "first kept" || !slices.Equal(record.Diffs[2].Lines, modified.Lines) {
		t.Fatal(record)
	}
}

func TestFileDiffLimits(t *testing.T) {
	large := []byte(strings.Repeat("rule\n", 450))
	diff := diffFiles(nil, map[string][]byte{"polish.md": large, "scenes/chat.md": large, "scenes/mail.md": large})
	total := 0
	for _, file := range diff.Diffs {
		total += len(file.Lines)
		if file.Added != 450 || len(file.Lines) > 40 || file.Lines[len(file.Lines)-1] != "... (truncated)" {
			t.Fatal(file)
		}
	}
	if total != 100 || diff.RulesAdded != 1350 {
		t.Fatal(total, diff.RulesAdded)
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
