package pipeline

import (
	"context"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

var _ domain.IMELearner = (*Controller)(nil)

func (c *Controller) LearnIME(ctx context.Context, entries []domain.IMELearnEntry) error {
	if len(entries) == 0 || len(entries) > domain.IMELearnLimit {
		return domain.ErrInvalidConfig
	}
	vocab, ok := c.deps.Vocabulary.(*stt.Vocabulary)
	if !ok || vocab == nil {
		return domain.ErrInvalidConfig
	}
	snap := vocab.ExportSnapshot()
	// Merge cumulative frequencies only for terms we created. Manual edits,
	// feedback and desktop learning take ownership of a term via DeviceID.
	// The next personal compiler snapshot picks up the changed frequencies.
	const origin = "mobile-ime"
	blocked := make(map[string]bool, len(snap.Terms)+len(snap.Corrections))
	for key, term := range snap.Terms {
		blocked[key] = term.DeviceID != origin || term.Pinned || term.Blocked || term.Flagged || term.RejectedBy != "" || len(term.Aliases) != 0
	}
	for from := range snap.Corrections {
		blocked[strings.ToLower(from)] = true
	}
	clear(snap.Terms)
	clear(snap.Corrections)
	now := time.Now().Unix()
	for _, entry := range entries {
		if !entry.Valid() {
			return domain.ErrInvalidConfig
		}
		key := strings.ToLower(entry.Text)
		if entry.Count < 2 || blocked[key] {
			continue
		}
		term := snap.Terms[key]
		if term.Count >= entry.Count {
			continue
		}
		term.Text, term.Count, term.DeviceID = entry.Text, entry.Count, origin
		term.Last = time.Unix(min(now, entry.LastUsedAt), 0).UnixNano()
		term.UpdatedAt = term.Last
		snap.Terms[key] = term
	}
	if err := ctx.Err(); err != nil || len(snap.Terms) == 0 {
		return err
	}
	return vocab.ImportAndMerge(snap)
}
