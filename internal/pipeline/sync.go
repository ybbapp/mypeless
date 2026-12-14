package pipeline

import (
	"context"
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
			if handler, ok := engine.(interface {
				SetHotkeyHandler(func(context.Context, domain.HotkeyConfig) error)
			}); ok && controller.deps.Hotkeys != nil {
				handler.SetHotkeyHandler(controller.deps.Hotkeys.UpdateConfig)
			}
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
	if !enabled {
		c.resetSyncCycle()
	}
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	if c.deps.Store == nil {
		return domain.ErrInvalidConfig
	}
	settings, err := c.deps.Store.LoadSettings(ctx)
	if err != nil {
		return err
	}
	settings.Sync.Enabled = enabled
	return c.updateSettingsLocked(ctx, settings)
}

func (c *Controller) resetSyncCycle() {
	if engine, ok := c.syncEngine.(interface{ ResetCycle() }); ok {
		engine.ResetCycle()
	}
}

func (c *Controller) checkEndpoints(ctx context.Context, settings domain.Settings) error {
	if store, ok := c.deps.Store.(interface {
		CheckEndpoints(context.Context, domain.Settings) error
	}); ok {
		return store.CheckEndpoints(ctx, settings)
	}
	return nil
}

func (c *Controller) ApproveEndpoints(ctx context.Context, reviewed domain.Settings) error {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	store, ok := c.deps.Store.(interface {
		ApproveEndpoints(context.Context, domain.Settings) error
	})
	if !ok {
		return domain.ErrInvalidConfig
	}
	if err := store.ApproveEndpoints(ctx, reviewed); err != nil {
		return err
	}
	c.mu.Lock()
	c.snapshot.Sync.EndpointPending = false
	c.publishLocked()
	c.mu.Unlock()
	c.wakeSync()
	return nil
}

func (c *Controller) syncTask(ctx context.Context, task func(context.Context) error) error {
	c.lifeMu.Lock()
	if c.stopping || c.lifeCtx.Err() != nil {
		c.lifeMu.Unlock()
		return context.Canceled
	}
	child, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.lifeCtx, cancel)
	c.workersWg.Add(1)
	c.lifeMu.Unlock()
	defer c.workersWg.Done()
	defer stop()
	defer cancel()
	return task(child)
}
func (c *Controller) TriggerSyncNow(ctx context.Context) error {
	if c.syncEngine == nil {
		return domain.ErrInvalidConfig
	}
	return c.syncTask(ctx, c.syncEngine.TriggerSyncNow)
}
func (c *Controller) SetSyncPassphrase(ctx context.Context, pass string) error {
	if c.syncEngine == nil {
		return domain.ErrInvalidConfig
	}
	return c.syncTask(ctx, func(child context.Context) error { return c.syncEngine.SetSyncPassphrase(child, pass) })
}
func (c *Controller) UnlockSyncSecrets(ctx context.Context, pass string) error {
	if c.syncEngine == nil {
		return domain.ErrInvalidConfig
	}
	return c.syncTask(ctx, func(child context.Context) error { return c.syncEngine.UnlockSyncSecrets(child, pass) })
}
func (c *Controller) LockSyncSecrets(ctx context.Context) error {
	if c.syncEngine == nil {
		return domain.ErrInvalidConfig
	}
	return c.syncTask(ctx, c.syncEngine.LockSyncSecrets)
}
