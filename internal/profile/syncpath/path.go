package syncpath

import (
	"regexp"
	"strings"
)

const MaxBytes = 64 << 10

// MaintenanceState is the syncable profile stamp for cross-device maintenance.
const MaintenanceState = "maintenance.json"
const VocabFeedback = "vocab-feedback.json"

var scene = regexp.MustCompile(`^scenes/[\pL\pN_-][\pL\pN\pM_.-]*\.md$`)

func Scene(rel string) bool {
	return len(rel) <= len("scenes/")+255 && !strings.Contains(rel, "..") && scene.MatchString(rel) && !strings.EqualFold(rel, "scenes/AGENTS.md")
}

func Valid(rel string) bool {
	return rel == "polish.md" || rel == "vocabulary.md" || rel == VocabFeedback || rel == MaintenanceState || Scene(rel)
}
