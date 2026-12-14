package stt

import (
	"testing"
	"time"
)

func TestSpeechStitcherRevisionsAndEmptyResults(t *testing.T) {
	var stitch speechStitcher
	now := time.Now()
	for _, step := range []struct{ input, want string }{
		{"", ""}, {"我觉", "我觉"}, {"我觉得", "我觉得"},
		{"我觉得这个不错", "我觉得这个不错"}, {"  \n", "我觉得这个不错"},
		{"", "我觉得这个不错"}, {"在吗", "我觉得这个不错在吗"},
		{"在嘛", "我觉得这个不错在嘛"}, {"在嘛？", "我觉得这个不错在嘛？"},
	} {
		stitch.Observe(speechObservation{Text: step.input}, now)
		if got := stitch.Combined(); got != step.want {
			t.Fatalf("after %q got %q, want %q", step.input, got, step.want)
		}
	}
	stitch.CommitCurrent()
	stitch.CommitCurrent()
	if len(stitch.committed) != 2 || stitch.current != "" || stitch.Combined() != "我觉得这个不错在嘛？" {
		t.Fatalf("repeated commit changed result: %+v", stitch)
	}
}

func TestSpeechStitcherBoundaries(t *testing.T) {
	segment := func(text string, start, end float64) speechObservation {
		return speechObservation{Text: text, FirstTimestamp: start, LastEndTimestamp: end, HasSegments: true}
	}
	for _, test := range []struct {
		name           string
		previous, next speechObservation
		pause          time.Duration
		want           string
	}{
		{"near end", segment("hi", 1, 1.5), segment("there", 1.36, 2), 0, "hi there"},
		{"shifted", segment("第一句", 1, 4), segment("第二句", 1.9, 5), 0, "第一句第二句"},
		{"growth", segment("今天", 1, 4), segment("今天下雨", 2, 4), 0, "今天下雨"},
		{"short segment", segment("我", 1, 1.1), segment("我们", 1, 2), 0, "我们"},
		{"stable timestamps", segment("测试结果", 1, 3), segment("更正", 1, 3), 2 * time.Second, "更正"},
		{"backward clock", segment("前三行内容很长", 1.5, 4), segment("第四行新内容", 0.2, 1.0), 0, "前三行内容很长第四行新内容"},
		{"reset clock", segment("测试结果", 1, 3), segment("然后", 0, 1), 0, "测试结果然后"},
		{"invalid clock", segment("测试结果", 1, 3), segment("然后", 1, 0), 0, "测试结果然后"},
		{"shrink", speechObservation{Text: "四个汉字"}, speechObservation{Text: "四季"}, 0, "四个汉字四季"},
		{"shared prefix", speechObservation{Text: "四个汉字"}, speechObservation{Text: "四个"}, 2 * time.Second, "四个"},
		{"pause", speechObservation{Text: "hello"}, speechObservation{Text: "world"}, 1200 * time.Millisecond, "hello world"},
		{"brief pause", speechObservation{Text: "hello"}, speechObservation{Text: "world"}, 1199 * time.Millisecond, "world"},
		{"one shared rune", speechObservation{Text: "我们出发"}, speechObservation{Text: "我想出发"}, 2 * time.Second, "我想出发"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stitch speechStitcher
			now := time.Now()
			stitch.Observe(test.previous, now)
			stitch.Observe(test.next, now.Add(test.pause))
			if got := stitch.Combined(); got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestJoinSpeechSegments(t *testing.T) {
	parts := []string{"  Café ", "", "42", " times", "中文", "OK", "。", "next,", "word", "かな", "한국"}
	if got := joinSpeechSegments(parts); got != "Café 42 times中文OK。next,wordかな한국" {
		t.Fatal(got)
	}
}
