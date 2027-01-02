package mobiledeploy

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTwoProfilesPruneAndEntitlements(t *testing.T) {
	now := time.Now()
	b := IOSBinding{TeamID: "ABCDEFGHIJ", CertSHA1: strings.Repeat("A", 40), Prefix: "1234567890", BaseBundleID: "example.personal", Storage: "auto"}
	d := Device{Role: "phone", ID: "phone", OSVersion: "17.0", Online: true, Managed: true}
	names := []string{"host", "keyboard", "watch", "share", "liveactivity"}
	var ps []profile
	root := t.TempDir()
	for i, n := range names {
		if e := os.MkdirAll(filepath.Join(root, paths[n]), 0700); e != nil {
			t.Fatal(e)
		}
		if i < 2 {
			ps = append(ps, profile{Team: b.TeamID, Prefix: b.Prefix, Cert: b.CertSHA1, UUID: n, App: b.Prefix + "." + b.BaseBundleID + suffix[n], Expires: now.Add(time.Hour), CertExpiry: now.Add(24 * time.Hour), Devices: []any{d.ID}, Platforms: []any{"iOS"}, Ent: dict{chainKey: []any{b.Prefix + ".*"}}})
		}
	}
	p, e := match(ps, b, d, Release, names, now)
	if e != nil || p.prune(root, names) != nil || len(p.parts) != 2 {
		t.Fatal(e, p)
	}
	for i, n := range names {
		_, e := os.Stat(filepath.Join(root, paths[n]))
		if (i < 2) != (e == nil) {
			t.Fatal(n)
		}
	}
	info := dict{"CFBundleIdentifier": official, "CFBundleVersion": "1", "CFBundleShortVersionString": "1.2.3", "NSSupportsLiveActivities": true, "NSSupportsLiveActivitiesFrequentUpdates": false, "IMEAppGroup": "old"}
	if p.rewrite(info, "host", Release, Artifact{Version: "1.2.3", Build: 1}) != nil || info["NSSupportsLiveActivities"] != nil || info["NSSupportsLiveActivitiesFrequentUpdates"] != nil || info["IMEAppGroup"] != nil {
		t.Fatal(info)
	}
	for _, name := range names[:2] {
		ent := p.entitlements(name)
		if !has(ent[chainKey], b.Prefix+".example.personal.ime.config") || ent[groupKey] != nil {
			t.Fatal(ent)
		}
	}
	if shared(official) != "com.ybbapp.mypeless.ime.config" || shared(official+".beta") != "com.ybbapp.mypeless.ime.config.beta" {
		t.Fatal("official")
	}
	w := ps[0]
	w.App += suffix["watch"]
	w.Devices = []any{"watch"}
	watch := Device{ID: "watch", Role: "watch", PairedPhoneID: d.ID, Online: true}
	p.addWatch([]profile{w}, d, watch, now)
	if len(p.parts) != 2 {
		t.Fatal("unmanaged watch")
	}
	watch.Managed = true
	p.addWatch([]profile{w}, d, watch, now)
	if len(p.parts) != 3 {
		t.Fatal("paired watch")
	}
	ps[1].Cert = strings.Repeat("B", 40)
	if _, e = match(ps, b, d, Release, names, now); e == nil {
		t.Fatal("mixed certs")
	}
}

func TestPlistRoundtrip(t *testing.T) {
	m := dict{"date": time.Now().UTC().Truncate(time.Second), "data": []byte{1, 2}, "nested": []any{int64(8), true, "<&", 2.5}}
	v, e := plist(encodePlist(m))
	if e != nil || !reflect.DeepEqual(v, m) {
		t.Fatal(v, e)
	}
	if _, e = plist([]byte("<plist><dict><key>x</key><true/><key>x</key><false/></dict></plist>")); e == nil {
		t.Fatal("duplicate")
	}
}
