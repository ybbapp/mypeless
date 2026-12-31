package stt

import (
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waitNotify(t *testing.T, ch <-chan VocabularySnapshot, label string) VocabularySnapshot {
	t.Helper()
	select {
	case snap := <-ch:
		return snap
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SetOnChange callback after %s", label)
		return VocabularySnapshot{}
	}
}

func assertNoNotify(t *testing.T, ch <-chan VocabularySnapshot, label string) {
	t.Helper()
	select {
	case snap := <-ch:
		t.Fatalf("unexpected SetOnChange callback after %s: %+v", label, snap)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestVocabularySetOnChangeMutationPaths(t *testing.T) {
	dir := t.TempDir()
	vocab := openTestVocabulary(t, filepath.Join(dir, "vocab.json"))

	notified := make(chan VocabularySnapshot, 16)
	vocab.SetOnChange(func() {
		// Calling ExportSnapshot and ListWords inside the callback verifies
		// v.mu is NOT held during invocation (otherwise this would deadlock).
		snap := vocab.ExportSnapshot()
		_ = vocab.ListWords()
		notified <- snap
	})

	// 1. Add / pin word via SetWord.
	checkVocab(t, vocab.SetWord("Mypeless", true))
	snap := waitNotify(t, notified, "SetWord(pin)")
	if !snap.Terms["mypeless"].Pinned {
		t.Fatalf("expected Mypeless pinned in callback snapshot, got %+v", snap.Terms["mypeless"])
	}

	// 2. Edit word metadata / tags.
	checkVocab(t, vocab.UpdateWordTags("Mypeless", []string{"麦皮勒斯"}, []string{"产品"}))
	snap = waitNotify(t, notified, "UpdateWordTags")
	if !slices.Contains(snap.Terms["mypeless"].Aliases, "麦皮勒斯") || !slices.Contains(snap.Terms["mypeless"].Tags, "产品") {
		t.Fatalf("expected updated metadata in callback snapshot, got %+v", snap.Terms["mypeless"])
	}

	// 3. Flag and unflag word.
	checkVocab(t, vocab.FlagWord("Mypeless"))
	snap = waitNotify(t, notified, "FlagWord")
	if !snap.Terms["mypeless"].Flagged {
		t.Fatalf("expected Mypeless flagged in callback snapshot, got %+v", snap.Terms["mypeless"])
	}
	checkVocab(t, vocab.UnflagWord("Mypeless"))
	snap = waitNotify(t, notified, "UnflagWord")
	if snap.Terms["mypeless"].Flagged {
		t.Fatalf("expected Mypeless unflagged in callback snapshot, got %+v", snap.Terms["mypeless"])
	}

	// 4. Reject and restore word.
	checkVocab(t, vocab.RejectWord("Mypeless"))
	snap = waitNotify(t, notified, "RejectWord")
	if !snap.Terms["mypeless"].Blocked {
		t.Fatalf("expected Mypeless blocked in callback snapshot, got %+v", snap.Terms["mypeless"])
	}
	checkVocab(t, vocab.RestoreWord("Mypeless"))
	snap = waitNotify(t, notified, "RestoreWord")
	if snap.Terms["mypeless"].Blocked {
		t.Fatalf("expected Mypeless restored in callback snapshot, got %+v", snap.Terms["mypeless"])
	}

	// 5. Add and remove correction.
	checkVocab(t, vocab.AddCorrection("威伯", "WebRTC"))
	snap = waitNotify(t, notified, "AddCorrection")
	if snap.Corrections["威伯"].To != "WebRTC" {
		t.Fatalf("expected correction in callback snapshot, got %+v", snap.Corrections["威伯"])
	}
	checkVocab(t, vocab.RemoveCorrection("威伯"))
	snap = waitNotify(t, notified, "RemoveCorrection")
	if !snap.Corrections["威伯"].Deleted {
		t.Fatalf("expected correction deleted in callback snapshot, got %+v", snap.Corrections["威伯"])
	}

	// 6. Learn new vocabulary.
	checkVocab(t, vocab.Learn("", "Qwen3-ASR"))
	snap = waitNotify(t, notified, "Learn")
	if _, ok := snap.Terms["qwen3-asr"]; !ok {
		t.Fatalf("expected learned term Qwen3-ASR in callback snapshot, got %+v", snap.Terms)
	}

	// 7. ImportAndMerge (used by LearnIME).
	imeSnap := VocabularySnapshot{
		Version: vocabularyVersion,
		Terms: map[string]term{
			"张伟": {
				Text:      "张伟",
				Count:     5,
				Last:      time.Now().UnixNano(),
				UpdatedAt: time.Now().UnixNano(),
				DeviceID:  "mobile-ime",
			},
		},
		Corrections: map[string]CorrectionEntry{},
	}
	checkVocab(t, vocab.ImportAndMerge(imeSnap))
	snap = waitNotify(t, notified, "ImportAndMerge (LearnIME path)")
	if snap.Terms["张伟"].Count != 5 {
		t.Fatalf("expected imported IME term in callback snapshot, got %+v", snap.Terms["张伟"])
	}

	// 8. SyncFile pulling changes from another peer.
	peer := openTestVocabulary(t, filepath.Join(dir, "peer.json"))
	checkVocab(t, peer.SetWord("DeepSeek", true))
	shared := filepath.Join(dir, "shared.json")
	checkVocab(t, peer.SyncFile(shared))

	checkVocab(t, vocab.SyncFile(shared))
	snap = waitNotify(t, notified, "SyncFile")
	if !snap.Terms["deepseek"].Pinned {
		t.Fatalf("expected synced term DeepSeek in callback snapshot, got %+v", snap.Terms["deepseek"])
	}

	// Second SyncFile with no new changes should not trigger callback.
	checkVocab(t, vocab.SyncFile(shared))
	assertNoNotify(t, notified, "no-op SyncFile")

	// 9. In-memory Merge triggers callback only when state changes.
	mergeSnap := VocabularySnapshot{
		Version: vocabularyVersion,
		Terms: map[string]term{
			"光刻胶": {
				Text:      "光刻胶",
				Count:     3,
				Last:      time.Now().UnixNano(),
				UpdatedAt: time.Now().UnixNano(),
				DeviceID:  "peer-2",
			},
		},
		Corrections: map[string]CorrectionEntry{},
	}
	if !vocab.Merge(mergeSnap) {
		t.Fatal("expected Merge to report changed=true")
	}
	snap = waitNotify(t, notified, "Merge")
	if snap.Terms["光刻胶"].Text != "光刻胶" {
		t.Fatalf("expected merged term in callback snapshot, got %+v", snap.Terms["光刻胶"])
	}
	if vocab.Merge(mergeSnap) {
		t.Fatal("expected repeated Merge to report changed=false")
	}
	assertNoNotify(t, notified, "no-op Merge")
}

func TestVocabularySetOnChangeDisableAndNoOp(t *testing.T) {
	vocab := openTestVocabulary(t, filepath.Join(t.TempDir(), "vocab.json"))

	first := make(chan VocabularySnapshot, 4)
	vocab.SetOnChange(func() {
		first <- vocab.ExportSnapshot()
	})

	// Failed/no-op mutations must not fire callback.
	if err := vocab.SetWord("", true); err == nil {
		t.Fatal("expected error for empty word")
	}
	checkVocab(t, vocab.Learn("", ""))
	assertNoNotify(t, first, "invalid SetWord / empty Learn")

	// Valid mutation fires callback.
	checkVocab(t, vocab.SetWord("Codex", true))
	waitNotify(t, first, "SetWord(Codex)")

	// Replacing callback switches destination cleanly.
	second := make(chan VocabularySnapshot, 4)
	vocab.SetOnChange(func() {
		second <- vocab.ExportSnapshot()
	})
	checkVocab(t, vocab.SetWord("Antigravity", true))
	waitNotify(t, second, "replaced callback")
	assertNoNotify(t, first, "previous callback after replacement")

	// SetOnChange(nil) disables notifications safely.
	vocab.SetOnChange(nil)
	checkVocab(t, vocab.SetWord("SQLite", true))
	checkVocab(t, vocab.Learn("", "WebRTC"))
	assertNoNotify(t, second, "SetOnChange(nil)")
}

func TestVocabularySetOnChangeConcurrent(t *testing.T) {
	vocab := openTestVocabulary(t, filepath.Join(t.TempDir(), "vocab.json"))

	var calls atomic.Int32
	done := make(chan struct{}, 64)
	cb := func() {
		_ = vocab.ExportSnapshot()
		_ = vocab.ListWords()
		calls.Add(1)
		select {
		case done <- struct{}{}:
		default:
		}
	}
	vocab.SetOnChange(cb)

	var wg sync.WaitGroup
	words := []string{"Alpha", "Beta", "Gamma", "Delta", "Epsilon", "Zeta"}
	for _, w := range words {
		wg.Add(1)
		go func(word string) {
			defer wg.Done()
			if err := vocab.SetWord(word, true); err != nil {
				t.Errorf("SetWord(%s): %v", word, err)
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 5 {
			vocab.SetOnChange(cb)
		}
	}()
	wg.Wait()

	deadline := time.After(2 * time.Second)
	for calls.Load() < int32(len(words)) {
		select {
		case <-done:
		case <-deadline:
			t.Fatalf("expected at least %d callbacks, got %d", len(words), calls.Load())
		}
	}
}
