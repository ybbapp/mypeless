package mobiledeploy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var serial = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func validDevice(p, id string) bool {
	return (p == IOS || p == Android) && serial.MatchString(id) && !strings.HasPrefix(id, "adb-")
}

func atomicWrite(path string, b []byte) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".deploy-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if e = replaceDeployFile(f.Name(), path); e != nil {
		return e
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

func privateMode(f os.FileInfo) bool { return runtime.GOOS == "windows" || f.Mode().Perm()&0077 == 0 }

func readState(path string) (Snapshot, error) {
	var s Snapshot
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return Snapshot{Schema: 1, Channel: Release, Schedule: ScheduleConfig{Start: "20:00", End: "10:00", Zone: "Asia/Singapore", SkipSGHolidays: true}, Attempts: map[string]time.Time{}}, nil
	}
	if e != nil || uniqueJSON(b) != nil || json.Unmarshal(b, &s) != nil || s.Schema != 1 || !s.Schedule.valid() || (s.Channel != Release && s.Channel != Dev) {
		return s, ErrStore
	}
	seen := map[string]bool{}
	for i, d := range s.Devices {
		if !validDevice(d.Platform, d.ID) || seen[d.key()] || d.Binding != nil && !d.Binding.valid(s.Channel) {
			return s, ErrStore
		}
		seen[d.key()] = true
		s.Devices[i].Online = false
		s.Devices[i].Candidates = nil
	}
	if s.Attempts == nil {
		s.Attempts = map[string]time.Time{}
	}
	s.Busy = false
	s.Headless.Helper = HelperStatus{}
	s.Headless.USBMux = USBMuxStatus{}
	s.Headless.Pending2FA = nil
	if !validAnisetteURL(s.Headless.AnisetteURL) || s.Headless.Account != nil && (!validHeadlessEmail(s.Headless.Account.Email) || !teamRE.MatchString(s.Headless.Account.TeamID)) {
		return s, ErrStore
	}
	return s, nil
}
