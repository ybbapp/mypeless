package domain

// PhoneMicState describes a direct, LAN-only phone microphone connection.
type PhoneMicState struct {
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
}
