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

func mergeTagSlices(groups ...[]string) []string {
	var out []string
	var seen map[string]bool
	for _, group := range groups {
		for _, tag := range group {
			clean := strings.TrimSpace(tag)
			if clean == "" || strings.ContainsFunc(clean, unicode.IsControl) {
				continue
			}
			if seen == nil {
				seen = make(map[string]bool)
			}
			key := strings.ToLower(clean)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, clean)
		}
	}
	return out
}

func stripInlineComment(raw string) (text string, tags []string, hasTags bool, stripped bool) {
	idx := strings.Index(raw, "<!--")
	if idx < 0 {
		return raw, nil, false, false
	}
	rest := strings.TrimSpace(raw[idx:])
	end := strings.LastIndex(rest, "-->")
	if end < 0 || end != len(rest)-3 {
		return raw, nil, false, false
	}
	parsedTags, ok := markdownTags(rest)
	return strings.TrimSpace(raw[:idx]), parsedTags, ok, true
}

func stripPollutedWord(raw string) (text string, tags []string, hasTags bool) {
	if clean, parsedTags, ok, stripped := stripInlineComment(raw); stripped {
		if !containsHTMLCommentMarker(clean) {
			return clean, parsedTags, ok
		}
		raw = clean
	}
	clean := raw
	for {
		idx := strings.Index(clean, "<!--")
		if idx < 0 {
			break
		}
		end := strings.Index(clean[idx:], "-->")
		if end < 0 {
			clean = clean[:idx]
			break
		}
		comment := clean[idx : idx+end+3]
		if parsedTags, ok := markdownTags(comment); ok {
			tags = mergeTagSlices(tags, parsedTags)
			hasTags = true
		}
		clean = clean[:idx] + " " + clean[idx+end+3:]
	}
	clean = strings.ReplaceAll(clean, "-->", "")
	clean = strings.Join(strings.Fields(clean), " ")
	return clean, tags, hasTags
}

func markdownItemWithTags(section int, line string) (word, to string, inlineTags []string, hasInlineTags, hadInlineComment bool) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
	if !ok || section < 0 {
		return "", "", nil, false, false
	}
	raw = strings.TrimSpace(raw)
	raw, inlineTags, hasInlineTags, hadInlineComment = stripInlineComment(raw)
	if section == 1 {
		for _, sep := range correctionSeparators {
			from, target, found := strings.Cut(raw, sep)
			from, target = strings.TrimSpace(from), strings.TrimSpace(target)
			if found && validWord(from) && validWord(target) && from != target {
				return from, target, nil, false, hadInlineComment
			}
		}
	} else if validWord(raw) {
		return raw, "", inlineTags, hasInlineTags, hadInlineComment
	}
	return "", "", nil, false, hadInlineComment
}

func markdownItem(section int, line string) (string, string) {
	word, to, _, _, _ := markdownItemWithTags(section, line)
	return word, to
}

const (
	categoryPrefix = "<!-- category: "
	tagsPrefix     = "<!-- tags: "
)

func commentKeyValue(line string) (key, value string, ok bool) {
	trimmed := strings.TrimSpace(line)
	body, ok := strings.CutPrefix(trimmed, "<!--")
	if !ok {
		return "", "", false
	}
	body, ok = strings.CutSuffix(body, "-->")
	if !ok {
		return "", "", false
	}
	key, value, ok = strings.Cut(strings.TrimSpace(body), ":")
	if !ok {
		return "", "", false
	}
	return strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value), true
}

func markdownCategory(line string) (string, bool) {
	key, value, ok := commentKeyValue(line)
	if !ok || key != "category" || value == "" {
		return "", false
	}
	var category string
	if strings.HasPrefix(value, `"`) {
		if json.Unmarshal([]byte(value), &category) != nil {
			return "", false
		}
	} else if strings.HasPrefix(value, `'`) {
		if len(value) < 2 || !strings.HasSuffix(value, `'`) {
			return "", false
		}
		category = strings.ReplaceAll(value[1:len(value)-1], `\'`, `'`)
	} else if strings.HasPrefix(value, "[") || strings.HasSuffix(value, "]") {
		return "", false
	} else {
		category = value
	}
	if category == "" || strings.TrimSpace(category) != category || strings.ContainsFunc(category, unicode.IsControl) {
		return "", false
	}
	return category, true
}

