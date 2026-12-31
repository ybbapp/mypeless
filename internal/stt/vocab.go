package stt

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ybbapp/mypeless/internal/domain"
)

const maxWords = 100

var seeds = strings.Fields("API PR CI CD SSH CLI SDK UI UX LLM STT TTS SQL SQLite URL JSON DNS TLS WebRTC iCloud macOS iOS Git GitHub Docker DMG ad-hoc PDF Excel PowerPoint HTTP HTTPS AI CPU GPU VPN HTML CSS JavaScript TypeScript Python Swift OpenAI")

type term struct {
	Text              string
	Count             int
	Last              int64
	Pinned            bool
	Blocked           bool
	UpdatedAt         int64
	DeviceID          string
	Aliases           []string
	AliasesUpdatedAt  int64   `json:",omitempty"`
	Category          string   `json:"category,omitempty"`
	CategoryUpdatedAt int64    `json:",omitempty"`
	Tags              []string `json:"tags,omitempty"`
	TagsUpdatedAt     int64    `json:",omitempty"`
	TagsLocked        bool     `json:"tagsLocked,omitempty"`
	PrevGroup         string  `json:",omitempty"`
	Flagged           bool    `json:",omitempty"`
	FlaggedAt         int64   `json:",omitempty"`
	FlagPrevPinned    bool    `json:",omitempty"`
	FlagContext       string  `json:",omitempty"`
	FlagHistoryIDs    []int64 `json:"FlagHistoryIds,omitempty"`
	RejectedAt        int64   `json:",omitempty"`
	RejectedBy        string  `json:",omitempty"`
	// Keep explicit restores newer than stale cards, even for learned words.
	ClearedAt  int64 `json:",omitempty"`
	RestoredAt int64 `json:",omitempty"`
}

type VocabularyFeedback interface {
	CaptureWord(dbDir, word string) (string, []int64)
	FeedbackPath() string
	ReadCards() ([]domain.VocabularyWord, error)
	WriteCards(VocabularySnapshot, string) error
	LastResolution() *domain.VocabResolution
}

type Vocabulary struct {
	feedback     VocabularyFeedback
	markdown     markdownFile
	mu           sync.Mutex
	path         string
	state        VocabularySnapshot
	glossarySnap VocabularySnapshot
	deviceID     string
	dirty        bool
	onChange     func()
}

