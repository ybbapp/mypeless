package stt

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestAppleSpeechFrameworkAndInvalidLocaleWithoutAuthorization(t *testing.T) {
	if _, err := loadSpeech(); err != nil {
		t.Fatal(err)
	}
	defer speechPool()()
	const text = "语音 🐦"
	if got := appleGoString(appleString(text)); got != text {
		t.Fatalf("NSString round trip = %q, want %q", got, text)
	}
	const unsupported = "qaa-ZZ"
	engine := NewAppleSpeech()
	if engine.PreferBatch() {
		t.Fatal("PreferBatch must be false now that speechhelper supports streaming")
	}
	err := engine.TestConnection(t.Context(), domain.STTConfig{Language: unsupported, RequireOnDevice: true})
	if !errors.Is(err, errSpeechLocaleUnavailable) && !errors.Is(err, ErrOnDeviceUnavailable) {
		t.Fatalf("unsupported locale returned %v", err)
	}
}

func TestAppleSpeechTemporaryAudio(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	wav, err := EncodeWAV(testAudio())
	if err != nil {
		t.Fatal(err)
	}
	path, err := writeTemporaryWAV(wav)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 || info.Size() != int64(len(wav)) {
		t.Errorf("temporary WAV mode = %v, size = %d", info.Mode(), info.Size())
	}
}

func TestAppleSpeechRequestSetsOnDevice(t *testing.T) {
	classes, err := loadSpeech()
	if err != nil {
		t.Fatal(err)
	}
	defer speechPool()()
	fileURL := objc.ID(objc.GetClass("NSURL")).Send(appleSelector("fileURLWithPath:"), appleString("/tmp/mypeless-unused.wav"))
	request := objc.ID(classes.urlRequest).Send(appleSelector("alloc")).Send(appleSelector("initWithURL:"), fileURL)
	if request == 0 {
		t.Fatal("could not construct native request")
	}
	defer request.Send(appleSelector("release"))
	opts := domain.TranscribeOptions{
		Config:            domain.STTConfig{RequireOnDevice: true},
		ContextualStrings: []string{"WDGT"},
	}
	if err := configureSpeechRequest(request, opts, false); err != nil {
		t.Fatal(err)
	}
	if !objc.Send[bool](request, appleSelector("requiresOnDeviceRecognition")) {
		t.Error("native request does not require on-device recognition")
	}
	words := request.Send(appleSelector("contextualStrings"))
	if appleGoString(words.Send(appleSelector("firstObject"))) != "WDGT" || objc.Send[int](request, appleSelector("taskHint")) != 1 {
		t.Error("missing batch context or dictation hint")
	}
	checkPunctuation(t, request)
}

func checkPunctuation(t *testing.T, request objc.ID) {
	t.Helper()
	if appleResponds(request, "addsPunctuation") && !objc.Send[bool](request, appleSelector("addsPunctuation")) {
		t.Error("request does not add punctuation")
	}
}

func TestAppleSpeechStreamingRequest(t *testing.T) {
	if _, err := loadSpeech(); err != nil {
		t.Fatal(err)
	}
	defer speechPool()()
	request := objc.ID(objc.GetClass("SFSpeechAudioBufferRecognitionRequest")).Send(appleSelector("new"))
	if request == 0 {
		t.Fatal("could not create request")
	}
	defer request.Send(appleSelector("release"))
	if err := configureSpeechRequest(request, domain.TranscribeOptions{}, true); err != nil {
		t.Fatal(err)
	}
	checkPunctuation(t, request)
	if !objc.Send[bool](request, appleSelector("shouldReportPartialResults")) || objc.Send[int](request, appleSelector("taskHint")) != 1 {
		t.Fatal("streaming request must report partial results in dictation mode")
	}
	stream := &appleSpeechStream{task: speechTask{request: request}, done: make(chan struct{})}
	chunk := domain.AudioChunk{Format: domain.AudioFormat{SampleRate: 16000, Channels: 1}, Samples: []float32{.125, -.25}}
	if err := stream.PushAudio(chunk); err != nil {
		t.Fatal(err)
	}
	stream.endAudio()
	if err := stream.PushAudio(chunk); err == nil {
		t.Error("audio accepted after endAudio")
	}
}

