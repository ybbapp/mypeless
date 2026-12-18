package stt

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const maxWords = 100

var seeds = strings.Fields("API PR CI CD SSH CLI SDK UI UX LLM STT TTS SQL SQLite URL JSON DNS TLS WebRTC iCloud macOS iOS Git GitHub Docker DMG ad-hoc PDF Excel PowerPoint HTTP HTTPS AI CPU GPU VPN HTML CSS JavaScript TypeScript Python Swift OpenAI")

type term struct {
	Text      string
	Count     int
	Last      int64
	Pinned    bool
	Blocked   bool
	UpdatedAt int64
	DeviceID  string
	Aliases   []string
}

type Vocabulary struct {
	markdown     markdownFile
	mu           sync.Mutex
	path         string
	state        VocabularySnapshot
	glossarySnap VocabularySnapshot
	deviceID     string
	dirty        bool
}

func (v *Vocabulary) refreshGlossaryLocked() {
	v.glossarySnap = v.state.clone()
}

// RefreshGlossary explicitly publishes the current vocabulary state to the
// prompt glossary snapshot used for LLM prompt-cache stability.
func (v *Vocabulary) RefreshGlossary() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.refreshGlossaryLocked()
}

func (v *Vocabulary) glossarySnapshot() VocabularySnapshot {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.glossarySnap.Terms == nil && v.glossarySnap.Corrections == nil {
		return VocabularySnapshot{Version: vocabularyVersion, Terms: map[string]term{}, Corrections: map[string]CorrectionEntry{}}
	}
	return v.glossarySnap.clone()
}

func (v *Vocabulary) SetWord(word string, pinned bool) error {
	word = strings.TrimSpace(word)
	if !validWord(word) {
		return domain.ErrInvalidConfig
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.syncMarkdown(); err != nil {
		return err
	}
	next := v.state.clone()
	key := strings.ToLower(word)
	item := next.Terms[key]
	item.Text, item.Pinned, item.Blocked = word, pinned, !pinned
	item.Last = time.Now().UnixNano()
	item.UpdatedAt, item.DeviceID = max(item.Last, item.UpdatedAt+1), v.deviceID
	next.Terms[key] = item
	count := 0
	for _, item := range next.Terms {
		if item.Pinned {
			count++
		}
	}
	if pinned && count > maxWords {
		return domain.ErrInvalidConfig
	}
	if err := v.save(next); err != nil {
		return err
	}
	v.refreshGlossaryLocked()
	return nil
}

func ranked(terms map[string]term) []term {
	var items []term
	for _, item := range terms {
		if !item.Blocked {
			items = append(items, item)
		}
	}
	now := time.Now()
	score := func(item term) float64 {
		days := now.Sub(time.Unix(0, item.Last)).Hours() / 24
		return float64(item.Count) / (1 + max(0, days)/14)
	}
	slices.SortFunc(items, func(left, right term) int {
		if left.Pinned != right.Pinned {
			if left.Pinned {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(score(right), score(left)), cmp.Compare(right.Last, left.Last), strings.Compare(left.Text, right.Text))
	})
	return items
}

func (v *Vocabulary) Learn(raw, processed string) error {
	before := map[string]bool{}
	for _, word := range candidates(raw) {
		before[word] = true
	}
	return v.learn(candidates(processed), extractCorrections(raw, processed), before, false)
}

func (v *Vocabulary) LearnExtracted(terms []string, corrections map[string]string) error {
	var accepted []string
	seen := map[string]bool{}
	for _, word := range terms {
		if !validWord(word) || seen[strings.ToLower(word)] {
			continue
		}
		if technical(word, true) || slices.Contains(candidates(word), word) || (namedEntity.MatchString(word) && !filler.MatchString(word)) {
			accepted = append(accepted, word)
			seen[strings.ToLower(word)] = true
		}
	}
	pairs := make(map[string]string)
	for from, to := range corrections {
		if crediblePair(from, to) {
			pairs[from] = to
		}
	}
	return v.learn(accepted, pairs, nil, true)
}

func (v *Vocabulary) learn(words []string, pairs map[string]string, before map[string]bool, refreshGlossary bool) error {
	if len(words)+len(pairs) == 0 {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.syncMarkdown(); err != nil {
		return err
	}
	next := v.state.clone()
	now := time.Now().UnixNano()
	changed := false
	targets := make(map[string]bool)
	for from, to := range pairs {
		targets[strings.ToLower(to)] = true
		if next.record(from, to, now, v.deviceID, false) {
			changed = true
		}
	}
	for _, word := range words {
		key := strings.ToLower(word)
		item := next.Terms[key]
		if item.Pinned || item.Blocked || targets[key] {
			continue
		}
		item.Text, item.Last = strings.Clone(word), now
		item.UpdatedAt, item.DeviceID = now, v.deviceID
		item.Count++
		if !before[word] {
			item.Count += 2
		}
		next.Terms[key] = item
		changed = true
	}
	if !changed {
		return nil
	}
	items := ranked(next.Terms)
	for _, item := range items[min(len(items), 500):] {
		if !item.Pinned && len(item.Aliases) == 0 {
			delete(next.Terms, strings.ToLower(item.Text))
		}
	}
	if err := v.save(next); err != nil {
		return err
	}
	if refreshGlossary {
		v.refreshGlossaryLocked()
	}
	return nil
}

func (v *Vocabulary) active(target domain.ActiveAppContext) []domain.VocabularyWord {
	v.mu.Lock()
	defer v.mu.Unlock()
	var words []domain.VocabularyWord
	seen := map[string]bool{}
	add := func(word domain.VocabularyWord) bool {
		key := strings.ToLower(word.Text)
		if seen[key] || v.state.Terms[key].Blocked || len(words) >= maxWords {
			return false
		}
		seen[key] = true
		words = append(words, word)
		return true
	}
	items := ranked(v.state.Terms)
	for _, item := range items {
		if item.Pinned {
			add(domain.VocabularyWord{Text: item.Text, Pinned: true})
		}
	}
	if v.markdown.path != "" {
		var targets []string
		for _, entry := range v.state.Corrections {
			if entry.Pinned && v.state.enabled(entry) {
				targets = append(targets, entry.To)
			}
		}
		slices.Sort(targets)
		for _, word := range targets {
			add(domain.VocabularyWord{Text: word})
		}
	}
	for _, text := range []string{target.AppName, target.WindowTitle, target.SelectedText} {
		count := 0
		for _, word := range candidates(text) {
			if add(domain.VocabularyWord{Text: word}) {
				count++
			}
			if count == 4 {
				break
			}
		}
	}
	for _, item := range items {
		if item.Count >= 2 {
			add(domain.VocabularyWord{Text: item.Text})
		}
	}
	for _, word := range seeds {
		add(domain.VocabularyWord{Text: word, Seed: true})
	}
	return words
}

func (v *Vocabulary) Words() []domain.VocabularyWord { return v.active(domain.ActiveAppContext{}) }

func (v *Vocabulary) Hints(target domain.ActiveAppContext) []string {
	var hints []string
	for _, word := range v.active(target) {
		hints = append(hints, word.Text)
	}
	return hints
}
