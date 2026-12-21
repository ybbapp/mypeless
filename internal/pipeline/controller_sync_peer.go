package pipeline

import (
	"context"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type peerSync interface {
	DiscoverPeerConfigs(context.Context) ([]domain.PeerConfigSummary, error)
	ReusePeerConfig(context.Context, domain.PeerReuseRequest) (domain.PeerReuseResult, error)
	DismissPeerPrompt(string) error
	StartLANShare(context.Context) (string, time.Time, func(), error)
	DetectLocalDepGaps(context.Context, domain.Settings) []domain.LocalDepGap
}

func (c *Controller) DiscoverPeerConfigs(ctx context.Context) ([]domain.PeerConfigSummary, error) {
	engine, ok := c.syncEngine.(peerSync)
	if !ok {
		return nil, domain.ErrInvalidConfig
	}
	var peers []domain.PeerConfigSummary
	err := c.syncTask(ctx, func(child context.Context) error {
		var err error
		peers, err = engine.DiscoverPeerConfigs(child)
		return err
	})
	return peers, err
}

func (c *Controller) ReusePeerConfig(ctx context.Context, req domain.PeerReuseRequest) (domain.PeerReuseResult, error) {
	engine, ok := c.syncEngine.(peerSync)
	if !ok {
		return domain.PeerReuseResult{}, domain.ErrInvalidConfig
	}
	var result domain.PeerReuseResult
	err := c.syncTask(ctx, func(child context.Context) error {
		var err error
		result, err = engine.ReusePeerConfig(child, req)
		if err != nil {
			return err
		}
		// Reuse saves the final sync preference after the running-state notification.
		c.settingsMu.Lock()
		defer c.settingsMu.Unlock()
		settings := result.Settings
		if c.deps.Store != nil {
			settings, err = c.deps.Store.LoadSettings(child)
			if err != nil {
				return err
			}
		}
		c.mu.Lock()
		if modelEndpoint(c.snapshot.Settings.LLM) != modelEndpoint(settings.LLM) {
			c.models = modelCache{generation: c.models.generation + 1}
		}
		c.snapshot.Settings = cloneSettings(settings)
		c.publishLocked()
		c.mu.Unlock()
		return nil
	})
	return result, err
}

func (c *Controller) DismissPeerPrompt(deviceID string) error {
	engine, ok := c.syncEngine.(peerSync)
	if !ok {
		return domain.ErrInvalidConfig
	}
	return engine.DismissPeerPrompt(deviceID)
}

func (c *Controller) StartLANShare(ctx context.Context) (code string, expiresAt time.Time, stop func(), err error) {
	engine, ok := c.syncEngine.(peerSync)
	if !ok {
		return "", time.Time{}, nil, domain.ErrInvalidConfig
	}
	// A share outlives the call. syncTask cancels its context on return.
	return engine.StartLANShare(ctx)
}

func (c *Controller) DetectLocalDepGaps(ctx context.Context) []domain.LocalDepGap {
	engine, ok := c.syncEngine.(peerSync)
	if !ok {
		return nil
	}
	return engine.DetectLocalDepGaps(ctx, c.Snapshot().Settings)
}
