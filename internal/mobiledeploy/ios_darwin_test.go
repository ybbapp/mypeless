//go:build darwin && !ios

package mobiledeploy

import (
	"os"
	"path/filepath"
	"testing"
)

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
