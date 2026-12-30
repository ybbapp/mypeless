package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/audio"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	nsUTF8Encoding    = 4
	speechAuthorized  = 3
	speechFinishWait  = 15 * time.Second
	speechTailSettle  = 600 * time.Millisecond
	maxEmptyRollovers = 3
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

func speechHelper() string {
	version, err := syscall.Sysctl("kern.osproductversion")
	major, _ := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	if err != nil || major < 26 {
		return ""
	}
	binary, err := os.Executable()
	if err != nil || filepath.Base(filepath.Dir(binary)) != "MacOS" {
		return ""
	}
	path := filepath.Join(filepath.Dir(binary), "..", "Helpers", "mypeless-speech-helper")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
		return path
	}
	return ""
}

func defaultSpeechHelperPath() string { return speechHelper() }

func (*AppleSpeech) PreferBatch() bool { return false }

func analyzeSpeechDaemon(ctx context.Context, client *speechDaemonClient, wav []byte, opts domain.TranscribeOptions, audioDur time.Duration) (domain.Transcription, bool) {
	if client == nil || len(wav) <= wavHeaderSize {
		return domain.Transcription{}, false
	}
	started := time.Now()
	resp, pid, err := client.TranscribePCM(ctx, wav[wavHeaderSize:], wavRate, 1, appleRecognitionLocale(opts.Config), opts.ContextualStrings)
	if err != nil || !resp.OK || strings.TrimSpace(resp.Text) == "" {
		return domain.Transcription{}, false
	}
	took := time.Since(started)
	memMB, memPeakMB := SampleProcessMemoryMB(pid)
	domain.EmitSTTMetrics(ctx, domain.STTMetrics{
		Engine:          "Apple Speech",
		Backend:         "On-Device",
		Model:           "SpeechAnalyzer",
		ComputeHost:     "local",
		AudioDurationMS: audioDur.Milliseconds(),
		LatencyMS:       took.Milliseconds(),
		RTF:             computeRTF(took, audioDur),
		MemMB:           memMB,
		MemPeakMB:       memPeakMB,
	})
	return domain.Transcription{
		Text:     strings.TrimSpace(resp.Text),
		Language: strings.ReplaceAll(resp.Language, "_", "-"),
	}, true
}

func analyzeSpeech(ctx context.Context, helper, path string, opts domain.TranscribeOptions, audioDur time.Duration) (domain.Transcription, bool) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	started := time.Now()
	cmd := exec.CommandContext(ctx, helper, "transcribe", path, appleRecognitionLocale(opts.Config))
	words, _ := json.Marshal(append([]string{}, opts.ContextualStrings...))
	cmd.Stdin = bytes.NewReader(words)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return domain.Transcription{}, false
	}
	memMB, memPeakMB := SampleProcessMemoryMB(cmd.Process.Pid)
	err := cmd.Wait()
	if cmd.ProcessState != nil {
		if ru, ok := cmd.ProcessState.Sys().(*syscall.Rusage); ok && ru != nil && ru.Maxrss > 0 {
			// On macOS, rusage.Maxrss is reported in bytes.
			maxRSSMB := int((uint64(ru.Maxrss) + bytesPerMB/2) / bytesPerMB)
			if maxRSSMB > memPeakMB {
				memPeakMB = maxRSSMB
			}
			if memMB == 0 {
				memMB = maxRSSMB
			}
		}
	}
	var result struct{ Status, Text, Language string }
	if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Status != "ok" || strings.TrimSpace(result.Text) == "" {
		return domain.Transcription{}, false
	}
	took := time.Since(started)
	domain.EmitSTTMetrics(ctx, domain.STTMetrics{
		Engine:          "Apple Speech",
		Backend:         "On-Device",
		Model:           "SpeechAnalyzer",
		ComputeHost:     "local",
		AudioDurationMS: audioDur.Milliseconds(),
		LatencyMS:       took.Milliseconds(),
		RTF:             computeRTF(took, audioDur),
		MemMB:           memMB,
		MemPeakMB:       memPeakMB,
	})
	return domain.Transcription{Text: strings.TrimSpace(result.Text), Language: strings.ReplaceAll(result.Language, "_", "-")}, true
}

