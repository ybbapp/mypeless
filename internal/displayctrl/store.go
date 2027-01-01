package displayctrl

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type rule struct {
	UUID, Slot, URL, Digest string
	Locked                  bool
}

type journal struct {
	Rules    map[string]rule
	Disabled map[string]Display
	Dim      map[string]Display
	Pending  *PendingModeSwitch
}

func (s *Service) load() error {
	if s.path == "" {
		dir, e := os.UserConfigDir()
		if e != nil {
			return e
		}
		s.path = filepath.Join(dir, "Mypeless", "display-control.json")
	}
	data, e := os.ReadFile(s.path)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	var saved journal
	if e == nil {
		if err := json.Unmarshal(data, &saved); err != nil {
			return err
		}
	}
	s.state.Rules = saved.Rules
	if s.state.Rules == nil {
		s.state.Rules = make(map[string]rule)
	}
	// Session IDs and brightness baselines expire with the owning process.
	s.state.Disabled = make(map[string]Display)
	s.state.Dim = make(map[string]Display)
	s.state.Pending = nil
	return s.save()
}

func (s *Service) save() error {
	dir := filepath.Dir(s.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	if e := os.Chmod(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".display-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(s.state)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), s.path)
}
