//go:build darwin && !ios

package main

import (
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
)

func newMobileDeploy(secrets domain.SecretStore) (mobiledeploy.Service, error) {
	return mobiledeploy.New(mobiledeploy.Options{Secrets: secrets})
}
