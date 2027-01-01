package mobileapp

import (
	"github.com/ybbapp/mypeless/internal/i18n"
	"strings"
	"testing"
)

func TestSystemSharePanel(t *testing.T) {
	other := strings.Replace(shareLink, "1234", "abcd", 1)
	v := render(t, func(a *app) {
		a.settings = true
		a.room, _ = parsePairing(shareLink)
		a.hostSelect = hostSelectionPref{hostSelectModeManual, shareLink}
		a.recent = []string{other, shareLink}
		a.hostsMeta = map[string]recentHost{shareLink: {HostName: "Office"}, other: {HostName: "Home"}}
		a.shares.queue = []*shareJob{{batch: shareFixture()}}
	})
	a := v.remote
	if a.shareHosts()[0].link != shareLink {
		t.Fatal("connected host must lead")
	}
	v.click("Home")
	if a.share().target != other || a.hostSelect.ManualHost != shareLink || a.currentRoomLink() != shareLink {
		t.Fatal("selection leaked")
	}
	v.click(i18n.T(a.uiLang, "mobile.share.expand"))
	if !a.share().expanded {
		t.Fatal("preview collapsed")
	}
	v.click(i18n.T(a.uiLang, "mobile.share.cancel"))
	if a.share() != nil || !a.settings {
		t.Fatal("settings not restored")
	}
}
