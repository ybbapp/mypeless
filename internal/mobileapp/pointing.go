package mobileapp

import (
	"math"
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/sensors"
)

type pointing struct {
	enabled               bool
	up                    sensors.Reading
	yaw, pitch, zeroPitch float64
	last, since           time.Time
	candidate, pending    string
}

func (motion *pointing) calibrate() {
	motion.zeroPitch += motion.pitch
	motion.pitch, motion.yaw = 0, 0
	motion.last = time.Time{}
	motion.candidate, motion.pending = "", ""
}

func (motion *pointing) gravity(reading sensors.Reading) {
	length := math.Hypot(reading.X, math.Hypot(reading.Y, reading.Z))
	if length < 7.8 || length > 11.8 {
		return
	}
	if runtime.GOOS == "ios" {
		length = -length
	}
	weight := .16
	if motion.up == (sensors.Reading{}) {
		weight = 1
	}
	up := &motion.up
	up.X += weight * (reading.X/length - up.X)
	up.Y += weight * (reading.Y/length - up.Y)
	up.Z += weight * (reading.Z/length - up.Z)
	motion.pitch = math.Atan2(up.Y, math.Hypot(up.X, up.Z))*180/math.Pi - motion.zeroPitch
}

func (motion *pointing) rotate(reading sensors.Reading) {
	seconds := reading.Time.Sub(motion.last).Seconds()
	motion.last = reading.Time
	if seconds <= 0 || seconds > .15 {
		return
	}
	up := motion.up
	rate := reading.X*up.X + reading.Y*up.Y + reading.Z*up.Z
	if math.Abs(rate) > .008 {
		motion.yaw = math.Remainder(motion.yaw-rate*seconds*180/math.Pi, 360)
	}
}

type host struct {
	ID, Name, OS        string
	Online              bool
	Width, Height, X, Y float64
	AzimuthDeg          *float64
}

func arrange(hosts []host) {
	slices.SortStableFunc(hosts, func(left, right host) int {
		if left.X < right.X {
			return -1
		}
		if left.X > right.X {
			return 1
		}
		return 0
	})
	for index := range hosts {
		if hosts[index].AzimuthDeg == nil {
			angle := float64(2*index-len(hosts)+1) * 30 / float64(max(1, len(hosts)-1))
			hosts[index].AzimuthDeg = &angle
		}
	}
}

func (motion *pointing) target(hosts []host, active string, now time.Time) string {
	best, current := 181., 181.
	var id string
	if motion.enabled && len(hosts) > 1 {
		for _, item := range hosts {
			if !item.Online || item.AzimuthDeg == nil {
				continue
			}
			distance := math.Abs(math.Remainder(motion.yaw-*item.AzimuthDeg, 360))
			if item.ID == active {
				current = distance
			}
			if distance < best {
				best, id = distance, item.ID
			}
		}
	}
	if id == active || best+16 > current || best > 65 {
		id = ""
	}
	if id != motion.candidate {
		motion.candidate, motion.since, motion.pending = id, now, ""
	}
	if id != "" && id != motion.pending && now.Sub(motion.since) >= 200*time.Millisecond {
		motion.pending = id
		return id
	}
	return ""
}
