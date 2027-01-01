//go:build !darwin || ios

package mobiledeploy

func platform(string) (Backend, func(), error) { return nil, nil, ErrUnsupported }
