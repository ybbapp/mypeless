package sync

import (
	"context"
	"crypto/cipher"
	"encoding/json"
	"reflect"

	"github.com/ybbapp/mypeless/internal/storage"
)

type ProfileSyncStore interface {
	SyncableFiles() (map[string][]byte, error)
	ApplySyncedFile(relPath string, data []byte) error
	DeleteSyncedFile(relPath string) error
}

func WithProfile(profile ProfileSyncStore) Option {
	return func(engine *Engine) { engine.SetProfile(profile) }
}

func (engine *Engine) SetProfile(profile ProfileSyncStore) {
	if engine == nil {
		return
	}
	if value := reflect.ValueOf(profile); value.Kind() == reflect.Pointer && value.IsNil() {
		profile = nil
	}
	engine.mu.Lock()
	engine.profile = profile
	engine.mu.Unlock()
}

func (engine *Engine) syncProfiles(ctx context.Context, packets []envelope, headers map[string]cryptoHeader, boxes map[string]cipher.AEAD, primary cryptoHeader) (bool, error) {
	files, err := engine.profile.SyncableFiles()
	if err != nil {
		return false, err
	}
	joining := len(packets) > 0 || engine.status.PendingDownloads > 0
	_, err = engine.store.SyncProfileSnapshot(ctx, files, joining, func(event storage.Event) (storage.Event, error) {
		plain, err := json.Marshal(event)
		if err != nil {
			return storage.Event{}, err
		}
		wire := storage.Event{Kind: "profile_sealed", Key: "markdown", KeyID: primary.ID, Device: event.Device, Counter: event.Counter, Baseline: event.Baseline}
		wire.Data, err = json.Marshal(boxes[primary.ID].Seal(nil, nil, plain, primary.eventAAD(wire)))
		return wire, err
	})
	if err != nil {
		return false, err
	}
	changed := false
	var problem error
	for _, packet := range packets {
		block := packet.Block
		wire := block.Event
		var ciphertext []byte
		if boxes[wire.KeyID] == nil || json.Unmarshal(wire.Data, &ciphertext) != nil {
			problem = ErrInvalid
			continue
		}
		plain, err := boxes[wire.KeyID].Open(nil, nil, ciphertext, headers[wire.KeyID].eventAAD(wire))
		var event storage.Event
		if err != nil || json.Unmarshal(plain, &event) != nil || event.Stamp() != wire.Stamp() {
			problem = ErrInvalid
			continue
		}
		applied, err := engine.store.ReceiveProfile(ctx, block.Writer, block.Seq, packet.SHA256, event, func(rel string, data []byte, deleted bool) error {
			if deleted {
				return engine.profile.DeleteSyncedFile(rel)
			}
			return engine.profile.ApplySyncedFile(rel, data)
		})
		if err != nil {
			problem = err
		}
		changed = changed || applied
	}
	return changed, problem
}
