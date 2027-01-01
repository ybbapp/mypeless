package mobiledeploy

import (
	"strings"
	"testing"
)

func TestADBWhitelistAndVersion(t *testing.T) {
	list := adbDevices("List of devices attached\nA device model:one transport_id:1\nB device transport_id:2\n192.168.1.2:5555 device transport_id:3")
	if len(list) != 2 {
		t.Fatal(list)
	}
	var calls []string
	for _, d := range list {
		d.Managed = d.ID == "A"
		a := adbTarget{Job{Device: d, Authorize: func(bool) error { return nil }}, func(args ...string) ([]byte, error) { calls = append(calls, strings.Join(args, " ")); return nil, nil }}
		a.command("shell", "getprop")
		a.command("install", "-r", "file")
		a.job.Authorize = func(bool) error { return ErrDenied }
		a.command("shell", "dumpsys")
	}
	if len(calls) != 2 || !strings.HasPrefix(calls[0], "-s A ") || !strings.HasPrefix(calls[1], "-s A ") {
		t.Fatal(calls)
	}
	code, e := installedCode("Packages:\n  Package [other] (123):\n    versionCode=50\n  Package ["+official+"] (234):\n    versionCode=22 minSdk=20\n", official)
	if e != nil || code != 22 {
		t.Fatal(code, e)
	}
	raw := "package: name='" + official + "' versionCode='22'\nsdkVersion:'26'\nnative-code: 'arm64-v8a'"
	if min, e := checkAPK(raw, official, 22); e != nil || min != 26 {
		t.Fatal(min, e)
	}
	if _, e = checkAPK(raw, official, 23); e == nil {
		t.Fatal("wrong version")
	}
}
