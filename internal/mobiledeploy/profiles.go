package mobiledeploy

import (
	"crypto/sha1"
	"crypto/x509"
	"fmt"
	"strings"
	"time"
)

type profile struct {
	Team, Prefix, Cert, UUID, App string
	Expires, CertExpiry           time.Time
	Devices, Platforms            []any
	Ent                           dict
	CMS                           []byte
}

type signingCert struct {
	TeamID, Prefix, CertSHA1 string
	NotAfter                 time.Time
}

func profiles(m dict, cms []byte, ids map[string]bool, now time.Time) []profile {
	return readProfiles(m, cms, ids, now, false)
}

func profilesForDiscovery(m dict, cms []byte, ids map[string]bool, now time.Time) []profile {
	return readProfiles(m, cms, ids, now, true)
}

func developmentCert(raw []byte, ids map[string]bool, now time.Time) (*x509.Certificate, string) {
	id := fmt.Sprintf("%X", sha1.Sum(raw))
	if !ids[id] {
		return nil, ""
	}
	cert, e := x509.ParseCertificate(raw)
	if e != nil || now.Before(cert.NotBefore) || !cert.NotAfter.After(now) || len(cert.Subject.OrganizationalUnit) != 1 || !(strings.HasPrefix(cert.Subject.CommonName, "Apple Development:") || strings.HasPrefix(cert.Subject.CommonName, "iPhone Developer:")) {
		return nil, ""
	}
	return cert, id
}

func readProfiles(m dict, cms []byte, ids map[string]bool, now time.Time, allowExpired bool) []profile {
	var out []profile
	ent, _ := m["Entitlements"].(dict)
	team := str(ent[teamKey])
	created, _ := m["CreationDate"].(time.Time)
	end, _ := m["ExpirationDate"].(time.Time)
	prefix := array(m["ApplicationIdentifierPrefix"])
	if len(prefix) != 1 || !has(m["TeamIdentifier"], team) || created.IsZero() || created.After(now) || !end.After(now) && (!allowExpired || end.IsZero()) || ent["get-task-allow"] != true || m["ProvisionsAllDevices"] == true || len(array(m["ProvisionedDevices"])) == 0 || str(m["UUID"]) == "" {
		return nil
	}
	for _, v := range array(m["DeveloperCertificates"]) {
		raw, _ := v.([]byte)
		cert, id := developmentCert(raw, ids, now)
		if cert == nil || cert.Subject.OrganizationalUnit[0] != team {
			continue
		}
		out = append(out, profile{team, strings.TrimSuffix(str(prefix[0]), "."), id, str(m["UUID"]), str(ent["application-identifier"]), end, cert.NotAfter, array(m["ProvisionedDevices"]), array(m["Platform"]), ent, cms})
	}
	return out
}
