package phonemic

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	Approved = "approved"
	Pending  = "pending"
	Blocked  = "blocked"
	Busy     = "busy"
	LegacyID = "@legacy"
)

type Device struct {
	DeviceID      string    `json:"deviceId"`
	DeviceName    string    `json:"deviceName,omitempty"`
	PublicKey     string    `json:"publicKey,omitempty"`
	Status        string    `json:"status"`
	LastConnected time.Time `json:"lastConnected"`
	IP            string    `json:"ip,omitempty"`
	Connected     bool      `json:"-"`
}

type deviceStore struct {
	path    string
	list    []Device
	loadErr error
}

var validDeviceID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var errDevice = errors.New("invalid phone device or access state")

func WithDeviceStore(path string) Option {
	return func(service *Service) {
		store := &service.access
		store.path = path
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		var list []Device
		if err != nil || json.Unmarshal(data, &list) != nil || list == nil {
			store.loadErr = errDevice
			return
		}
		for _, device := range list {
			if (device.DeviceID != LegacyID && !validDeviceID.MatchString(device.DeviceID)) ||
				(device.Status != Approved && device.Status != Pending && device.Status != Blocked) || store.find(device.DeviceID) != nil {
				store.loadErr = errDevice
				return
			}
			store.list = append(store.list, device)
		}
	}
}

func (store *deviceStore) find(id string) *Device {
	for index := range store.list {
		if store.list[index].DeviceID == id {
			return &store.list[index]
		}
	}
	return nil
}

func (store *deviceStore) save(device Device) error {
	if store.loadErr != nil {
		return store.loadErr
	}
	next := deviceStore{list: slices.Clone(store.list)}
	if existing := next.find(device.DeviceID); existing != nil {
		*existing = device
	} else {
		next.list = append(next.list, device)
	}
	if store.path != "" {
		file, err := os.CreateTemp(filepath.Dir(store.path), ".phone-devices-*")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		err = json.NewEncoder(file).Encode(next.list)
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
		if err = os.Rename(file.Name(), store.path); err != nil {
			return err
		}
	}
	store.list = next.list
	return nil
}

func (s *Service) PhoneDevices() []Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := slices.Clone(s.access.list)
	for index := range list {
		list[index].Connected = s.state.Connected && s.room != nil && s.room.peer != nil && s.room.peer.deviceID == list[index].DeviceID
	}
	return list
}

func (s *Service) ApproveDevice(id string) error { return s.changeDevice(id, Approved, Pending, false) }
func (s *Service) RemoveDevice(id string) error  { return s.changeDevice(id, Blocked, "", false) }
func (s *Service) BlockDevice(id string) error   { return s.RemoveDevice(id) }
func (s *Service) UnblockDevice(id string) error { return s.changeDevice(id, Approved, Blocked, false) }
func (s *Service) KickDevice(id string) error    { return s.changeDevice(id, Blocked, "", true) }

func (s *Service) changeDevice(id, status, requiredFrom string, requireActive bool) error {
	var detached *peer
	defer func() { s.closePeer(detached) }()
	s.mu.Lock()
	defer s.mu.Unlock()
	device := s.access.find(id)
	if device == nil || (requiredFrom != "" && device.Status != requiredFrom) {
		return errDevice
	}
	room := s.room
	active := room != nil && room.peer != nil && room.peer.deviceID == id
	if requireActive && !active {
		return errDisconnected
	}
	if status != "" {
		next := *device
		next.Status = status
		if err := s.access.save(next); err != nil {
			return err
		}
	}
	if active && status == Blocked {
		detached = s.detachPeerLocked(room, true)
		sendLatest(room.kicks, detached)
	}
	s.notifyLocked()
	return nil
}

func (msg signalMessage) identity(challenge string) (Device, bool) {
	device, reason := msg.verifyIdentity(challenge)
	return device, reason == ""
}