func splitLenientTagList(inner string) ([]string, bool) {
	var parts []string
	var cur strings.Builder
	var quote rune
	escaped := false
	for _, r := range inner {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if quote != 0 {
			if r == '\\' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
			continue
		}
		if (r == '"' || r == '\'') && strings.TrimSpace(cur.String()) == "" {
			quote = r
			continue
		}
		if r == ',' || r == '，' {
			parts = append(parts, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if quote != 0 || escaped {
		return nil, false
	}
	parts = append(parts, strings.TrimSpace(cur.String()))
	return parts, true
}

func markdownTags(line string) ([]string, bool) {
	key, value, ok := commentKeyValue(line)
	if !ok {
		return nil, false
	}
	if key == "tags" {
		if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
			return nil, false
		}
		var raw []string
		if err := json.Unmarshal([]byte(value), &raw); err == nil {
			if len(raw) == 0 {
				return nil, false
			}
			cleaned := make([]string, 0, len(raw))
			seen := make(map[string]bool, len(raw))
			for _, tag := range raw {
				if tag == "" || strings.TrimSpace(tag) != tag || strings.ContainsFunc(tag, unicode.IsControl) {
					return nil, false
				}
				k := strings.ToLower(tag)
				if seen[k] {
					continue
				}
				seen[k] = true
				cleaned = append(cleaned, tag)
			}
			if len(cleaned) == 0 {
				return nil, false
			}
			return cleaned, true
		}
		inner := strings.TrimSpace(value[1 : len(value)-1])
		if inner == "" {
			return nil, false
		}
		parts, ok := splitLenientTagList(inner)
		if !ok {
			return nil, false
		}
		cleaned := make([]string, 0, len(parts))
		seen := make(map[string]bool, len(parts))
		for _, tag := range parts {
			if tag == "" {
				continue
			}
			if strings.ContainsFunc(tag, unicode.IsControl) {
				return nil, false
			}
			k := strings.ToLower(tag)
			if seen[k] {
				continue
			}
			seen[k] = true
			cleaned = append(cleaned, tag)
		}
		if len(cleaned) == 0 {
			return nil, false
		}
		return cleaned, true
	}
	if key == "category" {
		if category, ok := markdownCategory(line); ok {
			return []string{category}, true
		}
	}
	return nil, false
}

func isCanonicalTagAnnotation(line string, tags []string) bool {
	trimmed := strings.TrimSpace(line)
	if len(tags) == 0 {
		return false
	}
	if trimmed == tagsLine(tags) {
		return true
	}
	return len(tags) == 1 && trimmed == categoryLine(tags[0])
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

func sectionRank(section int) int {
	switch section {
	case 3: // Blocked
		return 3
	case 2: // Flagged
		return 2
	case 0: // Pinned
		return 1
	default: // Learned
		return 0
	}
}

func ParseVocabularyMarkdown(text string) MarkdownVocabulary {
	result, _ := parseVocabularyMarkdown(text)
	return result
}

func parseVocabularyMarkdown(text string) (MarkdownVocabulary, bool) {
	result := MarkdownVocabulary{
		Corrections: map[string]string{},
		Categories:  map[string]string{},
		Tags:        map[string][]string{},
	}
	type parsedEntry struct {
		word    string
		section int
	}
	var order []string
	entries := map[string]parsedEntry{}
	dirty := false
	section := -1
	var pendingTags []string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if labels, ok := markdownTags(line); ok && section >= 0 && section != 1 {
			if !isCanonicalTagAnnotation(line, labels) {
				dirty = true
			}
			pendingTags = labels
			continue
		}
		labels := pendingTags
		pendingTags = nil
		if strings.HasPrefix(line, "#") {
			section = sectionIndex(line)
			continue
		}
		word, to, inlineTags, _, hadInlineComment := markdownItemWithTags(section, line)
		if hadInlineComment {
			dirty = true
		}
		if word == "" {
			if section >= 0 && strings.HasPrefix(line, "- ") && containsHTMLCommentMarker(line) {
				dirty = true
			}
			continue
		}
		if section == 1 {
			result.Corrections[word] = to
			continue
		}
		key := strings.ToLower(word)
		mergedTags := mergeTagSlices(labels, inlineTags)
		if existing, seen := entries[key]; seen {
			dirty = true
			if sectionRank(section) > sectionRank(existing.section) {
				existing.section = section
				existing.word = word
				entries[key] = existing
			}
			combined := mergeTagSlices(result.Tags[key], mergedTags)
			if len(combined) > 0 {
				result.Tags[key] = combined
				result.Categories[key] = combined[0]
			}
			continue
		}
		order = append(order, key)
		entries[key] = parsedEntry{word: word, section: section}
		if len(mergedTags) > 0 {
			result.Tags[key] = slices.Clone(mergedTags)
			result.Categories[key] = mergedTags[0]
		} else {
			result.Categories[key] = ""
		}
	}
	for _, key := range order {
		entry := entries[key]
		switch entry.section {
		case 0:
			result.Pinned = append(result.Pinned, entry.word)
		case 2:
			result.Flagged = append(result.Flagged, entry.word)
		case 3:
			result.Blocked = append(result.Blocked, entry.word)
		case 4:
			result.Learned = append(result.Learned, entry.word)
		}
	}
	return result, dirty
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
		word, to, _, _, hadInlineComment := markdownItemWithTags(section, line)
		if word != "" {
			values, ok := pending[section][word]
			if ok {
				if section == 1 {
					if hadInlineComment || (len(values) > 0 && values[0] != to) {
						target := to
						if len(values) > 0 {
							target = values[0]
						}
						line = "- " + word + " -> " + target
					}
				} else {
					if hadInlineComment {
						line = "- " + word
					}
					if len(values) > 0 {
						if slices.Equal(values, annotatedTags) && isCanonicalTagAnnotation(annotation, values) {
							out = append(out, annotation)
						} else {
							out = append(out, tagsLine(values))
						}
					}
				}
				out = append(out, line)
				delete(pending[section], word)
			}
			annotation, annotatedTags = "", nil
			continue
		}
		if section >= 0 && strings.HasPrefix(trimmed, "- ") && containsHTMLCommentMarker(trimmed) {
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
	words, mdDirty := parseVocabularyMarkdown(string(data))
	next := VocabularySnapshot{Version: vocabularyVersion, Terms: map[string]term{}, Corrections: map[string]CorrectionEntry{}}
	now := time.Now().UnixNano()
	repair := mdDirty
	if v.state.sanitize() {
		repair = true
	}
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
