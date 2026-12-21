package pipeline

import (
	"context"
	"slices"

	"github.com/ybbapp/mypeless/internal/domain"
)

func (c *Controller) ProviderPlugins() ([]domain.ProviderPluginManifest, error) {
	return domain.LoadProviderPlugins("")
}

func (c *Controller) ListProviders() []domain.ProviderProfile { return c.Snapshot().Settings.Providers }

func (c *Controller) UpsertProvider(ctx context.Context, p domain.ProviderProfile) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return c.EditSettings(ctx, func(s *domain.Settings) error {
		for i, old := range s.Providers {
			if old.ID == p.ID {
				s.Providers[i] = p
				return nil
			}
		}
		s.Providers = append(s.Providers, p)
		return nil
	})
}

func (c *Controller) DeleteProvider(ctx context.Context, id string) error {
	return c.EditSettings(ctx, func(s *domain.Settings) error {
		for i, p := range s.Providers {
			if p.ID == id {
				s.Providers = slices.Delete(s.Providers, i, i+1)
				return nil
			}
		}
		return domain.ErrNotFound
	})
}

func (c *Controller) TestProvider(ctx context.Context, id, capability string) error {
	if id == "" {
		return domain.ErrInvalidConfig
	}
	switch capability {
	case "llm":
		return c.TestLLMConnection(ctx, domain.LLMConfig{ProviderID: id})
	case "stt":
		return c.TestSTTConnection(ctx, domain.STTConfig{ProviderID: id})
	default:
		return domain.ErrInvalidConfig
	}
}
