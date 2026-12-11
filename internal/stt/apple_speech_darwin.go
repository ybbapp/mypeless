package stt

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	nsUTF8Encoding   = 4
	speechAuthorized = 3
)

type speechClasses struct {
	recognizer objc.Class
	urlRequest objc.Class
}

var loadSpeech = sync.OnceValues(func() (speechClasses, error) {
	const path = "/System/Library/Frameworks/Speech.framework/Speech"
	// Objective-C classes remain in use for the lifetime of the process.
	if _, err := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_LOCAL); err != nil {
		return speechClasses{}, errSpeechFrameworkUnavailable
	}
	classes := speechClasses{
		recognizer: objc.GetClass("SFSpeechRecognizer"),
		urlRequest: objc.GetClass("SFSpeechURLRecognitionRequest"),
	}
	if classes.recognizer == 0 || classes.urlRequest == 0 {
		return speechClasses{}, errSpeechFrameworkUnavailable
	}
	return classes, nil
})

func appleSelector(name string) objc.SEL { return objc.RegisterName(name) }

func speechPool() func() {
	// An autorelease pool must be drained on the same OS thread that created it.
	runtime.LockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(appleSelector("new"))
	return func() {
		pool.Send(appleSelector("drain"))
		runtime.UnlockOSThread()
	}
}

func appleString(s string) objc.ID {
	value := objc.ID(objc.GetClass("NSString")).Send(appleSelector("alloc")).
		Send(appleSelector("initWithBytes:length:encoding:"), unsafe.StringData(s), uintptr(len(s)), uintptr(nsUTF8Encoding))
	runtime.KeepAlive(s)
	return value.Send(appleSelector("autorelease"))
}

func appleGoString(value objc.ID) string {
	data := objc.Send[*byte](value, appleSelector("UTF8String"))
	if data == nil {
		return ""
	}
	length := objc.Send[int](value, appleSelector("lengthOfBytesUsingEncoding:"), uintptr(nsUTF8Encoding))
	return string(unsafe.Slice(data, length))
}

func appleResponds(object objc.ID, selector string) bool {
	return objc.Send[bool](object, appleSelector("respondsToSelector:"), appleSelector(selector))
}

// Callers own the returned recognizer and release it within their pool.
func (classes speechClasses) recognizerFor(config domain.STTConfig) (objc.ID, error) {
	recognizer := objc.ID(classes.recognizer).Send(appleSelector("alloc"))
	if language := appleLocale(config.Language); language != "" {
		locale := objc.ID(objc.GetClass("NSLocale")).Send(appleSelector("localeWithLocaleIdentifier:"), appleString(language))
		recognizer = recognizer.Send(appleSelector("initWithLocale:"), locale)
	} else {
		recognizer = recognizer.Send(appleSelector("init"))
	}
	if recognizer == 0 {
		return 0, errSpeechLocaleUnavailable
	}
	supportsOnDevice := appleResponds(recognizer, "supportsOnDeviceRecognition") &&
		objc.Send[bool](recognizer, appleSelector("supportsOnDeviceRecognition"))
	available := objc.Send[bool](recognizer, appleSelector("isAvailable"))
	if err := checkSpeechConfiguration(config.RequireOnDevice, supportsOnDevice, available); err != nil {
		recognizer.Send(appleSelector("release"))
		return 0, err
	}
	return recognizer, nil
}

func (*AppleSpeech) TestConnection(ctx context.Context, config domain.STTConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	classes, err := loadSpeech()
	if err != nil {
		return err
	}
	defer speechPool()()
	recognizer, err := classes.recognizerFor(config)
	if err != nil {
		return err
	}
	recognizer.Send(appleSelector("release"))
	return ctx.Err()
}

func (*AppleSpeech) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transcription{}, err
	}
	wav, err := EncodeWAV(audio)
	if err != nil {
		return domain.Transcription{}, err
	}
	classes, err := loadSpeech()
	if err != nil {
		return domain.Transcription{}, err
	}
	// The native permission flow requests authorization before transcription.
	if objc.Send[int](objc.ID(classes.recognizer), appleSelector("authorizationStatus")) != speechAuthorized {
		return domain.Transcription{}, domain.ErrPermissionRequired
	}
	path, err := writeTemporaryWAV(wav)
	if err != nil {
		return domain.Transcription{}, err
	}
	defer os.Remove(path)

	results := make(chan speechResult, 1)
	task, err := classes.startTask(ctx, path, opts, results)
	if err != nil {
		return domain.Transcription{}, err
	}
	defer task.release()
	select {
	case <-ctx.Done():
		task.cancel()
		return domain.Transcription{}, ctx.Err()
	case result := <-results:
		if err := ctx.Err(); err != nil {
			return domain.Transcription{}, err
		}
		return result.transcription, result.err
	}
}

