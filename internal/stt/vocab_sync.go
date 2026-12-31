package stt

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
)

const vocabularyVersion = 2

type CorrectionEntry struct {
	From, To        string
	Count           int
	Last            int64
	Pinned, Blocked bool
	UpdatedAt       int64
	DeviceID        string
	Deleted         bool `json:",omitempty"`
}

type VocabularySnapshot struct {
	Version     int
	Terms       map[string]term
	Corrections map[string]CorrectionEntry
}

type localVocabulary struct {
	VocabularySnapshot
	LocalDeviceID string `json:",omitempty"`
}

func containsHTMLCommentMarker(s string) bool {
	return strings.Contains(s, "<!--") || strings.Contains(s, "-->")
}

func validWord(word string) bool {
	return word != "" && strings.TrimSpace(word) == word &&
		utf8.RuneCountInString(word) <= 48 &&
		strings.IndexFunc(word, unicode.IsControl) < 0 &&
		!containsHTMLCommentMarker(word)
}

func (snap VocabularySnapshot) valid() bool {
	if snap.Version != vocabularyVersion || snap.Terms == nil || snap.Corrections == nil {
		return false
	}
	for key, item := range snap.Terms {
		if !validWord(item.Text) || key != strings.ToLower(item.Text) || item.Count < 0 || item.RejectedBy == "user" && !item.Blocked || len(item.FlagHistoryIDs) > 3 || utf8.RuneCountInString(item.FlagContext) > 160 {
			return false
		}
	}
	for key, item := range snap.Corrections {
		if !validWord(item.From) || key != item.From || (item.Deleted && !item.Blocked) || (!item.Blocked && !validWord(item.To)) || item.Count < 0 {
			return false
		}
	}
	return true
}

func readVocabulary(path string) (localVocabulary, bool, error) {
	var file localVocabulary
	data, err := os.ReadFile(path)
	if err != nil {
		return file, false, err
	}
	if err := json.Unmarshal(data, &file); err != nil || file.Version == 0 {
		file = localVocabulary{VocabularySnapshot: VocabularySnapshot{Version: vocabularyVersion, Corrections: make(map[string]CorrectionEntry)}}
		if err := json.Unmarshal(data, &file.Terms); err != nil {
			return file, false, err
		}
		for key, item := range file.Terms {
			if item.Blocked || item.Pinned {
				item.UpdatedAt = item.Last
				file.Terms[key] = item
			}
		}
	}
	repaired := file.VocabularySnapshot.sanitize()
	if !file.valid() {
		return file, false, domain.ErrInvalidConfig
	}
	for key, item := range file.Terms {
		if len(item.Tags) == 0 && strings.TrimSpace(item.Category) != "" {
			item.Tags = []string{strings.TrimSpace(item.Category)}
			if item.TagsUpdatedAt == 0 {
				item.TagsUpdatedAt = item.CategoryUpdatedAt
			}
			file.Terms[key] = item
		} else if len(item.Tags) > 0 {
			item.Tags = normalizeTags(item.Tags)
			if len(item.Tags) > 0 {
				item.Category = item.Tags[0]
			} else {
				item.Category = ""
			}
			if item.CategoryUpdatedAt == 0 {
				item.CategoryUpdatedAt = item.TagsUpdatedAt
			}
			file.Terms[key] = item
		}
	}
	return file, repaired, nil
}

func OpenVocabulary(path string) (*Vocabulary, error) {
	file, repaired, err := readVocabulary(path)
	if errors.Is(err, os.ErrNotExist) {
		file.VocabularySnapshot = VocabularySnapshot{Version: vocabularyVersion, Terms: make(map[string]term), Corrections: make(map[string]CorrectionEntry)}
	} else if err != nil {
		return nil, err
	}
	if file.LocalDeviceID == "" {
		file.LocalDeviceID = uuid.NewString()
	}
	if repaired {
		if err := writeVocabulary(path, file); err != nil {
			return nil, err
		}
	}
	return &Vocabulary{
		path:         path,
		state:        file.VocabularySnapshot,
		glossarySnap: file.VocabularySnapshot.clone(),
		deviceID:     file.LocalDeviceID,
	}, nil
}

func writeVocabulary(path string, data localVocabulary) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".vocab-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (v *Vocabulary) save(next VocabularySnapshot) error {
	return v.persist(next, "", true)
}

