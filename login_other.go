//go:build !darwin || ios

package main

import "github.com/egoist/mygo"

func setOpenAtLogin(app *mygo.Application, enabled bool) error {
	return app.SetOpenAtLogin(enabled)
}
