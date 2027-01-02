package mobiledeploy

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	teamKey  = "com.apple.developer.team-identifier"
	groupKey = "com.apple.security.application-groups"
	chainKey = "keychain-access-groups"
)

var bundleRE = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
var teamRE = regexp.MustCompile(`^[A-Z0-9]{10}$`)
var certRE = regexp.MustCompile(`^[A-F0-9]{40}$`)
var legacyPersonalRE = regexp.MustCompile(`^com\.ybbapp\.mypeless\.remote\.personal\.[a-f0-9]{6,16}$`)

func (b IOSBinding) valid(c Channel) bool {
	return teamRE.MatchString(b.TeamID) && teamRE.MatchString(b.Prefix) && certRE.MatchString(b.CertSHA1) && bundleRE.MatchString(b.BaseBundleID) && strings.HasSuffix(b.BaseBundleID, ".beta") == (c == Dev) && slices.Contains([]string{"", "auto", "group", "keychain"}, b.Storage)
}

func shared(base string) string {
	switch base {
	case official:
		return "com.ybbapp.mypeless.ime.config"
	case official + ".beta":
		return "com.ybbapp.mypeless.ime.config.beta"
	}
	return base + ".ime.config"
}

func permits(pattern, id string) bool {
	return pattern == id || strings.HasSuffix(pattern, "*") && strings.HasPrefix(id, strings.TrimSuffix(pattern, "*"))
}

func chainAllowed(p profile, id string) bool {
	for _, g := range array(p.Ent[chainKey]) {
		if permits(str(g), id) {
			return true
		}
	}
	return false
}

type Candidate struct {
	Binding                       IOSBinding
	MatchedComponents             []string
	EarliestExpiry, ProfileExpiry time.Time
	ProvisionedUDIDs              []string
	UUIDs                         map[string]string
}

type plan struct {
	Candidate
	parts map[string]profile
	group string
}

func earlier(a, b time.Time) time.Time {
	if a.IsZero() || b.Before(a) {
		return b
	}
	return a
}

func match(ps []profile, b IOSBinding, d Device, c Channel, components []string, now time.Time) (plan, error) {
	r := plan{Candidate: Candidate{Binding: b, UUIDs: map[string]string{}}, parts: map[string]profile{}}
	if !b.valid(c) {
		return r, ErrIdentity
	}
	group := "group.com.ybbapp.mypeless.ime"
	if c == Dev {
		group += ".beta"
	}
	for _, name := range components {
		required := name == "host" || name == "keyboard"
		if name == "watch" || name == "liveactivity" && !supportsLive(d.OSVersion) {
			continue
		}
		id := b.Prefix + "." + b.BaseBundleID + suffix[name]
		var best profile
		for _, p := range ps {
			if !strings.HasPrefix(p.App, b.Prefix+".") || p.Team != b.TeamID || p.Cert != b.CertSHA1 || p.Prefix != b.Prefix || !has(p.Devices, d.ID) || !has(p.Platforms, "iOS") || !p.Expires.After(now) || !p.CertExpiry.After(now) || !permits(p.App, id) {
				continue
			}
			if required && (!chainAllowed(p, id) || !chainAllowed(p, b.Prefix+"."+shared(b.BaseBundleID)) || b.Storage == "group" && !has(p.Ent[groupKey], group)) {
				continue
			}
			if best.UUID == "" || better(p, best, id) {
				best = p
			}
		}
		if best.UUID == "" {
			if required {
				return r, ErrIdentity
			}
			continue
		}
		r.parts[name] = best
		r.UUIDs[name] = best.UUID
		r.MatchedComponents = append(r.MatchedComponents, name)
		r.ProfileExpiry = earlier(r.ProfileExpiry, best.Expires)
		r.EarliestExpiry = earlier(r.ProfileExpiry, best.CertExpiry)
	}
	if len(r.parts) < 2 || r.parts["host"].UUID == "" || r.parts["keyboard"].UUID == "" {
		return r, ErrIdentity
	}
	for _, v := range r.parts["host"].Devices {
		ok := true
		for _, p := range r.parts {
			ok = ok && has(p.Devices, str(v))
		}
		if ok {
			r.ProvisionedUDIDs = append(r.ProvisionedUDIDs, str(v))
		}
	}
	r.Binding.Storage = "keychain"
	if b.Storage != "keychain" && has(r.parts["host"].Ent[groupKey], group) && has(r.parts["keyboard"].Ent[groupKey], group) {
		r.group = group
		r.Binding.Storage = "group"
	}
	return r, nil
}

func better(a, b profile, id string) bool {
	if (a.App == id) != (b.App == id) {
		return a.App == id
	}
	if !a.Expires.Equal(b.Expires) {
		return a.Expires.After(b.Expires)
	}
	return a.UUID < b.UUID
}

func teamBundleID(team string, c Channel) string {
	base := "com.ybbapp.mypeless." + strings.ToLower(team) + ".remote"
	if c == Dev {
		base += ".beta"
	}
	return base
}

func legacyPersonal(base string, c Channel) bool {
	if c == Dev {
		root, ok := strings.CutSuffix(base, ".beta")
		return ok && legacyPersonalRE.MatchString(root)
	}
	return legacyPersonalRE.MatchString(base)
}

