package hotkey

import "testing"

func TestEventTapBindingsLoadWithoutRegistering(t *testing.T) {
	api, err := loadTap()
	if err != nil {
		t.Fatal(err)
	}
	if api.defaultMode == 0 || tapHandler() == 0 {
		t.Fatal("missing run loop mode or callback")
	}
}
