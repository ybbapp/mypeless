package agentcli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
)

type FileDiff struct {
	Path    string   `json:"path"`
	Status  string   `json:"status"`
	Added   int      `json:"added"`
	Removed int      `json:"removed"`
	Lines   []string `json:"lines,omitempty"`
}

type MaintenanceDiff struct {
	RulesAdded   int        `json:"rulesAdded,omitempty"`
	RulesRemoved int        `json:"rulesRemoved,omitempty"`
	WordsAdded   int        `json:"wordsAdded,omitempty"`
	WordsRemoved int        `json:"wordsRemoved,omitempty"`
	Diffs        []FileDiff `json:"diffs,omitempty"`
	RulesChanged int        `json:"rulesChanged"`
	WordsChanged int        `json:"wordsChanged"`
	ChangedFiles []string   `json:"changedFiles,omitempty"`
}

type MaintenanceRecord struct {
	TokensPerSec  float64               `json:"tokensPerSec,omitempty"`
	Usage         *pricing.TokenUsage   `json:"usage,omitempty"`
	Cost          *pricing.CostEstimate `json:"cost,omitempty"`
	DurationMS    int64                 `json:"durationMs,omitempty"`
	RulesAdded    int                   `json:"rulesAdded,omitempty"`
	RulesRemoved  int                   `json:"rulesRemoved,omitempty"`
	WordsAdded    int                   `json:"wordsAdded,omitempty"`
	WordsRemoved  int                   `json:"wordsRemoved,omitempty"`
	Diffs         []FileDiff            `json:"diffs,omitempty"`
	LogTail       []string              `json:"logTail,omitempty"`
	ID            string                `json:"id"`
	StartedAt     time.Time             `json:"startedAt"`
	FinishedAt    time.Time             `json:"finishedAt"`
	Trigger       string                `json:"trigger"`
	Status        string                `json:"status"`
	AgentProvider string                `json:"agentProvider"`
	AgentName     string                `json:"agentName"`
	RulesChanged  int                   `json:"rulesChanged"`
	WordsChanged  int                   `json:"wordsChanged"`
	ChangedFiles  []string              `json:"changedFiles,omitempty"`
	Summary       string                `json:"summary,omitempty"`
}

func snapshot(dir string) map[string][]byte {
	files := make(map[string][]byte)
	if dir == "" {
		return files
	}
	filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(path), ".md") {
			if data, err := os.ReadFile(path); err == nil {
				rel, _ := filepath.Rel(dir, path)
				files[filepath.ToSlash(rel)] = data
			}
		}
		return nil
	})
	return files
}

func diffFiles(before, after map[string][]byte) MaintenanceDiff {
	var diff MaintenanceDiff
	for path, data := range after {
		old, exists := before[path]
		if exists && bytes.Equal(old, data) {
			continue
		}
		diff.ChangedFiles = append(diff.ChangedFiles, path)
	}
	for path := range before {
		if _, exists := after[path]; !exists {
			diff.ChangedFiles = append(diff.ChangedFiles, path)
		}
	}
	slices.Sort(diff.ChangedFiles)
	remaining := 100
	for _, path := range diff.ChangedFiles {
		old, existed := before[path]
		data, exists := after[path]
		file := FileDiff{Path: path, Status: "modified"}
		if !existed {
			file.Status = "added"
		} else if !exists {
			file.Status = "deleted"
		}
		left, right := markdownLines(old), markdownLines(data)
		file.compare(left, right, min(40, remaining))
		remaining -= len(file.Lines)
		diff.Diffs = append(diff.Diffs, file)
		scene, _ := filepath.Match("scenes/*.md", path)
		switch {
		case path == "vocabulary.md":
			diff.WordsAdded, diff.WordsRemoved = itemChanges(left, right, true)
		case path == "polish.md" || scene:
			added, removed := itemChanges(left, right, false)
			diff.RulesAdded += added
			diff.RulesRemoved += removed
		}
	}
	diff.RulesChanged = diff.RulesAdded + diff.RulesRemoved
	diff.WordsChanged = diff.WordsAdded + diff.WordsRemoved
	return diff
}

func markdownLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
}

func itemChanges(before, after []string, vocabulary bool) (added, removed int) {
	counts := make(map[string]int)
	for index, lines := range [][]string{before, after} {
		if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
			if end := slices.IndexFunc(lines[1:], func(line string) bool { return strings.TrimSpace(line) == "---" }); end >= 0 {
				lines = lines[end+2:]
			}
		}
		for _, line := range lines {
			value := strings.TrimSpace(line)
			if vocabulary {
				if !strings.HasPrefix(value, "- ") {
					continue
				}
				value = strings.TrimSpace(value[2:])
			}
			if value == "" || value == "---" || strings.HasPrefix(value, "# ") {
				continue
			}
			if index == 0 {
				counts[value]++
			} else if counts[value] > 0 {
				counts[value]--
			} else {
				added++
			}
		}
	}
	for _, count := range counts {
		removed += count
	}
	return added, removed
}

var historyMu sync.Mutex

func (runner *Runner) History() []MaintenanceRecord {
	historyMu.Lock()
	defer historyMu.Unlock()
	return runner.readHistory()
}

func (runner *Runner) readHistory() []MaintenanceRecord {
	data, err := os.ReadFile(runner.HistoryPath)
	var records []MaintenanceRecord
	if err != nil || json.Unmarshal(data, &records) != nil {
		return nil
	}
	return records[:min(len(records), 20)]
}

func (state RunState) Record() MaintenanceRecord {
	duration := max(0, state.FinishedAt.Sub(state.StartedAt).Milliseconds())
	var rate float64
	if state.Usage != nil {
		rate = domain.TokenRate(state.Usage.OutputTokens, duration)
	}
	return MaintenanceRecord{
		Usage: state.Usage, Cost: state.Cost,
		DurationMS: duration, TokensPerSec: rate, LogTail: state.LogLines[max(0, len(state.LogLines)-12):],
		RulesAdded: state.RulesAdded, RulesRemoved: state.RulesRemoved, WordsAdded: state.WordsAdded, WordsRemoved: state.WordsRemoved, Diffs: state.Diffs,
		ID: state.StartedAt.UTC().Format(time.RFC3339Nano), StartedAt: state.StartedAt, FinishedAt: state.FinishedAt,
		Trigger: state.Trigger, Status: state.Status, AgentProvider: state.AgentProvider, AgentName: state.AgentName,
		RulesChanged: state.RulesChanged, WordsChanged: state.WordsChanged, ChangedFiles: state.ChangedFiles, Summary: state.Summary,
	}
}

func (runner *Runner) record(state RunState) {
	historyMu.Lock()
	defer historyMu.Unlock()
	records := append([]MaintenanceRecord{state.Record()}, runner.readHistory()...)
	dir := filepath.Dir(runner.HistoryPath)
	if runner.HistoryPath == "" || os.MkdirAll(dir, 0700) != nil {
		return
	}
	file, err := os.CreateTemp(dir, ".maintenance-*")
	if err != nil {
		return
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(records[:min(len(records), 20)])
	if closeErr := file.Close(); err == nil && closeErr == nil {
		os.Rename(file.Name(), runner.HistoryPath)
	}
}
