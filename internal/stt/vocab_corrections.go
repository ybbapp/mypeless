package stt

import (
	"slices"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.VocabularyCorrectionsEditor = (*Vocabulary)(nil)

var correctionSeparators = []string{"->", "=>", "→"}

func (v *Vocabulary) Corrections() []domain.VocabularyCorrection {
	v.mu.Lock()
	defer v.mu.Unlock()
	result := make([]domain.VocabularyCorrection, 0, len(v.state.Corrections))
	for _, entry := range v.state.Corrections {
		if entry.Deleted {
			continue
		}
		source := "learned"
		if entry.Pinned || entry.Blocked {
			source = "manual"
		}
		result = append(result, domain.VocabularyCorrection{
			From: entry.From, To: entry.To, Count: entry.Count, LastUsed: lastUsed(entry.Last),
			Pinned: entry.Pinned, Blocked: entry.Blocked, DeviceID: entry.DeviceID, Source: source,
		})
	}
	slices.SortFunc(result, func(a, b domain.VocabularyCorrection) int { return strings.Compare(a.From, b.From) })
	return result
}

func (v *Vocabulary) AddCorrection(from, to string) error {
	return v.editCorrection("", strings.TrimSpace(from), strings.TrimSpace(to))
}

func (v *Vocabulary) UpdateCorrection(oldFrom, newFrom, newTo string) error {
	oldFrom = strings.TrimSpace(oldFrom)
	if !validWord(oldFrom) || strings.TrimSpace(newFrom) == "" {
		return domain.ErrInvalidConfig
	}
	return v.editCorrection(oldFrom, strings.TrimSpace(newFrom), strings.TrimSpace(newTo))
}

func (v *Vocabulary) RemoveCorrection(from string) error {
	from = strings.TrimSpace(from)
	if !validWord(from) {
		return domain.ErrInvalidConfig
	}
	return v.editCorrection(from, "", "")
}

func (entry CorrectionEntry) deleted(now int64, deviceID string) CorrectionEntry {
	entry.Pinned, entry.Blocked, entry.Deleted = false, true, true
	entry.UpdatedAt, entry.DeviceID = max(now, entry.UpdatedAt+1), deviceID
	return entry
}

func (entry CorrectionEntry) manual(from, to string, now int64, deviceID string) CorrectionEntry {
	if entry.To != to {
		entry.Count, entry.Last = 0, 0
	}
	entry.From, entry.To = from, to
	entry.Pinned, entry.Blocked, entry.Deleted = true, false, false
	entry.UpdatedAt, entry.DeviceID = max(now, entry.UpdatedAt+1), deviceID
	return entry
}

func (v *Vocabulary) editCorrection(oldFrom, from, to string) error {
	if from != "" || to != "" || oldFrom == "" {
		if !validWord(from) || !validWord(to) || from == to || slices.ContainsFunc(correctionSeparators, func(sep string) bool {
			return strings.Contains(from, sep)
		}) {
			return domain.ErrInvalidConfig
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.syncMarkdown(); err != nil {
		return err
	}
	old, exists := v.state.Corrections[oldFrom]
	if oldFrom != "" && (!exists || old.Deleted) {
		if from == "" {
			return nil
		}
		return domain.ErrNotFound
	}
	entry, occupied := v.state.Corrections[from]
	if oldFrom != "" && oldFrom != from && occupied && !entry.Deleted {
		return domain.ErrInvalidConfig
	}
	if (oldFrom == from || oldFrom == "") && entry.Pinned && !entry.Blocked && entry.To == to {
		return nil
	}
	next := v.state.clone()
	now := time.Now().UnixNano()
	if oldFrom != "" && oldFrom != from {
		next.Corrections[oldFrom] = old.deleted(now, v.deviceID)
	}
	if from != "" {
		if oldFrom != "" && oldFrom != from && old.To == to {
			entry.To, entry.Count, entry.Last = to, old.Count, old.Last
		}
		next.Corrections[from] = entry.manual(from, to, now, v.deviceID)
	}
	if err := v.save(next); err != nil {
		return err
	}
	v.refreshGlossaryLocked()
	return nil
}
