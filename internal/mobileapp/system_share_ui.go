package mobileapp

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type shareHost struct {
	link, name, status string
	last               int64
	rank               int
}

func (a *app) shareHosts() []shareHost {
	var rows []shareHost
	names := map[string]int{}
	for _, link := range a.recent {
		room, err := parsePairing(link)
		if err != nil {
			continue
		}
		meta := a.hostsMeta[link]
		name := meta.HostName
		if name == "" {
			name = room.origin
		}
		names[name]++
		h := shareHost{link, name, "offline", meta.LastConnectedAt, 2}
		if a.connected && !a.reconnecting && room.sameRoom(a.room) {
			h.rank, h.status = 0, "connected"
		} else if a.found[link].online {
			h.rank, h.status = 1, "online"
		}
		rows = append(rows, h)
	}
	for i, h := range rows {
		if names[h.name] > 1 {
			m := a.hostsMeta[h.link]
			suffix := m.ConnectedIP
			if suffix == "" {
				suffix = fmt.Sprintf("#%d", i+1)
			}
			rows[i].name += " · " + strings.TrimSpace(m.OS+" "+suffix)
		}
	}
	slices.SortStableFunc(rows, func(x, y shareHost) int {
		if x.rank != y.rank {
			return cmp.Compare(x.rank, y.rank)
		}
		return cmp.Compare(y.last, x.last)
	})
	return rows
}

func shareSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// Mount exclusively at the root so hidden desktop gestures and editors cannot receive input.
func (a *app) sharePanel() {
	ctx := ui.Current()
	watch(a, a.watchHostsKey, func() {
		if a.watchHostsKey() != "" {
			a.watchHosts()
		}
	})
	type panelKey struct {
		job                                  *shareJob
		phase, target, link                  string
		confirmed, routes                    int
		expanded, attempted, connected, dark bool
	}
	watch(a, func() panelKey {
		j := a.share()
		if j == nil {
			return panelKey{}
		}
		return panelKey{j, j.phase, j.target, a.currentRoomLink(), j.confirmed, a.routes.Get(), j.expanded, j.attempted, a.connected, ctx.Theme().Dark}
	}, func() {
		j := a.share()
		if j == nil {
			return
		}
		th := remotePalette(ctx.Theme().Dark)
		lang := a.resolveLocale(ctx)
		tr := func(key string, args ...any) string { return i18n.T(lang, "mobile.share."+key, args...) }
		label := func(text string) { ui.Text(text).Style(s.TextColor(th.Text), s.FontSize(15), s.NoShrink(true)) }
		b := j.batch
		hosts := a.shareHosts()
		target := j.target
		if target == "" && len(hosts) > 0 {
			target = hosts[0].link
		}
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Background(th.Surface), s.Padding(20), s.Gap(14)).Children(func() {
			row(func() {
				ui.Text(tr("title")).Style(s.Grow(2), s.FontSize(21), s.FontWeight(s.Bold), s.TextColor(th.Text))
				key := "cancel"
				if j.phase == "done" {
					key = "close"
				}
				button(tr(key), a.dismissShare)
			})
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					if j.phase == "done" {
						label(tr(j.reason))
						if j.marked {
							unsent := b.count() - j.confirmed
							if j.transfer != "" {
								unsent--
								label(tr("item", j.confirmed+1))
							}
							label(tr("summary", j.confirmed, b.count(), unsent))
						}
						return
					}
					if j.attempted {
						label(tr("attempted"))
					}
					if b.Text != "" {
						label(tr("chars", utf8.RuneCountInString(b.Text)))
						if strings.ContainsAny(b.Text, "\r\n\t") {
							label(tr("multiline"))
						}
						preview := ui.Text(b.Text).Style(s.TextColor(th.Text), s.FontSize(16))
						if !j.expanded {
							preview.Style(s.MaxLines(2), s.Ellipsis("…"))
						}
					} else {
						var total int64
						images := 0
						for _, f := range b.Files {
							total += f.Size
							if *f.Image {
								images++
							}
						}
						if len(b.Files) > 1 {
							label(tr("files", images, len(b.Files)-images, shareSize(total)))
						}
						if j.expanded || len(b.Files) == 1 {
							for _, f := range b.Files {
								label(f.Name + " · " + shareSize(f.Size))
							}
						}
					}
					if b.Text != "" || len(b.Files) > 1 {
						key := "expand"
						if j.expanded {
							key = "fold"
						}
						row(func() { button(tr(key), func() { j.expanded = !j.expanded; a.refresh() }) })
					}
					if j.active() {
						label(tr(j.phase))
						label(tr("progress", j.confirmed, b.count()))
						return
					}
					if len(hosts) == 0 {
						label(tr("pairHint"))
						return
					}
					for _, h := range hosts {
						selected := h.link == target
						row := ui.Row().Role(ui.RoleButton).Label(h.name).OnClick(func() {
							if !j.active() {
								j.target = h.link
								a.refresh()
							}
						}).Style(s.Width(s.Fill), s.Padding(14), s.Gap(8), s.Radius(12), s.Background(slateControlBg), s.Align(s.Center))
						mark := "○"
						if selected {
							mark = "●"
							row.Style(s.BorderWidth(1), s.BorderColor(accent))
						}
						row.Children(func() {
							ui.Text(mark).Style(s.TextColor(accent))
							ui.Text(h.name).Style(s.Grow(1), s.TextColor(th.Text), s.MaxLines(2))
							ui.Text(tr(h.status)).Style(s.TextColor(th.TextMuted), s.FontSize(13))
						})
					}
				})
			})
			if j.phase != "" {
				return
			}
			if len(hosts) == 0 {
				row(func() { primary(tr("scan"), func() { j.scanning = true; a.refresh(); a.scan() }) })
				return
			}
			if a.connected && a.currentRoomLink() != target {
				label(tr("switch"))
			}
			label(tr("hint"))
			row(func() { primary(tr("send"), func() { a.confirmShare(target) }) })
		})
	})
}
