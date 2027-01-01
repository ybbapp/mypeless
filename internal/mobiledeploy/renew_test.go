package mobiledeploy

import (
	"context"
	"testing"
	"time"
)

func TestProvisionFailClosed(t *testing.T) {
	for _, state := range [][2]bool{{false, false}, {true, true}, {true, false}} {
		j := Job{SessionState: func() (bool, bool) { return state[0], state[1] }}
		if provision(context.Background(), j, "", func(func() error) error { t.Fatal("started"); return nil }) != ErrLocked {
			t.Fatal(state)
		}
	}
	calls := 0
	j := Job{SessionState: func() (bool, bool) { calls++; return calls > 1, true }, Authorize: func(bool) error { return nil }}
	if provision(context.Background(), j, "", func(func() error) error { t.Fatal("started after locking"); return nil }) != ErrLocked {
		t.Fatal("queue check")
	}
}

func TestRenewRequiresLaterExpiry(t *testing.T) {
	now := time.Now()
	end := now.Add(48 * time.Hour)
	old := Receipt{ProfileExpiry: end, EffectiveExpiry: end}
	p := plan{Candidate: Candidate{ProfileExpiry: end, EarliestExpiry: end.Add(time.Hour)}}
	if !due(old, now) || extends(p, old) {
		t.Fatal("same date counted")
	}
	p.ProfileExpiry = end.Add(time.Hour)
	if !extends(p, old) {
		t.Fatal("later date ignored")
	}
}