func (msg signalMessage) verifyIdentity(challenge string) (Device, string) {
	if msg.DeviceID == "" && msg.DeviceName == "" && msg.PublicKey == "" && msg.Signature == "" && challenge == "" {
		return Device{DeviceID: LegacyID, Status: Approved}, ""
	}
	if !validDeviceID.MatchString(msg.DeviceID) || len(msg.DeviceName) > 256 || strings.ContainsAny(msg.DeviceName, "\r\n\x00") {
		return Device{}, "invalid device identity"
	}
	if msg.PublicKey != "" || msg.Signature != "" || challenge != "" {
		if challenge == "" {
			return Device{}, "missing challenge"
		}
		if msg.PublicKey == "" || msg.Signature == "" {
			return Device{}, "missing publicKey or signature"
		}
		key, keyErr := base64.StdEncoding.DecodeString(msg.PublicKey)
		signature, sigErr := base64.StdEncoding.DecodeString(msg.Signature)
		payload := strings.Join([]string{signalProtocol, challenge, msg.DeviceID, msg.DeviceName, msg.SDP}, "\n")
		if keyErr != nil || len(key) != ed25519.PublicKeySize {
			return Device{}, "invalid publicKey"
		}
		if sigErr != nil || !ed25519.Verify(key, []byte(payload), signature) {
			return Device{}, "signature verification failed"
		}
	}
	return Device{DeviceID: msg.DeviceID, DeviceName: strings.TrimSpace(msg.DeviceName), PublicKey: msg.PublicKey, Status: Approved}, ""
}

func (s *Service) checkDeviceAccess(room *pairing, current *peer, device Device, needsReplace bool) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room != room || room.peer != current {
		return "denied", "room or peer state changed"
	}
	if known := s.access.find(device.DeviceID); known != nil {
		if known.PublicKey != "" && known.PublicKey != device.PublicKey {
			return "denied", "public key mismatch"
		}
		if known.Status == Blocked || known.Status == Pending {
			updated := *known
			changed := updated.Status != Pending
			updated.Status = Pending
			if updated.PublicKey == "" && device.PublicKey != "" {
				updated.PublicKey = device.PublicKey
				changed = true
			}
			if device.DeviceName != "" && device.DeviceName != updated.DeviceName {
				updated.DeviceName = device.DeviceName
				changed = true
			}
			if changed {
				if s.access.save(updated) != nil {
					s.state.ErrorKey = "phoneMic.deviceError"
					s.notifyLocked()
					return "denied", "device store save failed"
				}
				s.notifyLocked()
			}
			return Pending, "device pending approval"
		}
		if current != nil && needsReplace && s.healthyPeerLocked(room, current) &&
			current.deviceID != "" && current.deviceID != LegacyID && current.deviceID != device.DeviceID {
			return Busy, "another healthy device is connected"
		}
		updated := *known
		changed := false
		if updated.PublicKey == "" && device.PublicKey != "" {
			updated.PublicKey = device.PublicKey
			changed = true
		}
		if device.DeviceName != "" && device.DeviceName != updated.DeviceName {
			updated.DeviceName = device.DeviceName
			changed = true
		}
		if changed {
			if s.access.save(updated) != nil {
				s.state.ErrorKey = "phoneMic.deviceError"
				s.notifyLocked()
				return "denied", "device store save failed"
			}
			s.notifyLocked()
		}
		return Approved, ""
	}
	if current != nil && needsReplace && s.healthyPeerLocked(room, current) &&
		current.deviceID != "" && current.deviceID != LegacyID && current.deviceID != device.DeviceID {
		return Busy, "another healthy device is connected"
	}
	device.Status = Approved
	if len(s.access.list) >= 256 {
		s.state.ErrorKey = "phoneMic.deviceError"
		s.notifyLocked()
		return "denied", "device limit reached"
	}
	if s.access.save(device) != nil {
		s.state.ErrorKey = "phoneMic.deviceError"
		s.notifyLocked()
		return "denied", "device store save failed"
	}
	s.notifyLocked()
	return Approved, ""
}

func (s *Service) bindPeerDevice(room *pairing, current *peer, deviceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room != room || room.peer != current || current == nil {
		return false
	}
	if known := s.access.find(deviceID); known == nil || known.Status != Approved {
		return false
	}
	current.deviceID = deviceID
	return true
}
