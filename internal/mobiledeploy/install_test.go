package mobiledeploy

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAndroidUpgradeReadback(t *testing.T) {
	for _, tc := range []struct {
		before, after                int
		connected, install, verified bool
	}{{10, 11, true, true, true}, {10, 10, true, true, false}, {11, 11, true, false, false}, {12, 12, true, false, false}, {10, 10, false, false, false}} {
		installed := false
		j := Job{Channel: Release, Now: time.Now, Device: Device{Platform: Android, ID: "A", Managed: true, Online: true}, Authorize: func(bool) error { return nil }}
		target := adbTarget{j, func(args ...string) ([]byte, error) {
			if args[0] != "-s" || args[1] != "A" {
				t.Fatal(args)
			}
			switch strings.Join(args[2:], " ") {
			case "shell dumpsys package " + official:
				n := tc.before
				if installed {
					n = tc.after
				}
				return []byte(fmt.Sprintf("Packages:\n  Package [%s] (x):\n    versionCode=%d", official, n)), nil
			case "shell getprop ro.product.cpu.abilist":
				return []byte("arm64-v8a"), nil
			case "shell getprop ro.build.version.sdk":
				return []byte("35"), nil
			case "install -r /tmp/file.apk":
				installed = true
				return []byte("Success"), nil
			}
			t.Fatal(args)
			return nil, ErrInvalid
		}}
		r, e := target.install(Artifact{Build: 11, Path: "/tmp/file.apk"}, 26, func() bool { return tc.connected })
		if installed != tc.install || (!r.VerifiedAt.IsZero()) != tc.verified || tc.install && !tc.verified && e == nil {
			t.Fatal(tc, r, e)
		}
	}
}