func profileBinding(p profile, c Channel) (IOSBinding, bool) {
	app, ok := strings.CutPrefix(p.App, p.Prefix+".")
	base := strings.TrimSuffix(app, suffix["keyboard"])
	b := IOSBinding{p.Team, p.Cert, p.Prefix, base, "auto"}
	return b, ok && b.valid(c) && (base == c.packageID() || base == teamBundleID(p.Team, c) || legacyPersonal(base, c))
}

func discoveryProfileMatches(p profile, b IOSBinding, d Device, id string, now time.Time) bool {
	return p.UUID != "" && !p.Expires.IsZero() && p.CertExpiry.After(now) &&
		p.Team == b.TeamID && p.Prefix == b.Prefix && p.Cert == b.CertSHA1 &&
		has(p.Devices, d.ID) && has(p.Platforms, "iOS") && strings.HasPrefix(p.App, b.Prefix+".") && permits(p.App, id) &&
		chainAllowed(p, id) && chainAllowed(p, b.Prefix+"."+shared(b.BaseBundleID))
}

func candidates(ps []profile, d Device, c Channel, now time.Time) []Candidate {
	seen := map[IOSBinding]bool{}
	var out []Candidate
	for _, p := range ps {
		b, ok := profileBinding(p, c)
		if !ok || seen[b] {
			continue
		}
		if legacyPersonal(b.BaseBundleID, c) {
			if !p.Expires.After(now) || !discoveryProfileMatches(p, b, d, p.App, now) {
				continue
			}
		} else if p.App != b.Prefix+"."+b.BaseBundleID {
			continue
		}
		seen[b] = true
		if r, e := match(ps, b, d, c, []string{"host", "keyboard", "liveactivity", "share"}, now); e == nil {
			out = append(out, r.Candidate)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].EarliestExpiry.After(out[j].EarliestExpiry) })
	return out
}

func historicalCandidate(ps []profile, b IOSBinding, d Device, now time.Time) (Candidate, bool) {
	choose := func(id string) (best profile) {
		for _, p := range ps {
			if discoveryProfileMatches(p, b, d, id, now) && (best.UUID == "" || better(p, best, id)) {
				best = p
			}
		}
		return best
	}
	hostID := b.Prefix + "." + b.BaseBundleID
	host := choose(hostID)
	if host.UUID == "" {
		return Candidate{}, false
	}
	keyboard := choose(hostID + suffix["keyboard"])
	if keyboard.UUID == "" && host.App != hostID || keyboard.UUID != "" && host.Expires.After(now) && keyboard.Expires.After(now) {
		return Candidate{}, false
	}
	r := Candidate{
		Binding:           b,
		MatchedComponents: []string{"host"},
		UUIDs:             map[string]string{"host": host.UUID},
		ProfileExpiry:     host.Expires,
		EarliestExpiry:    earlier(host.Expires, host.CertExpiry),
	}
	if keyboard.UUID != "" {
		r.MatchedComponents = append(r.MatchedComponents, "keyboard")
		r.UUIDs["keyboard"] = keyboard.UUID
		r.ProfileExpiry = earlier(r.ProfileExpiry, keyboard.Expires)
		r.EarliestExpiry = earlier(r.EarliestExpiry, earlier(keyboard.Expires, keyboard.CertExpiry))
	}
	for _, udid := range host.Devices {
		if keyboard.UUID == "" || has(keyboard.Devices, str(udid)) {
			r.ProvisionedUDIDs = append(r.ProvisionedUDIDs, str(udid))
		}
	}
	return r, true
}

func discoverCandidates(active, historical []profile, certs []signingCert, d Device, c Channel, now time.Time) []Candidate {
	out := candidates(active, d, c, now)
	seen := map[IOSBinding]bool{}
	type identity struct{ team, cert string }
	covered := map[identity]bool{}
	record := func(b IOSBinding) {
		b.Storage = "auto"
		seen[b] = true
		covered[identity{b.TeamID, b.CertSHA1}] = true
	}
	for _, candidate := range out {
		record(candidate.Binding)
	}
	known := append(slices.Clone(active), historical...)
	var renewable []Candidate
	for _, p := range known {
		b, ok := profileBinding(p, c)
		if !ok || seen[b] || !discoveryProfileMatches(p, b, d, p.App, now) {
			continue
		}
		if r, ok := historicalCandidate(known, b, d, now); ok {
			record(b)
			renewable = append(renewable, r)
		}
	}
	sort.SliceStable(renewable, func(i, j int) bool { return renewable[i].ProfileExpiry.After(renewable[j].ProfileExpiry) })
	out = append(out, renewable...)
	for _, cert := range certs {
		b := IOSBinding{cert.TeamID, cert.CertSHA1, cert.Prefix, teamBundleID(cert.TeamID, c), "auto"}
		if !cert.NotAfter.After(now) || !b.valid(c) || covered[identity{b.TeamID, b.CertSHA1}] {
			continue
		}
		record(b)
		out = append(out, Candidate{Binding: b})
	}
	return out
}
