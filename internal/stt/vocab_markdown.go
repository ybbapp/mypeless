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
	"time"
	"unicode"
)

var sections = []string{"固定词表", "纠错映射", "待排查", "屏蔽词", "自动学习"}

type MarkdownVocabulary struct {
	Pinned, Flagged, Blocked, Learned []string
	Corrections                       map[string]string
	Categories                        map[string]string
	Tags                              map[string][]string
}

func markdownItem(section int, line string) (string, string) {
	word, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
	if !ok || section < 0 {
		return "", ""
	}
	word = strings.TrimSpace(word)
	if section == 1 {
		for _, sep := range correctionSeparators {
			from, to, found := strings.Cut(word, sep)
			from, to = strings.TrimSpace(from), strings.TrimSpace(to)
			if found && validWord(from) && validWord(to) && from != to {
				return from, to
			}
		}
	} else if validWord(word) {
		return word, ""
	}
	return "", ""
}

const (
	categoryPrefix = "<!-- category: "
	tagsPrefix     = "<!-- tags: "
)

func markdownCategory(line string) (string, bool) {
	value, ok := strings.CutPrefix(strings.TrimSpace(line), categoryPrefix)
	if !ok || !strings.HasSuffix(value, " -->") {
		return "", false
	}
	var category string
	if json.Unmarshal([]byte(strings.TrimSuffix(value, " -->")), &category) != nil ||
		category == "" || strings.TrimSpace(category) != category || strings.ContainsFunc(category, unicode.IsControl) {
		return "", false
	}
	return category, true
}

func markdownTags(line string) ([]string, bool) {
	trimmed := strings.TrimSpace(line)
	if value, ok := strings.CutPrefix(trimmed, tagsPrefix); ok && strings.HasSuffix(value, " -->") {
		var raw []string
		if json.Unmarshal([]byte(strings.TrimSuffix(value, " -->")), &raw) != nil || len(raw) == 0 {
			return nil, false
		}
		cleaned := make([]string, 0, len(raw))
		seen := make(map[string]bool, len(raw))
		for _, tag := range raw {
			if tag == "" || strings.TrimSpace(tag) != tag || strings.ContainsFunc(tag, unicode.IsControl) {
				return nil, false
			}
			key := strings.ToLower(tag)
			if seen[key] {
				continue
			}
			seen[key] = true
			cleaned = append(cleaned, tag)
		}
		if len(cleaned) == 0 {
			return nil, false
		}
		return cleaned, true
	}
	if category, ok := markdownCategory(trimmed); ok {
		return []string{category}, true
	}
	return nil, false
}

func categoryLine(category string) string {
	value, _ := json.Marshal(category)
	return categoryPrefix + string(value) + " -->"
}

func tagsLine(tags []string) string {
	parts := make([]string, len(tags))
	for i, tag := range tags {
		value, _ := json.Marshal(tag)
		parts[i] = string(value)
	}
	return tagsPrefix + "[" + strings.Join(parts, ", ") + "] -->"
}

func sectionIndex(line string) int {
	if !strings.HasPrefix(line, "## ") {
		return -1
	}
	return slices.Index(sections, strings.TrimSpace(line[3:]))
}

func ParseVocabularyMarkdown(text string) MarkdownVocabulary {
	result := MarkdownVocabulary{
		Corrections: map[string]string{},
		Categories:  map[string]string{},
		Tags:        map[string][]string{},
	}
	section := -1
	var pendingTags []string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if labels, ok := markdownTags(line); ok && section >= 0 && section != 1 {
			pendingTags = labels
			continue
		}
		labels := pendingTags
		pendingTags = nil
		if strings.HasPrefix(line, "#") {
			section = sectionIndex(line)
			continue
		}
		word, to := markdownItem(section, line)
		if word == "" {
			continue
		}
		if section != 1 {
			key := strings.ToLower(word)
			if len(labels) > 0 {
				result.Tags[key] = slices.Clone(labels)
				result.Categories[key] = labels[0]
			} else {
				result.Categories[key] = ""
			}
		}
		switch section {
		case 0:
			result.Pinned = append(result.Pinned, word)
		case 1:
			result.Corrections[word] = to
		case 2:
			result.Flagged = append(result.Flagged, word)
		case 3:
			result.Blocked = append(result.Blocked, word)
		case 4:
			result.Learned = append(result.Learned, word)
		}
	}
	return result
}