func (e *AppleSpeech) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	ctx, cancel := context.WithTimeout(ctx, TranscriptionTimeout)
	defer cancel()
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
	if e != nil && e.daemon != nil && e.daemon.available() {
		if result, ok := analyzeSpeechDaemon(ctx, e.daemon, wav, opts, audio.Duration); ok {
			return result, nil
		}
		if err := ctx.Err(); err != nil {
			return domain.Transcription{}, err
		}
	}
	path, err := writeTemporaryWAV(wav)
	if err != nil {
		return domain.Transcription{}, err
	}
	defer os.Remove(path)
	if helper := speechHelper(); helper != "" {
		if result, ok := analyzeSpeech(ctx, helper, path, opts, audio.Duration); ok {
			return result, nil
		}
		if err := ctx.Err(); err != nil {
			return domain.Transcription{}, err
		}
	}

	started := time.Now()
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
		if result.err == nil {
			took := time.Since(started)
			backend := "On-Device"
			if !opts.Config.RequireOnDevice {
				backend = "System"
			}
			domain.EmitSTTMetrics(ctx, domain.STTMetrics{
				Engine:          "Apple Speech",
				Backend:         backend,
				ComputeHost:     "local",
				AudioDurationMS: audio.Duration.Milliseconds(),
				LatencyMS:       took.Milliseconds(),
				RTF:             computeRTF(took, audio.Duration),
			})
		}
		return result.transcription, result.err
	}
}