// SetOnChange registers a callback invoked asynchronously after any vocabulary
// mutation completes and v.mu has been released. Passing nil disables
// notifications.
func (v *Vocabulary) SetOnChange(fn func()) {
	v.mu.Lock()
	v.onChange = fn
	v.mu.Unlock()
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

func (item term) inactive() bool { return item.Blocked || item.Flagged }

func lastUsed(at int64) time.Time {
	if at == 0 {
		return time.Time{}
	}
	return time.Unix(0, at).UTC()
}

func (item term) group() string {
	if item.Pinned || item.FlagPrevPinned {
		return "pinned"
	}
	if item.Count < 2 && containsFold(seeds, item.Text) {
		return "seed"
	}
	return "learned"
}

func (item term) word() domain.VocabularyWord {
	tags := item.effectiveTags()
	cat := ""
	if len(tags) > 0 {
		cat = tags[0]
	}
	w := domain.VocabularyWord{
		Text: item.Text, Pinned: item.Pinned || item.FlagPrevPinned,
		FlagContext: item.FlagContext, FlaggedAt: item.FlaggedAt,
		FlagHistoryIDs: slices.Clone(item.FlagHistoryIDs),
		RejectedAt:     item.RejectedAt, RejectedBy: item.RejectedBy,
		Aliases: slices.Clone(item.Aliases), Count: item.Count, LastUsed: lastUsed(item.Last),
		DeviceID: item.DeviceID, Category: cat, Tags: slices.Clone(tags),
		Seed: item.group() == "seed",
	}
	if item.Blocked {
		w.Card = domain.VocabCardRed
	} else if item.Flagged {
		w.Card = domain.VocabCardYellow
	}
	if item.inactive() {
		w.PrevGroup = item.PrevGroup
		if w.PrevGroup == "" {
			w.PrevGroup = item.group()
		}
		w.Pinned, w.Seed = w.PrevGroup == "pinned", w.PrevGroup == "seed"
		if w.Card == domain.VocabCardRed && w.RejectedBy == "" {
			w.RejectedBy, w.RejectedAt = "agent", item.UpdatedAt
		}
	}
	return w
}

func (snap VocabularySnapshot) Cards() []domain.VocabularyWord {
	var cards []domain.VocabularyWord
	for _, item := range snap.Terms {
		if item.inactive() {
			cards = append(cards, item.word())
		}
	}
	slices.SortFunc(cards, func(a, b domain.VocabularyWord) int { return strings.Compare(a.Text, b.Text) })
	return cards
}

func (v *Vocabulary) ListBlocked() []domain.VocabularyWord {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.DeleteFunc(v.state.Cards(), func(w domain.VocabularyWord) bool { return w.Card != domain.VocabCardRed })
}

func (v *Vocabulary) LastResolution() *domain.VocabResolution {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.feedback == nil {
		return nil
	}
	return v.feedback.LastResolution()
}

func (item *term) clearCard(now int64) {
	item.Pinned = item.FlagPrevPinned
	item.Flagged, item.Blocked, item.FlagPrevPinned = false, false, false
	item.FlagContext, item.FlagHistoryIDs, item.PrevGroup = "", nil, ""
	item.FlaggedAt, item.RejectedAt, item.RejectedBy = 0, 0, ""
	item.ClearedAt = now
}

func (v *Vocabulary) SetWord(word string, pinned bool) error {
	return v.editWord(word, func(item *term, now int64) error {
		if item.RejectedBy == "user" {
			return domain.ErrInvalidConfig
		}
		if item.inactive() {
			item.clearCard(now)
		}
		if !pinned {
			item.PrevGroup = item.group()
		}
		item.Pinned, item.Blocked, item.Last = pinned, !pinned, now
		return nil
	})
}

func (v *Vocabulary) FlagWord(word string) error {
	return v.editWord(word, func(item *term, now int64) error {
		if item.Blocked {
			return domain.ErrInvalidConfig
		}
		if !item.Flagged {
			item.PrevGroup = item.group()
			item.FlagPrevPinned, item.Pinned = item.Pinned, false
			item.Flagged, item.FlaggedAt = true, now
			if v.feedback != nil {
				item.FlagContext, item.FlagHistoryIDs = v.feedback.CaptureWord(filepath.Dir(v.path), item.Text)
			}
		}
		return nil
	})
}

func (v *Vocabulary) RejectWord(word string) error {
	return v.editWord(word, func(item *term, now int64) error {
		if !item.inactive() {
			item.PrevGroup = item.group()
			item.FlagPrevPinned = item.Pinned
		}
		item.Pinned, item.Flagged, item.Blocked = false, false, true
		item.RejectedBy, item.RejectedAt = "user", now
		return nil
	})
}

func (v *Vocabulary) UnflagWord(word string) error {
	return v.editWord(word, func(item *term, now int64) error {
		if !item.Flagged {
			return domain.ErrInvalidConfig
		}
		item.clearCard(now)
		return nil
	})
}

// UndoRejectWord restores the prior flag and its captured evidence in one write.
func (v *Vocabulary) UndoRejectWord(word string) error {
	return v.editWord(word, func(item *term, now int64) error {
		if !item.Blocked || item.FlaggedAt == 0 {
			return domain.ErrInvalidConfig
		}
		item.Blocked, item.Flagged = false, true
		item.RejectedAt, item.RejectedBy, item.RestoredAt = 0, "", now
		return nil
	})
}

func (v *Vocabulary) RestoreWord(word string) error {
	return v.editWord(word, func(item *term, now int64) error {
		if !item.Blocked {
			return domain.ErrInvalidConfig
		}
		item.clearCard(now)
		item.RestoredAt = now
		if !item.Pinned && !item.word().Seed {
			item.Count = max(2, item.Count)
		}
		return nil
	})
}

func (v *Vocabulary) editWord(word string, edit func(*term, int64) error) error {
	return v.editTerm(word, false, edit)
}

func (v *Vocabulary) editTerm(word string, existing bool, edit func(*term, int64) error) error {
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
	if existing && item.Text == "" && !containsFold(seeds, word) {
		found := false
		for _, entry := range next.Corrections {
			if entry.Pinned && next.enabled(entry) && strings.EqualFold(entry.To, word) {
				word, found = entry.To, true
				break
			}
		}
		if !found {
			return domain.ErrNotFound
		}
	}
	if !existing || item.Text == "" {
		item.Text = word
	}
	now := max(time.Now().UnixNano(), item.UpdatedAt+1, item.CategoryUpdatedAt+1, item.TagsUpdatedAt+1, item.AliasesUpdatedAt+1)
	if err := edit(&item, now); err != nil {
		return err
	}
	if existing {
		if item.CategoryUpdatedAt != now && item.TagsUpdatedAt != now && item.AliasesUpdatedAt != now {
			return nil
		}
	} else {
		item.UpdatedAt, item.DeviceID = now, v.deviceID
	}
	next.Terms[key] = item
	if err := v.save(next); err != nil {
		return err
	}
	if !existing {
		v.refreshGlossaryLocked()
	}
	return nil
}

func ranked(terms map[string]term) []term {
	var items []term
	for _, item := range terms {
		if !item.inactive() {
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
	return v.LearnWithContext(raw, processed, domain.ActiveAppContext{})
}

func (v *Vocabulary) LearnWithContext(raw, processed string, app domain.ActiveAppContext) error {
	before := map[string]bool{}
	for _, word := range candidates(raw) {
		before[word] = true
	}
	return v.learn(candidates(processed), extractCorrections(raw, processed), before, false, app)
}

func (v *Vocabulary) LearnExtracted(terms []string, corrections map[string]string) error {
	return v.LearnExtractedWithContext(terms, corrections, domain.ActiveAppContext{})
}

func (v *Vocabulary) LearnExtractedWithContext(terms []string, corrections map[string]string, app domain.ActiveAppContext) error {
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
	return v.learn(accepted, pairs, nil, true, app)
}

// TagAutoLearned applies restrained context-based tags to existing untagged,
// unlocked terms without overwriting user-edited or previously assigned tags.
func (v *Vocabulary) TagAutoLearned(wordContexts map[string]domain.ActiveAppContext) error {
	if len(wordContexts) == 0 {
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
	for word, app := range wordContexts {
		key := strings.ToLower(strings.TrimSpace(word))
		item, ok := next.Terms[key]
		if !ok || item.inactive() || item.TagsLocked || len(item.effectiveTags()) > 0 {
			continue
		}
		inferred := inferAutoTags(item.Text, app)
		if len(inferred) == 0 {
			continue
		}
		tagNow := max(now, item.UpdatedAt+1, item.CategoryUpdatedAt+1, item.TagsUpdatedAt+1)
		if item.applyTags(inferred, tagNow, false) {
			next.Terms[key] = item
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return v.save(next)
}

func (v *Vocabulary) learn(words []string, pairs map[string]string, before map[string]bool, refreshGlossary bool, app domain.ActiveAppContext) error {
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
		if next.Terms[strings.ToLower(to)].inactive() {
			continue
		}
		targets[strings.ToLower(to)] = true
		if next.record(from, to, now, v.deviceID, false) {
			changed = true
		}
	}
	for _, word := range words {
		key := strings.ToLower(word)
		item := next.Terms[key]
		if item.Pinned || item.inactive() || targets[key] {
			continue
		}
		item.Text, item.Last = strings.Clone(word), now
		item.UpdatedAt, item.DeviceID = now, v.deviceID
		item.Count++
		if !before[word] {
			item.Count += 2
		}
		if !item.TagsLocked && len(item.effectiveTags()) == 0 {
			if inferred := inferAutoTags(item.Text, app); len(inferred) > 0 {
				tagNow := max(now, item.CategoryUpdatedAt+1, item.TagsUpdatedAt+1)
				item.applyTags(inferred, tagNow, false)
			}
		}
		next.Terms[key] = item
		changed = true
	}
	if !changed {
		return nil
	}
	items := ranked(next.Terms)
	for _, item := range items[min(len(items), 500):] {
		if !item.Pinned && item.ClearedAt == 0 && len(item.Aliases) == 0 && item.Category == "" && len(item.Tags) == 0 {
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

func (v *Vocabulary) active(target domain.ActiveAppContext, display, full bool) []domain.VocabularyWord {
	v.mu.Lock()
	defer v.mu.Unlock()
	terms := v.state.Terms
	if display {
		terms = maps.Clone(terms)
		for key, item := range terms {
			if item.Flagged {
				item.Pinned, item.Flagged = item.FlagPrevPinned, false
				terms[key] = item
			}
		}
	}
	var words []domain.VocabularyWord
	seen := map[string]bool{}
	add := func(word domain.VocabularyWord) bool {
		key := strings.ToLower(word.Text)
		if seen[key] || terms[key].inactive() || (!full && len(words) >= maxWords) {
			return false
		}
		if item, ok := v.state.Terms[key]; display && ok {
			if full || item.Flagged {
				word = item.word()
			} else {
				// Keep the legacy selection flags and spelling for prompt callers.
				meta := item.word()
				meta.Text, meta.Pinned, meta.Seed = word.Text, word.Pinned, word.Seed
				word = meta
			}
		}
		seen[key] = true
		words = append(words, word)
		return true
	}
	items := ranked(terms)
	var pinnedItems []term
	for _, item := range items {
		if item.Pinned {
			pinnedItems = append(pinnedItems, item)
		}
	}
	if !display && !full {
		pinnedItems = prioritizeForTarget(pinnedItems, target, maxWords-len(words))
	}
	for _, item := range pinnedItems {
		add(domain.VocabularyWord{Text: item.Text, Pinned: true})
	}
	if v.markdown.path != "" {
		var targets []string
		visible := VocabularySnapshot{Terms: terms}
		for _, entry := range v.state.Corrections {
			if entry.Pinned && visible.enabled(entry) {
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
	var learnedItems []term
	for _, item := range items {
		if item.Count >= 2 || (display && v.state.Terms[strings.ToLower(item.Text)].Flagged && !item.word().Seed) {
			learnedItems = append(learnedItems, item)
		}
	}
	if !display && !full {
		learnedItems = prioritizeForTarget(learnedItems, target, maxWords-len(words))
	}
	for _, item := range learnedItems {
		add(domain.VocabularyWord{Text: item.Text})
	}
	for _, word := range seeds {
		add(domain.VocabularyWord{Text: word, Seed: true})
	}
	if full {
		for _, item := range items {
			add(domain.VocabularyWord{Text: item.Text})
		}
		for _, word := range v.state.Cards() {
			if word.Card == domain.VocabCardRed {
				words = append(words, word)
			}
		}
	}
	return words
}

var (
	_ domain.VocabularyDetailEditor = (*Vocabulary)(nil)
	_ domain.VocabularyTagsEditor   = (*Vocabulary)(nil)
)

func (v *Vocabulary) ListWords() []domain.VocabularyWord {
	return v.active(domain.ActiveAppContext{}, true, true)
}

func (v *Vocabulary) UpdateWordMeta(text string, aliases []string, category string) error {
	category = strings.TrimSpace(category)
	if strings.ContainsFunc(category, unicode.IsControl) {
		return domain.ErrInvalidConfig
	}
	var tags []string
	if category != "" {
		tags = []string{category}
	}
	return v.UpdateWordTags(text, aliases, tags)
}

func (v *Vocabulary) UpdateWordTags(text string, aliases []string, tags []string) error {
	cleanedTags, err := validateTags(tags)
	if err != nil {
		return err
	}
	var cleaned []string
	for _, alias := range aliases {
		alias = strings.TrimSpace(alias)
		if !validWord(alias) {
			return domain.ErrInvalidConfig
		}
		cleaned = append(cleaned, alias)
	}
	slices.Sort(cleaned)
	cleaned = slices.Compact(cleaned)
	return v.editTerm(text, true, func(item *term, now int64) error {
		if !slices.Equal(item.Aliases, cleaned) {
			item.Aliases, item.AliasesUpdatedAt = cleaned, now
		}
		item.applyTags(cleanedTags, now, true)
		return nil
	})
}

func (v *Vocabulary) Words() []domain.VocabularyWord {
	return v.active(domain.ActiveAppContext{}, true, false)
}

func (v *Vocabulary) Hints(target domain.ActiveAppContext) []string {
	var hints []string
	for _, word := range v.active(target, false, false) {
		hints = append(hints, word.Text)
	}
	return hints
}
