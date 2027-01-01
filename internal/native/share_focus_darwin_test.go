package native

import (
	"testing"
	"time"
)

func TestShareFocusSafePaste(t *testing.T) {
	for _, text := range []string{"a\nb", "a\rb", "a\tb"} {
		b, d := testBridge()
		d.app.ProcessID = 0
		b.pasteDelay = time.Hour
		if !shareNeedsPaste(text) || shareNeedsPaste("hello") {
			t.Fatal("wrong injection route")
		}
		if err := b.pasteShareTextLocked(d, text, func() bool { return true }); err != nil {
			t.Fatal(err)
		}
		b.restore.timer.Stop()
		if d.pastes != 1 || d.writes != 1 || len(d.typed) != 0 || d.clip != text || b.restore.change != d.board.change {
			t.Fatal("expected one paste with guarded restore")
		}
	}
	b, d := testBridge()
	if b.pasteShareTextLocked(d, "a\nb", func() bool { d.board.change++; return true }) == nil || d.pastes != 0 || d.restoreCalls != 0 {
		t.Fatal("overwrote a newer clipboard")
	}
}
