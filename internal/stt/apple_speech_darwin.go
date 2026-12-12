package stt

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	nsUTF8Encoding   = 4
	speechAuthorized = 3
	speechFinishWait = 15 * time.Second
	speechTailSettle = 600 * time.Millisecond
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
	if language := appleRecognitionLocale(config); language != "" {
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

func (*AppleSpeech) StartStream(ctx context.Context, opts domain.TranscribeOptions, onPartial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	classes, err := loadSpeech()
	if err != nil {
		return nil, err
	}
	if objc.Send[int](objc.ID(classes.recognizer), appleSelector("authorizationStatus")) != speechAuthorized {
		return nil, domain.ErrPermissionRequired
	}
	if _, err := loadSpeechAudio(); err != nil {
		return nil, err
	}
	defer speechPool()()
	recognizer, err := classes.recognizerFor(opts.Config)
	if err != nil {
		return nil, err
	}
	defer recognizer.Send(appleSelector("release"))
	queue := objc.ID(objc.GetClass("NSOperationQueue")).Send(appleSelector("new"))
	defer queue.Send(appleSelector("release"))
	queue.Send(appleSelector("setMaxConcurrentOperationCount:"), 1)
	recognizer.Send(appleSelector("setQueue:"), queue)
	request := objc.ID(objc.GetClass("SFSpeechAudioBufferRecognitionRequest")).Send(appleSelector("new"))
	if request == 0 {
		return nil, fmt.Errorf("Apple Speech: could not create streaming request")
	}
	defer request.Send(appleSelector("release"))
	if err := configureSpeechRequest(request, opts, true); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stream := &appleSpeechStream{done: make(chan struct{})}
	if onPartial != nil {
		stream.partials = make(chan domain.PartialTranscript, 1)
	}
	language := speechLanguage(recognizer)
	handler := objc.NewBlock(func(_ objc.Block, result, failure objc.ID) {
		stream.receive(result, failure, language)
	})
	stream.task, err = startSpeechTask(recognizer, request, handler)
	if err != nil {
		return nil, err
	}
	stream.nativeMu.Lock()
	stream.stopContext = context.AfterFunc(ctx, func() { stream.abort(ctx.Err()) })
	stream.nativeMu.Unlock()
	if err := ctx.Err(); err != nil {
		stream.abort(err)
		return nil, err
	}
	if onPartial != nil {
		go stream.deliverPartials(onPartial)
	}
	return stream, nil
}

type appleSpeechStream struct {
	nativeMu    sync.Mutex
	task        speechTask
	ending      bool
	stopContext func() bool

	resultMu    sync.Mutex
	last        domain.Transcription
	lastChanged time.Time
	tailUpdates chan struct{}
	outcome     speechResult
	done        chan struct{}
	partials    chan domain.PartialTranscript
}

func (stream *appleSpeechStream) PushAudio(chunk domain.AudioChunk) error {
	stream.nativeMu.Lock()
	defer stream.nativeMu.Unlock()
	if stream.ending || stream.task.request == 0 {
		return fmt.Errorf("Apple Speech: stream no longer accepts audio")
	}
	select {
	case <-stream.done:
		return fmt.Errorf("Apple Speech: stream no longer accepts audio")
	default:
	}
	defer speechPool()()
	buffer, err := speechPCMBuffer(chunk)
	if err != nil || buffer == 0 {
		return err
	}
	defer buffer.Send(appleSelector("release"))
	stream.task.request.Send(appleSelector("appendAudioPCMBuffer:"), buffer)
	return nil
}

func (stream *appleSpeechStream) Finish(ctx context.Context) (domain.Transcription, error) {
	ctx, cancel := context.WithTimeout(ctx, speechFinishWait)
	defer cancel()
	if err := ctx.Err(); err != nil {
		stream.abort(err)
		return domain.Transcription{}, err
	}
	stream.endAudio()
	endedAt := time.Now()
	stream.resultMu.Lock()
	if stream.tailUpdates == nil {
		stream.tailUpdates = make(chan struct{}, 1)
	}
	updates := stream.tailUpdates
	stream.resultMu.Unlock()
	timer := time.NewTimer(speechTailSettle)
	timer.Stop()
	defer timer.Stop()
	for {
		wait, settled := stream.tailWait(endedAt)
		if settled {
			stream.closeNative(context.Canceled)
			return stream.outcome.transcription, stream.outcome.err
		}
		var deadline <-chan time.Time
		if wait > 0 {
			timer.Reset(wait)
			deadline = timer.C
		}
		select {
		case <-ctx.Done():
			stream.abort(ctx.Err())
			return domain.Transcription{}, ctx.Err()
		case <-stream.done:
			stream.closeNative(nil)
			return stream.outcome.transcription, stream.outcome.err
		case <-updates:
		case <-deadline:
		}
	}
}

func (stream *appleSpeechStream) tailWait(endedAt time.Time) (time.Duration, bool) {
	stream.resultMu.Lock()
	defer stream.resultMu.Unlock()
	select {
	case <-stream.done:
		return 0, false
	default:
	}
	if stream.last.Text == "" {
		return 0, false
	}
	stableSince := endedAt
	if stream.lastChanged.After(stableSince) {
		stableSince = stream.lastChanged
	}
	if wait := time.Until(stableSince.Add(speechTailSettle)); wait > 0 {
		return wait, false
	}
	stream.outcome = speechResult{transcription: stream.last}
	close(stream.done)
	return 0, true
}

func (stream *appleSpeechStream) endAudio() {
	stream.nativeMu.Lock()
	defer stream.nativeMu.Unlock()
	select {
	case <-stream.done:
		return
	default:
	}
	if !stream.ending {
		stream.ending = true
		if stream.task.request != 0 {
			defer speechPool()()
			stream.task.request.Send(appleSelector("endAudio"))
		}
	}
}

func (stream *appleSpeechStream) Cancel() error {
	stream.abort(context.Canceled)
	return nil
}

func (stream *appleSpeechStream) abort(err error) {
	stream.closeNative(err)
}

func (stream *appleSpeechStream) closeNative(cancelErr error) {
	stream.nativeMu.Lock()
	defer stream.nativeMu.Unlock()
	if cancelErr != nil {
		stream.record(speechResult{err: cancelErr}, true, false)
	}
	if stream.stopContext != nil {
		stream.stopContext()
		stream.stopContext = nil
	}
	if stream.task.task != 0 {
		if cancelErr != nil {
			stream.task.cancel()
		}
		stream.task.release()
		stream.task = speechTask{}
	}
}

func (stream *appleSpeechStream) receive(result, failure objc.ID, language string) {
	if result != 0 {
		best := result.Send(appleSelector("bestTranscription"))
		text, err := transcription(appleGoString(best.Send(appleSelector("formattedString"))), language)
		final := objc.Send[bool](result, appleSelector("isFinal"))
		if !final || err == nil || failure == 0 {
			stream.record(speechResult{transcription: text, err: err}, final, final && err == domain.ErrNoSpeech)
			if final {
				return
			}
		}
	}
	if failure != 0 {
		kind := appleGoString(failure.Send(appleSelector("domain")))
		code := objc.Send[int](failure, appleSelector("code"))
		err, benign := speechStreamFailure(kind, code, appleGoString(failure.Send(appleSelector("localizedDescription"))))
		stream.record(speechResult{err: err}, true, benign)
	}
}

func speechStreamFailure(kind string, code int, description string) (error, bool) {
	switch {
	case kind == "kLSRErrorDomain" && code == 301:
		return context.Canceled, true
	case kind == "kAFAssistantErrorDomain" && code == 1110:
		return domain.ErrNoSpeech, true
	default:
		return speechRecognitionError(description), false
	}
}

func (stream *appleSpeechStream) record(result speechResult, final, fallback bool) {
	stream.resultMu.Lock()
	defer stream.resultMu.Unlock()
	select {
	case <-stream.done:
		return
	default:
	}
	if final {
		if fallback && stream.last.Text != "" {
			result = speechResult{transcription: stream.last}
		}
		stream.outcome = result
		close(stream.done)
		return
	}
	if result.err == nil {
		if result.transcription.Text != stream.last.Text {
			stream.lastChanged = time.Now()
			select {
			case stream.tailUpdates <- struct{}{}:
			default:
			}
		}
		stream.last = result.transcription
		if stream.partials != nil {
			select {
			case <-stream.partials:
			default:
			}
			stream.partials <- domain.PartialTranscript{Text: stream.last.Text, Language: stream.last.Language}
		}
	}
}

func (stream *appleSpeechStream) deliverPartials(onPartial func(domain.PartialTranscript)) {
	for {
		select {
		case <-stream.done:
			return
		case partial := <-stream.partials:
			select {
			case <-stream.done:
				return
			default:
				onPartial(partial)
			}
		}
	}
}

type speechAudioClasses struct {
	format objc.Class
	buffer objc.Class
	layout objc.Class
}

var loadSpeechAudio = sync.OnceValues(func() (speechAudioClasses, error) {
	for _, path := range []string{
		"/System/Library/Frameworks/AVFAudio.framework/AVFAudio",
		"/System/Library/Frameworks/AVFoundation.framework/AVFoundation",
	} {
		if _, err := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_LOCAL); err == nil {
			classes := speechAudioClasses{
				format: objc.GetClass("AVAudioFormat"),
				buffer: objc.GetClass("AVAudioPCMBuffer"),
				layout: objc.GetClass("AVAudioChannelLayout"),
			}
			if classes.format != 0 && classes.buffer != 0 && classes.layout != 0 {
				return classes, nil
			}
		}
	}
	return speechAudioClasses{}, fmt.Errorf("Apple Speech: AVAudioPCMBuffer is unavailable")
})

