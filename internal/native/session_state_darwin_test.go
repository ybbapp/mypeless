//go:build darwin && !ios

package native

import "testing"

func TestConsoleStateFailClosed(t *testing.T) {
	for _, tc := range []struct {
		flag          string
		uid           int
		locked, known bool
	}{{"<false/>", 501, false, true}, {"<true/>", 501, true, true}, {"<false/>", 502, false, false}, {"", 501, false, false}} {
		data := "<plist><array><dict><key>IOConsoleUsers</key><array><dict><key>kCGSSessionOnConsoleKey</key><true/><key>kCGSSessionUserIDKey</key><integer>501</integer></dict></array>"
		if tc.flag != "" {
			data += "<key>IOConsoleLocked</key>" + tc.flag
		}
		l, k := consoleState([]byte(data+"</dict></array></plist>"), tc.uid, false)
		if l != tc.locked || k != tc.known {
			t.Fatal(tc, l, k)
		}
	}
}
