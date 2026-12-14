package pipeline

import (
	"context"
	"reflect"
	"sync"

	"github.com/ybbapp/mypeless/internal/domain"
)

type SyncEngine interface {
	Run(context.Context)
	Wake()
	Observe(sync.Locker, func(domain.SyncSnapshot, bool))
	ChangeCredential(context.Context, string, func() error) error
	TriggerSyncNow(context.Context) error
	SetSyncPassphrase(context.Context, string) error
	UnlockSyncSecrets(context.Context, string) error
	LockSyncSecrets(context.Context) error
}

type Option func(*Controller)

func WithSyncEngine(engine SyncEngine) Option {
	return func(controller *Controller) {
		controller.syncEngine = engine
		if engine != nil {
			controller.snapshot.Sync.Enabled = controller.snapshot.Settings.Sync.Enabled
			engine.Observe(&controller.settingsMu, controller.syncChanged)
		}
	}
}

func (c *Controller) syncChanged(status domain.SyncSnapshot, changed bool) {
	if changed && status.State == domain.SyncRunning {
		ctx := context.Background()
		settings, err := c.deps.Store.LoadSettings(ctx)
		if err == nil {
			previous := c.Snapshot().Settings
			if c.deps.Hotkeys != nil && !reflect.DeepEqual(previous.Hotkeys, settings.Hotkeys) {
				_ = c.deps.Hotkeys.UpdateConfig(ctx, settings.Hotkeys)
			}
			c.mu.Lock()
			if modelEndpoint(previous.LLM) != modelEndpoint(settings.LLM) {
				c.models = modelCache{generation: c.models.generation + 1}
			}
			c.snapshot.Settings = cloneSettings(settings)
			c.mu.Unlock()
		}
	}
	c.mu.Lock()
	if changed {
		c.snapshot.LibraryRevision++
	}
	c.snapshot.Sync = status
	c.publishLocked()
	c.mu.Unlock()
}

func (c *Controller) wakeSync() {
	if c.syncEngine != nil {
		c.syncEngine.Wake()
	}
}
func (c *Controller) changeCredential(ctx context.Context, key string, write func() error) error {
	if c.syncEngine == nil {
		return write()
	}
	return c.syncEngine.ChangeCredential(ctx, key, write)
}
func (c *Controller) SetSyncEnabled(ctx context.Context, enabled bool) error {
	settings := c.Snapshot().Settings
	settings.Sync.Enabled = enabled
	return c.UpdateSettings(ctx, settings)
}
func (c *Controller) TriggerSyncNow(ctx context.Context) error {
	if c.syncEngine == nil {
		return domain.ErrInvalidConfig
	}
	return c.syncEngine.TriggerSyncNow(ctx)
}
func (c *Controller) SetSyncPassphrase(ctx context.Context, pass string) error {
	if c.syncEngine == nil {
		return domain.ErrInvalidConfig
	}
	return c.syncEngine.SetSyncPassphrase(ctx, pass)
}
func (c *Controller) UnlockSyncSecrets(ctx context.Context, pass string) error {
	if c.syncEngine == nil {
		return domain.ErrInvalidConfig
	}
	return c.syncEngine.UnlockSyncSecrets(ctx, pass)
}
func (c *Controller) LockSyncSecrets(ctx context.Context) error {
	if c.syncEngine == nil {
		return domain.ErrInvalidConfig
	}
	return c.syncEngine.LockSyncSecrets(ctx)
}
