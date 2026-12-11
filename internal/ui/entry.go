package ui

import (
	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// NewMainView returns the root view function for the Mypeless main window,
// suitable for passing to mygo.WindowOptions{Content: ui.View(NewMainView(...))}.
func NewMainView(ctrl domain.Controller, tr *i18n.Translator, opts MainViewOptions) func() {
	return func() {
		c := mygoui.Current()
		s := newAppState(ctrl, tr, opts, c)
		s.mount()
		renderMainShell(s)
	}
}

// MainWindowOptions builds the default mygo.WindowOptions for Mypeless's main window.
func MainWindowOptions(ctrl domain.Controller, tr *i18n.Translator, opts MainViewOptions) mygo.WindowOptions {
	lang := domain.LanguageEnglish
	if ctrl != nil {
		if l := ctrl.Snapshot().Settings.Language; l != "" {
			lang = l
		}
	}
	return mygo.WindowOptions{
		Title:           t(tr, lang, "app.name"),
		Width:           980,
		Height:          680,
		MinWidth:        820,
		MinHeight:       560,
		TitleBarStyle:   mygo.TitleBarHiddenInset,
		BackgroundColor: "light-dark(#f6f7f9, #121418)",
		StateKey:        "mypeless-main-window",
		Content:         mygoui.View(NewMainView(ctrl, tr, opts)),
	}
}
