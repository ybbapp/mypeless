package sync

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

type cryptoHeader struct {
	ID    string `json:"key_id"`
	Vault string `json:"vault_id"`
	Salt  []byte `json:"salt"`
	Check []byte `json:"check"`
}

type keyring struct {
	Roots [][]byte
	Keys  map[string][]byte
}

const keyCheck = "mypeless-v1"

func (header cryptoHeader) aad() []byte { return []byte(header.Vault + "\x00" + header.ID) }
func (header cryptoHeader) eventAAD(event storage.Event) []byte {
	return append(header.aad(), []byte("\x00"+event.Key+"\x00"+event.Kind+"\x00"+event.Stamp())...)
}

func (header cryptoHeader) unlock(root []byte, ring *keyring) (cipher.AEAD, error) {
	key := ring.Keys[header.ID]
	if root != nil {
		derived, err := pbkdf2.Key(sha256.New, string(root), header.Salt, 600000, 32)
		if err != nil {
			return nil, err
		}
		key = derived
	}
	if len(key) != 32 {
		return nil, ErrPassphrase
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	if header.Check != nil {
		plain, err := box.Open(nil, nil, header.Check, header.aad())
		if err != nil || string(plain) != keyCheck {
			return nil, ErrPassphrase
		}
	}
	ring.Keys[header.ID] = key
	return box, nil
}

func (engine *Engine) credentialDigest(ctx context.Context, slot string) ([]byte, error) {
	if engine.secrets == nil {
		return nil, ErrUnavailable
	}
	value, err := engine.secrets.Get(ctx, slot)
	if errors.Is(err, domain.ErrNotFound) {
		return []byte{0}, nil
	}
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(value)
	return digest[:], nil
}

func (engine *Engine) reconcileCredentials(ctx context.Context) error {
	intents, err := engine.store.CredentialIntents(ctx)
	if err != nil {
		return err
	}
	for slot, previous := range intents {
		if !storage.CredentialName.MatchString(slot) {
			return ErrInvalid
		}
		current, err := engine.credentialDigest(ctx, slot)
		if err != nil {
			return err
		}
		if err = engine.store.CompleteIntent(ctx, slot, !bytes.Equal(current, previous)); err != nil {
			return err
		}
	}
	return nil
}

func (engine *Engine) credentials(ctx context.Context, info storage.SyncInfo, files []string, vaults map[string]bool, pass string, create bool, status *domain.SyncSnapshot, profiles []envelope, changed *bool) error {
	engine.secretMu.Lock()
	defer engine.secretMu.Unlock()
	if err := engine.reconcileCredentials(ctx); err != nil {
		return err
	}
	headers := map[string]cryptoHeader{}
	for _, path := range files {
		if !strings.HasPrefix(path, cryptoDir) || strings.HasSuffix(path, ".icloud") {
			continue
		}
		raw, err := engine.transport.Read(ctx, path)
		if err != nil {
			return err
		}
		var header cryptoHeader
		if json.Unmarshal(raw, &header) != nil || !validID(header.ID) || path != cryptoDir+header.ID+".json" || !vaults[header.Vault] || len(header.Salt) != 32 || len(header.Check) != 28+len(keyCheck) {
			return ErrInvalid
		}
		headers[header.ID] = header
	}
	changes, err := engine.store.Credentials(ctx)
	if err != nil {
		return err
	}
	candidates, err := engine.store.Candidates(ctx)
	if err != nil {
		return err
	}
	status.CredentialState = domain.CredentialSyncNeedsUnlock
	var problem error
	for _, packet := range profiles {
		if _, ok := headers[packet.Block.Event.KeyID]; !ok {
			problem = ErrDownloading
		}
	}
	for _, candidate := range candidates {
		if _, ok := headers[candidate.KeyID]; !ok {
			problem = ErrDownloading
		}
	}
	for _, change := range changes {
		if change.KeyID != "" && headers[change.KeyID].ID == "" {
			problem = ErrDownloading
		}
	}
	if len(headers) == 0 && problem != nil {
		return problem
	}
	if len(headers) == 0 && !create {
		status.CredentialState = domain.CredentialSyncNotConfigured
		if pass != "" {
			return ErrPassphrase
		}
		return nil
	}
	if engine.secrets == nil {
		return ErrUnavailable
	}
	name := "sync.keyring." + info.Keyring
	var ring keyring
	stored, err := engine.secrets.Get(ctx, name)
	if err == nil {
		if json.Unmarshal(stored, &ring) != nil {
			return ErrInvalid
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if ring.Keys == nil {
		ring.Keys = map[string][]byte{}
	}
	var supplied []byte
	if pass != "" {
		supplied, err = pbkdf2.Key(sha256.New, pass, []byte("mypeless-sync-v1:root"), 600000, 32)
		if err != nil {
			return err
		}
	}
	boxes := map[string]cipher.AEAD{}
	matched := false
	if len(headers) == 0 {
		if len(ring.Keys) > 0 {
			return ErrDownloading
		}
		header := cryptoHeader{ID: uuid.NewString(), Vault: info.Vault, Salt: make([]byte, 32)}
		rand.Read(header.Salt)
		box, err := header.unlock(supplied, &ring)
		if err != nil {
			return err
		}
		header.Check = box.Seal(nil, nil, []byte(keyCheck), header.aad())
		raw, err := json.Marshal(header)
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = engine.transport.Publish(ctx, cryptoDir+header.ID+".json", raw); err != nil {
			return err
		}
		headers[header.ID] = header
		boxes[header.ID] = box
		matched = true
	}
	ids := slices.Sorted(maps.Keys(headers))
	primary := headers[ids[0]]
	for _, id := range ids {
		if err = ctx.Err(); err != nil {
			return err
		}
		if boxes[id] != nil {
			continue
		}
		header := headers[id]
		if supplied != nil {
			if box, verify := header.unlock(supplied, &ring); verify == nil {
				boxes[id] = box
				matched = true
				continue
			}
		}
		if box, verify := header.unlock(nil, &ring); verify == nil {
			boxes[id] = box
			continue
		}
		for _, root := range ring.Roots {
			if box, verify := header.unlock(root, &ring); verify == nil {
				boxes[id] = box
				break
			}
		}
	}
	if supplied != nil && !matched {
		return ErrPassphrase
	}
	if len(boxes) == 0 {
		return problem
	}
	if supplied != nil && !slices.ContainsFunc(ring.Roots, func(root []byte) bool { return bytes.Equal(root, supplied) }) {
		ring.Roots = append(ring.Roots, supplied)
	}
	encoded, err := json.Marshal(ring)
	if err != nil {
		return err
	}
	if !bytes.Equal(encoded, stored) {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = engine.secrets.Set(ctx, name, encoded); err != nil {
			return err
		}
	}
	if len(boxes) == len(headers) && problem == nil {
		status.CredentialState = domain.CredentialSyncUnlocked
	} else if len(boxes) < len(headers) {
		status.LastErrorKey = "sync.additionalPassphrase"
	}
	err = engine.syncSlots(ctx, changes, candidates, headers, boxes, primary, problem)
	if engine.profile != nil && status.CredentialState == domain.CredentialSyncUnlocked {
		applied, profileErr := engine.syncProfiles(ctx, profiles, headers, boxes, primary)
		*changed = *changed || applied
		if err == nil {
			err = profileErr
		}
	}
	return err
}

func (engine *Engine) syncSlots(ctx context.Context, changes map[string]storage.CredentialChange, candidates []storage.Event, headers map[string]cryptoHeader, boxes map[string]cipher.AEAD, primary cryptoHeader, problem error) error {
	var err error
	for _, slot := range []string{"stt.openai", "stt.deepgram", "stt.assemblyai", "stt.aliyun", "stt.volcengine", "llm.api_key"} {
		if err = ctx.Err(); err != nil {
			return err
		}
		change, known := changes[slot]
		if !known {
			existing, lookup := engine.secrets.Get(ctx, slot)
			if lookup != nil && !errors.Is(lookup, domain.ErrNotFound) {
				return lookup
			}
			if len(existing) > 0 {
				if err = engine.store.MarkCredential(ctx, slot); err != nil {
					return err
				}
				change.Dirty = true
			}
		}
		for _, event := range candidates {
			if event.Key != slot || boxes[event.KeyID] == nil {
				continue
			}
			var ciphertext []byte
			if json.Unmarshal(event.Data, &ciphertext) != nil {
				problem = ErrInvalid
				continue
			}
			value, openErr := boxes[event.KeyID].Open(nil, nil, ciphertext, headers[event.KeyID].eventAAD(event))
			if openErr != nil {
				problem = ErrInvalid
				continue
			}
			accept := !change.Dirty && event.Order() > change.Stamp
			if accept {
				if err = ctx.Err(); err != nil {
					return err
				}
				if event.Kind == "secret_delete" {
					err = engine.secrets.Delete(ctx, slot)
				} else {
					err = engine.secrets.Set(ctx, slot, value)
				}
				if err != nil {
					return err
				}
				change.Stamp = event.Order()
				change.KeyID = event.KeyID
			}
			if err = engine.store.ResolveCandidate(ctx, event, accept); err != nil {
				return err
			}
		}
		box := boxes[primary.ID]
		if box == nil || !change.Dirty && (change.KeyID == "" || change.KeyID == primary.ID || boxes[change.KeyID] == nil) {
			continue
		}
		value, lookup := engine.secrets.Get(ctx, slot)
		deleted := errors.Is(lookup, domain.ErrNotFound)
		if lookup != nil && !deleted {
			return lookup
		}
		err = engine.store.FinishCredential(ctx, slot, primary.ID, deleted, func(event storage.Event) (json.RawMessage, error) {
			return json.Marshal(box.Seal(nil, nil, value, primary.eventAAD(event)))
		})
		if err != nil {
			return err
		}
	}
	return problem
}
