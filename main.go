package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func main() {
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:  "Mypeless",
			Width:  720,
			Height: 520,
			Content: ui.View(func() {
				ui.Column().Style(style.Of(style.Width(style.Fill), style.Height(style.Fill),
					style.Align(style.Center), style.Justify(style.Center))).Children(func() {
					ui.Text(i18n.T(domain.LanguageEnglish, "app.name"))
				})
			}),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
