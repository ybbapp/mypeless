package mobileapp

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sensors"
)

func TestGravityYawAndCalibration(t *testing.T) {
	var motion pointing
	motion.gravity(sensors.Reading{Y: 6, Z: 8})
	motion.gravity(sensors.Reading{X: 25})
	now := time.Now()
	for index := range 11 {
		motion.rotate(sensors.Reading{Y: -.6, Z: -.8, Time: now.Add(time.Duration(index) * 100 * time.Millisecond)})
	}
	if math.Abs(motion.yaw-180/math.Pi) > .01 || math.Abs(motion.pitch-36.87) > .01 {
		t.Fatal(motion)
	}
	motion.calibrate()
	motion.gravity(sensors.Reading{Y: 6, Z: 8})
	motion.rotate(sensors.Reading{Z: 1, Time: now.Add(time.Minute)})
	if motion.yaw != 0 || math.Abs(motion.pitch) > .01 {
		t.Fatal(motion)
	}
}

func TestAutomaticAzimuth(t *testing.T) {
	hosts := []host{{ID: "B", X: 30}, {ID: "A", X: -30}}
	arrange(hosts)
	if hosts[0].ID != "A" || *hosts[0].AzimuthDeg != -30 || *hosts[1].AzimuthDeg != 30 {
		t.Fatal(hosts)
	}
}

func TestHysteresisAndDwell(t *testing.T) {
	motion := pointing{enabled: true}
	hosts := []host{{ID: "A", Online: true}, {ID: "B", Online: true}}
	arrange(hosts)
	now := time.Now()
	for _, sample := range []struct {
		ms   int
		yaw  float64
		want string
	}{{0, 7, ""}, {220, 7, ""}, {230, 9, ""}, {410, 7, ""}, {420, 10, ""}, {619, 10, ""}, {620, 10, "B"}, {900, 11, ""}} {
		motion.yaw = sample.yaw
		if got := motion.target(hosts, "A", now.Add(time.Duration(sample.ms)*time.Millisecond)); got != sample.want {
			t.Fatal(sample, got)
		}
	}
}

func TestConfiguredHostsAndLock(t *testing.T) {
	hosts := []host{{ID: "left", Online: true, AzimuthDeg: new(-48.)}, {ID: "center", Online: true, AzimuthDeg: new(0.)}, {ID: "right", Online: true, AzimuthDeg: new(48.)}}
	arrange(hosts)
	motion := pointing{yaw: -45}
	now := time.Now()
	for _, enabled := range []bool{false, true} {
		motion.enabled = enabled
		motion.target(hosts, "right", now)
		if result := motion.target(hosts, "right", now.Add(time.Second)); (enabled && result != "left") || (!enabled && result != "") {
			t.Fatal(result)
		}
	}
}
