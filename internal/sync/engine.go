package sync

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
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

func NewEngine(store *storage.SQLiteStore, transport Transport, secrets domain.SecretStore) *Engine {
	return &Engine{store: store, transport: transport, secrets: secrets, wake: make(chan struct{}, 1)}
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
	engine.mu.Lock()
	defer engine.mu.Unlock()
	info, err := engine.store.SyncInfo(ctx)
	if err != nil {
		return err
	}
	if engine.secrets == nil {
		return ErrUnavailable
	}
	if err = engine.secrets.Delete(ctx, "sync.vault_key."+info.Vault); err != nil {
		return err
	}
	engine.status.CredentialState = domain.CredentialSyncNeedsUnlock
	engine.publish(false)
	return nil
}

func (engine *Engine) ChangeCredential(ctx context.Context, key string, write func() error) error {
	engine.secretMu.Lock()
	defer engine.secretMu.Unlock()
	if err := write(); err != nil {
		return err
	}
	if err := engine.store.MarkCredential(ctx, key); err != nil {
		return err
	}
	engine.Wake()
	return nil
}

func (engine *Engine) publish(changed bool) {
	engine.latest.Store(engine.status)
	if engine.notify != nil {
		engine.notify(engine.status, changed)
	}
}

func (engine *Engine) run(ctx context.Context, pass string, create bool) (err error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	settings, err := engine.store.LoadSettings(ctx)
	if err != nil {
		return err
	}
	status := &engine.status
	status.Enabled = settings.Sync.Enabled
	status.LastErrorKey = ""
	status.PendingDownloads = 0
	if !settings.Sync.Enabled {
		status.State = domain.SyncDisabled
		engine.publish(false)
		if pass != "" {
			return ErrUnavailable
		}
		return nil
	}
	status.State = domain.SyncRunning
	status.RootPath = engine.transport.RootPath()
	engine.publish(false)
	changed := false
	defer func() {
		if info, lookup := engine.store.SyncInfo(ctx); lookup == nil {
			status.PendingUploads = info.Pending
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
		case errors.Is(err, ErrInvalid):
			status.State = domain.SyncError
			status.LastErrorKey = "sync.invalidData"
		default:
			status.State = domain.SyncUnavailable
			status.LastErrorKey = "sync.unavailable"
		}
		engine.publish(changed)
	}()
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
	raw, err := engine.transport.Read(ctx, vaultFile)
	var manifest struct {
		VaultID string `json:"vault_id"`
	}
	if errors.Is(err, fs.ErrNotExist) {
		if status.PendingDownloads > 0 {
			return ErrDownloading
		}
		if len(files) > 0 || info.Vault != "" {
			return ErrUnavailable
		}
		manifest.VaultID = uuid.NewString()
		raw, err = json.Marshal(manifest)
		if err != nil {
			return err
		}
		if err = engine.transport.Publish(ctx, vaultFile, raw); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if json.Unmarshal(raw, &manifest) != nil || !validID(manifest.VaultID) {
		return ErrInvalid
	}
	if err = engine.store.Join(ctx, manifest.VaultID); err != nil {
		return err
	}
	info.Vault = manifest.VaultID
	peers := map[string]bool{}
	var firstErr error
	for _, path := range files {
		if path == vaultFile || path == cryptoFile || strings.HasSuffix(path, ".icloud") {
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
		packet, decodeErr := decode(path, info.Vault, data)
		if decodeErr != nil {
			firstErr = decodeErr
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
		applied, applyErr := engine.receive(ctx, packet)
		if applyErr != nil {
			firstErr = applyErr
			continue
		}
		changed = changed || applied
	}
	status.PeerDeviceCount = len(peers)
	if status.PendingDownloads > 0 && firstErr == nil {
		firstErr = ErrDownloading
	}
	if status.PendingDownloads == 0 || !create {
		if err = engine.credentials(ctx, info.Vault, pass, create, status); err != nil {
			firstErr = err
		}
	}
	for {
		seq, event, lookup := engine.store.NextEvent(ctx)
		if lookup != nil {
			return lookup
		}
		if seq == 0 {
			break
		}
		current, lookup := engine.store.LoadSettings(ctx)
		if lookup != nil {
			return lookup
		}
		if !current.Sync.Enabled {
			status.Enabled = false
			return nil
		}
		block := Block{1, info.Vault, info.Device, seq, event}
		hash, data, encodeErr := encode(block)
		if encodeErr != nil {
			return encodeErr
		}
		if err = engine.transport.Publish(ctx, block.path(hash), data); err != nil {
			return err
		}
		if _, err = engine.store.Receive(ctx, info.Device, seq, hash, event, true); err != nil {
			return err
		}
	}
	return firstErr
}

func (engine *Engine) receive(ctx context.Context, packet envelope) (bool, error) {
	block := packet.Block
	guarded := engine.settingsGuard != nil && block.Event.Kind == "setting"
	if guarded {
		engine.settingsGuard.Lock()
		defer engine.settingsGuard.Unlock()
	}
	changed, err := engine.store.Receive(ctx, block.Writer, block.Seq, packet.SHA256, block.Event, false)
	if guarded && changed {
		engine.publish(true)
		return false, nil
	}
	return changed, err
}
