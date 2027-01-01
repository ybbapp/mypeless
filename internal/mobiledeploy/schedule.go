package mobiledeploy

import (
	"time"
	_ "time/tzdata"
)

func (c ScheduleConfig) valid() bool {
	_, a := time.Parse("15:04", c.Start)
	_, b := time.Parse("15:04", c.End)
	_, z := time.LoadLocation(c.Zone)
	return len(c.Start) == 5 && len(c.End) == 5 && a == nil && b == nil && z == nil && c.Zone != ""
}

func (c ScheduleConfig) allows(now time.Time, h map[string]bool) bool {
	if !c.Enabled || !c.valid() {
		return false
	}
	loc, _ := time.LoadLocation(c.Zone)
	t := now.In(loc)
	if c.SkipWeekends && (t.Weekday() == time.Sunday || t.Weekday() == time.Saturday) {
		return false
	}
	if c.SkipSGHolidays && (t.Year() < 2026 || t.Year() > 2028 || h[t.Format(time.DateOnly)]) {
		return false
	}
	v := t.Format("15:04")
	if c.Start < c.End {
		return v >= c.Start && v < c.End
	}
	return v >= c.Start || v < c.End
}
