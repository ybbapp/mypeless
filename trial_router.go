package main

import (
	"context"
	"sync"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

// A mounted page owns both the phone commands and the outgoing caption.
// Keep the latest ordinary caption for restoration even when it is unchanged.
type trialRouter struct {
	mu               sync.Mutex
	reserve          func() (func(), error)
	ordinary         func(context.Context, domain.RemoteDictationAction) error
	send             func(phonemic.CaptionUpdate) error
	handler          func(domain.RemoteDictationAction)
	generation       uint64
	latest, previous phonemic.CaptionUpdate
	delivered        bool
}

func (r *trialRouter) dispatch(ctx context.Context, action domain.RemoteDictationAction) error {
	r.mu.Lock()
	handler := r.handler
	r.mu.Unlock()
	if handler == nil {
		return r.ordinary(ctx, action)
	}
	switch action {
	case domain.RemoteStart, domain.RemoteStop, domain.RemoteQuickCommit, domain.RemoteCancel:
		handler(action)
		return nil
	default:
		return domain.ErrBusy
	}
}

func (r *trialRouter) capsule(update phonemic.CaptionUpdate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.latest = update
	if r.handler == nil && (!r.delivered || update != r.previous) {
		r.publish(update)
	}
}

func (r *trialRouter) publish(update phonemic.CaptionUpdate) {
	r.delivered = r.send(update) == nil
	r.previous = update
}

func (r *trialRouter) mount(handler func(domain.RemoteDictationAction)) (func(string), func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	release, err := r.reserve()
	if err != nil {
		return nil, release, err
	}
	r.generation++
	id := r.generation
	r.handler = handler
	r.publish(phonemic.CaptionUpdate{Phase: "idle"})
	phase := func(value string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if id == r.generation && r.handler != nil {
			r.publish(phonemic.CaptionUpdate{Phase: value})
		}
	}
	return phase, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if id != r.generation || r.handler == nil {
			return
		}
		r.handler = nil
		release()
		r.publish(r.latest)
	}, nil
}
