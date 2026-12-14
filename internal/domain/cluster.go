package domain

import "context"

type ClusterRole string
type ClusterEdge string

const (
	ClusterOff   ClusterRole = "off"
	ClusterHub   ClusterRole = "hub"
	ClusterSpoke ClusterRole = "spoke"
	EdgeLeft     ClusterEdge = "left"
	EdgeRight    ClusterEdge = "right"
	EdgeTop      ClusterEdge = "top"
	EdgeBottom   ClusterEdge = "bottom"
)

type DisplayRect struct {
	X, Y, Width, Height float64
	Primary             bool
}

type ClusterHost struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	OS         string  `json:"os"`
	Online     bool    `json:"online"`
	Width      float64 `json:"width"`
	Height     float64 `json:"height"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	AzimuthDeg float64 `json:"azimuthDeg"`
}

type ClusterSwitchEvent struct {
	Type       string      `json:"type"`
	FromHostID string      `json:"fromHostId"`
	ToHostID   string      `json:"toHostId"`
	Edge       ClusterEdge `json:"edge"`
	Reason     string      `json:"reason"`
}

type ClusterStateSnapshot struct {
	Type         string        `json:"type"`
	Enabled      bool          `json:"enabled"`
	ActiveHostID string        `json:"activeHostId"`
	Hosts        []ClusterHost `json:"hosts"`
}

type ClusterConfig struct {
	Role             ClusterRole   `json:"role"`
	ClusterName      string        `json:"clusterName"`
	HubAddress       string        `json:"hubAddress"`
	PairToken        string        `json:"-"`
	SecretRef        string        `json:"secretRef"`
	SelfID           string        `json:"selfId"`
	SelfName         string        `json:"selfName"`
	Placements       []ClusterHost `json:"placements"`
	ClipboardSync    bool          `json:"clipboardSync"`
	EdgeResistancePx float64       `json:"edgeResistancePx"`
}

type ScreenGeometryDesktop interface {
	DisplayRects(context.Context) ([]DisplayRect, error)
	CursorPos(context.Context) (float64, float64, error)
	WarpCursor(context.Context, float64, float64) error
}

type ClipboardSyncer interface {
	ReadClipboardText(context.Context) (string, error)
	WriteClipboardText(context.Context, string) error
}
