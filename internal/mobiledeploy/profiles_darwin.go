//go:build darwin && !ios

package mobiledeploy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

var identityRE = regexp.MustCompile(`(?m)^\s*\d+\) ([0-9a-fA-F]{40}) "`)

const security = "/usr/bin/security"

func signingIdentities(ctx context.Context) (map[string]bool, error) {
	data, e := run(ctx, security, "find-identity", "-v", "-p", "codesigning")
	if e != nil {
		return nil, e
	}
	ids := map[string]bool{}
	for _, m := range identityRE.FindAllSubmatch(data, -1) {
		ids[strings.ToUpper(string(m[1]))] = true
	}
	return ids, nil
}

func scanProfiles(ctx context.Context) ([]profile, error) {
	ids, e := signingIdentities(ctx)
	if e != nil {
		return nil, e
	}
	return scanVerifiedProfiles(ctx, ids, profiles, time.Now)
}

func scanDiscoveryProfiles(ctx context.Context, now time.Time) (active, historical []profile, certs []signingCert) {
	ids, e := signingIdentities(ctx)
	if e != nil || len(ids) == 0 {
		return nil, nil, nil
	}
	verified, _ := scanVerifiedProfiles(ctx, ids, profilesForDiscovery, func() time.Time { return now })
	for _, p := range verified {
		if p.Expires.After(now) {
			active = append(active, p)
		} else {
			historical = append(historical, p)
		}
	}
	for _, name := range []string{"Apple Development:", "iPhone Developer:"} {
		data, e := run(ctx, security, "find-certificate", "-a", "-c", name, "-p")
		if e == nil {
			certs = append(certs, signingCerts(data, ids, now)...)
		}
	}
	return active, historical, certs
}

func signingCerts(data []byte, ids map[string]bool, now time.Time) []signingCert {
	var out []signingCert
	for {
		block, rest := pem.Decode(data)
		if block == nil {
			return out
		}
		data = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, id := developmentCert(block.Bytes, ids, now)
		if cert == nil || !teamRE.MatchString(cert.Subject.OrganizationalUnit[0]) {
			continue
		}
		team := cert.Subject.OrganizationalUnit[0]
		entry := signingCert{team, team, id, cert.NotAfter}
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
}

func scanVerifiedProfiles(ctx context.Context, ids map[string]bool, parse func(dict, []byte, map[string]bool, time.Time) []profile, now func() time.Time) ([]profile, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return nil, e
	}
	dir, e := os.MkdirTemp("", "profiles-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	roots, e := run(ctx, security, "find-certificate", "-a", "-c", "Apple Root CA", "-p", "/System/Library/Keychains/SystemRootCertificates.keychain")
	if e != nil {
		return nil, e
	}
	ca := filepath.Join(dir, "roots.pem")
	if e = os.WriteFile(ca, roots, 0600); e != nil {
		return nil, e
	}
	file := filepath.Join(dir, "profile")
	seen := map[[32]byte]bool{}
	var result []profile
	for _, base := range []string{"Developer/Xcode/UserData", "MobileDevice"} {
		folder := filepath.Join(home, "Library", base, "Provisioning Profiles")
		entries, _ := os.ReadDir(folder)
		for _, entry := range entries {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			info, e := entry.Info()
			if e != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 || filepath.Ext(entry.Name()) != ".mobileprovision" {
				continue
			}
			cms, e := os.ReadFile(filepath.Join(folder, entry.Name()))
			hash := sha256.Sum256(cms)
			if e != nil || seen[hash] {
				continue
			}
			seen[hash] = true
			if os.WriteFile(file, cms, 0600) != nil {
				continue
			}
			decoded, e := run(ctx, security, "cms", "-D", "-i", file)
			if e != nil {
				continue
			}
			signer := filepath.Join(dir, "signer.pem")
			verified, e := run(ctx, "/usr/bin/openssl", "smime", "-verify", "-binary", "-inform", "DER", "-in", file, "-CAfile", ca, "-purpose", "any", "-signer", signer)
			if e != nil || !bytes.Equal(bytes.TrimSpace(decoded), bytes.TrimSpace(verified)) {
				continue
			}
			raw, e := os.ReadFile(signer)
			if e != nil {
				continue
			}
			block, rest := pem.Decode(raw)
			if block == nil || len(bytes.TrimSpace(rest)) != 0 {
				continue
			}
			cert, e := x509.ParseCertificate(block.Bytes)
			if e != nil || !strings.HasPrefix(cert.Subject.CommonName, "Apple iPhone OS Provisioning Profile Signing") {
				continue
			}
			m, e := plist(decoded)
			if e == nil {
				result = append(result, parse(m, cms, ids, now())...)
			}
		}
	}
	return result, nil
}
