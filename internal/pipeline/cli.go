package pipeline

import (
	"context"
	"log"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// CLIResult belongs to one invocation, even if history storage fails or the
// desktop starts another recording before the socket reply is written.
type CLIResult struct {
	Text        string
	Status      domain.PolishStatus
	Unavailable bool
	raw         bool
}

// CLIDictation runs the desktop's single-shot pipeline on an imported clip
// or a timed microphone capture. Only this session redirects output to stdout.
func (c *Controller) CLIDictation(ctx context.Context, buf domain.AudioBuffer, duration time.Duration, raw bool) (CLIResult, error) {
	result := CLIResult{raw: raw}
	c.mu.Lock()
	if c.stopped || c.trialPage || c.recStarting != nil || c.rec != nil || c.procActive || c.polish != nil || c.snapshot.Capsule.NeedsManualCopy {
		c.mu.Unlock()
		return result, domain.ErrBusy
	}
	settings := cloneSettings(c.snapshot.Settings)
	settings.AutoInject = false
	if raw {
		settings.AutoPolish = false
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	c.procGen++
	gen := c.procGen
	c.procActive, c.procCancel = true, cancel
	c.resetGen++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.procActive && c.procGen == gen {
			c.procActive, c.procCancel = false, nil
			c.setCapsuleIdleLocked()
			c.publishLocked()
		}
	}()
	if c.deps.STT == nil {
		return result, domain.ErrInvalidConfig
	}
	if err := c.checkEndpoints(ctx, domain.Settings{STT: settings.STT}); err != nil {
		return result, err
	}
	engine, err := c.deps.STT.Engine(settings.STT.Provider)
	if err != nil {
		return result, err
	}
	rec := &recordingSession{mode: domain.HotkeyPTT, settings: settings, engine: engine, cli: &result, startedAt: c.now(), visual: NewVisualCaptureCollector(c.now())}
	if c.deps.Native != nil {
		if target, err := c.deps.Native.ActiveApp(ctx); err == nil {
			target.SelectedText = ""
			if settings.UseSelectedText {
				if selected, err := c.deps.Native.SelectedText(ctx, target); err == nil {
					target.SelectedText = selected
				}
			}
			rec.target = target
		}
	}
	if c.deps.Profile != nil {
		if _, err := c.deps.Profile.Reload(); err != nil {
			log.Printf("reload profile: %v", err)
		}
	}
	rec.options.Config = settings.STT
	if c.deps.Vocabulary != nil {
		rec.options.ContextualStrings = c.deps.Vocabulary.Hints(rec.target)
	}
	if duration > 0 {
		if c.deps.Audio == nil {
			return result, domain.ErrInvalidConfig
		}
		if err := c.deps.Audio.Start(ctx, domain.RecordingOptions{DeviceID: settings.AudioDeviceID}); err != nil {
			return result, err
		}
		c.mu.Lock()
		if c.procActive && c.procGen == gen {
			c.snapshot.Capsule = domain.CapsuleState{Mode: rec.mode, Phase: domain.CapsuleListening, Message: domain.Message{Key: "capsule.listening"}}
			c.publishLocked()
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(duration):
		}
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		buf, err = c.deps.Audio.Stop(cleanup)
		stop()
		if err != nil && len(buf.Samples) == 0 {
			return result, err
		}
	}
	c.mu.Lock()
	if !c.procActive || c.procGen != gen || ctx.Err() != nil {
		c.mu.Unlock()
		return result, context.Canceled
	}
	c.snapshot.Capsule = domain.CapsuleState{Mode: rec.mode, Phase: domain.CapsuleTranscribing, Duration: buf.Duration, Message: domain.Message{Key: "capsule.transcribing"}}
	c.publishLocked()
	c.mu.Unlock()
	c.runDictationPipeline(ctx, gen, rec, buf)
	if result.Text == "" {
		return result, domain.ErrNoSpeech
	}
	return result, nil
}
