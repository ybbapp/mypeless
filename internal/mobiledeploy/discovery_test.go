package mobiledeploy

import (
	"crypto/ed25519"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	discoveryTeam   = "TEAM123456"
	discoveryPrefix = "PREFIX1234"
	legacyBundle    = official + ".personal.deadbeef"
)

var discoveryNow = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func testDevelopmentCert(t *testing.T, name, team string, start, end time.Time) ([]byte, string) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name, OrganizationalUnit: []string{team}},
		NotBefore: start, NotAfter: end,
	}
	der, err := x509.CreateCertificate(nil, tmpl, tmpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	return der, fmt.Sprintf("%X", sha1.Sum(der))
}

func testDiscoveryProfile(base, component, udid, prefix string, expiry time.Time, der []byte) dict {
	return dict{
		"UUID": component + ":" + base, "TeamIdentifier": []any{discoveryTeam},
		"ApplicationIdentifierPrefix": []any{prefix},
		"CreationDate":                discoveryNow.Add(-30 * 24 * time.Hour), "ExpirationDate": expiry,
		"DeveloperCertificates": []any{der}, "Platform": []any{"iOS"}, "ProvisionedDevices": []any{udid},
		"Entitlements": dict{
			teamKey: discoveryTeam, "get-task-allow": true,
			"application-identifier": prefix + "." + base + suffix[component],
			chainKey:                 []any{prefix + ".*"},
		},
	}
}

func TestDiscoverPersonalProfiles(t *testing.T) {
	now := discoveryNow
	end := now.Add(24 * time.Hour)
	der, id := testDevelopmentCert(t, "Apple Development: Test", discoveryTeam, now.Add(-time.Hour), end)
	ids := map[string]bool{id: true}
	d := Device{ID: "test-phone"}
	for _, channel := range []Channel{Release, Dev} {
		t.Run(string(channel), func(t *testing.T) {
			base := legacyBundle
			fallback := "com.ybbapp.mypeless.team123456.remote"
			if channel == Dev {
				base += ".beta"
				fallback += ".beta"
			}
			certs := []signingCert{{discoveryTeam, discoveryTeam, id, end}, {"TEAM234567", "TEAM234567", strings.Repeat("B", 40), end}}
			var active, historical []profile
			for _, component := range []string{"host", "keyboard"} {
				m := testDiscoveryProfile(base, component, d.ID, discoveryPrefix, now.Add(time.Hour), der)
				active = append(active, profiles(m, nil, ids, now)...)
				m["ExpirationDate"] = now
				if component == "keyboard" {
					m["ExpirationDate"] = now.Add(-time.Hour)
				}
				if got := profiles(m, nil, ids, now); len(got) != 0 {
					t.Fatalf("strict scan accepted expired %s", component)
				}
				historical = append(historical, profilesForDiscovery(m, nil, ids, now)...)
			}
			if got := candidates(active, d, channel, now); len(got) != 1 || got[0].Binding.BaseBundleID != base {
				t.Fatalf("strict candidates = %+v", got)
			}
			wildcard := active[0]
			wildcard.App = discoveryPrefix + ".*"
			if got := candidates([]profile{wildcard, active[1]}, d, channel, now); len(got) != 1 || got[0].Binding.BaseBundleID != base {
				t.Fatalf("keyboard profile did not identify the personal bundle: %+v", got)
			}
			if got := candidates(historical, d, channel, now); len(got) != 0 {
				t.Fatalf("strict candidates included history: %+v", got)
			}
			if got := discoverCandidates(active, historical, certs[:1], d, channel, now); len(got) != 1 || got[0].Binding.BaseBundleID != base || got[0].Binding.Storage != "keychain" || !got[0].EarliestExpiry.After(now) {
				t.Fatalf("active and history weren't deduplicated: %+v", got)
			}
			got := discoverCandidates(nil, historical, certs, d, channel, now)
			if len(got) != 2 || got[0].Binding.BaseBundleID != base || got[0].Binding.Storage != "auto" || !got[0].EarliestExpiry.Equal(now.Add(-time.Hour)) || !got[0].ProfileExpiry.Equal(now.Add(-time.Hour)) || !slices.Equal(got[0].MatchedComponents, []string{"host", "keyboard"}) || got[1].Binding.TeamID != "TEAM234567" || !got[1].EarliestExpiry.IsZero() {
				t.Fatalf("expected historical pair then unrelated fallback: %+v", got)
			}
			got = discoverCandidates(nil, nil, certs[:1], d, channel, now)
			if len(got) != 1 || got[0].Binding != (IOSBinding{TeamID: discoveryTeam, CertSHA1: id, Prefix: discoveryTeam, BaseBundleID: fallback, Storage: "auto"}) || !got[0].EarliestExpiry.IsZero() || !got[0].ProfileExpiry.IsZero() {
				t.Fatalf("zero profile fallback = %+v", got)
			}
		})
	}
}