func (v *Vocabulary) persist(next VocabularySnapshot, before string, writeMarkdown bool) error {
	original := v.markdown.text
	if writeMarkdown {
		if err := v.markdown.write(next); err != nil {
			return err
		}
	}
	if err := writeVocabulary(v.path, localVocabulary{next, v.deviceID}); err != nil {
		return errors.Join(err, v.markdown.replace(original))
	}
	if v.feedback != nil && v.feedbackChanged(next, before) {
		if err := v.feedback.WriteCards(next, before); err != nil {
			return errors.Join(err, writeVocabulary(v.path, localVocabulary{v.state, v.deviceID}), v.markdown.replace(original))
		}
		v.markdown.feedbackInfo, _ = os.Lstat(v.feedback.FeedbackPath())
	}
	v.state = next
	v.dirty = false
	v.notifyChangeLocked()
	return nil
}

func (v *Vocabulary) notifyChangeLocked() {
	fn := v.onChange
	if fn == nil {
		return
	}
	go func() {
		// Wait for the mutating caller to release v.mu (including any
		// post-persist locked work such as refreshGlossaryLocked) before
		// invoking fn so callbacks never run while v.mu is held.
		v.mu.Lock()
		v.mu.Unlock()
		fn()
	}()
}

func (v *Vocabulary) feedbackChanged(next VocabularySnapshot, before string) bool {
	if before != "" || v.dirty {
		return true
	}
	cards := next.Cards()
	if v.markdown.feedbackInfo == nil && len(cards) > 0 {
		return true
	}
	return !reflect.DeepEqual(cards, v.state.Cards())
}

func (snap VocabularySnapshot) clone() VocabularySnapshot {
	snap.Terms = maps.Clone(snap.Terms)
	for key, item := range snap.Terms {
		item.Aliases = slices.Clone(item.Aliases)
		item.Tags = slices.Clone(item.Tags)
		item.FlagHistoryIDs = slices.Clone(item.FlagHistoryIDs)
		snap.Terms[key] = item
	}
	snap.Corrections = maps.Clone(snap.Corrections)
	return snap
}

func (v *Vocabulary) ExportSnapshot() VocabularySnapshot {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state.clone()
}

func unionAliases(left, right []string) []string {
	all := slices.Concat(left, right)
	slices.Sort(all)
	return slices.Compact(all)
}

func effectiveTagState(item term) (tags []string, updatedAt int64, locked bool) {
	hasTags := len(item.Tags) > 0 || item.TagsUpdatedAt > 0
	if hasTags && item.TagsUpdatedAt >= item.CategoryUpdatedAt {
		return normalizeTags(item.Tags), item.TagsUpdatedAt, item.TagsLocked
	}
	cat := strings.TrimSpace(item.Category)
	if cat != "" {
		return []string{cat}, max(item.CategoryUpdatedAt, item.TagsUpdatedAt), item.TagsLocked
	}
	return nil, max(item.CategoryUpdatedAt, item.TagsUpdatedAt), item.TagsLocked
}

type vocabRevision struct {
	updated         int64
	blocked, pinned bool
	device, text    string
}

func (item term) revision() vocabRevision {
	return vocabRevision{item.UpdatedAt, item.Blocked, item.Pinned || item.Flagged || item.ClearedAt != 0, item.DeviceID, item.Text}
}

func (entry CorrectionEntry) revision() vocabRevision {
	return vocabRevision{entry.UpdatedAt, entry.Blocked, entry.Pinned, entry.DeviceID, entry.To}
}

func (rev vocabRevision) newer(old vocabRevision) bool {
	if manual := rev.blocked || rev.pinned; manual != (old.blocked || old.pinned) {
		return manual
	}
	if rev.updated != old.updated {
		return rev.updated > old.updated
	}
	if rev.blocked != old.blocked {
		return rev.blocked
	}
	if rev.device != old.device {
		return rev.device > old.device
	}
	return rev.text > old.text
}

func (item term) wins(old term) bool {
	// Only a later explicit restore can lift a user rejection.
	if item.RejectedBy == "user" && old.RejectedBy != "user" {
		return item.RejectedAt >= old.RestoredAt
	}
	if old.RejectedBy == "user" && item.RejectedBy != "user" {
		return item.RestoredAt > old.RejectedAt
	}
	return item.revision().newer(old.revision())
}

