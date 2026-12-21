package pipeline

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

var _ domain.TrialController = (*Controller)(nil)

type trialSession struct {
	cancelled  bool
	state      domain.TrialState
	stop, done chan struct{}
	cancel     context.CancelFunc
	detach     func() bool
	subs       map[chan domain.TrialState]struct{}
}

// ReserveTrialPage blocks ordinary dictation even between practice recordings.
// Call the returned release function whenever non-nil, including a busy page.
func (c *Controller) ReserveTrialPage() (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.trialPage {
		return nil, domain.ErrBusy
	}
	c.trialPage = true
	release := func() { c.mu.Lock(); c.trialPage = false; c.mu.Unlock() }
	// A pre-existing dictation must keep its stop/cancel route. Reserve the
	// next start while the page displays the busy state.
	if c.rec != nil || c.procActive || c.polish != nil || c.recStarting != nil && c.trial == nil {
		return release, domain.ErrBusy
	}
	return release, nil
}

func (c *Controller) StartTrial(parent context.Context, opts domain.TrialOptions) (uint64, error) {
	if err := parent.Err(); err != nil {
		return 0, err
	}
	if c.deps.Audio == nil || c.deps.STT == nil {
		return 0, domain.ErrInvalidConfig
	}
	if opts.Config.ProviderID != "" {
		config, err := c.Snapshot().Settings.ResolveSTT(opts.Config)
		if err != nil {
			return 0, err
		}
		opts.Config = config
	}
	opts.Config.Languages = slices.Clone(opts.Config.Languages)
	if opts.Config.Provider == "" || opts.Config.Provider == domain.STTAppleSpeech {
		opts.Config.Provider = domain.STTAppleSpeech
		opts.Config.RequireOnDevice = true
	} else if opts.ConfirmedTarget != domain.TrialTarget(opts.Config) {
		return 0, domain.ErrEndpointApprovalRequired
	}
	if opts.MaxDuration <= 0 || opts.MaxDuration > domain.MaxTrialDuration {
		opts.MaxDuration = domain.MaxTrialDuration
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return 0, context.Canceled
	}
	if c.recStarting != nil || c.rec != nil || c.procActive || c.polish != nil || c.resultActionActive {
		return 0, domain.ErrBusy
	}
	if c.trial != nil {
		c.trial.detach()
	}
	c.trialID++
	id := c.trialID
	ctx, cancel := context.WithCancel(parent)
	s := &trialSession{
		state: domain.TrialState{ID: id, Phase: domain.TrialStarting},
		stop:  make(chan struct{}), done: make(chan struct{}), cancel: cancel,
		subs: make(map[chan domain.TrialState]struct{}),
	}
	s.detach = context.AfterFunc(parent, func() { _ = c.CancelTrial(context.Background(), id) })
	c.trial = s
	// Reserve the same slot StartRecording checks, through recorder cleanup and STT.
	c.recStarting = &recordingStart{}
	c.workersWg.Add(1)
	go c.runTrial(ctx, s, opts, c.snapshot.Settings.CostSafety)
	return id, nil
}

func (c *Controller) StopTrial(ctx context.Context, id uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.trial
	if s == nil || s.state.ID != id {
		return domain.ErrNotFound
	}
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	return nil
}

func (c *Controller) CancelTrial(ctx context.Context, id uint64) error {
	c.mu.Lock()
	s := c.trial
	if s == nil || s.state.ID != id {
		c.mu.Unlock()
		return nil
	}
	c.cancelTrialLocked()
	c.mu.Unlock()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Controller) cancelTrialLocked() {
	s := c.trial
	if s == nil || s.cancelled {
		return
	}
	s.cancelled = true
	s.detach()
	s.cancel()
	s.state = domain.TrialState{ID: s.state.ID}
	s.publish(true)
	select {
	case <-s.done:
		c.trial = nil
	default:
	}
}

func (c *Controller) TrialState(id uint64) domain.TrialState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.trial == nil || c.trial.state.ID != id {
		return domain.TrialState{}
	}
	return c.trial.snapshot()
}

func (s *trialSession) snapshot() domain.TrialState {
	state := s.state
	state.Levels = slices.Clone(state.Levels)
	return state
}

