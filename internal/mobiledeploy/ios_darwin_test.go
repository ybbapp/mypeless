//go:build darwin && !ios

package mobiledeploy

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestInstallIOSRenewsDiscoveryBinding(t *testing.T) {
	now := discoveryNow
	expiry := now.Add(7 * 24 * time.Hour)
	der, id := testDevelopmentCert(t, "Apple Development: Test", discoveryTeam, now.Add(-24*time.Hour), now.Add(30*24*time.Hour))
	ids := map[string]bool{id: true}
	for _, tc := range []struct {
		name, base string
		historical bool
	}{
		{"expired personal on same-build upgrade", legacyBundle, true},
		{"never issued on new Mac", teamBundleID(discoveryTeam, Release), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			phone := Device{Platform: IOS, Role: "phone", ID: "test-phone", Transport: "test-transport", OSVersion: "18.0", Online: true, Managed: true}
			artifact := Artifact{Version: "2.0.0", Build: 42, Components: []string{"host", "keyboard", "liveactivity", "watch", "share"}}
			var stored []dict
			var historical []profile
			if tc.historical {
				for _, part := range []string{"host", "keyboard"} {
					m := testDiscoveryProfile(tc.base, part, phone.ID, discoveryPrefix, now.Add(-time.Hour), der)
					stored = append(stored, m)
					historical = append(historical, profilesForDiscovery(m, nil, ids, now)...)
				}
			}
			found := discoverCandidates(nil, historical, []signingCert{{discoveryTeam, discoveryTeam, id, expiry}}, phone, Release, now)
			if len(found) != 1 || found[0].Binding.BaseBundleID != tc.base {
				t.Fatalf("discovery candidates: %+v", found)
			}
			phone.Binding = &found[0].Binding
			watch := Device{Platform: IOS, Role: "watch", ID: "test-watch", PairedPhoneID: phone.ID, Online: true, Managed: true}
			job := Job{Device: phone, Companion: &watch, Channel: Release, Manual: true, Now: func() time.Time { return now }, Authorize: func(bool) error { return nil }}
			var steps []string
			ops := iosInstallOps{
				installed: func(_ context.Context, _ Job, bundle string) (string, int, error) {
					steps = append(steps, "installed")
					if bundle != tc.base {
						t.Fatalf("looked up %q instead of %q", bundle, tc.base)
					}
					if tc.historical {
						return artifact.Version, artifact.Build, nil
					}
					return "", 0, nil
				},
				scan: func(context.Context) ([]profile, error) {
					steps = append(steps, "strict scan")
					var active []profile
					for _, m := range stored {
						active = append(active, profiles(m, nil, ids, now)...)
					}
					return active, nil
				},
				refresh: func(_ context.Context, j Job, part string) error {
					steps = append(steps, "refresh "+part)
					if j.Device.Binding.BaseBundleID != tc.base {
						t.Fatalf("changed bundle ID during refresh: %+v", j.Device.Binding)
					}
					stored = append(stored, testDiscoveryProfile(tc.base, part, phone.ID, j.Device.Binding.Prefix, expiry, der))
					return nil
				},
				resign: func(_ context.Context, _ string, _ Artifact, _ Channel, p plan) (string, error) {
					steps = append(steps, "resign")
					if p.Binding.BaseBundleID != tc.base || p.Binding.Storage != "keychain" || !p.ProfileExpiry.Equal(expiry) || !p.EarliestExpiry.Equal(expiry) || !slices.Equal(p.MatchedComponents, []string{"host", "keyboard"}) || len(p.parts) != 2 {
						t.Fatalf("expected fresh host and keyboard only: %+v", p)
					}
					for _, part := range p.parts {
						if !part.Expires.Equal(expiry) {
							t.Fatalf("resign received stale profile: %+v", part)
						}
					}
					return "/test/App.app", nil
				},
				devices: func(context.Context) ([]Device, error) {
					steps = append(steps, "online check")
					return []Device{phone}, nil
				},
				verify: func(_ context.Context, _ Job, _ Artifact, root, bundle string) error {
					steps = append(steps, "install and verify")
					if root != "/test/App.app" || bundle != tc.base {
						t.Fatalf("install and verify got %q, %q", root, bundle)
					}
					return nil
				},
			}
			receipt, err := ops.install(t.Context(), job, artifact)
			want := []string{"installed", "strict scan", "refresh host", "strict scan", "refresh keyboard", "strict scan", "resign", "online check", "install and verify"}
			if err != nil || receipt.AppID != tc.base || !receipt.EffectiveExpiry.Equal(expiry) || len(receipt.Components) != 2 || !slices.Equal(steps, want) {
				t.Fatalf("receipt = %+v, err = %v, steps = %v, want %v", receipt, err, steps, want)
			}
		})
	}
}

