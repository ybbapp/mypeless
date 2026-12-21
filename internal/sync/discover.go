package sync

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

const summaryPrefix = "peer-"
const summaryLimit = 4096

var labelPattern = regexp.MustCompile(`^[\pL\pN_ .+:/@-]{1,96}$`)

func publicLabel(value string) string {
	lower := strings.ToLower(value)
	if len(value) > 128 || !labelPattern.MatchString(value) || strings.Contains(value, "://") || strings.HasPrefix(lower, "sk-") || strings.HasPrefix(lower, "bearer ") {
		return ""
	}
	return value
}

func (e *Engine) summary(ctx context.Context) (domain.PeerConfigSummary, error) {
	var peer domain.PeerConfigSummary
	info, err := e.store.SyncInfo(ctx)
	if err != nil {
		return peer, err
	}
	cfg, err := e.store.LoadSettings(ctx)
	if err != nil {
		return peer, err
	}
	scenes, err := e.store.ListScenes(ctx)
	if err != nil {
		return peer, err
	}
	host, _ := os.Hostname()
	peer = domain.PeerConfigSummary{
		DeviceID: info.Device, DeviceName: publicLabel(host),
		OS: runtime.GOOS, Arch: runtime.GOARCH, UpdatedAt: time.Now().UTC(), Transport: domain.PeerICloud,
		STTProvider: publicLabel(string(cfg.STT.Provider)), STTModel: publicLabel(cfg.STT.Model),
		LLMProvider: publicLabel(cfg.LLM.Provider), LLMModel: publicLabel(cfg.LLM.Model),
		FallbackCount: len(cfg.LLM.Fallbacks), SceneCount: len(scenes),
		HasEncryptedSecrets: e.status.CredentialState == domain.CredentialSyncUnlocked || e.status.CredentialState == domain.CredentialSyncNeedsUnlock,
	}
	add := func(name string) {
		if name != "" && !slices.Contains(peer.ProviderNames, name) && len(peer.ProviderNames) < 12 {
			peer.ProviderNames = append(peer.ProviderNames, name)
		}
	}
	add(peer.STTProvider)
	add(peer.LLMProvider)
	for _, fallback := range cfg.LLM.Fallbacks {
		add(publicLabel(fallback.Provider))
	}
	if e.profile != nil {
		files, err := e.profile.SyncableFiles()
		if err != nil {
			return peer, err
		}
		words := stt.ParseVocabularyMarkdown(string(files["vocabulary.md"]))
		peer.VocabCount = len(words.Pinned) + len(words.Learned) + len(words.Corrections)
	}
	return peer, nil
}

// Keep replaceable summaries outside the immutable v1 event log so older readers ignore them.
func (e *Engine) publishSummary(ctx context.Context) error {
	folder, ok := e.cloud.(*FS)
	if !ok {
		return nil
	}
	peer, err := e.summary(ctx)
	if err != nil {
		return err
	}
	root, err := folder.open("v1", false)
	if err != nil {
		return err
	}
	defer root.Close()
	name := summaryPrefix + peer.DeviceID + ".json"
	if prev, err := readSummary(root, name); err == nil {
		peer.UpdatedAt = prev.UpdatedAt
		if reflect.DeepEqual(prev, peer) {
			return nil
		}
		peer.UpdatedAt = time.Now().UTC()
	}
	data, err := json.Marshal(peer)
	if err != nil {
		return err
	}
	temp := "." + uuid.NewString() + ".tmp"
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(temp, name)
}

func readSummary(root *os.Root, name string) (domain.PeerConfigSummary, error) {
	var peer domain.PeerConfigSummary
	info, err := root.Lstat(name)
	if err != nil {
		return peer, err
	}
	if !info.Mode().IsRegular() || info.Size() > summaryLimit {
		return peer, ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return peer, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, summaryLimit+1))
	if err != nil {
		return peer, err
	}
	if len(data) > summaryLimit || json.Unmarshal(data, &peer) != nil || !validID(peer.DeviceID) || name != summaryPrefix+peer.DeviceID+".json" || peer.Transport != domain.PeerICloud || peer.Address != "" {
		return peer, ErrInvalid
	}
	return peer, nil
}

func (e *Engine) cloudPeers(ctx context.Context) ([]domain.PeerConfigSummary, error) {
	path := e.cloud.RootPath()
	if path == "" {
		return nil, nil
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrInvalid
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var peers []domain.PeerConfigSummary
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		name := entry.Name()
		if strings.HasPrefix(name, summaryPrefix) && strings.HasSuffix(name, ".json") {
			if peer, err := readSummary(root, name); err == nil {
				peers = append(peers, peer)
			}
		}
	}
	return peers, nil
}

