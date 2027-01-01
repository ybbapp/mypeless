package mobiledeploy

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestSGCalendarAndOvernight(t *testing.T) {
	raw, e := os.ReadFile("../../scripts/offline-updater/mypeless-update-queue.py")
	if e != nil {
		t.Fatal(e)
	}
	_, body, ok := strings.Cut(string(raw), "BUILTIN_SG_HOLIDAYS:")
	body, _, _ = strings.Cut(body, "PLATFORMS =")
	dates := regexp.MustCompile(`202[678]-\d\d-\d\d`).FindAllString(body, -1)
	h := holidays("")
	if !ok || len(h) != 38 || len(dates) != len(h) {
		t.Fatal(len(h), len(dates))
	}
	for _, v := range dates {
		if !h[v] {
			t.Fatal(v)
		}
	}
	c := ScheduleConfig{Enabled: true, Start: "20:00", End: "10:00", Zone: "Asia/Singapore", SkipSGHolidays: true}
	loc, _ := time.LoadLocation(c.Zone)
	for stamp, want := range map[string]bool{"2026-08-08 20:00": true, "2026-08-08 19:59": false, "2026-08-09 00:01": false, "2026-08-10 09:59": false, "2026-08-11 09:59": true, "2026-08-11 10:00": false, "2029-02-01 08:00": false} {
		now, _ := time.ParseInLocation("2006-01-02 15:04", stamp, loc)
		if c.allows(now, h) != want {
			t.Fatal(stamp)
		}
	}
	h = holidays("!2026-08-10 # observed\n2026-08-11\ninvalid")
	if h["2026-08-10"] || !h["2026-08-11"] {
		t.Fatal(h)
	}
	c.End = c.Start
	now := time.Date(2026, 8, 10, 12, 0, 0, 0, loc)
	if !c.allows(now, h) {
		t.Fatal("all day")
	}
	c.Enabled = false
	if c.allows(now, h) {
		t.Fatal("disabled")
	}
}
