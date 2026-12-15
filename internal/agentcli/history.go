package agentcli

import (
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type MaintenanceDiff struct {
	RulesChanged int      `json:"rulesChanged"`
	WordsChanged int      `json:"wordsChanged"`
	ChangedFiles []string `json:"changedFiles,omitempty"`
}

type MaintenanceRecord struct {
	ID            string    `json:"id"`
	StartedAt     time.Time `json:"startedAt"`
	FinishedAt    time.Time `json:"finishedAt"`
	Trigger       string    `json:"trigger"`
	Status        string    `json:"status"`
	AgentProvider string    `json:"agentProvider"`
	AgentName     string    `json:"agentName"`
	RulesChanged  int       `json:"rulesChanged"`
	WordsChanged  int       `json:"wordsChanged"`
	ChangedFiles  []string  `json:"changedFiles,omitempty"`
	Summary       string    `json:"summary,omitempty"`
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
		if exists && sha256.Sum256(old) == sha256.Sum256(data) {
			continue
		}
		diff.ChangedFiles = append(diff.ChangedFiles, path)
		scene, _ := filepath.Match("scenes/*.md", path)
		switch {
		case path == "vocabulary.md":
			diff.WordsChanged += addedItems(old, data)
		case path == "polish.md" || scene:
			diff.RulesChanged += addedItems(old, data)
		}
	}
	slices.Sort(diff.ChangedFiles)
	return diff
}

func addedItems(before, after []byte) int {
	counts := make(map[string]int)
	added := 0
	for index, data := range [][]byte{before, after} {
		for line := range strings.SplitSeq(string(data), "\n") {
			value, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
			value = strings.TrimSpace(value)
			if !ok || value == "" {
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
	return added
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

func (runner *Runner) record(state RunState) {
	historyMu.Lock()
	defer historyMu.Unlock()
	record := MaintenanceRecord{
		ID: state.StartedAt.UTC().Format(time.RFC3339Nano), StartedAt: state.StartedAt, FinishedAt: state.FinishedAt,
		Trigger: state.Trigger, Status: state.Status, AgentProvider: state.AgentProvider, AgentName: state.AgentName,
		RulesChanged: state.RulesChanged, WordsChanged: state.WordsChanged, ChangedFiles: state.ChangedFiles, Summary: state.Summary,
	}
	records := append([]MaintenanceRecord{record}, runner.readHistory()...)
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
