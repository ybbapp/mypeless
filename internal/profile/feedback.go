package profile

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile/syncpath"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

type YellowCard struct {
	Word        string    `json:"word"`
	FlaggedAt   time.Time `json:"flaggedAt"`
	PrevGroup   string    `json:"prevGroup"`
	HistoryIDs  []int64   `json:"historyIds,omitempty"`
	Snippets    []string  `json:"snippets,omitempty"`
	ContextHint string    `json:"context_hint,omitempty"`
}

type RedCard struct {
	Word       string    `json:"word"`
	RejectedAt time.Time `json:"rejectedAt"`
	RejectedBy string    `json:"rejectedBy"`
	PrevGroup  string    `json:"prevGroup"`
}

type VocabFeedback struct {
	Version        int                     `json:"version"`
	YellowCards    []YellowCard            `json:"yellowCards"`
	RedCards       []RedCard               `json:"redCards"`
	LastResolution *domain.VocabResolution `json:"lastResolution,omitempty"`
}

func (store *Store) FeedbackPath() string { return filepath.Join(store.dir, syncpath.VocabFeedback) }

func (store *Store) ReadVocabFeedback() (VocabFeedback, error) {
	var data VocabFeedback
	path := store.FeedbackPath()
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return VocabFeedback{Version: 1}, nil
	}
	if err != nil {
		return data, err
	}
	if !info.Mode().IsRegular() || info.Size() > syncpath.MaxBytes {
		return data, os.ErrInvalid
	}
	file, err := os.Open(path)
	if err != nil {
		return data, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, syncpath.MaxBytes+1))
	if err != nil {
		return data, err
	}
	if len(raw) > syncpath.MaxBytes || json.Unmarshal(raw, &data) != nil || data.Version != 1 {
		return VocabFeedback{}, os.ErrInvalid
	}
	return data, nil
}

func (store *Store) WriteVocabFeedback(data VocabFeedback) error {
	data.Version = 1
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if len(raw) > syncpath.MaxBytes {
		return os.ErrInvalid
	}
	temp, err := os.CreateTemp(store.dir, ".feedback-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(raw)
	if err = errors.Join(err, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), store.FeedbackPath())
}

func (store *Store) LastResolution() *domain.VocabResolution {
	data, _ := store.ReadVocabFeedback()
	return data.LastResolution
}

func (store *Store) CaptureWord(dbDir, word string) (string, []int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	db, err := storage.OpenReadOnly(ctx, filepath.Join(dbDir, "mypeless.db"))
	if err != nil {
		return "", nil
	}
	defer db.Close()
	hits, err := db.FindHistorySnippetsForWord(ctx, word, 3)
	if err != nil {
		return "", nil
	}
	var ids []int64
	var lines []string
	for _, hit := range hits {
		ids = append(ids, hit.ID)
		line := hit.Text
		if hit.AppName != "" {
			line = hit.AppName + ": " + line
		}
		lines = append(lines, strings.Join(strings.Fields(line), " "))
	}
	return shortContext(lines), ids
}

func shortContext(lines []string) string {
	chars := []rune(strings.Join(lines, "\n"))
	return string(chars[:min(len(chars), 160)])
}

func (store *Store) ReadCards() ([]domain.VocabularyWord, error) {
	data, err := store.ReadVocabFeedback()
	if err != nil {
		return nil, err
	}
	var words []domain.VocabularyWord
	for _, card := range data.YellowCards {
		words = append(words, domain.VocabularyWord{
			Text: card.Word, Pinned: card.PrevGroup == "pinned", FlaggedAt: card.FlaggedAt.UnixNano(),
			FlagHistoryIDs: card.HistoryIDs[:min(3, len(card.HistoryIDs))], FlagContext: shortContext(card.Snippets),
		})
	}
	for _, card := range data.RedCards {
		words = append(words, domain.VocabularyWord{
			Text: card.Word, Pinned: card.PrevGroup == "pinned",
			RejectedAt: card.RejectedAt.UnixNano(), RejectedBy: card.RejectedBy,
		})
	}
	return words, nil
}

// WriteCards runs under the vocabulary lock. Avoid reentering Store.Reload.
func (store *Store) WriteCards(snap stt.VocabularySnapshot, before string) error {
	old, err := store.ReadVocabFeedback()
	if err != nil {
		return err
	}
	data := VocabFeedback{Version: 1, YellowCards: []YellowCard{}, RedCards: []RedCard{}, LastResolution: old.LastResolution}
	for _, word := range snap.Cards() {
		group := "learned"
		if word.Pinned {
			group = "pinned"
		} else if word.Seed {
			group = "seed"
		}
		if word.Card == domain.VocabCardRed {
			at, by := word.RejectedAt, word.RejectedBy
			if by == "" {
				at = snap.Terms[strings.ToLower(word.Text)].UpdatedAt
				by = "agent"
			}
			data.RedCards = append(data.RedCards, RedCard{word.Text, time.Unix(0, at).UTC(), by, group})
			continue
		}
		card := YellowCard{Word: word.Text, FlaggedAt: time.Unix(0, word.FlaggedAt).UTC(), PrevGroup: group, HistoryIDs: word.FlagHistoryIDs}
		if word.FlagContext == "" {
			card.ContextHint = "no_recent_match"
		} else {
			card.Snippets = strings.Split(word.FlagContext, "\n")
		}
		data.YellowCards = append(data.YellowCards, card)
	}
	if before != "" {
		items := InferVocabResolution(before, snap.Markdown(""))
		if len(items) > 0 && (old.LastResolution == nil || staleResolution(old, items)) {
			now := time.Now().UTC()
			data.LastResolution = &domain.VocabResolution{RunID: now.Format(time.RFC3339Nano), ResolvedAt: now, Items: items}
		}
	}
	if len(data.RedCards)+len(data.YellowCards) == 0 && data.LastResolution == nil && old.RedCards == nil && old.YellowCards == nil {
		return nil
	}
	if reflect.DeepEqual(data, old) {
		return nil
	}
	return store.WriteVocabFeedback(data)
}

func staleResolution(data VocabFeedback, items []domain.VocabResolutionItem) bool {
	// A previously unresolved card can be resolved by a later Markdown-only run.
	for _, item := range items {
		for _, prior := range data.LastResolution.Items {
			if prior.Word == item.Word && prior.Action == "kept_yellow" && item.Action != "kept_yellow" {
				return true
			}
		}
	}
	for _, card := range data.YellowCards {
		if card.FlaggedAt.After(data.LastResolution.ResolvedAt) {
			return true
		}
	}
	return false
}

func InferVocabResolution(before, after string) []domain.VocabResolutionItem {
	previous := stt.ParseVocabularyMarkdown(before)
	next := stt.ParseVocabularyMarkdown(after)
	var items []domain.VocabResolutionItem
	for _, word := range previous.Flagged {
		item := domain.VocabResolutionItem{Word: word}
		switch {
		case slices.Contains(next.Flagged, word):
			item.Action = "kept_yellow"
		case next.Corrections[word] != "":
			item.Action, item.Target = "corrected", next.Corrections[word]
		case slices.Contains(next.Blocked, word):
			item.Action = "removed"
		case slices.Contains(next.Pinned, word), slices.Contains(next.Learned, word):
			item.Action = "kept_valid"
		default:
			item.Action = "removed"
		}
		items = append(items, item)
	}
	return items
}
