package mobileapp

import (
	"cmp"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const (
	hostSelectionSecretKey = "mobile-host-selection"
	hostSelectModeAuto     = "auto"
	hostSelectModeManual   = "manual"
)

type hostSelectionPref struct {
	Mode       string `json:"mode"`
	ManualHost string `json:"manualHost,omitempty"`
}

func normalizeHostSelectMode(mode, manualHost string) string {
	if mode == hostSelectModeManual && strings.TrimSpace(manualHost) != "" {
		return hostSelectModeManual
	}
	return hostSelectModeAuto
}

func (remote *app) loadHostSelection(get func(string) ([]byte, error)) {
	if get == nil {
		return
	}
	data, err := get(hostSelectionSecretKey)
	if err != nil {
		if errors.Is(err, mygo.ErrSecretNotFound) {
			remote.hostSelect = hostSelectionPref{Mode: hostSelectModeAuto}
		}
		return
	}
	var pref hostSelectionPref
	if json.Unmarshal(data, &pref) != nil {
		remote.hostSelect = hostSelectionPref{Mode: hostSelectModeAuto}
		return
	}
	pref.ManualHost = strings.TrimSpace(pref.ManualHost)
	pref.Mode = normalizeHostSelectMode(pref.Mode, pref.ManualHost)
	if pref.Mode == hostSelectModeAuto {
		pref.ManualHost = ""
	}
	remote.hostSelect = pref
}

func (remote *app) saveHostSelection() {
	pref := remote.hostSelect
	pref.Mode = normalizeHostSelectMode(pref.Mode, pref.ManualHost)
	if pref.Mode == hostSelectModeAuto {
		pref.ManualHost = ""
	}
	remote.hostSelect = pref
	if remote.saveHostSelectionFn != nil {
		remote.saveHostSelectionFn(pref)
		return
	}
	if remote.window == nil {
		return
	}
	data, _ := json.Marshal(pref)
	go mygo.Secrets.Set(hostSelectionSecretKey, data)
}

func (remote *app) hostSelectionMode() string {
	if remote.hostSelect.Mode == hostSelectModeManual && remote.hostSelect.ManualHost != "" && slices.Contains(remote.recent, remote.hostSelect.ManualHost) {
		return hostSelectModeManual
	}
	return hostSelectModeAuto
}

func (remote *app) isManualHost(link string) bool {
	return link != "" && remote.hostSelectionMode() == hostSelectModeManual && remote.hostSelect.ManualHost == link
}

// isTailscaleIP reports whether raw parses to a CGNAT / Tailscale address (100.64.0.0/10).
func isTailscaleIP(raw string) bool {
	return isCGNATIP(net.ParseIP(strings.TrimSpace(raw)))
}

// pickBestHost selects the best host to connect to:
// 1. If a manually remembered host is in candidates and online (or not yet proven offline), prefer it.
// 2. Otherwise (auto mode, OR manual host is explicitly offline and another host IS online),
//    rank by: same-subnet LAN online (lowest latency) > Tailscale / other direct online (lowest latency)
//    > most recently active (earlier index in candidates).
func pickBestHost(candidates []string, found map[string]hostRoute, mode, manualHost string) string {
	if len(candidates) == 0 {
		return ""
	}
	anyOtherOnline := false
	for _, link := range candidates {
		if link != manualHost && found[link].online {
			anyOtherOnline = true
			break
		}
	}
	if mode == hostSelectModeManual && manualHost != "" && slices.Contains(candidates, manualHost) {
		route, checked := found[manualHost]
		if route.online || !checked || !anyOtherOnline {
			return manualHost
		}
	}
	best := candidates[0]
	bestRoute := found[best]
	for _, link := range candidates[1:] {
		route := found[link]
		if compareRoutes(route, bestRoute) < 0 {
			best = link
			bestRoute = route
		}
	}
	return best
}

func (remote *app) preferredHostLink() string {
	return pickBestHost(remote.recent, remote.found, remote.hostSelectionMode(), remote.hostSelect.ManualHost)
}

func (remote *app) selectHostFromMenu(link string) {
	remote.hostMenuOpen = false
	if link == "" {
		return
	}
	remote.hostSelect = hostSelectionPref{Mode: hostSelectModeManual, ManualHost: link}
	remote.saveHostSelection()
	// Switching computers explicitly in the host App restores keyboard followHost.
	remote.ime.selected = ""
	remote.syncIME()
	if remote.connected && !remote.reconnecting && link == remote.currentRoomLink() {
		remote.refresh()
		return
	}
	remote.openPairing(link)
}

func (remote *app) restoreAutoHostSelection() {
	remote.hostMenuOpen = false
	remote.hostSelect = hostSelectionPref{Mode: hostSelectModeAuto}
	remote.saveHostSelection()
	remote.ime.selected = ""
	remote.syncIME()
	best := remote.preferredHostLink()
	if best == "" {
		remote.refresh()
		return
	}
	if remote.connected && !remote.reconnecting && best == remote.currentRoomLink() {
		remote.refresh()
		return
	}
	remote.openPairing(best)
}

// maybeAutoSwitchHost runs after fresh watchHosts() probes complete. It never
// interrupts a healthy connected session, settings, camera scan, LAN browser,
// or an explicit user disconnect without an active host menu / auto-connect need.
func (remote *app) maybeAutoSwitchHost(found map[string]hostRoute) {
	if remote.share() != nil || remote.shares.startup != nil {
		return
	}
	if remote.settings || remote.backgrounded || remote.scanner != nil || remote.lan.open {
		return
	}
	if len(remote.recent) == 0 {
		return
	}
	if remote.connected && !remote.reconnecting {
		return
	}
	if remote.userDisconnected {
		return
	}
	best := pickBestHost(remote.recent, found, remote.hostSelectionMode(), remote.hostSelect.ManualHost)
	if best == "" || !found[best].online {
		return
	}
	current := remote.currentRoomLink()
	if best == current && (remote.connecting || remote.reconnecting) {
		return
	}
	if remote.connecting || remote.reconnecting {
		// Current target failed or is not the better online host; switch immediately.
		curRoute, curChecked := found[current]
		if curChecked && !curRoute.online {
			logConn("auto-select switching from offline %s to online %s", current, best)
			remote.openPairing(best)
		}
		return
	}
	// Disconnected without an explicit manual disconnect -> auto-connect to best online host.
	if remote.hostSelectionMode() == hostSelectModeAuto {
		remote.openPairing(best)
	}
}

func (remote *app) hostModeShortLabel() string {
	if remote.hostSelectionMode() == hostSelectModeManual {
		return "已固定"
	}
	return "自动"
}

func (remote *app) sortCandidatesWithFound(links []string, found map[string]hostRoute) []string {
	out := slices.Clone(links)
	manual := remote.hostSelect.ManualHost
	isManual := remote.hostSelectionMode() == hostSelectModeManual
	slices.SortStableFunc(out, func(a, b string) int {
		if isManual {
			aMan := a == manual && (found[a].online || found[a].latency == 0)
			bMan := b == manual && (found[b].online || found[b].latency == 0)
			if aMan != bMan {
				if aMan {
					return -1
				}
				return 1
			}
		}
		if c := compareRoutes(found[a], found[b]); c != 0 {
			return c
		}
		return cmp.Compare(slices.Index(remote.recent, a), slices.Index(remote.recent, b))
	})
	return out
}

func unixMillis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