func (e *Engine) localPath(name string) string {
	if e.store.AudioDir() == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(e.store.AudioDir()), "peer-sync", name)
}

func (e *Engine) DismissPeerPrompt(peerDeviceID string) error {
	if !validID(peerDeviceID) {
		return ErrInvalid
	}
	path := e.localPath("dismiss-" + peerDeviceID)
	if path == "" {
		return ErrUnavailable
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, nil, 0600)
}

func (e *Engine) DiscoverPeerConfigs(ctx context.Context) ([]domain.PeerConfigSummary, error) {
	info, err := e.store.SyncInfo(ctx)
	if err != nil {
		return nil, err
	}
	peers, err := e.cloudPeers(ctx)
	lan := discoverLAN(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(lan) == 0 && err != nil {
		return nil, err
	}
	var found []domain.PeerConfigSummary
	for _, peer := range append(peers, lan...) {
		if peer.DeviceID == info.Device {
			continue
		}
		if _, err := os.Stat(e.localPath("dismiss-" + peer.DeviceID)); err == nil {
			continue
		}
		if peer.Transport == domain.PeerLAN {
			e.peers.Store(peer.DeviceID, peer)
		}
		found = append(found, peer)
	}
	return found, nil
}

func (e *Engine) ReusePeerConfig(ctx context.Context, req domain.PeerReuseRequest) (result domain.PeerReuseResult, err error) {
	if !validID(req.PeerDeviceID) {
		return result, ErrInvalid
	}
	ctx, finish, generation := e.begin(ctx)
	defer finish()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sharing {
		return result, domain.ErrBusy
	}
	info, err := e.store.SyncInfo(ctx)
	if err != nil {
		return result, err
	}
	if info.Device == req.PeerDeviceID {
		return result, ErrInvalid
	}
	var selected Transport
	var lanID string
	switch req.Source {
	case domain.PeerICloud:
		peers, err := e.cloudPeers(ctx)
		if err != nil {
			return result, err
		}
		if !slices.ContainsFunc(peers, func(p domain.PeerConfigSummary) bool { return p.DeviceID == req.PeerDeviceID }) {
			return result, domain.ErrNotFound
		}
		selected = e.cloud
	case domain.PeerLAN:
		cached, ok := e.peers.Load(req.PeerDeviceID)
		if !ok {
			return result, domain.ErrNotFound
		}
		selected, err = pairLAN(ctx, cached.(domain.PeerConfigSummary), req.PairingCode)
		if err != nil {
			return result, err
		}
		lanID = req.PeerDeviceID
	default:
		return result, ErrInvalid
	}
	previous := e.transport
	e.transport = selected
	defer func() {
		if err != nil {
			e.transport = previous
		} else if !req.KeepSynced {
			e.transport = e.cloud
		}
	}()
	if err = e.runLocked(ctx, generation, req.SyncPassphrase, false, true); err != nil {
		return result, err
	}
	if e.settingsGuard != nil {
		e.settingsGuard.Lock()
		defer e.settingsGuard.Unlock()
	}
	cfg, err := e.store.LoadSettings(ctx)
	if err != nil {
		return result, err
	}
	cfg.Sync = domain.SyncSettings{Enabled: req.KeepSynced}
	if req.KeepSynced {
		if client, ok := selected.(*lanClient); ok && e.secrets != nil {
			data, encodeErr := json.Marshal(client.lanTicket)
			if encodeErr != nil {
				return result, encodeErr
			}
			if err = e.secrets.Set(ctx, "sync.lan."+lanID, data); err != nil {
				return result, err
			}
		}
		cfg.Sync.LANPeerID = lanID
	}
	if err = e.store.SaveSettings(ctx, cfg); err != nil {
		return result, err
	}
	e.status.Enabled = req.KeepSynced
	if req.KeepSynced {
		e.status.State = domain.SyncIdle
		e.Wake()
	} else {
		e.status.State = domain.SyncDisabled
	}
	e.publish(ctx, generation, true)
	env := e.env
	if env == nil {
		env = hostProbe{ctx, e.secrets, stt.NewOmniInstaller()}
	}
	return domain.PeerReuseResult{Snapshot: e.status, Settings: cfg, Gaps: DetectLocalDepGaps(cfg, env)}, nil
}
