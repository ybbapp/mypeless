package ui

import (
	"fmt"
	"math"
	"slices"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/cluster"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type ClusterPanelOptions struct {
	Config     domain.ClusterConfig
	State      domain.ClusterStateSnapshot
	Apply      func(domain.ClusterConfig)
	SwitchHost func(string, string)
}

func ClusterPanel(tr *i18n.Translator, lang domain.Language, opts ClusterPanelOptions) {
	label := func(key string, args ...any) string { return t(tr, lang, "cluster."+key, args...) }
	config := opts.Config
	if config.Role == "" {
		config.Role = domain.ClusterOff
	}
	if len(opts.State.Hosts) > 0 {
		config.Placements = opts.State.Hosts
	}
	hosts := slices.Clone(config.Placements)
	role := mygoui.NewSignal(config.Role)
	address, token := mygoui.NewSignal(config.HubAddress), mygoui.NewSignal(config.PairToken)
	clipboard := mygoui.NewSignal(config.ClipboardSync)
	revision := mygoui.NewSignal(0)
	redraw := func() { revision.Set(revision.Peek() + 1) }
	anchors := make([]int, len(hosts))
	for index, host := range hosts {
		if host.ID == config.SelfID {
			for other := range anchors {
				anchors[other] = index
			}
		}
	}
	mygoui.Column().Style(style.Gap(10), style.Padding(12)).Children(func() {
		mygoui.DynamicOn(role.Get, func(current domain.ClusterRole) {
			mygoui.Row().Style(style.Gap(6)).Children(func() {
				for _, mode := range []domain.ClusterRole{domain.ClusterOff, domain.ClusterHub, domain.ClusterSpoke} {
					name := label(string(mode))
					if current == mode {
						mygoui.PrimaryButton(name).Label(name)
					} else {
						mygoui.Button(name).Label(name).OnClick(func() { role.Set(mode) })
					}
				}
			})
			if current == domain.ClusterOff {
				return
			}
			mygoui.Row().Style(style.Gap(8)).Children(func() {
				mygoui.TextInput(address).Placeholder(label("address")).Label(label("address")).Style(style.Grow(1))
				mygoui.TextInput(token).Password(current == domain.ClusterSpoke).Placeholder(label("token")).Label(label("token"))
			})
			if current != domain.ClusterHub {
				return
			}
			mygoui.Switch(clipboard, label("sync")).Label(label("sync"))
			mygoui.DynamicOn(revision.Get, func(int) {
				clusterMap(hosts, opts.State.ActiveHostID)
				for index, host := range hosts {
					member := &hosts[index]
					status := label("offline")
					if host.Online {
						status = label("online")
					}
					mygoui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
						mygoui.Text(fmt.Sprintf("%s · %s · %.0f×%.0f · %s", host.Name, host.OS, host.Width, host.Height, status)).Style(style.Grow(1))
						mygoui.Button(label("target", host.Name)).Disabled(!host.Online || opts.SwitchHost == nil).OnClick(func() { opts.SwitchHost(host.ID, "manual") })
					})
					adjust := func(key string, value float64, change func(float64)) {
						mygoui.Text(label(key, value))
						for _, step := range []float64{-1, 1} {
							symbol := "−"
							if step > 0 {
								symbol = "+"
							}
							mygoui.Button(symbol).Label(host.Name + " " + label(key, value) + " " + symbol).OnClick(func() { change(step); redraw() })
						}
					}
					mygoui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
						adjust("angle", host.AzimuthDeg, func(step float64) { member.AzimuthDeg = math.Remainder(host.AzimuthDeg+step*5, 360) })
						if host.ID == config.SelfID || len(hosts) < 2 {
							return
						}
						if anchors[index] == index {
							anchors[index] = (index + 1) % len(hosts)
						}
						anchor := hosts[anchors[index]]
						if host.X == anchor.X+anchor.Width || host.X+host.Width == anchor.X {
							adjust("offset", host.Y-anchor.Y, func(step float64) { member.Y += step * 10 })
						} else {
							adjust("offset", host.X-anchor.X, func(step float64) { member.X += step * 10 })
						}
					})
					if host.ID == config.SelfID || len(hosts) < 2 {
						continue
					}
					mygoui.Row().Style(style.Gap(6)).Children(func() {
						anchor := hosts[anchors[index]]
						mygoui.Button(label("anchor", anchor.Name)).OnClick(func() {
							anchors[index] = (anchors[index] + 1) % len(hosts)
							redraw()
						})
						for _, side := range []domain.ClusterEdge{cluster.LeftOf, cluster.RightOf, cluster.Above, cluster.Below} {
							name := label(string(side))
							mygoui.Button(name).Label(host.Name + " " + name).OnClick(func() { *member = cluster.Layout{Side: side}.Place(anchor, host); redraw() })
						}
					})
				}
			})
		})
		mygoui.PrimaryButton(label("apply")).Disabled(opts.Apply == nil).OnClick(func() {
			config.Role, config.HubAddress, config.PairToken = role.Peek(), address.Peek(), token.Peek()
			config.ClipboardSync, config.Placements = clipboard.Peek(), slices.Clone(hosts)
			opts.Apply(config)
		})
	})
}

func clusterMap(hosts []domain.ClusterHost, active string) {
	if len(hosts) == 0 {
		return
	}
	left, top, right, bottom := hosts[0].X, hosts[0].Y, hosts[0].X, hosts[0].Y
	for _, host := range hosts {
		left, top = min(left, host.X), min(top, host.Y)
		right, bottom = max(right, host.X+host.Width), max(bottom, host.Y+host.Height)
	}
	scale := min(440/max(1, right-left), 150/max(1, bottom-top))
	mygoui.Column().Style(style.Height(166), style.Background(style.Palette.Background), style.Radius(8)).Children(func() {
		for _, host := range hosts {
			border := style.Palette.Border
			if host.ID == active {
				border = style.Palette.Text
			}
			mygoui.Column().Style(style.Position(style.Absolute), style.Left(8+(host.X-left)*scale), style.Top(8+(host.Y-top)*scale),
				style.Width(max(1, host.Width*scale-2)), style.Height(max(1, host.Height*scale-2)), style.Background(style.Palette.Surface),
				style.BorderWidth(2), style.BorderColor(border), style.Radius(6), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				mygoui.Text(host.Name).Style(style.SingleLine(true))
			})
		}
	})
}