func (snap *VocabularySnapshot) sanitize() bool {
	if snap.Version != vocabularyVersion || snap.Terms == nil || snap.Corrections == nil {
		return false
	}
	repaired := false
	hasPollutedTerm := false
	for key, item := range snap.Terms {
		if containsHTMLCommentMarker(key) || containsHTMLCommentMarker(item.Text) {
			hasPollutedTerm = true
			break
		}
	}
	if hasPollutedTerm {
		repaired = true
		keys := slices.Sorted(maps.Keys(snap.Terms))
		cleanTerms := make(map[string]term, len(snap.Terms))
		var polluted []term
		for _, key := range keys {
			item := snap.Terms[key]
			if containsHTMLCommentMarker(key) || containsHTMLCommentMarker(item.Text) {
				polluted = append(polluted, item)
				continue
			}
			cleanTerms[key] = item
		}
		for _, item := range polluted {
			cleanText, commentTags, hasCommentTags := stripPollutedWord(item.Text)
			if !validWord(cleanText) {
				continue
			}
			cleanKey := strings.ToLower(cleanText)
			incoming := item
			incoming.Text = cleanText
			incomingTags := mergeTagSlices(incoming.effectiveTags(), commentTags)
			existing, exists := cleanTerms[cleanKey]
			if !exists {
				if hasCommentTags || !slices.Equal(incoming.effectiveTags(), incomingTags) {
					tagTS := max(incoming.TagsUpdatedAt, incoming.CategoryUpdatedAt, incoming.UpdatedAt) + 1
					incoming.Tags = slices.Clone(incomingTags)
					if len(incoming.Tags) > 0 {
						incoming.Category = incoming.Tags[0]
					} else {
						incoming.Category = ""
					}
					incoming.TagsUpdatedAt = tagTS
					incoming.CategoryUpdatedAt = tagTS
					if hasCommentTags {
						incoming.TagsLocked = true
					}
				}
				cleanTerms[cleanKey] = incoming
				continue
			}
			winner := existing
			if incoming.wins(existing) {
				winner = incoming
				winner.FlagHistoryIDs = slices.Clone(incoming.FlagHistoryIDs)
				// Preserve clean canonical casing from the existing unpolluted entry.
				if existing.Text != "" {
					winner.Text = existing.Text
				}
			}
			winner.Count = max(existing.Count, incoming.Count)
			winner.Last = max(existing.Last, incoming.Last)
			winner.UpdatedAt = max(existing.UpdatedAt, incoming.UpdatedAt)
			switch {
			case incoming.AliasesUpdatedAt > existing.AliasesUpdatedAt:
				winner.Aliases, winner.AliasesUpdatedAt = slices.Clone(incoming.Aliases), incoming.AliasesUpdatedAt
			case existing.AliasesUpdatedAt > incoming.AliasesUpdatedAt:
				winner.Aliases, winner.AliasesUpdatedAt = slices.Clone(existing.Aliases), existing.AliasesUpdatedAt
			default:
				winner.Aliases = unionAliases(existing.Aliases, incoming.Aliases)
			}
			mergedTags := mergeTagSlices(existing.effectiveTags(), incomingTags)
			oldTags, oldTagTS, oldLocked := effectiveTagState(existing)
			_, inTagTS, inLocked := effectiveTagState(incoming)
			if !slices.Equal(oldTags, mergedTags) || hasCommentTags {
				tagTS := max(oldTagTS, inTagTS, existing.UpdatedAt, incoming.UpdatedAt) + 1
				winner.Tags = slices.Clone(mergedTags)
				if len(winner.Tags) > 0 {
					winner.Category = winner.Tags[0]
				} else {
					winner.Category = ""
				}
				winner.TagsUpdatedAt = tagTS
				winner.CategoryUpdatedAt = tagTS
				winner.TagsLocked = oldLocked || inLocked || hasCommentTags
			} else {
				winner.Tags = slices.Clone(oldTags)
				if len(winner.Tags) > 0 {
					winner.Category = winner.Tags[0]
				} else {
					winner.Category = ""
				}
				winner.TagsUpdatedAt = oldTagTS
				winner.CategoryUpdatedAt = oldTagTS
				winner.TagsLocked = oldLocked || inLocked
			}
			cleanTerms[cleanKey] = winner
		}
		snap.Terms = cleanTerms
	}
	hasPollutedCorr := false
	for key, entry := range snap.Corrections {
		if containsHTMLCommentMarker(key) || containsHTMLCommentMarker(entry.From) || containsHTMLCommentMarker(entry.To) {
			hasPollutedCorr = true
			break
		}
	}
	if hasPollutedCorr {
		repaired = true
		keys := slices.Sorted(maps.Keys(snap.Corrections))
		cleanCorrs := make(map[string]CorrectionEntry, len(snap.Corrections))
		var polluted []CorrectionEntry
		for _, key := range keys {
			entry := snap.Corrections[key]
			if containsHTMLCommentMarker(key) || containsHTMLCommentMarker(entry.From) || containsHTMLCommentMarker(entry.To) {
				polluted = append(polluted, entry)
				continue
			}
			cleanCorrs[key] = entry
		}
		for _, entry := range polluted {
			from, _, _ := stripPollutedWord(entry.From)
			to, _, _ := stripPollutedWord(entry.To)
			if !validWord(from) || (!entry.Blocked && !validWord(to)) {
				continue
			}
			entry.From, entry.To = from, to
			old, exists := cleanCorrs[from]
			winner := old
			if !exists || entry.revision().newer(old.revision()) {
				winner = entry
			}
			if exists && entry.To == old.To {
				winner.Count, winner.Last = max(old.Count, entry.Count), max(old.Last, entry.Last)
			}
			cleanCorrs[from] = winner
		}
		snap.Corrections = cleanCorrs
	}
	return repaired
}

