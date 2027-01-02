//go:build (!darwin && !windows) || ios

package mobiledeploy

func platform(string, *headlessBackend) (Backend, func(), error) { return nil, nil, ErrUnsupported }
