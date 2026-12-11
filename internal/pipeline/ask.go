package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

// OpenAsk captures the active application and optional selected text before
// creating an ephemeral AskSession and publishing it in AppSnapshot.Ask.
func (c *Controller) OpenAsk(ctx context.Context) error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	settings := cloneSettings(c.snapshot.Settings)
	prevCancel := c.askCancel
	c.askCancel = nil
	c.askGen++
	gen := c.askGen
	c.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}

	var target domain.ActiveAppContext
	if c.deps.Native != nil {
		if t, err := c.deps.Native.ActiveApp(ctx); err == nil {
			target = t
			if settings.UseSelectedText {
				if sel, err := c.deps.Native.SelectedText(ctx, target); err == nil {
					target.SelectedText = sel
				}
			}
		}
	}

	session := &domain.AskSession{
		ID:        newID("ask"),
		Phase:     domain.AskReady,
		Target:    target,
		Status:    domain.Message{Key: "ask.ready"},
		CreatedAt: c.now(),
	}

	c.mu.Lock()
	if c.stopped || c.askGen != gen || ctx.Err() != nil {
		c.mu.Unlock()
		return context.Canceled
	}
	c.snapshot.Ask = session
	c.publishLocked()
	c.mu.Unlock()
	return nil
}

// SubmitAsk appends the user's question to the active AskSession and streams
// the assistant's response asynchronously via Subscribe.
func (c *Controller) SubmitAsk(_ context.Context, sessionID, question string) error {
	trimmed := strings.TrimSpace(question)
	if trimmed == "" {
		return fmt.Errorf("%w: question is required", domain.ErrInvalidConfig)
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	ask := c.snapshot.Ask
	if ask == nil || ask.ID != sessionID {
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	if ask.Phase == domain.AskThinking || ask.Phase == domain.AskStreaming {
		c.mu.Unlock()
		return domain.ErrBusy
	}
	settings := cloneSettings(c.snapshot.Settings)
	if c.deps.LLM == nil || strings.TrimSpace(settings.LLM.BaseURL) == "" || strings.TrimSpace(settings.LLM.Model) == "" {
		c.mu.Unlock()
		return fmt.Errorf("%w: llm is not configured", domain.ErrInvalidConfig)
	}

	now := c.now()
	userMsg := domain.AskMessage{
		ID:        newID("msg"),
		Role:      domain.AskRoleUser,
		Text:      trimmed,
		CreatedAt: now,
	}
	assistantMsgID := newID("msg")
	assistantMsg := domain.AskMessage{
		ID:        assistantMsgID,
		Role:      domain.AskRoleAssistant,
		Text:      "",
		CreatedAt: now,
	}

	// Build request messages excluding the empty assistant placeholder.
	reqMessages := make([]domain.AskMessage, len(ask.Messages)+1)
	copy(reqMessages, ask.Messages)
	reqMessages[len(ask.Messages)] = userMsg

	ask.Messages = append(ask.Messages, userMsg, assistantMsg)
	ask.Phase = domain.AskThinking
	ask.Actions = nil
	ask.Status = domain.Message{Key: "ask.thinking"}

	askCtx, askCancel := context.WithCancel(context.Background())
	c.askGen++
	gen := c.askGen
	c.askCancel = askCancel

	req := domain.AskRequest{
		Target:   ask.Target,
		Messages: reqMessages,
	}
	c.workersWg.Add(1)
	c.publishLocked()
	c.mu.Unlock()
	go func() {
		defer c.workersWg.Done()
		defer askCancel()

		err := c.deps.LLM.StreamAsk(askCtx, settings.LLM, req, func(delta string) error {
			c.mu.Lock()
			defer c.mu.Unlock()

			if askCtx.Err() != nil || c.askGen != gen || c.snapshot.Ask == nil || c.snapshot.Ask.ID != sessionID {
				return context.Canceled
			}
			msgs := c.snapshot.Ask.Messages
			if len(msgs) == 0 || msgs[len(msgs)-1].ID != assistantMsgID {
				return context.Canceled
			}
			msgs[len(msgs)-1].Text += delta
			if c.snapshot.Ask.Phase == domain.AskThinking {
				c.snapshot.Ask.Phase = domain.AskStreaming
				c.snapshot.Ask.Status = domain.Message{Key: "ask.streaming"}
			}
			c.publishLocked()
			return nil
		})

		c.mu.Lock()
		defer c.mu.Unlock()
		if c.askGen != gen || c.snapshot.Ask == nil || c.snapshot.Ask.ID != sessionID {
			return
		}
		c.askCancel = nil

		if askCtx.Err() != nil {
			c.snapshot.Ask.Phase = domain.AskCancelled
			c.snapshot.Ask.Status = domain.Message{Key: "ask.cancelled"}
			c.publishLocked()
			return
		}
		if err != nil {
			c.snapshot.Ask.Phase = domain.AskFailed
			c.snapshot.Ask.Status = domain.Message{Key: "ask.error"}
			c.publishLocked()
			return
		}

		c.snapshot.Ask.Phase = domain.AskComplete
		c.snapshot.Ask.Status = domain.Message{Key: "ask.complete"}
		c.snapshot.Ask.Actions = []domain.AskAction{
			domain.AskCopy,
			domain.AskReplace,
			domain.AskInsert,
		}
		c.publishLocked()
	}()

	return nil
}

// CancelAsk aborts an in-flight Ask streaming request.
func (c *Controller) CancelAsk(_ context.Context, sessionID string) error {
	c.mu.Lock()
	ask := c.snapshot.Ask
	if ask == nil || ask.ID != sessionID {
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	cancel := c.askCancel
	c.askCancel = nil
	c.askGen++
	if ask.Phase == domain.AskThinking || ask.Phase == domain.AskStreaming || ask.Phase == domain.AskListening {
		ask.Phase = domain.AskCancelled
		ask.Status = domain.Message{Key: "ask.cancelled"}
		c.publishLocked()
	}
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return nil
}

// CloseAsk cancels any active Ask stream and clears AppSnapshot.Ask.
func (c *Controller) CloseAsk(_ context.Context, sessionID string) error {
	c.mu.Lock()
	ask := c.snapshot.Ask
	if ask == nil || ask.ID != sessionID {
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	cancel := c.askCancel
	c.askCancel = nil
	c.askGen++
	c.snapshot.Ask = nil
	c.publishLocked()
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return nil
}

// ExecuteAskAction applies copy, replace, or insert to the specified assistant
// message using the target captured when the Ask session opened.
func (c *Controller) ExecuteAskAction(ctx context.Context, request domain.AskActionRequest) (domain.InjectionResult, error) {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return domain.InjectionResult{}, context.Canceled
	}
	ask := c.snapshot.Ask
	if ask == nil || ask.ID != request.SessionID {
		c.mu.Unlock()
		return domain.InjectionResult{}, domain.ErrNotFound
	}

	var msgText string
	found := false
	for _, m := range ask.Messages {
		if m.ID == request.MessageID && m.Role == domain.AskRoleAssistant {
			msgText = m.Text
			found = true
			break
		}
	}
	if !found {
		c.mu.Unlock()
		return domain.InjectionResult{}, domain.ErrNotFound
	}

	target := ask.Target
	settings := cloneSettings(c.snapshot.Settings)
	c.workersWg.Add(1)
	c.mu.Unlock()
	defer c.workersWg.Done()

	switch request.Action {
	case domain.AskCopy:
		if c.deps.Native == nil {
			return domain.InjectionResult{}, fmt.Errorf("%w: native bridge unavailable", domain.ErrInvalidConfig)
		}
		if err := c.deps.Native.ClipboardWrite(ctx, msgText); err != nil {
			return domain.InjectionResult{
				Status:  domain.OutputFailed,
				Message: domain.Message{Key: "errors.output_failed"},
			}, err
		}
		res := domain.InjectionResult{
			Status:  domain.OutputCopied,
			Message: domain.Message{Key: "ask.copied"},
		}
		c.mu.Lock()
		if c.snapshot.Ask != nil && c.snapshot.Ask.ID == request.SessionID {
			c.snapshot.Ask.Status = res.Message
			c.publishLocked()
		}
		c.mu.Unlock()
		return res, nil

	case domain.AskReplace, domain.AskInsert:
		if c.deps.Native == nil {
			return domain.InjectionResult{}, fmt.Errorf("%w: native bridge unavailable", domain.ErrInvalidConfig)
		}
		injMode := domain.InjectAtCursor
		if request.Action == domain.AskReplace {
			injMode = domain.InjectReplaceSelection
		}
		res := domain.InjectionResult{Status: domain.OutputFailed}
		err := domain.ErrTargetChanged
		if target.ProcessID > 0 || target.BundleID != "" || target.TargetToken != "" {
			res, err = c.deps.Native.InjectText(ctx, domain.InjectionRequest{
				Target:           target,
				Text:             msgText,
				Mode:             injMode,
				Method:           settings.OutputMethod,
				ProtectClipboard: settings.ProtectClipboard,
			})
		}
		if errors.Is(err, domain.ErrTargetChanged) {
			c.mu.Lock()
			if c.snapshot.Ask != nil && c.snapshot.Ask.ID == request.SessionID {
				c.snapshot.Ask.Status = domain.Message{Key: "ask.targetChanged"}
				c.snapshot.Ask.Actions = []domain.AskAction{domain.AskCopy}
				c.publishLocked()
			}
			c.mu.Unlock()
			return res, err
		}
		if err != nil {
			return res, err
		}
		c.mu.Lock()
		if c.snapshot.Ask != nil && c.snapshot.Ask.ID == request.SessionID {
			c.snapshot.Ask.Status = res.Message
			c.publishLocked()
		}
		c.mu.Unlock()
		return res, nil

	default:
		return domain.InjectionResult{}, fmt.Errorf("%w: unknown ask action %q", domain.ErrInvalidConfig, request.Action)
	}
}
