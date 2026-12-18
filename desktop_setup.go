package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/cli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

type trialRunner struct{ domain.TrialController }

func (r trialRunner) RunTrial(ctx context.Context, cfg domain.STTConfig, device string, stop <-chan struct{}, preview func([]float32, string)) (string, error) {
	return r.RunTrialPhased(ctx, domain.TrialOptions{Config: cfg, DeviceID: device, ConfirmedTarget: domain.TrialTarget(cfg)}, stop, preview, func() {})
}

func (r trialRunner) RunTrialPhased(ctx context.Context, opts domain.TrialOptions, stop <-chan struct{}, preview func([]float32, string), transcribing func()) (string, error) {
	id, err := r.StartTrial(ctx, opts)
	if err != nil {
		return "", err
	}
	defer r.CancelTrial(context.WithoutCancel(ctx), id)
	states := r.SubscribeTrial(ctx, id)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-stop:
			stop = nil
			if err := r.StopTrial(ctx, id); err != nil {
				return "", err
			}
		case state, ok := <-states:
			if !ok {
				return "", context.Canceled
			}
			switch state.Phase {
			case domain.TrialTranscribing:
				transcribing()
			case domain.TrialResult:
				return state.Text, nil
			case domain.TrialError:
				return "", state.Err
			case domain.TrialListening:
				if preview != nil {
					preview(state.Levels, state.Text)
				}
			}
		}
	}
}

func enableShortcut(ctx context.Context, c *pipeline.Controller) error {
	return c.EditSettings(ctx, func(s *domain.Settings) error { s.GlobalDictation = domain.IntentEnabled; return nil })
}

func shortcutReady(c *pipeline.Controller) bool {
	snap := c.Snapshot()
	return snap.Settings.GlobalDictation == domain.IntentEnabled && len(snap.Settings.Hotkeys.Bindings) > 0 && snap.Permissions.Accessibility == domain.PermissionGranted
}

func retryShortcut(ctx context.Context, c *pipeline.Controller) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !shortcutReady(c) {
		return domain.ErrPermissionRequired
	}
	return c.EnsureHotkeys(ctx, false)
}

func probeShortcut(ctx context.Context, c *pipeline.Controller) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !shortcutReady(c) {
		return false, domain.ErrPermissionRequired
	}
	health := c.HotkeyHealth()
	if health.Active {
		return true, nil
	}
	if health.Failure == domain.TapCreateFailed {
		return false, nil
	}
	if health.Failure != "" {
		return false, health.Failure
	}
	return false, domain.ErrBusy
}

type desktopSetup struct {
	*cli.SetupCoordinator
	ctrl       *pipeline.Controller
	store      *storage.SQLiteStore
	secrets    domain.SecretStore
	manager    *stt.OMLXManager
	executable string
	mu         sync.Mutex
	scenes     []string
	models     []stt.InventoryModel
}

func (d *desktopSetup) refreshResources(ctx context.Context) error {
	scenes, err := d.ctrl.ListScenes(ctx)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(scenes))
	for _, scene := range scenes {
		ids = append(ids, scene.ID)
	}
	models := stt.LocalModels(d.ctrl.Snapshot().Settings)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.scenes, d.models = ids, models
	return nil
}

func (d *desktopSetup) snapshot() domain.SetupSnapshot {
	app := d.ctrl.Snapshot()
	d.mu.Lock()
	inv := stt.LocalInventory{Models: d.models}
	ids := d.scenes
	d.mu.Unlock()
	if healthy, models, known := d.manager.VerifiedOMLX(); known {
		inv.MergeVerifiedModels(healthy, models)
	}
	base := domain.SetupSnapshot{Settings: app.Settings, SceneIDs: ids, ModelCapabilities: map[string]string{}}
	for _, m := range inv.Models {
		base.ModelCapabilities[m.ID] = m.Capability
	}
	// Audio meters and permission notifications must not invalidate a preview.
	data, _ := json.Marshal([]any{base.Settings, ids, base.ModelCapabilities, app.LibraryRevision})
	sum := sha256.Sum256(data)
	base.Revision = binary.BigEndian.Uint64(sum[:]) >> 11
	return base
}