func TestDiscoveryProfileCertificateChecks(t *testing.T) {
	now := discoveryNow
	for _, tc := range []struct {
		label, name, team string
		start, end        time.Duration
		want              bool
	}{
		{"valid at NotBefore", "Apple Development: Test", discoveryTeam, 0, time.Hour, true},
		{"legacy developer", "iPhone Developer: Test", discoveryTeam, -time.Hour, time.Hour, true},
		{"expired at NotAfter", "Apple Development: Test", discoveryTeam, -time.Hour, 0, false},
		{"not yet valid", "Apple Development: Test", discoveryTeam, time.Minute, time.Hour, false},
		{"OU mismatch", "Apple Development: Test", "TEAM234567", -time.Hour, time.Hour, false},
		{"distribution", "Apple Distribution: Test", discoveryTeam, -time.Hour, time.Hour, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			der, id := testDevelopmentCert(t, tc.name, tc.team, now.Add(tc.start), now.Add(tc.end))
			m := testDiscoveryProfile(legacyBundle, "host", "test-phone", discoveryPrefix, now.Add(-time.Hour), der)
			if got := profilesForDiscovery(m, nil, map[string]bool{id: true}, now); (len(got) == 1) != tc.want {
				t.Fatalf("discovery profiles = %+v", got)
			}
			if got := profilesForDiscovery(m, nil, nil, now); len(got) != 0 {
				t.Fatalf("accepted certificate without signing identity: %+v", got)
			}
		})
	}
	der, id := testDevelopmentCert(t, "Apple Development: Test", discoveryTeam, now.Add(-time.Hour), now.Add(time.Hour))
	for _, field := range []string{"ExpirationDate", "ProvisionedDevices", "get-task-allow"} {
		t.Run(field, func(t *testing.T) {
			m := testDiscoveryProfile(legacyBundle, "host", "test-phone", discoveryPrefix, now.Add(-time.Hour), der)
			delete(m, field)
			delete(m["Entitlements"].(dict), field)
			if got := profilesForDiscovery(m, nil, map[string]bool{id: true}, now); len(got) != 0 {
				t.Fatalf("accepted expired profile missing %s: %+v", field, got)
			}
		})
	}
}

