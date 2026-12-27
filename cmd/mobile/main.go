package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/mobileapp"
)

func main() {
	mygo.App.SetLanguages(mobileapp.SupportedLanguages()...)
	mygo.App.WhenReady(mobileapp.Open)
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
