package overlay

import (
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

func TestRevealRunes(t *testing.T) {
	for _, tc := range []struct {
		shown, total int
		dt           time.Duration
		live         bool
		want         int
	}{
		{0, 0, time.Second, true, 0},
		{0, 5, 33 * time.Millisecond, true, 1},
		{0, 10, time.Second, true, 10},
		{0, 100, time.Second, true, 100},
		{0, 4000, time.Second, true, int(revealMaxRate)},
		{100, 4000, 100 * time.Millisecond, true, 116},
		{50, 20, 33 * time.Millisecond, true, 20},
		// Ended (live=false): catches up quickly with no upper cap.
		{0, 50, 100 * time.Millisecond, false, 16},
		{0, 4000, 100 * time.Millisecond, false, 800},
		{10, 40, time.Second, false, 40},
	} {
		if got := RevealRunes(tc.shown, tc.total, tc.dt, tc.live); got != tc.want {
			t.Errorf("RevealRunes(%d, %d, %v, live=%v) = %d, want %d", tc.shown, tc.total, tc.dt, tc.live, got, tc.want)
		}
	}
}

func TestRevealerUTF8PrefixRevisionAndFlush(t *testing.T) {
	r := NewRevealer()

	// Burst of multi-byte Chinese + emoji text starts advancing smoothly without breaking runes.
	text := "你好世界🎉这是一段比较长的实时语音转写流式文本内容用于验证吐字器的平滑节奏"
	r.Set(text, true)
	if !r.Pending() {
		t.Fatal("expected pending runes after large burst")
	}
	for range 5 {
		vis := r.Advance(RevealFrame)
		if !utf8.ValidString(vis) {
			t.Fatalf("invalid UTF-8 after advance: %q", vis)
		}
	}
	if len([]rune(r.Visible())) >= len([]rune(text)) {
		t.Fatalf("expected partial reveal mid-stream, got %q", r.Visible())
	}

	// Prefix unchanged append preserves already revealed text.
	prevShown := len([]rune(r.Visible()))
	appended := text + "以及后续追加的内容"
	r.Set(appended, true)
	if len([]rune(r.Visible())) != prevShown {
		t.Fatalf("append reset visible prefix: got %d, want %d", len([]rune(r.Visible())), prevShown)
	}

	// Model revises earlier prefix: safely aligns to longest common rune prefix.
	revised := "你好朋友✨重写后的文本"
	r.Set(revised, true)
	if got := r.Visible(); got != "你好" {
		t.Fatalf("revision alignment got %q, want %q", got, "你好")
	}
	if !utf8.ValidString(r.Visible()) {
		t.Fatalf("invalid UTF-8 after revision: %q", r.Visible())
	}

	// Ended (live=false) finishes within <= 1s.
	r.Set(revised, false)
	for elapsed := time.Duration(0); elapsed <= time.Second && r.Pending(); elapsed += RevealFrame {
		r.Advance(RevealFrame)
	}
	if r.Pending() || r.Visible() != revised {
		t.Fatalf("expected full text within 1s after live=false, got %q (pending=%v)", r.Visible(), r.Pending())
	}

	// Short incremental append when caught up displays immediately (no lag).
	r.Set(revised+"。", true)
	if r.Pending() || r.Visible() != revised+"。" {
		t.Fatalf("expected instant short append, got %q (pending=%v)", r.Visible(), r.Pending())
	}

	// Explicit Flush completes immediately.
	r.Set(revised+"。"+text, true)
	if !r.Pending() {
		t.Fatal("expected pending after second burst")
	}
	if got := r.Flush(); got != revised+"。"+text || r.Pending() {
		t.Fatalf("Flush failed: got %q (pending=%v)", got, r.Pending())
	}
}

func TestBindRevealedTextWithTesterAdvance(t *testing.T) {
	var textSig *ui.Signal[string]
	var liveSig *ui.Signal[bool]

	tester := ui.NewTester(func() {
		c := ui.Current()
		textSig = ui.NewSignal("短句")
		liveSig = ui.NewSignal(true)
		revealed := bindRevealedText(c, textSig.Get, liveSig.Get)
		ui.Text(revealed)
	}, 400, 100)

	// Initial text renders immediately without artificial lag and schedules zero timers.
	if !tester.HasExactText("短句") {
		t.Fatalf("expected immediate initial text, got %q", tester.Texts())
	}
	if n := tester.Timers(); n != 0 {
		t.Fatalf("expected 0 idle timers when caught up, got %d", n)
	}

	// Sudden burst of Chinese text paces across RevealFrame (~33 ms) ticks.
	burst := "短句后面突然涌入了一大段中文流式转写结果用于测试稳速吐字效果是否顺滑不跳动"
	textSig.Set(burst)
	tester.Frame()

	// Immediately after update, only the preserved prefix should be visible.
	if tester.HasExactText(burst) {
		t.Fatalf("expected burst to be paced instead of jumping immediately to full text")
	}
	if !tester.HasExactText("短句") {
		t.Fatalf("expected preserved prefix before first tick, got %q", tester.Texts())
	}
	if n := tester.Timers(); n != 1 {
		t.Fatalf("expected 1 active reveal timer during burst, got %d", n)
	}

	// Advance a couple frames: partial valid UTF-8 reveal progresses forward.
	tester.Advance(RevealFrame * 2)
	tester.Frame()
	texts := tester.Texts()
	if len(texts) == 0 || !utf8.ValidString(texts[0]) {
		t.Fatalf("invalid rendered UTF-8 after advance: %q", texts)
	}
	if got := len([]rune(texts[0])); got <= 2 || got >= len([]rune(burst)) {
		t.Fatalf("expected intermediate rune count between 2 and %d, got %d (%q)", len([]rune(burst)), got, texts[0])
	}

	// End stream: catches up completely within <= 1s and stops all timers.
	liveSig.Set(false)
	tester.Frame()
	tester.Advance(time.Second)
	tester.Frame()
	if !tester.HasExactText(burst) {
		t.Fatalf("expected full text within 1s after live=false, got %q", tester.Texts())
	}
	if n := tester.Timers(); n != 0 {
		t.Fatalf("expected 0 idle timers after completion, got %d", n)
	}
}
