package mobiledeploy

import "errors"

var (
	ErrUnsupported = errors.New("mobileDeploy.unsupported")
	ErrInvalid     = errors.New("mobileDeploy.invalid")
	ErrDenied      = errors.New("mobileDeploy.denied")
	ErrBusy        = errors.New("mobileDeploy.busy")
	ErrLocked      = errors.New("mobileDeploy.waitingUnlock")
	ErrExpiry      = errors.New("mobileDeploy.notExtended")
	ErrIdentity    = errors.New("mobileDeploy.identity")
	ErrCooldown    = errors.New("mobileDeploy.cooldown")
	ErrOffline     = errors.New("mobileDeploy.offline")
	ErrArtifact    = errors.New("mobileDeploy.invalidArtifact")
	ErrCommand     = errors.New("mobileDeploy.commandFailed")
	ErrStore       = errors.New("mobileDeploy.store")
	ErrDev         = errors.New("mobileDeploy.devUnavailable")
)

func errorKey(e error) string {
	if e == nil {
		return ""
	}
	for _, v := range []error{ErrUnsupported, ErrInvalid, ErrDenied, ErrBusy, ErrLocked, ErrExpiry, ErrIdentity, ErrCooldown, ErrOffline, ErrArtifact, ErrCommand, ErrStore, ErrDev} {
		if errors.Is(e, v) {
			return v.Error()
		}
	}
	return "mobileDeploy.failed"
}
