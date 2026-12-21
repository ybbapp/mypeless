package domain

import (
	"strings"
	"testing"
)

func TestSplitTypewriterDocumentCompactMode(t *testing.T) {
	// Empty text -> compact, 0 lines.
	empty := SplitTypewriterDocument("", 60, 3)
	if empty.PaperActive || empty.TotalLines != 0 || len(empty.PaperLines) != 0 || len(empty.CarriageLines) != 0 {
		t.Fatalf("empty split = %+v", empty)
	}

	// Exactly 3 lines -> compact mode, PaperActive=false.
	three := SplitTypewriterDocument("第一行内容\n第二行内容\n第三行内容", 60, 3)
	if three.PaperActive {
		t.Fatalf("expected 3 lines to remain compact, got PaperActive=true: %+v", three)
	}
	if three.TotalLines != 3 || len(three.PaperLines) != 0 || len(three.CarriageLines) != 3 {
		t.Fatalf("unexpected 3-line split: %+v", three)
	}
	if three.CarriageText != "第一行内容\n第二行内容\n第三行内容" {
		t.Fatalf("CarriageText = %q", three.CarriageText)
	}
}

func TestSplitTypewriterDocumentLosslessRoundTrip(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		maxCols   int
		wantPaper int
		wantSep   string
	}{
		{
			name:      "english soft wrap preserves space separator",
			raw:       "The quick brown fox jumps over the lazy dog and then runs across the green meadow toward the river.",
			maxCols:   20,
			wantPaper: 3,
			wantSep:   " ",
		},
		{
			name:      "cjk continuous speech preserves empty separator",
			raw:       "今天下午的产品评审会我们先同步一下上个迭代的语音识别延迟表现接下来讨论打字机纸页悬浮窗的交互细节",
			maxCols:   20,
			wantPaper: 2,
			wantSep:   "",
		},
		{
			name:      "explicit multi-paragraph preserves newline separator",
			raw:       "第一点：接口对齐\r\n\r\n第二点：灰度发布\n第三点：观察延迟\n第四点：全量上线",
			maxCols:   40,
			wantPaper: 1,
			wantSep:   "\n\n",
		},
		{
			name:      "mixed cjk and english keeps english tokens intact",
			raw:       "我们在 Mypeless 中集成了 Codex 实时字幕校准与 sglang-omni 流式识别，现在继续测试长段打字机纸页模式下的无缝走纸效果。",
			maxCols:   24,
			wantPaper: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := SplitTypewriterDocument(tc.raw, tc.maxCols, 3)
			if !view.PaperActive {
				t.Fatalf("expected PaperActive=true, got %+v", view)
			}
			if len(view.PaperLines) != tc.wantPaper {
				t.Fatalf("PaperLines=%d, want %d (lines=%+v)", len(view.PaperLines), tc.wantPaper, view.PaperLines)
			}
			if len(view.CarriageLines) != 3 {
				t.Fatalf("CarriageLines=%d, want 3", len(view.CarriageLines))
			}
			if tc.wantSep != "" && view.JoinSeparator != tc.wantSep {
				t.Fatalf("JoinSeparator=%q, want %q", view.JoinSeparator, tc.wantSep)
			}
			// Lossless reconstruction invariant: PaperText + JoinSeparator + CarriageText == FullText.
			reconstructed := view.PaperText + view.JoinSeparator + view.CarriageText
			if reconstructed != view.FullText {
				t.Fatalf("round-trip mismatch:\n got: %q\nwant: %q", reconstructed, view.FullText)
			}
			// Boundary seamlessness: last paper line and first carriage line never duplicate.
			lastPaper := view.PaperLines[len(view.PaperLines)-1].Text
			firstCarriage := view.CarriageLines[0].Text
			if lastPaper == firstCarriage {
				t.Fatalf("duplicate boundary line %q", lastPaper)
			}
		})
	}
}

