package stt

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var sections = []string{"固定词表", "纠错映射", "屏蔽词", "自动学习"}

type MarkdownVocabulary struct {
	Pinned, Blocked, Learned []string
	Corrections              map[string]string
}

func markdownItem(section int, line string) (string, string) {
	word, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
	if !ok || section < 0 {
		return "", ""
	}
	word = strings.TrimSpace(word)
	if section == 1 {
		for _, sep := range []string{"->", "=>", "→"} {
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

func sectionIndex(line string) int {
	if !strings.HasPrefix(line, "## ") {
		return -1
	}
	return slices.Index(sections, strings.TrimSpace(line[3:]))
}

func ParseVocabularyMarkdown(text string) MarkdownVocabulary {
	result := MarkdownVocabulary{Corrections: map[string]string{}}
	section := -1
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			section = sectionIndex(line)
			continue
		}
		word, to := markdownItem(section, line)
		if word == "" {
			continue
		}
		switch section {
		case 0:
			result.Pinned = append(result.Pinned, word)
		case 1:
			result.Corrections[word] = to
		case 2:
			result.Blocked = append(result.Blocked, word)
		case 3:
			result.Learned = append(result.Learned, word)
		}
	}
	return result
}

func (snap VocabularySnapshot) Markdown(original string) string {
	if original == "" {
		original = "# 个人词库\n"
	}
	pending := make([]map[string]string, len(sections))
	for index := range pending {
		pending[index] = map[string]string{}
	}
	for _, item := range snap.Terms {
		index := 3
		if item.Blocked {
			index = 2
		} else if item.Pinned {
			index = 0
		}
		pending[index][item.Text] = ""
	}
	for _, entry := range snap.Corrections {
		if !entry.Blocked {
			pending[1][entry.From] = entry.To
		}
	}
	var out []string
	flush := func(index int) {
		if index < 0 || pending[index] == nil {
			return
		}
		var added []string
		for word, to := range pending[index] {
			if to != "" {
				word += " -> " + to
			}
			added = append(added, "- "+word)
		}
		slices.Sort(added)
		out = append(out, added...)
		pending[index] = nil
	}
	section := -1
	for line := range strings.SplitSeq(strings.TrimSuffix(original, "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			flush(section)
			section = sectionIndex(trimmed)
		}
		if word, to := markdownItem(section, line); word != "" {
			if target, ok := pending[section][word]; !ok || target != to {
				continue
			}
			delete(pending[section], word)
		}
		out = append(out, line)
	}
	flush(section)
	for index, name := range sections {
		if pending[index] != nil {
			out = append(out, "", "## "+name)
			flush(index)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

type markdownFile struct {
	path, text string
	info       os.FileInfo
}

func (v *Vocabulary) BindMarkdown(path string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.markdown = markdownFile{path: path}
	return v.syncMarkdown()
}

func (v *Vocabulary) SyncFromMarkdown() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.syncMarkdown()
}

func (file *markdownFile) unchanged(info os.FileInfo) bool {
	return file.info != nil && os.SameFile(file.info, info) && file.info.Size() == info.Size() && file.info.ModTime().Equal(info.ModTime())
}

func (v *Vocabulary) syncMarkdown() error {
	file := &v.markdown
	if file.path == "" {
		return nil
	}
	info, err := os.Stat(file.path)
	if err != nil || file.unchanged(info) {
		return err
	}
	data, err := os.ReadFile(file.path)
	if err != nil {
		return err
	}
	if file.text != "" && string(data) == file.text {
		file.info = info
		return nil
	}
	words := ParseVocabularyMarkdown(string(data))
	next := VocabularySnapshot{Version: vocabularyVersion, Terms: map[string]term{}, Corrections: map[string]CorrectionEntry{}}
	now := time.Now().UnixNano()
	add := func(list []string, pinned, blocked bool) {
		for _, word := range list {
			key := strings.ToLower(word)
			item := v.state.Terms[key]
			if item.Text != word || item.Pinned != pinned || item.Blocked != blocked {
				item.Text, item.Pinned, item.Blocked = word, pinned, blocked
				item.UpdatedAt, item.DeviceID = max(now, item.UpdatedAt+1), v.deviceID
			}
			next.Terms[key] = item
		}
	}
	add(words.Learned, false, false)
	add(words.Pinned, true, false)
	add(words.Blocked, false, true)
	for from, entry := range v.state.Corrections {
		if entry.Blocked {
			next.Corrections[from] = entry
		}
	}
	for from, to := range words.Corrections {
		entry := v.state.Corrections[from]
		if entry.To != to || entry.Blocked {
			entry = CorrectionEntry{From: from, To: to, Pinned: true, UpdatedAt: max(now, entry.UpdatedAt+1), DeviceID: v.deviceID}
		}
		next.Corrections[from] = entry
	}
	file.info, file.text = info, string(data)
	v.state = next
	v.refreshGlossaryLocked()
	return nil
}

func (file *markdownFile) write(next VocabularySnapshot) error {
	if file.path == "" {
		return nil
	}
	text := next.Markdown(file.text)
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
	if err = os.Rename(temp.Name(), file.path); err != nil {
		return err
	}
	file.text = text
	if nextInfo, statErr := os.Stat(file.path); statErr == nil {
		file.info = nextInfo
	} else {
		file.info = nil
	}
	return nil
}