func (d *desktopSetup) SetupPrompt(ctx context.Context, lang domain.Language) (string, error) {
	if d.SetupCoordinator == nil {
		return "", domain.ErrInvalidConfig
	}
	if err := d.refreshResources(ctx); err != nil {
		return "", err
	}
	session, err := d.StartSession()
	if err != nil {
		return "", err
	}
	prompt := agentcli.SetupPrompt(lang, agentcli.ShellQuote(d.executable), session.SessionID)
	if prompt == "" {
		d.Cancel(session.SessionID)
		return "", domain.ErrInvalidConfig
	}
	return prompt, nil
}

func (d *desktopSetup) ConfirmSetup(ctx context.Context, sid, id, sttKey, llmKey string) {
	d.ctrl.RunSetup(func() (domain.Settings, bool) {
		executor := &setupExecutor{desktopSetup: d, keys: map[string]string{"stt": sttKey, "llm": llmKey}}
		d.Confirm(ctx, sid, id, executor)
		return executor.final, executor.finished
	})
}

type setupExecutor struct {
	*desktopSetup
	keys           map[string]string
	id             string
	revision       uint64
	applied, final domain.Settings
	finished       bool
}

func (e *setupExecutor) Apply(ctx context.Context, p domain.SetupPlan, v domain.SetupValues) (uint64, error) {
	if err := e.refreshResources(ctx); err != nil {
		return 0, err
	}
	base := e.snapshot()
	if base.Revision != p.BaseRevision {
		return 0, domain.ErrBusy
	}
	next := base.Settings
	next.STT, next.LLM = v.STT, v.LLM
	next.AutoPolish, next.PolishMinChars, next.DefaultSceneID = v.AutoPolish, v.PolishMinChars, v.DefaultSceneID
	var staged []string
	defer func() {
		if e.id == "" {
			for _, key := range staged {
				_ = e.secrets.Delete(context.WithoutCancel(ctx), key)
			}
		}
	}()
	for _, service := range []string{"stt", "llm"} {
		slot := &next.STT.CredentialKey
		if service == "llm" {
			if p.Tests.LLM == "skipped" {
				continue
			}
			slot = &next.LLM.CredentialKey
		}
		if slices.Contains(p.Dependencies, service+"_key") {
			value := strings.TrimSpace(e.keys[service])
			if value == "" {
				return 0, domain.ErrInvalidConfig
			}
			*slot = "setup." + p.PlanID + "." + service
			if err := e.secrets.Set(ctx, *slot, []byte(value)); err != nil {
				return 0, err
			}
			staged = append(staged, *slot)
		} else if *slot != "" {
			ok, err := e.ctrl.HasCredential(ctx, *slot)
			if err != nil {
				return 0, err
			}
			if !ok {
				return 0, domain.ErrNotFound
			}
		}
	}
	if err := e.store.BeginSetup(ctx, p.PlanID, base.Settings, next); err != nil {
		return 0, err
	}
	e.id, e.applied, e.revision = p.PlanID, next, base.Revision+1
	return e.revision, nil
}

func (e *setupExecutor) Test(ctx context.Context, id string, rev uint64, service string) error {
	current, err := e.store.LoadSettings(ctx)
	if err != nil {
		return err
	}
	if id != e.id || rev != e.revision || !reflect.DeepEqual(current, e.applied) {
		return domain.ErrBusy
	}
	switch service {
	case "stt":
		return e.ctrl.TestSTTConnection(ctx, current.STT)
	case "llm":
		return e.ctrl.TestLLMConnection(ctx, current.LLM)
	default:
		return domain.ErrInvalidConfig
	}
}

func (e *setupExecutor) Finish(ctx context.Context, id string, rev uint64, rollback domain.SetupRollback) error {
	if id != e.id || rev != e.revision {
		return domain.ErrBusy
	}
	next, discard, err := e.store.FinishSetup(ctx, id, rollback)
	if err != nil {
		return err
	}
	e.final, e.finished = next, true
	return deleteSetupKeys(ctx, e.secrets, discard)
}

func deleteSetupKeys(ctx context.Context, secrets domain.SecretStore, keys []string) error {
	var err error
	for _, key := range keys {
		err = errors.Join(err, secrets.Delete(ctx, key))
	}
	return err
}

// A desktop without a CLI listener can still run the rest of onboarding.
func (d *desktopSetup) SubscribeSetup(ctx context.Context) <-chan domain.SetupState {
	if d.SetupCoordinator == nil {
		ch := make(chan domain.SetupState)
		close(ch)
		return ch
	}
	return d.SetupCoordinator.SubscribeSetup(ctx)
}
