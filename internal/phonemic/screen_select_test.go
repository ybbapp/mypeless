package phonemic

import (
	"testing"
	"time"
)

func TestParseControlScreenSelectAndDispatch(t *testing.T) {
	msg, ok := parseControl([]byte(`{"type":"screen-select","x":0.1,"y":0.2,"w":0.4,"h":0.5}`))
	if !ok || msg.Type != "screen-select" {
		t.Fatalf("expected valid screen-select, got ok=%v msg=%+v", ok, msg)
	}
	if msg.SelectX != 0.1 || msg.SelectY != 0.2 || msg.SelectW != 0.4 || msg.SelectH != 0.5 {
		t.Fatalf("unexpected rect values: %+v", msg)
	}

	// Invalid coordinates must be rejected.
	for _, raw := range []string{
		`{"type":"screen-select","x":-0.1,"y":0.2,"w":0.4,"h":0.5}`,
		`{"type":"screen-select","x":0.8,"y":0.2,"w":0.4,"h":0.5}`,
		`{"type":"screen-select","x":0.1,"y":0.2,"w":0,"h":0.5}`,
		`{"type":"screen-select","x":0.1,"y":0.2,"w":0.4}`,
	} {
		if _, ok := parseControl([]byte(raw)); ok {
			t.Fatalf("expected invalid payload to be rejected: %s", raw)
		}
	}

	svc := NewService()
	defer svc.Close()
	got := make(chan [4]float64, 1)
	svc.SetScreenSelectHandler(func(x, y, w, h float64) {
		got <- [4]float64{x, y, w, h}
	})
	if !svc.HandleScreenSelect(0.1, 0.2, 0.3, 0.4) {
		t.Fatal("expected HandleScreenSelect to succeed")
	}
	select {
	case rect := <-got:
		if rect != [4]float64{0.1, 0.2, 0.3, 0.4} {
			t.Fatalf("unexpected rect: %v", rect)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for screen-select callback")
	}
	if svc.HandleScreenSelect(0.5, 0.5, 0.9, 0.2) {
		t.Fatal("expected out-of-bounds rect to be rejected")
	}
}