func TestAppleSpeechPCMBufferCopiesInterleavedSamples(t *testing.T) {
	for _, format := range []domain.AudioFormat{
		{SampleRate: 16000, Channels: 1}, {SampleRate: 48000, Channels: 2}, {SampleRate: 44100, Channels: 4},
	} {
		defer speechPool()()
		want := []float32{.125, -.25, .375, -.5, .625, -.75, .875, -1}[:2*format.Channels]
		samples := slices.Clone(want)
		buffer, err := speechPCMBuffer(domain.AudioChunk{Format: format, Samples: samples})
		if err != nil || buffer == 0 {
			t.Fatalf("PCM buffer for %+v: %v", format, err)
		}
		defer buffer.Send(appleSelector("release"))
		clear(samples)
		nativeFormat := buffer.Send(appleSelector("format"))
		if rate := objc.Send[float64](nativeFormat, appleSelector("sampleRate")); rate != float64(format.SampleRate) {
			t.Errorf("sample rate = %v, want %d", rate, format.SampleRate)
		}
		if channels := objc.Send[uint32](nativeFormat, appleSelector("channelCount")); channels != uint32(format.Channels) {
			t.Errorf("channels = %v, want %d", channels, format.Channels)
		}
		if frames := objc.Send[uint32](buffer, appleSelector("frameLength")); frames != 2 {
			t.Errorf("frame length = %d, want 2", frames)
		}
		data := objc.Send[**float32](buffer, appleSelector("floatChannelData"))
		if got := unsafe.Slice(*data, len(want)); !slices.Equal(got, want) {
			t.Errorf("PCM samples = %v, want %v", got, want)
		}
	}
	for _, format := range []domain.AudioFormat{{}, {Channels: 1}, {SampleRate: 16000, Channels: 2}} {
		if _, err := speechPCMBuffer(domain.AudioChunk{Format: format, Samples: []float32{.125}}); !errors.Is(err, domain.ErrInvalidConfig) {
			t.Errorf("malformed PCM format %+v: %v", format, err)
		}
	}
}