func TestInstallAndVerifyIOS(t *testing.T) {
	stubXcrun(t, `
case "$*" in
    '--find devicectl'|'--find xcodebuild') exit 0 ;;
    'devicectl device install app --device phone /test/App.app --json-output '*)
        printf 'install\n' >> "$DEVICE_CALLS"
        printf '%s' "$INSTALL_RESULT" > "$9" ;;
    'devicectl device info apps --device phone --bundle-id com.example.app --json-output '*)
        printf 'info\n' >> "$DEVICE_CALLS"
        [ -n "$INFO_RESULT" ] || exit 1
        printf '%s' "$INFO_RESULT" > "${10}" ;;
    *) exit 1 ;;
esac
`)
	const (
		id           = "com.example.app"
		emptyApps    = `{"info":{"outcome":"success"},"result":{"apps":[]}}`
		matchApps    = `{"result":{"apps":[{"bundleIdentifier":"com.example.app","version":"2.0","bundleVersion":"42"}]}}`
		matchReceipt = `{"result":{"installedApplications":[{"bundleID":"com.example.app","version":"2.0","bundleVersion":"42"}]}}`
		otherReceipt = `{"result":{"installedApplications":[{"bundleID":"com.example.app.other","version":"2.0","bundleVersion":"42"}]}}`
	)
	job := Job{Device: Device{Transport: "phone"}, Authorize: func(bool) error { return nil }}
	artifact := Artifact{Version: "2.0", Build: 42}
	for _, tc := range []struct {
		name, install, info string
		want                error
	}{
		{"matching app info wins", otherReceipt, matchApps, nil},
		{"empty app list uses matching receipt", matchReceipt, emptyApps, nil},
		{"receipt may omit both versions", `{"result":{"installedApplications":[{"bundleID":"com.example.app"}]}}`, emptyApps, nil},
		{"wrong receipt bundle ID", otherReceipt, emptyApps, ErrCommand},
		{"missing receipt", `{"result":{"installedApplications":[]}}`, emptyApps, ErrCommand},
		{"wrong receipt version", `{"result":{"installedApplications":[{"bundleID":"com.example.app","version":"1.0","bundleVersion":"42"}]}}`, emptyApps, ErrCommand},
		{"wrong receipt build", `{"result":{"installedApplications":[{"bundleID":"com.example.app","version":"2.0","bundleVersion":"41"}]}}`, emptyApps, ErrCommand},
		{"app info mismatch cannot fall back", matchReceipt, `{"result":{"apps":[{"bundleIdentifier":"com.example.app","version":"2.0","bundleVersion":"41"}]}}`, ErrCommand},
		{"app info error cannot fall back", matchReceipt, "", ErrCommand},
		{"missing app list cannot fall back", matchReceipt, `{"result":{}}`, ErrCommand},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := filepath.Join(t.TempDir(), "calls")
			t.Setenv("DEVICE_CALLS", calls)
			t.Setenv("INSTALL_RESULT", tc.install)
			t.Setenv("INFO_RESULT", tc.info)
			if err := installAndVerifyIOS(t.Context(), job, artifact, "/test/App.app", id); err != tc.want {
				t.Errorf("installAndVerifyIOS = %v, want %v", err, tc.want)
			}
			if got, err := os.ReadFile(calls); err != nil || string(got) != "install\ninfo\n" {
				t.Errorf("device command sequence = %q, %v; want install then info", got, err)
			}
		})
	}
}