func TestDiscoverCandidateRankingAndMatching(t *testing.T) {
	now := discoveryNow
	end := now.Add(24 * time.Hour)
	der, id := testDevelopmentCert(t, "Apple Development: Test", discoveryTeam, now.Add(-time.Hour), end)
	ids := map[string]bool{id: true}
	d := Device{ID: "test-phone"}
	makeProfile := func(base, component string, delta time.Duration) profile {
		t.Helper()
		m := testDiscoveryProfile(base, component, d.ID, discoveryPrefix, now.Add(delta), der)
		ps := profilesForDiscovery(m, nil, ids, now)
		if len(ps) != 1 {
			t.Fatalf("fixture %s/%s = %+v", base, component, ps)
		}
		return ps[0]
	}
	teamBase := teamBundleID(discoveryTeam, Release)
	active := []profile{makeProfile(teamBase, "host", time.Hour), makeProfile(teamBase, "keyboard", time.Hour), makeProfile(official, "host", 2*time.Hour), makeProfile(official, "keyboard", 2*time.Hour)}
	host := makeProfile(legacyBundle, "host", -time.Hour)
	keyboard := makeProfile(legacyBundle, "keyboard", time.Hour)
	older := makeProfile(official+".personal.abcdef", "host", -2*time.Hour)
	certs := []signingCert{{discoveryTeam, discoveryTeam, id, end}, {"TEAM234567", "TEAM234567", strings.Repeat("B", 40), end}}
	got := discoverCandidates(append(active, keyboard), []profile{older, host}, certs, d, Release, now)
	var bases []string
	for _, candidate := range got {
		bases = append(bases, candidate.Binding.BaseBundleID)
	}
	if !slices.Equal(bases, []string{official, teamBase, legacyBundle, official + ".personal.abcdef", teamBundleID("TEAM234567", Release)}) || !slices.Equal(got[2].MatchedComponents, []string{"host", "keyboard"}) || !got[2].ProfileExpiry.Equal(host.Expires) || !slices.Equal(got[3].MatchedComponents, []string{"host"}) {
		t.Fatalf("mixed candidates = %+v", got)
	}
	for _, tc := range []struct {
		label  string
		mutate func(*profile)
	}{
		{"wrong device", func(p *profile) { p.Devices = []any{"other-phone"} }},
		{"wrong platform", func(p *profile) { p.Platforms = []any{"watchOS"} }},
		{"wrong prefix", func(p *profile) { p.Prefix = "PREFIX4321" }},
		{"expired cert", func(p *profile) { p.CertExpiry = now }},
		{"missing shared chain", func(p *profile) { p.Ent = dict{chainKey: []any{p.App}} }},
	} {
		t.Run(tc.label, func(t *testing.T) {
			badHost := host
			tc.mutate(&badHost)
			if got := discoverCandidates(nil, []profile{badHost, keyboard}, nil, d, Release, now); len(got) != 0 {
				t.Fatalf("accepted mismatched host: %+v", got)
			}
			badKeyboard := keyboard
			tc.mutate(&badKeyboard)
			if got := discoverCandidates(nil, []profile{host, badKeyboard}, nil, d, Release, now); len(got) != 1 || !slices.Equal(got[0].MatchedComponents, []string{"host"}) {
				t.Fatalf("mismatched keyboard is not a signed pair: %+v", got)
			}
		})
	}
	for _, wrongIdentity := range []struct{ team, cert string }{
		{"TEAM234567", keyboard.Cert},
		{keyboard.Team, strings.Repeat("B", 40)},
	} {
		other := keyboard
		other.Team, other.Cert = wrongIdentity.team, wrongIdentity.cert
		if got := discoverCandidates([]profile{other}, []profile{host}, nil, d, Release, now); len(got) != 1 || !slices.Equal(got[0].MatchedComponents, []string{"host"}) {
			t.Fatalf("keyboard from a different team or certificate formed a pair: %+v", got)
		}
	}
	badCert := signingCert{discoveryTeam, discoveryTeam, id, now}
	if got := discoverCandidates(nil, nil, []signingCert{badCert}, d, Release, now); len(got) != 0 {
		t.Fatalf("accepted expired signing cert: %+v", got)
	}
}

func TestLegacyPersonalBundleIDs(t *testing.T) {
	for _, tc := range []struct {
		tail    string
		channel Channel
		want    bool
	}{
		{"abcdef", Release, true}, {"abcdef0123456789", Release, true}, {"abcdef.beta", Dev, true},
		{"abcde", Release, false}, {"abcdef01234567890", Release, false}, {"abcdeF", Release, false},
		{"abcdef.beta", Release, false}, {"abcdef", Dev, false}, {"abcdef.beta.beta", Dev, false},
		{"abcdef.keyboard", Release, false}, {"abcdef.beta.extra", Dev, false},
	} {
		if got := legacyPersonal(official+".personal."+tc.tail, tc.channel); got != tc.want {
			t.Errorf("legacyPersonal(%q, %q) = %t, want %t", tc.tail, tc.channel, got, tc.want)
		}
	}
}