type speechResult struct {
	transcription domain.Transcription
	err           error
}

type speechTask struct {
	recognizer objc.ID
	request    objc.ID
	task       objc.ID
	handler    objc.Block
}

func (task speechTask) cancel() {
	defer speechPool()()
	task.task.Send(appleSelector("cancel"))
}

func (task speechTask) release() {
	defer speechPool()()
	task.task.Send(appleSelector("release"))
	task.request.Send(appleSelector("release"))
	task.recognizer.Send(appleSelector("release"))
	if task.handler != 0 {
		task.handler.Release()
	}
}

// startTask retains the native objects while the caller waits outside the pool.
func (classes speechClasses) startTask(ctx context.Context, path string, opts domain.TranscribeOptions, results chan<- speechResult) (speechTask, error) {
	defer speechPool()()
	recognizer, err := classes.recognizerFor(opts.Config)
	if err != nil {
		return speechTask{}, err
	}
	defer recognizer.Send(appleSelector("release"))
	fileURL := objc.ID(objc.GetClass("NSURL")).Send(appleSelector("fileURLWithPath:"), appleString(path))
	request := objc.ID(classes.urlRequest).Send(appleSelector("alloc")).Send(appleSelector("initWithURL:"), fileURL)
	if request == 0 {
		return speechTask{}, fmt.Errorf("Apple Speech: could not create recognition request")
	}
	defer request.Send(appleSelector("release"))
	if err := configureSpeechRequest(request, opts); err != nil {
		return speechTask{}, err
	}

	locale := recognizer.Send(appleSelector("locale"))
	language := strings.ReplaceAll(appleGoString(locale.Send(appleSelector("localeIdentifier"))), "_", "-")
	handler := objc.NewBlock(func(_ objc.Block, result, failure objc.ID) {
		var outcome speechResult
		switch {
		case result != 0 && objc.Send[bool](result, appleSelector("isFinal")):
			best := result.Send(appleSelector("bestTranscription"))
			outcome.transcription, outcome.err = transcription(appleGoString(best.Send(appleSelector("formattedString"))), language)
		case failure != 0:
			desc := strings.TrimSpace(appleGoString(failure.Send(appleSelector("localizedDescription"))))
			if desc != "" {
				outcome.err = fmt.Errorf("Apple Speech: %s", desc)
			} else {
				outcome.err = fmt.Errorf("Apple Speech: recognition failed")
			}
		default:
			return
		}
		select {
		case results <- outcome:
		default:
		}
	})

	if err := ctx.Err(); err != nil {
		handler.Release()
		return speechTask{}, err
	}
	task := recognizer.Send(appleSelector("recognitionTaskWithRequest:resultHandler:"), request, handler)
	if task == 0 {
		handler.Release()
		return speechTask{}, fmt.Errorf("Apple Speech: could not start recognition")
	}
	return speechTask{
		recognizer: recognizer.Send(appleSelector("retain")),
		request:    request.Send(appleSelector("retain")),
		task:       task.Send(appleSelector("retain")),
		handler:    handler,
	}, nil
}

func configureSpeechRequest(request objc.ID, opts domain.TranscribeOptions) error {
	request.Send(appleSelector("setShouldReportPartialResults:"), false)
	if opts.Config.RequireOnDevice {
		if !appleResponds(request, "setRequiresOnDeviceRecognition:") {
			return ErrOnDeviceUnavailable
		}
		request.Send(appleSelector("setRequiresOnDeviceRecognition:"), true)
	}
	if terms := vocabulary(opts.Vocabulary); len(terms) > 0 && appleResponds(request, "setContextualStrings:") {
		array := objc.ID(objc.GetClass("NSMutableArray")).Send(appleSelector("arrayWithCapacity:"), uintptr(len(terms)))
		for _, term := range terms {
			array.Send(appleSelector("addObject:"), appleString(term))
		}
		request.Send(appleSelector("setContextualStrings:"), array)
	}

	return nil
}

func writeTemporaryWAV(wav []byte) (string, error) {
	file, err := os.CreateTemp("", "mypeless-speech-*.wav")
	if err != nil {
		return "", fmt.Errorf("Apple Speech: could not create temporary audio file")
	}
	path := file.Name()
	_, writeErr := file.Write(wav)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("Apple Speech: could not write temporary audio file")
	}
	return path, nil
}