func (snap VocabularySnapshot) Markdown(original string) string {
	if original == "" {
		original = "# 个人词库\n"
	}
	pending := make([]map[string][]string, len(sections))
	for index := range pending {
		pending[index] = map[string][]string{}
	}
	for _, item := range snap.Terms {
		index := 4
		if item.Blocked {
			index = 3
		} else if item.Flagged {
			index = 2
		} else if item.Pinned {
			index = 0
		}
		pending[index][item.Text] = item.effectiveTags()
	}
	for _, entry := range snap.Corrections {
		if !entry.Blocked {
			pending[1][entry.From] = []string{entry.To}
		}
	}
	var out []string
	flush := func(index int) {
		if index < 0 || pending[index] == nil {
			return
		}
		for _, word := range slices.Sorted(maps.Keys(pending[index])) {
			values := pending[index][word]
			if index == 1 {
				if len(values) > 0 {
					word += " -> " + values[0]
				}
			} else if len(values) > 0 {
				out = append(out, tagsLine(values))
			}
			out = append(out, "- "+word)
		}
		pending[index] = nil
	}
	section := -1
	var annotation string
	var annotatedTags []string
	for line := range strings.SplitSeq(strings.TrimSuffix(original, "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		word, to := markdownItem(section, line)
		if word != "" {
			values, ok := pending[section][word]
			if ok {
				if section == 1 && len(values) > 0 && values[0] != to {
					line = "- " + word + " -> " + values[0]
				} else if section != 1 && len(values) > 0 {
					if slices.Equal(values, annotatedTags) {
						out = append(out, annotation)
					} else {
						out = append(out, tagsLine(values))
					}
				}
				out = append(out, line)
				delete(pending[section], word)
			}
			annotation, annotatedTags = "", nil
			continue
		}
		if annotation != "" {
			out = append(out, annotation)
			annotation, annotatedTags = "", nil
		}
		if labels, ok := markdownTags(line); ok && section >= 0 && section != 1 {
			annotation, annotatedTags = line, labels
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			flush(section)
			section = sectionIndex(trimmed)
		}
		out = append(out, line)
	}
	if annotation != "" {
		out = append(out, annotation)
	}
	flush(section)
	for index, name := range sections {
		if pending[index] != nil {
			out = append(out, "", "## "+name)
			flush(index)
		}
	}
	text := strings.Join(out, "\n")
	if strings.HasSuffix(original, "\n") || text != original {
		text += "\n"
	}
	return text
}

type markdownFile struct {
	path, text         string
	info, feedbackInfo os.FileInfo
}

func (v *Vocabulary) BindMarkdown(path string) error {
	return v.BindProfile(path, nil)
}

func (v *Vocabulary) BindProfile(path string, feedback VocabularyFeedback) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.feedback = feedback
	v.markdown = markdownFile{path: path}
	return v.syncMarkdown()
}

func (v *Vocabulary) SyncFromMarkdown() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.syncMarkdown()
}

func (file *markdownFile) unchanged(info os.FileInfo) bool {
	return sameRevision(file.info, info)
}

