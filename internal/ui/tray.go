package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"sync"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
	"github.com/ybbapp/mypeless/internal/updater"
)

// TrayActions configures callbacks and optional icon overrides for SetupTray.
type TrayActions struct {
	Agent            *overlay.AgentPresenter
	Icon             []byte
	IconIsTemplate   bool
	Updater          *updater.Manager
	UpdateFeed       *UpdateFeed
	OnOpenMainWindow func()
	OnHideMainWindow func()
	OnOpenHistory     func()
	OnOpenSettings    func()
	OnOpenDisplays    func()
	OnRestoreDisplays func()
	OnQuit            func()
}

type traySnapshotView struct {
	StatusLabel          string
	RecordLabel          string
	RecordStop           bool
	RecordEnable         bool
	OpenLabel            string
	HideLabel            string
	HistoryLabel         string
	PrefLabel            string
	DisplaysLabel        string
	RestoreDisplaysLabel string
	QuitLabel            string
	Tooltip              string
	Hidden               bool
}

func computeTrayView(tr *i18n.Translator, snap domain.AppSnapshot) traySnapshotView {
	lang := snap.Settings.Language
	if lang == "" {
		lang = domain.LanguageEnglish
	}
	status := capsulePhaseLabel(tr, lang, snap.Capsule)
	recordLabel := t(tr, lang, "tray.start")
	recordStop := snap.Capsule.Phase == domain.CapsuleListening
	if recordStop {
		recordLabel = t(tr, lang, "tray.stop")
	}
	recordEnabled := true
	switch snap.Capsule.Phase {
	case domain.CapsuleTranscribing, domain.CapsulePolishing, domain.CapsuleInjecting:
		recordEnabled = false
	}

	return traySnapshotView{
		StatusLabel:  status,
		RecordLabel:  recordLabel,
		RecordStop:   recordStop,
		RecordEnable: recordEnabled,
		OpenLabel:    t(tr, lang, "tray.open"),
		HideLabel:    t(tr, lang, "tray.hideWindow"),
		HistoryLabel:         t(tr, lang, "tray.history"),
		PrefLabel:            t(tr, lang, "tray.settings"),
		DisplaysLabel:        t(tr, lang, "displayCtrl.tray.open"),
		RestoreDisplaysLabel: t(tr, lang, "displayCtrl.tray.restoreAll"),
		QuitLabel:            t(tr, lang, "tray.quit"),
		Tooltip:      t(tr, lang, "app.name") + " — " + status,
		Hidden:       snap.Settings.HideTrayIcon,
	}
}

