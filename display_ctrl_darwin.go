//go:build darwin && !ios

package main

import "github.com/ybbapp/mypeless/internal/displayctrl"

func newDisplayControl() *displayctrl.Service {
	return displayctrl.NewService()
}
