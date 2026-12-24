package domain

import (
	"context"
	"time"
)

type ScreenCodec string

const (
	ScreenCodecHEVC ScreenCodec = "hevc"
	ScreenCodecH264 ScreenCodec = "h264"
)

type ScreenSample struct {
	Data     []byte
	Duration time.Duration
	Keyframe bool
}

type ScreenClientStats struct {
	FPS                           float64
	Dropped, RTTMs, Width, Height int
	ZeroCopy                      bool
	MaxRefreshHz                  int
	HEVCMain10, HEVCMain444       bool
}

type ScreenDisplay struct {
	ID      uint32 `json:"id"`
	Name    string `json:"name"`
	Main    bool   `json:"main,omitempty"`
	Builtin bool   `json:"builtin,omitempty"`
	Enabled bool   `json:"enabled"`
	Active  bool   `json:"active,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

type ScreenStreamStatus struct {
	Active                   bool
	Codec                    ScreenCodec
	Width, Height, FPS, Tier int
	Zoom                     float64
	FollowCursor             bool
	Displays                 []ScreenDisplay
}

type ScreenStreamer interface {
	HasPermission() bool
	RequestPermission() bool
	Start(context.Context, ScreenCodec, func(ScreenSample), func(ScreenStreamStatus)) error
	Stop() error
	RequestKeyframe()
	UpdateStats(ScreenClientStats)
	Status() ScreenStreamStatus
}
