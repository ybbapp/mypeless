//go:build darwin && !ios

package mobiledeploy

import (
	"context"
	"embed"
	"os"
	"path/filepath"
	"strings"

	"github.com/ybbapp/mypeless/internal/native"
)

//go:embed bootstrap/*
var bootstrap embed.FS

func refresh(ctx context.Context, j Job, name string) error {
	b := j.Device.Binding
	if b == nil || !b.valid(j.Channel) || (name != "host" && name != "keyboard") || !validDevice(IOS, j.Device.ID) {
		return ErrIdentity
	}
	if e := unlocked(j); e != nil {
		return e
	}
	for _, args := range [][]string{{"--find", "xcodebuild"}, {"--find", "devicectl"}, {"--sdk", "iphoneos", "--show-sdk-path"}} {
		if _, e := run(ctx, xcrun, args...); e != nil {
			return ErrUnsupported
		}
	}
	id := b.BaseBundleID + suffix[name]
	dir, e := os.MkdirTemp("", "provision-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	project := filepath.Join(dir, "App.xcodeproj")
	scheme := filepath.Join(project, "xcshareddata/xcschemes")
	src := filepath.Join(dir, "Sources")
	for _, path := range []string{scheme, src} {
		if e = os.MkdirAll(path, 0700); e != nil {
			return e
		}
	}
	info := dict{"CFBundleIdentifier": id, "CFBundleName": "ProvisionBootstrap", "CFBundleExecutable": "ProvisionBootstrap", "CFBundlePackageType": "APPL", "CFBundleShortVersionString": "1.0", "CFBundleVersion": "1"}
	replace := strings.NewReplacer("__TEAM_ID__", b.TeamID, "__BUNDLE_ID__", id)
	for file, target := range map[string]string{"pbxproj": filepath.Join(project, "project.pbxproj"), "swift": filepath.Join(src, "App.swift"), "xcscheme": filepath.Join(scheme, "ProvisionBootstrap.xcscheme")} {
		data, e := bootstrap.ReadFile("bootstrap/App." + file)
		if e != nil {
			return e
		}
		v := replace.Replace(string(data))
		if name == "keyboard" {
			v = strings.NewReplacer("wrapper.application", "wrapper.app-extension", "ProvisionBootstrap.app", "ProvisionBootstrap.appex", "product-type.application", "product-type.app-extension").Replace(v)
			if file == "swift" {
				v = "import UIKit; class Keyboard: UIInputViewController {}"
			}
			info["CFBundlePackageType"] = "XPC!"
			info["NSExtension"] = dict{"NSExtensionPointIdentifier": "com.apple.keyboard-service", "NSExtensionPrincipalClass": "ProvisionBootstrap.Keyboard"}
		}
		if e = os.WriteFile(target, []byte(v), 0600); e != nil {
			return e
		}
	}
	if e = os.WriteFile(filepath.Join(src, "Info.plist"), encodePlist(info), 0600); e != nil {
		return e
	}
	args := []string{"-project", project, "-scheme", "ProvisionBootstrap", "-configuration", "Debug", "-destination", "platform=iOS,id=" + j.Device.ID, "-derivedDataPath", filepath.Join(dir, "DerivedData"), "-allowProvisioningUpdates", "CODE_SIGN_STYLE=Automatic", "DEVELOPMENT_TEAM=" + b.TeamID, "PRODUCT_BUNDLE_IDENTIFIER=" + id}
	if b.Storage == "group" {
		group := "group.com.ybbapp.mypeless.ime"
		if j.Channel == Dev {
			group += ".beta"
		}
		path := filepath.Join(src, "App.entitlements")
		if e = os.WriteFile(path, encodePlist(dict{groupKey: []any{group}}), 0600); e != nil {
			return e
		}
		args = append(args, "CODE_SIGN_ENTITLEMENTS="+path)
	}
	return provision(ctx, j, id, func(check func() error) error {
		guarded, cancel := context.WithCancel(ctx)
		defer cancel()
		defer native.WatchSessionInterrupt(cancel)()
		_, e := process(guarded, check, "/usr/bin/xcodebuild", append(args, "build")...)
		if guarded.Err() != nil {
			return ErrLocked
		}
		return e
	})
}
