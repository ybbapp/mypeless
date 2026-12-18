package updater

import (
	"context"

	"github.com/egoist/mygo"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

type MyGoBackend struct{}

func (MyGoBackend) Enabled() bool { return !buildinfo.IsBeta() && mygo.Updater.Enabled() }

func (MyGoBackend) Check(ctx context.Context) (*Release, error) {
	update, err := mygo.Updater.Check(ctx)
	if err != nil || update == nil {
		return nil, err
	}
	return &Release{Version: update.Version, Notes: update.Notes, Install: update.Install}, nil
}

func (MyGoBackend) Relaunch() { mygo.App.Relaunch() }
