package mobiledeploy

import (
	"context"
	"errors"
)

var (
	ErrUnsupported         = errors.New("mobileDeploy.unsupported")
	ErrInvalid             = errors.New("mobileDeploy.invalid")
	ErrDenied              = errors.New("mobileDeploy.denied")
	ErrBusy                = errors.New("mobileDeploy.busy")
	ErrLocked              = errors.New("mobileDeploy.waitingUnlock")
	ErrExpiry              = errors.New("mobileDeploy.notExtended")
	ErrIdentity            = errors.New("mobileDeploy.identity")
	ErrCooldown            = errors.New("mobileDeploy.cooldown")
	ErrOffline             = errors.New("mobileDeploy.offline")
	ErrArtifact            = errors.New("mobileDeploy.invalidArtifact")
	ErrCommand             = errors.New("mobileDeploy.commandFailed")
	ErrStore               = errors.New("mobileDeploy.store")
	ErrDev                 = errors.New("mobileDeploy.devUnavailable")
	ErrAuth2FARequired     = errors.New("mobileDeploy.auth2FARequired")
	ErrAuthInvalid         = errors.New("mobileDeploy.authInvalid")
	ErrAuthRequired        = errors.New("mobileDeploy.authRequired")
	ErrAccountLocked       = errors.New("mobileDeploy.accountLocked")
	ErrAnisetteUnavailable = errors.New("mobileDeploy.anisetteUnavailable")
	ErrAnisetteResync      = errors.New("mobileDeploy.anisetteResync")
	ErrGSARateLimited      = errors.New("mobileDeploy.gsaRateLimited")
	ErrUSBMuxUnavailable   = errors.New("mobileDeploy.usbmuxUnavailable")
	ErrDeviceUnpaired      = errors.New("mobileDeploy.deviceUnpaired")
	ErrDeviceLocked        = errors.New("mobileDeploy.deviceLocked")
	ErrDeveloperMode       = errors.New("mobileDeploy.developerMode")
	ErrAppIDLimit          = errors.New("mobileDeploy.appIDLimit")
	ErrCertLimit           = errors.New("mobileDeploy.certLimit")
)

var helperErrors = map[string]error{
	"auth_2fa_required": ErrAuth2FARequired, "auth_invalid_credentials": ErrAuthInvalid,
	"auth_session_expired": ErrAuthRequired, "auth_account_locked": ErrAccountLocked,
	"anisette_unavailable": ErrAnisetteUnavailable, "anisette_resync": ErrAnisetteResync,
	"gsa_rate_limited": ErrGSARateLimited, "usbmuxd_unavailable": ErrUSBMuxUnavailable,
	"device_not_found": ErrOffline, "device_unpaired": ErrDeviceUnpaired, "device_locked": ErrDeviceLocked,
	"developer_mode_disabled": ErrDeveloperMode, "app_id_limit": ErrAppIDLimit, "cert_limit": ErrCertLimit,
	"sign_entitlements_mismatch": ErrIdentity, "install_verification_failed": ErrCommand,
	"cancelled": context.Canceled, "invalid_request": ErrInvalid, "internal_error": ErrCommand,
}

func helperError(code string) error {
	if err := helperErrors[code]; err != nil {
		return err
	}
	return ErrCommand
}

func errorKey(e error) string {
	if e == nil || errors.Is(e, context.Canceled) {
		return ""
	}
	for _, v := range helperErrors {
		if errors.Is(e, v) {
			return v.Error()
		}
	}
	for _, v := range []error{ErrUnsupported, ErrInvalid, ErrDenied, ErrBusy, ErrLocked, ErrExpiry, ErrIdentity, ErrCooldown, ErrOffline, ErrArtifact, ErrCommand, ErrStore, ErrDev} {
		if errors.Is(e, v) {
			return v.Error()
		}
	}
	return "mobileDeploy.failed"
}
