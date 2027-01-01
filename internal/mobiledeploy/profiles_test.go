package mobiledeploy

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"testing"
	"time"
)

func TestDevelopmentProfileCertificateAndTeam(t *testing.T) {
	now := time.Now()
	team := "ABCDE12345"
	pub, key, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Apple Development: Test", OrganizationalUnit: []string{team}}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(7 * 24 * time.Hour)}
	der, e := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if e != nil {
		t.Fatal(e)
	}
	ids := map[string]bool{fmt.Sprintf("%X", sha1.Sum(der)): true}
	m := dict{"UUID": "test", "TeamIdentifier": []any{team}, "ApplicationIdentifierPrefix": []any{"0123456789."}, "CreationDate": now.Add(-time.Hour), "ExpirationDate": now.Add(time.Hour), "DeveloperCertificates": []any{der}, "Platform": []any{"iOS"}, "ProvisionedDevices": []any{"phone"}, "Entitlements": dict{teamKey: team, "get-task-allow": true, "application-identifier": "0123456789." + official}}
	ps := profiles(m, nil, ids, now)
	if len(ps) != 1 || ps[0].Prefix != "0123456789" || ps[0].Team != team {
		t.Fatal(ps)
	}
	if len(profiles(m, nil, nil, now)) != 0 || len(profiles(m, nil, ids, now.Add(time.Hour))) != 0 {
		t.Fatal("missing identity or expired")
	}
	m["TeamIdentifier"] = []any{"OTHER"}
	if len(profiles(m, nil, ids, now)) != 0 {
		t.Fatal("team mismatch")
	}
}
