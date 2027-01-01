package mobiledeploy

import (
	"strings"
	"time"
)

func paired(phone, watch Device) bool {
	return phone.Role == "phone" && watch.Role == "watch" && phone.Managed && watch.Managed && phone.Online && watch.Online && watch.PairedPhoneID != "" && (watch.PairedPhoneID == phone.ID || watch.PairedPhoneID == phone.Transport)
}

// A phone's provisioning list never authorizes its companion.
func (p *plan) addWatch(ps []profile, phone, watch Device, now time.Time) {
	if !paired(phone, watch) {
		return
	}
	b := p.Binding
	id := b.Prefix + "." + b.BaseBundleID + suffix["watch"]
	var best profile
	for _, v := range ps {
		if !strings.HasPrefix(v.App, b.Prefix+".") || v.Team != b.TeamID || v.Prefix != b.Prefix || v.Cert != b.CertSHA1 || !has(v.Devices, watch.ID) || !(has(v.Platforms, "watchOS") || has(v.Platforms, "iOS")) || !v.Expires.After(now) || !v.CertExpiry.After(now) || !permits(v.App, id) {
			continue
		}
		if best.UUID == "" || better(v, best, id) {
			best = v
		}
	}
	if best.UUID != "" {
		p.parts["watch"] = best
		p.UUIDs["watch"] = best.UUID
		p.MatchedComponents = append(p.MatchedComponents, "watch")
	}
}
