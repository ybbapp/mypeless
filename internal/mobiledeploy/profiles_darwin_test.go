//go:build darwin && !ios

package mobiledeploy

import (
	"encoding/pem"
	"slices"
	"testing"
	"time"
)

func TestSigningCertsFromKeychainPEM(t *testing.T) {
	now := discoveryNow
	end := now.Add(time.Hour)
	ids := map[string]bool{}
	var data []byte
	var want []signingCert
	for _, tc := range []struct {
		name, team string
		start, end time.Time
		identity   bool
		want       bool
	}{
		{"Apple Development: Test", discoveryTeam, now, end, true, true},
		{"iPhone Developer: Test", "TEAM234567", now, end, true, true},
		{"Apple Development: Expired", discoveryTeam, now.Add(-time.Hour), now, true, false},
		{"Apple Development: Future", discoveryTeam, now.Add(time.Minute), end, true, false},
		{"Apple Development: Bad OU", "NOTATEAM", now, end, true, false},
		{"Apple Development: No Key", discoveryTeam, now, end, false, false},
		{"Apple Distribution: Test", discoveryTeam, now, end, true, false},
	} {
		der, id := testDevelopmentCert(t, tc.name, tc.team, tc.start, tc.end)
		encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		data = append(data, encoded...)
		if tc.identity {
			ids[id] = true
		}
		if tc.want {
			want = append(want, signingCert{tc.team, tc.team, id, tc.end})
			data = append(data, encoded...)
		}
	}
	if got := signingCerts(data, ids, now); !slices.Equal(got, want) {
		t.Fatalf("signingCerts = %+v, want %+v", got, want)
	}
}
