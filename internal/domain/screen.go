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
	ID            uint32 `json:"id"`
	Name          string `json:"name"`
	Main          bool   `json:"main,omitempty"`
	Builtin       bool   `json:"builtin,omitempty"`
	Enabled       bool   `json:"enabled"`
	Active        bool   `json:"active,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	LogicalWidth  int    `json:"logicalWidth,omitempty"`
	LogicalHeight int    `json:"logicalHeight,omitempty"`
}

type ScreenStreamStatus struct {
	Active                   bool
	Codec                    ScreenCodec
	Width, Height, FPS, Tier int
	Zoom                     float64
	FollowCursor             bool
	CursorSep                bool
	Displays                 []ScreenDisplay
}

type ScreenCursorShape string

const (
	ScreenCursorArrow      ScreenCursorShape = "arrow"
	ScreenCursorIBeam      ScreenCursorShape = "ibeam"
	ScreenCursorPointer    ScreenCursorShape = "pointer"
	ScreenCursorCrosshair  ScreenCursorShape = "crosshair"
	ScreenCursorOpenHand   ScreenCursorShape = "openhand"
	ScreenCursorClosedHand ScreenCursorShape = "closedhand"
)

// NormalizeScreenCursorShape returns a supported cursor shape, falling back to arrow.
func NormalizeScreenCursorShape(raw ScreenCursorShape) ScreenCursorShape {
	switch raw {
	case ScreenCursorArrow, ScreenCursorIBeam, ScreenCursorPointer, ScreenCursorCrosshair, ScreenCursorOpenHand, ScreenCursorClosedHand:
		return raw
	default:
		return ScreenCursorArrow
	}
}

// ScreenCursorLens describes the active floating magnifier mapping in
// normalized coordinates so clients align local cursors with the exact
// magnified video frame.
type ScreenCursorLens struct {
	SrcX float64 `json:"srcX"`
	SrcY float64 `json:"srcY"`
	SrcW float64 `json:"srcW"`
	SrcH float64 `json:"srcH"`
	DstX float64 `json:"dstX"`
	DstY float64 `json:"dstY"`
	DstW float64 `json:"dstW"`
	DstH float64 `json:"dstH"`
}

// ScreenCursorState describes the normalized pointer state on the active display.
type ScreenCursorState struct {
	DisplayID uint32            `json:"displayId"`
	X         float64           `json:"x"`
	Y         float64           `json:"y"`
	Visible   bool              `json:"visible"`
	Shape     ScreenCursorShape `json:"shape"`
	Lens      *ScreenCursorLens `json:"lens,omitempty"`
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