func speechPCMBuffer(chunk domain.AudioChunk) (objc.ID, error) {
	if len(chunk.Samples) == 0 {
		return 0, nil
	}
	channels := chunk.Format.Channels
	if channels < 1 || channels > math.MaxUint16 || chunk.Format.SampleRate < 1 ||
		len(chunk.Samples)%channels != 0 || uint64(len(chunk.Samples)) > math.MaxUint32/4 {
		return 0, fmt.Errorf("%w: malformed Apple Speech PCM chunk", domain.ErrInvalidConfig)
	}
	classes, err := loadSpeechAudio()
	if err != nil {
		return 0, err
	}
	const float32PCM = 1
	var format objc.ID
	rate := float64(chunk.Format.SampleRate)
	if channels <= 2 {
		format = objc.ID(classes.format).Send(appleSelector("alloc")).Send(
			appleSelector("initWithCommonFormat:sampleRate:channels:interleaved:"), uint(float32PCM), rate, uint32(channels), true)
	} else {
		const discreteInOrder = 147 << 16
		layout := objc.ID(classes.layout).Send(appleSelector("alloc")).Send(
			appleSelector("initWithLayoutTag:"), uint32(discreteInOrder|channels))
		if layout == 0 {
			return 0, fmt.Errorf("Apple Speech: could not create channel layout")
		}
		defer layout.Send(appleSelector("release"))
		format = objc.ID(classes.format).Send(appleSelector("alloc")).Send(
			appleSelector("initWithCommonFormat:sampleRate:interleaved:channelLayout:"), uint(float32PCM), rate, true, layout)
	}
	if format == 0 {
		return 0, fmt.Errorf("Apple Speech: could not create PCM format")
	}
	defer format.Send(appleSelector("release"))
	frames := uint32(len(chunk.Samples) / channels)
	buffer := objc.ID(classes.buffer).Send(appleSelector("alloc")).Send(
		appleSelector("initWithPCMFormat:frameCapacity:"), format, frames)
	if buffer == 0 {
		return 0, fmt.Errorf("Apple Speech: could not allocate PCM buffer")
	}
	buffer.Send(appleSelector("setFrameLength:"), frames)
	data := objc.Send[**float32](buffer, appleSelector("floatChannelData"))
	stride := objc.Send[uint](buffer, appleSelector("stride"))
	if data == nil || *data == nil || stride != uint(channels) {
		buffer.Send(appleSelector("release"))
		return 0, fmt.Errorf("Apple Speech: PCM buffer has an unexpected layout")
	}
	copy(unsafe.Slice(*data, len(chunk.Samples)), chunk.Samples)
	return buffer, nil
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
	if err := configureSpeechRequest(request, opts, false); err != nil {
		return speechTask{}, err
	}

	language := speechLanguage(recognizer)
	handler := objc.NewBlock(func(_ objc.Block, result, failure objc.ID) {
		var outcome speechResult
		switch {
		case result != 0 && objc.Send[bool](result, appleSelector("isFinal")):
			best := result.Send(appleSelector("bestTranscription"))
			outcome.transcription, outcome.err = transcription(appleGoString(best.Send(appleSelector("formattedString"))), language)
		case failure != 0:
			outcome.err = speechRecognitionError(appleGoString(failure.Send(appleSelector("localizedDescription"))))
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
	return startSpeechTask(recognizer, request, handler)
}

func speechLanguage(recognizer objc.ID) string {
	locale := recognizer.Send(appleSelector("locale"))
	return strings.ReplaceAll(appleGoString(locale.Send(appleSelector("localeIdentifier"))), "_", "-")
}

func speechRecognitionError(description string) error {
	if description = strings.TrimSpace(description); description != "" {
		return fmt.Errorf("Apple Speech: %s", description)
	}
	return errors.New("Apple Speech: recognition failed")
}

func startSpeechTask(recognizer, request objc.ID, handler objc.Block) (speechTask, error) {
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

func configureSpeechRequest(request objc.ID, opts domain.TranscribeOptions, streaming bool) error {
	request.Send(appleSelector("setShouldReportPartialResults:"), streaming)
	if appleResponds(request, "setAddsPunctuation:") {
		request.Send(appleSelector("setAddsPunctuation:"), true)
	}
	if streaming && appleResponds(request, "setTaskHint:") {
		const dictation = 1
		request.Send(appleSelector("setTaskHint:"), dictation)
	}
	if opts.Config.RequireOnDevice {
		if !appleResponds(request, "setRequiresOnDeviceRecognition:") {
			return ErrOnDeviceUnavailable
		}
		request.Send(appleSelector("setRequiresOnDeviceRecognition:"), true)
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