func sameRevision(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (v *Vocabulary) syncMarkdown() error {
	file := &v.markdown
	if file.path == "" {
		return nil
	}
	info, err := os.Stat(file.path)
	if err != nil {
		return err
	}
	markdownChanged := !file.unchanged(info)
	var feedbackInfo os.FileInfo
	if v.feedback != nil {
		feedbackInfo, err = os.Lstat(v.feedback.FeedbackPath())
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	feedbackChanged := !sameRevision(file.feedbackInfo, feedbackInfo)
	if !markdownChanged && !feedbackChanged {
		return nil
	}
	data, err := os.ReadFile(file.path)
	if err != nil {
		return err
	}
	if file.text != "" && string(data) == file.text {
		file.info = info
		if !feedbackChanged {
			return nil
		}
		markdownChanged = false
	}
	words := ParseVocabularyMarkdown(string(data))
	next := VocabularySnapshot{Version: vocabularyVersion, Terms: map[string]term{}, Corrections: map[string]CorrectionEntry{}}
	now := time.Now().UnixNano()
	repair := false
	previous := v.state.clone()
	if v.feedback != nil {
		cards, err := v.feedback.ReadCards()
		if err != nil {
			return err
		}
		for _, card := range cards {
			key := strings.ToLower(card.Text)
			item := previous.Terms[key]
			if !validWord(card.Text) {
				continue
			}
			if card.RejectedBy == "user" && card.RejectedAt > item.RestoredAt && (item.RejectedBy != "user" || item.RejectedAt < card.RejectedAt) {
				item.Text, item.Blocked, item.Flagged, item.Pinned = card.Text, true, false, false
				item.RejectedBy, item.RejectedAt, item.FlagPrevPinned = "user", card.RejectedAt, card.Pinned
				item.UpdatedAt = max(item.UpdatedAt, card.RejectedAt)
			} else if card.FlaggedAt > item.ClearedAt && !item.Blocked && (!item.Flagged || item.FlagContext == "" || card.FlaggedAt > item.FlaggedAt) {
				item.Text, item.Flagged, item.FlaggedAt, item.FlagPrevPinned = card.Text, true, card.FlaggedAt, card.Pinned
				item.FlagContext, item.FlagHistoryIDs = card.FlagContext, card.FlagHistoryIDs
				item.Pinned, item.UpdatedAt = false, max(item.UpdatedAt, card.FlaggedAt)
			}
			if item.Blocked && item.RejectedBy == "" && card.RejectedBy == "agent" && card.RejectedAt == item.UpdatedAt {
				// Older builds mirrored generic blocks as agent cards without changing the term.
				item.PrevGroup = card.PrevGroup
			} else if card.RejectedBy != "" && item.RejectedBy != "user" && containsFold(words.Blocked, card.Text) &&
				card.RejectedAt > item.RestoredAt && (!item.Blocked || card.RejectedAt >= item.RejectedAt || item.RejectedBy == "") {
				item.Text, item.Blocked, item.Flagged, item.Pinned = card.Text, true, false, false
				item.UpdatedAt = max(item.UpdatedAt, card.RejectedAt)
				item.RejectedBy, item.RejectedAt = card.RejectedBy, card.RejectedAt
				item.FlagPrevPinned, item.PrevGroup = card.Pinned, card.PrevGroup
			} else if item.Blocked && item.RejectedBy == card.RejectedBy && card.RejectedAt == item.RejectedAt && card.PrevGroup != "" {
				item.FlagPrevPinned, item.PrevGroup = card.Pinned, card.PrevGroup
			} else if item.Flagged && card.FlaggedAt != 0 && card.FlaggedAt >= item.FlaggedAt && card.PrevGroup != "" {
				item.PrevGroup = card.PrevGroup
			}
			previous.Terms[key] = item
			if !markdownChanged && item.Flagged && !containsFold(words.Flagged, item.Text) {
				words.Flagged = append(words.Flagged, item.Text)
				tags := item.effectiveTags()
				if len(tags) > 0 {
					words.Tags[key] = tags
					words.Categories[key] = tags[0]
				} else {
					words.Categories[key] = ""
				}
				repair = true
			}
		}
	}
	add := func(list []string, pinned, flagged, blocked bool) {
		for _, word := range list {
			key := strings.ToLower(word)
			item := previous.Terms[key]
			if item.RejectedBy == "user" {
				continue
			}
			if item.Text != word || item.Pinned != pinned || item.Blocked != blocked || item.Flagged != flagged {
				item.UpdatedAt, item.DeviceID = max(now, item.UpdatedAt+1), v.deviceID
				if !item.inactive() && (flagged || blocked) {
					prior := item
					prior.Text = word
					item.PrevGroup = prior.group()
					item.FlagPrevPinned = item.Pinned
				}
				switch {
				case flagged:
					item.FlaggedAt = item.UpdatedAt
					item.RejectedAt, item.RejectedBy = 0, ""
				case blocked:
					item.RejectedAt, item.RejectedBy = item.UpdatedAt, "agent"
				case item.inactive():
					item.clearCard(item.UpdatedAt)
				}
				item.Text, item.Pinned, item.Blocked, item.Flagged = word, pinned, blocked, flagged
			}
			item.setMarkdownTags(words.Tags[key], now)
			next.Terms[key] = item
		}
	}
	add(words.Learned, false, false, false)
	add(words.Pinned, true, false, false)
	add(words.Flagged, false, true, false)
	add(words.Blocked, false, false, true)
	for key, item := range previous.Terms {
		if item.RejectedBy == "user" {
			if containsFold(words.Blocked, item.Text) {
				item.setMarkdownTags(words.Tags[key], now)
			}
			next.Terms[key] = item
		}
	}
	for from, entry := range v.state.Corrections {
		if _, present := words.Corrections[from]; !present {
			if !entry.Blocked {
				entry = entry.deleted(now, v.deviceID)
			}
			next.Corrections[from] = entry
		}
	}
	for from, to := range words.Corrections {
		entry := v.state.Corrections[from]
		if entry.To != to || entry.Blocked {
			entry = entry.manual(from, to, now, v.deviceID)
		}
		next.Corrections[from] = entry
	}
	before := ""
	if markdownChanged && file.text != string(data) {
		before = file.text
	}

	for _, item := range next.Terms {
		if item.RejectedBy != "user" {
			continue
		}
		if !slices.Contains(words.Blocked, item.Text) || containsFold(words.Pinned, item.Text) ||
			containsFold(words.Learned, item.Text) || containsFold(words.Flagged, item.Text) {
			repair = true
			break
		}
	}
	file.info, file.text, file.feedbackInfo = info, string(data), feedbackInfo
	if !repair && reflect.DeepEqual(v.state, next) && before == "" && (feedbackInfo != nil || len(next.Cards()) == 0) {
		return nil
	}
	if err := v.persist(next, before, repair); err != nil {
		file.info = nil
		return err
	}
	v.refreshGlossaryLocked()
	return nil
}

func (item *term) setMarkdownTags(tags []string, now int64) {
	cleaned := normalizeTags(tags)
	if !slices.Equal(item.effectiveTags(), cleaned) {
		tagNow := max(now, item.CategoryUpdatedAt+1, item.TagsUpdatedAt+1)
		item.applyTags(cleaned, tagNow, true)
	}
}

func containsFold(words []string, word string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, word) })
}

func (file *markdownFile) write(next VocabularySnapshot) error {
	if file.path == "" {
		return nil
	}
	return file.replace(next.Markdown(file.text))
}

func (file *markdownFile) replace(text string) error {
	if text == file.text {
		return nil
	}
	temp, err := os.CreateTemp(filepath.Dir(file.path), ".words-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.WriteString(text)
	if err = errors.Join(err, temp.Close()); err != nil {
		return err
	}
	info, err := os.Lstat(file.path)
	if err != nil {
		return err
	}
	if !file.unchanged(info) {
		return errors.New("vocabulary.md changed during update")
	}
	newInfo, err := os.Stat(temp.Name())
	if err != nil {
		return err
	}
	if err = os.Rename(temp.Name(), file.path); err != nil {
		return err
	}
	file.text = text
	file.info = newInfo
	return nil
}