func (c *Controller) SubscribeTrial(ctx context.Context, id uint64) <-chan domain.TrialState {
	ch := make(chan domain.TrialState, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.trial
	if s == nil || s.state.ID != id || s.cancelled || ctx.Err() != nil {
		close(ch)
		return ch
	}
	ch <- s.snapshot()
	select {
	case <-s.done:
		close(ch)
		return ch
	default:
	}
	s.subs[ch] = struct{}{}
	go func() {
		select {
		case <-s.done:
			return
		case <-ctx.Done():
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
	}()
	return ch
}

// All state and subscription operations run under c.mu. Slow views keep only
// the latest snapshot, including the final one when the stream closes.
func (s *trialSession) publish(final bool) {
	for ch := range s.subs {
		select {
		case <-ch:
		default:
		}
		ch <- s.snapshot()
		if final {
			delete(s.subs, ch)
			close(ch)
		}
	}
}

func (c *Controller) runTrial(ctx context.Context, s *trialSession, opts domain.TrialOptions, safety domain.CostSafetyConfig) {
	defer c.workersWg.Done()
	defer s.cancel()
	text, err := c.captureTrial(ctx, s, opts, safety)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recStarting = nil
	if !s.cancelled {
		switch {
		case ctx.Err() != nil:
			c.cancelTrialLocked()
		case err != nil:
			s.state.Phase, s.state.Err = domain.TrialError, err
		default:
			s.state.Phase, s.state.Text = domain.TrialResult, text
		}
		s.publish(true)
	}
	if s.cancelled {
		c.trial = nil
	}
	close(s.done)
}

func (c *Controller) captureTrial(ctx context.Context, s *trialSession, opts domain.TrialOptions, safety domain.CostSafetyConfig) (string, error) {
	cfg := opts.Config
	if err := c.checkEndpoints(ctx, domain.Settings{STT: cfg}); err != nil {
		return "", err
	}
	engine, err := c.deps.STT.Engine(cfg.Provider)
	if err != nil {
		return "", err
	}
	devices, err := c.deps.Audio.ListDevices(ctx)
	if err != nil {
		return "", err
	}
	phone := opts.DeviceID == domain.PhoneMicDeviceID
	var device string
	for _, d := range devices {
		if opts.DeviceID != "" && d.ID != opts.DeviceID {
			continue
		}
		if (phone && d.Remote) || (!phone && d.LocalTrialMic()) {
			device = d.ID
			if d.Default || opts.DeviceID != "" {
				break
			}
		}
	}
	// A blank ID would allow the router to capture both inputs.
	if device == "" {
		return "", domain.ErrNotFound
	}
	if c.deps.Native != nil {
		perms, err := c.deps.Native.Permissions(ctx)
		if err != nil {
			return "", err
		}
		req := domain.Requirements(domain.ActionTrial, cfg.Provider, "", "", domain.PermissionObservation{
			PermissionStatus: perms, DeviceAvailable: true, TrialPhoneMic: phone,
		}, domain.ListenerHealth{})
		if req.BlockedBy != "" {
			return "", domain.ErrPermissionRequired
		}
	}
	if cfg.Provider == domain.STTAppleSpeech {
		if err := engine.TestConnection(ctx, cfg); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := c.deps.Audio.Start(ctx, domain.RecordingOptions{PhoneControllerID: opts.PhoneControllerID, Trial: phone, DeviceID: device, MaxDuration: opts.MaxDuration}); err != nil {
		return "", err
	}
	warmSTTEngine(engine, cfg)
	c.listenTrial(ctx, s, opts.MaxDuration, engine, cfg)
	cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	buf, err := c.deps.Audio.Stop(cleanup)
	cancel()
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(buf.Samples) == 0 {
		if phone {
			return "", domain.ErrNoPhoneAudio
		}
		return "", domain.ErrNoSpeech
	}
	c.updateTrial(s, domain.TrialTranscribing, nil)
	speech, cancel := context.WithTimeout(ctx, stt.TranscriptionTimeout)
	defer cancel()
	managed := cfg.Provider == domain.STTSGLangOmni
	local := cfg.Provider == domain.STTAppleSpeech || managed || localLLM(domain.LLMConfig{BaseURL: cfg.BaseURL})
	if !local && safety.DailyBudgetEnabled && c.deps.Usage != nil {
		cost, err := c.deps.Usage.TodayCloudCostUSD(speech, c.now().Local())
		if err != nil {
			return "", err
		}
		if cost >= safety.Budget() {
			return "", domain.ErrTrialBudget
		}
	}
	if err := c.checkEndpoints(speech, domain.Settings{STT: cfg}); err != nil {
		return "", err
	}
	result, err := engine.Transcribe(speech, buf, domain.TranscribeOptions{Config: cfg})
	if err != nil {
		return "", err
	}
	if err := speech.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(result.Text) == "" {
		return "", domain.ErrNoSpeech
	}
	return result.Text, nil
}

func (c *Controller) updateTrial(s *trialSession, phase domain.TrialPhase, levels []float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !s.cancelled {
		s.state.Phase = phase
		s.state.Levels = slices.Clone(levels)
		s.publish(false)
	}
}

func (c *Controller) listenTrial(ctx context.Context, s *trialSession, limit time.Duration, engine domain.STTEngine, cfg domain.STTConfig) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	ticker := time.NewTicker(levelPublishInterval)
	defer ticker.Stop()
	ch := c.deps.Audio.LevelsChannel()
	c.updateTrial(s, domain.TrialListening, nil)
	// Preview only on-device. Stop returns the complete track even when the
	// preview channel drops chunks. Cloud engines receive one request at most.
	var chunks <-chan domain.AudioChunk
	var stream domain.StreamingSTTSession
	if live, ok := engine.(domain.StreamingSTTEngine); ok && cfg.Provider == domain.STTAppleSpeech {
		preview, err := live.StartStream(ctx, domain.TranscribeOptions{Config: cfg}, func(part domain.PartialTranscript) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.trial == s && !s.cancelled && s.state.Phase == domain.TrialListening && part.Text != "" {
				s.state.Text = part.Text
				s.publish(false)
			}
		})
		if err == nil && preview != nil {
			stream = preview
			defer stream.Cancel()
			chunks = c.deps.Audio.Samples()
		}
	}
	levels := make([]float32, 0, maxWaveformLevels)
	dirty := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-timer.C:
			return
		case chunk, ok := <-chunks:
			if !ok || stream.PushAudio(chunk) != nil {
				chunks = nil
			}
		case v, ok := <-ch:
			if !ok {
				return
			}
			if len(levels) == maxWaveformLevels {
				levels = levels[:copy(levels, levels[1:])]
			}
			levels = append(levels, v)
			dirty = true
		case <-ticker.C:
			if dirty {
				c.updateTrial(s, domain.TrialListening, levels)
				dirty = false
			}
		}
	}
}
