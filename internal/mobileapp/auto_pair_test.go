package mobileapp

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAutoPair(t *testing.T) {
	const code = "0123456789abcdef0123456789abcdef"
	remote := &app{link: ui.NewSignal("")}
	calls := 0
	input := func(raw string, want int) {
		t.Helper()
		remote.link.Set(raw)
		remote.autoPair(func() { calls++ })
		if calls != want {
			t.Fatalf("%q: got %d calls, want %d", raw, calls, want)
		}
	}
	input(code[:31], 0)
	input(code, 1)
	input(" "+code, 1)
	remote.connecting = true
	input("https://example.com/m#"+code, 1)
	remote.connecting = false
	input("https://example.com/m#"+code, 2)
	remote.reconnecting = true
	input(code, 2)
	remote.reconnecting = false
	input(code, 3)
	input(code[:30], 3)
	input(code, 4)
	remote.connected = true
	input(code, 4)
}
