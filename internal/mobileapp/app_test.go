package mobileapp

import "testing"

func TestVoiceArmURL(t *testing.T) {
	for _, raw := range []string{"mypeless-remote://voice-arm", "mypeless-remote://voice-arm?start=1", "mypeless-remote-beta://voice-arm?start=1"} {
		if got := parseRemoteActionURL(raw); got != "voice-arm" {
			t.Fatalf("%q parsed as %q", raw, got)
		}
		calls := 0
		new(app).handleOpenURL(raw, func(method string) {
			calls++
			args, _ := remoteActionArgs(method, raw).(map[string]string)
			if method != "voiceArm" || args["url"] != raw {
				t.Fatalf("%q dispatched as %q without original URL", raw, method)
			}
		})
		if calls != 1 {
			t.Fatalf("%q made %d calls", raw, calls)
		}
	}
}
