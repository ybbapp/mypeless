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

func profiles(m dict, cms []byte, ids map[string]bool, now time.Time) []profile {
	var out []profile
	ent, _ := m["Entitlements"].(dict)
	team := str(ent[teamKey])
	created, _ := m["CreationDate"].(time.Time)
	end, _ := m["ExpirationDate"].(time.Time)
	prefix := array(m["ApplicationIdentifierPrefix"])
	if len(prefix) != 1 || !has(m["TeamIdentifier"], team) || created.IsZero() || created.After(now) || !end.After(now) || ent["get-task-allow"] != true || m["ProvisionsAllDevices"] == true || len(array(m["ProvisionedDevices"])) == 0 || str(m["UUID"]) == "" {
		return nil
	}
	for _, v := range array(m["DeveloperCertificates"]) {
		raw, _ := v.([]byte)
		id := fmt.Sprintf("%X", sha1.Sum(raw))
		if !ids[id] {
			continue
		}
		cert, e := x509.ParseCertificate(raw)
		if e != nil || now.Before(cert.NotBefore) || !cert.NotAfter.After(now) || len(cert.Subject.OrganizationalUnit) != 1 || cert.Subject.OrganizationalUnit[0] != team || !(strings.HasPrefix(cert.Subject.CommonName, "Apple Development:") || strings.HasPrefix(cert.Subject.CommonName, "iPhone Developer:")) {
			continue
		}
		out = append(out, profile{team, strings.TrimSuffix(str(prefix[0]), "."), id, str(m["UUID"]), str(ent["application-identifier"]), end, cert.NotAfter, array(m["ProvisionedDevices"]), array(m["Platform"]), ent, cms})
	}
	return out
}
