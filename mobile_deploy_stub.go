//go:build (!darwin && !windows) || ios

package main

import (
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
)

func newMobileDeploy(domain.SecretStore) (mobiledeploy.Service, error) {
	return nil, nil
}
