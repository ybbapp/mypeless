//go:build android

package mobileapp

import (
	"context"

	"github.com/egoist/mygo"
)

const androidUpdaterSupported = true

type androidUpdateBridge struct{}

func newPlatformUpdateBridge() mobileUpdateBridge { return androidUpdateBridge{} }

func (androidUpdateBridge) CacheInfo(ctx context.Context, keepPath string) (mobileUpdateCacheInfo, error) {
	var out mobileUpdateCacheInfo
	err := mygo.Native("remoteinput").Call(ctx, "updateCacheInfo", map[string]any{"keepPath": keepPath}, &out)
	return out, err
}

func (androidUpdateBridge) InstallAPK(ctx context.Context, apkPath string) (mobileUpdateInstallResult, error) {
	var out mobileUpdateInstallResult
	err := mygo.Native("remoteinput").Call(ctx, "installApk", map[string]any{"path": apkPath}, &out)
	return out, err
}

func (androidUpdateBridge) OpenPermissionSettings(ctx context.Context, apkPath string) error {
	return mygo.Native("remoteinput").Call(ctx, "openInstallPermissionSettings", map[string]any{"path": apkPath}, nil)
}

func (androidUpdateBridge) CleanupAPKs(ctx context.Context, keepPath string) error {
	return mygo.Native("remoteinput").Call(ctx, "cleanupUpdateApks", map[string]any{"keepPath": keepPath}, nil)
}
