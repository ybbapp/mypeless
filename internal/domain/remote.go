package domain

import (
	"context"
	"strings"
	"unicode/utf8"
)

type RemoteMouseButton string
type RemoteModifier string
type RemoteMediaAction string
type RemoteDictationAction string

const (
	RemoteLeft       RemoteMouseButton     = "left"
	RemoteRight      RemoteMouseButton     = "right"
	RemoteCmd        RemoteModifier        = "cmd"
	RemoteOpt        RemoteModifier        = "opt"
	RemoteCtrl       RemoteModifier        = "ctrl"
	RemoteShift      RemoteModifier        = "shift"
	RemotePlayPause      RemoteMediaAction     = "play-pause"
	RemoteVolumeUp       RemoteMediaAction     = "vol-up"
	RemoteVolumeDown     RemoteMediaAction     = "vol-down"
	RemoteMute           RemoteMediaAction     = "mute"
	RemoteMediaPrev      RemoteMediaAction     = "prev"
	RemoteMediaNext      RemoteMediaAction     = "next"
	RemoteBrightnessUp   RemoteMediaAction     = "brightness_up"
	RemoteBrightnessDown RemoteMediaAction     = "brightness_down"
	RemoteStart       RemoteDictationAction = "start"
	RemoteStop        RemoteDictationAction = "stop"
	RemoteCancel      RemoteDictationAction = "cancel"
	RemoteSkipPolish  RemoteDictationAction = "skip-polish"
	RemoteQuickCommit RemoteDictationAction = "quick-commit"
)

type RemoteAppInfo struct {
	PID      int    `json:"pid"`
	BundleID string `json:"bundleId"`
	Name     string `json:"name"`
	Active   bool   `json:"active"`
}

func ValidRemoteText(text string) bool {
	return text != "" && !strings.ContainsRune(text, 0) && utf8.ValidString(text) && utf8.RuneCountInString(text) <= 512
}

type RemoteDesktop interface {
	MoveMouse(context.Context, float64, float64) error
	ScrollWheel(context.Context, float64, float64) error
	MouseClick(context.Context, RemoteMouseButton, int) error
	MouseDown(context.Context, RemoteMouseButton) error
	MouseUp(context.Context, RemoteMouseButton) error
	ReleaseMouseButtons(context.Context) error
	PressKey(context.Context, string, []RemoteModifier) error
	TypeRemoteText(context.Context, string) error
	PasteFile(context.Context, string, string) error
	SendMediaKey(context.Context, RemoteMediaAction) error
	ListRunningApps(context.Context) ([]RemoteAppInfo, error)
	ActivateApp(context.Context, int, string) error
}

// RemoteModifierController is an optional narrow interface implemented by
// desktop backends that support holding and releasing real OS modifier keys.
type RemoteModifierController interface {
	SetRemoteModifiers(ctx context.Context, mods []RemoteModifier) ([]RemoteModifier, error)
	ReleaseRemoteModifiers(ctx context.Context) error
}

// RemoteVolumeStatus represents the current desktop output volume state.
type RemoteVolumeStatus struct {
	Level float64 // 0.0 .. 1.0
	Muted bool
}

// RemoteVolumeReader is an optional narrow interface implemented by desktop
// backends that can read the current system output volume directly without
// spawning external processes.
type RemoteVolumeReader interface {
	SystemVolume(ctx context.Context) (RemoteVolumeStatus, error)
}
