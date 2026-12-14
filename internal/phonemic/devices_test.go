package phonemic

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type lockedStore struct{ testSecretStore }

func (lockedStore) Get(context.Context, string) ([]byte, error) { return nil, errors.New("locked") }

func TestKeychainFailureDoesNotReplaceInvite(t *testing.T) {
	store := testSecretStore{}
	service := NewService(WithMachineID(testMachineID), WithSecretStore(lockedStore{store}))
	defer service.Close()
	if service.Connect("") == nil || service.Snapshot().ErrorKey != "phoneMic.secretError" || service.Snapshot().Invite != "" || len(store) != 0 {
		t.Fatal("unreadable keychain must not create a room or secret")
	}
}

func TestDeviceAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	loop := newLoopbackWithKeepalive(t, 25*time.Second, WithDeviceStore(path))
	service := loop.svc
	invite := service.Snapshot().Invite
	identity := signalMessage{DeviceID: "phone-1", DeviceName: "Pocket"}
	rejected := func(action string) {
		t.Helper()
		offer, err := newSender(t).pc.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		loop.send(t, signalMessage{Type: "ready"})
		msg := identity
		msg.Type, msg.SDP = "offer", offer.SDP
		loop.send(t, msg)
		if got := loop.readSignalType(t, "access"); got.Action != action {
			t.Fatalf("access: %v", got)
		}
	}
	rejected(Pending)
	if err := service.ApproveDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	connect := func() {
		loop.send(t, signalMessage{Type: "ready"})
		loop.negotiateAs(t, newSender(t), identity)
		waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool { return state.Connected })
		device := service.PhoneDevices()[0]
		if !device.Connected || device.LastConnected.IsZero() || device.IP == "" {
			t.Fatal(device)
		}
	}
	connect()
	if err := service.KickDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	if loop.readSignalType(t, "access").Action != "kicked" || service.Snapshot().Connected {
		t.Fatal("kick failed")
	}
	connect()
	if err := service.BlockDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	loop.readSignalType(t, "access")
	rejected("denied")
	restarted := NewService(WithDeviceStore(path))
	defer restarted.Close()
	if restarted.PhoneDevices()[0].Status != Blocked || restarted.ApproveDevice(identity.DeviceID) == nil {
		t.Fatal("block not enforced")
	}
	if err := service.UnblockDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	rejected(Pending)
	if service.Snapshot().Invite != invite {
		t.Fatal("device operations rotated invite")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	broken := NewService(WithDeviceStore(path))
	defer broken.Close()
	if broken.Connect(testCode) == nil || broken.Snapshot().ErrorKey != "phoneMic.deviceError" {
		t.Fatal("invalid store failed open")
	}
}

func TestChallengeBindsSignedOffer(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	msg := signalMessage{DeviceID: "one", DeviceName: "Phone", SDP: "offer", PublicKey: base64.StdEncoding.EncodeToString(public)}
	msg.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(signalProtocol+"\nnonce\none\nPhone\noffer")))
	if _, ok := msg.identity("nonce"); !ok {
		t.Fatal("valid signature rejected")
	}
	if _, ok := msg.identity("other"); ok {
		t.Fatal("replay accepted")
	}
	msg.SDP = "changed"
	if _, ok := msg.identity("nonce"); ok {
		t.Fatal("modified offer accepted")
	}
}
