//go:build darwin && !ios

package mobiledeploy

import "testing"

func TestIOSDevicesOnline(t *testing.T) {
	stubXcrun(t, `
case "$*" in
    '--find devicectl'|'--find xcodebuild') exit 0 ;;
    'devicectl list devices --json-output '*) printf '%s' "$DEVICE_LIST" > "$5" ;;
    *) exit 1 ;;
esac
`)
	t.Setenv("DEVICE_LIST", `{"result":{"devices":[
        {"identifier":"lan","hardwareProperties":{"udid":"udid-lan","platform":"iOS"},"connectionProperties":{"pairingState":"paired","tunnelState":"disconnected","transportType":"localNetwork"}},
        {"identifier":"wired","hardwareProperties":{"udid":"udid-wired","platform":"iOS"},"connectionProperties":{"pairingState":"paired","tunnelState":"disconnected","transportType":"wired"}},
        {"identifier":"active","hardwareProperties":{"udid":"udid-active","platform":"iOS"},"connectionProperties":{"pairingState":"paired","tunnelState":"connected"}},
        {"identifier":"offline","hardwareProperties":{"udid":"udid-offline","platform":"iOS"},"connectionProperties":{"pairingState":"paired","tunnelState":"unavailable","transportType":null}},
        {"identifier":"unknown","hardwareProperties":{"udid":"udid-unknown","platform":"iOS"},"connectionProperties":{"pairingState":"paired","tunnelState":""}},
        {"identifier":"unpaired","hardwareProperties":{"udid":"udid-unpaired","platform":"iOS"},"connectionProperties":{"pairingState":"unpaired","tunnelState":"disconnected"}}
    ]}}`)
	want := map[string]bool{"lan": true, "wired": true, "active": true, "offline": false, "unknown": false, "unpaired": false}
	devices, err := iosDevices(t.Context())
	if err != nil || len(devices) != len(want) {
		t.Fatalf("iosDevices = %+v, %v", devices, err)
	}
	for _, device := range devices {
		online, ok := want[device.Transport]
		if !ok || device.Online != online {
			t.Errorf("%s: online = %t, want %t (expected device: %t)", device.Transport, device.Online, online, ok)
		}
		delete(want, device.Transport)
	}
}
