package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// TrayActions configures callbacks and optional icon overrides for SetupTray.
type TrayActions struct {
	Icon             []byte
	IconIsTemplate   bool
	OnOpenMainWindow func()
	OnHideMainWindow func()
	OnOpenHistory    func()
	OnOpenSettings   func()
	OnOpenAsk        func()
	OnQuit           func()
}

type traySnapshotView struct {
	StatusLabel  string
	RecordLabel  string
	RecordStop   bool
	RecordEnable bool
	OpenLabel    string
	HideLabel    string
	AskLabel     string
	AskVisible   bool
	HistoryLabel string
	PrefLabel    string
	QuitLabel    string
	Tooltip      string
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
		AskLabel:     t(tr, lang, "tray.ask"),
		AskVisible:   snap.Settings.AskEnabled,
		HistoryLabel: t(tr, lang, "tray.history"),
		PrefLabel:    t(tr, lang, "tray.settings"),
		QuitLabel:    t(tr, lang, "tray.quit"),
		Tooltip:      t(tr, lang, "app.name") + " — " + status,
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
		mu      sync.Mutex
		current = initial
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
	askItem := &mygo.MenuItem{
		ID:     "ask",
		Label:  view.AskLabel,
		Hidden: !view.AskVisible,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if actions.OnOpenAsk != nil {
				actions.OnOpenAsk()
				return
			}
			if ctrl != nil {
				go func() { _ = ctrl.OpenAsk(context.Background()) }()
			}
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

	menu := mygo.NewMenu([]*mygo.MenuItem{
		statusItem,
		mygo.Separator(),
		openItem,
		hideItem,
		recordItem,
		askItem,
		historyItem,
		settingsItem,
		mygo.Separator(),
		quitItem,
	})

	icon := actions.Icon
	iconTemplate := actions.IconIsTemplate
	if len(icon) == 0 {
		icon = defaultTrayIconPNG()
		iconTemplate = true
	}

	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "mypeless-tray",
		Icon:           icon,
		IconIsTemplate: iconTemplate,
		ToolTip:        view.Tooltip,
		Menu:           menu,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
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
					mu.Unlock()

					next := computeTrayView(tr, snap)
					statusItem.SetLabel(next.StatusLabel)
					openItem.SetLabel(next.OpenLabel)
					hideItem.SetLabel(next.HideLabel)
					recordItem.SetLabel(next.RecordLabel)
					recordItem.SetEnabled(next.RecordEnable)
					askItem.SetLabel(next.AskLabel)
					askItem.SetVisible(next.AskVisible)
					historyItem.SetLabel(next.HistoryLabel)
					settingsItem.SetLabel(next.PrefLabel)
					quitItem.SetLabel(next.QuitLabel)
					tray.SetToolTip(next.Tooltip)
				}
			}
		}()
	}

	app.OnWillQuit(func(*mygo.QuitEvent) {
		cancel()
		tray.Destroy()
	})

	return tray, nil
}

// defaultTrayIconPNG draws a crisp 32x32 monochrome template microphone icon
// suitable for macOS menu bar Retina displays.
func defaultTrayIconPNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	ink := image.NewUniform(color.NRGBA{A: 255})

	// Microphone capsule body
	draw.Draw(img, image.Rect(12, 5, 20, 17), ink, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(13, 4, 19, 18), ink, image.Point{}, draw.Src)
	// Outer U-arc
	draw.Draw(img, image.Rect(8, 12, 10, 18), ink, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(22, 12, 24, 18), ink, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(9, 18, 23, 20), ink, image.Point{}, draw.Src)
	// Stem & base
	draw.Draw(img, image.Rect(15, 20, 17, 25), ink, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(11, 25, 21, 27), ink, image.Point{}, draw.Src)

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
