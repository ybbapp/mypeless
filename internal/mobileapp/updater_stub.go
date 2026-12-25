//go:build !android

package mobileapp

import "context"

const androidUpdaterSupported = false

type noopUpdateBridge struct{}

func newPlatformUpdateBridge() mobileUpdateBridge { return noopUpdateBridge{} }

func (noopUpdateBridge) CacheInfo(context.Context, string) (mobileUpdateCacheInfo, error) {
	return mobileUpdateCacheInfo{}, nil
}

func (noopUpdateBridge) InstallAPK(context.Context, string) (mobileUpdateInstallResult, error) {
	return mobileUpdateInstallResult{}, nil
}

func (noopUpdateBridge) OpenPermissionSettings(context.Context, string) error { return nil }
func (noopUpdateBridge) CleanupAPKs(context.Context, string) error            { return nil }