func (snap *VocabularySnapshot) Merge(other VocabularySnapshot) bool {
	changed := snap.sanitize()
	incomingSnap := other
	if !other.valid() {
		incomingSnap = other.clone()
		if !incomingSnap.sanitize() || !incomingSnap.valid() {
			return changed
		}
	}
	if snap.Terms == nil {
		*snap = incomingSnap.clone()
		return true
	}
	for key, incoming := range incomingSnap.Terms {
		old, exists := snap.Terms[key]
		winner := old
		if !exists || incoming.wins(old) {
			winner = incoming
			winner.FlagHistoryIDs = slices.Clone(incoming.FlagHistoryIDs)
		}
		winner.Count, winner.Last = max(old.Count, incoming.Count), max(old.Last, incoming.Last)
		switch {
		case incoming.AliasesUpdatedAt > old.AliasesUpdatedAt:
			winner.Aliases, winner.AliasesUpdatedAt = slices.Clone(incoming.Aliases), incoming.AliasesUpdatedAt
		case old.AliasesUpdatedAt > incoming.AliasesUpdatedAt:
			winner.Aliases, winner.AliasesUpdatedAt = old.Aliases, old.AliasesUpdatedAt
		default:
			winner.Aliases = unionAliases(old.Aliases, incoming.Aliases)
		}
		oldTags, oldTagTS, oldLocked := effectiveTagState(old)
		inTags, inTagTS, inLocked := effectiveTagState(incoming)
		inWinsTags := inTagTS > oldTagTS
		if inTagTS == oldTagTS {
			if inLocked != oldLocked {
				inWinsTags = inLocked
			} else {
				inWinsTags = strings.Join(inTags, "\x00") > strings.Join(oldTags, "\x00")
			}
		}
		if inWinsTags {
			winner.Tags, winner.TagsUpdatedAt, winner.TagsLocked = slices.Clone(inTags), inTagTS, inLocked
		} else {
			winner.Tags, winner.TagsUpdatedAt, winner.TagsLocked = slices.Clone(oldTags), oldTagTS, oldLocked
		}
		if len(winner.Tags) > 0 {
			winner.Category = winner.Tags[0]
		} else {
			winner.Category = ""
		}
		winner.CategoryUpdatedAt = winner.TagsUpdatedAt
		if !reflect.DeepEqual(old, winner) {
			snap.Terms[key] = winner
			changed = true
		}
	}
	for key, incoming := range incomingSnap.Corrections {
		old, exists := snap.Corrections[key]
		winner := old
		if !exists || incoming.revision().newer(old.revision()) {
			winner = incoming
		}
		if incoming.To == old.To {
			winner.Count, winner.Last = max(old.Count, incoming.Count), max(old.Last, incoming.Last)
		}
		if winner != old {
			snap.Corrections[key] = winner
			changed = true
		}
	}
	return changed
}

func (v *Vocabulary) Merge(other VocabularySnapshot) bool {
	v.mu.Lock()
	changed := v.state.Merge(other)
	v.dirty = v.dirty || changed
	fn := v.onChange
	v.mu.Unlock()
	if changed && fn != nil {
		go fn()
	}
	return changed
}

func (v *Vocabulary) ImportAndMerge(other VocabularySnapshot) error {
	cleanOther := other
	if !other.valid() {
		cleanOther = other.clone()
		if !cleanOther.sanitize() || !cleanOther.valid() {
			return domain.ErrInvalidConfig
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.syncMarkdown(); err != nil {
		return err
	}
	next := v.state.clone()
	if !next.Merge(cleanOther) && !v.dirty {
		return nil
	}
	if err := v.save(next); err != nil {
		return err
	}
	v.refreshGlossaryLocked()
	return nil
}

func (v *Vocabulary) SyncFile(sharedPath string) error {
	remote, remoteRepaired, err := readVocabulary(sharedPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err != nil {
		remote.VocabularySnapshot = VocabularySnapshot{Version: vocabularyVersion, Terms: make(map[string]term), Corrections: make(map[string]CorrectionEntry)}
	}
	if err := v.ImportAndMerge(remote.VocabularySnapshot); err != nil {
		return err
	}
	merged := v.ExportSnapshot()
	if err == nil && !remoteRepaired && reflect.DeepEqual(merged, remote.VocabularySnapshot) {
		return nil
	}
	return writeVocabulary(sharedPath, localVocabulary{VocabularySnapshot: merged})
}
