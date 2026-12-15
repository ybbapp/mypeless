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
}

type ScreenStreamStatus struct {
	Active                   bool
	Codec                    ScreenCodec
	Width, Height, FPS, Tier int
	Zoom                     float64
	FollowCursor             bool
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
