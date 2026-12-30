package pipeline

import (
	"context"
	"crypto/sha256"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

type pauseChunkConfig struct {
	earlyAfter, minChunk, targetChunk, maxChunk, pauseMin time.Duration
	maxInFlight                                           int
}

func pauseChunkConfigFor(cfg domain.STTConfig) pauseChunkConfig {
	if cfg.Provider == domain.STTAssemblyAI {
		return pauseChunkConfig{4 * time.Second, 12 * time.Second, 12 * time.Second, 30 * time.Second, 350 * time.Millisecond, 1}
	}
	if sttRouteForConfig(cfg) == "local" {
		return pauseChunkConfig{4 * time.Second, 2500 * time.Millisecond, 5 * time.Second, 15 * time.Second, 350 * time.Millisecond, 1}
	}
	return pauseChunkConfig{4 * time.Second, 5 * time.Second, 8 * time.Second, 20 * time.Second, 350 * time.Millisecond, 2}
}

// pauseChunker uses the recorder preview for early work. Finish checks that
// preview against the authoritative recording before using any of the results.
type pauseChunker struct {
	engine domain.STTEngine
	opts   domain.TranscribeOptions
	stop   context.CancelFunc
	done   chan struct{}
	seal   chan domain.AudioBuffer

	// Published by closing done.
	trusted bool
	pieces  []pausePiece
}

type pausePiece struct {
	start, end int // interleaved sample indices in the original recording
	overlapped bool
	trans      domain.Transcription
	err        error
}

type pauseJob struct {
	seq   int
	audio domain.AudioBuffer
}

type pauseResult struct {
	seq   int
	trans domain.Transcription
	err   error
}

func newPauseChunker(parent context.Context, engine domain.STTEngine, opts domain.TranscribeOptions, samples <-chan domain.AudioChunk, onPrepared func(), onPartial func(domain.PartialTranscript)) *pauseChunker {
	ctx, stop := context.WithCancel(parent)
	p := &pauseChunker{engine: engine, opts: opts, stop: stop, done: make(chan struct{}), seal: make(chan domain.AudioBuffer)}
	go p.run(ctx, pauseChunkConfigFor(opts.Config), samples, onPrepared, onPartial)
	return p
}

func (p *pauseChunker) run(ctx context.Context, cfg pauseChunkConfig, samples <-chan domain.AudioChunk, onPrepared func(), onPartial func(domain.PartialTranscript)) {
	defer close(p.done)
	jobs := make(chan pauseJob)
	results := make(chan pauseResult, cfg.maxInFlight)
	var workers sync.WaitGroup
	for range cfg.maxInFlight {
		workers.Go(func() {
			for job := range jobs {
				if ctx.Err() != nil {
					return
				}
				jobCtx, cancel := context.WithTimeout(ctx, stt.TranscriptionTimeout)
				trans, err := p.transcribe(jobCtx, job.audio)
				cancel()
				select {
				case results <- pauseResult{job.seq, trans, err}:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	defer func() {
		p.stop()
		close(jobs)
		workers.Wait()
	}()

	state := pauseCapture{cfg: cfg}
	digest := sha256.New()
	var queue []pauseJob
	enqueue := func(piece pausePiece, audio domain.AudioBuffer) {
		queue = append(queue, pauseJob{len(p.pieces), audio})
		p.pieces = append(p.pieces, piece)
	}
	accept := func(chunk domain.AudioChunk) bool {
		if !state.push(chunk) {
			return false
		}
		hashPCM(digest, chunk.Samples)
		state.plan(enqueue)
		return true
	}
	var sealed bool
	var completed, prefix int
	var partial domain.Transcription
	ready := make(map[int]bool)
	for !sealed || completed < len(p.pieces) {
		var send chan pauseJob
		var next pauseJob
		if len(queue) > 0 {
			send, next = jobs, queue[0]
		}
		select {
		case <-ctx.Done():
			return
		case chunk, ok := <-samples:
			if !ok {
				samples = nil
			} else if !accept(chunk) {
				return
			}
		case full := <-p.seal:
			// Stop has returned, so all remaining previews are either buffered
			// or lost. Some recorders leave the optional channel open.
		drain:
			for samples != nil {
				select {
				case chunk, ok := <-samples:
					if !ok {
						break drain
					}
					if !accept(chunk) {
						return
					}
				default:
					break drain
				}
			}
			samples = nil
			if state.format != full.Format || state.received != len(full.Samples) {
				return
			}
			var actual, expected [sha256.Size]byte
			copy(actual[:], digest.Sum(nil))
			digest.Reset()
			hashPCM(digest, full.Samples)
			copy(expected[:], digest.Sum(nil))
			if actual != expected {
				return
			}
			sealed = true
			state.emit(len(state.pcm)/2, false, enqueue)
		case send <- next:
			queue[0] = pauseJob{}
			queue = queue[1:]
		case result := <-results:
			completed++
			piece := &p.pieces[result.seq]
			piece.trans, piece.err = result.trans, result.err
			if !sealed && piece.err == nil && onPrepared != nil {
				onPrepared()
			}
			if !sealed && onPartial != nil {
				ready[result.seq] = true
				oldPrefix := prefix
				for ready[prefix] && p.pieces[prefix].err == nil {
					partial = joinPausePiece(partial, p.pieces[prefix])
					delete(ready, prefix)
					prefix++
				}
				if prefix != oldPrefix {
					onPartial(domain.PartialTranscript{Text: partial.Text, Language: partial.Language})
				}
			}
		}
	}
	p.trusted = true
}

type pauseCapture struct {
	cfg             pauseChunkConfig
	format          domain.AudioFormat
	received, start int
	overlap         int // mono frames carried forward from a forced cut
	pcm             []byte
	audio           []float32
	rms             []float64
	rmsPending      []byte
	vad             stt.AdaptiveVAD
	nextLook        int
}

func (s *pauseCapture) push(chunk domain.AudioChunk) bool {
	rate, channels := chunk.Format.SampleRate, chunk.Format.Channels
	if rate <= 0 || channels <= 0 || len(chunk.Samples)%channels != 0 || (s.received > 0 && s.format != chunk.Format) {
		return false
	}
	frames := s.received / channels
	// Recorders may round once per frame or once per offset.
	rounded := time.Duration(frames) * (time.Second / time.Duration(rate))
	exact := time.Duration(frames) * time.Second / time.Duration(rate)
	if (chunk.Offset-rounded).Abs() > time.Nanosecond && (chunk.Offset-exact).Abs() > time.Nanosecond {
		return false
	}
	s.format = chunk.Format
	s.received += len(chunk.Samples)
	s.audio = append(s.audio, chunk.Samples...)
	pcm := stt.Float32ToPCM16(chunk, rate)
	s.pcm = append(s.pcm, pcm...)
	s.rmsPending = append(s.rmsPending, pcm...)
	step := stt.VADWindowSamples(rate)
	for len(s.rmsPending) >= step*2 {
		s.rms = append(s.rms, stt.WindowRMS(s.rmsPending, 0, step))
		s.rmsPending = s.rmsPending[step*2:]
	}
	// Keep recent acoustics without sorting an ever-growing recording.
	const windows = 600 // 30 seconds at 50 ms per window
	if len(s.rms) > windows {
		copy(s.rms, s.rms[len(s.rms)-windows:])
		s.rms = s.rms[:windows]
	}
	return true
}

func (s *pauseCapture) frames(d time.Duration) int {
	return int(d * time.Duration(s.format.SampleRate) / time.Second)
}

func (s *pauseCapture) plan(enqueue func(pausePiece, domain.AudioBuffer)) {
	total := s.received / s.format.Channels
	if total <= s.frames(s.cfg.earlyAfter) || total < s.nextLook {
		return
	}
	s.nextLook = total + stt.VADWindowSamples(s.format.SampleRate)
	s.vad = stt.ComputeAdaptiveVAD(s.rms)
	// A short utterance can lie above the threshold even when the 90th
	// percentile describes silence. Check each window before dropping audio.
	s.vad.AllSilent = false
	lo, hi := s.frames(s.cfg.minChunk), s.frames(s.cfg.maxChunk)
	for len(s.pcm)/2 >= s.frames(s.cfg.targetChunk) {
		window := max(1, s.frames(50*time.Millisecond))
		cut, natural, ok := stt.FindPauseCut(s.pcm, s.format.SampleRate, lo, hi, s.frames(s.cfg.pauseMin), window, s.vad)
		if !ok {
			return
		}
		if !natural {
			cut = stt.QuietestSample(s.pcm, max(lo, hi-s.frames(time.Second)), hi, window)
		}
		s.emit(cut, !natural, enqueue)
	}
}

func (s *pauseCapture) emit(cut int, forced bool, enqueue func(pausePiece, domain.AudioBuffer)) {
	if cut <= s.overlap {
		return
	}
	if s.vad.Threshold == 0 {
		s.vad = stt.ComputeAdaptiveVAD(s.rms)
		s.vad.AllSilent = false
	}
	channels := s.format.Channels
	carry := 0
	if !stt.IsSilentSegment(s.pcm[s.overlap*2:cut*2], s.format.SampleRate, s.vad) {
		audio := domain.AudioBuffer{Format: s.format, Samples: append([]float32(nil), s.audio[:cut*channels]...), Duration: time.Duration(cut) * time.Second / time.Duration(s.format.SampleRate)}
		enqueue(pausePiece{start: s.start, end: s.start + len(audio.Samples), overlapped: s.overlap > 0}, audio)
		if forced {
			carry = s.frames(200 * time.Millisecond)
		}
	}
	advance := cut - carry
	s.start += advance * channels
	s.overlap = carry
	s.pcm = s.pcm[advance*2:]
	s.audio = s.audio[advance*channels:]
}

func (p *pauseChunker) transcribe(ctx context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
	trans, err := p.engine.Transcribe(ctx, audio, p.opts)
	if err == nil && strings.TrimSpace(trans.Text) == "" {
		err = domain.ErrNoSpeech
	}
	return trans, err
}

func (p *pauseChunker) finish(ctx context.Context, full domain.AudioBuffer, onFallback func()) (domain.Transcription, error) {
	defer p.stop()
	select {
	case <-ctx.Done():
		return domain.Transcription{}, ctx.Err()
	case <-p.done:
	case p.seal <- full:
		select {
		case <-ctx.Done():
			return domain.Transcription{}, ctx.Err()
		case <-p.done:
		}
	}
	fallback := func() (domain.Transcription, error) {
		if ctx.Err() != nil {
			return domain.Transcription{}, ctx.Err()
		}
		if onFallback != nil {
			onFallback()
		}
		return p.transcribe(ctx, full)
	}
	if !p.trusted {
		return fallback()
	}
	if len(p.pieces) == 0 {
		if len(full.Samples) == 0 {
			return p.transcribe(ctx, full)
		}
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	failed := -1
	for i, piece := range p.pieces {
		if piece.err != nil {
			if failed >= 0 {
				return fallback()
			}
			failed = i
		}
	}
	if failed >= 0 {
		piece := &p.pieces[failed]
		part := domain.AudioBuffer{Format: full.Format, Samples: full.Samples[piece.start:piece.end]}
		part.Duration = time.Duration(len(part.Samples)/part.Format.Channels) * time.Second / time.Duration(part.Format.SampleRate)
		var err error
		piece.trans, err = p.transcribe(ctx, part)
		if err != nil {
			return fallback()
		}
	}
	var trans domain.Transcription
	for _, piece := range p.pieces {
		trans = joinPausePiece(trans, piece)
	}
	if strings.TrimSpace(trans.Text) == "" {
		return fallback()
	}
	return trans, nil
}

func joinPausePiece(trans domain.Transcription, piece pausePiece) domain.Transcription {
	if piece.overlapped {
		trans.Text = stt.JoinOverlappingTranscript(trans.Text, piece.trans.Text)
	} else {
		trans.Text = stt.JoinTranscriptParts([]string{trans.Text, piece.trans.Text})
	}
	if trans.Language == "" {
		trans.Language = piece.trans.Language
	}
	return trans
}
