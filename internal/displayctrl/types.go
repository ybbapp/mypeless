package displayctrl

import "time"

type Mode struct {
	ID                                     int32
	Width, Height, PixelWidth, PixelHeight int
	HiDPI                                  bool
	Scale, RefreshRate                     float64
	Flags                                  uint32
}

type Display struct {
	UUID, Name                                                string
	ID                                                        uint32
	Online, Active, Main, Builtin, Mirrored, Asleep, Physical bool
	Disabled, Dimmed                                          bool
	Brightness                                                float32
	BrightnessSource                                          string // Empty means unreadable. Gamma is a software scale.
	Mode                                                      Mode
	Modes                                                     []Mode
	Slot, FactoryURL, ProfileURL                              string
	Profiles                                                  []string
	Locked, LockPaused                                        bool
}

type PendingModeSwitch struct {
	OpID, DisplayUUID string
	Original, Target  Mode
	Deadline          time.Time
}

type Snapshot struct {
	Displays []Display
	Pending  *PendingModeSwitch
}

type backend interface {
	list(probeDDC bool) ([]Display, error)
	enable(Display, bool) error
	brightness(Display, float32) error
	gamma(Display, float32) error
	profile(Display, string) error
	prepare(Display) (*modeTrial, error)
	mode(Display, Mode) error
	subscribe(func()) (func(), error)
}
