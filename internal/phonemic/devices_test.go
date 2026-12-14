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
	// Default allow: a brand new device connects immediately without manual approval.
	connectAs(identity)
	// Same device reloading/reconnecting while the previous peer is still live replaces cleanly without denied.
	connectAs(identity)
	// Deleting a connected device kicks it and moves it to the hidden blacklist.
	if err := service.RemoveDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	if loop.readSignalType(t, "access").Action != "kicked" || service.Snapshot().Connected {
		t.Fatal("remove did not kick active device")
	}
	restarted := NewService(WithDeviceStore(path))
	defer restarted.Close()
	if restarted.PhoneDevices()[0].Status != Blocked || restarted.ApproveDevice(identity.DeviceID) == nil {
		t.Fatal("hidden blacklist not persisted")
	}
	// A removed device attempting to rejoin must apply (pending) instead of connecting immediately.
	rejected(identity, Pending)
	if service.PhoneDevices()[0].Status != Pending {
		t.Fatalf("expected pending rejoin request, got %+v", service.PhoneDevices()[0])
	}
	// A different new device still connects immediately, and a re-applying device cannot tear it down.
	other := signalMessage{DeviceID: "phone-2", DeviceName: "Backup"}
	connectAs(other)
	rejected(identity, Pending)
	if !service.Snapshot().Connected {
		t.Fatal("pending rejoin request tore down active peer")
	}
	// Another brand new device attempting to connect while a healthy peer is active receives busy (not denied).
	third := signalMessage{DeviceID: "phone-3", DeviceName: "Guest"}
	rejected(third, Busy)
	if !service.Snapshot().Connected {
		t.Fatal("busy rejection tore down active peer")
	}
	// Approving identity while other is connected still returns busy rather than denied when identity tries to preempt.
	if err := service.ApproveDevice(identity.DeviceID); err != nil {
		t.Fatal(err)
	}
	rejected(identity, Busy)
	if !service.Snapshot().Connected {
		t.Fatal("approved device busy rejection tore down active peer")
	}
	// Kicking an active device also puts it into the hidden blacklist so it must apply to rejoin.
	if err := service.KickDevice(other.DeviceID); err != nil {
		t.Fatal(err)
	}
	if loop.readSignalType(t, "access").Action != "kicked" || service.Snapshot().Connected {
		t.Fatal("kick failed")
	}
	rejected(other, Pending)
	// Deleting a pending request hides it back into the hidden blacklist.
	if err := service.RemoveDevice(other.DeviceID); err != nil {
		t.Fatal(err)
	}
	for _, d := range service.PhoneDevices() {
		if d.DeviceID == other.DeviceID && d.Status != Blocked {
			t.Fatalf("removing pending request should hide it as blocked: %+v", d)
		}
	}
	// Now that no active peer occupies the room, approved identity connects immediately.
	connectAs(identity)
	// Hello echoes positive seq back on challenge so clients can ignore stale in-flight challenges.
	loop.send(t, signalMessage{Type: "hello", Seq: 7})
	ch := loop.readSignalType(t, "challenge")
	if ch.Challenge == "" || ch.Seq != 7 {
		t.Fatalf("unexpected sequenced challenge: %+v", ch)
	}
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