func (e *AppleSpeech) StartStream(ctx context.Context, opts domain.TranscribeOptions, onPartial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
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
	if e != nil && e.daemon != nil && e.daemon.available() {
		if session, err := e.daemon.StartStream(ctx, opts, onPartial); err == nil {
			return session, nil
		} else if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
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
	stream := &appleSpeechStream{done: make(chan struct{}), opts: opts, ctx: ctx, startedAt: time.Now()}
	if onPartial != nil {
		stream.partials = make(chan domain.PartialTranscript, 1)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stream.task, err = stream.startRecognition(recognizer, 0)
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

func (stream *appleSpeechStream) startRecognition(recognizer objc.ID, generation uint64) (speechTask, error) {
	request := objc.ID(objc.GetClass("SFSpeechAudioBufferRecognitionRequest")).Send(appleSelector("new"))
	if request == 0 {
		return speechTask{}, fmt.Errorf("Apple Speech: could not create streaming request")
	}
	defer request.Send(appleSelector("release"))
	if err := configureSpeechRequest(request, stream.opts, true); err != nil {
		return speechTask{}, err
	}
	language := speechLanguage(recognizer)
	handler := objc.NewBlock(func(_ objc.Block, result, failure objc.ID) {
		stream.receive(result, failure, language, generation)
	})
	return startSpeechTask(recognizer, request, handler)
}

type appleSpeechStream struct {
	nativeMu    sync.Mutex
	task        speechTask
	opts        domain.TranscribeOptions
	ctx         context.Context
	startedAt   time.Time
	stopContext func() bool
	dsp         *audio.DSPProcessor
	dspRate     int

	resultMu       sync.Mutex
	endedAt        time.Time
	rollover       bool
	generation     uint64
	emptyRollovers int
	stitcher       speechStitcher
	last           domain.Transcription
	lastChanged    time.Time
	firstAudioAt   time.Time
	firstPartialMS int64
	totalSamples   int64
	sampleRate     int
	tailUpdates    chan struct{}
	outcome        speechResult
	done           chan struct{}
	partials       chan domain.PartialTranscript
}

func (stream *appleSpeechStream) preparePush() (uint64, bool, error) {
	stream.resultMu.Lock()
	defer stream.resultMu.Unlock()
	select {
	case <-stream.done:
	default:
		if stream.endedAt.IsZero() && stream.task.request != 0 {
			restart := stream.rollover
			stream.rollover = false
			return stream.generation, restart, nil
		}
	}
	return 0, false, fmt.Errorf("Apple Speech: stream no longer accepts audio")
}

func (stream *appleSpeechStream) PushAudio(chunk domain.AudioChunk) error {
	stream.nativeMu.Lock()
	defer stream.nativeMu.Unlock()
	generation, restart, err := stream.preparePush()
	if err != nil {
		return err
	}
	defer speechPool()()
	if restart {
		previous := stream.task
		next, err := stream.startRecognition(previous.recognizer, generation)
		previous.release()
		stream.task = next
		if err != nil {
			stream.fail(err)
			return err
		}
	}
	if chunk.Format.Channels == 1 && len(chunk.Samples) > 0 && chunk.Format.SampleRate > 0 {
		if stream.dsp == nil || stream.dspRate != chunk.Format.SampleRate {
			stream.dsp = audio.NewDSPProcessor(chunk.Format.SampleRate, audio.DefaultDSPParams())
			stream.dspRate = chunk.Format.SampleRate
		}
		chunk.Samples = stream.dsp.ProcessFloat32(chunk.Samples)
	}
	buffer, err := speechPCMBuffer(chunk)
	if err != nil || buffer == 0 {
		return err
	}
	stream.resultMu.Lock()
	if stream.firstAudioAt.IsZero() {
		stream.firstAudioAt = time.Now()
	}
	if chunk.Format.Channels > 0 && chunk.Format.SampleRate > 0 {
		stream.sampleRate = chunk.Format.SampleRate
		stream.totalSamples += int64(len(chunk.Samples) / chunk.Format.Channels)
	}
	stream.resultMu.Unlock()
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
			stream.emitFinalMetrics(ctx, endedAt)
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
			stream.emitFinalMetrics(ctx, endedAt)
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
	stream.resultMu.Lock()
	select {
	case <-stream.done:
		stream.resultMu.Unlock()
		return
	default:
	}
	sendEnd := stream.endedAt.IsZero() && !stream.rollover && stream.task.request != 0
	if stream.endedAt.IsZero() {
		stream.endedAt = time.Now()
	}
	if stream.rollover {
		stream.completeLocked(domain.ErrNoSpeech, true)
	}
	stream.resultMu.Unlock()
	if sendEnd {
		defer speechPool()()
		stream.task.request.Send(appleSelector("endAudio"))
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
		stream.fail(cancelErr)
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

func (stream *appleSpeechStream) receive(result, failure objc.ID, language string, generation uint64) {
	defer speechPool()()
	if result != 0 {
		best := result.Send(appleSelector("bestTranscription"))
		obs := speechObservation{
			Text: appleGoString(best.Send(appleSelector("formattedString"))), Language: language,
			Final: objc.Send[bool](result, appleSelector("isFinal")),
		}
		segments := best.Send(appleSelector("segments"))
		if segments != 0 && objc.Send[uint](segments, appleSelector("count")) > 0 {
			first := segments.Send(appleSelector("firstObject"))
			last := segments.Send(appleSelector("lastObject"))
			obs.HasSegments = true
			obs.FirstTimestamp = objc.Send[float64](first, appleSelector("timestamp"))
			obs.LastEndTimestamp = objc.Send[float64](last, appleSelector("timestamp")) + objc.Send[float64](last, appleSelector("duration"))
		}
		if !obs.Final || strings.TrimSpace(obs.Text) != "" || failure == 0 {
			stream.record(generation, obs, nil, false)
			if obs.Final {
				return
			}
		}
	}
	if failure != 0 {
		kind := appleGoString(failure.Send(appleSelector("domain")))
		code := objc.Send[int](failure, appleSelector("code"))
		err, benign := speechStreamFailure(kind, code, appleGoString(failure.Send(appleSelector("localizedDescription"))))
		stream.record(generation, speechObservation{Final: true}, err, benign)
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

func (stream *appleSpeechStream) fail(err error) {
	stream.resultMu.Lock()
	defer stream.resultMu.Unlock()
	select {
	case <-stream.done:
	default:
		stream.completeLocked(err, false)
	}
}

func (stream *appleSpeechStream) completeLocked(err error, fallback bool) {
	if (err == nil || fallback) && stream.last.Text != "" {
		stream.outcome = speechResult{transcription: stream.last}
	} else if err == nil {
		stream.outcome.err = domain.ErrNoSpeech
	} else {
		stream.outcome.err = err
	}
	close(stream.done)
}

func (stream *appleSpeechStream) emitFinalMetrics(ctx context.Context, endedAt time.Time) {
	if stream.outcome.err != nil {
		return
	}
	stream.resultMu.Lock()
	firstMS := stream.firstPartialMS
	rate := stream.sampleRate
	samples := stream.totalSamples
	stream.resultMu.Unlock()
	var audioDur time.Duration
	if rate > 0 && samples > 0 {
		audioDur = time.Duration(samples) * time.Second / time.Duration(rate)
	}
	took := time.Since(endedAt)
	backend := "On-Device"
	if !stream.opts.Config.RequireOnDevice {
		backend = "System"
	}
	domain.EmitSTTMetrics(ctx, domain.STTMetrics{
		Engine:          "Apple Speech",
		Backend:         backend,
		ComputeHost:     "local",
		AudioDurationMS: audioDur.Milliseconds(),
		FirstMS:         firstMS,
		LatencyMS:       max(1, took.Milliseconds()),
		RTF:             computeRTF(took, audioDur),
	})
}

func (stream *appleSpeechStream) record(generation uint64, obs speechObservation, err error, benign bool) {
	stream.resultMu.Lock()
	defer stream.resultMu.Unlock()
	select {
	case <-stream.done:
		return
	default:
	}
	if generation != stream.generation || stream.rollover {
		return
	}
	ending := !stream.endedAt.IsZero()
	if err == nil {
		now := time.Now()
		observedAt := now
		if ending {
			observedAt = stream.endedAt
		}
		stream.stitcher.Observe(obs, observedAt)
		if stream.stitcher.current != "" {
			stream.emptyRollovers = 0
		}
		if text := stream.stitcher.Combined(); text != stream.last.Text {
			stream.last = domain.Transcription{Text: text, Language: obs.Language}
			ref := stream.firstAudioAt
			if ref.IsZero() {
				ref = stream.startedAt
			}
			if stream.firstPartialMS == 0 && !ref.IsZero() {
				stream.firstPartialMS = max(1, now.Sub(ref).Milliseconds())
			}
			stepRef := stream.lastChanged
			if stepRef.IsZero() {
				stepRef = ref
			}
			stepMS := int64(0)
			if !stepRef.IsZero() {
				stepMS = max(1, now.Sub(stepRef).Milliseconds())
			}
			var audioDur time.Duration
			if stream.sampleRate > 0 && stream.totalSamples > 0 {
				audioDur = time.Duration(stream.totalSamples) * time.Second / time.Duration(stream.sampleRate)
			}
			stream.lastChanged = now
			if stream.ctx != nil && !ending {
				backend := "On-Device"
				if !stream.opts.Config.RequireOnDevice {
					backend = "System"
				}
				domain.EmitSTTMetrics(stream.ctx, domain.STTMetrics{
					Engine:          "Apple Speech",
					Backend:         backend,
					ComputeHost:     "local",
					AudioDurationMS: audioDur.Milliseconds(),
					FirstMS:         stream.firstPartialMS,
					LatencyMS:       stepMS,
					RTF:             computeRTF(time.Duration(stepMS)*time.Millisecond, audioDur),
					Partial:         true,
				})
			}
			select {
			case stream.tailUpdates <- struct{}{}:
			default:
			}
			if stream.partials != nil && (!obs.Final || !ending) {
				select {
				case <-stream.partials:
				default:
				}
				stream.partials <- domain.PartialTranscript{Text: text, Language: obs.Language}
			}
		}
	}
	if !obs.Final {
		return
	}
	if !ending && (err == nil || (benign && err == domain.ErrNoSpeech)) {
		if stream.stitcher.current == "" {
			stream.emptyRollovers++
		}
		stream.stitcher.CommitCurrent()
		if stream.emptyRollovers <= maxEmptyRollovers {
			stream.generation++
			stream.rollover = true
			return
		}
	}
	stream.completeLocked(err, benign)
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
	if len(opts.ContextualStrings) > 0 && appleResponds(request, "setContextualStrings:") {
		words := objc.ID(objc.GetClass("NSMutableArray")).Send(appleSelector("array"))
		for _, word := range opts.ContextualStrings {
			words.Send(appleSelector("addObject:"), appleString(word))
		}
		request.Send(appleSelector("setContextualStrings:"), words)
	}
	if appleResponds(request, "setTaskHint:") {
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
