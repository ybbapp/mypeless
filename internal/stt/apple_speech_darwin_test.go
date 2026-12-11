package stt

import (
	"errors"
	"os"
	"testing"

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
	err := NewAppleSpeech().TestConnection(t.Context(), domain.STTConfig{Language: unsupported, RequireOnDevice: true})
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

func TestAppleSpeechRequestSetsOnDeviceAndVocabulary(t *testing.T) {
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
		Config:     domain.STTConfig{RequireOnDevice: true},
		Vocabulary: []domain.DictionaryEntry{{Word: "Mypeless"}, {Word: "语音"}},
	}
	if err := configureSpeechRequest(request, opts); err != nil {
		t.Fatal(err)
	}
	if !objc.Send[bool](request, appleSelector("requiresOnDeviceRecognition")) {
		t.Error("native request does not require on-device recognition")
	}
	array := request.Send(appleSelector("contextualStrings"))
	if count := objc.Send[int](array, appleSelector("count")); count != 2 {
		t.Fatalf("contextual strings count = %d", count)
	}
	for i, term := range opts.Vocabulary {
		value := array.Send(appleSelector("objectAtIndex:"), uintptr(i))
		if got := appleGoString(value); got != term.Word {
			t.Errorf("contextual string %d = %q, want %q", i, got, term.Word)
		}
	}
}
