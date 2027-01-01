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

func candidates(ps []profile, d Device, c Channel, now time.Time) []Candidate {
	seen := map[IOSBinding]bool{}
	var out []Candidate
	for _, p := range ps {
		personal := "com.ybbapp.mypeless." + strings.ToLower(p.Team) + ".remote"
		if c == Dev {
			personal += ".beta"
		}
		for _, base := range []string{c.packageID(), personal} {
			b := IOSBinding{p.Team, p.Cert, p.Prefix, base, "auto"}
			if seen[b] || p.App != p.Prefix+"."+base {
				continue
			}
			seen[b] = true
			if r, e := match(ps, b, d, c, []string{"host", "keyboard", "liveactivity", "share"}, now); e == nil {
				out = append(out, r.Candidate)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].EarliestExpiry.After(out[j].EarliestExpiry) })
	return out
}
