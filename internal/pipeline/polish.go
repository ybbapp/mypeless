package pipeline

import (
	"context"

	"github.com/ybbapp/mypeless/internal/domain"
)

type polishAttempt struct {
	cancel  context.CancelFunc
	skipped bool
}

func (c *Controller) polishDictation(ctx context.Context, procGen uint64, config domain.LLMConfig, req domain.PolishRequest) (text string, skipped bool, err error) {
	polishCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	attempt := &polishAttempt{cancel: cancel}

	c.mu.Lock()
	if !c.procActive || c.procGen != procGen || ctx.Err() != nil {
		c.mu.Unlock()
		return "", false, context.Canceled
	}
	if c.deps.Hotkeys != nil {
		c.deps.Hotkeys.SetPolishSkipEnabled(true)
	}
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		skipped = attempt.skipped
		c.polish = nil
		if c.deps.Hotkeys != nil {
			c.deps.Hotkeys.SetPolishSkipEnabled(false)
		}
		if c.procActive && c.procGen == procGen {
			c.snapshot.Capsule.CanSkipPolish = false
			c.publishLocked()
		}
	}()
	c.polish = attempt
	c.snapshot.Capsule.Phase = domain.CapsulePolishing
	c.snapshot.Capsule.Message = domain.Message{Key: "capsule.polishing"}
	c.snapshot.Capsule.CanSkipPolish = true
	c.publishLocked()
	c.mu.Unlock()

	type result struct {
		text string
		err  error
	}
	resultCh := make(chan result, 1)
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		text, err := c.deps.LLM.Polish(polishCtx, config, req)
		resultCh <- result{text: text, err: err}
	}()
	select {
	case result := <-resultCh:
		return result.text, false, result.err
	case <-polishCtx.Done():
		return "", false, polishCtx.Err()
	}
}