// SetupTray installs the macOS menu bar status item and keeps its menu items
// synchronized with ctrl's CapsuleState.Phase and language settings.
func SetupTray(app *mygo.Application, ctrl domain.Controller, tr *i18n.Translator, actions TrayActions) (*mygo.Tray, error) {
	if app == nil {
		app = mygo.App
	}

	initial := domain.AppSnapshot{Settings: domain.DefaultSettings()}
	if ctrl != nil {
		initial = ctrl.Snapshot()
	}
	view := computeTrayView(tr, initial)

	var (
		mu       sync.Mutex
		current  = initial
		tray     *mygo.Tray
		quitting bool
	)

	statusItem := &mygo.MenuItem{
		ID:       "status",
		Label:    view.StatusLabel,
		Disabled: true,
	}
	openItem := &mygo.MenuItem{
		ID:    "open",
		Label: view.OpenLabel,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.OnOpenMainWindow != nil {
				actions.OnOpenMainWindow()
			}
		},
	}
	hideItem := &mygo.MenuItem{
		ID:     "hide",
		Label:  view.HideLabel,
		Hidden: actions.OnHideMainWindow == nil,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.OnHideMainWindow != nil {
				actions.OnHideMainWindow()
			}
		},
	}
	recordItem := &mygo.MenuItem{
		ID:       "record",
		Label:    view.RecordLabel,
		Disabled: !view.RecordEnable,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if ctrl == nil {
				return
			}
			mu.Lock()
			phase := current.Capsule.Phase
			mu.Unlock()
			go func() {
				ctx := context.Background()
				if phase == domain.CapsuleListening {
					_ = ctrl.StopRecording(ctx)
				} else {
					_ = ctrl.StartRecording(ctx, domain.HotkeyPTT)
				}
			}()
		},
	}
	historyItem := &mygo.MenuItem{
		ID:    "history",
		Label: view.HistoryLabel,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.OnOpenHistory != nil {
				actions.OnOpenHistory()
			} else if actions.OnOpenMainWindow != nil {
				actions.OnOpenMainWindow()
			}
		},
	}
	settingsItem := &mygo.MenuItem{
		ID:    "settings",
		Label: view.PrefLabel,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.OnOpenSettings != nil {
				actions.OnOpenSettings()
			} else if actions.OnOpenMainWindow != nil {
				actions.OnOpenMainWindow()
			}
		},
	}
	displaysItem := &mygo.MenuItem{
		ID:     "displays",
		Label:  view.DisplaysLabel,
		Hidden: actions.OnOpenDisplays == nil,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.OnOpenDisplays != nil {
				actions.OnOpenDisplays()
			}
		},
	}
	restoreDisplaysItem := &mygo.MenuItem{
		ID:     "restore_displays",
		Label:  view.RestoreDisplaysLabel,
		Hidden: actions.OnRestoreDisplays == nil,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.OnRestoreDisplays != nil {
				actions.OnRestoreDisplays()
			}
		},
	}
	updateItem := &mygo.MenuItem{
		ID:     "update",
		Label:  TrayUpdateLabel(actions.UpdateFeed.Snapshot(), string(initial.Settings.Language)),
		Hidden: actions.Updater == nil,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.Updater != nil {
				runUpdateAction(actions.Updater)
			}
		},
	}
	quitItem := &mygo.MenuItem{
		ID:    "quit",
		Label: view.QuitLabel,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.OnQuit != nil {
				actions.OnQuit()
				return
			}
			app.Quit()
		},
	}

	agentItem := &mygo.MenuItem{ID: "agent", Label: t(tr, initial.Settings.Language, "agent.tray"), Hidden: true, Click: func(*mygo.MenuItem, *mygo.Window) {
		if actions.Agent != nil {
			actions.Agent.Float()
		}
	}}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		agentItem,
		statusItem,
		mygo.Separator(),
		openItem,
		hideItem,
		recordItem,
		historyItem,
		settingsItem,
		displaysItem,
		restoreDisplaysItem,
		updateItem,
		mygo.Separator(),
		quitItem,
	})

	icon := actions.Icon
	iconTemplate := actions.IconIsTemplate
	if len(icon) == 0 {
		icon = defaultTrayIconPNG()
		iconTemplate = true
	}

	refresh := make(chan struct{}, 1)
	requestRefresh := func() {
		select {
		case refresh <- struct{}{}:
		default:
		}
	}
	createTray := func(tip string) (*mygo.Tray, error) {
		created, err := mygo.NewTray(mygo.TrayOptions{
			ID:             "mypeless-tray",
			Icon:           icon,
			IconIsTemplate: iconTemplate,
			ToolTip:        tip,
			Menu:           menu,
		})
		if err == nil {
			created.OnAppearanceChange(requestRefresh)
		}
		return created, err
	}

	if !view.Hidden {
		t, err := createTray(view.Tooltip)
		if err != nil {
			return nil, err
		}
		tray = t
	}

	ctx, cancel := context.WithCancel(context.Background())
	if actions.Agent != nil {
		states := actions.Agent.Subscribe(ctx)
		go func() {
			visible := false
			for st := range states {
				running := st.Task.Status == "running"
				if running != visible {
					visible = running
					agentItem.SetVisible(visible)
				}
			}
		}()
	}
	if ctrl != nil {
		ch := ctrl.Subscribe(ctx)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case snap, ok := <-ch:
					if !ok {
						return
					}
					mu.Lock()
					current = snap
					isQuitting := quitting
					mu.Unlock()
					if isQuitting {
						return
					}

					next := computeTrayView(tr, snap)
					agentItem.SetLabel(t(tr, snap.Settings.Language, "agent.tray"))
					statusItem.SetLabel(next.StatusLabel)
					openItem.SetLabel(next.OpenLabel)
					hideItem.SetLabel(next.HideLabel)
					recordItem.SetLabel(next.RecordLabel)
					recordItem.SetEnabled(next.RecordEnable)
					historyItem.SetLabel(next.HistoryLabel)
					settingsItem.SetLabel(next.PrefLabel)
					displaysItem.SetLabel(next.DisplaysLabel)
					restoreDisplaysItem.SetLabel(next.RestoreDisplaysLabel)
					quitItem.SetLabel(next.QuitLabel)

					if next.Hidden {
						mu.Lock()
						old := tray
						tray = nil
						mu.Unlock()
						if old != nil {
							old.Destroy()
						}
						continue
					}

					mu.Lock()
					active := tray
					isQuitting = quitting
					mu.Unlock()
					if isQuitting {
						return
					}
					if active == nil {
						created, err := createTray(next.Tooltip)
						if err != nil {
							log.Printf("recreate menu bar tray: %v", err)
							continue
						}
						mu.Lock()
						if quitting {
							mu.Unlock()
							created.Destroy()
							return
						}
						tray = created
						mu.Unlock()
					}
					requestRefresh()
				}
			}
		}()
	}

	// Serialize appearance and update events without holding mu during native calls.
	var updates <-chan updater.UpdateSnapshot
	if actions.UpdateFeed != nil && actions.Updater != nil {
		updates = actions.UpdateFeed.Subscribe(ctx)
	}
	requestRefresh()
	go func() {
		var previous *mygo.Tray
		var badged, dark bool
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-updates:
				if !ok {
					updates = nil
					continue
				}
			case <-refresh:
			}
			mu.Lock()
			active, snap := tray, current
			mu.Unlock()
			if active == nil {
				continue
			}
			up := actions.UpdateFeed.Snapshot()
			lang := snap.Settings.Language
			updateItem.SetLabel(TrayUpdateLabel(up, string(lang)))
			ready := up.Phase == updater.PhaseReadyToRestart
			tip := computeTrayView(tr, snap).Tooltip
			if ready {
				tip += " — " + t(tr, lang, "update.ready", updateVersion(up.TargetVersion))
			}
			active.SetToolTip(tip)
			isDark := ready && active.Dark()
			if active != previous || ready != badged || dark != isDark {
				data, template := trayUpdateIcon(icon, iconTemplate, ready, isDark)
				if err := active.SetIcon(data, template); err != nil {
					log.Printf("update tray icon: %v", err)
					continue
				}
				previous, badged, dark = active, ready, isDark
			}
		}
	}()

	app.OnWillQuit(func(*mygo.QuitEvent) {
		cancel()
		mu.Lock()
		quitting = true
		old := tray
		tray = nil
		mu.Unlock()
		if old != nil {
			old.Destroy()
		}
	})

	mu.Lock()
	initialTray := tray
	mu.Unlock()
	return initialTray, nil
}