func TestAppleSpeechStreamFinish(t *testing.T) {
	for _, test := range []struct {
		name     string
		finish   func(*appleSpeechStream)
		wantText string
		wantErr  error
	}{
		{"final", func(stream *appleSpeechStream) {
			stream.record(0, speechObservation{Text: "你好, world!", Language: "zh-CN", Final: true}, nil, false)
		}, "你好, world!", nil},
		{"native cancellation", func(stream *appleSpeechStream) {
			defer speechPool()()
			failure := objc.ID(objc.GetClass("NSError")).Send(appleSelector("errorWithDomain:code:userInfo:"), appleString("kLSRErrorDomain"), 301, objc.ID(0))
			stream.receive(0, failure, "zh-CN", 0)
		}, "你好 world", nil},
		{"failure", func(stream *appleSpeechStream) {
			stream.record(0, speechObservation{Final: true}, errSpeechServiceUnavailable, false)
		}, "", errSpeechServiceUnavailable},
		{"caller cancellation", func(stream *appleSpeechStream) {
			_ = stream.Cancel()
			_ = stream.Cancel()
		}, "", context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream := &appleSpeechStream{done: make(chan struct{}), partials: make(chan domain.PartialTranscript, 1)}
			updates := make(chan domain.PartialTranscript, 1)
			go stream.deliverPartials(func(partial domain.PartialTranscript) { updates <- partial })
			t.Cleanup(func() { _ = stream.Cancel() })
			stream.record(0, speechObservation{Text: "你好 world", Language: "zh-CN"}, nil, false)
			select {
			case got := <-updates:
				if want := (domain.PartialTranscript{Text: "你好 world", Language: "zh-CN"}); got != want {
					t.Fatalf("partial = %+v, want %+v", got, want)
				}
			case <-time.After(time.Second):
				t.Fatal("partial result not delivered")
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			go test.finish(stream)
			got, err := stream.Finish(ctx)
			if got.Text != test.wantText || (got.Text != "" && got.Language != "zh-CN") || !errors.Is(err, test.wantErr) {
				t.Fatalf("Finish = %+v, %v, want text %q and %v", got, err, test.wantText, test.wantErr)
			}
		})
	}
	stream := &appleSpeechStream{done: make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	if _, err := stream.Finish(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Finish deadline returned %v", err)
	}
}

func TestAppleSpeechRollover(t *testing.T) {
	stream := &appleSpeechStream{done: make(chan struct{}), partials: make(chan domain.PartialTranscript, 1)}
	stream.record(0, speechObservation{Text: "hello", Language: "en", Final: true}, nil, false)
	if !stream.rollover || stream.last.Text != "hello" {
		t.Fatal("early final did not preserve speech for rollover")
	}
	stream.task.request = 1
	generation, restart, err := stream.preparePush()
	stream.task.request = 0
	if err != nil || !restart || generation != 1 {
		t.Fatalf("preparePush = %d, %v, %v", generation, restart, err)
	}
	stream.record(0, speechObservation{Final: true}, context.Canceled, true)
	stream.record(generation, speechObservation{Text: "world", Language: "en"}, nil, false)
	stream.record(generation, speechObservation{}, nil, false)
	if got := <-stream.partials; got.Text != "hello world" || got.Language != "en" {
		t.Fatalf("partial = %+v", got)
	}
	defer speechPool()()
	failure := objc.ID(objc.GetClass("NSError")).Send(appleSelector("errorWithDomain:code:userInfo:"), appleString("kAFAssistantErrorDomain"), 1110, objc.ID(0))
	stream.receive(0, failure, "en", generation)
	if !stream.rollover || stream.generation != 2 {
		t.Fatal("1110 did not trigger rollover")
	}
	got, err := stream.Finish(t.Context())
	if err != nil || got.Text != "hello world" || got.Language != "en" {
		t.Fatalf("Finish = %+v, %v", got, err)
	}
}

func TestAppleSpeechEmptyRolloverLimit(t *testing.T) {
	stream := &appleSpeechStream{done: make(chan struct{}), task: speechTask{request: 1}}
	for range maxEmptyRollovers {
		stream.record(stream.generation, speechObservation{Final: true}, domain.ErrNoSpeech, true)
		if _, restart, err := stream.preparePush(); err != nil || !restart {
			t.Fatalf("expected restart: %v", err)
		}
	}
	stream.record(stream.generation, speechObservation{Final: true}, nil, false)
	if _, _, err := stream.preparePush(); err == nil || stream.outcome.err != domain.ErrNoSpeech {
		t.Fatal("empty recognition kept restarting")
	}
}

func TestAppleSpeechStreamTailSettle(t *testing.T) {
	type update struct {
		after time.Duration
		text  string
		final bool
	}
	for _, test := range []struct {
		name     string
		initial  string
		updates  []update
		wantText string
		wantTime time.Duration
	}{
		{name: "existing partial settles", initial: "partial", wantText: "partial", wantTime: 600 * time.Millisecond},
		{
			name: "final wins immediately", initial: "partial", wantText: "final", wantTime: 100 * time.Millisecond,
			updates: []update{{100 * time.Millisecond, "final", true}},
		},
		{
			name: "changes extend settle but duplicates do not", initial: "first", wantText: "third", wantTime: 1500 * time.Millisecond,
			updates: []update{
				{450 * time.Millisecond, "second", false},
				{450 * time.Millisecond, "third", false},
				{450 * time.Millisecond, "third", false},
			},
		},
		{
			name: "no initial partial waits for text", wantText: "late", wantTime: 1400 * time.Millisecond,
			updates: []update{{800 * time.Millisecond, "late", false}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stream := &appleSpeechStream{done: make(chan struct{})}
				feed := func(text string, final bool) {
					stream.record(0, speechObservation{Text: text, Language: "zh-CN", Final: final}, nil, false)
				}
				if test.initial != "" {
					feed(test.initial, false)
					time.Sleep(time.Second)
				}
				start := time.Now()
				go func() {
					for _, update := range test.updates {
						time.Sleep(update.after)
						feed(update.text, update.final)
					}
				}()
				got, err := stream.Finish(t.Context())
				if elapsed := time.Since(start); err != nil || got.Text != test.wantText || got.Language != "zh-CN" || elapsed != test.wantTime {
					t.Fatalf("Finish = %+v, %v at %v, want %q at %v", got, err, elapsed, test.wantText, test.wantTime)
				}
			})
		})
	}
}
