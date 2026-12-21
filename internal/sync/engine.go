package sync

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

type Engine struct {
	cloud         Transport
	env           domain.LocalEnvProbe
	peers         sync.Map
	sharing       bool
	profile       ProfileSyncStore
	cycleMu       sync.Mutex
	cycle         context.Context
	cancel        context.CancelFunc
	generation    uint64
	hotkeys       func(context.Context, domain.HotkeyConfig) error
	store         *storage.SQLiteStore
	transport     Transport
	secrets       domain.SecretStore
	mu, secretMu  sync.Mutex
	status        domain.SyncSnapshot
	latest        atomic.Value
	wake          chan struct{}
	notify        func(domain.SyncSnapshot, bool)
	settingsGuard sync.Locker
}

type Option func(*Engine)

func NewEngine(store *storage.SQLiteStore, transport Transport, secrets domain.SecretStore, options ...Option) *Engine {
	engine := &Engine{store: store, cloud: transport, transport: transport, secrets: secrets, wake: make(chan struct{}, 1)}
	for _, option := range options {
		if option != nil {
			option(engine)
		}
	}
	engine.ResetCycle()
	return engine
}
func (engine *Engine) SetHotkeyHandler(fn func(context.Context, domain.HotkeyConfig) error) {
	engine.hotkeys = fn
}
func (engine *Engine) ResetCycle() {
	engine.cycleMu.Lock()
	defer engine.cycleMu.Unlock()
	if engine.cancel != nil {
		engine.cancel()
	}
	engine.generation++
	engine.cycle, engine.cancel = context.WithCancel(context.Background())
}
func (engine *Engine) begin(parent context.Context) (context.Context, func(), uint64) {
	engine.cycleMu.Lock()
	defer engine.cycleMu.Unlock()
	ctx, cancel := context.WithCancel(engine.cycle)
	stop := context.AfterFunc(parent, cancel)
	if parent.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }, engine.generation
}
func (engine *Engine) Observe(guard sync.Locker, fn func(domain.SyncSnapshot, bool)) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	engine.notify = fn
	engine.settingsGuard = guard
}
func (engine *Engine) Snapshot() domain.SyncSnapshot {
	status, _ := engine.latest.Load().(domain.SyncSnapshot)
	return status
}
func (engine *Engine) Wake() {
	select {
	case engine.wake <- struct{}{}:
	default:
	}
}
func (engine *Engine) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-engine.wake:
			timer.Reset(500 * time.Millisecond)
		case <-timer.C:
			_ = engine.TriggerSyncNow(ctx)
		case <-ticker.C:
			_ = engine.TriggerSyncNow(ctx)
		}
	}
}
func (engine *Engine) TriggerSyncNow(ctx context.Context) error { return engine.run(ctx, "", false) }
func (engine *Engine) SetSyncPassphrase(ctx context.Context, pass string) error {
	if strings.TrimSpace(pass) == "" {
		return ErrPassphrase
	}
	return engine.run(ctx, pass, true)
}
func (engine *Engine) UnlockSyncSecrets(ctx context.Context, pass string) error {
	if pass == "" {
		return ErrPassphrase
	}
	return engine.run(ctx, pass, false)
}
func (engine *Engine) LockSyncSecrets(ctx context.Context) error {
	ctx, finish, generation := engine.begin(ctx)
	defer finish()
	engine.mu.Lock()
	defer engine.mu.Unlock()
	info, err := engine.store.SyncInfo(ctx)
	if err != nil {
		return err
	}
	if engine.secrets == nil {
		return ErrUnavailable
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = engine.secrets.Delete(ctx, "sync.keyring."+info.Keyring); err != nil {
		return err
	}
	engine.status.CredentialState = domain.CredentialSyncNeedsUnlock
	engine.publish(ctx, generation, false)
	return nil
}

func (engine *Engine) ChangeCredential(ctx context.Context, key string, write func() error) error {
	if !storage.CredentialName.MatchString(key) {
		return write()
	}
	engine.secretMu.Lock()
	defer engine.secretMu.Unlock()
	previous, err := engine.credentialDigest(ctx, key)
	if err != nil {
		return err
	}
	if err = engine.store.BeginCredential(ctx, key, previous); err != nil {
		return err
	}
	defer engine.Wake()
	if err := write(); err != nil {
		return err
	}
	return engine.store.CompleteIntent(ctx, key, true)
}

func (engine *Engine) publish(ctx context.Context, generation uint64, changed bool) {
	engine.cycleMu.Lock()
	defer engine.cycleMu.Unlock()
	if generation != engine.generation || ctx.Err() != nil {
		return
	}
	engine.latest.Store(engine.status)
	if engine.notify != nil {
		engine.notify(engine.status, changed)
	}
}

func (engine *Engine) run(ctx context.Context, pass string, create bool) (err error) {
	ctx, finish, generation := engine.begin(ctx)
	defer finish()
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.runLocked(ctx, generation, pass, create, false)
}

func (engine *Engine) runLocked(ctx context.Context, generation uint64, pass string, create, reuse bool) (err error) {
	settings, err := engine.store.LoadSettings(ctx)
	if err != nil {
		return err
	}
	status := &engine.status
	initial, err := engine.store.SyncInfo(ctx)
	if err != nil {
		return err
	}
	status.Joined = initial.Vault != ""
	status.EndpointPending = errors.Is(engine.store.CheckEndpoints(ctx, settings), domain.ErrEndpointApprovalRequired)
	status.Enabled = settings.Sync.Enabled
	status.LastErrorKey = ""
	status.PendingDownloads = 0
	localShare := engine.sharing && engine.transport != engine.cloud
	if !settings.Sync.Enabled && !reuse && !localShare {
		status.State = domain.SyncDisabled
		engine.publish(ctx, generation, false)
		if pass != "" {
			return ErrUnavailable
		}
		return nil
	}
	status.State = domain.SyncRunning
	status.RootPath = engine.transport.RootPath()
	engine.publish(ctx, generation, false)
	changed := false
	defer func() {
		if ctx.Err() != nil {
			return
		}
		if info, lookup := engine.store.SyncInfo(ctx); lookup == nil {
			status.PendingUploads = info.Pending
			status.Joined = info.Vault != ""
			if info.Rejected && err == nil {
				err = ErrInvalid
			}
		}
		if current, lookup := engine.store.LoadSettings(ctx); lookup == nil {
			status.EndpointPending = errors.Is(engine.store.CheckEndpoints(ctx, current), domain.ErrEndpointApprovalRequired)
		}
		switch {
		case !status.Enabled:
			status.State = domain.SyncDisabled
		case err == nil:
			status.State = domain.SyncIdle
			status.LastSyncAt = time.Now()
		case errors.Is(err, ErrDownloading):
			status.State = domain.SyncDownloading
			status.PendingDownloads = max(1, status.PendingDownloads)
			status.LastErrorKey = "sync.downloading"
		case errors.Is(err, ErrPassphrase):
			status.State = domain.SyncError
			status.LastErrorKey = "sync.passphraseIncorrect"
		case errors.Is(err, domain.ErrSyncDownloadFailed):
			status.State = domain.SyncError
			status.LastErrorKey = "sync.downloadFailed"
		case errors.Is(err, ErrInvalid), errors.Is(err, domain.ErrInvalidConfig):
			status.State = domain.SyncError
			status.LastErrorKey = "sync.invalidData"
		default:
			status.State = domain.SyncUnavailable
			status.LastErrorKey = "sync.unavailable"
		}
		engine.publish(ctx, generation, changed)
	}()
	if !reuse && settings.Sync.LANPeerID != "" {
		if _, ok := engine.transport.(*lanClient); !ok {
			if err = engine.resumeLAN(ctx, settings.Sync.LANPeerID); err != nil {
				return err
			}
			status.RootPath = engine.transport.RootPath()
		}
	}
	files, err := engine.transport.List(ctx)
	if err != nil {
		return err
	}
	for _, path := range files {
		if strings.HasSuffix(path, ".icloud") {
			status.PendingDownloads++
		}
	}
	info, err := engine.store.SyncInfo(ctx)
	if err != nil {
		return err
	}
	vaults := map[string]bool{}
	canonical := ""
	for _, path := range files {
		if !strings.HasPrefix(path, vaultDir) || strings.HasSuffix(path, ".icloud") {
			continue
		}
		raw, readErr := engine.transport.Read(ctx, path)
		if readErr != nil {
			return readErr
		}
		var manifest struct {
			VaultID string `json:"vault_id"`
		}
		if json.Unmarshal(raw, &manifest) != nil || !validID(manifest.VaultID) || path != vaultDir+manifest.VaultID+".json" {
			return ErrInvalid
		}
		vaults[manifest.VaultID] = true
		if canonical == "" || manifest.VaultID < canonical {
			canonical = manifest.VaultID
		}
	}
	if canonical == "" && reuse {
		return ErrUnavailable
	}
	_, pullingLAN := engine.transport.(*lanClient)
	if canonical == "" || !pullingLAN && info.Vault != "" && !vaults[info.Vault] {
		if status.PendingDownloads > 0 {
			return ErrDownloading
		}
		if len(files) > 0 || info.Vault != "" {
			return ErrUnavailable
		}
		canonical = uuid.NewString()
		vaults[canonical] = true
		raw, err := json.Marshal(map[string]string{"vault_id": canonical})
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = engine.transport.Publish(ctx, vaultDir+canonical+".json", raw); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// A read-only LAN pull must not rotate an existing local writer into another vault.
	if !pullingLAN || info.Vault == "" {
		if err = engine.store.Join(ctx, canonical); err != nil {
			return err
		}
	}
	info, err = engine.store.SyncInfo(ctx)
	if err != nil {
		return err
	}
	status.Joined = true
	peers := map[string]bool{}
	var profiles []envelope
	var firstErr error
	for _, path := range files {
		if err = ctx.Err(); err != nil {
			return err
		}
		if strings.HasPrefix(path, vaultDir) || strings.HasPrefix(path, cryptoDir) || strings.HasSuffix(path, ".icloud") {
			continue
		}
		parts := filename.FindStringSubmatch(path)
		if parts == nil || parts[2] != parts[3] {
			firstErr = ErrInvalid
			continue
		}
		device := parts[1]
		if device != info.Device {
			peers[device] = true
		}
		seq, parseErr := strconv.ParseInt(parts[2], 10, 64)
		if parseErr != nil {
			return ErrInvalid
		}
		seen, lookup := engine.store.Seen(ctx, device, seq, parts[4])
		if lookup != nil {
			return lookup
		}
		if seen {
			continue
		}
		data, readErr := engine.transport.Read(ctx, path)
		if readErr != nil {
			firstErr = readErr
			continue
		}
		packet, decodeErr := decode(path, "", data)
		if decodeErr != nil {
			firstErr = decodeErr
			continue
		}
		if !vaults[packet.Block.Vault] {
			firstErr = ErrDownloading
			continue
		}
		if device == info.Device {
			pending, event, lookup := engine.store.NextEvent(ctx)
			if lookup != nil {
				return lookup
			}
			hash, lookup := digest(Block{1, info.Vault, device, pending, event})
			if lookup != nil {
				return lookup
			}
			if seq == pending && hash == packet.SHA256 {
				if _, err = engine.store.Receive(ctx, device, seq, hash, event, true); err != nil {
					return err
				}
				continue
			}
			if err = engine.store.RotateWriter(ctx); err != nil {
				return err
			}
			info, err = engine.store.SyncInfo(ctx)
			if err != nil {
				return err
			}
		}
		if packet.Block.Event.Kind == "profile_sealed" {
			if engine.profile != nil {
				profiles = append(profiles, packet)
			}
			continue
		}
		applied, applyErr := engine.receive(ctx, generation, packet)
		if applyErr != nil {
			firstErr = applyErr
			continue
		}
		changed = changed || applied
	}
	status.PeerDeviceCount = len(peers)
	if changed {
		current, lookup := engine.store.LoadSettings(ctx)
		if lookup != nil {
			return lookup
		}
		if _, err = engine.store.PruneHistory(ctx, current.History); err != nil {
			return err
		}
	}
	if status.PendingDownloads > 0 && firstErr == nil {
		firstErr = ErrDownloading
	}
	if firstErr == nil || !create {
		if err = engine.credentials(ctx, info, files, vaults, pass, create, status, profiles, &changed); err != nil {
			firstErr = err
		}
	}
	if client, lan := engine.transport.(*lanClient); lan {
		if firstErr == nil && engine.profile != nil && status.CredentialState == domain.CredentialSyncNotConfigured {
			applied, pullErr := client.pullVocabulary(ctx, engine.profile)
			changed = changed || applied
			return pullErr
		}
		return firstErr
	}
	if reuse {
		return firstErr
	}
	for {
		more, lookup := engine.store.PublishNext(ctx, func(seq int64, event storage.Event) error {
			if strings.HasPrefix(event.Kind, "profile_") && event.Kind != "profile_sealed" {
				return ErrInvalid
			}
			current, lookup := engine.store.LoadSettings(ctx)
			if lookup != nil {
				return lookup
			}
			if !current.Sync.Enabled && !localShare {
				status.Enabled = false
				return nil
			}
			block := Block{1, info.Vault, info.Device, seq, event}
			hash, data, encodeErr := encode(block)
			if encodeErr != nil {
				return encodeErr
			}
			if err = ctx.Err(); err != nil {
				return err
			}
			if err = engine.transport.Publish(ctx, block.path(hash), data); err != nil {
				return err
			}
			if _, err = engine.store.Receive(ctx, info.Device, seq, hash, event, true); err != nil {
				return err
			}
			return nil
		})
		if lookup != nil {
			return lookup
		}
		if !more || !status.Enabled && !localShare {
			break
		}
	}
	if folder, ok := engine.transport.(*FS); ok && firstErr == nil && status.Enabled && folder == engine.cloud {
		firstErr = engine.publishSummary(ctx)
	}
	return firstErr
}

func (engine *Engine) receive(ctx context.Context, generation uint64, packet envelope) (bool, error) {
	block := packet.Block
	guarded := engine.settingsGuard != nil && block.Event.Kind == "setting"
	if guarded {
		engine.settingsGuard.Lock()
		defer engine.settingsGuard.Unlock()
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var previous domain.Settings
	if block.Event.Key == "bindings" && engine.hotkeys != nil {
		var err error
		previous, err = engine.store.LoadSettings(ctx)
		if err != nil {
			return false, err
		}
	}
	updated := false
	changed, err := engine.store.Receive(ctx, block.Writer, block.Seq, packet.SHA256, block.Event, false, func(config domain.HotkeyConfig) error {
		if engine.hotkeys == nil {
			return nil
		}
		if err := engine.hotkeys(ctx, config); err != nil {
			return ErrInvalid
		}
		updated = true
		return nil
	})
	if err != nil && updated {
		_ = engine.hotkeys(context.Background(), previous.Hotkeys)
	}
	if guarded && changed {
		engine.publish(ctx, generation, true)
		return false, nil
	}
	return changed, err
}
