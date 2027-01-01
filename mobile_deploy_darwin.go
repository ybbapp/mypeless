//go:build darwin && !ios

package main

import "github.com/ybbapp/mypeless/internal/mobiledeploy"

func newMobileDeploy() (mobiledeploy.Service, error) {
	return mobiledeploy.New()
}