type updateActions interface {
	Snapshot() updater.UpdateSnapshot
	RestartToApply()
	CheckNow()
}

func runUpdateAction(actions updateActions) {
	switch actions.Snapshot().Phase {
	case updater.PhaseReadyToRestart:
		actions.RestartToApply()
	case updater.PhaseChecking, updater.PhaseDownloading:
		return
	default:
		actions.CheckNow()
	}
}

func trayUpdateIcon(base []byte, template, ready, dark bool) ([]byte, bool) {
	if !ready {
		return base, template
	}
	return drawTrayIcon(true, dark), false
}

// defaultTrayIconPNG draws a crisp 32x32 anti-aliased monochrome template
// Mypeless brand emblem ("M!") suitable for macOS menu bar Retina displays.
func defaultTrayIconPNG() []byte { return drawTrayIcon(false, false) }

func drawTrayIcon(ready, dark bool) []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	type pt struct{ x, y float64 }
	distSeg := func(px, py float64, a, b pt) float64 {
		vx, vy := b.x-a.x, b.y-a.y
		wx, wy := px-a.x, py-a.y
		l2 := vx*vx + vy*vy
		if l2 == 0 {
			return math.Hypot(wx, wy)
		}
		t := (wx*vx + wy*vy) / l2
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
		return math.Hypot(px-(a.x+t*vx), py-(a.y+t*vy))
	}

	// Folded "M" + sleek "!" capsule & dot (matching Mypeless's app icon mark)
	p0 := pt{4.0, 22.8}
	p1 := pt{8.2, 9.4}
	p2 := pt{13.2, 21.8}
	p3 := pt{18.2, 9.4}
	p4 := pt{22.0, 22.4}
	mRadius := 1.65

	exTop := pt{27.6, 10.2}
	exBot := pt{27.6, 14.8}
	exTopR := 1.45
	exBotR := 1.10
	dotCenter := pt{27.6, 18.6}
	dotRadius := 1.38

	distTapered := func(px, py float64, a, b pt, ra, rb float64) float64 {
		vx, vy := b.x-a.x, b.y-a.y
		wx, wy := px-a.x, py-a.y
		l2 := vx*vx + vy*vy
		t := 0.0
		if l2 > 0 {
			t = (wx*vx + wy*vy) / l2
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
		}
		r := ra + (rb-ra)*t
		return math.Hypot(px-(a.x+t*vx), py-(a.y+t*vy)) - r
	}

	sdf := func(px, py float64) float64 {
		d := distSeg(px, py, p0, p1) - mRadius
		if v := distSeg(px, py, p1, p2) - mRadius; v < d {
			d = v
		}
		if v := distSeg(px, py, p2, p3) - mRadius; v < d {
			d = v
		}
		if v := distSeg(px, py, p3, p4) - mRadius; v < d {
			d = v
		}
		if v := distTapered(px, py, exTop, exBot, exTopR, exBotR); v < d {
			d = v
		}
		if v := math.Hypot(px-dotCenter.x, py-dotCenter.y) - dotRadius; v < d {
			d = v
		}
		return d
	}

	// 4x4 supersampling for smooth Retina edges in monochrome template alpha
	const samples = 4
	for y := range size {
		for x := range size {
			var cov, badge float64
			for sy := range samples {
				for sx := range samples {
					px := float64(x) + (float64(sx)+0.5)/float64(samples)
					py := float64(y) + (float64(sy)+0.5)/float64(samples)
					if ready {
						// Leave a transparent moat around the green dot.
						r := math.Hypot(px-26, py-5)
						if r <= 4 {
							badge++
						}
						if r <= 5.5 {
							continue
						}
					}
					d := sdf(px, py)
					if d <= -0.25 {
						cov += 1.0
					} else if d < 0.25 {
						cov += (0.25 - d) / 0.5
					}
				}
			}
			a := uint8(math.Round((cov / float64(samples*samples)) * 255.0))
			if badge > 0 {
				img.SetNRGBA(x, y, color.NRGBA{0x34, 0xc7, 0x59, uint8(math.Round(badge * 255 / (samples * samples)))})
			} else if a > 0 {
				var ink uint8
				if dark {
					ink = 255
				}
				img.SetNRGBA(x, y, color.NRGBA{ink, ink, ink, a})
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
