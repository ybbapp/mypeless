package mobiledeploy

import (
	"context"
	"sync"
	"time"
)

var provisioning sync.Mutex

func unlocked(j Job) error {
	if j.SessionState == nil {
		return ErrLocked
	}
	locked, known := j.SessionState()
	if locked || !known {
		return ErrLocked
	}
	return nil
}

func provision(ctx context.Context, j Job, id string, start func(func() error) error) error {
	if e := unlocked(j); e != nil {
		return e
	}
	provisioning.Lock()
	defer provisioning.Unlock()
	check := func() error {
		if ctx.Err() != nil || j.Authorize(false) != nil {
			return ErrDenied
		}
		return unlocked(j)
	}
	if e := check(); e != nil {
		return e
	}
	if e := j.Authorize(true); e != nil {
		return e
	}
	if e := j.Reserve(j.Device.Binding.TeamID + ":" + id); e != nil {
		return e
	}
	return start(check)
}

func extends(r plan, old Receipt) bool {
	return r.ProfileExpiry.After(old.ProfileExpiry) && r.EarliestExpiry.After(old.EffectiveExpiry)
}

func renewalDue(j Job) bool {
	old := j.Device.Installed
	now := j.Now()
	if due(old, now) {
		return true
	}
	if j.Manual || old.EffectiveExpiry.IsZero() || old.EffectiveExpiry.Sub(now) > 10*24*time.Hour {
		return false
	}
	h := calendar()
	for t := now.Add(15 * time.Minute); t.Before(old.EffectiveExpiry); t = t.Add(15 * time.Minute) {
		if due(old, t) && j.Schedule.allows(t, h) {
			return false
		}
	}
	return true
}

func due(old Receipt, now time.Time) bool {
	return !old.EffectiveExpiry.IsZero() && !old.EffectiveExpiry.After(now.Add(48*time.Hour))
}
