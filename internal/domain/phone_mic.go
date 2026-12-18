package domain

const PhoneMicDeviceID = "phone-webrtc"

func (d AudioDevice) LocalTrialMic() bool {
	return d.ID != "" && d.ID != PhoneMicDeviceID && !d.Remote && !d.Virtual && !d.Continuity
}

// PhoneMicState describes a direct, LAN-only phone microphone connection.
type PhoneMicState struct {
	ScreenSharing bool
	ScreenCodec   string
	ScreenFPS     int
	ScreenWidth   int
	ScreenHeight  int
	RemoteEnabled bool
	InputChannel  bool
	DeviceID      string
	HostName      string
	LocalIPs      []string
	Invite        string
	QR            [][]bool
	Opening       bool
	Waiting       bool
	Connected     bool
	Route         string // "lan" when connected
	PeerIP        string
	Rate          int
	Packets       uint64
	Level         float32
	Muted         bool
	Control       bool
	ErrorKey      string

	ConnectedCount     int
	ControllerDeviceID string
	ControllerName     string
}
