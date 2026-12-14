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
	rejected := func(id signalMessage, action string) {
		t.Helper()
		offer, err := newSender(t).pc.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		loop.send(t, signalMessage{Type: "ready"})
		msg := id
		msg.Type, msg.SDP = "offer", offer.SDP
		loop.send(t, msg)
		if got := loop.readSignalType(t, "access"); got.Action != action {
			t.Fatalf("access: %v", got)
		}
	}
	connectAs := func(id signalMessage) {
		t.Helper()
		loop.send(t, signalMessage{Type: "ready"})
		loop.negotiateAs(t, newSender(t), id)
		waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool { return state.Connected })
		var found *Device
		for i := range service.PhoneDevices() {
			d := service.PhoneDevices()[i]
			if d.DeviceID == id.DeviceID {
				found = &d
				break
			}
		}
		if found == nil || !found.Connected || found.Status != Approved || found.LastConnected.IsZero() || found.IP == "" {
			t.Fatalf("unexpected device state: %+v", found)
		}
	}
	// Blacklist mode: a new device connects immediately without manual approval.
	connectAs(identity)
	// Same device reloading/reconnecting while the previous peer is still live replaces cleanly without denied.
	connectAs(identity)
	if err := service.KickDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	if loop.readSignalType(t, "access").Action != "kicked" || service.Snapshot().Connected {
		t.Fatal("kick failed")
	}
	connectAs(identity)
	if err := service.BlockDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	loop.readSignalType(t, "access")
	rejected(identity, "denied")
	// A different allowed device still connects, and a blocked device cannot tear down the active peer.
	other := signalMessage{DeviceID: "phone-2", DeviceName: "Backup"}
	connectAs(other)
	rejected(identity, "denied")
	if !service.Snapshot().Connected {
		t.Fatal("blocked device tore down active peer")
	}
	if err := service.KickDevice(other.DeviceID); err != nil {
		t.Fatal(err)
	}
	loop.readSignalType(t, "access")
	restarted := NewService(WithDeviceStore(path))
	defer restarted.Close()
	if restarted.PhoneDevices()[0].Status != Blocked || restarted.ApproveDevice(identity.DeviceID) == nil {
		t.Fatal("block not enforced")
	}
	if err := service.UnblockDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	// Unblocking immediately restores access without a separate approval step.
	connectAs(identity)
	if service.Snapshot().Invite != invite {
		t.Fatal("device operations rotated invite")
	}
	if err := os.WriteFile(path, []byte(`[{"deviceId":"legacy-pending","status":"pending"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	migrated := NewService(WithDeviceStore(path))
	defer migrated.Close()
	if devs := migrated.PhoneDevices(); len(devs) != 1 || devs[0].Status != Approved {
		t.Fatalf("pending entry should auto-upgrade to approved: %+v", devs)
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