func TestSplitTypewriterDocumentSeamlessLineFeed(t *testing.T) {
	// Simulate speaking line 3 -> line 4 -> line 5 and verify line 0 feeds cleanly
	// out of the bottom 3-line carriage into the end of the paper sheet without duplication.
	doc3 := "line one text\nline two text\nline three text"
	v3 := SplitTypewriterDocument(doc3, 40, 3)
	if v3.PaperActive {
		t.Fatalf("3 lines should stay compact")
	}

	doc4 := doc3 + "\nline four text"
	v4 := SplitTypewriterDocument(doc4, 40, 3)
	if !v4.PaperActive || len(v4.PaperLines) != 1 || v4.PaperLines[0].Text != "line one text" {
		t.Fatalf("4-line paper = %+v", v4.PaperLines)
	}
	if v4.CarriageLines[0].Text != "line two text" || v4.CarriageLines[2].Text != "line four text" {
		t.Fatalf("4-line carriage = %+v", v4.CarriageLines)
	}

	doc5 := doc4 + "\nline five text"
	v5 := SplitTypewriterDocument(doc5, 40, 3)
	if len(v5.PaperLines) != 2 || v5.PaperLines[0].Text != "line one text" || v5.PaperLines[1].Text != "line two text" {
		t.Fatalf("5-line paper = %+v", v5.PaperLines)
	}
	if v5.CarriageLines[0].Text != "line three text" || v5.CarriageLines[2].Text != "line five text" {
		t.Fatalf("5-line carriage = %+v", v5.CarriageLines)
	}
}

func TestExtractLiveTailAndMergePaperEdit(t *testing.T) {
	// 1. User starts editing CJK paper while new speech appends to tail.
	initial := "今天下午三点开评审会，\n重点同步一下实时字幕进展，\n然后讨论打字机纸页设计，\n目前正在继续补充细节。"
	v := SplitTypewriterDocument(initial, 40, 3)
	if !v.PaperActive {
		t.Fatalf("expected paper active")
	}

	// While user edits "三点" -> "四点", STT appends a 5th line to latestFullText.
	latest := initial + "\n最后确认灰度上线时间。"
	tail, sep := ExtractLiveTailForPaperEdit(latest, v.PaperText, "", v.CarriageText, v.JoinSeparator, 40, 3)
	editedPaper := strings.Replace(v.PaperText, "三点", "四点", 1)
	merged := MergeLivePaperEdit(editedPaper, tail, sep)
	want := "今天下午四点开评审会，\n重点同步一下实时字幕进展，\n然后讨论打字机纸页设计，\n目前正在继续补充细节。\n最后确认灰度上线时间。"
	if merged != want {
		t.Fatalf("merged CJK edit mismatch:\n got: %q\nwant: %q", merged, want)
	}

	// 2. Subsequent debounce after backend has already applied the first edit.
	latestAfterBackend := merged + "预计明天上午发布。"
	tail2, sep2 := ExtractLiveTailForPaperEdit(latestAfterBackend, v.PaperText, editedPaper, v.CarriageText, v.JoinSeparator, 40, 3)
	editedPaper2 := strings.Replace(editedPaper, "四点", "四点半", 1)
	merged2 := MergeLivePaperEdit(editedPaper2, tail2, sep2)
	want2 := "今天下午四点半开评审会，\n重点同步一下实时字幕进展，\n然后讨论打字机纸页设计，\n目前正在继续补充细节。\n最后确认灰度上线时间。预计明天上午发布。"
	if merged2 != want2 {
		t.Fatalf("merged debounced edit mismatch:\n got: %q\nwant: %q", merged2, want2)
	}

	// 3. Anchor fallback when background calibration tweaked a word in the prefix.
	recalibrated := "今天下午3点开评审会，\n重点同步一下实时字幕进展，\n然后讨论打字机纸页设计，\n目前正在继续补充细节，已新增更多说明。"
	tail3, sep3 := ExtractLiveTailForPaperEdit(recalibrated, v.PaperText, "", v.CarriageText, v.JoinSeparator, 40, 3)
	merged3 := MergeLivePaperEdit(editedPaper, tail3, sep3)
	want3 := "今天下午四点开评审会，\n重点同步一下实时字幕进展，\n然后讨论打字机纸页设计，\n目前正在继续补充细节，已新增更多说明。"
	if merged3 != want3 {
		t.Fatalf("anchor-aligned merge mismatch:\n got: %q\nwant: %q", merged3, want3)
	}

	// 4. Deleting all text in the paper sheet leaves clean live tail without dangling newline/space.
	if got := MergeLivePaperEdit("", tail, sep); got != strings.TrimLeft(tail, " \t\n") {
		t.Fatalf("empty paper merge = %q, want %q", got, strings.TrimLeft(tail, " \t\n"))
	}

	// 5. ASCII word boundary protection when separator was empty.
	if got := MergeLivePaperEdit("hello", "world", ""); got != "hello world" {
		t.Fatalf("ASCII boundary merge = %q, want %q", got, "hello world")
	}

	// 6. CJK adjacency without unwanted space.
	if got := MergeLivePaperEdit("你好世界", "继续说话", ""); got != "你好世界继续说话" {
		t.Fatalf("CJK adjacency merge = %q, want %q", got, "你好世界继续说话")
	}
}
