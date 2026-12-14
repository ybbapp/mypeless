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

func (s *Service) ApproveDevice(id string) error { return s.changeDevice(id, Approved) }
func (s *Service) BlockDevice(id string) error   { return s.changeDevice(id, Blocked) }
func (s *Service) UnblockDevice(id string) error { return s.changeDevice(id, Pending) }
func (s *Service) KickDevice(id string) error    { return s.changeDevice(id, "") }

func (s *Service) changeDevice(id, status string) error {
	var detached *peer
	defer func() { s.closePeer(detached) }()
	s.mu.Lock()
	defer s.mu.Unlock()
	device := s.access.find(id)
	if device == nil || status == Approved && device.Status != Pending || status == Pending && device.Status != Blocked {
		return errDevice
	}
	room := s.room
	active := room != nil && room.peer != nil && room.peer.deviceID == id
	if status == "" && !active {
		return errDisconnected
	}
	if status != "" {
		next := *device
		next.Status = status
		if err := s.access.save(next); err != nil {
			return err
		}
	}
	if active && (status == "" || status == Blocked) {
		detached = s.detachPeerLocked(room, true)
		sendLatest(room.kicks, detached)
	}
	s.notifyLocked()
	return nil
}

func (msg signalMessage) identity(challenge string) (Device, bool) {
	if msg.DeviceID == "" && msg.DeviceName == "" && msg.PublicKey == "" && msg.Signature == "" && challenge == "" {
		return Device{DeviceID: LegacyID, Status: Approved}, true
	}
	if !validDeviceID.MatchString(msg.DeviceID) || len(msg.DeviceName) > 256 || strings.ContainsAny(msg.DeviceName, "\r\n\x00") {
		return Device{}, false
	}
	if msg.PublicKey != "" || msg.Signature != "" || challenge != "" {
		key, keyErr := base64.StdEncoding.DecodeString(msg.PublicKey)
		signature, sigErr := base64.StdEncoding.DecodeString(msg.Signature)
		payload := strings.Join([]string{signalProtocol, challenge, msg.DeviceID, msg.DeviceName, msg.SDP}, "\n")
		if challenge == "" || keyErr != nil || sigErr != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, []byte(payload), signature) {
			return Device{}, false
		}
	}
	return Device{DeviceID: msg.DeviceID, DeviceName: strings.TrimSpace(msg.DeviceName), PublicKey: msg.PublicKey, Status: Pending}, true
}

func (s *Service) admit(room *pairing, current *peer, device Device) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room != room || room.peer != current || current == nil || current.deviceID != "" && current.deviceID != device.DeviceID {
		return "denied"
	}
	if known := s.access.find(device.DeviceID); known != nil {
		if known.PublicKey != device.PublicKey || known.Status == Blocked {
			return "denied"
		}
		device = *known
	} else {
		if device.DeviceID == LegacyID && len(s.access.list) != 0 {
			device.Status = Pending
		}
		if len(s.access.list) >= 256 || s.access.save(device) != nil {
			s.state.ErrorKey = "phoneMic.deviceError"
			s.notifyLocked()
			return "denied"
		}
		s.notifyLocked()
	}
	if device.Status == Approved {
		current.deviceID = device.DeviceID
	}
	return device.Status
}
