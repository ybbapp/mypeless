package stt

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ybbapp/mypeless/internal/domain"
)

const maxWords = 100

var seeds = strings.Fields("API PR CI CD SSH CLI SDK UI UX LLM STT TTS SQL SQLite URL JSON DNS TLS WebRTC iCloud macOS iOS Git GitHub Docker DMG ad-hoc PDF Excel PowerPoint HTTP HTTPS AI CPU GPU VPN HTML CSS JavaScript TypeScript Python Swift OpenAI")
var englishWord = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]*(?:-[A-Za-z0-9]+)*\b`)

type term struct {
	Text    string
	Count   int
	Last    int64
	Pinned  bool
	Blocked bool
}

type Vocabulary struct {
	mu    sync.Mutex
	path  string
	terms map[string]term
}

func OpenVocabulary(path string) (*Vocabulary, error) {
	v := &Vocabulary{path: path, terms: make(map[string]term)}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &v.terms); err != nil {
		return nil, err
	}
	if v.terms == nil {
		return nil, domain.ErrInvalidConfig
	}
	return v, nil
}

func (v *Vocabulary) save(next map[string]term) error {
	file, err := os.CreateTemp(filepath.Dir(v.path), ".vocab-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(next)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), v.path); err != nil {
		return err
	}
	v.terms = next
	return nil
}

func (v *Vocabulary) SetWord(word string, pinned bool) error {
	word = strings.TrimSpace(word)
	if word == "" || len([]rune(word)) > 48 || strings.IndexFunc(word, unicode.IsControl) >= 0 {
		return domain.ErrInvalidConfig
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	next := maps.Clone(v.terms)
	next[strings.ToLower(word)] = term{Text: word, Pinned: pinned, Blocked: !pinned, Last: time.Now().UnixNano()}
	count := 0
	for _, item := range next {
		if item.Pinned {
			count++
		}
	}
	if count > maxWords {
		return domain.ErrInvalidConfig
	}
	return v.save(next)
}

func candidates(text string) []string {
	var words []string
	for _, word := range englishWord.FindAllString(text, 512) {
		if len(word) >= 2 && len(word) <= 32 {
			words = append(words, word)
		}
	}
	return words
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
	v.mu.Lock()
	defer v.mu.Unlock()
	next := maps.Clone(v.terms)
	now := time.Now().UnixNano()
	for _, word := range candidates(processed) {
		key := strings.ToLower(word)
		item := next[key]
		if item.Pinned || item.Blocked || (before[word] && word == key) {
			continue
		}
		item.Text, item.Last = strings.Clone(word), now
		item.Count++
		if !before[word] {
			item.Count += 2
		}
		next[key] = item
	}
	if maps.Equal(next, v.terms) {
		return nil
	}
	items := ranked(next)
	for _, item := range items[min(len(items), 500):] {
		delete(next, strings.ToLower(item.Text))
	}
	return v.save(next)
}

func (v *Vocabulary) active(target domain.ActiveAppContext) []domain.VocabularyWord {
	v.mu.Lock()
	defer v.mu.Unlock()
	var words []domain.VocabularyWord
	seen := map[string]bool{}
	add := func(word domain.VocabularyWord) bool {
		key := strings.ToLower(word.Text)
		if seen[key] || v.terms[key].Blocked || len(words) >= maxWords {
			return false
		}
		seen[key] = true
		words = append(words, word)
		return true
	}
	items := ranked(v.terms)
	for _, item := range items {
		if item.Pinned {
			add(domain.VocabularyWord{Text: item.Text, Pinned: true})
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
