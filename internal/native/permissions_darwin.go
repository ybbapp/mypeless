package native

import (
	"context"
	"errors"

	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

func authorizationState(p domain.Permission, status int) domain.PermissionState {
	// Speech and AVFoundation assign opposite values to denied and restricted.
	if p == domain.PermissionSpeechRecognition {
		switch status {
		case 1:
			return domain.PermissionDenied
		case 2:
			return domain.PermissionRestricted
		}
	}
	switch status {
	case 0:
		return domain.PermissionNotDetermined
	case 1:
		return domain.PermissionRestricted
	case 2:
		return domain.PermissionDenied
	case 3:
		return domain.PermissionGranted
	default:
		return domain.PermissionUnknown
	}
}

func permissionGranted(granted bool) domain.PermissionState {
	if granted {
		return domain.PermissionGranted
	}
	return domain.PermissionDenied
}

func (d *macDesktop) permission(p domain.Permission) domain.PermissionState {
	a := d.api
	switch p {
	case domain.PermissionScreenRecording:
		return permissionGranted(a.preflightScreen())
	case domain.PermissionAccessibility:
		return permissionGranted(a.axTrusted())
	case domain.PermissionInputMonitoring:
		return permissionGranted(a.preflightListen())
	case domain.PermissionMicrophone:
		if a.foundationLoaded && class("AVCaptureDevice") != 0 {
			defer autoreleasePool()()
			return authorizationState(p, send[int](class("AVCaptureDevice"), "authorizationStatusForMediaType:", nsString("soun")))
		}
	case domain.PermissionSpeechRecognition:
		if a.speechLoaded && class("SFSpeechRecognizer") != 0 {
			defer autoreleasePool()()
			return authorizationState(p, send[int](class("SFSpeechRecognizer"), "authorizationStatus"))
		}
	}
	return domain.PermissionUnavailable
}

func (d *macDesktop) requestPermission(ctx context.Context, p domain.Permission) (domain.PermissionState, error) {
	if err := ctx.Err(); err != nil {
		return domain.PermissionUnknown, err
	}
	state := d.permission(p)
	switch state {
	case domain.PermissionGranted, domain.PermissionRestricted, domain.PermissionUnavailable:
		return state, nil
	}
	switch p {
	case domain.PermissionScreenRecording:
		return permissionGranted(d.api.requestScreen()), ctx.Err()
	case domain.PermissionAccessibility:
		defer autoreleasePool()()
		yes := send[objc.ID](class("NSNumber"), "numberWithBool:", true)
		options := send[objc.ID](class("NSDictionary"), "dictionaryWithObject:forKey:", yes, d.api.axPromptKey)
		return permissionGranted(d.api.axRequest(uintptr(options))), ctx.Err()
	case domain.PermissionInputMonitoring:
		return permissionGranted(d.api.requestListen()), ctx.Err()
	case domain.PermissionMicrophone, domain.PermissionSpeechRecognition:
		if state != domain.PermissionNotDetermined {
			return state, nil
		}
		reply := make(chan domain.PermissionState, 1)
		requestAuthorization(p, reply)
		select {
		case state := <-reply:
			return state, nil
		case <-ctx.Done():
			return domain.PermissionUnknown, ctx.Err()
		}
	default:
		return domain.PermissionUnavailable, nil
	}
}

func requestAuthorization(p domain.Permission, reply chan<- domain.PermissionState) {
	defer autoreleasePool()()
	if p == domain.PermissionMicrophone {
		callback := objc.NewBlock(func(_ objc.Block, granted bool) { reply <- permissionGranted(granted) })
		defer callback.Release()
		send[objc.ID](class("AVCaptureDevice"), "requestAccessForMediaType:completionHandler:", nsString("soun"), callback)
		return
	}
	callback := objc.NewBlock(func(_ objc.Block, status int) { reply <- authorizationState(p, status) })
	defer callback.Release()
	send[objc.ID](class("SFSpeechRecognizer"), "requestAuthorization:", callback)
}

func (d *macDesktop) openSettings(p domain.Permission) error {
	defer autoreleasePool()()
	const prefix = "x-apple.systempreferences:com.apple.preference.security?"
	url := send[objc.ID](class("NSURL"), "URLWithString:", nsString(prefix+privacyPanes[p]))
	if url == 0 || !send[bool](workspace(), "openURL:", url) {
		return errors.New("could not open System Settings")
	}
	return nil
}
